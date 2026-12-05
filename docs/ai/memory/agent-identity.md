---
name: agent-identity
description: "How agents are identified from runtime.hello, why unannounced agents go offline instead of being deleted, and the composite workspace FKs: read before touching agents or agent_project_access"
metadata:
  type: project
  modified: 2026-12-05
---

# Agent identity

Decided in AGENT-001 (#65), 2026-11-19. Code: `backend/internal/agents`, `backend/migrations/00004_agents.sql`.

- **Key:** an agent is `(runtime_id, provider, name)` from the `runtime.hello` frame. `agents.Service.SyncFromHello` upserts on that key, so a reconnect keeps the agent's id. The runtime and workspace ids come from the verified runtime token, never the frame.
- **Unannounced agents go offline, not away.** Deleting them would cascade away their `agent_project_access` grants whenever an adapter is briefly missing. Rows are only removed when the runtime is revoked (FK cascade).
- **Same-workspace is enforced by the schema.** `agents (runtime_id, workspace_id)` and `agent_project_access (agent_id|project_id, workspace_id)` are composite FKs onto `UNIQUE (id, workspace_id)` constraints, so a grant can't point at a project in another workspace even if a handler gets it wrong.
- **Sync locks the runtime row** (`FOR NO KEY UPDATE`) so two hellos from one runtime can't interleave. A runtime that is gone or in another workspace returns `errs.NotFound`.

**How to apply:** new agent-scoped tables should carry `workspace_id` and use the same composite FK. **Status is derived on read** (AGENT-004, 2026-12-04): the column stores only online/offline from the hello sync, and `agents.DeriveStatus` turns that plus the running-execution count into online/offline/busy, so a re-announce can't reset busy. The count is 0 until executions exist (`Agent.RunningExecutions` is the seam). `agents.last_active_at` is set in the message-append transaction when the sender is an agent; a message an agent receives does not count.

## Project access (AGENT-005, 2026-12-05)

Code: `backend/internal/projectagents`, migration 00065. `agent_project_access.permissions` holds only `project.view` and `project.contribute` (CHECK, non-empty); existing rows backfilled to view-only. An agent can never hold update, delete, members.manage or agents.manage.

- `GET /projects/{id}/agents` (project.view), `PUT .../{agentID}` `{permissions}` (201 new, 200 replace; same permissions writes nothing), `DELETE` (204, idempotent). Grant and change need `project.agents.manage`; the agent must be in the project's workspace (422 on PUT, 404 on DELETE).
- **The runtime's owner may revoke but not grant**, and only while still in the workspace (`Service.isRuntimeOwner`). No runtime-owner consent is needed to grant for MVP; the audit row and event give visibility. No cap by the owner's role: that is SEC-003.
- Write tx: lock the agent row, upsert/delete, audit (`project.agent_granted`, `project.agent_permissions_changed {from,to}`, `project.agent_revoked`), outbox `agent.access.granted` / `agent.access.revoked` (ids and permissions only).
- **Nothing mints a `KindAgent` principal yet.** AGENT-005 registered the grants hook in production, so the moment something does, that principal is live. SEC-003 must build it from a verified runtime credential, never from a request body.

Related: [[workspace-authorization]], [[user-ids-have-no-auth-fk]]
