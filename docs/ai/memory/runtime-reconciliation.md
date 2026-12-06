---
name: runtime-reconciliation
description: "How the runtime and server agree on held and running work after a reconnect (RT-009): the runtime.reconcile frame, why it reuses the ack mark, the 10000-id cap, and why resends never run twice: read before touching runtime.reconcile, the dispatcher's InFlight, or the inbox retention"
metadata:
  type: project
  modified: 2026-12-05
---

# Runtime reconciliation

Decided in RT-009 (#48), 2026-12-05. Code: `runtime/internal/execution` (`InFlight`), `runtime/internal/connection` (`Options.InFlight`, `reconcileFrame`), `runtime/internal/cli/start.go`, `backend/internal/deliveries/ack.go` (`ReconcileInFlight`, `HandleReconcile`), `packages/contracts/schemas/frames/runtime.reconcile.v1.json`. Protocol: `docs/protocols/runtime-websocket.md` (Reconciliation). Builds on [[runtime-inbox]], [[delivery-push-and-ack]] and [[delivery-sweeper]].

- **One frame per connection.** `runtime.reconcile` carries `in_flight`, the frame ids of deliveries the runtime holds for approval or is running. `connection.Dial` writes it right after `runtime.hello` when `Options.InFlight` is set, so the server sees it before any new work.
- **Same mark as an ack.** A runtime only holds work it has recorded, so the server calls `Acknowledge` for each id. That reuses the `(runtime_id, frame_id)` match and the `message.acknowledged` outbox row, and it stops the sweeper from resending or failing rows the runtime has. Unknown or other-runtime ids change nothing.
- **Finished work is not reported.** `InFlight` drops a frame when its execution goroutine ends. Its ack was already sent before dispatch, so the server does not need it.
- **Cap at 1000 ids** (`maxInFlight`, the schema's `maxItems`). The gateway reads at most 64 KiB per frame (`backend/internal/gateway` `maxFrameBytes`), and a longer frame is closed with 1009, so every reconnect would loop. 1000 uuids are about 40 KB. Cut-off ids stay unacked on the server, which resends them, and the inbox re-acks them. Raise the cap only together with the gateway limit.
- **No double execution.** The inbox dedupes by frame id, and the dispatcher's `seen` set dedupes by delivery id. A resend of a held frame is re-acked and not held again. `TestStartReportsInFlightWorkOnReconnectAndDoesNotRunItTwice` proves it end to end: the log shows "execution held for approval" once across two connections.
- **Inbox retention is 14 days**, not 7, so a resend cannot arrive after its record is pruned. See [[runtime-inbox]].
- **Lost runs (2026-12-05, fix/stale-running-executions).** The frame also carries `running` (message and agent ids, cap 200) and `running_complete`. `executions.Service.ApplyReconcile` (`backend/internal/executions/lost.go`, wired in `cmd/api` after the delivery ack) fails every `running` run of the connection's runtime that is not listed, reason `runtime_lost`, via `moveLockedWithReason`; queued and awaiting_approval are untouched; another runtime's runs are never read (the query joins `agents.runtime_id`). `Dispatcher.RunningSet` is memory running plus every run with a pending (unacked) report, so a run that finished offline is not failed before its report lands. `running_complete` is a flag, not "field present", because the generated Go type drops an empty slice (`omitempty`). Over the cap, or an unreadable report store, the runtime omits the flag and the server fails nothing. Why not truncate: a partial set would fail runs the runtime has.
- **Restart.** Inbox bucket `runs` (delivery id to message and agent id) is written before the adapter starts and deleted after the final report is stored. `Restore()` reports each leftover as `failed` with reason `runtime_restarted` through the report store and deletes it, unless a final report for that delivery is already pending (crash between store and delete).
- **Backstop.** `executions.RuntimeLostSweeper` in the worker: `running` run, runtime `offline` and `last_heartbeat_at` older than `EXECUTION_RUNTIME_LOST_TTL` (15m) on the database clock; `EXECUTION_SWEEP_INTERVAL` 30s. No max-run-age rule: an online runtime that reported its run must never lose it.
- **Gaps:** an agent that loses its inbox file (reinstall) can still be re-run, since the runtime has no record of what it did. A delivery the server already expired (`failed`, reason `expired`) is not revived by a runtime report, only by a late ack for `max_attempts`. Outcome is reported by `execution.status`, see [[approvals-followup]].

**Checked 2026-12-05 (cancel ack-after-stop):** reconciliation does not clear a server run stuck `running` after a runtime crash. `ReconcileInFlight` only acks delivery rows, a restarted runtime has no record of its running executions (`InFlight` is memory only), and no job expires stale running runs. A user-cancelled run is unaffected because the server marks it `cancelled` when the user cancels. See [[execution-cancel]].

Related: [[runtime-reconnection]], [[task-execution-dispatch]]
