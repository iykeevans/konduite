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
- **Not audited:** sign-in (Supabase) and failed authorization checks. Reserved, not yet emitted: agent access grant/revoke, approvals, executions.
- New this ticket: `runtime.registered`, `decision.created`, `decision.resolved`; `runtime.revoked` now goes through `audit.Write`.

Related: [[workspace-authorization]], [[domain-handler-pattern]]

## Platform-scope rows (dead-letter replay)

Decided 2026-12-05. `audit_logs.workspace_id` was already nullable, so no migration.

- **`audit.WritePlatform`** is the only path that stores a NULL workspace; it rejects an entry that carries a workspace id (`ErrNotPlatform`). `audit.Write` still returns `ErrBadWorkspace` for a nil id, so a forgotten workspace never becomes a platform row by accident.
- **`deadletter.replayed`**: actor is the admin user, resource type `dead_letter` (no resource id, the DLQ sequence is not a uuid), metadata `seq`, `subject`, `event_id`, `consumer`, never the payload. `deadletters.PostgresRecorder` writes it in its own tx.
- **Order and trade-off:** replay is a NATS republish that cannot join a Postgres tx, so the service republishes first, then writes the row. If the row write fails the call returns an error (500) and logs `dead letter replayed but audit row not written` with seq, subject, event id and admin id. The failure mode is a replay with no row; the log line is the fallback record. Writing the row first was rejected: it would record replays that never happened. `nats.Client.ReplayDeadLetter` returns the replayed entry so the row needs no second read.
- **Read:** `GET /api/v1/admin/audit-logs` (same filters and cursor as the workspace route), gated by `admin.Allowlist` like the DLQ: non-admins 404, no gate configured denies. Wired with `Service.WithPlatformGate`. It lists only `workspace_id IS NULL` rows.

## Conversations

- `conversation.created` (metadata `project_id` when set), `conversation.participant_added` and `conversation.participant_removed` (metadata `participant_type`, `participant_id`); resource is the conversation. The repository writes them in the same `WithTx` as the change, so `Repository.Create/AddParticipant/RemoveParticipant` take the acting principal.
- Only real changes are audited: a retried add (participant already there) and a remove of a missing participant write no row. Remove reads the participant first in the tx instead of using a row count.
- There is no conversation update path yet; add `conversation.updated` with it.
- Rollback test pattern: a `DEFERRABLE INITIALLY DEFERRED` constraint trigger that raises fails the commit after the audit insert, so a surviving audit row proves the write escaped the transaction.
