# Runtime WebSocket protocol

Decided in ADR-007. Server: `backend/internal/gateway`. Client: `runtime/internal/connection`.

## Endpoint

`GET /v1/runtime/connect`, upgraded to a WebSocket. It sits outside `/api/v1` and the Supabase auth chain.

- Authentication: `Authorization: Bearer <runtime access token>` (from `POST /v1/runtime/token`). The token is never accepted in the URL or query string. A missing, forged or expired token gets `401` before the upgrade, using the standard error envelope.
- The runtime, workspace and user come from the token. Frames carry no tenant fields.
- One connection per runtime. A newer connection for the same runtime replaces the old one, which is closed with 4002.

## Frames

Every message is one text frame holding JSON that validates against `packages/contracts/schemas/frame.json`: `id` (uuid), `type`, `version`, `sent_at`, optional `correlation_id`, and `data`, which validates against `frames/<type>.v<version>.json`. Binary messages and frames over 64 KiB (server side) are refused. Both sides validate every frame they receive, and the client validates what it sends.

| Direction | Type | Notes |
| --- | --- | --- |
| runtime to server | `runtime.hello` | Must be the first frame. Announces the runtime version, its agents and its `approval_mode` (`required` or `auto`; absent counts as required). |
| runtime to server | `runtime.heartbeat` | Every 15 seconds after hello, with an empty `data`. See Presence. |
| runtime to server | `runtime.event_ack` | Receipt ack for a pushed frame; see Acknowledgement. |
| runtime to server | `runtime.reconcile` | Once per connection, right after hello: the frame ids of deliveries the runtime holds for approval or is running, and the runs it is running. See Reconciliation. |
| runtime to server | `execution.status` | Where a run is: `running`, `succeeded`, `failed` or `cancelled`, by `message_id` and `agent_id`, and an optional `reason` (`runtime_restarted`, only with `failed`). Ids and status only. The frame id derives from the delivery id and the status. See Approvals. |
| runtime to server | `runtime.session.discovered` | A provider session found for one of the runtime's agents; see Sessions. |
| runtime to server | `runtime.session.updated` | A session changed state; `status: ended` ends it. See Sessions. |
| server to runtime | `message.deliver` | One message for this runtime, with the delivery rows it covers. Carries content; the socket is authenticated and runtime-scoped. Each target carries `approval` (`auto` or `required`), the effective mode. |
| server to runtime | `execution.status_ack` | Receipt for an `execution.status` frame (`event_id`). The runtime keeps a report until it arrives. |
| server to runtime | `execution.decision` | An owner's approval or denial of a run the runtime holds. Ids and status only; the frame id is the decision's id. See Approvals. |
| server to runtime | `execution.cancel` | A user's cancel of a run the runtime may be running or holding. Ids only; the frame id is the cancel's id. The runtime stops or drops the run and reports `cancelled`. See Cancel. |

## Lifecycle

1. The runtime dials and sends `runtime.hello` immediately.
2. The server closes with 4001 if hello has not arrived within 5 seconds, and with 1008 if the first frame is anything else or is invalid.
3. After hello the server syncs the announced agents and subscribes to `agenthub.rt.<runtime_id>.>` on NATS. The subscription ends when the connection does.
4. The server pings every 30 seconds and drops a peer that does not pong within 10 seconds. The client does the same. WebSocket ping/pong is protocol-level and carries no frame.

## Presence

The server stores each runtime's `status` (online/offline) and `last_heartbeat_at` (RT-005).

- A completed hello marks the runtime online and emits `runtime.connected`, also when it was already online.
- Each `runtime.heartbeat` refreshes `last_heartbeat_at` and emits nothing. A heartbeat from a runtime marked offline brings it back online with `runtime.connected`.
- A connection that ends, unless a newer one for the runtime replaced it (4002), marks the runtime offline and emits `runtime.disconnected` with reason `closed`.
- The worker checks every 15 seconds on the database clock and marks runtimes offline after 45 seconds without a heartbeat, with reason `heartbeat_timeout`.
- Going offline also sets the runtime's agents offline, so their derived status follows.

## Acknowledgement

The runtime records each event it must act on in a local bbolt file (`runtime/internal/inbox`) and only then sends `runtime.event_ack` with `event_id` set to the pushed frame's `id`. An ack means the event is durably recorded. It says nothing about execution.

