//go:build integration

package executions_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/executions"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func TestReportStatusDrivesTheStateMachineAndIsIdempotent(t *testing.T) {
	tests := []struct {
		name        string
		start       executions.Status
		reports     []executions.Status
		want        executions.Status
		wantHistory []executions.Status
	}{
		{"queued to running", executions.StatusQueued, []executions.Status{executions.StatusRunning}, executions.StatusRunning,
			[]executions.Status{executions.StatusQueued, executions.StatusRunning}},
		{"running then succeeded", executions.StatusQueued, []executions.Status{executions.StatusRunning, executions.StatusSucceeded}, executions.StatusSucceeded,
			[]executions.Status{executions.StatusQueued, executions.StatusRunning, executions.StatusSucceeded}},
		{"a resent report changes nothing", executions.StatusQueued, []executions.Status{executions.StatusRunning, executions.StatusRunning, executions.StatusFailed, executions.StatusFailed}, executions.StatusFailed,
			[]executions.Status{executions.StatusQueued, executions.StatusRunning, executions.StatusFailed}},
		{"a lost running report passes through running", executions.StatusQueued, []executions.Status{executions.StatusSucceeded}, executions.StatusSucceeded,
			[]executions.Status{executions.StatusQueued, executions.StatusRunning, executions.StatusSucceeded}},
		{"a finished run ignores a late running report", executions.StatusQueued, []executions.Status{executions.StatusRunning, executions.StatusCancelled, executions.StatusRunning, executions.StatusSucceeded}, executions.StatusCancelled,
			[]executions.Status{executions.StatusQueued, executions.StatusRunning, executions.StatusCancelled}},
		{"a run awaiting approval cannot be reported running", executions.StatusAwaitingApproval, []executions.Status{executions.StatusRunning, executions.StatusSucceeded}, executions.StatusAwaitingApproval,
			[]executions.Status{executions.StatusAwaitingApproval}},
		{"an expired hold is reported cancelled", executions.StatusAwaitingApproval, []executions.Status{executions.StatusCancelled}, executions.StatusCancelled,
			[]executions.Status{executions.StatusAwaitingApproval, executions.StatusCancelled}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pool := dbtest.New(t)
			repo := executions.NewPostgresRepository(pool)
			f := seed(t, pool)
			n := newExecution(f)
			n.Status = tc.start
			e, _, err := repo.Start(t.Context(), n)
			if err != nil {
				t.Fatal(err)
			}
			runtimeID, _, err := repo.AgentRuntime(t.Context(), f.agent)
			if err != nil {
				t.Fatal(err)
			}
			for _, to := range tc.reports {
				if _, err := repo.ReportStatus(t.Context(), runtimeID, f.message.ID, f.agent, to, ""); err != nil {
					t.Fatalf("report %s: %v", to, err)
				}
			}
			got, err := repo.Get(t.Context(), e.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != tc.want {
				t.Fatalf("status = %s, want %s", got.Status, tc.want)
			}
			history, err := repo.Events(t.Context(), e.ID, 0, 50)
			if err != nil {
				t.Fatal(err)
			}
			var seen []executions.Status
			for _, h := range history {
				seen = append(seen, h.To)
			}
			if len(seen) != len(tc.wantHistory) {
				t.Fatalf("history = %v, want %v", seen, tc.wantHistory)
			}
			for i := range seen {
				if seen[i] != tc.wantHistory[i] {
					t.Fatalf("history = %v, want %v", seen, tc.wantHistory)
				}
			}
		})
	}
}

func TestReportStatusWritesUpdatedEventsAndRefusesAnotherRuntime(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	if _, _, err := repo.Start(t.Context(), newExecution(f)); err != nil {
		t.Fatal(err)
	}
	runtimeID, _, err := repo.AgentRuntime(t.Context(), f.agent)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := repo.ReportStatus(t.Context(), uuid.New(), f.message.ID, f.agent, executions.StatusRunning, ""); !errors.Is(err, executions.ErrNotFound) {
		t.Fatalf("report from another runtime = %v, want ErrNotFound", err)
	}
	if _, err := repo.ReportStatus(t.Context(), runtimeID, uuid.New(), f.agent, executions.StatusRunning, ""); !errors.Is(err, executions.ErrNotFound) {
		t.Fatalf("report for an unknown run = %v, want ErrNotFound", err)
	}

	r, err := repo.ReportStatus(t.Context(), runtimeID, f.message.ID, f.agent, executions.StatusRunning, "")
	if err != nil || !r.Changed || r.From != executions.StatusQueued || r.Execution.StartedAt == nil {
		t.Fatalf("report = %+v, %v; want a change from queued with started_at set", r, err)
	}
	r, err = repo.ReportStatus(t.Context(), runtimeID, f.message.ID, f.agent, executions.StatusRunning, "")
	if err != nil || r.Changed {
		t.Fatalf("repeat report = %+v, %v; want no change", r, err)
	}
	if got := outboxTypes(t, pool); len(got) != 2 || got[1] != "agent_execution.updated" {
		t.Fatalf("outbox = %v, want created then one updated", got)
	}
}
