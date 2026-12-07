# Handoff — CHAT follow-ups

- **Date:** 2026-12-07
- **Branch:** none. CHAT-001..009 merged into `main` (PR #245); issues #246 to #255 are closed.
- **State:** automated gates passed, nothing tried by hand. See [chat clients](memory/chat-clients.md).

## Open
- Manual run with VAPID keys set (see `.env.example`): PWA install and a real push, "Open in" links, a real Claude Code channel, Claude Desktop, Codex.
- Deploys need migration `00200_push_subscriptions`.
- No display names, so senders show as ids. No ticket yet.
- The board's Epic field has no `CHAT` option, so the CHAT cards have no epic set.
