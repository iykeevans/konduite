---
name: slack-rate-limits
description: "How Slack throttling and revoked bot tokens are handled (SLACK-008): Outbound.Call is the only bot-token path, Retry-After backoff per workspace, retryable errors never dropped, revoked marks the integration: read before adding any Slack API call or a Slack consumer"
metadata:
  type: project
  modified: 2026-12-05
---

# Slack rate limits and revoked tokens

Built in SLACK-008 (#88), 2026-12-05. Code: `backend/internal/integrations/outbound.go` (`Outbound.Call`), `ratelimit.go` (`RateLimiter`, `ParseRetryAfter`), `slack_http.go` (`SlackClient.Call`), migration 00145.

- **One path for bot tokens.** Every Slack Web API call made with a stored token goes through `Outbound.Call(ctx, integrationID, method, params, out)`. It loads the integration, decrypts the token for that call only, and never returns or logs it. OAuth and uninstall still use the `Slack` interface directly.
- **Backoff per workspace.** A 429, or an `ok:false` body with `ratelimited`, returns `*RateLimitedError{RetryAfter}`. The workspace is blocked for that long. While blocked, `Call` returns the same error without contacting Slack. Other workspaces are not affected. `Retry-After` missing or unreadable means 60 s; anything above 1 h is capped at 1 h.
- **Nothing is dropped.** A throttled or failed call always returns an error. The caller (SLACK-005's consumer) must return it so the message is redelivered after the window, never treat it as sent. Non-retryable errors (for example `channel_not_found`) are still errors; the consumer decides whether to term them.
- **Revoked token.** Slack codes `token_revoked`, `invalid_auth`, `not_authed`, `account_inactive`, `token_expired` return `ErrTokenRevoked`. `Outbound` sets `integrations.health = 'revoked'` in one transaction with an `integration.revoked` audit row (only on a real change). A revoked integration is refused before any Slack call. Reinstalling is the only way back.
- **Health is a column, not derived.** `health` is `healthy` or `revoked` (CHECK in migration 00145). SLACK-009 adds `degraded` and the API/dashboard surface.

Gaps (deliberate, for later tickets):

- The limiter is in-process. Each worker replica keeps its own windows, so N replicas may each send one call inside a window. Fixing this needs shared state (a row or Redis); not built.
- Nothing calls `Outbound.Call` yet. SLACK-005 is the first caller and must run `authz.Can` for the message author before sending.
- Revoked integrations still accept inbound events; SLACK-004 does not read `health` yet.

Related: [[slack-oauth]], [[slack-inbound-processing]], [[consumer-retry-and-dlq]], [[untrusted-input]]
