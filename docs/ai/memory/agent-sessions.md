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
- The runtime does not send these frames yet; adapters (ADP-004/005) will. Changing the frame shape later breaks them.
