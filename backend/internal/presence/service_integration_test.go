//go:build integration

package presence_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/presence"
	"github.com/iykeevans/konduite/packages/contracts"
)

func TestHandleHeartbeatUsesTheConnectionsRuntime(t *testing.T) {
	e := newEnv(t)
	e.setStatus(t, "online")
	e.setHeartbeatAge(t, 30*time.Second)

	conn := &gateway.Conn{RuntimeID: e.runtime, WorkspaceID: e.workspace}
	if err := e.svc.HandleHeartbeat(t.Context(), conn, contracts.Frame{Type: presence.FrameHeartbeat}); err != nil {
		t.Fatal(err)
	}
	var fresh bool
	if err := e.pool.QueryRow(t.Context(), `SELECT last_heartbeat_at > now() - interval '5 seconds' FROM agent_runtime_instances WHERE id = $1`, e.runtime).Scan(&fresh); err != nil || !fresh {
		t.Errorf("heartbeat timestamp fresh = %v, err %v", fresh, err)
	}
}

type env struct {
	pool      *pgxpool.Pool
	svc       *presence.Service
	workspace uuid.UUID
	runtime   uuid.UUID
	agent     uuid.UUID
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool := dbtest.New(t)
	e := env{pool: pool, svc: presence.NewService(pool, presence.DefaultTimeout)}
	owner := uuid.New()
	scan := func(dst *uuid.UUID, sql string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), sql, args...).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	scan(&e.workspace, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`, "acme-"+uuid.NewString()[:8], owner)
	scan(&e.runtime, `INSERT INTO agent_runtime_instances (workspace_id, owner_id, name) VALUES ($1, $2, 'laptop') RETURNING id`, e.workspace, owner)
	scan(&e.agent, `INSERT INTO agents (workspace_id, runtime_id, provider, name, status) VALUES ($1, $2, 'claude_code', 'a', 'online') RETURNING id`, e.workspace, e.runtime)
	return e
}

func (e env) status(t *testing.T) string {
	t.Helper()
	var s string
	if err := e.pool.QueryRow(t.Context(), `SELECT status FROM agent_runtime_instances WHERE id = $1`, e.runtime).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (e env) agentStatus(t *testing.T) string {
	t.Helper()
	var s string
	if err := e.pool.QueryRow(t.Context(), `SELECT status FROM agents WHERE id = $1`, e.agent).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (e env) setHeartbeatAge(t *testing.T, age time.Duration) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(),
		`UPDATE agent_runtime_instances SET last_heartbeat_at = now() - make_interval(secs => $2::double precision) WHERE id = $1`,
		e.runtime, age.Seconds()); err != nil {
		t.Fatal(err)
	}
}

func (e env) setStatus(t *testing.T, s string) {
	t.Helper()
	if _, err := e.pool.Exec(t.Context(), `UPDATE agent_runtime_instances SET status = $2 WHERE id = $1`, e.runtime, s); err != nil {
		t.Fatal(err)
	}
}

func (e env) events(t *testing.T, eventType string) []map[string]any {
	t.Helper()
	rows, err := e.pool.Query(t.Context(), `SELECT payload FROM outbox_events WHERE event_type = $1 AND aggregate_id = $2 ORDER BY created_at`, eventType, e.runtime)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var envelope struct {
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			t.Fatal(err)
		}
		out = append(out, envelope.Data)
	}
	return out
}

func TestConnectedMarksOnlineAndAlwaysEmitsConnected(t *testing.T) {
	e := newEnv(t)
	for i := 1; i <= 2; i++ {
		if err := e.svc.Connected(t.Context(), e.runtime); err != nil {
			t.Fatalf("Connected #%d = %v", i, err)
		}
		if got := e.status(t); got != "online" {
			t.Fatalf("status = %q, want online", got)
		}
		if got := len(e.events(t, "runtime.connected")); got != i {
			t.Fatalf("runtime.connected events after connect #%d = %d, want %d", i, got, i)
		}
	}
	var stamped bool
	if err := e.pool.QueryRow(t.Context(), `SELECT last_heartbeat_at IS NOT NULL FROM agent_runtime_instances WHERE id = $1`, e.runtime).Scan(&stamped); err != nil || !stamped {
		t.Fatalf("last_heartbeat_at stamped = %v, err %v", stamped, err)
	}
}

func TestHeartbeat(t *testing.T) {
	tests := []struct {
		name       string
		start      string
		wantEvents int
		wantStatus string
	}{
		{"online runtime only refreshes the timestamp", "online", 0, "online"},
		{"offline runtime comes back online with a connected event", "offline", 1, "online"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.setStatus(t, tc.start)
			e.setHeartbeatAge(t, 30*time.Second)
			if err := e.svc.Heartbeat(t.Context(), e.runtime); err != nil {
				t.Fatal(err)
			}
			if got := e.status(t); got != tc.wantStatus {
				t.Errorf("status = %q, want %q", got, tc.wantStatus)
			}
			if got := len(e.events(t, "runtime.connected")); got != tc.wantEvents {
				t.Errorf("runtime.connected events = %d, want %d", got, tc.wantEvents)
			}
			var fresh bool
			if err := e.pool.QueryRow(t.Context(), `SELECT last_heartbeat_at > now() - interval '5 seconds' FROM agent_runtime_instances WHERE id = $1`, e.runtime).Scan(&fresh); err != nil || !fresh {
				t.Errorf("heartbeat timestamp fresh = %v, err %v", fresh, err)
			}
		})
	}
}

func TestDisconnectedIsConditionalAndIdempotent(t *testing.T) {
	e := newEnv(t)
	e.setStatus(t, "online")

	for i := 0; i < 2; i++ {
		if err := e.svc.Disconnected(t.Context(), e.runtime); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.status(t); got != "offline" {
		t.Errorf("status = %q, want offline", got)
	}
	if got := e.agentStatus(t); got != "offline" {
		t.Errorf("agent status = %q, want offline", got)
	}
	evs := e.events(t, "runtime.disconnected")
	if len(evs) != 1 || evs[0]["reason"] != "closed" {
		t.Errorf("runtime.disconnected events = %v, want one with reason closed", evs)
	}
}

func TestSweepCutoff(t *testing.T) {
	tests := []struct {
		name        string
		age         time.Duration
		wantOffline bool
	}{
		{"44s old stays online", 44 * time.Second, false},
		{"46s old goes offline", 46 * time.Second, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.setStatus(t, "online")
			e.setHeartbeatAge(t, tc.age)

			n, err := e.svc.Sweep(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			wantStatus, wantN := "online", 0
			if tc.wantOffline {
				wantStatus, wantN = "offline", 1
			}
			if got := e.status(t); got != wantStatus || n != wantN {
				t.Fatalf("status = %q, swept = %d; want %q, %d", got, n, wantStatus, wantN)
			}
			evs := e.events(t, "runtime.disconnected")
			if !tc.wantOffline {
				if len(evs) != 0 {
					t.Errorf("events = %v, want none", evs)
				}
				return
			}
			if len(evs) != 1 || evs[0]["reason"] != "heartbeat_timeout" {
				t.Errorf("events = %v, want one heartbeat_timeout", evs)
			}
			if got := e.agentStatus(t); got != "offline" {
				t.Errorf("agent status = %q, want offline", got)
			}
			if n, err := e.svc.Sweep(t.Context()); err != nil || n != 0 {
				t.Errorf("second Sweep = %d, %v; want 0, nil", n, err)
			}
			if got := len(e.events(t, "runtime.disconnected")); got != 1 {
				t.Errorf("events after second sweep = %d, want 1", got)
			}
		})
	}
}

func TestStateChangeRollsBackWithItsOutboxRow(t *testing.T) {
	e := newEnv(t)
	e.setStatus(t, "online")
	e.setHeartbeatAge(t, 60*time.Second)
	if _, err := e.pool.Exec(t.Context(), `ALTER TABLE outbox_events ADD CONSTRAINT outbox_always_fails CHECK (false) NOT VALID`); err != nil {
		t.Fatal(err)
	}

	if err := e.svc.Disconnected(t.Context(), e.runtime); err == nil {
		t.Error("Disconnected succeeded with a failing outbox")
	}
	if _, err := e.svc.Sweep(t.Context()); err == nil {
		t.Error("Sweep succeeded with a failing outbox")
	}
	if got := e.status(t); got != "online" {
		t.Errorf("status = %q after rollback, want online", got)
	}
	if got := e.agentStatus(t); got != "online" {
		t.Errorf("agent status = %q after rollback, want online", got)
	}
}
