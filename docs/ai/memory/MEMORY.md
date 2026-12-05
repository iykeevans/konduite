# Shared project memory

Read this index at task startup, then load the notes relevant to the work. Project instructions live in [AGENTS.md](../../../AGENTS.md).

- [API envelope and error mapping](api-envelope-and-error-mapping.md) — response/error shapes, errs kinds → status in httpx only, limit 422 not clamp, opaque cursors.
- [User ids have no FK to auth.users](user-ids-have-no-auth-fk.md) — user id columns are plain uuids so migrations run on vanilla Postgres; take ids only from the JWT principal.
- [Supabase token verification](supabase-token-verification.md) — JWKS/ES256 checks, outage is 500 not 401, why /api/v1 is wrapped not `Use`d.
- [Workspace and project authorization](workspace-authorization.md) — authz.Can is the one check; non-members get 404 not 403; role x action matrices; owner/admin maintain every project; agent grants hook; build Resource from server-owned ids; project conversations follow the project (list filters in SQL); production wiring uses NewWithProjects.
- [Domain handler pattern](domain-handler-pattern.md) — handler/service/repository split (workspaces is the reference), routes by full path not r.Route, audit rows in the write tx.
- [Agent identity](agent-identity.md) — agents keyed by (runtime_id, provider, name) from runtime.hello; unannounced go offline not deleted; composite workspace FKs.
- [Runtime CLI authentication](runtime-cli-auth.md) — agenthub login/logout: loopback PKCE, only the runtime credential in the keychain, logout revokes then clears even on failure.
- [Message ordering and idempotency](message-ordering-and-idempotency.md) — seq from conversations.last_seq in the write tx; AppendTx returns the original on retry without using a number; message.created has ids, not content; POST/GET message API: Changeable authz, sender auto-joined, Idempotency-Key header, 200 on retry.
- [Parallel agent worktrees](parallel-agent-worktrees.md) — fresh worktree needs `next typegen` before the web type-check (LayoutProps); rerun an integration package alone when testcontainers miss their deadline.
- [Workspace membership](workspace-membership.md) — invitation tokens hashed and shown once, accept link in a URL fragment POSTed in a body, email-bound accept, last-owner guard under row locks.
- [Consumer retry and dead-letter](consumer-retry-and-dlq.md) — every consumer uses nats.Client.Consume; publish DLQ then Term; replay gets a new msg id; admin allow-list gate.
- [Model routing](model-routing.md) — opusplan + Haiku subagents, ruflo and hooks off in this repo; which tier of ticket gets which model.
- [Message routing](message-routing.md) — message.created → message_deliveries for every participant but the sender; UNIQUE(message_id, recipient_id) is the dedupe; one runtime.deliver per runtime on agenthub.rt.<id>.deliver via the outbox subject override; user rows have no runtime.
- [Runtime inbox](runtime-inbox.md) — bbolt record/ack/dedupe of pushed events; failed dispatch is never retried (at most once); resends must keep the frame id.
- [Delivery push and ack](delivery-push-and-ack.md) — frame id from delivery ids, mark-then-send, one push loop per connection, gateway Mux, ack path.
- [Task management](task-management.md) — task scoping, authz and task.created/updated events (COL-001); ids and status only on the bus.
- [Blockers](blockers.md) — raise/resolve blockers, agents raise them via the service until an agent principal exists, resolve is idempotent.
- [Decisions](decisions.md) — decisions, proposals and history (COL-004); resolution emits decision.resolved with ids and status only.
- [Notifications](notifications.md) — event-type to notification rule registry, UNIQUE(user_id, event_id) dedupe, ids-only rows; how to wire a new event.
- [Activity feed](activity-feed.md) — project feed merges sources by (occurred_at, id); add tasks/blockers/decisions as one file plus one line in DefaultSources.
- [Slack OAuth](slack-oauth.md) — one-time state, public callback, AES-GCM token at rest, SLACK_* config all-or-nothing.
- [Slack inbound processing](slack-inbound-processing.md) — stored Slack event to message: posts as the mapped member, skips are final, trigger mode is "/" or "<@", idempotency key slack:<inbound id>.
- [Tracing](tracing.md) — trace context API → outbox row → NATS headers → consumer; stops at the WebSocket and runtime (frame.json forbids extra fields).
- [Agent discovery](agent-discovery.md) — startup Detect under a 5 s budget, only installed valid providers in runtime.hello, name = provider, local paths never announced.
- [Runtime presence](runtime-presence.md) — online/offline from connect, heartbeat, close and sweep; a replaced connection stays online; a heartbeat can revive an offline runtime.
- [Adapter interface](adapter-interface.md) — AgentAdapter contract: Start/handle/events, cancel by context, resume in Start, shared adaptertest suite.
- [Agent sessions](agent-sessions.md) — runtime.session.* frames, upsert rules, nothing on the bus, read routes.
- [Audit logs](audit-logs.md) — audit.Write, allowed metadata, append-only trigger, owner/admin read API, platform-scope rows (WritePlatform) for dead-letter replay.
- [Delivery sweeper](delivery-sweeper.md) — worker retries unacked deliveries and fails stale ones: attempts, TTL, late-ack revival.
- [Runtime reconnection](runtime-reconnection.md) — agenthub start supervisor, backoff, which close codes stop it.
- [Runtime agent id mapping](runtime-agent-id-mapping.md) — deliver recipient agent uuid → (provider, name) via a runtime-side cache over GET /v1/runtime/agents, refresh on miss; frame schema unchanged.
- [M1 round-trip gate](m1-roundtrip-gate.md) — MSG-013 e2e in backend/e2e: what is real vs a frame-level test client, no polling rules, cases covered.
- [Load test](load-test.md) — OBS-008 runtime/delivery load test: Go test on the e2e stack under the load tag, paced posts, P95 2s budget, measured fan-out limit.
- [Runtime reconciliation](runtime-reconciliation.md) — runtime.reconcile after each connect lists held/running frame ids; server acks them via the ack path; 1000-id cap; resends never run twice.
- [Untrusted input](untrusted-input.md) — trust.Origin: only the platform is trusted, messages.untrusted column (fails closed), central limits, ingress tests for messages, Slack and runtime frames.
- [Task execution dispatch](task-execution-dispatch.md) — runtime dispatcher: resolve agent, adapter by (provider, name), approval hold (default required), failures final, cancel by context; known gaps.
