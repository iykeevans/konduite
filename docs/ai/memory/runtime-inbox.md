---
name: runtime-inbox
description: "How the runtime records, acks and dedupes pushed events (RT-007): the received/dispatching/done states, why a failed dispatch is not retried, and the same-frame-id rule for resends"
metadata:
  type: project
  modified: 2026-12-05
---

# Runtime inbox

`runtime/internal/inbox` keeps a bbolt file of pushed frames keyed by frame id. Its handler records the frame (`received`), sends `runtime.event_ack`, marks it `dispatching`, dispatches, then marks it `done`. Frame types outside the ackable set pass straight through.

- **An ack means recorded, not executed.** No ack is sent if the record cannot be committed.
- **A failed dispatch is not retried.** The record stays `dispatching` because the work may have started, and a resend is only re-acked. This gives at most one execution per event. `Pending` lists the leftovers for RT-009 to reconcile. Retrying "on failure" looks tempting and would double-run an adapter.
- **A frame stuck in `received`** means the ack send failed, so the next copy is acked and dispatched.
- **The server must resend with the same frame id.** The frame id is the dedupe key and the ack's `event_id` (a contract for MSG-008).
- **Handler errors close the connection with 1011**, so dispatch must hand work off and return quickly.
- `done` records older than 7 days are pruned on `Open`. bbolt locks the file, so a second `agenthub` gets "state file ... is in use".
- Nothing calls the handler in production yet. RT-006's `agenthub start` should open the inbox and pass `in.Handler(...)` to `connection.Dial`.
- **`done` means handed off, not finished** (ADP-001). Dispatch calls `AgentAdapter.Start` with the executor's long-lived ctx and returns once it returns, so a `done` record can still have a running execution. RT-009 reconciles those. See [[adapter-interface]].

Related: [[message-routing]], [[adapter-interface]]
