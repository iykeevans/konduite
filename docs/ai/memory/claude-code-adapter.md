---
name: claude-code-adapter
description: "The first real provider adapter (ADP-003): claude -p stream-json invocation, prompt on stdin, the stream-to-event mapping, cancel by SIGINT then kill, and which capabilities are declared. Read before changing runtime/internal/adapters/claudecode or the claude CLI flags"
metadata:
  type: project
  modified: 2026-12-05
---

# Claude Code adapter

Decided in ADP-003 (#74), 2026-12-05. Code: `runtime/internal/adapters/claudecode`. Builds on [[adapter-interface]] and [[agent-discovery]].

- **Invocation:** `claude -p --output-format stream-json --verbose`, cwd = `AgentInput.WorkDir`. The prompt (message content) goes on stdin, never argv. No permission-bypass flag, so the CLI's own permission checks stay on.
- **CLI flags checked:** against `claude --help` on 2.1.337 only. The stream-json line shape (`system/init` with `session_id`, `assistant` with `message.content[]` text blocks, `result` with `subtype` and `is_error`) is from the documented CLI behaviour and has not been captured from a live run. The live probe was blocked by the sandbox. Capture one run and update this note when the adapter is first exercised against a real CLI.
- **Event mapping:** `init` gives the session id; each assistant turn's text blocks become one `output` event (tool-use blocks drop out); `result` with `subtype=success` and `is_error=false` completes; any other result, or stdout ending without a result, fails. Output after the result is dropped. Failure messages are fixed strings and never echo provider or prompt text.
- **Capabilities:** `SupportsCancel` and `SupportsStreaming` only. Resume (`--resume`) and session listing are not implemented, so they are not declared, and a non-empty `SessionID` gets `ErrResumeUnsupported`.
- **Cancel:** the context passed to `Start`. SIGINT first, then `Kill` after the grace period (default 5 s). The run ends with `canceled`. `exec.CommandContext` is deliberately not used, since it would SIGKILL at once.
- **Testing seam:** `Runner` (`LookPath`, `Version`, `Start`) and `Process`. Tests use a fake that replays stdout lines. No test starts a real `claude`.
- **Gaps:** only the claude process is signalled, so tool subprocesses can outlive a cancel. Stderr is discarded so provider output never reaches logs. Not yet registered in `agenthub start`.
