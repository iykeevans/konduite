package supervisor_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/inbox"
	"github.com/iykeevans/konduite/runtime/internal/supervisor"
)

func TestResentFrameIsAckedAgainAndDispatchedOnce(t *testing.T) {
	deliver := contracts.MessageDeliver{
		MessageID:      "11111111-1111-4111-8111-111111111111",
		ConversationID: "22222222-2222-4222-8222-222222222222",
		SequenceNumber: 1,
		Sender:         contracts.DeliveredMessageSender{Type: "user", ID: "33333333-3333-4333-8333-333333333333"},
		MessageType:    "text",
		Content:        "hi",
		Deliveries:     []contracts.DeliveryTarget{{DeliveryID: "44444444-4444-4444-8444-444444444444", RecipientType: "runtime", RecipientID: "55555555-5555-4555-8555-555555555555"}},
	}
	frame, err := connection.NewFrame("message.deliver", deliver)
	if err != nil {
		t.Fatal(err)
	}

	acks := make(chan string, 4)
	var connects atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()
		n := connects.Add(1)
		ctx := r.Context()
		if _, _, err := ws.Read(ctx); err != nil {
			return
		}
		raw, _ := json.Marshal(frame)
		if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
			return
		}
		for {
			_, raw, err := ws.Read(ctx)
			if err != nil {
				return
			}
			f, err := validate.Frame(raw)
			if err != nil || f.Type != "runtime.event_ack" {
				continue
			}
			var ack contracts.RuntimeEventAck
			_ = json.Unmarshal(f.Data, &ack)
			acks <- ack.EventID
			if n == 1 {
				_ = ws.Close(websocket.StatusGoingAway, "restart")
				return
			}
		}
	}))
	defer srv.Close()

	in, err := inbox.Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()

	dispatched := make(chan string, 4)
	var sup *supervisor.Supervisor
	handler := in.Handler(map[string]bool{"message.deliver": true},
		func(ctx context.Context, f contracts.Frame) error { return sup.Send(ctx, f) },
		func(_ context.Context, f contracts.Frame) error { dispatched <- f.ID; return nil })
	sup = supervisor.New(supervisor.Options{
		Token: func(context.Context) (string, error) { return "tok", nil },
		Dial: func(ctx context.Context, token string) (supervisor.Session, error) {
			return connection.Dial(ctx, connection.Options{
				ServerURL: srv.URL, Token: token, Handler: handler,
				Hello: contracts.RuntimeHello{RuntimeVersion: "test", Agents: []contracts.AnnouncedAgent{}},
			})
		},
		Backoff: supervisor.Backoff{Base: time.Millisecond, Max: time.Millisecond},
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- sup.Run(ctx) }()

	for i := range 2 {
		select {
		case id := <-acks:
			if id != frame.ID {
				t.Errorf("ack %d is for %s, want %s", i, id, frame.ID)
			}
		case <-time.After(wait):
			t.Fatalf("ack %d never arrived", i)
		}
	}
	cancel()
	if err := result(t, done); err != nil {
		t.Fatalf("Run = %v", err)
	}
	if len(dispatched) != 1 {
		t.Errorf("dispatched %d times, want 1", len(dispatched))
	}
}
