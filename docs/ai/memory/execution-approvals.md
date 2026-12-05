---
name: execution-approvals
description: "Approval gate for agent executions (SEC-006): stricter-of effective mode, the workspace policy table, who may approve, the awaiting_approval transitions and their audit rows, and what the runtime does not do yet: read before touching execution approval, the policy table or the runtime's held runs"
metadata:
  type: project
  modified: 2026-12-05
---

# Execution approvals (SEC-006)

Rule source: ADR-009. Code: `backend/internal/executions` (`policy.go`, `decide` in the repository), migration `00110`. Builds on [[agent-executions]] and [[task-execution-dispatch]].

- **Effective mode is the stricter of two.** `executions.Effective(workspace, runtime)` returns `auto` only when both say `auto`. An empty runtime mode means the runtime's local mode is unknown to the server and counts as `required`. The runtime does not report its mode to the server yet, so today every run is held unless a future frame adds it.
- **Workspace policy** is the `execution_policies` table (one row per workspace, `mode` in `required|auto`). No row means `required`. Nothing sets it through the API yet; it is set in SQL.
- **A new run starts `awaiting_approval` when the effective mode is `required`, `queued` otherwise.** The creation event carries that status. The same-message idempotency rule from ADP-006 is unchanged.
- **Who approves:** workspace owner or admin, through `workspace.executions.approve` (`authz.Can` on the execution's workspace). Non-members get 404, members without the role 403, agents 404 (Workspace resources are not granted to agents). Message content never reaches `Can`, so it cannot approve. The user confirmed this (2026-12-05); ADR-009's earlier "runtime's owner" wording was dropped. `NewService(repo, convs, msgs, az, opts...)` takes the Authorizer as a required argument before the metrics options; `Approve`/`Deny` feed `observeTransition` with from=awaiting_approval, so the approval_wait metric covers them.
- **Transitions:** `POST /executions/{id}/approve` moves awaiting to queued, `.../deny` moves awaiting to cancelled. Repeating the same decision returns the run unchanged. Any other state gives 409. The status change, its history row, the outbox event and an `approval.granted` or `approval.denied` audit row (resource `agent_execution`, ids only) commit in one transaction.
- **Gaps:** the runtime does not fetch approved runs or call `Dispatcher.Approve` yet, so an approved run has no effect on the machine (nothing runs: fail closed). Held runs survive a server restart because they are rows, but the runtime's in-memory held set does not. `agenthub approvals` is not built. Generic approvals (COL-005) reuse this table shape later and are not built.
