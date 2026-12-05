---
name: message-ordering-and-idempotency
description: "How messages get gapless sequence numbers, why a retried write returns the original without using a number, and how the POST/GET message API (MSG-003) authorizes, dedupes and pages: read before touching messages or MSG-011 ordering"
metadata:
  type: project
  modified: 2026-12-05
---

# Message ordering and idempotency

Decided in MSG-002 (#52), 2026-11-20. Code: `backend/internal/messages`, `backend/migrations/00006_messages.sql`.

- **Sequence numbers come from `conversations.last_seq`**, bumped with `UPDATE ... RETURNING` in the message's transaction. The row lock serializes writers per conversation, so numbers are gapless and ordered. The database never fills `sequence_number` itself; a sequence or default would leave gaps on rollback.
- **Use `messages.AppendTx(ctx, tx, n)`** inside the write's `db.WithTx` so the outbox event (`messages.CreatedEvent`) commits with it. It returns `created=false` with the original message on a retry.
- **A retry never uses a number.** AppendTx looks the key up first; if a concurrent retry slips past that, `INSERT ... ON CONFLICT DO NOTHING` returns no row and the savepoint holding the seq bump is rolled back. Tests in `repository_integration_test.go` fail if either path burns a number.
- **The key is `(conversation_id, sender_id, idempotency_key)`**, as the ticket specifies, and the key is NOT NULL (NULLs never conflict). MSG-003 should generate one when the client sends none.
- **Callers must commit promptly and use READ COMMITTED**: the conversation row stays locked until commit, and a racing retry re-reads the winner in a new statement.
- **message.created carries ids, not content.** Consumers load the message by id. This keeps untrusted text off the bus, and Enqueue's credential scan would otherwise reject a message that merely mentions a token.
- **parent_id** uses a composite FK onto `(id, conversation_id)`, so a reply can't point into another conversation.

## Message API (MSG-003, #53, 2026-11-20)

- **`POST /conversations/{id}/messages`** goes through `messages.Service.Post` -> `Repository.Post`, which runs AppendTx, adds the sender as a participant and enqueues message.created in one `db.WithTx`, and returns only after commit. 201 for a new message, **200 with the original** (body ignored) on a retry.
- **Authorization reuses `conversations.Service.Changeable`** (the participants rule: any member for workspace-wide, `project.contribute` for project ones; hidden is 404, readable-but-not-contributable is 403). Messages must not re-implement it. Listing uses `conversations.Service.Get` (read rule).
- **Senders are auto-joined, not refused.** Anyone allowed to contribute could add themselves via the participants API anyway, so a 403 for non-participants would only add a round trip; joining in the same tx guarantees MSG-007 routes replies to them. Joining happens only when the message is created, not on a retry.
- **Sender is the principal's kind**: a user, or an agent through `POST /v1/runtime/conversations/{id}/messages` (see [[agent-posting]]). An agent is never auto-joined, so it must already participate. Other kinds get 404. API clients may send `text` or `task`, never `system`.
- **Idempotency key comes from the `Idempotency-Key` header** (standard retry-middleware shape, keeps the body pure content). Absent, the service generates a UUID, so that request cannot be deduplicated; clients that retry must send one.
- **`GET .../messages`** pages by sequence number: `after_seq` (public, for resuming) or the opaque `cursor` (`{"after_seq": n}`), not both. `?parent_id=` (MSG-011) narrows the page to a message's direct replies, filtered in SQL, same seq order and cursor; an unknown parent is an empty page, a malformed one is 422.

## Idempotency-Key middleware (MSG-010, #60, 2026-12-05)

- **Code:** `backend/internal/platform/idempotency`, migration `00055_idempotency_keys.sql`. A handler opts a route in with `r.With(h.idem.Handler).Post(...)` after `WithIdempotency(guard)`; a nil guard or a missing header passes through. Wired for the create routes of workspaces, projects, tasks, conversations, blockers and decisions (create and proposals).
- **Never opt in a route whose response holds a secret** (invitation tokens, runtime tokens, ws tickets, Slack connect): the response body is stored in the database for 24 hours.
- **Flow:** claim `(principal, key)` with `INSERT ... ON CONFLICT`; the request hash covers method, concrete path, query and body. Same key, different hash: 422 `idempotency_key_reused`. Claimed and still running: 409 `idempotency_in_progress` + `Retry-After`. Done: replay with `Idempotent-Replayed: true`. 5xx, a panic or a response over 64 KB releases the key; 4xx is stored and replayed.
- **Known gap:** claim and write are separate transactions. A crash between them leaves the key in progress until its 24 h expiry; reclaiming early could double-write. A `claim_id` stops a slow handler from overwriting a later owner's row. The worker's `idempotency-pruner` deletes expired keys hourly.
- **Messages keep their domain key** and now compare content, type, parent and metadata (semantic JSON) on a retry: a mismatch is 422 `idempotency_key_reused`, no longer a silent return of the original.
- **Consumers need no processed-events table:** the router must not dedupe by event id (a dead-letter replay adds late joiners); unique constraints do it. See ADR-006.

Related: [[domain-handler-pattern]], [[user-ids-have-no-auth-fk]], [[workspace-authorization]]
