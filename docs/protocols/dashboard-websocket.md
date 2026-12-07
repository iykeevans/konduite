# Dashboard WebSocket protocol

Ticket WEB-001. Server: `backend/internal/realtime`. The runtime connector has its own socket, see [runtime-websocket.md](runtime-websocket.md).

The dashboard opens one socket per browser tab and receives the workspace events the signed-in user may see, so pages update without polling. The socket is a hint channel: the database stays the source of truth, and a client refetches after a reconnect because events sent while it was away are not replayed.

## Authentication: ticket in the first frame

A browser cannot set an `Authorization` header on a WebSocket, and AGENTS.md forbids secrets in URLs, so the JWT never goes on the socket.

1. `POST /api/v1/ws/tickets` with the normal `Authorization: Bearer <Supabase JWT>`. The response is `201` `{"data": {"ticket": "<opaque>", "expires_in": 30}}` with `Cache-Control: no-store`. Only user principals get a ticket.
2. Open `GET /api/v1/ws` as a WebSocket. This route is outside the Bearer chain, because the ticket is the credential.
3. Send the first frame within 5 seconds: `{"type": "auth", "ticket": "<ticket>"}`.
4. The server answers `{"type": "ready"}`.

A ticket is bound to the user it was issued to, lives 30 seconds and works once. It is held in the API process's memory (hashed), so with more than one API instance the ticket request and the socket must reach the same instance (sticky routing).

Why the first frame and not a subprotocol header: a ticket in `Sec-WebSocket-Protocol` is echoed in the handshake response and logged by proxies and servers that log headers; a frame is neither, and needs no protocol-name hack on either side.

The `Origin` header must match the API's host or a pattern in `DASHBOARD_ORIGINS` (comma-separated host patterns such as `localhost:3000`), else the upgrade fails with 403.

A runtime acting as its owner gets its ticket from `POST /v1/runtime/me/ws/tickets`. The socket only delivers events from the runtime's workspace and is closed after 5 minutes, so a revoked runtime stops receiving.

## Frames

All frames are text JSON. Binary frames and frames over 4 KiB from the client are refused. These frames are specific to this socket and are not part of the runtime frame contract in `packages/contracts`.

| Direction | Frame | Notes |
| --- | --- | --- |
| client to server | `{"type": "auth", "ticket": "..."}` | Must be the first frame. The only frame the client may send. |
| server to client | `{"type": "ready"}` | Auth succeeded. Events follow. |
| server to client | `{"type": "event", "event": <envelope>}` | `event` is the event envelope from `packages/contracts/schemas/envelope.json`, unchanged. |

## What is forwarded

The server holds one NATS subscription on `agenthub.>` per API instance and reads each event's `workspace_id` and `project_id` from its envelope. An event reaches a connection only if:

- its type is on the allow-list in `realtime/hub.go` (`message.created`, `runtime.connected`, `runtime.disconnected`, `task.created`, `task.updated`, `task.assigned`, `blocker.created`, `blocker.resolved`, `decision.created`, `decision.resolved`, `agent_session.created`, `agent_session.updated`, `agent_execution.created`, `agent_execution.updated`). Anything else, including `runtime.deliver` and other events addressed to a runtime, is dropped. A new type is invisible to browsers until added there, and must carry ids, never content; and
- `authz.Can` lets the connection's user view the workspace (`workspace.view`) or, for an event with a `project_id`, the project (`project.view`, which also needs workspace membership).

Scoping is done on the server for every event, so a workspace the user joins after connecting starts flowing without a resubscribe, and the client never filters. A connection remembers each allow or deny for 15 seconds, so a removed member can keep receiving for at most that long. A failed authorization lookup drops that one event and keeps the socket.

## Close codes

| Code | Meaning | Client action |
| --- | --- | --- |
| 1001 | Server shutting down. | Reconnect with a new ticket. |
| 1008 | Invalid or disallowed frame (text only, nothing after `auth`). | A bug in the client. |
| 1011 | Server error. | Reconnect with backoff. |
| 1013 | The client read too slowly and its queue overflowed, or a runtime-owner socket reached its 5-minute lifetime. | Reconnect with a new ticket and refetch. |
| 4001 | No `auth` frame within 5 seconds. | Reconnect with a new ticket. |
| 4401 | First frame was not a valid `auth` frame, or the ticket is unknown, expired or used. | Request a new ticket. |

The server pings every 30 seconds and drops a peer that does not pong within 10 seconds. Browsers answer pings on their own.