- **Resends keep the frame id.** The server must resend an unacknowledged delivery with the same frame `id`, because that id is the dedupe key (MSG-008).
- A `message.deliver` frame id is derived from the runtime and the delivery ids it covers, and recorded on those rows (`message_deliveries.frame_id`) before the frame is sent. The ack finds the rows by `(runtime, frame id)`; the runtime comes from the verified token, so a runtime can only ack its own rows. A repeat or unknown ack changes nothing.
- On connect the server pushes everything the runtime has not acknowledged, including rows sent on an earlier connection. Within a conversation, frames go out in sequence order.
- Rows that join a message later (for example after a dead-letter replay) go out as a new frame with a new id, never under the old one.
- The worker resends a delivery that stays unacknowledged for 30 seconds, under the same frame id, up to 5 pushes. After that the delivery is marked failed and the sender is notified (`message.delivery_failed`). A delivery that sits unsent for 7 days also fails. An ack that arrives after a failure for too many attempts still counts and clears the failure; an ack for an expired delivery does not.
- A duplicate is acked again and not dispatched again.
- If the ack could not be sent, the next copy of the frame is acked and dispatched.
- If dispatch failed, the event is not retried automatically, since the work may have started. State reconciliation after a reconnect is RT-009.
- Only one `agenthub` process can use the state file at a time.

## Sessions

After each connection's `runtime.hello`, the runtime lists sessions for every announced agent whose adapter can list them and sends one `runtime.session.discovered` per session, with `status: idle`. Both session frames carry `provider`, `agent_name`, `session_id`, `status` (`active`, `idle` or `ended`), an optional `title` (at most 200 characters) and `observed_at`. They carry no workspace, runtime, project or conversation id: the server finds the agent by provider and name inside the connection's runtime, so a runtime cannot touch another runtime's agent (AGENT-006).

- Both frames upsert the session keyed by `(agent, session_id)`. A frame applies only when `observed_at` is not older than the stored activity time, an `ended` session never reopens, and a repeat writes nothing. An `observed_at` more than a minute in the future is treated as now.
- A new session and a status change enqueue `agent_session.created` or `agent_session.updated` in the same transaction. Events carry ids and status only.
- `session_id` and `title` may contain prompt text. The server never logs them and keeps them off the event bus.
- A frame for an agent the runtime has not announced is logged (without the session text) and dropped. Only a database error closes the connection.

## Close codes

| Code | Meaning | Runtime should |
| --- | --- | --- |
| 1000 | Runtime shutting down normally | n/a |
| 1001 | Server shutting down | reconnect |
| 1008 | Invalid or unexpected frame, or binary message | reconnect with backoff, logged at error (a bug, not an auth problem) |
| 1011 | Server error | reconnect |
| 4001 | No `runtime.hello` within 5 seconds | reconnect |
| 4002 | Replaced by a newer connection for the same runtime | stop; `agenthub start` exits non-zero |
| 4003 | The token's runtime no longer exists | stop, run `agenthub login` |
| 4004 | The runtime's credential was revoked | stop, run `agenthub login` |

## Reconnection

`agenthub start` (RT-006, `runtime/internal/supervisor`) keeps the connection up. Before every dial it exchanges the stored credential for a fresh access token, so an expired token is never presented. After a drop it waits a random time between zero and `min(30s, 500ms * 2^n)` (full jitter) and dials again. The count resets only after a connection stayed up for 30 seconds, so a server that accepts and then drops cannot cause a reconnect storm. Everything except the stop cases above, including a handler error and any dial error, is retried. A 401 at connect with a fresh token, a missing credential and a rejected credential stop with "run agenthub login".

The runtime announces an empty agent list in `runtime.hello` until adapters are wired (RT-008). The server resends unacknowledged frames on each connect under the same ids, so the supervisor keeps no delivery state.

## Reconciliation

