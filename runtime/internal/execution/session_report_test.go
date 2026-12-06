package execution_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/agentmap"
	"github.com/iykeevans/konduite/runtime/internal/execution"
)

type sessionFrames struct {
	mu     sync.Mutex
	frames []contracts.Frame
}

func (s *sessionFrames) send(_ context.Context, f contracts.Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames = append(s.frames, f)
	return nil
}

func (s *sessionFrames) updates(t *testing.T) []contracts.RuntimeSessionUpdated {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []contracts.RuntimeSessionUpdated
	for _, f := range s.frames {
		if f.Type != "runtime.session.updated" {
			t.Fatalf("frame type = %q, want runtime.session.updated", f.Type)
		}
		var u contracts.RuntimeSessionUpdated
		if err := json.Unmarshal(f.Data, &u); err != nil {
			t.Fatal(err)
		}
		out = append(out, u)
	}
	return out
}

func sessionReportDispatcher(a *resumeAdapter, sink *sessionFrames) *execution.Dispatcher {
	return execution.New(execution.Options{
		Resolver:      resolver(agentmap.Agent{ID: known.ID, Provider: fakeProvider, Name: "scribe"}),
		Adapters:      map[execution.Key]adapters.AgentAdapter{{Provider: fakeProvider}: a},
		Mode:          execution.ModeAuto,
		Run:           context.Background(),
		Logger:        discard,
		SessionReport: sink.send,
	})
}

func TestSessionIsReportedActiveAtStartAndIdleAtFinish(t *testing.T) {
	var sink sessionFrames
	d := sessionReportDispatcher(&resumeAdapter{resume: true, returnSess: "sess-9"}, &sink)
	if err := d.Dispatch(context.Background(), deliverTo(t, "f1", "conv-1")); err != nil {
		t.Fatal(err)
	}
	d.Wait()
	got := sink.updates(t)
	if len(got) != 2 {
		t.Fatalf("session frames = %d, want 2", len(got))
	}
	want := []contracts.RuntimeSessionUpdatedStatus{contracts.RuntimeSessionUpdatedStatusActive, contracts.RuntimeSessionUpdatedStatusIdle}
	for i, u := range got {
		if u.Provider != fakeProvider || u.AgentName != "scribe" || u.SessionID != "sess-9" || u.Status != want[i] {
			t.Fatalf("frame %d = %+v, want %s/scribe/sess-9/%s", i, u, fakeProvider, want[i])
		}
	}
}

func TestNoSessionFrameWithoutASessionID(t *testing.T) {
	var sink sessionFrames
	d := sessionReportDispatcher(&resumeAdapter{resume: true, noSession: true}, &sink)
	if err := d.Dispatch(context.Background(), deliverTo(t, "f1", "conv-1")); err != nil {
		t.Fatal(err)
	}
	d.Wait()
	if n := len(sink.updates(t)); n != 0 {
		t.Fatalf("session frames = %d, want 0", n)
	}
}
