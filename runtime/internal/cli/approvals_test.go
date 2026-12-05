package cli

import (
	"strings"
	"testing"

	"github.com/iykeevans/konduite/runtime/internal/auth/authtest"
)

func seedWaitingRun(t *testing.T, e *loginEnv, id string) {
	t.Helper()
	e.srv.SeedRun(authtest.Run{
		ID: id, MessageID: "11111111-1111-4111-8111-111111111111", AgentID: "22222222-2222-4222-8222-222222222222",
		Status: "awaiting_approval", CreatedAt: "2026-12-05T10:00:00Z",
	})
}

func TestApprovalsListShowsRunsWaitingForApproval(t *testing.T) {
	e := newLoginEnv(t)
	if out, err := e.run(t, "login", "--workspace", e.srv.WorkspaceID, "--name", "laptop"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	seedWaitingRun(t, e, "33333333-3333-4333-8333-333333333333")

	out, err := e.run(t, "approvals", "list")
	if err != nil {
		t.Fatalf("list: %v\n%s", err, out)
	}
	if !strings.Contains(out, "33333333-3333-4333-8333-333333333333") {
		t.Errorf("list printed %q, want the waiting run's id", out)
	}
}

func TestApprovalsListWithNothingWaiting(t *testing.T) {
	e := newLoginEnv(t)
	if out, err := e.run(t, "login", "--workspace", e.srv.WorkspaceID, "--name", "laptop"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	out, err := e.run(t, "approvals", "list")
	if err != nil || !strings.Contains(out, "no runs are waiting") {
		t.Errorf("list = %q, %v; want it to say nothing waits", out, err)
	}
}

func TestApprovalsApproveAndDenyDecideTheRun(t *testing.T) {
	const approveID = "44444444-4444-4444-8444-444444444444"
	const denyID = "55555555-5555-4555-8555-555555555555"
	e := newLoginEnv(t)
	if out, err := e.run(t, "login", "--workspace", e.srv.WorkspaceID, "--name", "laptop"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	seedWaitingRun(t, e, approveID)
	seedWaitingRun(t, e, denyID)

	if out, err := e.run(t, "approvals", "approve", approveID); err != nil || !strings.Contains(out, "approved") {
		t.Fatalf("approve: %v\n%s", err, out)
	}
	if out, err := e.run(t, "approvals", "deny", denyID); err != nil || !strings.Contains(out, "denied") {
		t.Fatalf("deny: %v\n%s", err, out)
	}
	statuses := map[string]string{}
	for _, r := range e.srv.Runs() {
		statuses[r.ID] = r.Status
	}
	if statuses[approveID] != "queued" || statuses[denyID] != "cancelled" {
		t.Errorf("statuses = %v, want approve queued and deny cancelled", statuses)
	}
}

func TestApprovalsUnknownRunIsReported(t *testing.T) {
	e := newLoginEnv(t)
	if out, err := e.run(t, "login", "--workspace", e.srv.WorkspaceID, "--name", "laptop"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	if _, err := e.run(t, "approvals", "approve", "66666666-6666-4666-8666-666666666666"); err == nil {
		t.Fatal("approve of an unknown run = nil error, want it reported")
	}
}

func TestApprovalsNeedALogin(t *testing.T) {
	e := newLoginEnv(t)
	for _, args := range [][]string{
		{"approvals", "list"},
		{"approvals", "approve", "77777777-7777-4777-8777-777777777777"},
	} {
		_, err := e.run(t, args...)
		if err == nil || !strings.Contains(err.Error(), "agenthub login") {
			t.Errorf("%v: err = %v, want a hint to log in", args, err)
		}
	}
	if len(e.srv.URLs()) != 0 {
		t.Errorf("called the server without a credential: %v", e.srv.URLs())
	}
}
