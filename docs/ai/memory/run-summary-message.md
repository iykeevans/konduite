---
name: run-summary-message
description: "The one summary message an agent run posts to its conversation when it ends (ADP-006 conservative default), what it may contain, and why raw events are not streamed: read before changing run output in conversations"
metadata:
  type: project
  modified: 2026-12-06
---

# Run summary message

Decided in ADP-006, 2026-12-06, as the conservative default while the product question (stream raw execution events into the conversation as messages?) is open. Code: `runtime/internal/execution/summary.go`, `runtime/internal/cli/summary.go`, `mcpserver.Client.PostMessage`.

- **One message per run, from the runtime.** When a run reaches succeeded, failed or cancelled after its adapter started (or a start fails), the dispatcher calls `Options.Post`. The runtime posts as the agent through `POST /v1/runtime/conversations/{id}/messages` (see [[agent-posting]]), as a reply to the message that started the run. Nothing new on the bus: the content lives only in the message, `message.created` still carries ids.
- **Content.** `Succeeded: <last output event>` (cut to 2000 runes), `Succeeded.`, `Failed.` or `Cancelled.`. Failed runs never carry output or error text, since either may hold secrets. The text is untrusted content like any agent post.
- **Idempotency key** is the status report's frame id (delivery id and status), so a retry cannot duplicate it.
- **Best effort.** A failed post is logged, not stored or retried, and never delays the status report. Held runs cancelled or expired before they start, and runs lost to a crash, post nothing.
- **Not built:** per-event streaming into the conversation. The dashboard already reads events from `GET /executions/{id}/events` and the realtime feed.
- **Hazard:** the summary is a normal agent message, so the router delivers it to the other agent participants of the conversation, and each gets an approval-gated run. Revisit if conversations with several agents become common.

Related: [[agent-executions]], [[task-execution-dispatch]]
