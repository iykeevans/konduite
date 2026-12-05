---
name: untrusted-input
description: "Where external content is marked untrusted (backend/internal/trust), why only the platform is trusted, the messages.untrusted column, and the ingress tests: read before adding an ingress for messages, Slack or runtime text"
metadata:
  type: project
  modified: 2026-12-05
---

# Untrusted input (SEC-008, #31)

Code: `backend/internal/trust` (the policy), `messages` (the column and the NUL/length checks), `runtime/internal/adapters` (`AgentInput.Untrusted`). Migration 00095.

- **One policy, one place.** `trust.Origin` names where content came from. `Untrusted()` is true for everything except `Platform`, and an unknown or empty origin is untrusted too (fails closed). Modules ask this package; they do not decide trust themselves.
- **Messages.** `messages.untrusted` is `NOT NULL DEFAULT true`. `AppendTx` writes `originOf(sender).Untrusted()`, so user, agent and runtime messages are stored untrusted. The API returns `untrusted` on every message (OpenAPI `Message`). `message.created` still carries ids only, so the flag does not travel on the bus.
- **Limits live in `trust`.** `MaxTextChars` (65536 characters) and `MaxKeyChars` (255) are the Go constants; the migration CHECK and the frame schema repeat the numbers. Content with a NUL byte is a 422: Postgres text cannot hold it, so it used to surface as a 500.
- **Runtime.** `adapters.InputFromDeliver` sets `Untrusted: true` on every input. Content and metadata of a `message.deliver` frame never reach the approval gate: `Dispatcher` holds by config mode only (`TestMessageContentNeverGrantsApproval`, `TestMessageMetadataNeverGrantsApproval`).
- **Tests per ingress.** Messages API: `TestPostMessageReturns201...` (the JSON flag), `TestUntrustedClaimsGrantNothing` (claims in content and metadata change no access), `TestAppendStoresEverySenderKindAsUntrusted` (integration). Slack: payload and text stay out of logs and the bus (`TestEventsNeverLogBodySignatureOrSecret`, ids-only event); there is no Slack message path yet.
- **Not yet.** No Slack message ingestion. `originOf` maps sender kinds only, so SLACK-004 must extend the write path with an origin (`trust.Slack`) and test its flag. No platform-written messages exist, so no row is trusted today. The runtime `Untrusted` field is informational: no adapter branches on it yet.
