---
name: m1-roundtrip-gate
description: "What the M1 gate (MSG-013, backend/e2e) wires, what is real and what is still simulated, how it counts adapter runs, and what the mutation checks showed: read before editing the gate or the delivery path it covers"
metadata:
  type: project
  modified: 2026-12-05
---

# M1 round-trip gate

Built in MSG-013 (#63). Code: `backend/e2e/{harness,roundtrip}_test.go` (build tag `integration`, `doc.go` keeps the package visible to `go vet`). The runtime side is `runtime/runtimetest`.

- **Real:** Postgres and NATS containers, the API router (`api.NewRouter`) with the conversation and message handlers and the runtime token routes, the gateway with the production pusher, `gateway.Mux`, acknowledger and presence, `runtimes.Service`, the outbox relay (`Run`, LISTEN driven), the router consumer on `bus.Consume`, the delivery sweeper (`SweepOnce`). Wiring mirrors `cmd/api` and `cmd/worker`: change one, check the harness.
- **Runtime is real (since the MSG-013 follow-up):** `runtimeClient` wraps `runtime/runtimetest`, which is the same wiring as `agenthub start` (`runtime/internal/cli/start.go`): `connection.Dial`, the bbolt inbox `Handler`, `execution.Dispatcher` and the echo adapter, in auto approval mode. The harness supplies only the token (refresh credential exchange), the agent list (a DB lookup standing in for `GET /v1/runtime/agents`) and the fault. Faults go in at the inbox's ack send: `DropAcks` makes the send fail, so the connection closes before the ack leaves; `MuteAcks` drops the ack silently.
- **Still simulated:** user auth (a token map into `auth.Middleware`). The echo is posted by runtime B's own agent through `POST /v1/runtime/conversations/{id}/messages` with the runtime's access token and the `X-Agent-ID` header (see [[agent-posting]]), so the gate checks an agent sender. B's agent is the echo's sender, so B gets no frame for it: the gate expects B one frame, A two, and three acks.
- **Ack before dispatch:** the inbox acks a frame, then runs it. A test that has seen an ack must call `rtm.Quiesce` (the `invocations` helper does) before it counts adapter runs, or it reads 0.
- **Fault changes wait for the inbox (flake fix, 2026-12-05):** the test sees a frame from the `Observe` hook, which runs before the handler sends the ack and reads the fault. Flipping the fault right after `nextFrame` let B's first ack leave healthy, so the row was acked before the sweep and the sweep either requeued it and the ack then won (no re-push, the `nextFrame` timeout) or claimed nothing (`Requeued:0`). The production sweeper and pusher were right. `setMode` now calls `Quiesce` first. Any new test that flips a fault after seeing a frame relies on this.
- **Crash is a clean close:** `Disconnect` cancels the connection context, so the server sees a normal close, not a cut network.
- **No polling:** every wait is a channel receive under `waitFor` (`await`): the gateway `Connected` hook, `message.acknowledged` off the bus, the pusher's frames (via `Observe`), the runtime's wake-up subject. Ordering assertions use a sentinel message posted after the action under test.
- **Cases:** round trip with acks, same-key resend, offline then reconnect, dropped connection (same frame id, inbox dedupes, later duplicate only re-acked), sweeper re-push, replayed `message.created`, revoked runtime (4004, no exchange, 401 at upgrade).

## Mutation checks (2026-12-05)

- Removing only the inbox's done-state dedupe (`prior == stateDone`) does NOT fail the gate. `execution.Dispatcher` keeps its own `seen` map by delivery id, so a re-dispatched frame is not run twice. The two dedupes are a defence in depth; the gate can only see them together.
- Removing both the inbox done-state dedupe and the dispatcher `seen` check fails the gate (dropped-connection and sweeper cases run the adapter 2 times).
- Skipping the ack send entirely fails five of seven gate cases (timeouts on `message.acknowledged`, or on the drop); the replayed-event and revoked-runtime cases need no ack and still pass. Eight failure-suite cases fail too, as the same package.
- Ignoring ack-send errors fails the dropped-connection case.
- Re-checked after the agent-posting change (2026-12-05): the inbox-only dedupe mutation still passes, and removing both dedupes fails the dropped-connection and sweeper cases.

- **Approval cases (2026-12-05, `backend/e2e/approval_test.go`):** with the workspace policy removed and the runtime in required mode, a text message is held and the server run waits; an owner approval through `POST /executions/{id}/approve` (a developer gets 403) runs it exactly once and the run moves queued, running, succeeded off `agent_execution.updated`; a denial drops the hold and cancels the run, and the adapter never runs. A third case checks the auto setup now records its run. The base cases keep the auto workspace and runtime. The harness mounts the execution routes, the status handler and the router's `ExecutionStarter`.
- `TestSweeperRepushUsesTheSameFrameIDAndRunsOnce` is flaky on main as well (about one run in three failed on an unchanged checkout under load, timing out on the re-push); not caused by the approval work.
Related: [[message-routing]], [[delivery-push-and-ack]], [[delivery-sweeper]], [[runtime-inbox]], [[runtime-reconnection]], [[task-execution-dispatch]]
