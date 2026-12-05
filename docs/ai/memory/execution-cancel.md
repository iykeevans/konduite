---
name: execution-cancel
description: "Cancel of a queued or running agent run reaches its runtime (CANCEL-FRAME): the execution.cancel frame, its table and push/ack path, the runtime stop-or-drop and report, what a cancel while awaiting does, and the queued-at-routing approval that closes the mode-flip hole: read before touching cancel, execution_cancels, or how a runtime stops an adapter"
metadata:
  type: project
  modified: 2026-12-05
---

# Execution cancel (CANCEL-FRAME)

Builds on [[agent-executions]], [[execution-approvals]], [[delivery-push-and-ack]] and [[task-execution-dispatch]]. Code: `backend/internal/executions/repository.go` (`Transition`, `enqueueCancel`), `route.go` (queued approval), `backend/internal/deliveries/{pusher,push,frame,ack}.go`, `runtime/internal/execution/dispatcher.go` (`cancelFrame`, `stop`). Migration `00180`. Contracts: `frames/execution.cancel.v1.json`, `events/runtime.cancel.v1.json`.

- **Frame.** `execution.cancel` carries `execution_id`, `message_id`, `agent_id` only. Its frame id is the `execution_cancels` row id, so resends dedupe on the runtime's inbox.
- **When it is written.** Only on the user's cancel (`Transition` to cancelled) from `queued` or `running`, in the same transaction as the status change, with a `runtime.cancel` outbox event on `agenthub.rt.<id>.deliver` to wake the pusher. A cancel from `awaiting_approval` keeps the denial decision (the runtime drops its hold). A cancel of a finished run gets 409, and a repeat cancel changes nothing, so neither writes a row. Runtime reports (`ReportStatus`) never write a cancel, which stops a report from echoing back to the runtime.
- **Push and ack.** The pusher drains deliveries, then decisions, then cancels, each pass. Cancels go mark-then-send. A connect resends every unacked cancel, so a runtime that was offline gets it on reconnect. `runtime.event_ack` sets `acked_at` in the same ack transaction as deliveries and decisions.
- **Runtime.** `cancelFrame` finds the running run by `(message_id, agent_id)` and cancels its context once (`stop` removes it, so a resend finds nothing). A held run is dropped with `Deny`. Either way the runtime reports `cancelled` through the report store, and a run it does not hold is acked and ignored. The server's `cancelled` to `cancelled` report is a no-op.
- **Mode-flip hole closed.** A run queued at routing time had no decision, so a required stamp or a runtime that flipped to required would hold it forever (until `hold_ttl`). `RouteStarter` now records an `approved` decision (`enqueueDecision`) for each run it queues, in the router transaction. A held delivery is released by it; an auto run ignores it. The stamp rules are unchanged.
- **Tests.** Table tests in `deliveries/cancel_test.go` and `runtime/internal/execution/cancel_test.go`; integration in `executions/cancel_integration_test.go` and `route_integration_test.go`; e2e in `backend/e2e/cancel_test.go` (running run stops once and ends cancelled; cancel while offline is applied on reconnect). The e2e runtime uses `runtimetest.Options.Blocking`, whose adapter runs until canceled and signals `Stopped()`.
- **Known gaps.** A runtime acks a frame before dispatching it, so a crash between the ack and the stop loses the cancel (the same at-most-once rule as decisions). The spec's "until acked or the run is terminal" is implemented as "until acked": a cancel row only exists once the server has already made the run terminal.
