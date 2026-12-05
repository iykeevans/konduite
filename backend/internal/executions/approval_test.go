package executions

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// fakeAuthz stands in for authz.Can. role is the caller's workspace role:
// "owner", "member" (no approval right) or "none" (not a member).
type fakeAuthz struct {
	role string
}

func (a *fakeAuthz) Can(_ context.Context, p auth.Principal, action authz.Action, _ authz.Resource) error {
	if p.Kind != auth.KindUser || a.role == "none" {
		return errs.NotFound("workspace not found")
	}
	if action == authz.ActionApproveExecution && a.role != "owner" {
		return errs.Forbidden("you do not have permission to do this")
	}
	return nil
}

func TestStartWaitsForApprovalByDefault(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
	if e.Status != StatusAwaitingApproval {
		t.Fatalf("status = %q, want awaiting_approval", e.Status)
	}
	events, _ := f.repo.Events(context.Background(), e.ID, 0, 10)
	if len(events) != 1 || events[0].To != StatusAwaitingApproval || events[0].From != nil {
		t.Fatalf("creation event = %+v, want one row to awaiting_approval", events)
	}
}

func TestStartStaysOnApprovalWhileTheRuntimeModeIsUnreported(t *testing.T) {
	// The runtime's local mode never reaches the server yet, so the effective
	// mode is required even when the workspace opted out (fail closed).
	f := newFixture(t, "contribute")
	f.repo.mode = ModeAuto
	e := f.start(t)
	if e.Status != StatusAwaitingApproval {
		t.Fatalf("status = %q, want awaiting_approval", e.Status)
	}
}

func TestApproveReleasesAWaitingRun(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
	got, err := f.svc.Approve(context.Background(), f.user, e.ID)
	if err != nil {
		t.Fatalf("Approve() error = %v", err)
	}
	if got.Status != StatusQueued {
		t.Fatalf("status = %q, want queued", got.Status)
	}
	if len(f.repo.decisions) != 1 || f.repo.decisions[0] != "approval.granted" {
		t.Fatalf("audit kinds = %v, want [approval.granted]", f.repo.decisions)
	}
}

func TestDenyCancelsAWaitingRun(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
	got, err := f.svc.Deny(context.Background(), f.user, e.ID)
	if err != nil {
		t.Fatalf("Deny() error = %v", err)
	}
	if got.Status != StatusCancelled {
		t.Fatalf("status = %q, want cancelled", got.Status)
	}
	if len(f.repo.decisions) != 1 || f.repo.decisions[0] != "approval.denied" {
		t.Fatalf("audit kinds = %v, want [approval.denied]", f.repo.decisions)
	}
}

func TestRepeatedDecisionIsANoOpWithoutASecondAuditRow(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
	if _, err := f.svc.Approve(context.Background(), f.user, e.ID); err != nil {
		t.Fatalf("first Approve() error = %v", err)
	}
	got, err := f.svc.Approve(context.Background(), f.user, e.ID)
	if err != nil {
		t.Fatalf("second Approve() error = %v", err)
	}
	if got.Status != StatusQueued {
		t.Fatalf("status = %q, want queued", got.Status)
	}
	if len(f.repo.decisions) != 1 {
		t.Fatalf("audit rows = %v, want one", f.repo.decisions)
	}
}

func TestDecisionsRefuseOppositeAndFinishedStates(t *testing.T) {
	tests := []struct {
		name  string
		first func(*Service, context.Context, auth.Principal, uuid.UUID) (Execution, error)
		then  func(*Service, context.Context, auth.Principal, uuid.UUID) (Execution, error)
	}{
		{"approve after deny", (*Service).Deny, (*Service).Approve},
		{"deny after approve", (*Service).Approve, (*Service).Deny},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, "contribute")
			e := f.start(t)
			if _, err := tt.first(f.svc, context.Background(), f.user, e.ID); err != nil {
				t.Fatalf("first decision error = %v", err)
			}
			_, err := tt.then(f.svc, context.Background(), f.user, e.ID)
			wantKind(t, err, errs.KindConflict)
		})
	}
}

func TestDecisionAuthorization(t *testing.T) {
	tests := []struct {
		name      string
		role      string
		principal string
		access    string
		wantKind  errs.Kind
	}{
		{"owner approves", "owner", "user", "contribute", ""},
		{"member without the right is refused", "member", "user", "contribute", errs.KindForbidden},
		{"non-member looks missing", "none", "user", "contribute", errs.KindNotFound},
		{"hidden conversation looks missing", "owner", "user", "hidden", errs.KindNotFound},
		{"agent principal looks missing", "owner", "agent", "contribute", errs.KindNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, "contribute")
			e := f.start(t)
			f.access = tt.access
			f.az.role = tt.role
			p := f.user
			if tt.principal == "agent" {
				p = auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
			}
			_, err := f.svc.Approve(context.Background(), p, e.ID)
			if tt.wantKind == "" {
				if err != nil {
					t.Fatalf("Approve() error = %v", err)
				}
				return
			}
			wantKind(t, err, tt.wantKind)
			if len(f.repo.decisions) != 0 {
				t.Fatalf("refused decision wrote audit rows: %v", f.repo.decisions)
			}
		})
	}
}

func TestDecideUnknownIsNotFound(t *testing.T) {
	f := newFixture(t, "contribute")
	_, err := f.svc.Approve(context.Background(), f.user, uuid.New())
	wantKind(t, err, errs.KindNotFound)
	_, err = f.svc.Deny(context.Background(), f.user, uuid.New())
	wantKind(t, err, errs.KindNotFound)
}
