package integrations

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

const (
	threadRootTS  = "1700000000.000100"
	threadReplyTS = "1700000000.000200"
)

// threadedMessage is a Slack message event. threadTS is empty for a top-level
// message and the root's ts for a reply.
func threadedMessage(text, ts, threadTS string) map[string]any {
	ev := map[string]any{"type": "message", "user": "U1", "channel": "C1", "text": text, "ts": ts}
	if threadTS != "" {
		ev["thread_ts"] = threadTS
	}
	return ev
}

func TestInboundTopLevelMessageRecordsItsSlackTSAsARoot(t *testing.T) {
	f := newInboundFixture(t, ModeMirror)
	id := f.record(t, threadedMessage("hello", threadRootTS, ""))
	if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
		t.Fatalf("Handle = %v", err)
	}
	if len(f.poster.calls) != 1 {
		t.Fatalf("posts = %d, want 1", len(f.poster.calls))
	}
	if f.poster.calls[0].in.ParentID != nil {
		t.Error("top-level message was posted with a parent")
	}
	if len(f.store.recorded) != 1 {
		t.Fatalf("root mappings = %d, want 1", len(f.store.recorded))
	}
	got := f.store.recorded[0]
	if got.integrationID != f.integrationID || got.channelID != "C1" || got.ts != threadRootTS || got.messageID != f.poster.calls[0].returned {
		t.Errorf("root mapping = %+v, want integration %s, channel C1, ts %s, message %s", got, f.integrationID, threadRootTS, f.poster.calls[0].returned)
	}
}

func TestInboundReplyPostsUnderItsRootOnlyWhenTheRootIsInTheChannelConversation(t *testing.T) {
	tests := []struct {
		name string
		// seed decides where the root mapping is put; nil seeds nothing.
		seed func(f inboundFixture) (channel string, conversationID uuid.UUID)
		want bool
	}{
		{
			name: "mapped root in the channel's conversation",
			seed: func(f inboundFixture) (string, uuid.UUID) { return "C1", f.conversationID },
			want: true,
		},
		{
			name: "root in another conversation is not a parent",
			seed: func(inboundFixture) (string, uuid.UUID) { return "C1", uuid.New() },
			want: false,
		},
		{
			name: "root mapped in another channel is not a parent",
			seed: func(f inboundFixture) (string, uuid.UUID) { return "C2", f.conversationID },
			want: false,
		},
		{
			name: "unknown root posts top-level",
			seed: nil,
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newInboundFixture(t, ModeMirror)
			rootMsg := uuid.New()
			if tt.seed != nil {
				channel, conv := tt.seed(f)
				f.store.threads[threadKey{f.integrationID, channel, threadRootTS}] = threadRoot{messageID: rootMsg, conversationID: conv}
			}
			id := f.record(t, threadedMessage("reply", threadReplyTS, threadRootTS))
			if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
				t.Fatalf("Handle = %v", err)
			}
			if len(f.poster.calls) != 1 {
				t.Fatalf("posts = %d, want 1", len(f.poster.calls))
			}
			parent := f.poster.calls[0].in.ParentID
			if tt.want && (parent == nil || *parent != rootMsg) {
				t.Errorf("parent = %v, want %s", parent, rootMsg)
			}
			if !tt.want && parent != nil {
				t.Errorf("parent = %v, want none", *parent)
			}
			if len(f.store.marked) != 1 {
				t.Errorf("marked = %d, want 1: a reply is final either way", len(f.store.marked))
			}
			if len(f.store.recorded) != 0 {
				t.Errorf("a reply recorded %d root mappings, want none", len(f.store.recorded))
			}
		})
	}
}

func TestInboundRetryAfterFailedMarkKeepsOneMessageAndItsRoot(t *testing.T) {
	f := newInboundFixture(t, ModeMirror)
	id := f.record(t, threadedMessage("hello", threadRootTS, ""))
	f.store.markErr = errors.New("db down")
	if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err == nil || nats.IsPermanent(err) {
		t.Fatalf("first Handle = %v, want a transient error", err)
	}
	f.store.markErr = nil
	if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
		t.Fatalf("retry Handle = %v", err)
	}
	if len(f.poster.calls) != 2 {
		t.Fatalf("posts = %d, want 2 (the retry re-enters Post)", len(f.poster.calls))
	}
	first, second := f.poster.calls[0], f.poster.calls[1]
	if first.in.IdempotencyKey != second.in.IdempotencyKey || first.returned != second.returned {
		t.Fatal("retry did not return the original message")
	}
	for _, r := range f.store.recorded {
		if r.messageID != second.returned {
			t.Errorf("root mapped to %s, want the original message %s", r.messageID, second.returned)
		}
	}
}

func TestInboundRootMappingFailureIsTransientAndNotMarked(t *testing.T) {
	f := newInboundFixture(t, ModeMirror)
	id := f.record(t, threadedMessage("hello", threadRootTS, ""))
	f.store.recordErr = errors.New("db down")
	err := f.processor.Handle(t.Context(), deliveryFor(t, id))
	if err == nil || nats.IsPermanent(err) {
		t.Fatalf("Handle = %v, want a transient error", err)
	}
	if len(f.store.marked) != 0 {
		t.Errorf("marked = %d, want 0 so the event is retried", len(f.store.marked))
	}
}

func TestInboundThreadLookupFailureIsTransient(t *testing.T) {
	f := newInboundFixture(t, ModeMirror)
	id := f.record(t, threadedMessage("reply", threadReplyTS, threadRootTS))
	f.store.threadErr = errors.New("db down")
	err := f.processor.Handle(t.Context(), deliveryFor(t, id))
	if err == nil || nats.IsPermanent(err) {
		t.Fatalf("Handle = %v, want a transient error", err)
	}
	if len(f.poster.calls) != 0 {
		t.Errorf("posted %d messages before the thread lookup succeeded, want 0", len(f.poster.calls))
	}
}
