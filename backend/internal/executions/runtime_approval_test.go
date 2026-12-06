package executions

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

func TestStartQueuesOnlyWhenWorkspaceAndRuntimeBothAllowAuto(t *testing.T) {
	tests := []struct {
		name      string
		workspace Mode
		runtime   Mode
		want      Status
	}{
		{"both auto", ModeAuto, ModeAuto, StatusQueued},
		{"workspace auto, runtime required", ModeAuto, ModeRequired, StatusAwaitingApproval},
		{"workspace required, runtime auto", ModeRequired, ModeAuto, StatusAwaitingApproval},
		{"runtime reported nothing", ModeAuto, "", StatusAwaitingApproval},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, "contribute")
			f.repo.mode = tt.workspace
			f.repo.runtimeMode = tt.runtime
			if e := f.start(t); e.Status != tt.want {
				t.Fatalf("status = %q, want %q", e.Status, tt.want)
			}
		})
	}
}

func TestRuntimeApproveReleasesARunOnItsOwnRuntime(t *testing.T) {
	f := newFixture(t, "contribute")
	rt := RuntimeCaller{RuntimeID: uuid.New(), WorkspaceID: f.workspaceID, OwnerID: f.user.ID}
	f.repo.runtime = rt.RuntimeID
	e := f.start(t)

	got, err := f.svc.RuntimeApprove(context.Background(), rt, e.ID)
	if err != nil {
		t.Fatalf("RuntimeApprove() error = %v", err)
	}
	if got.Status != StatusQueued {
		t.Fatalf("status = %q, want queued", got.Status)
	}
}

func TestRuntimeDecideRefusesAnotherRuntimesRunAsMissing(t *testing.T) {
	f := newFixture(t, "contribute")
	f.repo.runtime = uuid.New()
	e := f.start(t)
	other := RuntimeCaller{RuntimeID: uuid.New(), WorkspaceID: f.workspaceID, OwnerID: f.user.ID}

	_, err := f.svc.RuntimeDeny(context.Background(), other, e.ID)
	wantKind(t, err, errs.KindNotFound)
	if got := f.repo.rows[e.ID].Status; got != StatusAwaitingApproval {
		t.Fatalf("status = %q after a refused deny, want awaiting_approval", got)
	}
}

func TestRuntimeDecideActsAsTheOwnerSoANonApproverIsForbidden(t *testing.T) {
	f := newFixture(t, "contribute")
	rt := RuntimeCaller{RuntimeID: uuid.New(), WorkspaceID: f.workspaceID, OwnerID: f.user.ID}
	f.repo.runtime = rt.RuntimeID
	e := f.start(t)
	f.az.role = "developer"

	_, err := f.svc.RuntimeApprove(context.Background(), rt, e.ID)
	wantKind(t, err, errs.KindForbidden)
}

func TestRuntimeAwaitingListsOnlyRunsWaitingForApproval(t *testing.T) {
	f := newFixture(t, "contribute")
	rt := RuntimeCaller{RuntimeID: uuid.New(), WorkspaceID: f.workspaceID, OwnerID: f.user.ID}
	waiting := f.start(t)
	// A run that started in auto mode is queued, not waiting.
	auto := uuid.New()
	f.repo.rows[auto] = Execution{ID: auto, AgentID: f.agentID, Status: StatusQueued}

	got, err := f.svc.RuntimeAwaiting(context.Background(), rt, 10)
	if err != nil {
		t.Fatalf("RuntimeAwaiting() error = %v", err)
	}
	if len(got) != 1 || got[0].ID != waiting.ID {
		t.Fatalf("awaiting = %+v, want only the first run", got)
	}
}
