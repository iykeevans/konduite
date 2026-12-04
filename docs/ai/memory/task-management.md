---
name: task-management
description: "How tasks are scoped, authorized and announced (COL-001): read before touching tasks, task events or anything that links work to a conversation"
metadata:
  type: project
  modified: 2026-12-05
---

# Task management

Built in COL-001 (#90), 2026-12-04. Code: `backend/internal/tasks`, migration `00020_tasks.sql`.

- **A task always belongs to a project** (`project_id NOT NULL`); the conversation link is optional. A linked conversation must be in the project's workspace and either workspace-wide or in the same project, else 422 on `conversation_id`. Deleting a conversation clears the link (`ON DELETE SET NULL`), it does not delete the task.
- **Authz follows the project:** view needs `project.view`, create and update need `project.contribute` (viewers get 403). As in `projects`, a 403 on view becomes 404, and a hidden task gets the same `task not found` as a missing one. Routes: `/projects/{id}/tasks` (create, list) and `/tasks/{id}` (get, patch).
- **Events:** `task.created` and `task.updated` are enqueued in the write's transaction. Like `message.created` they carry ids and status only, never title or description. `task.updated` lists the changed fields and is skipped, with its audit row, when nothing changed.
- **No delete endpoint yet:** cancel with `status: cancelled`. Add `task.deleted` as a new event when a ticket needs it.
- **Assignment (COL-002, `00030_task_assignee.sql`):** `assignee_type` (`user`|`agent`) and `assignee_id` are both set or both null, with no FK because the id is a Supabase user or an agent. The repository checks eligibility in the write's tx: a user must be a workspace owner/admin or have a `project_members` row, an agent must have an `agent_project_access` grant; otherwise 422 on `assignee`. API: `assignee: {type, id}` on create and PATCH, `null` unassigns.
- **Assignment events:** a new assignee emits `task.assigned` (ids only: task, project, assignee type/id, `assigned_by`) next to `task.updated` (which lists `assignee` in `changed`). Unassigning and re-sending the same assignee emit no `task.assigned`. The notifications rule on `task.assigned` writes a `task_assigned` row for a user assignee who is not the assigner; agents get none (no inbox yet).
- `PATCH` tells an absent `conversation_id` from `null` (unlink) with `OptionalUUID`; encoding/json cannot with a plain pointer.

Related: [[workspace-authorization]], [[domain-handler-pattern]], [[message-ordering-and-idempotency]]
