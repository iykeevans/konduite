---
name: task-execution-dispatch
description: "How the runtime turns message.deliver frames into adapter executions (ADP-006 runtime half): resolve, pick adapter, approval hold, cancel, why failures are final: read before touching runtime/internal/execution or the inbox dispatch wiring"
metadata:
  type: project
  modified: 2026-12-05
---

# Task execution dispatch (runtime)

Code: `runtime/internal/execution`, wired in `runtime/internal/cli/start.go`. Builds on [[runtime-inbox]], [[runtime-agent-id-mapping]], [[adapter-interface]]. Rule source: ADR-009.

- **`Dispatcher.Dispatch` is the inbox dispatch function.** Per agent target: `adapters.InputFromDeliver`, `agentmap.Resolve`, adapter by `Key{Provider, Name}` (empty Name = any agent of the provider), then hold or `Start`. A frame with several targets handles all of them and returns the joined errors.
- **Failures are final.** Unknown agent, no adapter or a failed `Start` returns an error; the inbox keeps the record `dispatching` (shows in `Pending`, never `done`) and a resend is only re-acked. The receipt ack is still sent first: it means recorded, not handled.
- **Approval-first.** `config.approval_mode` is `required` (default, also when empty) or `auto`. In required mode targets go to an in-memory held set (`Held`, `Approve`, `Deny`); nothing in message content can approve. Approval must come from the local owner.
- **Executions run under the Dispatcher's `Run` context, not the connection's**, so a reconnect does not kill them. `Cancel(deliveryID)` cancels the context given to `Start`; canceling `Run` cancels all, `Wait` joins them. The events channel is always drained.
- **Dedupe by delivery id** in the Dispatcher as well as by frame id in the inbox, so a re-sent delivery under a new frame id still runs once.
- **Known gaps:** held executions are in memory and the inbox already marked their frame `done`, so a restart loses them (needs the server execution state, ADP-006 backend, and `agenthub approvals`, SEC-006). Executions for one agent and conversation may overlap: no per-agent serialization yet. Events are only logged (ids, type, seq); reporting them to the server is the backend half. `start` registers only the built-in echo adapter until discovery wires real ones.
