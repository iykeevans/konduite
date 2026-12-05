//go:build integration

package e2e_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/runtimetest"
)

// requireApproval puts the workspace and the runtime in approval-first mode,
// the default (ADR-009). The base gate cases opt out of it on both sides.
func (s *stack) requireApproval(rts ...*registered) {
	s.t.Helper()
	if _, err := s.pool.Exec(s.t.Context(), `DELETE FROM execution_policies WHERE workspace_id = $1`, s.workspace); err != nil {
		s.t.Fatal(err)
	}
	for _, r := range rts {
		r.client.approval = runtimetest.ModeRequired
	}
}

// executionFor returns the run the server recorded for the message and agent,
// and its status.
func (s *stack) executionFor(msg, agent uuid.UUID) (uuid.UUID, string) {
	s.t.Helper()
	var id uuid.UUID
	var status string
	if err := s.pool.QueryRow(s.t.Context(),
		`SELECT id, status FROM agent_executions WHERE message_id = $1 AND agent_id = $2`, msg, agent).Scan(&id, &status); err != nil {
		s.t.Fatalf("no execution for message %s and agent %s: %v", msg, agent, err)
	}
	return id, status
}

// awaitStatus reads agent_execution.updated events off the bus until the run
// reaches want, and returns the statuses seen on the way.
func (s *stack) awaitStatus(execution uuid.UUID, want contracts.AgentExecutionUpdatedStatus) []contracts.AgentExecutionUpdatedStatus {
	s.t.Helper()
	var seen []contracts.AgentExecutionUpdatedStatus
	for {
		ev := await(s.t, s.updates, "agent_execution.updated to "+string(want))
		if ev.ExecutionID != execution.String() {
			continue
		}
		seen = append(seen, ev.Status)
		if ev.Status == want {
			return seen
		}
	}
}

// requiredRuntime registers and connects a runtime in required mode.
func (s *stack) requiredRuntime(name string) *registered {
	s.t.Helper()
	r := s.register(name)
	r.client.approval = runtimetest.ModeRequired
	r.client.connect()
	r.agent = s.agentID(r)
	return r
}

// TestTextMessageInRequiredModeRunsOnceAfterAnApprovalThroughTheAPI is the
// default configuration end to end: a plain message to an agent is held by its
// runtime, the server holds a run for an owner to approve, and the approval
// releases it exactly once and moves the server's run to succeeded.
func TestTextMessageInRequiredModeRunsOnceAfterAnApprovalThroughTheAPI(t *testing.T) {
	s := newStack(t)
	s.requireApproval()
	b := s.requiredRuntime("runtime-b")
	conv := s.conversation(b.agent)

	msg, code := s.post("alice", conv, "k1", "please run")
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("post = %d", code)
	}
	b.client.nextFrame()
	if err := b.client.rtm.Quiesce(within(t)); err != nil {
		t.Fatal(err)
	}
	if got := len(b.client.rtm.Held()); got != 1 {
		t.Fatalf("runtime holds %d runs, want 1", got)
	}
	if got := b.client.invocations(msg.ID); got != 0 {
		t.Fatalf("the adapter ran %d times before any approval", got)
	}
	exec, status := s.executionFor(msg.ID, b.agent)
	if status != "awaiting_approval" {
		t.Fatalf("server run is %s, want awaiting_approval", status)
	}

	// bob is a developer: only an owner or admin may approve.
	if code := s.api("bob", http.MethodPost, "/executions/"+exec.String()+"/approve", nil, nil, nil); code != http.StatusForbidden {
		t.Fatalf("approve as a developer = %d, want 403", code)
	}
	if got := b.client.invocations(msg.ID); got != 0 {
		t.Fatalf("a refused approval ran the adapter %d times", got)
	}

	s.api("alice", http.MethodPost, "/executions/"+exec.String()+"/approve", nil, nil, &struct{}{})
	await(t, b.client.decided, "the decision frame")
	seen := s.awaitStatus(exec, contracts.AgentExecutionUpdatedStatusSucceeded)
	if got := b.client.invocations(msg.ID); got != 1 {
		t.Fatalf("invocations = %d, want exactly 1", got)
	}
	want := []contracts.AgentExecutionUpdatedStatus{
		contracts.AgentExecutionUpdatedStatusQueued,
		contracts.AgentExecutionUpdatedStatusRunning,
		contracts.AgentExecutionUpdatedStatusSucceeded,
	}
	if len(seen) != len(want) || seen[0] != want[0] || seen[1] != want[1] || seen[2] != want[2] {
		t.Fatalf("execution moved through %v, want %v", seen, want)
	}
	if got := len(b.client.rtm.Held()); got != 0 {
		t.Fatalf("runtime still holds %d runs after the approval", got)
	}
}

// TestDenialMeansTheMessageNeverRuns covers the other answer: a denial drops
// the runtime's hold and the server's run is cancelled.
func TestDenialMeansTheMessageNeverRuns(t *testing.T) {
	s := newStack(t)
	s.requireApproval()
	b := s.requiredRuntime("runtime-b")
	conv := s.conversation(b.agent)

	msg, _ := s.post("alice", conv, "k1", "please do not run")
	b.client.nextFrame()
	if err := b.client.rtm.Quiesce(within(t)); err != nil {
		t.Fatal(err)
	}
	exec, _ := s.executionFor(msg.ID, b.agent)

	s.api("alice", http.MethodPost, "/executions/"+exec.String()+"/deny", nil, nil, &struct{}{})
	await(t, b.client.decided, "the decision frame")
	if err := b.client.rtm.Quiesce(within(t)); err != nil {
		t.Fatal(err)
	}
	if got := len(b.client.rtm.Held()); got != 0 {
		t.Fatalf("runtime still holds %d runs after a denial", got)
	}
	if got := b.client.invocations(msg.ID); got != 0 {
		t.Fatalf("a denied message ran %d times", got)
	}
	if _, status := s.executionFor(msg.ID, b.agent); status != "cancelled" {
		t.Fatalf("server run is %s, want cancelled", status)
	}
}

// TestAutoRunIsRecordedAndReportedToTheServer checks the base configuration
// now leaves a record: the run is created queued, the runtime reports it
// running and then succeeded.
func TestAutoRunIsRecordedAndReportedToTheServer(t *testing.T) {
	s := newStack(t)
	b := s.registerConnected("runtime-b")
	conv := s.conversation(b.agent)

	msg, _ := s.post("alice", conv, "k1", "run at once")
	b.client.nextFrame()
	exec, _ := s.executionFor(msg.ID, b.agent)
	seen := s.awaitStatus(exec, contracts.AgentExecutionUpdatedStatusSucceeded)
	if len(seen) != 2 || seen[0] != contracts.AgentExecutionUpdatedStatusRunning {
		t.Fatalf("execution moved through %v, want running then succeeded", seen)
	}
	if got := b.client.invocations(msg.ID); got != 1 {
		t.Fatalf("invocations = %d, want 1", got)
	}
}
