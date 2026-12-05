//go:build integration

package e2e_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/packages/contracts"
)

// restart models the runtime process dying mid-run and a new one starting:
// the first runtime is crashed (connection dropped, inbox closed, the run never
// reports an outcome) and a new runtime with the same identity connects. With
// keepState the new process opens the old inbox file; without it, it starts
// with an empty one, as after a reinstall.
func (c *runtimeClient) restart(keepState bool) {
	t := c.s.t
	t.Helper()
	old := c.rtm
	old.Crash()
	await(t, old.Disconnected(), c.name+" connection to end")
	if !keepState {
		c.inboxPath = ""
	}
	c.rtm = nil
	c.connect()
}

func (s *stack) failureReason(exec string) string {
	s.t.Helper()
	var reason *string
	if err := s.pool.QueryRow(s.t.Context(), `SELECT failure_reason FROM agent_executions WHERE id = $1`, exec).Scan(&reason); err != nil {
		s.t.Fatal(err)
	}
	if reason == nil {
		return ""
	}
	return *reason
}

// runningRun posts a message to a blocking runtime's agent and returns once the
// run is running on the server.
func (s *stack) runningRun(r *registered, key string) (msgID, execID string) {
	s.t.Helper()
	conv := s.conversation(r.agent)
	msg, code := s.post("alice", conv, key, "work until the process dies")
	if code != http.StatusCreated && code != http.StatusOK {
		s.t.Fatalf("post = %d", code)
	}
	r.client.nextFrame()
	exec, _ := s.executionFor(msg.ID, r.agent)
	s.awaitStatus(exec, contracts.AgentExecutionUpdatedStatusRunning)
	return msg.ID.String(), exec.String()
}

// TestARunLostWithItsRuntimeStateEndsFailedRuntimeLost covers a runtime that
// comes back with no record of what it ran: the server learns from the
// reconcile frame that the run is gone and fails it.
func TestARunLostWithItsRuntimeStateEndsFailedRuntimeLost(t *testing.T) {
	s := newStack(t)
	r := s.blockingRuntime("runtime-fresh")
	_, exec := s.runningRun(r, "k-fresh")

	r.client.restart(false)

	id := uuid.MustParse(exec)
	s.awaitStatus(id, contracts.AgentExecutionUpdatedStatusFailed)
	if got := s.failureReason(exec); got != "runtime_lost" {
		t.Fatalf("failure_reason = %q, want runtime_lost", got)
	}
}

// TestARunLostToARestartEndsFailedRuntimeRestarted covers a runtime that kept
// its inbox: the new process reports precisely which run the crash cost it.
func TestARunLostToARestartEndsFailedRuntimeRestarted(t *testing.T) {
	s := newStack(t)
	r := s.blockingRuntime("runtime-restart")
	msgID, exec := s.runningRun(r, "k-restart")

	r.client.restart(true)

	s.awaitStatus(uuid.MustParse(exec), contracts.AgentExecutionUpdatedStatusFailed)
	if got := s.failureReason(exec); got != "runtime_restarted" {
		t.Fatalf("failure_reason = %q, want runtime_restarted", got)
	}
	if got := r.client.rtm.Blocking().Starts(msgID); got != 0 {
		t.Fatalf("the new process started the lost run %d times, want 0", got)
	}
}

// TestAReconnectOfALiveRuntimeKeepsItsRunRunning covers the other side: a run
// the runtime still has is untouched by the reconcile of a plain reconnect, so
// a later cancel still reaches it.
func TestAReconnectOfALiveRuntimeKeepsItsRunRunning(t *testing.T) {
	s := newStack(t)
	r := s.blockingRuntime("runtime-live")
	msgID, exec := s.runningRun(r, "k-live")

	r.client.crash()
	r.client.connect()

	s.cancelRun(exec)
	s.awaitStatus(uuid.MustParse(exec), contracts.AgentExecutionUpdatedStatusCancelled)
	await(t, r.client.rtm.Blocking().Stopped(), "the adapter to stop")
	if got := r.client.rtm.Blocking().Starts(msgID); got != 1 {
		t.Fatalf("adapter started %d times, want 1", got)
	}
	if got := s.failureReason(exec); got != "" {
		t.Fatalf("failure_reason = %q, want none: the run was never lost", got)
	}
}
