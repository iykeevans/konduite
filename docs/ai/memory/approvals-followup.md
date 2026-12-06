---
name: approvals-followup
description: "The SEC-006 follow-up (2026-12-05): the router creates the run row with each agent delivery, the runtime reports run status (execution.status and its ack), hold expiry, and when a decision stops being resent: read before touching how runs are created, reported or pruned"
metadata:
  type: project
  modified: 2026-12-05
---

# Approvals follow-up

Closes the gaps the SEC-006 halves left. Builds on [[execution-approvals]], [[agent-executions]], [[task-execution-dispatch]], [[message-routing]].

- **Every agent delivery gets a run.** `deliveries.Router` calls an `ExecutionStarter` for each agent delivery it inserted, inside its transaction. `executions.RouteStarter.StartForDelivery` stores `queued` when the stricter-of mode is auto, else `awaiting_approval`, with the history row and `agent_execution.created` (`startLocked`, shared with `Start`). `requested_by` is the message's sender (the router has no principal). `UNIQUE (message_id, agent_id)` makes replays and an earlier `POST /executions` no-ops. Why: the runtime already held text deliveries in required mode, but only a task run created by hand had a row to approve, so a plain message never ran by default.
- **The stamp respects the row.** `approvalStamp` returns `required` while the run is `awaiting_approval`, even if both modes are auto at push time, so a mode flip cannot release an unapproved run. The reverse (row `queued`, stamp `required`) would leave a runtime hold with no decision coming, so the router also records an `approved` decision for each run it queues (CANCEL-FRAME, 2026-12-05, see [[execution-cancel]]).
- **Runtime reports.** `execution.status` (`message_id`, `agent_id`, `status`) and `execution.status_ack` (`event_id`) are additive frames under `packages/contracts/schemas/frames`. `Service.HandleStatus` is a `gateway.Mux` handler; `ApplyStatus` validates, calls `Repository.ReportStatus` and returns the ack. The runtime id comes from the connection and the agent must live on it. `reportPath` is the whole policy: queued to running; running to a final state; queued to a final state through running; awaiting_approval to cancelled (an expired hold). Everything else changes nothing, and is still acked. Metrics (`observeTransition`) run after the commit, once per real change. No `authz.Can`: the runtime token is the authorization, as for `runtime.event_ack`.
- **Runtime reliability.** The dispatcher stores each report in the inbox `reports` bucket before sending, deletes it on the ack, and `ResendReports` runs after every connect (start.go and runtimetest). Frame id = SHA1(delivery id, status). The server's ack is not itself acked: a lost ack only causes one more resend.
- **Hold expiry.** `hold_ttl` (runtime config, Go duration, default 7 days, the server's pending TTL). `held_at` is stored in the hold record. `ExpireHolds` at `Restore` and hourly (`RunExpiry`) deletes the record, drops the hold and reports `cancelled`.
- **Decision resend.** `ListUnackedExecutionDecisions` requires the delivery to be `sent` or `acknowledged` (not `failed`), and for `approved` decisions the run to still be `queued`. `denied` decisions keep going until acked.
- **Decided by the user (2026-12-05):** approvers are owner or admin; new runs start awaiting_approval; message content never grants approval; the CLI uses the runtime credential acting as the registering user (confirmed, unchanged).
- **Not built:** COL-005 generic approvals (kinds, requested-action payload, own table). Server-side cancel reaching the runtime is built, see [[execution-cancel]].
- **Pitfalls:** the e2e `TestSweeperRepushUsesTheSameFrameIDAndRunsOnce` is flaky on main too. The harness runtime hello, workspace policy and runtime mode all have to agree: `requireApproval` removes the policy row and sets the client's mode before it connects.
