//go:build integration

package executions_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/executions"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func TestListFiltersByWhatTheViewerMaySee(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	ctx := t.Context()

	var project, projectConv uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'Apollo', $2) RETURNING id`,
		f.workspace, f.owner).Scan(&project); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO conversations (workspace_id, project_id, created_by) VALUES ($1, $2, $3) RETURNING id`,
		f.workspace, project, f.owner).Scan(&projectConv); err != nil {
		t.Fatal(err)
	}
	projectMsg, _, err := messages.NewPostgresRepository(pool).Append(ctx, messages.NewMessage{
		ConversationID: projectConv,
		Sender:         messages.Sender{Kind: conversations.KindUser, ID: f.owner},
		IdempotencyKey: "task-2",
		Type:           messages.TypeTask,
		Content:        "project work",
	})
	if err != nil {
		t.Fatal(err)
	}

	admin, member, outsider := uuid.New(), uuid.New(), uuid.New()
	for user, role := range map[uuid.UUID]string{admin: "admin", outsider: "developer", member: "developer"} {
		if _, err := pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`, f.workspace, user, role); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'contributor')`, project, member); err != nil {
		t.Fatal(err)
	}

	plain, _, err := repo.Start(ctx, newExecution(f))
	if err != nil {
		t.Fatal(err)
	}
	pn := newExecution(f)
	pn.ProjectID, pn.ConversationID, pn.MessageID = &project, projectConv, projectMsg.ID
	scoped, _, err := repo.Start(ctx, pn)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := repo.Transition(ctx, scoped.ID, executions.StatusCancelled); err != nil {
		t.Fatal(err)
	}

	list := func(f executions.ListFilter) []executions.Execution {
		t.Helper()
		got, err := repo.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	ids := func(es []executions.Execution) []uuid.UUID {
		out := make([]uuid.UUID, 0, len(es))
		for _, e := range es {
			out = append(out, e.ID)
		}
		return out
	}
	base := executions.ListFilter{WorkspaceID: f.workspace, Limit: 10}

	tests := []struct {
		name   string
		mutate func(*executions.ListFilter)
		want   []uuid.UUID
	}{
		{"admin sees both, newest first", func(l *executions.ListFilter) { l.ViewerID = admin }, []uuid.UUID{scoped.ID, plain.ID}},
		{"project member sees both", func(l *executions.ListFilter) { l.ViewerID = member }, []uuid.UUID{scoped.ID, plain.ID}},
		{"outsider sees only the workspace run", func(l *executions.ListFilter) { l.ViewerID = outsider }, []uuid.UUID{plain.ID}},
		{"project filter", func(l *executions.ListFilter) { l.ViewerID = admin; l.ProjectID = &project }, []uuid.UUID{scoped.ID}},
		{"outsider project filter is empty", func(l *executions.ListFilter) { l.ViewerID = outsider; l.ProjectID = &project }, []uuid.UUID{}},
		{"status filter", func(l *executions.ListFilter) {
			s := executions.StatusCancelled
			l.ViewerID, l.Status = admin, &s
		}, []uuid.UUID{scoped.ID}},
		{"agent filter", func(l *executions.ListFilter) { l.ViewerID = admin; l.AgentID = &f.agent }, []uuid.UUID{scoped.ID, plain.ID}},
		{"other workspace is empty", func(l *executions.ListFilter) { l.ViewerID = admin; l.WorkspaceID = uuid.New() }, []uuid.UUID{}},
		{"keyset cursor", func(l *executions.ListFilter) {
			l.ViewerID = admin
			l.After = &executions.Position{CreatedAt: scoped.CreatedAt, ID: scoped.ID}
		}, []uuid.UUID{plain.ID}},
		{"limit", func(l *executions.ListFilter) { l.ViewerID = admin; l.Limit = 1 }, []uuid.UUID{scoped.ID}},
	}
	if !scoped.CreatedAt.After(plain.CreatedAt) {
		t.Fatalf("setup: scoped %s not newer than plain %s", scoped.CreatedAt.Format(time.RFC3339Nano), plain.CreatedAt.Format(time.RFC3339Nano))
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := base
			tt.mutate(&l)
			got := ids(list(l))
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("got %v, want %v", got, tt.want)
				}
			}
		})
	}
}
