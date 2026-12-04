//go:build integration

package activity_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/activity"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func TestDefaultSourcesListOnlyTheProjectsMessagesNewestFirstAndPage(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	user := uuid.New()

	var ws, project, other, projConv, otherConv, wsConv uuid.UUID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', 'acme', $1) RETURNING id`, user).Scan(&ws))
	must(pool.QueryRow(ctx, `INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'A', $2) RETURNING id`, ws, user).Scan(&project))
	must(pool.QueryRow(ctx, `INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'B', $2) RETURNING id`, ws, user).Scan(&other))
	must(pool.QueryRow(ctx, `INSERT INTO conversations (workspace_id, project_id, created_by) VALUES ($1, $2, $3) RETURNING id`, ws, project, user).Scan(&projConv))
	must(pool.QueryRow(ctx, `INSERT INTO conversations (workspace_id, project_id, created_by) VALUES ($1, $2, $3) RETURNING id`, ws, other, user).Scan(&otherConv))
	must(pool.QueryRow(ctx, `INSERT INTO conversations (workspace_id, created_by) VALUES ($1, $2) RETURNING id`, ws, user).Scan(&wsConv))

	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	insert := func(conv uuid.UUID, seq int, at time.Time) uuid.UUID {
		var id uuid.UUID
		must(pool.QueryRow(ctx, `INSERT INTO messages (conversation_id, sequence_number, sender_type, sender_id, idempotency_key, content, created_at)
			VALUES ($1, $2, 'user', $3, $4, 'secret body', $5) RETURNING id`, conv, seq, user, uuid.NewString(), at).Scan(&id))
		return id
	}
	var want []uuid.UUID
	for i := range 5 {
		want = append([]uuid.UUID{insert(projConv, i+1, base.Add(time.Duration(i)*time.Second))}, want...)
	}
	insert(otherConv, 1, base)
	insert(wsConv, 1, base)

	svc := activity.NewService(&stubAuthz{}, activity.DefaultSources(pool)...)
	var got []uuid.UUID
	var pos activity.Position
	for range 5 {
		page, err := svc.List(ctx, caller, project, pos, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range page.Items {
			if it.Kind != activity.KindMessageCreated || it.ActorType != "user" || it.ActorID != user {
				t.Fatalf("item = %+v", it)
			}
			if _, leaked := it.Details["content"]; leaked {
				t.Fatal("message content in feed")
			}
			got = append(got, it.ID)
		}
		if page.Next == nil {
			break
		}
		pos = *page.Next
	}
	if len(got) != len(want) {
		t.Fatalf("got %d items, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("item %d = %v, want %v", i, got[i], want[i])
		}
	}
}
