---
name: agent-sessions
description: "How provider sessions are recorded (AGENT-006): the two runtime.session.* frames, the upsert rules, what stays off the bus, and the read routes: read before touching agent_sessions, the session frames, or ADP-004/005"
metadata:
  type: project
  modified: 2026-12-05
---

# Agent sessions

Decided in AGENT-006 (#70), 2026-12-05. Code: `backend/internal/agentsessions`, `backend/migrations/00070_agent_sessions.sql`, `runtime/internal/cli/sessions.go`. Builds on [[agent-identity]] and [[delivery-push-and-ack]] (the gateway Mux).

- **Frames:** `runtime.session.discovered.v1` and `runtime.session.updated.v1` share one shape (provider, agent_name, session_id, status, optional title, observed_at) and no tenant fields. Both upsert. A session ends with `updated` and `status: ended`; there is no third frame.
- **The server resolves the agent** by `(runtime_id from the token, provider, name)` and locks that agent row, which also serializes concurrent frames. An unknown agent is dropped with a log of runtime id and frame type only.
- **Upsert rules** (`Decide`, table-tested): apply only when `observed_at >= last_activity_at`; `ended` never reopens; a repeat writes nothing; a nil title keeps the stored one. `observed_at` more than a minute ahead is clamped to now, so a wrong runtime clock cannot freeze a session.
- **Events:** `agent_session.created` for a new row, `agent_session.updated` only when status changes (a pure activity touch emits nothing). Ids and status only, in the same `db.WithTx`.
- **Prompt text:** `title` (capped at 200, stored) and `session_id` (capped at 256, stored as `provider_session_id`) can hold prompt text. Never log them, never put them on the bus. The frame schema rejects a longer title, so the runtime must truncate before sending.
- **Columns:** `project_id` and `conversation_id` are nullable and set only by the server; nothing sets them yet. Deleting the project or conversation clears the column and keeps the session (`ON DELETE SET NULL (project_id)`). Per-project session lists are deferred until sessions map to projects.
- **Reads:** `GET /api/v1/agents/{agentID}/sessions` (`ActionViewAgents`, hidden is 404, opaque cursor on `(last_activity_at, id)`) and `GET /v1/runtime/sessions` (runtime token via `VerifyActive`, own runtime only). `agenthub sessions list` uses the second.
- **Metric:** `konduite.session.frames{type,outcome}`; outcomes created, updated, ignored, unknown_agent, invalid, error.
- The runtime sends these frames once per connection for adapters that list sessions (ADP-004, below). Changing the frame shape later breaks them.

**Session discovery (ADP-004, #75).** Code: `runtime/internal/sessionreport`, wired in `runtime/internal/cli/start.go`. Right after each `Dial` (which sends `runtime.hello`), the runtime calls `ListSessions` on each announced agent whose adapter implements `SessionLister` and declares `SupportsSessionList`, then sends one `runtime.session.discovered` per session. Decisions:
- `status: idle` for every listed session, since a listing carries no state; `observed_at` is now.
- Only announced agents are reported, so `agent_name` always matches the hello.
- Listing runs under `ListTimeout` (10 s) and never blocks the connection. An error or timeout skips only that agent. `ErrClosed` from `Send` ends the pass; other send errors skip that frame.
- At most 200 sessions per agent per connection, in the adapter's order, so a machine with many old sessions cannot flood the socket on connect.
- Ids over 256 characters are skipped; titles over 200 are cut (characters, not bytes). Nothing is logged but counts and provider.
- Reconnects re-report; the server's upsert turns repeats into no-ops.
- The Claude Code adapter implements `SessionLister` (`claudecode/sessions.go`): it reads `<projects>/<workdir with every non-alphanumeric char as "-">/<id>.jsonl` under `$CLAUDE_CONFIG_DIR` or `~/.claude`, for the runtime's current directory only, newest file first (mtime), at most 200. Title is the last `ai-title` line, empty if none. Checked against real files on a dev machine for the slash encoding, the id-from-filename rule and `ai-title`; the dot and underscore encoding and `CLAUDE_CONFIG_DIR` are assumed, not checked. Session files are large (MBs), so only the newest 200 are scanned.