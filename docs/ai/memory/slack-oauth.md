---
name: slack-oauth
description: "How the Slack install works and why (one-time state, public callback, AES-GCM token at rest, config all-or-nothing): read before touching backend/internal/integrations or adding another OAuth provider"
metadata:
  type: project
  modified: 2026-12-04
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

Related: [[workspace-authorization]], [[domain-handler-pattern]], [[workspace-membership]]
