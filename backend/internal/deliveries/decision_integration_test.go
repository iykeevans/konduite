//go:build integration

package deliveries

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

// decisionWorld is one workspace with a runtime, an agent on it, a task
// message the agent receives, and a run waiting for approval.
type decisionWorld struct {
	pool      *pgxpool.Pool
	workspace uuid.UUID
	runtime   uuid.UUID
	other     uuid.UUID
	agent     uuid.UUID
	delivery  uuid.UUID
	message   uuid.UUID
	execution uuid.UUID
}

func newDecisionWorld(t *testing.T) decisionWorld {
	t.Helper()
	ctx := t.Context()
	pool := dbtest.New(t)
	w := decisionWorld{pool: pool}
	owner := uuid.New()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`,
		"acme-"+uuid.NewString()[:8], owner).Scan(&w.workspace))
	must(pool.QueryRow(ctx, `INSERT INTO agent_runtime_instances (workspace_id, owner_id, name, approval_mode) VALUES ($1, $2, 'laptop', 'auto') RETURNING id`,
		w.workspace, owner).Scan(&w.runtime))
	must(pool.QueryRow(ctx, `INSERT INTO agent_runtime_instances (workspace_id, owner_id, name) VALUES ($1, $2, 'desktop') RETURNING id`,
		w.workspace, owner).Scan(&w.other))
	must(pool.QueryRow(ctx, `INSERT INTO agents (workspace_id, runtime_id, provider, name) VALUES ($1, $2, 'echo', 'echo') RETURNING id`,
		w.workspace, w.runtime).Scan(&w.agent))
	var conv uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO conversations (workspace_id, created_by) VALUES ($1, $2) RETURNING id`,
		w.workspace, owner).Scan(&conv))
	_, err := pool.Exec(ctx, `INSERT INTO conversation_participants (conversation_id, participant_type, participant_id) VALUES ($1, 'agent', $2)`, conv, w.agent)
	must(err)
	msg, _, err := messages.NewPostgresRepository(pool).Append(ctx, messages.NewMessage{
		ConversationID: conv,
		Sender:         messages.Sender{Kind: conversations.KindUser, ID: owner},
		IdempotencyKey: "task-1",
		Type:           messages.TypeTask,
		Content:        "do the thing",
	})
	must(err)
	w.message = msg.ID
	must(pool.QueryRow(ctx, `INSERT INTO message_deliveries (workspace_id, message_id, conversation_id, sequence_number, recipient_type, recipient_id, runtime_id)
		VALUES ($1, $2, $3, $4, 'agent', $5, $6) RETURNING id`,
		w.workspace, msg.ID, conv, msg.SequenceNumber, w.agent, w.runtime).Scan(&w.delivery))
	must(pool.QueryRow(ctx, `INSERT INTO agent_executions (workspace_id, conversation_id, message_id, agent_id, correlation_id, status, requested_by)
		VALUES ($1, $2, $3, $4, $5, 'awaiting_approval', $6) RETURNING id`,
		w.workspace, conv, msg.ID, w.agent, uuid.New(), owner).Scan(&w.execution))
	return w
}

