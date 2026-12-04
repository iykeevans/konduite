//go:build integration

package blockers_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/blockers"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/packages/contracts/validate"
)

type seeded struct {
	ws, project uuid.UUID
	user        uuid.UUID
}

func seed(t *testing.T, pool *pgxpool.Pool) seeded {
	t.Helper()
	s := seeded{user: uuid.New()}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`,
		"ws-"+uuid.NewString()[:8], s.user).Scan(&s.ws); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'K', $2) RETURNING id`,
		s.ws, s.user).Scan(&s.project); err != nil {
		t.Fatal(err)
	}
	return s
}

func seedConversation(t *testing.T, pool *pgxpool.Pool, s seeded, project *uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO conversations (workspace_id, project_id, created_by) VALUES ($1, $2, $3) RETURNING id`,
		s.ws, project, s.user).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

type outboxRow struct {
	eventType string
	aggregate uuid.UUID
	payload   []byte
}

func outbox(t *testing.T, pool *pgxpool.Pool) []outboxRow {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT event_type, aggregate_id, payload FROM outbox_events ORDER BY created_at, event_type`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []outboxRow
	for rows.Next() {
		var r outboxRow
		if err := rows.Scan(&r.eventType, &r.aggregate, &r.payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestPostgresCreateStoresBlockerAuditAndEvent(t *testing.T) {
	pool := dbtest.New(t)
	repo := blockers.NewPostgresRepository(pool)
	s := seed(t, pool)
	agent := uuid.New()
	conv := seedConversation(t, pool, s, &s.project)

	b, err := repo.Create(t.Context(), blockers.NewBlocker{
		ProjectID: s.project, ConversationID: &conv, Title: "Staging is down", Description: "502s",
		RaisedBy: blockers.Actor{Kind: blockers.ActorAgent, ID: agent},
	})
	if err != nil {
		t.Fatal(err)
	}
	if b.WorkspaceID != s.ws || b.Status != blockers.StatusOpen || b.RaisedBy.ID != agent || b.ConversationID == nil || *b.ConversationID != conv {
		t.Errorf("blocker = %+v", b)
	}

	events := outbox(t, pool)
	if len(events) != 1 || events[0].eventType != "blocker.created" || events[0].aggregate != b.ID {
		t.Fatalf("outbox = %+v, want one blocker.created for the blocker", events)
	}
	env, err := validate.Event(events[0].payload)
	if err != nil {
		t.Fatalf("event does not match its schema: %v", err)
	}
	var data map[string]any
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data["blocker_id"] != b.ID.String() || data["project_id"] != s.project.String() || data["title"] != nil {
		t.Errorf("event data = %v, want ids only", data)
	}

	var actorType, action string
	if err := pool.QueryRow(t.Context(), `SELECT actor_type, action FROM audit_logs WHERE resource_id = $1`, b.ID).Scan(&actorType, &action); err != nil {
		t.Fatal(err)
	}
	if actorType != "agent" || action != "blocker.raised" {
		t.Errorf("audit = %s %s", actorType, action)
	}
}

func TestPostgresCreateRejects(t *testing.T) {
	pool := dbtest.New(t)
	repo := blockers.NewPostgresRepository(pool)
	s := seed(t, pool)
	other := seed(t, pool)
	actor := blockers.Actor{Kind: blockers.ActorUser, ID: s.user}

	convElsewhere := seedConversation(t, pool, other, &other.project)
	convWorkspaceWide := seedConversation(t, pool, s, nil)
	for name, n := range map[string]blockers.NewBlocker{
		"conversation of another project": {ProjectID: s.project, ConversationID: &convElsewhere, Title: "x", RaisedBy: actor},
		"workspace-wide conversation":     {ProjectID: s.project, ConversationID: &convWorkspaceWide, Title: "x", RaisedBy: actor},
	} {
		if _, err := repo.Create(t.Context(), n); !errors.Is(err, blockers.ErrConversationNotInProject) {
			t.Errorf("%s: err = %v, want ErrConversationNotInProject", name, err)
		}
	}
	if _, err := repo.Create(t.Context(), blockers.NewBlocker{ProjectID: uuid.New(), Title: "x", RaisedBy: actor}); !errors.Is(err, blockers.ErrProjectNotFound) {
		t.Errorf("unknown project: err = %v, want ErrProjectNotFound", err)
	}
	if n := len(outbox(t, pool)); n != 0 {
		t.Errorf("%d outbox rows after rejected creates, want 0", n)
	}
}

func TestPostgresResolveEmitsOneEvent(t *testing.T) {
	pool := dbtest.New(t)
	repo := blockers.NewPostgresRepository(pool)
	s := seed(t, pool)
	b, err := repo.Create(t.Context(), blockers.NewBlocker{ProjectID: s.project, Title: "x", RaisedBy: blockers.Actor{Kind: blockers.ActorUser, ID: s.user}})
	if err != nil {
		t.Fatal(err)
	}
	resolver := blockers.Actor{Kind: blockers.ActorUser, ID: uuid.New()}

	got, resolved, err := repo.Resolve(t.Context(), b.ID, resolver, "fixed")
	if err != nil || !resolved || got.Status != blockers.StatusResolved || got.Resolution != "fixed" || got.ResolvedBy == nil || got.ResolvedBy.ID != resolver.ID || got.ResolvedAt == nil {
		t.Fatalf("resolve = %+v, %v, %v", got, resolved, err)
	}
	again, resolved, err := repo.Resolve(t.Context(), b.ID, blockers.Actor{Kind: blockers.ActorAgent, ID: uuid.New()}, "other")
	if err != nil || resolved || again.Resolution != "fixed" || again.ResolvedBy.ID != resolver.ID {
		t.Fatalf("retry = %+v, %v, %v; want the original", again, resolved, err)
	}

	var types []string
	for _, e := range outbox(t, pool) {
		types = append(types, e.eventType)
		if e.eventType == "blocker.resolved" {
			if _, err := validate.Event(e.payload); err != nil {
				t.Errorf("blocker.resolved does not match its schema: %v", err)
			}
		}
	}
	if len(types) != 2 || types[0] != "blocker.created" || types[1] != "blocker.resolved" {
		t.Errorf("events = %v, want created then one resolved", types)
	}
	if _, _, err := repo.Resolve(t.Context(), uuid.New(), resolver, ""); !errors.Is(err, blockers.ErrNotFound) {
		t.Errorf("unknown blocker: err = %v", err)
	}
}

func TestPostgresListPagesNewestFirstAndFiltersStatus(t *testing.T) {
	pool := dbtest.New(t)
	repo := blockers.NewPostgresRepository(pool)
	s := seed(t, pool)
	actor := blockers.Actor{Kind: blockers.ActorUser, ID: s.user}
	var ids []uuid.UUID
	for range 3 {
		b, err := repo.Create(t.Context(), blockers.NewBlocker{ProjectID: s.project, Title: "x", RaisedBy: actor})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, b.ID)
	}
	if _, _, err := repo.Resolve(t.Context(), ids[0], actor, ""); err != nil {
		t.Fatal(err)
	}

	p1, err := repo.List(t.Context(), blockers.ListFilter{ProjectID: s.project, Limit: 2})
	if err != nil || len(p1) != 2 || p1[0].ID != ids[2] || p1[1].ID != ids[1] {
		t.Fatalf("page 1 = %+v, %v", p1, err)
	}
	p2, err := repo.List(t.Context(), blockers.ListFilter{ProjectID: s.project, Limit: 2, After: &blockers.Cursor{CreatedAt: p1[1].CreatedAt, ID: p1[1].ID}})
	if err != nil || len(p2) != 1 || p2[0].ID != ids[0] {
		t.Fatalf("page 2 = %+v, %v", p2, err)
	}
	open, err := repo.List(t.Context(), blockers.ListFilter{ProjectID: s.project, Status: blockers.StatusOpen, Limit: 10})
	if err != nil || len(open) != 2 {
		t.Fatalf("open = %+v, %v", open, err)
	}
	got, err := repo.Get(t.Context(), ids[1])
	if err != nil || got.ID != ids[1] {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if _, err := repo.Get(t.Context(), uuid.New()); !errors.Is(err, blockers.ErrNotFound) {
		t.Errorf("unknown: err = %v", err)
	}
}
