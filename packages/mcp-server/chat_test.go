package mcpserver_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iykeevans/konduite/packages/chat"
	mcpserver "github.com/iykeevans/konduite/packages/mcp-server"
)

// chatAPI serves one conversation. A message appears, with its hint, when the
// test closes post.
func chatAPI(t *testing.T) (url string, caughtUp <-chan struct{}, post func()) {
	listed := make(chan struct{}, 8)
	release := make(chan struct{})
	var posted atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(v string) { _, _ = io.WriteString(w, `{"data":`+v+`}`) }
		switch r.URL.Path {
		case "/api/v1/ws":
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = ws.CloseNow() }()
			if _, _, err := ws.Read(r.Context()); err != nil {
				return
			}
			_ = ws.Write(r.Context(), websocket.MessageText, []byte(`{"type":"ready"}`))
			ctx := ws.CloseRead(r.Context())
			select {
			case <-release:
				posted.Store(true)
				_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"event","event":{"type":"message.created","data":{"conversation_id":"c1","sequence_number":1}}}`))
			case <-ctx.Done():
			}
			<-ctx.Done()
		case "/v1/runtime/me":
			reply(`{"user_id":"me"}`)
		case "/v1/runtime/me/ws/tickets":
			reply(`{"ticket":"t"}`)
		case "/v1/runtime/me/conversations":
			reply(`[{"id":"c1","title":"Launch","last_seq":0}]`)
			listed <- struct{}{}
		case "/v1/runtime/me/conversations/c1":
			reply(`{"id":"c1","title":"Launch","participants":[{"type":"user","id":"me"}]}`)
		case "/v1/runtime/me/conversations/c1/messages":
			if !posted.Load() {
				reply(`[]`)
				return
			}
			reply(`[{"id":"m1","conversation_id":"c1","sequence_number":1,"sender":{"type":"user","id":"bob"},"content":"ship it?","untrusted":false}]`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, listed, func() { close(release) }
}

func TestChatServerPushesIncomingMessagesAndLetsAToolWaitForThem(t *testing.T) {
	url, caughtUp, post := chatAPI(t)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		client := &chat.Client{BaseURL: url, Token: func(context.Context) (string, error) { return "tok", nil }}
		done <- mcpserver.ServeChat(ctx, client, "test", inR, outW)
	}()
	t.Cleanup(func() {
		cancel()
		_ = inW.Close()
		_ = outR.Close()
		if err := <-done; err != nil {
			t.Log("serve ended:", err)
		}
	})

	lines := make(chan map[string]any, 16)
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err == nil {
				lines <- m
			}
		}
	}()
	next := func() string {
		t.Helper()
		select {
		case m := <-lines:
			raw, _ := json.Marshal(m)
			return string(raw)
		case <-time.After(10 * time.Second):
			t.Fatal("nothing on stdout")
			return ""
		}
	}
	send := func(s string) {
		if _, err := io.WriteString(inW, s+"\n"); err != nil {
			t.Fatal(err)
		}
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`)
	if init := next(); !strings.Contains(init, `"claude/channel"`) || !strings.Contains(init, `"tools"`) {
		t.Fatalf("initialize = %s", init)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	list := next()
	for _, name := range []string{"list_conversations", "read_messages", "send_message", "wait_for_messages"} {
		if !strings.Contains(list, `"`+name+`"`) {
			t.Errorf("tools/list lacks %s", name)
		}
	}
	<-caughtUp
	post()

	push := next()
	for _, want := range []string{`"method":"notifications/claude/channel"`, `"content":"ship it?"`, `"conversation_id":"c1"`, `"message_id":"m1"`, `"sender":"user bob"`, `"untrusted":"true"`} {
		if !strings.Contains(push, want) {
			t.Errorf("channel notification lacks %s: %s", want, push)
		}
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"wait_for_messages","arguments":{"timeout_seconds":5}}}`)
	if res := next(); !strings.Contains(res, "ship it?") {
		t.Errorf("wait_for_messages = %s", res)
	}
}
