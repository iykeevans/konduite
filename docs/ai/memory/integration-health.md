---
name: integration-health
description: "Slack integration health (SLACK-009): derived healthy/degraded/revoked status, who writes the health row, the health_changed event and its notification, the list route: read before touching integration status, inbound failure handling, or the owners-and-admins alert"
metadata:
  type: project
  modified: 2026-12-05
---

# Integration health

Built in SLACK-009 (#89), 2026-12-05. Code: `backend/internal/integrations/health*.go`, migration 00150 (`integration_health`), rule in `backend/internal/notifications/integration_health_rules.go`.

- **Status is derived, never stored.** `Health.Status()`: `revoked` if `revoked_at` is set, else `degraded` if `last_error_at` is set, else `healthy`. The row keeps the three facts and a fixed `last_error_code` (`post_failed`); provider text never becomes a code.
- **Writers, all through `updateHealth` (row lock, then the change, then a status diff):**
  - Accepted Slack event (`inbound.go` `RecordEvent`, same tx as the `inbound_events` insert): sets `last_event_at`. `tokens_revoked` or `app_uninstalled` sets `revoked_at`. Slack sends those itself, so nothing polls.
  - Inbound processor (`inbound_processor.go`): a transient failure records `post_failed` and returns the error; any successful pass clears the error before the event is marked processed. A failed health write leaves the event unmarked, so it retries.
  - Install (`Save`): resets the row to clean. Reinstalling is the only way out of `revoked`.
- **Transitions only:** when the derived status moves, `integration.health_changed` v1 (ids and status only) is enqueued in the same tx. Writes that keep the status write nothing to the outbox.
- **Notifications:** owners and admins (`ListWorkspaceManagers`) get kind `integration_health` on `degraded` or `revoked`. Recovery notifies nobody.
- **Read path:** `GET /api/v1/integrations?workspace_id=` behind `workspace.integrations.manage` (owner and admin). Developers get 403, non-members 404. Items are `{data, meta}` with status and times, never the token or team id.
- **Metric:** `integration_health_transitions_total{status}`, counted inside the tx (it can over-count if the tx rolls back).
- **Not built:** no periodic `auth.test` check, so a token revoked without an event shows as healthy until the next event or reinstall. Rate-limit errors from SLACK-008 do not feed `last_error_code` yet. No dashboard.

Related: [[slack-oauth]], [[slack-inbound-processing]], [[notifications]], [[workspace-authorization]], [[untrusted-input]]
