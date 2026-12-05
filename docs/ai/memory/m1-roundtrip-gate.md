---
name: m1-roundtrip-gate
description: "What the M1 gate (MSG-013, backend/e2e) wires, what is real and what is re-implemented, and the rules for keeping it non-polling: read before editing the gate or the delivery path it covers"
metadata:
  type: project
  modified: 2026-12-05
---

# M1 round-trip gate

Built in MSG-013 (#63), 2026-12-05. Code: `backend/e2e/{harness,roundtrip}_test.go` (build tag `integration`, `doc.go` keeps the package visible to `go vet`).

- **Real:** Postgres and NATS containers, the API router (`api.NewRouter`) with the conversation and message handlers and the runtime token routes, the gateway with the production pusher, `gateway.Mux`, acknowledger and presence, `runtimes.Service`, the outbox relay (`Run`, LISTEN driven), the router consumer on `bus.Consume`, the delivery sweeper (`SweepOnce`). Wiring mirrors `cmd/api` and `cmd/worker`: change one, check the harness.
- **Faked:** user auth (a token map into `auth.Middleware`), and the runtime. `runtime/internal` cannot be imported from the backend module (Go internal rule), so `runtimeClient` speaks the real frames over a real WebSocket and re-implements the inbox rules (record, ack, dispatch once, re-ack a done frame). Real inbox and connection behaviour stay covered by the runtime module's tests. A shared public test client in the runtime module would close this gap.
- **Echo is simulated:** agents cannot post yet (the message API takes user principals only), so runtime B's handler replies as user bob through the API.
- **No polling:** every wait is a channel receive under `waitFor` (`await`): the gateway `Connected` hook, `message.acknowledged` off the bus, the pusher's frames, the runtime's wake-up subject. Ordering assertions use a sentinel message posted after the action under test.
- **Cases:** round trip with acks, same-key resend, offline then reconnect, dropped connection (same frame id, inbox dedupes, later duplicate only re-acked), sweeper re-push, replayed `message.created`, revoked runtime (4004, no exchange, 401 at upgrade).

Related: [[message-routing]], [[delivery-push-and-ack]], [[delivery-sweeper]], [[runtime-inbox]], [[runtime-reconnection]]
