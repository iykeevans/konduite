---
name: notifications
description: "How events become per-user notifications (rule registry, dedupe key, ids-only rows) and how to wire a new event type: read before adding a notification for blockers, decisions, approvals, runtime disconnects or execution events"
metadata:
  type: project
  modified: 2026-12-06
---

# Notifications

Built in COL-007 (#96), 2026-12-04. Code: `backend/internal/notifications`, `backend/migrations/00023_notifications.sql`.

- **A registry maps event type to a rule.** `rules` in `rules.go` is `map[eventType]Rule`; a `Rule.Resolve` gets the transaction's `*store.Queries` and the validated envelope and returns `[]Draft{UserID, Kind, ResourceType, ResourceID}`. The consumer's `FilterSubjects` come from the map keys, so wiring a new event is one map entry plus its `Resolve`. Resolve reads only and returns `nats.Permanent` for a resource that can never be found.
- **Wired today:** `message.created` (every user participant except the sender), `message.delivery_failed` (the sender, or the runtime owner for an agent sender; see [[delivery-sweeper]]), `integration.health_changed` (owners and admins when an integration turns degraded or revoked; see [[integration-health]]), `approval.requested` (owners and admins except a user requester; see [[generic-approvals]]). **Not wired yet:** execution status and failures, blockers (COL-003), decisions (COL-004), approval decisions, runtime disconnects (RT-005, schema `runtime.disconnected` exists). Each needs its event on main and a decision on who is notified (the runtime owner for a disconnect, project members for a blocker).
- **The dedupe is `UNIQUE (user_id, event_id)`** on the envelope id, which a DLQ replay keeps. Insert is `ON CONFLICT DO NOTHING`; rows for one event commit in one transaction. A redelivery writes nothing.
- **Rows hold ids only.** No title or message text, so untrusted content never lands in the table; the reader loads `resource_id`. `kind` has no CHECK, so a new kind needs no migration.
- **API is workspace-scoped for `authz.Can`, own-rows-only in SQL.** `GET /api/v1/notifications?workspace_id=`, `POST /notifications/{id}/read`, `POST /notifications/read-all`. Every query filters by the caller's `user_id`, and `ActionViewNotifications` (every role) checks membership. Someone else's id, a malformed id, and a workspace the caller left are all 404. Mark-read keeps the first `read_at`.
- **Each new row also enqueues `notification.created`** (ids only) in the same transaction, which the `webpush` consumer turns into a browser push (see [[web-push]]). The dashboard list itself still has no live update.

Related: [[consumer-retry-and-dlq]], [[message-routing]], [[domain-handler-pattern]], [[workspace-authorization]]
