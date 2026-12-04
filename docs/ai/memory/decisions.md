---
name: decisions
description: "How project decisions, proposals and history are modelled and authorized (COL-004): read before touching backend/internal/decisions or adding decision events"
metadata:
  type: project
  modified: 2026-12-04
---

# Decisions (COL-004, #93)

Code: `backend/internal/decisions`, migration `00022_decisions.sql`, routes under `/projects/{id}/decisions` and `/decisions/{id}`.

- **Model:** a decision (title, description, status `open|accepted|rejected|withdrawn`, outcome) has proposals (options) and an append-only `decision_history`. Only an open decision takes proposals or a resolution; resolved is final (409).
- **Resolution:** `POST /decisions/{id}/resolution` with `accepted` (needs a `proposal_id` and an outcome), `rejected` (outcome, no proposal) or `withdrawn`. A composite FK `(accepted_proposal_id, id)` stops a decision from accepting another decision's proposal.
- **Authz:** every decision belongs to a project. Read needs `project.view`, writes need `project.contribute` (existing actions, no new ones). The service reads the stored decision to get the project id, then turns every not-visible case into `decision not found` (404). A workspace member with no project role also gets 404, like projects.
- **Events:** `decision.created` and `decision.resolved` go into the outbox in the write transaction. Payloads carry ids and status, never title or outcome text.
- **History** is the audit trail for decisions; no `audit_logs` rows are written. Details hold ids only.
- Only user principals reach the API today; `actor_type` is stored so agents can write once SEC-003 grants exist.

Related: [[workspace-authorization]], [[domain-handler-pattern]]
