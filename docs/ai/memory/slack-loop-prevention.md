---
name: slack-loop-prevention
description: "How Slack echoes of Konduite's own posts are kept out of inbound processing (SLACK-007): bot_id, bot user id, konduite_origin metadata marker, and IsSlackOrigin for outbound mirrors: read before touching inbound skips, outbound Slack posts, or message metadata source"
metadata:
  type: project
  modified: 2026-12-05
---

# Slack loop prevention

Built in SLACK-007 (#87), 2026-12-05. Code: `backend/internal/integrations/inbound_processor.go`.

- **Three echo guards on inbound.** An event is skipped (final, never posted) when it has a bot id or subtype (`bot_or_subtype`), when its Slack message metadata has `event_type` = `konduite_origin` (`konduite_origin`), or when its user is the integration's stored `bot_user_id` (`bot_user`). The bot id covers bot-token posts. The origin marker covers a post made with a user token, which has no bot id. The bot user id covers a post with neither.
- **Marker contract for SLACK-005.** Every outbound `chat.postMessage` must set `metadata: {event_type: "konduite_origin", ...}`. Without it, a user-token post echoes back and is re-ingested. The constant is `integrations.OriginEventType`.
- **`IsSlackOrigin(metadata)`.** An outbound mirror must not post a message whose metadata has `source: "slack"`. Unreadable metadata counts as Slack-origin, so the failure is a message not mirrored, never a loop. Metadata is writable through the messages API, so a forged marker only suppresses that user's own mirror and grants nothing.
- **Not yet wired.** No outbound Slack path exists, so `IsSlackOrigin` has no caller. SLACK-005 must call it before posting.
- **Costs one lookup.** `ProcessorStore.BotUserID` reads `integrations.bot_user_id` once per event that passes the shape checks. An integration deleted mid-flight returns ErrNotFound and retries.

Tests: `TestKonduiteOwnPostsAreNeverReingested` (table of echo shapes), `TestEchoLoopRoundTripStopsAtTheFirstHop` (forwarded message, then its echo, one post total), `TestIsSlackOrigin`.

Related: [[slack-inbound-processing]], [[untrusted-input]], [[slack-oauth]]
