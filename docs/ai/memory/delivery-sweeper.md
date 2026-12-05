---
name: delivery-sweeper
description: "How the worker retries unacked deliveries and fails stale ones (MSG-009): attempt counting, TTL, failure reasons, late-ack revival, sender notification: read before touching message_deliveries status, the sweeper, or delivery failure handling"
metadata:
  type: project
  modified: 2026-12-05
---

# Delivery sweeper

Decided in MSG-009 (#59), 2026-12-05. Code: `backend/internal/deliveries/sweeper.go`, `backend/migrations/00050_delivery_sweeper.sql`, `packages/contracts/schemas/events/message.delivery_failed.v1.json`, `backend/internal/notifications/delivery_rules.go`. Builds on [[delivery-push-and-ack]].

- **No new status.** A give-up is `failed` plus `failure_reason` (`max_attempts` or `expired`) and `failed_at`.
- **`attempts` counts pushes**, bumped by `MarkDeliveriesSent` together with `last_sent_at`. Time offline never burns attempts: an offline runtime is not pushed to, so its rows only age toward the TTL.
- **Claim** (`ClaimStaleDeliveries`, `FOR UPDATE SKIP LOCKED`, database clock): `sent` rows with `last_sent_at` older than the ack timeout (30 s), and `pending` rows older than the TTL (7 days, counted from `last_sent_at`, else `created_at`, so a requeued row is not expired by its creation date). User rows (no runtime) are ignored.
- **Per row, same tx:** overdue sent under the limit goes back to `pending` keeping its `frame_id`, plus a `runtime.deliver` wake-up per runtime and message (a connected runtime's wake-up lists pending only, so without this a stuck `sent` row waits for a reconnect); at the limit (5) it fails `max_attempts`; pending past the TTL fails `expired`. Each failure enqueues `message.delivery_failed` (ids, reason, attempts).
- **Late ack revives `max_attempts` failures only** (`AcknowledgeDeliveries` clears `failed_at` and the reason). An expired row never reached a runtime, so an ack leaves it failed.
- **Notification:** the rule for `message.delivery_failed` tells the sender: a user directly, an agent or runtime sender through the runtime's `owner_id` (`GetMessageSenderUser`). Nobody is notified if the owner is gone.
- **Config (worker):** `DELIVERY_SWEEP_INTERVAL` 10s, `DELIVERY_ACK_TIMEOUT` 30s, `DELIVERY_MAX_ATTEMPTS` 5, `DELIVERY_PENDING_TTL` 168h.
- **Metrics (extends OBS-004, same `konduite.delivery.` prefix):** `redelivered` counter, `failed` counter with only attribute `reason`, and a `sweep` stage on `failures`.
- **Known gap:** a requeued delivery can arrive after newer messages in its conversation. The runtime inbox dedupes but ordering is not guaranteed.
- **Tests:** age rows with SQL (`UPDATE ... now() - interval`) and drive `Run` with a fake tick channel; a second tick send proves the first sweep finished, so no sleeps.

Related: [[message-routing]], [[notifications]], [[consumer-retry-and-dlq]]
