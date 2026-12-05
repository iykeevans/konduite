package agentsessions_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/agentsessions"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

type fakeRepo struct {
	roles    map[[2]uuid.UUID]authz.Role
	agents   map[uuid.UUID]agentsessions.AgentRef
	sessions []agentsessions.Session

	byAgentLimit   int
	byAgentAfter   *agentsessions.Position
	byRuntime      agentsessions.Runtime
	byRuntimeLimit int
}

func (f *fakeRepo) Role(_ context.Context, workspaceID, userID uuid.UUID) (authz.Role, error) {
	r, ok := f.roles[[2]uuid.UUID{workspaceID, userID}]
	if !ok {
		return "", authz.ErrNotMember
	}
	return r, nil
}

func (f *fakeRepo) Agent(_ context.Context, id uuid.UUID) (agentsessions.AgentRef, error) {
	a, ok := f.agents[id]
	if !ok {
		return agentsessions.AgentRef{}, agentsessions.ErrNotFound
	}
	return a, nil
}

func (f *fakeRepo) ListByAgent(_ context.Context, agentID uuid.UUID, after *agentsessions.Position, limit int) ([]agentsessions.Session, error) {
	f.byAgentLimit, f.byAgentAfter = limit, after
	var out []agentsessions.Session
	for _, s := range f.sessions {
		if s.AgentID == agentID {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeRepo) ListByRuntime(_ context.Context, rt agentsessions.Runtime, _ *agentsessions.Position, limit int) ([]agentsessions.Session, error) {
	f.byRuntime, f.byRuntimeLimit = rt, limit
	var out []agentsessions.Session
	for _, s := range f.sessions {
		if s.RuntimeID == rt.ID && s.WorkspaceID == rt.WorkspaceID {
			out = append(out, s)
		}
	}
	return out, nil
}

func user(id uuid.UUID) auth.Principal { return auth.Principal{Kind: auth.KindUser, ID: id} }

type world struct {
	repo        *fakeRepo
	svc         *agentsessions.Service
	ws, otherWS uuid.UUID
	member      uuid.UUID
	outsider    uuid.UUID
	agent       agentsessions.AgentRef
	rt          agentsessions.Runtime
	base        time.Time
}

func newWorld(sessions int) world {
	w := world{
		repo: &fakeRepo{roles: map[[2]uuid.UUID]authz.Role{}, agents: map[uuid.UUID]agentsessions.AgentRef{}},
		ws:   uuid.New(), otherWS: uuid.New(), member: uuid.New(), outsider: uuid.New(),
		base: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
	}
	w.repo.roles[[2]uuid.UUID{w.ws, w.member}] = authz.RoleDeveloper
	w.repo.roles[[2]uuid.UUID{w.otherWS, w.outsider}] = authz.RoleOwner
	w.agent = agentsessions.AgentRef{ID: uuid.New(), WorkspaceID: w.ws}
	w.repo.agents[w.agent.ID] = w.agent
	w.rt = agentsessions.Runtime{ID: uuid.New(), WorkspaceID: w.ws}
	for i := range sessions {
		w.repo.sessions = append(w.repo.sessions, agentsessions.Session{
			ID: uuid.New(), WorkspaceID: w.ws, AgentID: w.agent.ID, RuntimeID: w.rt.ID,
			LastActivityAt: w.base.Add(-time.Duration(i) * time.Minute),
		})
	}
	w.svc = agentsessions.NewService(w.repo, authz.New(w.repo))
	return w
}

func TestListForAgentAuthorization(t *testing.T) {
	w := newWorld(1)
	tests := []struct {
		name     string
		p        auth.Principal
		agentID  uuid.UUID
		wantKind errs.Kind
		wantRows int
	}{
		{name: "member of the workspace", p: user(w.member), agentID: w.agent.ID, wantRows: 1},
		{name: "member of another workspace gets 404", p: user(w.outsider), agentID: w.agent.ID, wantKind: errs.KindNotFound},
		{name: "stranger gets 404", p: user(uuid.New()), agentID: w.agent.ID, wantKind: errs.KindNotFound},
		{name: "missing agent gets 404", p: user(w.member), agentID: uuid.New(), wantKind: errs.KindNotFound},
		{name: "no principal", p: auth.Principal{}, agentID: w.agent.ID, wantKind: errs.KindUnauthenticated},
		{name: "runtime principal gets 404", p: auth.Principal{Kind: "runtime", ID: w.rt.ID}, agentID: w.agent.ID, wantKind: errs.KindNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, err := w.svc.ListForAgent(t.Context(), tt.p, tt.agentID, 10, nil)
			if tt.wantKind != "" {
				e, ok := errs.As(err)
				if !ok || e.Kind != tt.wantKind {
					t.Fatalf("err = %v, want kind %v", err, tt.wantKind)
				}
				if len(page.Items) != 0 {
					t.Errorf("a denied call returned %d sessions", len(page.Items))
				}
				return
			}
			if err != nil || len(page.Items) != tt.wantRows {
				t.Fatalf("got %d rows, err %v; want %d", len(page.Items), err, tt.wantRows)
			}
		})
	}
}

func TestListForAgentPaging(t *testing.T) {
	w := newWorld(5)

	page, err := w.svc.ListForAgent(t.Context(), user(w.member), w.agent.ID, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w.repo.byAgentLimit != 3 {
		t.Errorf("asked the repository for %d rows, want limit+1 = 3", w.repo.byAgentLimit)
	}
	if len(page.Items) != 2 || page.Next == nil {
		t.Fatalf("page = %d items, next %v; want 2 items and a next position", len(page.Items), page.Next)
	}
	last := page.Items[1]
	if page.Next.ID != last.ID || !page.Next.ActivityAt.Equal(last.LastActivityAt) {
		t.Errorf("next = %+v, want the last item's position", page.Next)
	}

	page, err = w.svc.ListForAgent(t.Context(), user(w.member), w.agent.ID, 10, page.Next)
	if err != nil || page.Next != nil {
		t.Errorf("last page: next = %v, err = %v; want none", page.Next, err)
	}
	if w.repo.byAgentAfter == nil {
		t.Error("the position was not passed to the repository")
	}
}

func TestListForRuntimeIsScopedToTheTokensRuntime(t *testing.T) {
	w := newWorld(2)
	other := agentsessions.Session{ID: uuid.New(), WorkspaceID: w.ws, AgentID: uuid.New(), RuntimeID: uuid.New(), LastActivityAt: w.base}
	w.repo.sessions = append(w.repo.sessions, other)

	page, err := w.svc.ListForRuntime(t.Context(), w.rt, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 {
		t.Errorf("got %d sessions, want only this runtime's 2", len(page.Items))
	}
	if w.repo.byRuntime != w.rt {
		t.Errorf("repository asked for %+v, want %+v", w.repo.byRuntime, w.rt)
	}

	for _, rt := range []agentsessions.Runtime{{}, {ID: w.rt.ID}, {WorkspaceID: w.ws}} {
		if _, err := w.svc.ListForRuntime(t.Context(), rt, 10, nil); err == nil {
			t.Errorf("runtime %+v was accepted", rt)
		}
	}
}
