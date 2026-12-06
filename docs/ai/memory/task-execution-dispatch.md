---
name: task-execution-dispatch
description: "How the runtime turns message.deliver frames into adapter executions (ADP-006 runtime half): resolve, pick adapter, approval hold and the server's stamp, decisions from the server, persisted holds, cancel, why failures are final: read before touching runtime/internal/execution or the inbox dispatch wiring"
metadata:
  type: project
  modified: 2026-12-05
---

# Task execution dispatch (runtime)

Code: `runtime/internal/execution`, wired in `runtime/internal/cli/start.go`. Builds on [[runtime-inbox]], [[runtime-agent-id-mapping]], [[adapter-interface]]. Rule source: ADR-009. The approval transport and server side are in [[execution-approvals]].

- **`Dispatcher.Dispatch` is the inbox dispatch function.** It routes by frame type. `message.deliver`: per agent target, `adapters.InputFromDeliver`, `agentmap.Resolve`, adapter by `Key{Provider, Name}` (empty Name = any agent of the provider), then run or hold. A frame with several targets handles all of them and returns the joined errors. `execution.decision`: applied to the held delivery for its message and agent (see below).
- **Failures are final.** Unknown agent, no adapter or a failed `Start` returns an error; the inbox keeps the record `dispatching` (shows in `Pending`, never `done`) and a resend is only re-acked. The receipt ack is still sent first: it means recorded, not handled.
- **Run or hold.** A target runs at once only when the runtime's `approval_mode` is `auto` **and** the server's `approval` stamp on the target is `auto` (the stricter of workspace and runtime). Anything else is held. A missing stamp (an older server) holds. Nothing in message content can approve.
- **Held runs are persisted before they are held in memory.** The record (frame plus provider and name) goes in the inbox `holds` bucket. A write failure leaves the delivery un-held and returns an error, so the run fails closed. `Approve` and `Deny` delete the record. `Restore()` runs once at start and re-holds every record with no server call. A record whose adapter is gone is logged and kept.
- **Decisions.** `execution.decision` matches the held delivery by `(message_id, agent_id)`. Approved calls `Approve`, denied calls `Deny`. No match is not an error: the frame is acked and logged. A decision that fails to apply is logged and the frame is acked, so a bad start is not retried.
- **Executions run under the Dispatcher's `Run` context, not the connection's**, so a reconnect does not kill them. `Cancel(deliveryID)` cancels the context given to `Start`; canceling `Run` cancels all, `Wait` joins them. The events channel is always drained. `execution.cancel` (CANCEL-FRAME, see [[execution-cancel]]) stops a running run or drops a held one by `(message_id, agent_id)`, and reports `cancelled`.
- **Dedupe by delivery id** in the Dispatcher as well as by frame id in the inbox, so a re-sent delivery under a new frame id still runs once.
- **Status reports (2026-12-05).** `start` reports `running`, the adapter's terminal event reports `succeeded|failed|cancelled`, a failed start reports `failed`, an expired hold reports `cancelled`. Each report is stored in the inbox `reports` bucket before it is sent and removed by the server's `execution.status_ack` (handled in `Dispatch`); `ResendReports` runs after every connect. Frame id = SHA1 of delivery id and status, so resends dedupe. See [[approvals-followup]].
- **Hold expiry.** Hold records carry `held_at`; `ExpireHolds` (at `Restore` and every hour via `RunExpiry`) drops holds older than `hold_ttl` (config, default 7 days). A record with no `held_at` is dated on restore.
- **Known gaps:** no per-agent serialization (executions for one agent and conversation may overlap). `start` registers only the built-in echo adapter until discovery wires real ones.