Right after `runtime.hello`, the runtime sends `runtime.reconcile` with `in_flight`: the frame ids of deliveries it holds for approval or is running (RT-009). The server treats each listed frame as received, through the same mark as an ack, so it stops resending or failing work the runtime already has. Frames the runtime has finished are not listed; their acks were already sent. The list says nothing about outcome. The runtime keeps the frame ids of held and running work until the execution ends, and caps the list at 1000 ids (the schema limit, which keeps the frame under the gateway's 64 KiB read limit); ids cut off are still unacked on the server, so they are resent and re-acked.

The same frame can carry the runs the runtime has: `running` (message and agent ids, at most 200) and `running_complete: true`. When `running_complete` is true the list is the runtime's whole set, and the server fails every run it has as `running` for this runtime that is not listed, with reason `runtime_lost`, through the normal state machine (history row, `agent_execution.updated` with `reason`, metrics, one transaction per connection). `queued` and `awaiting_approval` runs are never touched. The set holds the runs the runtime is running plus any run it still owes an unacked status report for, so a run that finished while offline is finished by its report and not failed first. A runtime that cannot list its runs (an older one, more than 200, or an unreadable inbox) omits `running_complete` and the server fails nothing. The runtime records each started run in its inbox before the adapter starts and removes it after the final report is stored; at startup a leftover record is a run the previous process lost, so the runtime reports it `failed` with reason `runtime_restarted` (unless its final report is already stored) and clears the record. A worker sweeper is the backstop for a runtime that never comes back: a `running` run whose runtime has been offline longer than `EXECUTION_RUNTIME_LOST_TTL` (default 15 minutes, database clock) fails with `runtime_lost`. Runs of an online runtime are never swept.

Resends never run work twice. The runtime inbox keeps done records for 14 days, longer than the default 7-day pending TTL, so a resend of an already-handled frame is only re-acked.

A revoked runtime's access token is rejected at connect (401), at `GET /v1/runtime/self` and on `/v1/runtime/agents` (401), and a live connection closes with 4004 when the API instance holding it sees the `runtime.revoked` event.

## Approvals

A run waits for its owner (ADR-009). The runtime holds a delivery whose `approval` is not `auto`, or any delivery when its own `approval_mode` is not `auto`. The server stamps `approval: auto` only when the workspace policy and the runtime both say `auto`, so neither side alone can loosen the gate.

An approval or denial made on the server becomes an `execution.decision` frame. The server sends it after the deliveries of the same pass, only once the runtime has the delivery it answers, and it stays unacked until the runtime acks it, so every connect resends it. The runtime matches the held delivery by `(message_id, agent_id)`: an approval releases it, a denial drops it. A decision for a delivery the runtime does not hold is acked and ignored. The server stops resending a decision once its delivery has `failed` (the runtime never got the run), and an `approved` one also once its run left `queued` (started, finished or cancelled); a `denied` one is resent until acked, because the runtime must drop its hold. Held deliveries are persisted in the inbox file, so they survive a restart and are reported in `runtime.reconcile` until decided.

The server records the run itself: when the router inserts a delivery for an agent it inserts an execution in the same transaction, `awaiting_approval` or, when both modes are `auto`, `queued`. A delivery whose run is still `awaiting_approval` is always stamped `required`, whatever the modes say by the time it is pushed.

The runtime reports what happens to a run with `execution.status`: `running` when the adapter starts, then `succeeded`, `failed` or `cancelled` from its terminal event, `failed` when the adapter cannot start, and `cancelled` when it drops a hold that waited longer than `hold_ttl` (default 7 days). The server takes the runtime from the connection, applies the report to its state machine and answers `execution.status_ack`. A repeat, a report for no run, or one the state machine refuses is acked and changes nothing, so resending is safe. The runtime writes each report to its inbox before it sends it, deletes it on the ack, and resends what is left after every connect.

The owner decides from the runtime with `agenthub approvals`, which calls `/v1/runtime/approvals` and `/v1/runtime/executions/{id}/approve|deny` with the runtime access token. The server acts as the runtime's registering user and `authz.Can` checks that user's current role.

## Cancel

A cancel the user makes on a queued or running run becomes an `execution.cancel` frame (`execution_id`, `message_id`, `agent_id`). The server sends it after the deliveries and decisions of the same pass and keeps it unacked until the runtime acks it, so every connect resends it: a runtime that was offline gets it on reconnect. The runtime matches the run by `(message_id, agent_id)`. A running adapter has its context canceled, once; a held delivery is dropped without running. Either way the runtime reports `cancelled` with `execution.status`, and the server treats that as a no-op when it already has the status. A cancel for a run the runtime does not hold is reported cancelled and acked, with no error. Unlike other pushed frames, the runtime acks `execution.cancel` only after the adapter has stopped and the report is stored, so an ack means applied. A slow adapter delays the ack but not other frames; after a stop timeout (10 seconds by default) the runtime reports and acks anyway. A cancel that was not acked, because the runtime crashed or the connection dropped first, is resent on connect and applied again; a resend while the first is still stopping does not stop the adapter twice. A run cancelled while awaiting approval gets the denial decision instead, as before.

A run created `queued` at routing time gets an `approved` decision as well. If the workspace or runtime mode flips to `required` before the delivery is pushed, the runtime holds it and that decision releases it; otherwise the decision finds no held run and is ignored.
