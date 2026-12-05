//go:build integration

package e2e_test

import (
	"net/http"
	"testing"

	"github.com/iykeevans/konduite/packages/contracts"
)

// blockingRuntime registers a runtime whose agent runs stay open until they are
// canceled, connects it, and returns it with its agent id.
func (s *stack) blockingRuntime(name string) *registered {
	s.t.Helper()
	r := s.register(name)
	r.client.blocking = true
	r.client.connect()
	r.agent = s.agentID(r)
	return r
}

// cancelRun posts the owner's cancel of the run and checks the server took it.
func (s *stack) cancelRun(exec string) {
	s.t.Helper()
	if code := s.api("alice", http.MethodPost, "/executions/"+exec+"/cancel", nil, nil, &struct{}{}); code != http.StatusOK {
		s.t.Fatalf("cancel = %d, want 200", code)
	}
}

// TestCancelOfARunningRunStopsTheAdapterOnceAndEndsCancelled covers the cancel
// frame end to end: the server cancels a run its runtime is running, the runtime
// stops the adapter exactly once, and the run ends cancelled.
func TestCancelOfARunningRunStopsTheAdapterOnceAndEndsCancelled(t *testing.T) {
	s := newStack(t)
	r := s.blockingRuntime("runtime-cancel")
	conv := s.conversation(r.agent)

	msg, code := s.post("alice", conv, "k-cancel", "work until I stop you")
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("post = %d", code)
	}
	r.client.nextFrame()
	exec, _ := s.executionFor(msg.ID, r.agent)
	s.awaitStatus(exec, contracts.AgentExecutionUpdatedStatusRunning)

	s.cancelRun(exec.String())
	s.awaitStatus(exec, contracts.AgentExecutionUpdatedStatusCancelled)
	await(t, r.client.rtm.Blocking().Stopped(), "the adapter to stop")
	if err := r.client.rtm.Quiesce(within(t)); err != nil {
		t.Fatal(err)
	}

	blk := r.client.rtm.Blocking()
	if got := blk.Starts(msg.ID.String()); got != 1 {
		t.Fatalf("adapter started %d times, want 1", got)
	}
	if got := blk.Cancels(); got != 1 {
		t.Fatalf("adapter stopped %d times, want exactly 1", got)
	}
	if _, status := s.executionFor(msg.ID, r.agent); status != "cancelled" {
		t.Fatalf("run is %s, want cancelled", status)
	}
}

// TestCancelWhileTheRuntimeIsOfflineIsAppliedOnReconnect covers the cancel
// frame's resend: the cancel is recorded while the runtime is disconnected and
// reaches the runtime, which stops its still-running adapter, on reconnect.
func TestCancelWhileTheRuntimeIsOfflineIsAppliedOnReconnect(t *testing.T) {
	s := newStack(t)
	r := s.blockingRuntime("runtime-offline")
	conv := s.conversation(r.agent)

	msg, code := s.post("alice", conv, "k-offline", "work across a drop")
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("post = %d", code)
	}
	r.client.nextFrame()
	exec, _ := s.executionFor(msg.ID, r.agent)
	s.awaitStatus(exec, contracts.AgentExecutionUpdatedStatusRunning)

	r.client.crash()
	s.cancelRun(exec.String())
	if got := r.client.rtm.Blocking().Cancels(); got != 0 {
		t.Fatalf("adapter stopped %d times while the runtime was offline, want 0", got)
	}

	r.client.connect()
	await(t, r.client.rtm.Blocking().Stopped(), "the adapter to stop after reconnect")
	if err := r.client.rtm.Quiesce(within(t)); err != nil {
		t.Fatal(err)
	}
	blk := r.client.rtm.Blocking()
	if got := blk.Starts(msg.ID.String()); got != 1 {
		t.Fatalf("adapter started %d times, want 1", got)
	}
	if got := blk.Cancels(); got != 1 {
		t.Fatalf("adapter stopped %d times, want exactly 1", got)
	}
	if _, status := s.executionFor(msg.ID, r.agent); status != "cancelled" {
		t.Fatalf("run is %s, want cancelled", status)
	}
}
