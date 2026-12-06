---
name: generic-approvals
description: "Generic approval requests for actions beyond agent runs (COL-005): the kind registry, request model and statuses, who asks and who decides, expiry, the audit and event rows, and why the server never runs the action. Read before touching backend/internal/approvals or adding an approval kind."
metadata:
  type: project
  modified: 2026-12-06
---

# Generic approvals (COL-005, #94)

Code: `backend/internal/approvals` (`kinds.go`, `types.go`, `state.go`, `service.go`, `repository.go`, `events.go`, `handler.go`, `runtime_routes.go`). Migration `00185_approval_requests.sql`, queries `sql/queries/approvals.sql`. Execution approvals (SEC-006, [[execution-approvals]]) are untouched; the two share no code. **Decided (2026-12-06, by the lead, pending the user's confirmation): keep this separate table** instead of rebuilding generic approvals on SEC-006's execution path. An execution approval is a state of a run row tied to a delivery and a runtime hold; a generic request has no run, and merging them would put non-run kinds into the run state machine. COL-005's "approvals API reused from SEC-006" is read as reusing the same shape and authorization (`authz.Can`, owner/admin, idempotent final decisions).

- **Kinds are a Go registry** (`kinds.go`): `external_action` and `data_export`, each approved by `workspace.approvals.decide` (owner and admin, `authz.Can` on the workspace). The database accepts any kind name, so a new kind is one registry entry. An unknown kind is 422.
- **Payload is a flat object of strings**: at most 16 fields, keys `^[a-z][a-z0-9_]{0,63}$`, values at most 256 bytes, 2048 bytes in all. Go checks it with two bytes of slack per field, because jsonb adds a space after each colon and comma; the table CHECK is the backstop. Payload never reaches authz and never grants approval.
- **Requesters** are users (`/api/v1/projects/{id}/approvals`) and agents (`/v1/runtime/projects/{id}/approvals` behind `asAgent`). Both need `project.view` on the project, which an agent gets through its grant. The subject is always a project, so the composite FK `(project_id, workspace_id)` keeps it in the workspace.
- **Statuses**: `pending`, `approved`, `denied`, `cancelled`, `expired`. `decided_at` is set exactly when status is not pending (CHECK).
- **Decisions**: approve and deny need `workspace.approvals.decide`. Agents and other non-user principals get 404. Non-members get 404, members without the role get 403. The requester may cancel its own pending request.
- **Idempotent and final.** Repeating the same terminal decision returns the row with no writes (`Settle`). Any other move from a non-pending status is 409.
- **Expiry is 24 h, set by the server** (`TTL`). The repository checks it inside the row lock. A pending request past expiry is written as expired, with its audit row and event, the transaction commits, and the caller gets 409. `GET` reports such a request as expired before the row is moved. `status=pending` in a list leaves out past-expiry rows, and `status=expired` includes them. No sweeper yet, so a request nobody touches stays `pending` in storage.
- **Audit** (`audit.Write`, same tx): `approval.requested`, `approval.granted`, `approval.denied`, plus new `approval.cancelled` and `approval.expired`. Resource `approval`, metadata `project_id`, `kind`, `status`. Expiry is written as the system actor.
- **Events** (outbox, same tx, ids and status only, schemas in `packages/contracts/schemas/events`): `approval.requested` (kind, requester type and id) and `approval.decided` (status, `decided_by` absent on expiry). Not forwarded to browsers by `realtime` yet.
- **Notifications:** `approval.requested` is in the notifications registry (`approval_rules.go`): every owner and admin of the workspace gets an `approval_requested` row (resource `approval`, ids only), except the requester when it is a user. `approval.decided` notifies nobody yet.
- **Metrics and logs** (`metrics.go`, recorded after the commit, so repeats and refusals count nothing; `Repository.Transition` returns `changed` for that): `konduite.approval.requested` (kind), `konduite.approval.decided` and `konduite.approval.wait` (kind, status; expiry counts as status expired). Info logs `approval requested` and `approval decided` carry ids, kind and status, never the payload.
- **Release.** The server never runs the requested action. The requester reads its request (`GET /api/v1/approvals/{id}`, or `GET /v1/runtime/approvals/{id}` for an agent) or consumes `approval.decided`, then performs the action itself.
- **List** is `limit` only (1 to 100, refused above that), with no cursor. Add a cursor before a UI pages through history.

Agents ask through the MCP tool `request_approval` (one call to the runtime route). Gaps: no notification for decisions; no runtime CLI approve or deny for these kinds; subjects other than projects; no expiry sweeper.

Related: [[execution-approvals]], [[audit-logs]], [[workspace-authorization]], [[agent-posting]], [[decisions]].
