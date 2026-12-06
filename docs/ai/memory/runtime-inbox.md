---
name: runtime-inbox
description: "How the runtime records, acks and dedupes pushed events (RT-007): the received/dispatching/done states, why a failed dispatch is not retried, and the same-frame-id rule for resends"
metadata:
  type: project
  modified: 2026-12-04
---

# Runtime inbox

`runtime/internal/inbox` keeps a bbolt file of pushed frames keyed by frame id. Its handler records the frame (`received`), sends `runtime.event_ack`, marks it `dispatching`, dispatches, then marks it `done`. Frame types outside the ackable set pass straight through.

- **An ack means recorded, not executed.** No ack is sent if the record cannot be committed.
- **A failed dispatch is not retried.** The record stays `dispatching` because the work may have started, and a resend is only re-acked. This gives at most one execution per event. `Pending` lists the leftovers for RT-009 to reconcile. Retrying "on failure" looks tempting and would double-run an adapter.
- **A frame stuck in `received`** means the ack send failed, so the next copy is acked and dispatched.
- **The server must resend with the same frame id.** The frame id is the dedupe key and the ack's `event_id` (a contract for MSG-008).
- **Handler errors close the connection with 1011**, so dispatch must hand work off and return quickly.
- `done` records older than 14 days are pruned on `Open` (see the retention note below). bbolt locks the file, so a second `agenthub` gets "state file ... is in use".
- **`agenthub start` (RT-006) wires it:** the inbox lives at `$XDG_STATE_HOME/agenthub/inbox.db` (else `~/.local/state/agenthub/inbox.db`), `in.Handler` sends acks through `supervisor.Send` (the current session, `ErrClosed` between sessions) and dispatch only logs type and frame id until adapters exist. A handler error closes the session with 1011 and the supervisor reconnects; the server resends the unacked frames. See [[runtime-reconnection]].
- **`done` means handed off, not finished** (ADP-001). Dispatch calls `AgentAdapter.Start` with the executor's long-lived ctx and returns once it returns, so a `done` record can still have a running execution. RT-009 reconciles those. See [[adapter-interface]].

Related: [[message-routing]]

**Retention decided in RT-009 (2026-12-05):** `done` records are kept 14 days, not 7. A resend can arrive up to the server's pending TTL (`DELIVERY_PENDING_TTL`, 7 days default) after its last push, so a 7-day prune could run a frame twice. The constant must grow if that TTL is raised. Test: `TestOpenPrunesOldDoneRecordsButKeepsUnfinishedOnes` checks 8 days kept and 15 days pruned. Reconciliation of held/running work is in [[runtime-reconciliation]].

**Holds (SEC-006 runtime half, 2026-12-05):** a second bucket, `holds`, keyed by delivery id, keeps each held execution's frame until its owner approves or denies it. The events bucket cannot do this, because a held frame is already `done` there. `PutHold`, `DeleteHold` and `Holds` are the `execution.HoldStore` the dispatcher writes through. Held records hold message content; they are deleted on a decision and expire after `hold_ttl`. See [[execution-approvals]].

**Reports (2026-12-05):** a third bucket, `reports`, keyed by frame id, keeps each `execution.status` frame until the server's `execution.status_ack` removes it (`PutReport`, `DeleteReport`, `Reports`). It is how a report survives a dropped connection or a restart. See [[approvals-followup]].

**Ack after apply (2026-12-05):** `Inbox.AckAfter(types, send, run, next)` wraps the handler for frames whose ack must mean applied. It records the frame, calls `run(ctx, f, done)` and returns (the read loop is never held). `done` marks the record `done`, then acks. A record that is not `done` is run again on resend, so it is at least once and `run` must be idempotent; a `done` record is only re-acked. Only `execution.cancel` uses it; deliveries and decisions keep the at-most-once rule above. `done` marks before sending, so a lost ack send gets a re-ack, not a second run. See [[execution-cancel]].
