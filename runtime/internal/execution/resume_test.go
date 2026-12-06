package execution_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/agentmap"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/execution"
)

const fakeProvider = "fake"

var errSessionGone = errors.New("fake: session gone")

// resumeAdapter records the SessionID of every Start. With failResume set it
// rejects starts that name a session, which is how a stale session looks.
type resumeAdapter struct {
	resume     bool
	failResume bool
	failAll    bool
	mu         sync.Mutex
	starts     []string
	returnSess string
	noSession  bool
}

func (*resumeAdapter) Provider() string { return fakeProvider }
func (*resumeAdapter) Detect(context.Context) (adapters.Detection, error) {
	return adapters.Detection{Installed: true}, nil
}
func (a *resumeAdapter) Capabilities() adapters.Capabilities {
	return adapters.Capabilities{SupportsResume: a.resume}
}

func (a *resumeAdapter) Start(_ context.Context, in adapters.AgentInput) (adapters.ExecutionHandle, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.starts = append(a.starts, in.SessionID)
	if a.failAll || (a.failResume && in.SessionID != "") {
		return nil, errSessionGone
	}
	sess := a.returnSess
	if sess == "" {
		sess = "sess-new"
	}
	if a.noSession {
		sess = ""
	}
	ev := make(chan adapters.ExecutionEvent, 1)
	ev <- adapters.ExecutionEvent{ExecutionID: "exec-1", Seq: 1, Type: adapters.EventCompleted}
	close(ev)
	return &resumeHandle{sess: sess, ev: ev}, nil
}

func (a *resumeAdapter) startedWith() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.starts...)
}

type resumeHandle struct {
	sess string
	ev   chan adapters.ExecutionEvent
}

func (*resumeHandle) ID() string                               { return "exec-1" }
func (h *resumeHandle) SessionID() string                      { return h.sess }
func (h *resumeHandle) Events() <-chan adapters.ExecutionEvent { return h.ev }

