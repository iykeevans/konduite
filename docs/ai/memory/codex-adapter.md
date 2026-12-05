---
name: codex-adapter
description: "The Codex CLI adapter (ADP-007): codex exec --json per message, resume by session id, read-only sandbox pinned, prompt after --, the fake-runner test seam, and what is unverified against a real binary"
metadata:
  type: project
  modified: 2026-12-05
---

# Codex adapter

Decided in ADP-007 (#78), 2026-12-05. Code: `runtime/internal/adapters/codex`. Implements [[adapter-interface]] and runs the `adaptertest` suite.

- **CLI behind `Runner`.** `Run(ctx, Spec) (Process, error)`; the real runner is `os/exec.CommandContext`, so cancel kills `codex`. Tests replay JSONL through a fake runner. Nothing in unit tests starts a real binary; `codex_integration_test.go` (tag `integration`) only detects it and skips when absent.
- **Invocation.** `codex exec --json --sandbox read-only [-C <WorkDir>] [resume <SessionID>] -- <content>`. The sandbox is pinned so a user config cannot widen it. `-C` goes before `resume` because the docs say that is how to override a resumed session's settings. `--` keeps message text from being read as a flag. A session id starting with `-` is refused before spawn.
- **Event mapping.** `thread.started.thread_id` sets the session id for fresh runs. `item.completed` with `agent_message` is `output`. `turn.failed` fails the run. A non-zero exit fails it. Context cancel is `canceled`. `error` lines are ignored because the exit code already covers fatal ones.
- **Detect** treats a missing binary as not installed, with no error. Other failures are errors.
- **Not verified live.** The docs (learn.chatgpt.com non-interactive mode) list `--json`, `resume`, `-C` and `--skip-git-repo-check`. They do not show `--` before the prompt or `--sandbox read-only` as a literal value. Confirm both against a real `codex` before relying on runs.
- **No `--skip-git-repo-check`.** A run outside a git repo fails. That is the default safe behavior.
