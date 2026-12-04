//go:build integration

package decisions_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/decisions"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func seedProject(t *testing.T, pool *pgxpool.Pool) (workspaceID, projectID uuid.UUID) {
	t.Helper()
	owner := uuid.New()
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`,
		"ws-"+uuid.NewString()[:8], owner).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'Konduite', $2) RETURNING id`,
		workspaceID, owner).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	return workspaceID, projectID
}

func outboxTypes(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT event_type FROM outbox_events ORDER BY created_at, event_type`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func newDecision(project uuid.UUID, actor uuid.UUID, title string) decisions.NewDecision {
	return decisions.NewDecision{
		ProjectID: project, Actor: decisions.Actor{Type: "user", ID: actor},
		CreateInput: decisions.CreateInput{Title: title},
	}
}

func TestPostgresDecisionLifecycleRecordsHistoryAndEvents(t *testing.T) {
	pool := dbtest.New(t)
	repo := decisions.NewPostgresRepository(pool)
	ws, project := seedProject(t, pool)
	author, reviewer := uuid.New(), uuid.New()

	d, err := repo.Create(t.Context(), newDecision(project, author, "Pick a queue"))
	if err != nil {
		t.Fatal(err)
	}
	if d.WorkspaceID != ws || d.Status != decisions.StatusOpen || d.CreatedBy != author {
		t.Fatalf("decision = %+v, want open in the project's workspace", d)
	}
	proposal, err := repo.AddProposal(t.Context(), decisions.NewProposal{
		DecisionID: d.ID, Actor: decisions.Actor{Type: "user", ID: author},
		ProposalInput: decisions.ProposalInput{Title: "NATS", Body: "Already in the stack"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.Resolve(t.Context(), decisions.Resolution{
		DecisionID: d.ID, Actor: decisions.Actor{Type: "user", ID: reviewer},
		ResolveInput: decisions.ResolveInput{Status: decisions.StatusAccepted, ProposalID: &proposal.ID, Outcome: "NATS it is"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != decisions.StatusAccepted || got.Outcome != "NATS it is" || got.ResolvedAt == nil ||
		got.ResolvedBy == nil || *got.ResolvedBy != reviewer || *got.AcceptedProposalID != proposal.ID {
		t.Fatalf("resolved = %+v", got)
	}

	detail, err := repo.Detail(t.Context(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, h := range detail.History {
		actions = append(actions, h.Action)
	}
	if !slices.Equal(actions, []string{"created", "proposal_added", "accepted"}) {
		t.Fatalf("history = %v", actions)
	}
	if detail.History[1].Details["proposal_id"] != proposal.ID.String() || detail.History[2].ActorID != reviewer {
		t.Errorf("history details = %+v", detail.History)
	}
	if len(detail.Proposals) != 1 || detail.Proposals[0].Title != "NATS" {
		t.Errorf("proposals = %+v", detail.Proposals)
	}
	if got := outboxTypes(t, pool); !slices.Equal(got, []string{"decision.created", "decision.resolved"}) {
		t.Errorf("outbox = %v", got)
	}
}

func TestPostgresResolveWithAnotherDecisionsProposalChangesNothing(t *testing.T) {
	pool := dbtest.New(t)
	repo := decisions.NewPostgresRepository(pool)
	_, project := seedProject(t, pool)
	user := decisions.Actor{Type: "user", ID: uuid.New()}
	a, err := repo.Create(t.Context(), newDecision(project, user.ID, "A"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := repo.Create(t.Context(), newDecision(project, user.ID, "B"))
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := repo.AddProposal(t.Context(), decisions.NewProposal{
		DecisionID: b.ID, Actor: user, ProposalInput: decisions.ProposalInput{Title: "B's option"},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []uuid.UUID{foreign.ID, uuid.New()} {
		_, err = repo.Resolve(t.Context(), decisions.Resolution{
			DecisionID: a.ID, Actor: user,
			ResolveInput: decisions.ResolveInput{Status: decisions.StatusAccepted, ProposalID: &id, Outcome: "x"},
		})
		if !errors.Is(err, decisions.ErrProposalNotFound) {
			t.Fatalf("err = %v, want ErrProposalNotFound", err)
		}
	}
	detail, err := repo.Detail(t.Context(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Status != decisions.StatusOpen || len(detail.History) != 1 {
		t.Errorf("decision = %+v with %d history entries, want untouched", detail.Decision, len(detail.History))
	}
	if got := outboxTypes(t, pool); len(got) != 2 {
		t.Errorf("outbox = %v, want only the two created events", got)
	}
}

func TestPostgresResolvedDecisionRejectsFurtherChanges(t *testing.T) {
	pool := dbtest.New(t)
	repo := decisions.NewPostgresRepository(pool)
	_, project := seedProject(t, pool)
	user := decisions.Actor{Type: "user", ID: uuid.New()}
	d, err := repo.Create(t.Context(), newDecision(project, user.ID, "A"))
	if err != nil {
		t.Fatal(err)
	}
	withdraw := decisions.Resolution{DecisionID: d.ID, Actor: user, ResolveInput: decisions.ResolveInput{Status: decisions.StatusWithdrawn}}
	if _, err := repo.Resolve(t.Context(), withdraw); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Resolve(t.Context(), withdraw); !errors.Is(err, decisions.ErrNotOpen) {
		t.Errorf("second resolve err = %v, want ErrNotOpen", err)
	}
	_, err = repo.AddProposal(t.Context(), decisions.NewProposal{
		DecisionID: d.ID, Actor: user, ProposalInput: decisions.ProposalInput{Title: "late"},
	})
	if !errors.Is(err, decisions.ErrNotOpen) {
		t.Errorf("late proposal err = %v, want ErrNotOpen", err)
	}
	if _, err := repo.Get(t.Context(), uuid.New()); !errors.Is(err, decisions.ErrNotFound) {
		t.Errorf("get unknown err = %v, want ErrNotFound", err)
	}
	if _, err := repo.Detail(t.Context(), uuid.New()); !errors.Is(err, decisions.ErrNotFound) {
		t.Errorf("detail unknown err = %v, want ErrNotFound", err)
	}
}

func TestPostgresCreateInUnknownProjectStoresNothing(t *testing.T) {
	pool := dbtest.New(t)
	repo := decisions.NewPostgresRepository(pool)
	_, err := repo.Create(t.Context(), newDecision(uuid.New(), uuid.New(), "A"))
	if !errors.Is(err, decisions.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if got := outboxTypes(t, pool); len(got) != 0 {
		t.Errorf("outbox = %v, want empty", got)
	}
}

func TestPostgresListFiltersAndPagesNewestFirst(t *testing.T) {
	pool := dbtest.New(t)
	repo := decisions.NewPostgresRepository(pool)
	_, project := seedProject(t, pool)
	_, other := seedProject(t, pool)
	user := decisions.Actor{Type: "user", ID: uuid.New()}
	var ids []uuid.UUID
	for _, title := range []string{"one", "two", "three"} {
		d, err := repo.Create(t.Context(), newDecision(project, user.ID, title))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
	}
	if _, err := repo.Create(t.Context(), newDecision(other, user.ID, "elsewhere")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Resolve(t.Context(), decisions.Resolution{
		DecisionID: ids[0], Actor: user, ResolveInput: decisions.ResolveInput{Status: decisions.StatusWithdrawn},
	}); err != nil {
		t.Fatal(err)
	}

	first, err := repo.List(t.Context(), project, "", nil, 2)
	if err != nil || len(first) != 2 || first[0].ID != ids[2] || first[1].ID != ids[1] {
		t.Fatalf("first page = %+v, err %v", first, err)
	}
	second, err := repo.List(t.Context(), project, "", &decisions.Cursor{CreatedAt: first[1].CreatedAt, ID: first[1].ID}, 2)
	if err != nil || len(second) != 1 || second[0].ID != ids[0] {
		t.Fatalf("second page = %+v, err %v", second, err)
	}
	open, err := repo.List(t.Context(), project, decisions.StatusOpen, nil, 10)
	if err != nil || len(open) != 2 {
		t.Fatalf("open = %d, err %v", len(open), err)
	}
}
