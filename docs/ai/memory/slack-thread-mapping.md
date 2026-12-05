---
name: slack-thread-mapping
description: "How Slack threads map to Konduite parents (SLACK-006): slack_thread_mappings keyed by the root's Slack ts, why parent_id is reused instead of a new column, inbound reply and outbound thread_ts rules, unknown-root fallback: read before touching thread replies, parent_id on Slack posts, or the slack_thread_mappings table"
metadata:
  type: project
  modified: 2026-12-05
---

# Slack thread mapping

Built in SLACK-006 (#86), 2026-12-05. Code: `backend/internal/integrations/inbound_processor.go` (`process`, `ThreadRoot`, `RecordThreadRoot`), `outbound.go` (`replyThread`, `send`), migration `00135_slack_thread_mappings.sql`, queries at the end of `backend/sql/queries/integrations.sql`.

- **Parent link is `messages.parent_id`, not a new column.** `parent_id` already existed (MSG-002/MSG-011) with the composite FK `(parent_id, conversation_id)`, service validation (`ErrParentNotFound` -> 422), the POST/GET field, `message.created`, and `message.deliver`. The SLACK-006 decision text asked for `parent_message_id`; a second column with the same meaning would have split the source of truth. Do not add one.
- **`slack_thread_mappings`** holds one row per thread root: `(integration_id, channel_id, thread_ts) -> message_id`, where `thread_ts` is the Slack `ts` of the root. `UNIQUE (integration_id, message_id)` keeps one Slack root per message. Only top-level messages get a row; replies never do. Ids are length-checked only, not shape-checked, so a valid Slack event can never fail the insert.
- **Inbound:** a top-level forwarded Slack message records its `ts` after a successful post. A reply (`thread_ts` set and not equal to `ts`) looks up the root with `GetSlackThreadRootInConversation`, which joins `messages` so the root must be in the channel's conversation. Found: posted with `parent_id`. Not found: posted top-level and logged as `forwarded:unthreaded`. The content is never dropped for a missing thread. A lookup or record failure is transient and retries; the retry returns the original message, so the root insert stays idempotent (`ON CONFLICT DO NOTHING`).
- **Outbound:** `ChatPoster.PostMessage` takes a `threadTS`, sent as `thread_ts` only when set. A reply's root is found by walking `parent_id` up to a message with no parent (bounded at 32 hops), then `ThreadTS(integration, root)`. Unknown or unmapped roots post top-level. A top-level post records its Slack `ts` as a root before `MarkSent`.
- **Authorization** is unchanged: inbound posts through `messages.Service.Post` as the mapped member; outbound and the lookups are worker reads by id, as in [[slack-outbound-delivery]].
- **Known gaps:** roots written before migration 00135 have no mapping, so replies to them post top-level (a backfill from `integration_outbound_deliveries.external_ts` and inbound metadata is possible but not built). A root skipped by trigger mode has no mapping. A DB failure after Slack accepts a root repeats the known duplicate window in [[slack-outbound-delivery]].

Related: [[slack-inbound-processing]], [[slack-outbound-delivery]], [[message-ordering-and-idempotency]], [[workspace-authorization]]
