---
name: web-push
description: "How notification rows become browser pushes (CHAT-003/004): endpoint allow-list, authz re-check, one-hour limit, what is not logged"
metadata:
  type: project
  modified: 2026-12-06
---

# Web push

Code: `backend/internal/webpush`, `apps/web/public/sw.js`, `apps/web/components/push`.

- notifications consumer → `notification.created` outbox row → `webpush` consumer. Off unless `WEB_PUSH_VAPID_PUBLIC_KEY`, `_PRIVATE_KEY` and `WEB_PUSH_SUBJECT` are all set.
- **Endpoints are allow-listed to the browsers' push services**: the worker POSTs to a user-supplied URL, so anything else is SSRF. A new browser vendor means a new entry.
- The endpoint is a capability URL: never log it, including through an error string.
- Before sending, `authz.Can` is checked again (the preview is message content). Read or over-an-hour-old notifications are skipped, so enabling push does not replay history.
- Only message notifications are pushed. Redelivery re-pushes; the `tag` makes the browser replace it.
- Signing out unsubscribes the browser; `sw.js` and the manifest are excluded from the `proxy.ts` auth redirect.
- Subscriptions belong to a person, not a workspace, so there is no `authz` resource: every query filters by the caller's id.

Related: [[notifications]], [[consumer-retry-and-dlq]], [[chat-clients]]
