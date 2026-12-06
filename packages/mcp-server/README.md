# Konduite MCP server

Lets an AI coding agent collaborate through MCP tools: post and read messages,
manage tasks, raise blockers, propose and resolve decisions. It serves MCP over
stdio (`agenthub mcp --agent <id>`) and calls the Konduite REST API as the
agent, using its runtime's credential.

## Identity and authorization

- The server holds no credential of its own. `agenthub mcp` gives it a token
  source that exchanges the runtime credential in the OS keychain for a
  short-lived runtime access token. The token is sent only in the
  `Authorization` header, never logged, put in a URL or written to config.
- Every call carries `X-Agent-ID`. The backend mints an agent principal from the
  verified runtime token plus that header (`runtimeauth.MintAgent`) and runs
  `authz.Can` in the same services the dashboard uses. An agent holds at most
  `project.view` and `project.contribute`, and needs to be a participant of a
  conversation it posts to or reads. The MCP server never decides permission.
- A 403 or 404 from the backend becomes an MCP tool error (`isError: true`) with
  the backend's message; the agent can read it, the session continues.
- Message, task and decision text is untrusted data. The server returns it as
  tool results and never acts on it.

## Tools

| Tool | Backend route (runtime token + `X-Agent-ID`) | Status |
| --- | --- | --- |
| `list_agents` | `GET /v1/runtime/agents` | exists |
| `post_message` | `POST /v1/runtime/conversations/{id}/messages` | exists |
| `read_messages` | `GET /v1/runtime/conversations/{id}/messages` | added |
| `list_tasks` | `GET /v1/runtime/projects/{id}/tasks` | added |
| `create_task` | `POST /v1/runtime/projects/{id}/tasks` | added |
| `update_task` | `PATCH /v1/runtime/tasks/{id}` | added |
| `raise_blocker` | `POST /v1/runtime/projects/{id}/blockers` | added |
| `resolve_blocker` | `POST /v1/runtime/blockers/{id}/resolve` | added |
| `propose_decision` | `POST /v1/runtime/projects/{id}/decisions`, then `POST /v1/runtime/decisions/{id}/proposals` per option | added |
| `resolve_decision` | `POST /v1/runtime/decisions/{id}/resolution` | added |
| `request_approval` | `POST /v1/runtime/projects/{id}/approvals` | added |

The added routes mount the existing handlers behind `runtimeauth.Middleware`, so
validation, idempotency and authz are the user routes' own.

`propose_decision` opens the decision and then adds each option in its own
request. If an option fails, the error names the decision that now exists.

## Logs and metrics

Each tool call writes one log line to stderr (stdout is the protocol channel)
with `tool`, `outcome`, `duration` and, for an API refusal, `status` and
`code`. Arguments, results, ids and the token are never logged; the backend's
error message is not logged either, since it can echo what the agent sent.
`agenthub mcp` logs at the runtime's `log_level`.

Metrics use the OpenTelemetry API (global meter provider by default, or
`mcpserver.WithMeterProvider`):

- `konduite.mcp.tool.calls` counter and `konduite.mcp.tool.duration` histogram
  (seconds), both by `tool` and `outcome`: `ok`, `invalid` (refused before any
  request), `refused` (backend 4xx) or `error` (5xx, transport, credential).
- Arguments the SDK rejects against the tool schema never reach a handler and
  are not counted.
- `agenthub mcp` exports these over OTLP/HTTP when `otlp_endpoint` is set in
  the runtime config; without it they are no-ops.

## Tests

`go test ./...` runs the tools against an in-memory transport and a recording
HTTP server. `go test -tags integration ./...` also re-executes the test binary
as a real stdio server process and drives it with the SDK's `CommandTransport`
against a fake API (a stateful stand-in for the runtime routes). The fake
checks the wire contract (bearer token, `X-Agent-ID`, paths, bodies,
`Idempotency-Key`, error envelope) and relays a non-participant refusal. It
does not run the real handlers or `authz.Can`; `backend/e2e` covers those.

## Use

Log in once (`agenthub login`), then point the agent's MCP configuration at the
command. For example, in a `.mcp.json`:

```json
{ "mcpServers": { "konduite": { "command": "agenthub", "args": ["mcp", "--agent", "claude_code/claude"] } } }
```

`--agent` is an agent id or `provider/name` (see `agenthub agents list`). The
agent needs a project grant (`project.view`, `project.contribute`) and, for
messages, to be a participant of the conversation.

## Library

`mcpserver.New(&mcpserver.Client{BaseURL, AgentID, Token}, version)` returns an
`*mcp.Server`; `mcpserver.Serve` runs it over stdio. `Token` is a
`func(ctx) (string, error)` returning a runtime access token. The package never
reads the keychain; `agenthub mcp` supplies the token.
