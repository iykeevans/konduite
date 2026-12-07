---
name: chat-clients
description: "Where people chat (web PWA, agenthub, Claude Code, Claude Desktop, Codex), what each can push or deep-link, and the decisions behind the CHAT epic: read before any CHAT ticket"
metadata:
  node_type: memory
  type: project
  modified: 2026-12-06T22:09:05.423Z
  originSessionId: 80310d28-d21e-4e16-80cb-81ce7205bbdf
---

# Chat clients (CHAT epic)

Decided with the user, 2026-12-06. First users are developers and product designers on a project.

- **"Desktop app" means the Claude Desktop and Codex apps**, not a Konduite desktop app.
- **The web is the hub:** a PWA with push notifications, with "Open in Claude Code / Claude Desktop / Codex" handing a conversation over.
- **Developers want messages inside the Claude Code CLI**, which they already use, as well as `agenthub chat`.
- **The CLI acts as the person through the runtime credential**, scoped to the runtime's workspace. No Supabase session is stored.
- **Handoff prompts carry the conversation id and title, never message content** (teammate text is untrusted, and link prompts have length limits).

Platform facts from official docs, 2026-12; re-check before building on them:

- Claude Code takes MCP server push through channels (research preview): `experimental['claude/channel']`, `notifications/claude/channel {content, meta}`, enabled with `--channels`. Our own channel needs `--dangerously-load-development-channels`; Team and Enterprise need `channelsEnabled`.
- Claude Desktop and Codex have no documented server push.
- Deep links, all prefill only (the user sends): `claude-cli://open?q=` (5,000 chars), `claude://claude.ai/new?q=` and `claude://code/new?q=` (about 14,000), `codex://new?prompt=`.

Related: [[mcp-server]], [[agent-posting]], [[notifications]], [[untrusted-input]]

## Built (2026-12-06)

CHAT-001..009 are implemented on `feat/chat-001-runtime-owner`: [[runtime-owner-principal]], [[web-push]], `packages/chat` (subscribe over the dashboard socket with catch-up), `agenthub chat`, `agenthub mcp --as-me`, "Open in" links, `integrations/claude-code`, `docs/guides/chat-clients.md`.

Gaps: no display names anywhere (senders show as `user 1a2b3c4d`); `wait_for_messages` and channel push cover only messages sent while the MCP server is running; not tried against a real Claude Code channel, Claude Desktop, Codex or a real push service.
