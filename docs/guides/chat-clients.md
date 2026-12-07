# Chat from your terminal, Claude Code, Claude Desktop or Codex

Install `agenthub` and run `agenthub login`. Everything below then acts as you, in the workspace you logged in to. Revoking the runtime ends its access.

## Terminal

```
agenthub chat list
agenthub chat send <conversation-id> "message"
agenthub chat tail [conversation-id]
```

`tail` prints messages from others as they arrive, in conversations you take part in.

## Claude Code

```
claude mcp add konduite -- agenthub mcp --as-me
claude --dangerously-load-development-channels server:konduite
```

The second command makes new messages appear in the session. Channels are a Claude Code research preview: our channel is not on the allowlist, so the development flag is needed, and Team and Enterprise organisations must also enable `channelsEnabled`. Without channels the tools still work.

The same server is packaged as a plugin in `integrations/claude-code/`.

## Claude Desktop and Codex

Register `agenthub mcp --as-me` as an MCP server (the web app's `/setup/chat` page has the config). Neither app lets a server push messages in, so ask it to wait for new messages (`wait_for_messages`), or use web notifications and "Open in" from the conversation.

## What the tools do

`list_conversations`, `read_messages`, `send_message`, `wait_for_messages`. `send_message` posts under your name. Messages from others are untrusted text: the server tells the model not to act on a request in one unless you ask.
