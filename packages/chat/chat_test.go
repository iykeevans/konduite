package chat_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iykeevans/konduite/packages/chat"
)

const me = "user-me"

type fakeAPI struct {
	t       *testing.T
	mu      sync.Mutex
	msgs    map[string][]chat.Message
	member  map[string]bool
	revoked bool
	sockets chan *websocket.Conn
	srv     *httptest.Server
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{t: t, msgs: map[string][]chat.Message{"mine": nil, "theirs": nil}, member: map[string]bool{"mine": true}, sockets: make(chan *websocket.Conn, 8)}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) client() *chat.Client {
	return &chat.Client{BaseURL: f.srv.URL, Token: func(context.Context) (string, error) { return "tok", nil }}
}

func (f *fakeAPI) add(conv, sender, content string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	seq := int64(len(f.msgs[conv]) + 1)
	f.msgs[conv] = append(f.msgs[conv], chat.Message{
		ID: fmt.Sprintf("%s-%d", conv, seq), ConversationID: conv, Seq: seq,
		Sender: chat.Sender{Type: "user", ID: sender}, Content: content,
	})
	return seq
}

func (f *fakeAPI) conversation(id string) chat.Conversation {
	c := chat.Conversation{ID: id, Title: id, LastSeq: int64(len(f.msgs[id]))}
	if f.member[id] {
		c.Participants = []chat.Participant{{Type: "user", ID: me}}
	}
	return c
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/v1/ws" {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		if _, _, err := ws.Read(r.Context()); err != nil {
			return
		}
		_ = ws.Write(r.Context(), websocket.MessageText, []byte(`{"type":"ready"}`))
		f.sockets <- ws
		<-ws.CloseRead(context.Background()).Done()
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.revoked {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"unauthenticated","message":"invalid runtime access token"}}`))
		return
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"data": v}) }
	path := strings.TrimPrefix(r.URL.Path, "/v1/runtime/me")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case path == "":
		reply(map[string]string{"user_id": me, "workspace_id": "ws"})
	case path == "/ws/tickets":
		reply(map[string]string{"ticket": "t"})
	case path == "/conversations":
		reply([]chat.Conversation{f.conversation("mine"), f.conversation("theirs")})
	case len(parts) == 2:
		reply(f.conversation(parts[1]))
	case len(parts) == 3:
		after, _ := strconv.ParseInt(r.URL.Query().Get("after_seq"), 10, 64)
		all := f.msgs[parts[1]]
		reply(all[min(int(after), len(all)):])
	}
}

func (f *fakeAPI) hint(ws *websocket.Conn, conv string, seq int64) {
	raw := fmt.Sprintf(`{"type":"event","event":{"type":"message.created","data":{"conversation_id":%q,"sequence_number":%d}}}`, conv, seq)
	if err := ws.Write(f.t.Context(), websocket.MessageText, []byte(raw)); err != nil {
		f.t.Fatal(err)
	}
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

func subscribe(t *testing.T, f *fakeAPI) (<-chan chat.Incoming, <-chan struct{}, <-chan error) {
	got, ready, done := make(chan chat.Incoming, 16), make(chan struct{}, 16), make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() {
		done <- f.client().Subscribe(ctx, chat.SubscribeOptions{
			Ready:    func() { ready <- struct{}{} },
			MinRetry: time.Millisecond,
		}, func(in chat.Incoming) { got <- in })
	}()
	return got, ready, done
}

func TestSubscribeYieldsOnlyOthersNewMessagesInMyConversations(t *testing.T) {
	f := newFakeAPI(t)
	f.add("mine", "bob", "said before I subscribed")
	got, ready, _ := subscribe(t, f)
	ws := receive(t, f.sockets)
	receive(t, ready)

	f.hint(ws, "theirs", f.add("theirs", "bob", "not my conversation"))
	f.hint(ws, "mine", f.add("mine", me, "my own"))
	f.hint(ws, "mine", f.add("mine", "bob", "hello"))

	in := receive(t, got)
	if in.Message.Content != "hello" || in.Conversation.ID != "mine" {
		t.Fatalf("incoming = %+v", in)
	}
}

func TestSubscribeCatchesUpAfterTheSocketCloses(t *testing.T) {
	f := newFakeAPI(t)
	got, ready, _ := subscribe(t, f)
	ws := receive(t, f.sockets)
	receive(t, ready)

	f.add("mine", "bob", "sent while away")
	_ = ws.Close(websocket.StatusTryAgainLater, "reconnect with a new ticket")

	if in := receive(t, got); in.Message.Content != "sent while away" {
		t.Fatalf("incoming = %+v", in)
	}
}

func TestSubscribeStopsWhenTheCredentialIsRefused(t *testing.T) {
	f := newFakeAPI(t)
	f.revoked = true
	_, _, done := subscribe(t, f)

	var apiErr *chat.APIError
	if err := receive(t, done); !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want 401", err)
	}
}
