package decisions_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/decisions"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// fakeRepo keeps decisions, projects and memberships in memory. It is also
// the authz.Memberships and authz.ProjectMemberships the real authorizer
// reads, so tests exercise the real role matrix.
type fakeRepo struct {
	mu        sync.Mutex
	projects  map[uuid.UUID]uuid.UUID // project -> workspace
	wsMembers map[uuid.UUID]map[uuid.UUID]authz.Role
	pMembers  map[uuid.UUID]map[uuid.UUID]authz.ProjectRole
	decisions map[uuid.UUID]*decisions.Decision
	proposals map[uuid.UUID][]decisions.Proposal
	history   map[uuid.UUID][]decisions.HistoryEntry
	events    []string
	clock     time.Time
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		projects:  map[uuid.UUID]uuid.UUID{},
		wsMembers: map[uuid.UUID]map[uuid.UUID]authz.Role{},
		pMembers:  map[uuid.UUID]map[uuid.UUID]authz.ProjectRole{},
		decisions: map[uuid.UUID]*decisions.Decision{},
		proposals: map[uuid.UUID][]decisions.Proposal{},
		history:   map[uuid.UUID][]decisions.HistoryEntry{},
		clock:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func (f *fakeRepo) tick() time.Time {
	f.clock = f.clock.Add(time.Second)
	return f.clock
}

func (f *fakeRepo) note(d uuid.UUID, action string, a decisions.Actor, details map[string]any) {
	f.history[d] = append(f.history[d], decisions.HistoryEntry{
		Seq: int64(len(f.history[d]) + 1), DecisionID: d, Action: action,
		ActorType: a.Type, ActorID: a.ID, Details: details, CreatedAt: f.tick(),
	})
}

func (f *fakeRepo) Create(_ context.Context, n decisions.NewDecision) (decisions.Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.tick()
	d := &decisions.Decision{
		ID: uuid.New(), WorkspaceID: f.projects[n.ProjectID], ProjectID: n.ProjectID, Title: n.Title,
		Description: n.Description, Status: decisions.StatusOpen, CreatedBy: n.Actor.ID, CreatedAt: now, UpdatedAt: now,
	}
	f.decisions[d.ID] = d
	f.note(d.ID, decisions.ActionCreated, n.Actor, nil)
	f.events = append(f.events, "decision.created")
	return *d, nil
}

func (f *fakeRepo) Get(_ context.Context, id uuid.UUID) (decisions.Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.decisions[id]
	if !ok {
		return decisions.Decision{}, decisions.ErrNotFound
	}
	return *d, nil
}

func (f *fakeRepo) Detail(_ context.Context, id uuid.UUID) (decisions.Detail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.decisions[id]
	if !ok {
		return decisions.Detail{}, decisions.ErrNotFound
	}
	return decisions.Detail{Decision: *d, Proposals: slices.Clone(f.proposals[id]), History: slices.Clone(f.history[id])}, nil
}

func (f *fakeRepo) List(_ context.Context, projectID uuid.UUID, status decisions.Status, after *decisions.Cursor, limit int) ([]decisions.Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []decisions.Decision
	for _, d := range f.decisions {
		if d.ProjectID != projectID || (status != "" && d.Status != status) {
			continue
		}
		if after != nil && !d.CreatedAt.Before(after.CreatedAt) {
			continue
		}
		out = append(out, *d)
	}
	slices.SortFunc(out, func(a, b decisions.Decision) int { return b.CreatedAt.Compare(a.CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeRepo) AddProposal(_ context.Context, n decisions.NewProposal) (decisions.Proposal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.decisions[n.DecisionID]
	if !ok {
		return decisions.Proposal{}, decisions.ErrNotFound
	}
	if d.Status != decisions.StatusOpen {
		return decisions.Proposal{}, decisions.ErrNotOpen
	}
	p := decisions.Proposal{
		ID: uuid.New(), DecisionID: d.ID, Title: n.Title, Body: n.Body, ProposedBy: n.Actor.ID, CreatedAt: f.tick(),
	}
	f.proposals[d.ID] = append(f.proposals[d.ID], p)
	f.note(d.ID, decisions.ActionProposalAdded, n.Actor, map[string]any{"proposal_id": p.ID.String()})
	return p, nil
}

func (f *fakeRepo) Resolve(_ context.Context, r decisions.Resolution) (decisions.Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.decisions[r.DecisionID]
	if !ok {
		return decisions.Decision{}, decisions.ErrNotFound
	}
	if d.Status != decisions.StatusOpen {
		return decisions.Decision{}, decisions.ErrNotOpen
	}
	if r.ProposalID != nil && !slices.ContainsFunc(f.proposals[d.ID], func(p decisions.Proposal) bool { return p.ID == *r.ProposalID }) {
		return decisions.Decision{}, decisions.ErrProposalNotFound
	}
	now := f.tick()
	d.Status, d.Outcome, d.AcceptedProposalID = r.Status, r.Outcome, r.ProposalID
	d.ResolvedBy, d.ResolvedAt, d.UpdatedAt = &r.Actor.ID, &now, now
	f.note(d.ID, string(r.Status), r.Actor, nil)
	f.events = append(f.events, "decision.resolved")
	return *d, nil
}

func (f *fakeRepo) Role(_ context.Context, workspaceID, userID uuid.UUID) (authz.Role, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	role, ok := f.wsMembers[workspaceID][userID]
	if !ok {
		return "", authz.ErrNotMember
	}
	return role, nil
}

func (f *fakeRepo) ProjectMembership(_ context.Context, projectID, userID uuid.UUID) (authz.ProjectMembership, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ws, ok := f.projects[projectID]
	if !ok {
		return authz.ProjectMembership{}, authz.ErrNotMember
	}
	role, ok := f.wsMembers[ws][userID]
	if !ok {
		return authz.ProjectMembership{}, authz.ErrNotMember
	}
	return authz.ProjectMembership{WorkspaceID: ws, WorkspaceRole: role, ProjectRole: f.pMembers[projectID][userID]}, nil
}

type fixture struct {
	svc       *decisions.Service
	repo      *fakeRepo
	workspace uuid.UUID
	project   uuid.UUID
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	repo := newFakeRepo()
	f := fixture{
		svc: decisions.NewService(repo, authz.New(repo)), repo: repo,
		workspace: uuid.New(), project: uuid.New(),
	}
	repo.projects[f.project] = f.workspace
	repo.wsMembers[f.workspace] = map[uuid.UUID]authz.Role{}
	repo.pMembers[f.project] = map[uuid.UUID]authz.ProjectRole{}
	return f
}

func (f fixture) user(role authz.Role) auth.Principal {
	p := newUser()
	f.repo.wsMembers[f.workspace][p.ID] = role
	return p
}

func (f fixture) projectUser(role authz.ProjectRole) auth.Principal {
	p := f.user(authz.RoleDeveloper)
	f.repo.pMembers[f.project][p.ID] = role
	return p
}

func (f fixture) open(t *testing.T, p auth.Principal, title string) decisions.Decision {
	t.Helper()
	d, err := f.svc.Create(t.Context(), p, f.project, decisions.CreateInput{Title: title})
	if err != nil {
		t.Fatalf("create %q: %v", title, err)
	}
	return d
}

func newUser() auth.Principal { return auth.Principal{Kind: auth.KindUser, ID: uuid.New()} }

func wantKind(t *testing.T, err error, kind errs.Kind) {
	t.Helper()
	if e, ok := errs.As(err); !ok || e.Kind != kind {
		t.Fatalf("err = %v, want kind %s", err, kind)
	}
}

func TestWritesFollowProjectRole(t *testing.T) {
	tests := []struct {
		name string
		who  func(f fixture) auth.Principal
		want errs.Kind // "" means allowed
	}{
		{"workspace owner", func(f fixture) auth.Principal { return f.user(authz.RoleOwner) }, ""},
		{"workspace admin", func(f fixture) auth.Principal { return f.user(authz.RoleAdmin) }, ""},
		{"project maintainer", func(f fixture) auth.Principal { return f.projectUser(authz.ProjectRoleMaintainer) }, ""},
		{"project contributor", func(f fixture) auth.Principal { return f.projectUser(authz.ProjectRoleContributor) }, ""},
		{"project viewer", func(f fixture) auth.Principal { return f.projectUser(authz.ProjectRoleViewer) }, errs.KindForbidden},
		{"workspace member without project role", func(f fixture) auth.Principal { return f.user(authz.RoleDeveloper) }, errs.KindNotFound},
		{"outsider", func(fixture) auth.Principal { return newUser() }, errs.KindNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			seed := f.open(t, f.user(authz.RoleOwner), "Seed")
			who := tc.who(f)
			proposal := decisions.ProposalInput{Title: "Option"}
			steps := []struct {
				name string
				run  func() error
			}{
				{"create", func() error {
					_, err := f.svc.Create(t.Context(), who, f.project, decisions.CreateInput{Title: "Use Postgres"})
					return err
				}},
				{"propose", func() error {
					_, err := f.svc.AddProposal(t.Context(), who, seed.ID, proposal)
					return err
				}},
				{"resolve", func() error {
					_, err := f.svc.Resolve(t.Context(), who, seed.ID, decisions.ResolveInput{Status: decisions.StatusWithdrawn})
					return err
				}},
			}
			for _, step := range steps {
				err := step.run()
				if tc.want == "" {
					if err != nil {
						t.Errorf("%s: %v", step.name, err)
					}
					continue
				}
				wantKind(t, err, tc.want)
			}
		})
	}
}

func TestReadsNeedOnlyViewAccess(t *testing.T) {
	f := newFixture(t)
	d := f.open(t, f.user(authz.RoleOwner), "Seed")
	viewer := f.projectUser(authz.ProjectRoleViewer)
	if _, err := f.svc.Get(t.Context(), viewer, d.ID); err != nil {
		t.Errorf("viewer get: %v", err)
	}
	if _, err := f.svc.List(t.Context(), viewer, f.project, decisions.ListInput{Limit: 10}); err != nil {
		t.Errorf("viewer list: %v", err)
	}
	for _, hidden := range []auth.Principal{f.user(authz.RoleDeveloper), newUser()} {
		_, err := f.svc.Get(t.Context(), hidden, d.ID)
		wantKind(t, err, errs.KindNotFound)
		_, err = f.svc.List(t.Context(), hidden, f.project, decisions.ListInput{Limit: 10})
		wantKind(t, err, errs.KindNotFound)
	}
	_, err := f.svc.Get(t.Context(), viewer, uuid.New())
	wantKind(t, err, errs.KindNotFound)
}

func TestCreateValidatesAndRecordsHistory(t *testing.T) {
	f := newFixture(t)
	owner := f.user(authz.RoleOwner)
	for name, in := range map[string]decisions.CreateInput{
		"empty title":      {Title: "  "},
		"long title":       {Title: strings.Repeat("a", 201)},
		"long description": {Title: "ok", Description: strings.Repeat("a", 4001)},
	} {
		_, err := f.svc.Create(t.Context(), owner, f.project, in)
		wantKind(t, err, errs.KindInvalid)
		_ = name
	}
	if len(f.repo.decisions) != 0 {
		t.Fatal("an invalid decision was stored")
	}

	d := f.open(t, owner, "  Use Postgres  ")
	if d.Title != "Use Postgres" || d.Status != decisions.StatusOpen || d.CreatedBy != owner.ID || d.WorkspaceID != f.workspace {
		t.Fatalf("decision = %+v", d)
	}
	detail, err := f.svc.Get(t.Context(), owner, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.History) != 1 || detail.History[0].Action != decisions.ActionCreated || detail.History[0].ActorID != owner.ID {
		t.Fatalf("history = %+v", detail.History)
	}
}

func TestProposalsAndResolutionAreRecorded(t *testing.T) {
	f := newFixture(t)
	owner := f.user(authz.RoleOwner)
	d := f.open(t, owner, "Pick a queue")
	a, err := f.svc.AddProposal(t.Context(), owner, d.ID, decisions.ProposalInput{Title: "NATS", Body: "Already in the stack"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddProposal(t.Context(), owner, d.ID, decisions.ProposalInput{Title: "Kafka"}); err != nil {
		t.Fatal(err)
	}

	got, err := f.svc.Resolve(t.Context(), owner, d.ID, decisions.ResolveInput{
		Status: decisions.StatusAccepted, ProposalID: &a.ID, Outcome: "Go with NATS",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != decisions.StatusAccepted || got.Outcome != "Go with NATS" ||
		got.AcceptedProposalID == nil || *got.AcceptedProposalID != a.ID ||
		got.ResolvedBy == nil || *got.ResolvedBy != owner.ID || got.ResolvedAt == nil {
		t.Fatalf("resolved = %+v", got)
	}

	detail, err := f.svc.Get(t.Context(), owner, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, h := range detail.History {
		actions = append(actions, h.Action)
	}
	want := []string{"created", "proposal_added", "proposal_added", "accepted"}
	if !slices.Equal(actions, want) || len(detail.Proposals) != 2 || detail.Proposals[0].ID != a.ID {
		t.Fatalf("history = %v, proposals = %d", actions, len(detail.Proposals))
	}
	if !slices.Equal(f.repo.events, []string{"decision.created", "decision.resolved"}) {
		t.Fatalf("events = %v", f.repo.events)
	}
}

func TestResolveValidation(t *testing.T) {
	f := newFixture(t)
	owner := f.user(authz.RoleOwner)
	d := f.open(t, owner, "Pick a queue")
	p, err := f.svc.AddProposal(t.Context(), owner, d.ID, decisions.ProposalInput{Title: "NATS"})
	if err != nil {
		t.Fatal(err)
	}
	other := f.open(t, owner, "Other")
	foreign, err := f.svc.AddProposal(t.Context(), owner, other.ID, decisions.ProposalInput{Title: "Foreign"})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		in     decisions.ResolveInput
		field  string
		status errs.Kind
	}{
		{"unknown status", decisions.ResolveInput{Status: "open", Outcome: "x"}, "status", errs.KindInvalid},
		{"accept without proposal", decisions.ResolveInput{Status: decisions.StatusAccepted, Outcome: "x"}, "proposal_id", errs.KindInvalid},
		{"accept without outcome", decisions.ResolveInput{Status: decisions.StatusAccepted, ProposalID: &p.ID}, "outcome", errs.KindInvalid},
		{"reject with proposal", decisions.ResolveInput{Status: decisions.StatusRejected, ProposalID: &p.ID, Outcome: "x"}, "proposal_id", errs.KindInvalid},
		{"reject without outcome", decisions.ResolveInput{Status: decisions.StatusRejected}, "outcome", errs.KindInvalid},
		{"long outcome", decisions.ResolveInput{Status: decisions.StatusRejected, Outcome: strings.Repeat("a", 2001)}, "outcome", errs.KindInvalid},
		{"another decision's proposal", decisions.ResolveInput{Status: decisions.StatusAccepted, ProposalID: &foreign.ID, Outcome: "x"}, "proposal_id", errs.KindInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.svc.Resolve(t.Context(), owner, d.ID, tc.in)
			wantKind(t, err, tc.status)
			if e, _ := errs.As(err); e == nil || e.Fields[tc.field] == "" {
				t.Fatalf("err = %v, want a problem with %s", err, tc.field)
			}
		})
	}
	if got, _ := f.svc.Get(t.Context(), owner, d.ID); got.Status != decisions.StatusOpen {
		t.Fatalf("status = %s, want open", got.Status)
	}
}

func TestResolvedDecisionIsFinal(t *testing.T) {
	f := newFixture(t)
	owner := f.user(authz.RoleOwner)
	d := f.open(t, owner, "Pick a queue")
	if _, err := f.svc.Resolve(t.Context(), owner, d.ID, decisions.ResolveInput{Status: decisions.StatusWithdrawn}); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Resolve(t.Context(), owner, d.ID, decisions.ResolveInput{Status: decisions.StatusRejected, Outcome: "no"})
	wantKind(t, err, errs.KindConflict)
	_, err = f.svc.AddProposal(t.Context(), owner, d.ID, decisions.ProposalInput{Title: "Late"})
	wantKind(t, err, errs.KindConflict)
}

func TestAddProposalValidates(t *testing.T) {
	f := newFixture(t)
	owner := f.user(authz.RoleOwner)
	d := f.open(t, owner, "Pick a queue")
	for _, in := range []decisions.ProposalInput{
		{Title: ""}, {Title: strings.Repeat("a", 201)}, {Title: "ok", Body: strings.Repeat("a", 4001)},
	} {
		_, err := f.svc.AddProposal(t.Context(), owner, d.ID, in)
		wantKind(t, err, errs.KindInvalid)
	}
}

func TestListFiltersByStatusAndPages(t *testing.T) {
	f := newFixture(t)
	owner := f.user(authz.RoleOwner)
	var ids []uuid.UUID
	for _, title := range []string{"one", "two", "three"} {
		ids = append(ids, f.open(t, owner, title).ID)
	}
	if _, err := f.svc.Resolve(t.Context(), owner, ids[0], decisions.ResolveInput{Status: decisions.StatusWithdrawn}); err != nil {
		t.Fatal(err)
	}

	open, err := f.svc.List(t.Context(), owner, f.project, decisions.ListInput{Status: decisions.StatusOpen, Limit: 10})
	if err != nil || len(open.Items) != 2 {
		t.Fatalf("open = %d, err %v", len(open.Items), err)
	}

	first, err := f.svc.List(t.Context(), owner, f.project, decisions.ListInput{Limit: 2})
	if err != nil || len(first.Items) != 2 || first.Next == nil || first.Items[0].ID != ids[2] {
		t.Fatalf("first = %+v, err %v", first, err)
	}
	second, err := f.svc.List(t.Context(), owner, f.project, decisions.ListInput{After: first.Next, Limit: 2})
	if err != nil || len(second.Items) != 1 || second.Items[0].ID != ids[0] || second.Next != nil {
		t.Fatalf("second = %+v, err %v", second, err)
	}

	_, err = f.svc.List(t.Context(), owner, f.project, decisions.ListInput{Status: "bogus", Limit: 2})
	wantKind(t, err, errs.KindInvalid)
	_, err = f.svc.List(t.Context(), owner, f.project, decisions.ListInput{Limit: 0})
	wantKind(t, err, errs.KindInvalid)
}

func TestNonUserPrincipalIsDenied(t *testing.T) {
	f := newFixture(t)
	agent := auth.Principal{Kind: "agent", ID: uuid.New()}
	_, err := f.svc.Create(t.Context(), agent, f.project, decisions.CreateInput{Title: "x"})
	wantKind(t, err, errs.KindNotFound)
}