// decide records an approval the way the executions repository does: a
// decision row for the agent's runtime.
func (w decisionWorld) decide(t *testing.T, outcome string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if outcome == "approved" {
		w.setExecution(t, "queued")
	}
	err := w.pool.QueryRow(t.Context(), `INSERT INTO execution_decisions (workspace_id, runtime_id, execution_id, message_id, agent_id, decision)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		w.workspace, w.runtime, w.execution, w.message, w.agent, outcome).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (w decisionWorld) setExecution(t *testing.T, status string) {
	t.Helper()
	if _, err := w.pool.Exec(t.Context(), `UPDATE agent_executions SET status = $2,
		finished_at = CASE WHEN $2 IN ('succeeded', 'failed', 'cancelled') THEN now() END WHERE id = $1`, w.execution, status); err != nil {
		t.Fatal(err)
	}
}

func (w decisionWorld) markDeliverySent(t *testing.T) {
	t.Helper()
	if _, err := w.pool.Exec(t.Context(), `UPDATE message_deliveries SET status = 'sent', sent_at = now() WHERE id = $1`, w.delivery); err != nil {
		t.Fatal(err)
	}
}

func TestDecisionWaitsForItsDeliveryAndIsAckedOnlyByItsRuntime(t *testing.T) {
	w := newDecisionWorld(t)
	id := w.decide(t, "approved")
	st := pgPushStore{store.New(w.pool)}
	conn := &fakeConn{sent: make(chan contracts.Frame, 4)}
	s := &session{p: newPusher(st, nil), runtime: w.runtime, conn: conn}
	ctx := t.Context()

	if err := s.drainDecisions(ctx, false); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-conn.sent:
		t.Fatalf("decision pushed before its delivery was sent: %s", f.Type)
	case <-time.After(50 * time.Millisecond):
	}

	w.markDeliverySent(t)
	if err := s.drainDecisions(ctx, false); err != nil {
		t.Fatal(err)
	}
	f := recvFrame(t, conn)
	if f.Type != FrameDecision || f.ID != id.String() {
		t.Fatalf("pushed %s %s, want the decision %s", f.Type, f.ID, id)
	}

	ack := NewAcknowledger(w.pool)
	if n, err := ack.Acknowledge(ctx, w.other, id); err != nil || n != 0 {
		t.Fatalf("another runtime acked the decision: n=%d err=%v", n, err)
	}
	if _, err := ack.Acknowledge(ctx, w.runtime, id); err != nil {
		t.Fatal(err)
	}
	var acked bool
	if err := w.pool.QueryRow(ctx, `SELECT acked_at IS NOT NULL FROM execution_decisions WHERE id = $1`, id).Scan(&acked); err != nil || !acked {
		t.Fatalf("decision acked = %v, err %v; want acked by its runtime", acked, err)
	}

	if err := s.drainDecisions(ctx, true); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-conn.sent:
		t.Fatalf("an acked decision was resent: %s", f.ID)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestReconnectResendsAnUnackedDecision(t *testing.T) {
	w := newDecisionWorld(t)
	id := w.decide(t, "denied")
	w.markDeliverySent(t)
	st := pgPushStore{store.New(w.pool)}
	first := &fakeConn{sent: make(chan contracts.Frame, 4)}
	s := &session{p: newPusher(st, nil), runtime: w.runtime, conn: first}
	if err := s.drainDecisions(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if f := recvFrame(t, first); f.ID != id.String() {
		t.Fatalf("first connection pushed %s, want %s", f.ID, id)
	}

	// The connection drops before the ack. A new connection's backlog pass
	// includes sent decisions, so it is pushed again under the same frame id.
	second := &fakeConn{sent: make(chan contracts.Frame, 4)}
	s2 := &session{p: newPusher(st, nil), runtime: w.runtime, conn: second}
	if err := s2.drainDecisions(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if f := recvFrame(t, second); f.ID != id.String() || f.Type != FrameDecision {
		t.Fatalf("reconnect pushed %s %s, want the same decision", f.Type, f.ID)
	}
}

func TestStampedDeliveriesCarryTheEffectiveApproval(t *testing.T) {
	w := newDecisionWorld(t)
	if _, err := w.pool.Exec(t.Context(), `INSERT INTO execution_policies (workspace_id, mode) VALUES ($1, 'auto')`, w.workspace); err != nil {
		t.Fatal(err)
	}
	stamp := func() *contracts.MessageDeliverDeliveriesElemApproval {
		rows, err := pgPushStore{store.New(w.pool)}.ListUnacked(t.Context(), w.runtime, []string{"pending"}, position{}, 10)
		if err != nil || len(rows) != 1 {
			t.Fatalf("rows = %d, err %v; want the one delivery", len(rows), err)
		}
		frame, _, err := DeliverFrame(w.runtime, rows)
		if err != nil {
			t.Fatal(err)
		}
		var d contracts.MessageDeliver
		if err := json.Unmarshal(frame.Data, &d); err != nil {
			t.Fatal(err)
		}
		return d.Deliveries[0].Approval
	}
	if got := stamp(); got == nil || *got != contracts.MessageDeliverDeliveriesElemApprovalRequired {
		t.Fatalf("approval = %v, want required while the run awaits approval, even with both modes auto", got)
	}
	w.setExecution(t, "queued")
	if got := stamp(); got == nil || *got != contracts.MessageDeliverDeliveriesElemApprovalAuto {
		t.Fatalf("approval = %v, want auto: workspace auto, runtime auto, run queued", got)
	}
}

func TestDecisionIsResentOnlyWhileTheRuntimeCanStillActOnIt(t *testing.T) {
	tests := []struct {
		name      string
		delivery  string
		execution string
		decision  string
		resent    bool
	}{
		{"approved and still queued", "sent", "queued", "approved", true},
		{"approved and delivery acknowledged", "acknowledged", "queued", "approved", true},
		{"approved and already running", "sent", "running", "approved", false},
		{"approved and already finished", "acknowledged", "succeeded", "approved", false},
		{"approved then cancelled", "sent", "cancelled", "approved", false},
		{"approved but the runtime never got the delivery", "failed", "queued", "approved", false},
		{"denied, the runtime must still drop its hold", "sent", "cancelled", "denied", true},
		{"denied and acknowledged", "acknowledged", "cancelled", "denied", true},
		{"denied but the runtime never got the delivery", "failed", "cancelled", "denied", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newDecisionWorld(t)
			id := w.decide(t, tt.decision)
			ctx := t.Context()
			if _, err := w.pool.Exec(ctx, `UPDATE message_deliveries SET status = $2, sent_at = now() WHERE id = $1`, w.delivery, tt.delivery); err != nil {
				t.Fatal(err)
			}
			if _, err := w.pool.Exec(ctx, `UPDATE agent_executions SET status = $2,
				finished_at = CASE WHEN $2 IN ('succeeded', 'failed', 'cancelled') THEN now() END WHERE id = $1`, w.execution, tt.execution); err != nil {
				t.Fatal(err)
			}
			conn := &fakeConn{sent: make(chan contracts.Frame, 4)}
			s := &session{p: newPusher(pgPushStore{store.New(w.pool)}, nil), runtime: w.runtime, conn: conn}
			if err := s.drainDecisions(ctx, true); err != nil {
				t.Fatal(err)
			}
			select {
			case f := <-conn.sent:
				if !tt.resent || f.ID != id.String() {
					t.Fatalf("pushed %s, want nothing", f.ID)
				}
			case <-time.After(50 * time.Millisecond):
				if tt.resent {
					t.Fatal("the decision was not pushed")
				}
			}
		})
	}
}
