---
name: blockers
description: "How blockers are raised and resolved, how agents raise them without an HTTP agent principal yet, and which authz and event rules apply: read before touching blockers or adding an agent-facing write"
metadata:
  type: project
  modified: 2026-12-04
---

# Blockers

Built in COL-003 (#92), 2026-12-04. Code: `backend/internal/blockers`, `backend/migrations/00021_blockers.sql`, events `blocker.created.v1` and `blocker.resolved.v1`.

- **Scope:** a blocker belongs to a project (composite FK to `projects (id, workspace_id)`) and optionally to a conversation of that same project. The repository checks the conversation's `project_id` in the write transaction (422 on `conversation_id`). It does not depend on tasks (COL-001): a later ticket can add a `task_id`.
- **Authz:** raise and resolve need `project.contribute`, view and list need `project.view`. A caller who cannot view the project gets 404 (`project not found` or `blocker not found`), a viewer gets 403. Get and resolve load the blocker first and authorize on its stored `project_id`, never on the request.
- **Agents:** `blockers.KindAgent` (`"agent"`) is a principal kind. An agent principal raises or resolves through the same service once SEC-003 registers `authz.WithGrants(blockers.KindAgent, ...)` and grants `project.contribute`; the actor is stored as `raised_by_type 'agent'`. The grant is checked on `project.contribute` alone because an agent's grant may not include `project.view`. There is no HTTP agent principal yet, so today only users raise over HTTP; the body can't name another actor.
- **Events:** ids only (blocker, project, conversation, actor), never the title or text, so untrusted agent text never travels on the bus. `blocker.created` and `blocker.resolved` are enqueued in the write's `WithTx`.
- **Resolve is idempotent:** the repository locks the row (`FOR UPDATE`); a blocker already resolved is returned as stored with no new event, no audit row and 200. The first resolver wins.
- **Audit:** `blocker.raised` and `blocker.resolved`, `resource_type 'blocker'`, `actor_type` user or agent, `metadata.project_id`.
- **Lists** are newest first with an opaque `(created_at, id)` cursor, optional `status=open|resolved`.

Related: [[workspace-authorization]], [[domain-handler-pattern]], [[api-envelope-and-error-mapping]]
