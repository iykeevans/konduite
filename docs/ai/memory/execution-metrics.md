---
name: execution-metrics
description: "OBS-005 execution metrics: recorded in-process by the executions service after commit (not from the bus), the four instruments and their bounded labels, why no consumer or dedupe table, and and that every transition path is counted; read before changing executions metrics or adding a transition path"
metadata:
  type: project
  modified: 2026-12-05
---

# Execution metrics

Decided in OBS-005 (#36), 2026-12-05. Code: `backend/internal/executions/metrics.go`, `metrics_test.go`. Same shape as the delivery and session metrics: `WithMeterProvider` option on `NewService`, global provider by default.

- **Recorded where the transition commits, not from the bus.** A worker consumer on `agent_execution.*` would be at-least-once, so a redelivery double-counts, and deduping needs a table. There is no migration range for this ticket. `observeStarted` and `observeTransition` run after `repo.Start` created a run or `repo.Transition` changed one, so each committed change counts once and a refused or idempotent call counts nothing.
- **Transition returns `from`.** `Repository.Transition` returns the prior status so the service can see an exit from `awaiting_approval` without an extra read. Approval wait reads the run's history only on that exit edge, to find the latest `awaiting_approval` row.
- **Provider** comes from `Repository.AgentProvider` (the agent's `provider` column). A failed lookup labels `provider="unknown"` and never fails the request.
- **Instruments:**
  - `konduite.execution.started` (counter, `provider`).
  - `konduite.execution.completed` (counter, `provider`, `state`). Failures are `state=failed`.
  - `konduite.execution.duration` (histogram, seconds, `provider`, `state`): `finished_at - created_at`, terminal states only.
  - `konduite.execution.approval_wait` (histogram, seconds, `provider`, `outcome`): `approved` (to queued) or `cancelled`. The machine does not tell a denial from a cancel.
- **Labels stay bounded:** provider, state and outcome only. Run, agent, message and conversation ids never become attributes.
- **Every path is counted (corrected 2026-12-06).** Running, succeeded and failed are driven by the runtime's `execution.status` report through `status.go` `ApplyStatus`, and the lost-run paths (reconcile, restart report, offline sweeper) fail runs through the same code, so they all reach `observeTransition`. Runs start `awaiting_approval` by default and approve/deny moves them out. A new transition path must call `observeTransition` after its commit and have a test that drives it, including `failed`.

Related: [[agent-executions]], [[delivery-push-and-ack]], [[task-execution-dispatch]]
