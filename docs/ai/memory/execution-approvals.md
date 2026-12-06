---
name: execution-approvals
description: "Approval gate for agent executions (SEC-006), both halves: stricter-of effective mode and its stamp on deliveries, the workspace policy table, who may approve and the runtime-credential path, the execution.decision transport and reconnect, persisted holds and their expiry: read before touching execution approval, the policy table, the runtime's held runs or agenthub approvals"
metadata:
  type: project
  modified: 2026-12-05
---

# Execution approvals (SEC-006)

Rule source: ADR-009. Server code: `backend/internal/executions` (`policy.go`, `runtime_handler.go`, `enqueueDecision` in `repository.go`), `backend/internal/deliveries` (`frame.go` stamp, `pusher.go` decisions, `ack.go`). Runtime code: `runtime/internal/execution` (`Restore`, `Decide`), `runtime/internal/inbox/holds.go`, `runtime/internal/auth/approvals.go`, `runtime/internal/cli/approvals.go`. Migrations `00110` (policy) and `00165` (runtime mode, decisions). Builds on [[agent-executions]] and [[task-execution-dispatch]].

- **Effective mode is the stricter of two.** `executions.Effective(workspace, runtime)` returns `auto` only when both say `auto`. Anything else (unknown, missing, `required`) is `required`. The runtime's mode is the one its last `runtime.hello` sent (`agent_runtime_instances.approval_mode`, NULL when it sent none). `deliveries` cannot import `executions` (cycle), so `approvalStamp` repeats the rule.
- **Each delivery is stamped** `approval: auto|required` in `message.deliver` targets (`auto` only when both sides say `auto`). The runtime runs a target now only when its own mode is `auto` and the stamp is `auto`.
- **Workspace policy** is the `execution_policies` table (one row per workspace, `mode` in `required|auto`). No row means `required`. Nothing sets it through the API yet; it is set in SQL.
- **A new run starts `awaiting_approval` when the effective mode is `required`, `queued` otherwise.** The agent's runtime mode is read in `Start` through `AgentRuntime`. The same-message idempotency rule from ADP-006 is unchanged.
- **Who approves:** workspace owner or admin, through `workspace.executions.approve` (`authz.Can` on the execution's workspace). Non-members get 404, members without the role 403, agents 404. Message content never reaches `Can`. The user confirmed this (2026-12-05).
- **Runtime path (decided 2026-12-05, ADR-009 updated; the user confirmed it later the same day, so it is settled, not open).** `agenthub approvals list|approve|deny` calls `/v1/runtime/approvals` and `/v1/runtime/executions/{id}/approve|deny` with the runtime access token (`VerifyActive`). `RuntimeApprove` checks the run's agent is on that runtime (else 404), then calls the normal `decide` as the runtime's **registering user**, so `authz.Can` checks that user's role on each call. The user's login session is not stored (RT-002), so this is the only CLI path. A revoked runtime gets 401.
- **Transitions:** `POST /executions/{id}/approve` moves awaiting to queued, `.../deny` moves awaiting to cancelled. Repeating the same decision returns the run unchanged. Any other state gives 409. The status change, its history row, the outbox event and an `approval.granted` or `approval.denied` audit row (resource `agent_execution`, ids only) commit in one transaction.
- **Cancel while awaiting is a denial to the runtime.** `moveLocked` writes an `execution_decisions` row `denied` for any move out of `awaiting_approval` that is not an approval, so the runtime drops the hold it still has.
- **Decision transport.** The same transaction inserts `execution_decisions` (the row id is the frame id, `sent_at`/`acked_at` track delivery) and an outbox `runtime.decision` event with subject `agenthub.rt.<id>.deliver`, which wakes the runtime's push loop. The pusher sends, per pass and after that pass's deliveries, each unacked decision whose delivery the runtime already has (not `pending`), mark-then-send. On connect it resends every unacked decision (that is the reconcile for decisions made while the runtime was offline). The runtime's `runtime.event_ack` for the frame sets `acked_at`. A decision is `execution.decision` (ids and `approved|denied`).
- **Runtime side.** `Dispatcher.Decide` matches the held delivery by `(message_id, agent_id)`: approved calls `Approve`, denied calls `Deny`. A decision for a delivery it does not hold is acked and ignored (already decided, lost, or never arrived). Frames on one connection are handled in order, so the held run exists before its decision is read.
- **Persisted holds.** A held delivery is written to the inbox's `holds` bucket (key delivery id, value the frame plus adapter key) before it is held in memory; a failed write fails closed. Approve and deny delete the record. `Restore()` at `agenthub start` re-holds the records with no server call and they appear in `runtime.reconcile`. A record whose adapter is gone is logged and kept.
- **Audit and metrics** are unchanged: `approval_wait` is recorded from awaiting on approve and deny.
- **Follow-up (2026-12-05), see [[approvals-followup]]:** every agent delivery now gets its run row from the router (so a text message in required mode has something to approve), the runtime reports running and the final status, holds expire after `hold_ttl`, and decisions stop resending once they cannot matter.
- **Gaps:**
  - Generic approvals (COL-005) are a separate model with their own table and kind registry, not this one. See [[generic-approvals]].
  - Cancel of a running run reaches the runtime now (`execution.cancel`, see [[execution-cancel]]).
  - A mode flip between routing and push used to leave a `queued` run held with no decision coming. Fixed by an `approved` decision recorded for each run queued at routing.
