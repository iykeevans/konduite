---
name: slack-oauth
description: "How the Slack install works and why (one-time state, public callback, AES-GCM token at rest, config all-or-nothing): read before touching backend/internal/integrations or adding another OAuth provider"
metadata:
  type: project
  modified: 2026-12-05
---

# Slack OAuth install

Decided in SLACK-001 (#81), 2026-12-04. Code: `backend/internal/integrations`, migration 00024.

- **Flow:** `POST /api/v1/integrations/slack/connect {workspace_id}` (needs `workspace.integrations.manage`: owner+admin) stores a state row and returns Slack's authorize URL. Slack redirects the browser to `GET /integrations/slack/callback`, a **public route at the root** (no session on a Slack redirect). `DELETE /api/v1/integrations/{id}` uninstalls.
- **State:** 32 random bytes base64url, only its SHA-256 in `integration_oauth_states`, bound to user and workspace, 10-minute TTL, spent by `DELETE ... RETURNING` so it works once. The callback takes the workspace and user only from that row, never from the URL, and re-runs `authz.Can` for the stored user (a demoted admin cannot finish). A declined install (`?error=`) also spends the state.
- **Token at rest:** `Cipher` (AES-256-GCM, nonce prefix). AAD is `slack:<workspace>:<team>`, so a ciphertext copied to another row does not open. The key is `INTEGRATION_ENCRYPTION_KEY` (base64 32 bytes); changing it strands stored tokens, and the fix is to reinstall. No key versioning yet.
- **Config:** `SLACK_CLIENT_ID`, `SLACK_CLIENT_SECRET`, `SLACK_REDIRECT_URL`, `INTEGRATION_ENCRYPTION_KEY` are all unset (routes off) or all set; `config.Secret` redacts in logs and JSON. `.env.example` leaves them empty on purpose: a half-filled example would fail startup. `WEB_BASE_URL` (default `http://localhost:3000`) is the post-callback redirect.
- **One Slack team, one workspace:** `UNIQUE (provider, external_id)`; reinstalling in the same workspace replaces the token (`UpsertIntegration ... WHERE workspace_id = EXCLUDED.workspace_id`), another workspace gets 409.
- **Uninstall** revokes at Slack (`auth.revoke`), logs and carries on if that fails, then deletes the row. Audit: `integration.connected` / `integration.disconnected`, metadata has provider and team ids, never the token.
- **Slack's HTTP API** sits behind the `Slack` interface; `SlackClient` sends credentials in a Basic header and the code in the body, and its errors carry Slack's error code only, never the response body. Tests use a fake or an httptest server.
- **Not built:** listing integrations, the web settings page the callback redirects to, event ingestion.

## Mappings (SLACK-002, #82, 2026-12-05)

- Table `integration_mappings` (migration 00035), routes `/api/v1/integrations/{id}/mappings[/{mappingId}]` (list, create, PATCH mode, delete). Every call needs `workspace.integrations.manage` on the integration's workspace (owner+admin, list included); a missing integration and a workspace the caller can't see are one 404.
- `kind channel`: Slack channel id <-> conversation, with `mode` `mirror` (default) or `trigger`. `kind user`: Slack user id <-> workspace member, no mode. A CHECK enforces the shape; PATCH on a user mapping is 404.
- The workspace comes from the stored integration. Composite FKs (integration, conversation, member each with `workspace_id`) keep all three in one workspace, so a cross-workspace target is 422. A member leaving the workspace cascades their user mapping away; uninstalling cascades all mappings.
- Both the Slack id and the platform entity are unique per integration (409). `external_id` is untrusted provider text: `^[A-Z0-9]{2,32}$` and it grants nothing. Mode `trigger` is only a stored flag until event ingestion exists; ingestion must still run `authz.Can` for the mapped user.
- Audit (same tx, `resource_type integration_mapping`): `integration.mapping_created/updated/deleted`; an unchanged mode writes nothing. No outbox event yet.

## Events endpoint (SLACK-003, #83, 2026-12-05)

- `POST /integrations/slack/events`, a public root route (only mounted when Slack is enabled). Order matters: 1 MiB `MaxBytesReader` (413), read raw bytes, `VerifySignature` (integer timestamp within +-5 min, `v0=` HMAC-SHA256 of `v0:ts:body`, `hmac.Equal`, empty secret never verifies; any failure is a bare 401), and only then JSON decoding. Don't decode first or re-encode the body: the signature is over the exact bytes.
- `url_verification` echoes the challenge as text/plain. `event_callback` validates ids (400), checks `api_app_id == SLACK_APP_ID`, resolves the team to an integration, applies a per-team `x/time/rate` limit (50/s, burst 100, no per-IP limit), then one `db.WithTx` inserts into `inbound_events` and enqueues `integration.event_received` v1 (ids and event type only; the payload stays in the row, `token` stripped).
- **Valid but useless requests are 200**: unknown team, other app, rate-limited, duplicate. Slack disables delivery after sustained non-2xx. A database error is 500 so Slack retries. The 2 s request timeout covers the database work.
- Dedupe is `UNIQUE (provider, external_event_id)` on `inbound_events` (table from 00001, extended by migration 00040 with workspace, integration and event type; the composite FK cascades on uninstall). Concurrent inserts of one id: one wins.
- Config: `SLACK_SIGNING_SECRET` and `SLACK_APP_ID` join the all-or-nothing group.
- Logs carry only team_id, event_id, type, retry and outcome; a test captures the log and fails on the body, signature or secret. Counter `slack_events_total{outcome}`: accepted, duplicate, unknown_team, app_mismatch, rate_limited, invalid_signature, invalid, too_large, challenge, error.
- Not built: a consumer of `integration.event_received` (the row is `processed_at NULL` until one exists), payload purge after 30 days. A consumer must still run `authz.Can` for the mapped user; message text never grants permission.

Related: [[workspace-authorization]], [[domain-handler-pattern]], [[workspace-membership]]
