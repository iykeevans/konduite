---
name: approvals-followup
description: "Design of the SEC-006 follow-up: the router creates the execution row with each agent delivery, the runtime reports run status (execution.status and its ack), hold expiry, and when a decision stops being resent: read before touching how runs are created, reported or pruned"
metadata:
  type: project
  modified: 2026-12-05
---

# Approvals follow-up (design, 2026-12-05)

Draft written before the code; the final note replaces this once the work lands. See the PR description for the full design.

- The router inserts an `agent_executions` row (queued when the effective mode is auto, else awaiting_approval) for each agent delivery in the delivery's transaction.
- The runtime reports `execution.status` (ids and status), the server acks with `execution.status_ack`; reports persist on the runtime until acked.
- Holds expire after `hold_ttl`; decisions stop resending once their delivery failed or an approved run left `queued`.
- Generic approvals (COL-005) are not built.
