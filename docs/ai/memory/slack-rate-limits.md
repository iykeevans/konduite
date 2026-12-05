---
name: slack-rate-limits
description: "How Slack throttling and revoked bot tokens are handled (SLACK-008) inside the SLACK-005 outbound consumer: per-workspace Retry-After window, delayed nak via nats.RetryAfter, revoked token marks the integration and goes permanent: read before adding any Slack API call or a Slack consumer"
metadata:
  type: project
  modified: 2026-12-05
---

# Slack rate limits and revoked tokens

Built in SLACK-008 (#88), merged onto SLACK-005 (see [[slack-outbound-delivery]]). Code: `backend/internal/integrations/outbound.go` (`Outbound.send`), `ratelimit.go` (`RateLimiter`, `RateLimitedError`, `ParseRetryAfter`), `slack_http.go` (`PostMessage`), `backend/internal/platform/nats/consume.go` (`RetryAfter`, `RetryDelay`), migration 00145.

- **Limiter lives in the consumer's send path.** `Outbound` owns a `RateLimiter` keyed by workspace. `send` checks it before contacting Slack and blocks the workspace when `PostMessage` returns `*RateLimitedError`. Other workspaces are not affected.
- **429 becomes a delayed retry.** `PostMessage` turns an HTTP 429, or an `ok:false` body with `ratelimited`, into `RateLimitedError{RetryAfter}`. `Retry-After` missing or unreadable is 60 s; above 1 h is capped at 1 h. `Handle` wraps the transient errors with `nats.RetryAfter(err, longest)`, so `Consume` naks with that delay instead of its backoff step. While the window is open, `send` returns the same error without calling Slack.
- **No row is charged.** A rate-limited destination records no attempt and stays `pending`; it is sent when the window ends. Other destinations of the same message still go out.
- **JetStream still counts the delivery.** Every redelivery counts toward `MaxDeliver`, so the slack-outbound spec uses 10, not 5. A block that outlasts them reaches the DLQ, from where it can be replayed. Not avoidable without a custom redelivery scheme.
- **Revoked token.** `token_revoked`, `invalid_auth`, `not_authed`, `account_inactive`, `token_expired` call `Repository.MarkRevoked` (routed through `updateHealth`: health = `revoked`, the `integration.revoked` audit row and `integration.health_changed` in one transaction, only on a real change), mark the row `failed` with the Slack code, and return `nats.Permanent(ErrTokenRevoked)`. A later message to a revoked integration is failed with `token_revoked` before any Slack call. Reinstalling is the only way back.
- **Health is a column.** `health` is `healthy`, `degraded` or `revoked` (migrations 00145 and 00150); see [[integration-health]]. A 429 never degrades it.

Gaps (deliberate, for later tickets):

- The limiter is in-process. Each worker replica keeps its own windows, so N replicas may each send one call inside a window. Fixing this needs shared state (a row or Redis); not built.
- Revoked integrations still accept inbound events; SLACK-004 does not read `health` (the ticket does not ask for it).

Related: [[slack-oauth]], [[slack-inbound-processing]], [[consumer-retry-and-dlq]], [[untrusted-input]]
