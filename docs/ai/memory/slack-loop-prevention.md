---
name: slack-loop-prevention
description: "How Slack echoes of Konduite's own posts are kept out of inbound processing (SLACK-007): bot_id, bot user id, konduite_origin metadata marker, and IsSlackOrigin for outbound mirrors: read before touching inbound skips, outbound Slack posts, or message metadata source"
metadata:
  type: project
  modified: 2026-12-06
---

# Slack loop prevention

Built in SLACK-007 (#87), 2026-12-05. Code: `backend/internal/integrations/inbound_processor.go`.

- **Three echo guards on inbound.** An event is skipped (final, never posted) when it has a bot id or subtype (`bot_or_subtype`), when its Slack message metadata has `event_type` = `konduite_origin` (`konduite_origin`), or when its user is the integration's stored `bot_user_id` (`bot_user`). The bot id covers bot-token posts. The origin marker covers a post made with a user token, which has no bot id. The bot user id covers a post with neither.
- **Marker is set on every outbound post.** `SlackClient.PostMessage` sends `metadata: {event_type: "konduite_origin", event_payload: {message_id}}` (ids only, never text). `Outbound.send` passes the platform message id. The constant is `integrations.OriginEventType`. Without the marker a user-token post echoes back and is re-ingested. Slack returns message metadata on events only when the app is subscribed to `message.metadata` events and has the metadata scope; check the app manifest, or the marker never arrives and only the bot id and bot user id guards remain.
- **`IsSlackOrigin(metadata)`.** An outbound mirror must not post a message whose metadata has `source: "slack"`. Unreadable metadata counts as Slack-origin, so the failure is a message not mirrored, never a loop. Metadata is writable through the messages API, so a forged marker only suppresses that user's own mirror and grants nothing.
- **Outbound mirror guard** is `Outbound`'s own `source == "slack"` check (see [[slack-outbound-delivery]]). `IsSlackOrigin` has no production caller; it is a tested helper with slightly different rules (unreadable metadata counts as Slack).
- **Costs one lookup.** `ProcessorStore.BotUserID` reads `integrations.bot_user_id` once per event that passes the shape checks. An integration deleted mid-flight returns ErrNotFound and retries.

Tests: `TestKonduiteOwnPostsAreNeverReingested` (table of echo shapes), `TestEchoLoopRoundTripStopsAtTheFirstHop` (forwarded message, then the echo of a post built by the real `PostMessage` against a fake Slack server, one post total), `TestOutboundPostIsRecognisedAsAnEchoByInbound`, `TestIsSlackOrigin`.
- **Fourth guard, `own_post` (2026-12-06).** `ProcessorStore.OwnPost` matches (channel, ts) to a `sent` `integration_outbound_deliveries.external_ts`, joined through the channel mapping so a ts collision in another channel does not match. It works when Slack drops the metadata. It misses an echo that arrives before `MarkSent`. A lookup error retries.
- **Counter `slack_echo_skipped_total{reason}`** (bot_or_subtype, konduite_origin, own_post, bot_user); `bot_or_subtype` also counts non-echo subtypes. Meter comes from the global otel meter, `WithMeter` overrides it in tests. Slack app setup: `docs/deployment/slack-echo-prevention.md`. Never verified against live Slack.

Related: [[slack-inbound-processing]], [[untrusted-input]], [[slack-oauth]]
