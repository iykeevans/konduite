//go:build integration

package e2e_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/realtime"
)

func TestRuntimeOwnerChatsWithTheRuntimeCredential(t *testing.T) {
	s := newStack(t)
	conv := s.conversation()
	rt := s.register("alice-laptop")
	tok, err := s.rts.Exchange(within(t), rt.RefreshCredential)
	if err != nil {
		t.Fatal(err)
	}
	base := s.srv.URL + "/v1/runtime/me"

	var me struct {
		UserID      uuid.UUID `json:"user_id"`
		WorkspaceID uuid.UUID `json:"workspace_id"`
	}
	s.call(tok.Token, http.MethodGet, base, nil, nil, &me)
	if me.UserID != s.alice.ID || me.WorkspaceID != s.workspace {
		t.Fatalf("me = %+v", me)
	}

	var list []struct {
		ID uuid.UUID `json:"id"`
	}
	s.call(tok.Token, http.MethodGet, base+"/conversations", nil, nil, &list)
	if len(list) != 1 || list[0].ID != conv {
		t.Fatalf("conversations = %+v, want only %s", list, conv)
	}
	var got struct {
		Participants []struct {
			ID uuid.UUID `json:"id"`
		} `json:"participants"`
	}
	s.call(tok.Token, http.MethodGet, base+"/conversations/"+conv.String(), nil, nil, &got)
	if len(got.Participants) == 0 {
		t.Fatal("no participants")
	}

	var ticket struct {
		Ticket string `json:"ticket"`
	}
	s.call(tok.Token, http.MethodPost, base+"/ws/tickets", nil, nil, &ticket)
	ws, _, err := websocket.Dial(within(t), "ws"+s.srv.URL[len("http"):]+realtime.Path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.CloseNow() }()
	auth, _ := json.Marshal(map[string]string{"type": "auth", "ticket": ticket.Ticket})
	if err := ws.Write(within(t), websocket.MessageText, auth); err != nil {
		t.Fatal(err)
	}
	if _, raw, err := ws.Read(within(t)); err != nil || string(raw) != `{"type":"ready"}` {
		t.Fatalf("first frame = %s, %v", raw, err)
	}

	var posted struct {
		Sender struct {
			ID uuid.UUID `json:"id"`
		} `json:"sender"`
	}
	s.call(tok.Token, http.MethodPost, base+"/conversations/"+conv.String()+"/messages",
		map[string]any{"content": "from my terminal", "message_type": "text"},
		map[string]string{messages.IdempotencyKeyHeader: uuid.NewString()}, &posted)
	if posted.Sender.ID != s.alice.ID {
		t.Fatalf("sender = %s, want the runtime owner %s", posted.Sender.ID, s.alice.ID)
	}

	for {
		_, raw, err := ws.Read(within(t))
		if err != nil {
			t.Fatalf("no message.created hint: %v", err)
		}
		var f struct {
			Event struct {
				Type string `json:"type"`
			} `json:"event"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		if f.Event.Type == "message.created" {
			break
		}
	}

	// Alice owns this workspace too, but her runtime belongs to the first one.
	var other, otherConv uuid.UUID
	if err := s.pool.QueryRow(t.Context(), `INSERT INTO workspaces (name, slug, created_by) VALUES ('Other', $1, $2) RETURNING id`,
		"other-"+uuid.NewString()[:8], s.alice.ID).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(t.Context(), `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, other, s.alice.ID); err != nil {
		t.Fatal(err)
	}
	var created struct {
		ID uuid.UUID `json:"id"`
	}
	s.api("alice", http.MethodPost, "/conversations", map[string]any{"workspace_id": other, "title": "elsewhere"}, nil, &created)
	otherConv = created.ID

	for _, url := range []string{
		base + "/conversations/" + otherConv.String(),
		base + "/conversations/" + otherConv.String() + "/messages",
		base + "/conversations?workspace_id=" + other.String(),
	} {
		if code := s.call(tok.Token, http.MethodGet, url, nil, nil, nil); code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", url, code)
		}
	}
}
