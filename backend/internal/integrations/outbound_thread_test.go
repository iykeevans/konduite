package integrations

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

const rootSlackTS = "1700000000.000100"

// platformText is a platform-origin text message, so the outbound mirror
// does not skip it.
var platformText = []byte(`{"source":"platform"}`)

// addMessage stores a platform message in the fake's by-id lookup.
func (f outboundFixture) addMessage(id uuid.UUID, parent *uuid.UUID) {
	f.store.byID[id] = OutboundMessage{ID: id, ConversationID: f.conv, Type: "text", Content: "parent", Metadata: platformText, ParentID: parent}
}

func TestOutboundTopLevelPostRecordsItsSlackTSAsARoot(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: platformText}, "xoxb-secret")
	if err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID)); err != nil {
		t.Fatalf("Handle() = %v", err)
	}
	if len(f.poster.posts) != 1 || f.poster.posts[0].threadTS != "" {
		t.Fatalf("posts = %+v, want one top-level post", f.poster.posts)
	}
	if len(f.store.sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(f.store.sent))
	}
	want := f.store.sentTS[f.store.sent[0]]
	if got, ok := f.store.recorded[threadKeyOf(f.integ, f.msgID)]; !ok || got != want {
		t.Errorf("root mapping = %q (recorded %v), want %q", got, ok, want)
	}
}

func TestOutboundReplyPostsUnderTheMappedRootOnly(t *testing.T) {
	tests := []struct {
		name string
		// setup sets the message's parent and the lookup state, given the root id.
		setup func(f outboundFixture, root uuid.UUID)
		want  string
	}{
		{
			name: "parent is a mapped root",
			setup: func(f outboundFixture, root uuid.UUID) {
				f.addMessage(root, nil)
				f.store.threads[threadKeyOf(f.integ, root)] = rootSlackTS
				f.store.msg.ParentID = &root
			},
			want: rootSlackTS,
		},
		{
			name: "reply to a reply posts under the root",
			setup: func(f outboundFixture, root uuid.UUID) {
				f.addMessage(root, nil)
				mid := uuid.New()
				f.addMessage(mid, &root)
				f.store.threads[threadKeyOf(f.integ, root)] = rootSlackTS
				f.store.msg.ParentID = &mid
			},
			want: rootSlackTS,
		},
		{
			name: "unmapped root posts top-level",
			setup: func(f outboundFixture, root uuid.UUID) {
				f.addMessage(root, nil)
				f.store.msg.ParentID = &root
			},
			want: "",
		},
		{
			name: "missing parent posts top-level",
			setup: func(f outboundFixture, root uuid.UUID) {
				f.store.msg.ParentID = &root
			},
			want: "",
		},
		{
			name: "root mapped for another integration is not used",
			setup: func(f outboundFixture, root uuid.UUID) {
				f.addMessage(root, nil)
				f.store.threads[threadKeyOf(uuid.New(), root)] = rootSlackTS
				f.store.msg.ParentID = &root
			},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "reply", Metadata: platformText}, "xoxb-secret")
			tt.setup(f, uuid.New())
			if err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID)); err != nil {
				t.Fatalf("Handle() = %v", err)
			}
			if len(f.poster.posts) != 1 {
				t.Fatalf("posts = %d, want 1", len(f.poster.posts))
			}
			if got := f.poster.posts[0].threadTS; got != tt.want {
				t.Errorf("thread_ts = %q, want %q", got, tt.want)
			}
			if len(f.store.sent) != 1 {
				t.Errorf("sent = %d, want 1", len(f.store.sent))
			}
			if len(f.store.recorded) != 0 {
				t.Errorf("a reply recorded %d root mappings, want none", len(f.store.recorded))
			}
		})
	}
}

func TestOutboundThreadLookupFailureIsTransientAndNotPosted(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "reply", Metadata: platformText}, "xoxb-secret")
	root := uuid.New()
	f.addMessage(root, nil)
	f.store.msg.ParentID = &root
	f.store.threadErr = errors.New("db down")
	err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
	if err == nil || nats.IsPermanent(err) {
		t.Fatalf("Handle() = %v, want a transient error", err)
	}
	if len(f.poster.posts) != 0 {
		t.Errorf("posted %d messages before the thread lookup succeeded, want 0", len(f.poster.posts))
	}
}

func TestOutboundRootMappingFailureIsTransientAndNotMarkedSent(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: platformText}, "xoxb-secret")
	f.store.recordErr = errors.New("db down")
	err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
	if err == nil || nats.IsPermanent(err) {
		t.Fatalf("Handle() = %v, want a transient error", err)
	}
	if len(f.store.sent) != 0 {
		t.Errorf("sent = %d, want 0 so the row is retried", len(f.store.sent))
	}
}
