---
name: runtime-presence
description: "How runtime online/offline is tracked (RT-005): connect, heartbeat, close and sweep paths, the replaced-connection rule, and why a heartbeat can revive an offline runtime: read before touching presence or the gateway connect hooks"
metadata:
  type: project
  modified: 2026-12-05
---

# Runtime presence

Decided in RT-005 (#44), 2026-12-05. Code: `backend/internal/presence`, `gateway.PresenceObserver`, `backend/migrations/00029_runtime_presence.sql`, `runtime/internal/connection` (heartbeat sender).

- **State** lives on `agent_runtime_instances` (`status`, `last_heartbeat_at`). Every change and its outbox row share one `db.WithTx`.
- **Connect** always emits `runtime.connected`, even if the row was already online (user decision). **Heartbeat** only touches the timestamp, except from an offline runtime, where it flips online and emits `runtime.connected`.
- **Disconnect** is conditional (`WHERE status = 'online'`), so repeats emit once. The gateway skips it when a newer connection replaced this one (`byID` no longer points at it), so a 4002 close never flips the runtime offline in-process.
- **Cross-instance replace** can still flip offline when the old API instance closes after the new one connected; the next heartbeat (15 s) revives it. That is why Heartbeat revives instead of ignoring.
- **Sweep** runs in the worker every 15 s and uses the database clock (`now() - 45 s`), reason `heartbeat_timeout`.
- **Agents follow the runtime:** going offline sets the runtime's agents to `offline` in the same tx. Coming online does not touch them; `runtime.hello` already marked announced agents online, and AGENT-004's derived status reads that column.
- A failed presence write on connect is logged and the socket stays open; the heartbeat repairs it.

Related: [[agent-identity]], [[delivery-push-and-ack]], [[tracing]]
