---
name: audit-logs
description: "How audit rows are written (audit.Write), what may go in metadata, the append-only trigger and the owner/admin read API: read before adding an audited write path"
metadata:
  type: project
  modified: 2026-12-05
---

# Audit logs

Built in SEC-007 (#30). Code: `backend/internal/audit`, table `audit_logs` (migration 00001, trigger and indexes in 00060).

- **Write:** `audit.Write(ctx, q, audit.Entry{...})` with the write transaction's `*store.Queries`. It rejects an action not in `actions.go`, a bad actor type, a missing workspace or resource type, and metadata whose key names (any depth, case-insensitive) contain token, secret, password, credential, content, body, text or key. It checks key names only, so keep values clean too.
- **Metadata is ids and changed field names.** No message content, task titles, decision text or secrets. `task.created` stores `project_id`; `task.updated` stores `{"fields": [...]}`.
- **Per-module `audit()` functions stay** as thin wrappers with their old signatures (imported as `auditlog`); new code can call `audit.Write` directly. Add a new action constant and list it in `All()`.
- **Append-only:** a trigger rejects UPDATE and DELETE (SQLSTATE 23001). The one allowed update is `ON DELETE SET NULL` clearing `workspace_id` when a workspace is deleted. Rows are kept forever; a future purge needs a deliberate bypass.
- **Read:** `GET /api/v1/workspaces/{id}/audit-logs?action=&actor_id=&resource_type=&resource_id=&limit=&cursor=`, `ActionViewAuditLog` (owner, admin; others 403, non-members 404). Cursor is `(created_at, id)` descending; limit over 100 is 422.
- **Not audited:** sign-in (Supabase) and failed authorization checks. Reserved, not yet emitted: agent access grant/revoke, approvals, executions. Conversations and dead-letter replay are still unaudited.
- New this ticket: `runtime.registered`, `decision.created`, `decision.resolved`; `runtime.revoked` now goes through `audit.Write`.

Related: [[workspace-authorization]], [[domain-handler-pattern]]
