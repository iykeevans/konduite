---
name: mcp-server
description: "The MCP server (packages/mcp-server, agenthub mcp), its 11 tools, the agent runtime routes behind them and why: read before adding an agent-facing tool or route"
metadata:
  type: project
  modified: 2026-12-06
---

# MCP server (COL-008, #97)

Code: `packages/mcp-server` (own Go module, in `go.work`, `make` and the CI matrix), `runtime/internal/cli/mcp.go`, `RuntimeRoutes` in `backend/internal/{messages,tasks,blockers,decisions}`.

- **Official SDK.** `github.com/modelcontextprotocol/go-sdk` pinned at v1.9.0. The PRD 13.1 tool list is not in the repo; the surface was derived from the ticket and the services and the user signed it off on the PR.
- **Tools (11):** `list_agents`, `post_message`, `read_messages`, `list_tasks`, `create_task`, `update_task`, `raise_blocker`, `resolve_blocker`, `propose_decision` (opens the decision, then one request per option), `resolve_decision`, `request_approval` (generic approval, see [[generic-approvals]]; the request never approves itself). Each is one backend call as the agent; `propose_decision` is the only multi-step one and names the decision in its error when a proposal fails.
- **No credential in the module.** `mcpserver.Client` takes a `TokenSource`. `runtime/internal` can't be imported from `packages/`, so `agenthub mcp` wires `auth.Client.AccessToken` (keychain credential to access token, cached 10 minutes of the 15 minute TTL). `agenthub mcp --agent <id|provider/name>`; stdout is the protocol channel, logs go to stderr.
- **Agent routes.** The routes are the user handlers mounted under `/v1/runtime/...` behind `runtimeauth.Middleware` (token + `X-Agent-ID`), so validation, idempotency and `authz.Can` are unchanged. An agent holds only `project.view` and `project.contribute` (see [[agent-posting]]), and needs participation to read or post in a conversation. New agent-facing writes follow the same pattern: add `RuntimeRoutes(asAgent)` to the handler, register it in `cmd/api/main.go` public routes and in `backend/e2e/harness_test.go`.
- **Errors.** A non-2xx answer becomes an MCP tool error (`isError`) carrying the backend's message and field details, never a protocol error, so the session survives a 403. Ids are checked as UUIDs before they reach a URL path.
- **Untrusted content.** Tool results are the backend's JSON verbatim (messages keep their `untrusted` flag). Nothing in the server reads content to decide anything.
- **Task audit fix.** `tasks` wrote every audit row as actor `user`. `audit()` now reads the principal from the context and writes `agent` when it is the agent making the change; the repository still takes only an actor id.
- **Logs and metrics.** One stderr log line per call (tool, outcome, duration, status/code) and OTel `konduite.mcp.tool.calls` / `.duration` by tool and bounded outcome (ok, invalid, refused, error). Never log arguments, results, ids or the backend message: it can echo agent input. `agenthub mcp` flushes them on exit when `otlp_endpoint` is set ([[runtime-metrics]]). `New`/`Serve` take `WithLogger`/`WithMeterProvider`.
- **Stdio integration test** (`-tags integration`): the test binary re-execs itself as the server (TestMain) and the SDK `CommandTransport` drives it against a fake API. The fake proves the wire contract, not authz; the real handlers are in `backend/e2e`. Close the client session before reading the child's stderr (`cmd.Wait` finishes the copy).

Gaps: no tool for conversations list/create, task comments, participant changes or reading a single task/blocker/decision (no runtime route yet); update_task can't clear or change `conversation_id`/`assignee`.

Related: [[agent-posting]], [[agent-identity]], [[workspace-authorization]], [[blockers]], [[decisions]], [[task-management]]
