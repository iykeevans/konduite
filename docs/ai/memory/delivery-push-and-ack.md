---
name: delivery-push-and-ack
description: "How deliveries reach a runtime and get acknowledged (MSG-008): frame id derivation, mark-then-send, one push loop per connection, the gateway Mux, and the ack path: read before touching the pusher, gateway receivers, or runtime.event_ack"
metadata:
  type: project
  modified: 2026-12-05
---

# Delivery push and ack

Decided in MSG-008, 2026-12-04. Code: `backend/internal/deliveries/{pusher,push,ack,frame}.go`, `backend/internal/gateway/mux.go`, `backend/migrations/00028_delivery_frame_id.sql`. Builds on [[message-routing]] and [[runtime-inbox]].

- **Frame id is derived from the delivery ids**, not from runtime+message. A per-message id would make a late-joining row (dead-letter replay) look like a duplicate to the runtime inbox and get acked without being run. The id is recorded in `message_deliveries.frame_id` and reused on every resend.
- **Mark sent, then send.** The first design sent first; a fast ack then arrived before `frame_id` was recorded and was lost. If the send fails the connection is going down, and the next connect's backlog pass includes `sent` rows, so they are resent under the same id.
- **One push loop per connection** (`Pusher.attach`). The connect backlog and every wake-up go through the same goroutine, so a conversation cannot reorder. `Notify` only kicks. A wake-up lists `pending`; a connect (and any retry after an error) lists `pending` and `sent`.
- **Ack** (`Acknowledger`): runtime id from the token, rows matched by `(runtime_id, frame_id)`, one `message.acknowledged` outbox row per row that changed, same tx. Unknown or repeated frame ids are a quiet no-op.
- **Retry and expiry** belong to the sweeper ([[delivery-sweeper]]): each mark-sent bumps `attempts`, and a late ack can revive a `max_attempts` failure.
- **`gateway.Mux`** routes runtime frames by type; unknown types are logged and ignored. RT-005 registers `runtime.heartbeat` here. `ConnectionObserver.Connected` is the on-connect hook.
- Message content is on the socket frame but never on the bus event.
- **Execution decisions use the same loop (SEC-006, 2026-12-05).** Each pass drains deliveries first, then `execution_decisions` for the runtime: the frame id is the decision row id, mark-then-send sets `sent_at`, and the same `runtime.event_ack` sets `acked_at` in the ack tx. A decision waits until its delivery is not `pending`. A connect resends every unacked decision. A decision is no longer sent once its delivery is `failed`, nor an `approved` one once its run left `queued`; a `denied` one goes on until acked. A delivery whose run is `awaiting_approval` is stamped `required` whatever the modes are now. See [[execution-approvals]] and [[approvals-followup]].
- **Execution cancels (CANCEL-FRAME, 2026-12-05).** A third table, `execution_cancels`, drains after decisions with the same rules (mark-then-send, resent on connect until acked, the same `runtime.event_ack` clears it). See [[execution-cancel]].
- **Metrics (OBS-004)**: `konduite.delivery.latency` (histogram, seconds, delivery `created_at` to `acknowledged_at`, one sample per row an ack changed; repeat acks add none) and `konduite.delivery.failures` (counter, only attribute `stage`: `list`, `frame`, `mark_sent`, `send`, `ack`). No ids as attributes. `NewPusher` and `NewAcknowledger` take `WithMeterProvider`; the default is the global provider.
