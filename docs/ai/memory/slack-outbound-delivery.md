---
name: slack-outbound-delivery
description: "How a platform message reaches a mapped Slack channel (SLACK-005): slack-outbound consumer, one row per (integration, message), Slack-origin echo skip, text escaping, permanent vs transient Slack codes, known duplicate window: read before touching outbound Slack posting or the slack-outbound consumer"
metadata:
  type: project
  modified: 2026-12-05
---

# Slack outbound delivery

Built in SLACK-005 (#85), 2026-12-05. Code: `backend/internal/integrations/outbound.go`, `slack_http.go` (`PostMessage`), migration `00130_integration_outbound_deliveries.sql`. Worker durable `slack-outbound` on `agenthub.message.created`, wired in `backend/cmd/worker/main.go` only when `SLACK_*` is set.

- **One row per (integration, message).** `integration_outbound_deliveries` with `UNIQUE (integration_id, message_id)`. `status` is `pending`, `sent` (with `external_ts`) or `failed` (with a Slack code in `last_error`). A `sent` or `failed` row is final: a redelivery never posts again.
- **Echo guard.** Messages whose metadata says `source: slack` are never sent back. Only `text` messages are mirrored; system and task messages stay on the platform.
- **Replies carry `thread_ts`.** A reply posts under its root's Slack ts from `slack_thread_mappings`; an unmapped root posts top-level. A top-level post records its ts as a root. See [[slack-thread-mapping]].
- **Both channel modes forward.** Trigger mode limits what Slack may start inbound, not what appears outbound.
- **Text is escaped** for `&`, `<`, `>` before posting, so platform text cannot ping `@channel` or inject a link.
- **Permanent vs transient.** Slack refusals in `permanentSlackCodes` (channel gone, not in channel, archived, too long, dead token, missing scope) mark the row `failed` and return `nats.Permanent`. Revoked-token codes also mark the integration revoked and throttling is handled per workspace with a delayed retry; see [[slack-rate-limits]]. Anything else (5xx, transport, unknown codes) records an attempt and retries through the standard consumer retry, then the DLQ.
- **Destinations are independent.** A failure on one channel does not stop the others; a retry skips the rows already final.
- **Token** is opened with the install AAD (`tokenContext`). An unreadable token marks `token_unreadable` and is permanent. The token is never logged; `SlackAPIError` carries the Slack code only.
- **Known gap: duplicate window.** Slack's `chat.postMessage` has no idempotency key. A crash after Slack accepts the post and before the `sent` write posts again. Narrow, but real.
- **Known gap: no `authz.Can` in the worker.** The worker has no user principal. Authorization happens at message write and at mapping creation; the worker reads by id and the composite FKs keep the workspace consistent. Review against the "every worker calls authz.Can" rule before relying on it for new data.

Related: [[slack-inbound-processing]], [[slack-oauth]], [[consumer-retry-and-dlq]], [[untrusted-input]], [[message-routing]]
