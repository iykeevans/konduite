---
name: agent-executions
description: "Server side of an agent run (ADP-006 backend): one execution per message and agent, the state machine and its approval gate, receipt vs execution status, cancel rules, and the execution events on the bus: read before touching backend/internal/executions or the runtime's status reporting"
metadata:
  type: project
  modified: 2026-12-05
---

# Agent executions (backend)

Decided in ADP-006 backend, 2026-12-05. Code: `backend/internal/executions`, migrations `00075`/`00076`, `backend/sql/queries/executions.sql`. The runtime half is [[task-execution-dispatch]].

- **One execution per (message, agent).** `UNIQUE (message_id, agent_id)` makes `POST /executions` idempotent without an Idempotency-Key: a retry returns the stored run with 200 and writes nothing. `correlation_id` is minted by the server and unique, and tags the run's events.
- **Who may start one:** a user who may *contribute* to the message's conversation (`conversations.Changeable`), on a `task` message, with the agent a participant of that conversation. Agent principals get 404 for now. Viewers get 403. A hidden conversation gets the same 404 as a missing message.
- **State machine** (`state.go`, table-tested): queued to running, awaiting_approval, cancelled or failed; awaiting_approval to queued (approved) or cancelled (denied); running to succeeded, failed or cancelled. Succeeded, failed and cancelled are final. A run starts `awaiting_approval` when the effective mode is required (the default). Approve and deny are in [[execution-approvals]].
- **Cancel:** an unfinished run goes to cancelled; cancelling a cancelled run returns it unchanged; succeeded or failed gives 409. A cancel from queued or running also writes an `execution_cancels` row and wakes the runtime (CANCEL-FRAME, see [[execution-cancel]]); a cancel while awaiting approval is the denial decision instead.
- **Receipt and execution are separate.** The receipt is `message_deliveries` for (message, agent), read by join and returned as `receipt` (null when the agent never received the message). The execution `status` is the run's own lifecycle. Neither is copied into the other.
- **History:** `agent_execution_events` has one row per transition with `seq` (1 for creation), written in the same tx as the status change. `GET /executions/{id}/events` pages it.
- **Bus:** `agent_execution.created` and `agent_execution.updated` carry ids, statuses and `project_id` only. `project_id` is copied from the conversation when the run starts, so the realtime hub scopes project runs to project members. Both types are on the dashboard allow-list in `realtime/hub.go`.
- **Runs are also created by the router** for every agent delivery, and moved by the runtime's `execution.status` reports (running, then succeeded, failed or cancelled). See [[approvals-followup]].
- **Lost runs (2026-12-05).** A `running` run whose runtime is gone is failed with a reason, never left running: from the runtime's reconcile frame (`runtime_lost`), from the runtime's own post-crash report (`runtime_restarted`), or from the worker's offline-TTL sweeper (`runtime_lost`). The reason is `agent_executions.failure_reason` plus `agent_execution_events.reason` (migration `00195`) and an optional `reason` on `agent_execution.updated`. The REST `AgentExecution` returns it as `failure_reason` and each history row as `reason` (null unless failed; only the two enum values, never runtime free text), mapped in `fromRow`/`Events` and gated on status failed in `toResponse`. See [[runtime-reconciliation]].
- **List (2026-12-06).** `GET /workspaces/{workspaceID}/executions` (filters `project_id`, `agent_id`, `status`; limit and opaque `(created_at, id)` cursor, newest first). Authz is `workspace.conversations.view` (non-members 404) plus `project.view` when `project_id` is given; project runs are filtered in `ListAgentExecutions` like `ListConversations`, so keep the two queries in step. Items have `receipt: null`. The dashboard refreshes on `agent_execution.*` (not `execution.*`).
- **Known gaps:** no audit rows for start or cancel; agent principals cannot start runs; a runtime that acks a cancel and then crashes before stopping its adapter loses the cancel (ack is sent before dispatch, as for every frame).

Related: [[message-routing]], [[message-ordering-and-idempotency]], [[workspace-authorization]], [[task-management]]
