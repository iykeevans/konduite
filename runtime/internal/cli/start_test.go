package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
	"github.com/iykeevans/konduite/runtime/internal/adapters/echo"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/version"
)

const startWait = 5 * time.Second

func (e *loginEnv) login(t *testing.T) {
	t.Helper()
	if out, err := e.run(t, "login", "--workspace", e.srv.WorkspaceID, "--name", "laptop"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (e *loginEnv) start(ctx context.Context, state string) (*syncBuffer, <-chan error) {
	out := &syncBuffer{}
	cmd := New(Options{
		Version:     version.Info{Version: "1.2.3"},
		Getenv:      func(k string) string { return map[string]string{"XDG_STATE_HOME": state}[k] },
		OpenBrowser: e.open,
	})
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs([]string{"--config", e.path, "start"})
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(ctx) }()
	return out, done
}

func finished(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(startWait):
		t.Fatal("start did not return")
		return nil
	}
}

func deliverFrame(t *testing.T) contracts.Frame {
	t.Helper()
	f, err := connection.NewFrame("message.deliver", contracts.MessageDeliver{
		MessageID:      "11111111-1111-4111-8111-111111111111",
		ConversationID: "22222222-2222-4222-8222-222222222222",
		SequenceNumber: 1,
		Sender:         contracts.DeliveredMessageSender{Type: "user", ID: "33333333-3333-4333-8333-333333333333"},
		MessageType:    "text",
		Content:        "secret message body",
		Deliveries:     []contracts.DeliveryTarget{{DeliveryID: "44444444-4444-4444-8444-444444444444", RecipientType: "runtime", RecipientID: "55555555-5555-4555-8555-555555555555"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestStartAcksAPushedFrameAndShutsDownCleanly(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	e := newLoginEnv(t)
	e.login(t)
	push := deliverFrame(t)
	hello := make(chan contracts.RuntimeHello, 1)
	acked := make(chan string, 1)
	e.srv.HandleFunc("GET "+connection.Path, func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		known := false
		for _, a := range e.srv.AccessTokens() {
			known = known || a == tok
		}
		if !known {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		_, raw, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		f, err := validate.Frame(raw)
		if err != nil {
			return
		}
		var h contracts.RuntimeHello
		_ = json.Unmarshal(f.Data, &h)
		hello <- h
		out, _ := json.Marshal(push)
		if ws.Write(r.Context(), websocket.MessageText, out) != nil {
			return
		}
		for {
			_, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			f, err := validate.Frame(raw)
			if err != nil || f.Type != "runtime.event_ack" {
				continue
			}
			var ack contracts.RuntimeEventAck
			_ = json.Unmarshal(f.Data, &ack)
			acked <- ack.EventID
		}
	})

	state := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out, done := e.start(ctx, state)

	select {
	case h := <-hello:
		// claude_code is announced only when claude is installed on the host.
		okAgents := len(h.Agents) >= 1 && len(h.Agents) <= 2 && h.Agents[0].Provider == "echo" && h.Agents[0].Name == "echo"
		if len(h.Agents) == 2 && h.Agents[1].Provider != "claude_code" {
			okAgents = false
		}
		if h.RuntimeVersion != "1.2.3" || !okAgents {
			t.Errorf("hello = %+v, want the version and the built-in echo agent", h)
		}
	case <-time.After(startWait):
		t.Fatal("no hello")
	}
	select {
	case id := <-acked:
		if id != push.ID {
			t.Errorf("acked %s, want %s", id, push.ID)
		}
	case <-time.After(startWait):
		t.Fatal("pushed frame was not acked")
	}
	cancel()
	if err := finished(t, done); err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(state, "agenthub", "inbox.db")); err != nil {
		t.Errorf("inbox file: %v", err)
	}
	for _, secret := range append([]string{e.srv.Credential, "secret message body"}, e.srv.AccessTokens()...) {
		if strings.Contains(out.String(), secret) {
			t.Errorf("start printed a secret: %q", secret)
		}
	}
}

func TestStartStopsWhenReconnectingCannotHelp(t *testing.T) {
	tests := []struct {
		name string
		code websocket.StatusCode
		want string
	}{
		{"replaced", connection.StatusReplaced, "another agenthub took over"},
		{"revoked", connection.StatusRevoked, "agenthub login"},
		{"runtime gone", connection.StatusRuntimeNotFound, "agenthub login"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newLoginEnv(t)
			e.login(t)
			e.srv.HandleFunc("GET "+connection.Path, func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				_, _, _ = ws.Read(r.Context())
				_ = ws.Close(tc.code, "closing")
			})
			_, done := e.start(t.Context(), t.TempDir())
			err := finished(t, done)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("start err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func agentDeliver(t *testing.T, agentID, deliveryID string) contracts.Frame {
	t.Helper()
	f, err := connection.NewFrame("message.deliver", contracts.MessageDeliver{
		MessageID:      "11111111-1111-4111-8111-111111111111",
		ConversationID: "22222222-2222-4222-8222-222222222222",
		SequenceNumber: 1,
		Sender:         contracts.DeliveredMessageSender{Type: "user", ID: "33333333-3333-4333-8333-333333333333"},
		MessageType:    "text",
		Content:        "secret message body",
		Deliveries:     []contracts.DeliveryTarget{{DeliveryID: deliveryID, RecipientType: "agent", RecipientID: agentID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// The first connection pushes one delivery the runtime holds for approval,
// then drops. On reconnect the runtime must report that frame as in flight
// before anything else, and the server's resend under the same frame id must
// be acked again without holding the execution a second time.
func TestStartReportsInFlightWorkOnReconnectAndDoesNotRunItTwice(t *testing.T) {
	e := newLoginEnv(t)
	e.login(t)
	if out, err := e.run(t, "agents", "register", "--provider", echo.Provider, "--name", "echo-1"); err != nil {
		t.Fatalf("agents register: %v\n%s", err, out)
	}
	agents := e.srv.Agents()
	if len(agents) != 1 {
		t.Fatalf("server has %d agents, want 1", len(agents))
	}
	push := agentDeliver(t, agents[0].ID, "44444444-4444-4444-8444-444444444444")

	var connections atomic.Int32
	reconciled := make(chan []string, 1)
	resent := make(chan struct{}, 1)
	e.srv.HandleFunc("GET "+connection.Path, func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		known := false
		for _, a := range e.srv.AccessTokens() {
			known = known || a == tok
		}
		if !known {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		if _, _, err := ws.Read(r.Context()); err != nil {
			return
		}
		n := connections.Add(1)
		if n == 1 {
			out, _ := json.Marshal(push)
			if ws.Write(r.Context(), websocket.MessageText, out) != nil {
				return
			}
			for {
				_, raw, err := ws.Read(r.Context())
				if err != nil {
					return
				}
				if f, err := validate.Frame(raw); err == nil && f.Type == "runtime.event_ack" {
					break
				}
			}
			_ = ws.Close(websocket.StatusServiceRestart, "restart")
			return
		}
		_, raw, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		f, err := validate.Frame(raw)
		if err != nil || f.Type != "runtime.reconcile" {
			return
		}
		var rec contracts.RuntimeReconcile
		_ = json.Unmarshal(f.Data, &rec)
		reconciled <- rec.InFlight
		out, _ := json.Marshal(push)
		if ws.Write(r.Context(), websocket.MessageText, out) != nil {
			return
		}
		for {
			_, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			if f, err := validate.Frame(raw); err == nil && f.Type == "runtime.event_ack" {
				select {
				case resent <- struct{}{}:
				default:
				}
			}
		}
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out, done := e.start(ctx, t.TempDir())

	var got []string
	select {
	case got = <-reconciled:
	case <-time.After(startWait):
		t.Error("reconnect did not report in-flight work")
	}
	select {
	case <-resent:
	case <-time.After(startWait):
		t.Error("resent frame was not acked")
	}
	cancel()
	if err := finished(t, done); err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
	if !slices.Equal(got, []string{push.ID}) {
		t.Errorf("reconcile in_flight = %v, want [%s]\n%s", got, push.ID, out)
	}
	if n := strings.Count(out.String(), "execution held for approval"); n != 1 {
		t.Errorf("held %d times, want once across both connections\n%s", n, out)
	}
}

func TestStartWithoutLoginAsksForLogin(t *testing.T) {
	e := newLoginEnv(t)
	_, done := e.start(t.Context(), t.TempDir())
	err := finished(t, done)
	if err == nil || !strings.Contains(err.Error(), "agenthub login") {
		t.Errorf("start err = %v, want it to ask for agenthub login", err)
	}
}

func TestStartWithARevokedCredentialAsksForLogin(t *testing.T) {
	e := newLoginEnv(t)
	e.login(t)
	e.srv.RevokeAll()
	_, done := e.start(t.Context(), t.TempDir())
	err := finished(t, done)
	if err == nil || !strings.Contains(err.Error(), "agenthub login") {
		t.Errorf("start err = %v, want it to ask for agenthub login", err)
	}
}

func TestStartAnnouncesCodexWhenInstalled(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(self, filepath.Join(bin, "codex")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	e := newLoginEnv(t)
	e.login(t)
	hello := make(chan contracts.RuntimeHello, 1)
	e.srv.HandleFunc("GET "+connection.Path, func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		_, raw, err := ws.Read(r.Context())
		if err != nil {
			return
		}
		f, err := validate.Frame(raw)
		if err != nil {
			return
		}
		var h contracts.RuntimeHello
		_ = json.Unmarshal(f.Data, &h)
		hello <- h
		_, _, _ = ws.Read(r.Context())
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out, done := e.start(ctx, t.TempDir())

	select {
	case h := <-hello:
		var got *contracts.AnnouncedAgent
		for i := range h.Agents {
			if h.Agents[i].Provider == "codex" {
				got = &h.Agents[i]
			}
		}
		if got == nil {
			t.Fatalf("hello agents = %+v, want a codex agent", h.Agents)
		}
	case <-time.After(startWait):
		t.Fatalf("no hello\n%s", out)
	}
	cancel()
	if err := finished(t, done); err != nil {
		t.Fatalf("start: %v\n%s", err, out)
	}
}
