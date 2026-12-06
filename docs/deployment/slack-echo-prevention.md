# Slack echo prevention

Konduite must not ingest the Slack messages it posted itself. Four guards run in the inbound processor (`backend/internal/integrations/inbound_processor.go`). Each skip is counted in `slack_echo_skipped_total{reason}`.

| reason | what it checks | needs Slack app setting |
| --- | --- | --- |
| `bot_or_subtype` | event has `bot_id` or a `subtype` | none (bot-token posts) |
| `konduite_origin` | `metadata.event_type` is `konduite_origin` | see below |
| `own_post` | channel and `ts` match a `sent` row in `integration_outbound_deliveries` | none |
| `bot_user` | event `user` is the integration's stored `bot_user_id` | none |

`bot_or_subtype` also covers non-echo subtypes such as `message_changed`, so it is not a pure echo count.

## The metadata path

Every post sets `metadata: {event_type: "konduite_origin", event_payload: {message_id}}` (ids only). Slack does not return message metadata on a plain `message.*` event for every app. To receive it the Slack app needs:

- Bot event subscriptions: `message.channels` (and `message.groups` for private channels) for the messages themselves, plus the metadata events `message_metadata_posted`, `message_metadata_updated` and `message_metadata_deleted`.
- Bot token scope: `metadata.message:read` (posting metadata needs only `chat:write`).

Without these the marker may never reach Konduite. The processor reads metadata from the `message` event only, so check in a real workspace whether the marker arrives. Until that is confirmed, treat the metadata path as a bonus and the delivery-record path as the guard.

## The delivery-record fallback

When the marker is missing, the processor asks whether Konduite sent a message at that `ts` into that channel. `external_ts` is written when Slack accepts the post, and the match is limited to deliveries whose message is in the conversation mapped to the event's channel, so a `ts` that merely collides in another channel does not match.

Limits:

- If Slack delivers the echo before Konduite has recorded the post response, the delivery row is still `pending` and the guard misses. The other guards (bot id, bot user id, marker) remain the cover for that window.
- A user-token post with no marker, delivered inside that window, would be ingested once as a message from the mapped user. It is never re-posted to Slack, because inbound messages carry `source: "slack"` and the outbound mirror skips them.

## Trust

Slack content is untrusted. A skip only drops an event; nothing here grants permission, and a forged marker or `ts` can only suppress a message, never authorize one.

## Verification status

The echo guards are covered by unit tests with a fake store and a fake Slack server, and by a Postgres integration test for the delivery lookup. None of it was run against live Slack, so the Slack app settings above are from Slack's documented behaviour and are unconfirmed here.
