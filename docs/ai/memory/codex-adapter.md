---
name: codex-adapter
description: "The Codex CLI adapter (ADP-007): codex exec --json per message, resume by session id, read-only sandbox pinned, prompt after --, the fake-runner test seam, and what is unverified against a real binary"
metadata:
  type: project
  modified: 2026-12-06
---

# Codex adapter

Decided in ADP-007 (#78), 2026-12-05. Code: `runtime/internal/adapters/codex`. Implements [[adapter-interface]] and runs the `adaptertest` suite.

- **CLI behind `Runner`.** `Run(ctx, Spec) (Process, error)`; the real runner is `os/exec.CommandContext`, so cancel kills `codex`. Tests replay JSONL through a fake runner. Nothing in unit tests starts a real binary; `codex_integration_test.go` (tag `integration`) only detects it and skips when absent.
- **Invocation.** `codex exec --json --sandbox read-only [-C <WorkDir>] [resume <SessionID>] -- <content>`. The sandbox is pinned so a user config cannot widen it. `-C` goes before `resume` because the docs say that is how to override a resumed session's settings. `--` keeps message text from being read as a flag. A session id starting with `-` is refused before spawn.
- **Event mapping.** `thread.started.thread_id` sets the session id for fresh runs. `item.completed` with `agent_message` is `output`. `turn.failed` fails the run. A non-zero exit fails it. Context cancel is `canceled`. `error` lines are ignored because the exit code already covers fatal ones.
- **Detect** treats a missing binary as not installed, with no error. Other failures are errors.
- **Verified live (2026-12-06, codex-cli 0.174.0).** `--sandbox read-only`, `--` before the prompt, `-C` before `resume`, and resume by thread id all work; JSONL matches the event mapping. Each run takes about 12 s.
- **No `--skip-git-repo-check`.** A run outside a git repo fails. That is the default safe behavior.

## Registration, observability, live test (ADP-007 finish, 2026-12-06)

- **Built-in registration.** `start.go` registers `codex.NewExec` next to echo. A custom adapter named `codex` is rejected as a duplicate provider. Not installed means not announced.
- **Metrics** (OTel, global provider unless `WithMeterProvider`): `konduite.runtime.codex.executions` (counter) and `konduite.runtime.codex.execution.duration` (histogram, seconds), label `outcome` only: `completed`, `failed`, `canceled`, `start_failed`. The recorder is shared with the Claude Code adapter ([[runtime-metrics]]); the runtime exports it when `otlp_endpoint` is set.
- **Logs** carry execution id, message id, resume flag, outcome and duration; never prompt text, agent output or stream lines.
- **Live check.** `TestRealCodexRunAndResume` (tag `integration`, env `KONDUITE_CODEX_E2E=1`) runs a real run and resume; skipped otherwise. Ran green on 2026-12-06. The test `git init`s its work dir: codex refuses a non-git dir ("Not inside a trusted directory"), which is why a bare `t.TempDir()` failed in 32 ms.
- **Pitfall.** The first exec of a newly written script can take 20-40s on macOS; CLI tests stand in for the binary with a symlink to `echo`, not a script.