func deliverTo(t *testing.T, frameID, conversationID string) contracts.Frame {
	t.Helper()
	f, err := connection.NewFrame("message.deliver", contracts.MessageDeliver{
		MessageID:      "m-" + frameID,
		ConversationID: conversationID,
		MessageType:    contracts.MessageDeliverMessageTypeTask,
		Content:        "do the thing",
		Deliveries: []contracts.DeliveryTarget{{
			DeliveryID:    "d-" + frameID,
			RecipientID:   known.ID,
			RecipientType: contracts.MessageDeliverDeliveriesElemRecipientTypeAgent,
			Approval:      autoStamp(),
		}},
		Sender:         contracts.DeliveredMessageSender{ID: "user-1", Type: contracts.MessageDeliverSenderTypeUser},
		SequenceNumber: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.ID = frameID
	return f
}

func resumeDispatcher(t *testing.T, a *resumeAdapter, store execution.SessionStore) *execution.Dispatcher {
	t.Helper()
	return execution.New(execution.Options{
		Resolver: resolver(agentmap.Agent{ID: known.ID, Provider: fakeProvider, Name: "scribe"}),
		Adapters: map[execution.Key]adapters.AgentAdapter{{Provider: fakeProvider}: a},
		Mode:     execution.ModeAuto,
		Run:      context.Background(),
		Logger:   discard,
		Sessions: store,
	})
}

func TestResumeStartsFromStoredSessionOnlyWhenSupported(t *testing.T) {
	tests := []struct {
		name       string
		resume     bool
		stored     bool
		wantStarts []string
	}{
		{name: "supported with a stored session resumes it", resume: true, stored: true, wantStarts: []string{"sess-old"}},
		{name: "supported with no stored session starts fresh", resume: true, stored: false, wantStarts: []string{""}},
		{name: "unsupported ignores a stored session", resume: false, stored: true, wantStarts: []string{""}},
		{name: "unsupported and nothing stored starts fresh", resume: false, stored: false, wantStarts: []string{""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := execution.NewMemorySessions()
			if tt.stored {
				if err := store.SetSession(context.Background(), "conv-1", known.ID, "sess-old"); err != nil {
					t.Fatal(err)
				}
			}
			a := &resumeAdapter{resume: tt.resume}
			d := resumeDispatcher(t, a, store)
			if err := d.Dispatch(context.Background(), deliverTo(t, "f1", "conv-1")); err != nil {
				t.Fatal(err)
			}
			d.Wait()
			got := a.startedWith()
			if len(got) != 1 || got[0] != tt.wantStarts[0] {
				t.Fatalf("starts = %q, want %q", got, tt.wantStarts)
			}
		})
	}
}

func TestSessionOfAFinishedRunIsRecordedForTheConversation(t *testing.T) {
	store := execution.NewMemorySessions()
	a := &resumeAdapter{resume: true, returnSess: "sess-first"}
	d := resumeDispatcher(t, a, store)
	if err := d.Dispatch(context.Background(), deliverTo(t, "f1", "conv-1")); err != nil {
		t.Fatal(err)
	}
	d.Wait()

	sess, ok, err := store.Session(context.Background(), "conv-1", known.ID)
	if err != nil || !ok || sess != "sess-first" {
		t.Fatalf("stored session = %q ok=%v err=%v, want sess-first", sess, ok, err)
	}

	if err := d.Dispatch(context.Background(), deliverTo(t, "f2", "conv-1")); err != nil {
		t.Fatal(err)
	}
	d.Wait()
	if got := a.startedWith(); len(got) != 2 || got[1] != "sess-first" {
		t.Fatalf("second start = %q, want the recorded session to resume", got)
	}
}

func TestSessionsAreScopedToTheirConversation(t *testing.T) {
	store := execution.NewMemorySessions()
	if err := store.SetSession(context.Background(), "conv-1", known.ID, "sess-old"); err != nil {
		t.Fatal(err)
	}
	a := &resumeAdapter{resume: true}
	d := resumeDispatcher(t, a, store)
	if err := d.Dispatch(context.Background(), deliverTo(t, "f1", "conv-2")); err != nil {
		t.Fatal(err)
	}
	d.Wait()
	if got := a.startedWith(); len(got) != 1 || got[0] != "" {
		t.Fatalf("starts = %q, want a fresh start for another conversation", got)
	}
}

func TestStaleSessionFallsBackToFreshStart(t *testing.T) {
	store := execution.NewMemorySessions()
	if err := store.SetSession(context.Background(), "conv-1", known.ID, "sess-gone"); err != nil {
		t.Fatal(err)
	}
	a := &resumeAdapter{resume: true, failResume: true, returnSess: "sess-fresh"}
	d := resumeDispatcher(t, a, store)
	if err := d.Dispatch(context.Background(), deliverTo(t, "f1", "conv-1")); err != nil {
		t.Fatalf("dispatch = %v, want the fresh fallback to succeed", err)
	}
	d.Wait()
	if got := a.startedWith(); len(got) != 2 || got[0] != "sess-gone" || got[1] != "" {
		t.Fatalf("starts = %q, want resume then fresh", got)
	}
	sess, _, _ := store.Session(context.Background(), "conv-1", known.ID)
	if sess != "sess-fresh" {
		t.Fatalf("stored session = %q, want the fresh one replacing the stale one", sess)
	}
}

func TestFreshStartFailureIsFinal(t *testing.T) {
	store := execution.NewMemorySessions()
	if err := store.SetSession(context.Background(), "conv-1", known.ID, "sess-gone"); err != nil {
		t.Fatal(err)
	}
	a := &resumeAdapter{resume: true, failAll: true}
	d := resumeDispatcher(t, a, store)
	if err := d.Dispatch(context.Background(), deliverTo(t, "f1", "conv-1")); err == nil {
		t.Fatal("dispatch succeeded, want the fresh start's failure")
	}
	if got := a.startedWith(); len(got) != 2 || got[1] != "" {
		t.Fatalf("starts = %q, want one resume attempt then one fresh attempt", got)
	}
}

func TestNoConversationIDSkipsTheStore(t *testing.T) {
	store := execution.NewMemorySessions()
	a := &resumeAdapter{resume: true, returnSess: "sess-x"}
	d := resumeDispatcher(t, a, store)
	if err := d.Dispatch(context.Background(), deliverTo(t, "f1", "")); err != nil {
		t.Fatal(err)
	}
	d.Wait()
	if _, ok, _ := store.Session(context.Background(), "", known.ID); ok {
		t.Fatal("a session was recorded without a conversation id")
	}
}
