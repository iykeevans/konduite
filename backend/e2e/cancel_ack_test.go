//go:build integration

package e2e_test

import (
	"net/http"
	"runtime"
	"testing"
	"time"

	"github.com/iykeevans/konduite/packages/contracts"
)

// cancelAcked reports whether the server has recorded the ack of a cancel.
func (s *stack) cancelAcked(id string) bool {
	s.t.Helper()
	return s.countRows(`SELECT count(*) FROM execution_cancels WHERE id = $1 AND acked_at IS NOT NULL`, id) == 1
}

// awaitAck waits for the runtime to send the ack for frameID.
func (c *runtimeClient) awaitAck(frameID string) {
	c.s.t.Helper()
	for {
		if got := await(c.s.t, c.acked, c.name+" to ack "+frameID); got == frameID {
			return
		}
	}
}

// TestCancelIsAckedOnlyAfterTheAdapterStopsEvenWhenTheRuntimeDropsFirst covers
// the window the ack-before-dispatch rule left open. The cancel reaches a runtime
// whose adapter is slow to stop, and the connection drops before it has stopped.
// The server keeps the cancel unacked and resends it on reconnect; the runtime
// stops the adapter once, acks only then, and the run ends cancelled.
func TestCancelIsAckedOnlyAfterTheAdapterStopsEvenWhenTheRuntimeDropsFirst(t *testing.T) {
	s := newStack(t)
	r := s.blockingRuntime("runtime-ack-after-stop")
	blk := r.client.rtm.Blocking()
	release := blk.GateStops()
	t.Cleanup(release)
	conv := s.conversation(r.agent)

	msg, code := s.post("alice", conv, "k-ack-after", "work until I stop you")
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("post = %d", code)
	}
	r.client.nextFrame()
	exec, _ := s.executionFor(msg.ID, r.agent)
	s.awaitStatus(exec, contracts.AgentExecutionUpdatedStatusRunning)

	s.cancelRun(exec.String())
	s.awaitStatus(exec, contracts.AgentExecutionUpdatedStatusCancelled)
	cancelID := await(t, r.client.cancels, "the cancel frame to arrive")

	r.client.crash()
	if got := blk.Cancels(); got != 0 {
		t.Fatalf("adapter stopped %d times before it was released, want 0", got)
	}
	if s.cancelAcked(cancelID) {
		t.Fatal("the server saw an ack for a cancel whose adapter had not stopped")
	}

	r.client.connect()
	if again := await(t, r.client.cancels, "the cancel to be resent"); again != cancelID {
		t.Fatalf("resent cancel has frame id %s, want %s", again, cancelID)
	}
	release()
	await(t, blk.Stopped(), "the adapter to stop")
	r.client.awaitAck(cancelID)

	// The server records an ack when its read loop reaches the frame, and no
	// event marks that, so this one check waits on the row under a deadline.
	deadline := time.Now().Add(waitFor)
	for !s.cancelAcked(cancelID) {
		if time.Now().After(deadline) {
			t.Fatal("the server never recorded the cancel's ack")
		}
		runtime.Gosched()
	}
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
