# Handoff — people chat from web, CLI, Claude and Codex (CHAT epic)

- **Date:** 2026-12-07
- **Branch:** `feat/chat-001-runtime-owner` (worktree `../konduite-chat`), pushed with a PR open
- **State:** implemented, automated gates pass, not tried by hand

## Done
CHAT-001..009. See [chat clients](memory/chat-clients.md).

## Verified
`make vet`, `make lint`, `make test`, `make test-integration`, web type-check, lint and build, backend image build, `claude plugin validate`.

## Not verified / open
- No manual run: PWA install and a real push, "Open in" links, a real Claude Code channel, Claude Desktop, Codex.
- The CHAT GitHub issues do not exist yet.

## Next steps
1. Manual run with VAPID keys set (see `.env.example`).
2. Add display names so senders are readable.
