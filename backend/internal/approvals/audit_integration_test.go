//go:build integration

package approvals_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/approvals"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func TestPostgresEveryFinalStatusWritesItsAuditRowAndEvent(t *testing.T) {
	tests := []struct {
		name       string
		to         approvals.Status
		actorType  string
		wantAction string
	}{
		{"denied", approvals.StatusDenied, "user", "approval.denied"},
		{"cancelled", approvals.StatusCancelled, "agent", "approval.cancelled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := dbtest.New(t)
			repo := approvals.NewPostgresRepository(pool)
			ws, project := seedProject(t, pool)
			actor := approvals.Actor{Type: tt.actorType, ID: uuid.New()}
			now := time.Now().UTC()
			r, err := repo.Create(t.Context(), approvals.NewRequest{
				WorkspaceID: ws, ProjectID: project, Kind: "data_export",
				Payload: map[string]string{"target": "secret-destination"}, Requester: actor,
				ExpiresAt: now.Add(approvals.TTL),
			})
			if err != nil {
				t.Fatal(err)
			}

			got, changed, err := repo.Transition(t.Context(), approvals.Transition{ID: r.ID, To: tt.to, Actor: actor, Now: now})
			if err != nil || !changed || got.Status != tt.to {
				t.Fatalf("Transition() = %+v, changed %v, %v; want %s", got, changed, err, tt.to)
			}
			if _, changed, err := repo.Transition(t.Context(), approvals.Transition{ID: r.ID, To: tt.to, Actor: actor, Now: now}); err != nil || changed {
				t.Fatalf("repeat Transition() changed %v, error %v; want no change and no error", changed, err)
			}

			if acts := auditActions(t, pool, r.ID); !slices.Equal(acts, []string{"approval.requested", tt.wantAction}) {
				t.Fatalf("audit actions = %v, want requested then %s once", acts, tt.wantAction)
			}
			var actorType string
			var actorID uuid.UUID
			var metadata string
			if err := pool.QueryRow(t.Context(),
				`SELECT actor_type, actor_id, metadata::text FROM audit_logs WHERE resource_type = 'approval' AND resource_id = $1 AND action = $2`,
				r.ID, tt.wantAction).Scan(&actorType, &actorID, &metadata); err != nil {
				t.Fatal(err)
			}
			if actorType != tt.actorType || actorID != actor.ID {
				t.Fatalf("audit actor = %s %s, want %s %s", actorType, actorID, tt.actorType, actor.ID)
			}
			if strings.Contains(metadata, "secret-destination") || !strings.Contains(metadata, string(tt.to)) {
				t.Fatalf("audit metadata = %s, want the status and no payload", metadata)
			}
			if types := outboxTypes(t, pool); !slices.Contains(types, "approval.decided") {
				t.Fatalf("outbox = %v, want approval.decided", types)
			}
		})
	}
}

func TestPostgresRefusedDecisionWritesNoAuditRow(t *testing.T) {
	pool := dbtest.New(t)
	repo := approvals.NewPostgresRepository(pool)
	ws, project := seedProject(t, pool)
	actor := approvals.Actor{Type: "user", ID: uuid.New()}
	now := time.Now().UTC()
	r, err := repo.Create(t.Context(), approvals.NewRequest{
		WorkspaceID: ws, ProjectID: project, Kind: "external_action", Requester: actor, ExpiresAt: now.Add(approvals.TTL),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.Transition(t.Context(), approvals.Transition{ID: r.ID, To: approvals.StatusDenied, Actor: actor, Now: now}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.Transition(t.Context(), approvals.Transition{ID: r.ID, To: approvals.StatusApproved, Actor: actor, Now: now}); !errors.Is(err, approvals.ErrNotPending) {
		t.Fatalf("approve after deny error = %v, want ErrNotPending", err)
	}
	if acts := auditActions(t, pool, r.ID); !slices.Equal(acts, []string{"approval.requested", "approval.denied"}) {
		t.Fatalf("audit actions = %v, want the refused approve to add nothing", acts)
	}
}
