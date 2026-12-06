---
name: claude-code-adapter
description: "The first real provider adapter (ADP-003): claude -p stream-json invocation, prompt on stdin, the stream-to-event mapping, cancel by SIGINT then kill, and which capabilities are declared. Read before changing runtime/internal/adapters/claudecode or the claude CLI flags"
metadata:
  type: project
  modified: 2026-12-06
---

# Claude Code adapter

Decided in ADP-003 (#74), 2026-12-05. Code: `runtime/internal/adapters/claudecode`. Builds on [[adapter-interface]] and [[agent-discovery]].

- **Invocation:** `claude -p --output-format stream-json --verbose`, cwd = `AgentInput.WorkDir`. The prompt (message content) goes on stdin, never argv. No permission-bypass flag, so the CLI's own permission checks stay on.
- **CLI flags checked:** `--help` on 2.1.337, and a live run on 2.1.337 (2026-12-06) confirmed the stream shape: `system/init` carries `session_id` and `cwd`, then `assistant` with `message.content[]`, then `result` with `subtype=success`. Real streams also hold many other `system` lines (hook_started, hook_response, ui_*, commands_changed) and `rate_limit_event`; decodeLine ignores them.
- **Work dir:** a delivery carries no project path, so `AgentInput.WorkDir` is empty in practice. The adapter falls back to `WithWorkDir`, which `agenthub start` sets to its own cwd (`cli/builtin_claudecode.go`). A per-project path needs a protocol field first.
- **Logs and metrics:** `claudecode run started/finished/not started` lines carry execution, message and delivery ids, outcome, event count and duration, never content. Metrics `konduite.runtime.claude_code.executions` and `.execution.duration` (label `outcome`: completed, failed, canceled, start_failed) come from the shared recorder, see [[runtime-metrics]]. A resume of an unknown session counts as `start_failed`, and the fresh retry then counts on its own.
- **Real-CLI tests:** `claudecode_integration_test.go` (tag `integration`) runs only with `KONDUITE_CLAUDE_INTEGRATION=1` and claude on PATH; it spends tokens. A skip is not a pass.
- **Event mapping:** `init` gives the session id; each assistant turn's text blocks become one `output` event (tool-use blocks drop out); `result` with `subtype=success` and `is_error=false` completes; any other result, or stdout ending without a result, fails. Output after the result is dropped. Failure messages are fixed strings and never echo provider or prompt text.
- **Capabilities:** `SupportsResume`, `SupportsCancel`, `SupportsStreaming` (plus local `SupportsSessionList`).
- **Resume:** a non-empty `AgentInput.SessionID` adds `--resume <id>` (checked live on 2.1.337, 2026-12-06: a second `-p` run with the first run's id remembered a word from run one, and the resumed stream reports the same `session_id`). `--resume` also accepts a session title, so an id starting with `-` is refused (`ErrInvalidSessionID`) and never reaches argv.
- **Unknown id:** the CLI still starts. It prints a single `result` line (`subtype=error_during_execution`, `is_error=true`, `startup_failure_reason=resume_target_not_found`, no `system/init`), a message on stderr, and exits 1. A non-UUID that matches no title gives the same result shape with another `errors` text and no `startup_failure_reason` (assumed to be treated as a plain failure here). Because the dispatcher falls back to a fresh start only when `Start` returns an error, a resuming `Start` reads stream lines until `init` or a `result` and returns `ErrSessionNotFound` for `resume_target_not_found`; other early failures stay a `failed` event. Fresh starts do not wait.
- **Cancel:** the context passed to `Start`. SIGINT first, then `Kill` after the grace period (default 5 s). The run ends with `canceled`. Checked live: SIGINT mid-run makes the real CLI print a `result` with `error_during_execution` and `terminal_reason=aborted_streaming` and exit within ~1.5 s, so a failed result after cancel is reported as `canceled`, not `failed`. `exec.CommandContext` is deliberately not used, since it would SIGKILL at once.
- **Testing seam:** `Runner` (`LookPath`, `Version`, `Start`) and `Process`. Tests use a fake that replays stdout lines. Unit tests never start a real `claude`.
- **Gaps:** only the claude process is signalled, so tool subprocesses can outlive a cancel. Stderr is discarded so provider output never reaches logs. Registered in `agenthub start` as `claude_code`.
