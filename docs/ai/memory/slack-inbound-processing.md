---
name: slack-inbound-processing
description: "How a stored Slack event becomes a platform message (SLACK-004): posts as the mapped member, final skips, trigger rule, idempotency key: read before touching inbound processing, Slack mapping modes, or the slack-inbound consumer"
metadata:
  type: project
  modified: 2026-12-05
---

# Slack inbound processing

Built in SLACK-004 (#84), 2026-12-05. Code: `backend/internal/integrations/inbound_processor.go`. The consumer is wired in `backend/cmd/worker/main.go` as durable `slack-inbound` on `agenthub.integration.event_received`.

- **Posts as the mapped workspace member.** The sender's Slack user id resolves through a `kind user` mapping to a member, and the message goes through `messages.Service.PostFromSlack` (trust origin `trust.Slack`, see [[untrusted-input]]) with that member's principal. The member's own `Changeable` check decides whether it lands. Slack content and the mapping grant nothing beyond that.
- **Every event with a decision is final.** A forwarded event, a skipped one (unmapped channel or user, bot or subtype, not triggered, incomplete) and a refused one (conversation not visible or not contributable, invalid content) all get `processed_at` set and are never revisited. A mapping created later does not replay old events.
- **Only transient failures retry.** A failed post, lookup or mark returns an error. The message idempotency key `slack:<inbound_event_id>` makes a retry return the original message instead of a second one. Missing rows and malformed deliveries are `nats.Permanent`.
- **Trigger mode** forwards a message only when its text starts with `/` or contains `<@`. The check does not look at which user is mentioned (the bot user id is stored but not used here), so a mention of anyone counts. Mirror mode forwards every eligible message.
- **Only `message` events are forwarded.** `app_mention` is skipped so a mention is not posted twice once the app subscribes to both. Bot and subtype messages, Konduite's own echoes and the bot user are dropped (see [[slack-loop-prevention]]).
- **Metadata:** `source: slack`, `untrusted: true`, and `slack` with channel id, user id, ts and thread_ts. Logs carry the outcome only, never message text.
- **Thread replies** go under their root through [[slack-thread-mapping]]; a reply whose root is unknown posts top-level (`forwarded:unthreaded`).
- **Not built yet:** metrics for outcomes. Health is recorded per attempt (see [[integration-health]]); revoked integrations are still processed inbound, as the ticket does not ask for a refusal. Outbound mirror guard: see [[slack-loop-prevention]].

Related: [[slack-oauth]], [[message-ordering-and-idempotency]], [[consumer-retry-and-dlq]], [[workspace-authorization]]
