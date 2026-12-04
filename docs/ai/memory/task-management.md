---
name: task-management
description: "How tasks are scoped, authorized and announced (COL-001): read before touching tasks, task events or anything that links work to a conversation"
metadata:
  type: project
  modified: 2026-12-04
---

# Task management

Built in COL-001 (#90), 2026-12-04. Code: `backend/internal/tasks`, migration `00020_tasks.sql`.

- **A task always belongs to a project** (`project_id NOT NULL`); the conversation link is optional. A linked conversation must be in the project's workspace and either workspace-wide or in the same project, else 422 on `conversation_id`. Deleting a conversation clears the link (`ON DELETE SET NULL`), it does not delete the task.
- **Authz follows the project:** view needs `project.view`, create and update need `project.contribute` (viewers get 403). As in `projects`, a 403 on view becomes 404, and a hidden task gets the same `task not found` as a missing one. Routes: `/projects/{id}/tasks` (create, list) and `/tasks/{id}` (get, patch).
- **Events:** `task.created` and `task.updated` are enqueued in the write's transaction. Like `message.created` they carry ids and status only, never title or description. `task.updated` lists the changed fields and is skipped, with its audit row, when nothing changed.
- **No delete endpoint yet** and no assignee: cancel with `status: cancelled`. Add `task.deleted` and an assignee as new events or fields when a ticket needs them.
- `PATCH` tells an absent `conversation_id` from `null` (unlink) with `OptionalUUID`; encoding/json cannot with a plain pointer.

Related: [[workspace-authorization]], [[domain-handler-pattern]], [[message-ordering-and-idempotency]]
