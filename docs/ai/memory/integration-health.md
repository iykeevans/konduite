---
name: integration-health
description: "Slack integration health (SLACK-009): derived healthy/degraded/revoked status, who writes the health row, the health_changed event and its notification, the list route: read before touching integration status, inbound failure handling, or the owners-and-admins alert"
metadata:
  type: project
  modified: 2026-12-05
---

# Integration health

Built in SLACK-009 (#89), 2026-12-05. Code: `backend/internal/integrations/health*.go`, migrations 00145 (SLACK-008: `integrations.health`) and 00150 (SLACK-009: `revoked_at`, `last_event_at`, `last_error_at`, `last_error_code`, `degraded`), rule in `backend/internal/notifications/integration_health_rules.go`.

- **One model, on the `integrations` row.** SLACK-008 and SLACK-009 were built in parallel; the second health table was folded into the 00145 column. `integrations.health` is kept equal to the derived status on every write, so outbound code can still read `Stored.Health`.
- **Status is derived in Go.** `Health.Status()`: `revoked` if `revoked_at` is set, else `degraded` if `last_error_at` is set, else `healthy`. The row keeps the three facts and a fixed `last_error_code` (`post_failed`); provider text never becomes a code.
- **Writers, all through `updateHealth` (row lock, then the change, then a status diff):**
  - Accepted Slack event (`inbound.go` `RecordEvent`, same tx as the `inbound_events` insert): sets `last_event_at`. `tokens_revoked` or `app_uninstalled` sets `revoked_at`. Slack sends those itself, so nothing polls.
  - Inbound processor (`inbound_processor.go`): a transient failure records `post_failed` and returns the error; any successful pass clears the error before the event is marked processed. A failed health write leaves the event unmarked, so it retries.
  - Outbound revoke (SLACK-008 `Repository.MarkRevoked`, a dead bot token on a send): same `updateHealth`, so it emits `health_changed` and notifies too.
  - Outbound permanent setup refusal (`Repository.MarkDegraded`, codes `channel_not_found`, `not_in_channel`, `is_archived`, `missing_scope`): records fixed code `send_refused` through `updateHealth`, so it emits `health_changed` in the same tx. `msg_too_long` and `no_text` are about one message and do not degrade. A later successful inbound pass clears the error, since inbound and outbound share the one `last_error_*` pair.
  - Install (`Save`): resets the health columns to clean. Reinstalling is the only way out of `revoked`.
- **Revoked means silent.** The events endpoint answers 200 `revoked` and stores nothing for a revoked integration (Slack must not retry or disable delivery). The inbound processor marks an already-stored event of a revoked integration processed and returns nil: no post, no health write.
- **Audit:** the first move into `revoked`, from any writer, writes the `integration.revoked` audit row in the same tx.
- **Transitions only:** when the derived status moves, `integration.health_changed` v1 (ids and status only) is enqueued in the same tx. Writes that keep the status write nothing to the outbox.
- **Notifications:** owners and admins (`ListWorkspaceManagers`) get kind `integration_health` on `degraded` or `revoked`. Recovery notifies nobody.
- **Read path:** `GET /api/v1/integrations?workspace_id=` behind `workspace.integrations.manage` (owner and admin). Developers get 403, non-members 404. Items are `{data, meta}` with status and times, never the token or team id.
- **Metric:** `integration_health_transitions_total{status}`, counted inside the tx (it can over-count if the tx rolls back).
- **Not built:** no periodic `auth.test` check, so a token revoked without an event shows as healthy until the next event or reinstall. A 429 does not degrade an integration: it is a delayed retry, not a failure. The dashboard page is `/workspaces/[id]/integrations`; it shows the API refusal message for non-managers rather than hiding anything. The Slack callback still redirects to `/settings/integrations`, which does not exist.

Related: [[slack-oauth]], [[slack-inbound-processing]], [[notifications]], [[workspace-authorization]], [[untrusted-input]]
