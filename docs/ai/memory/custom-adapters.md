---
name: custom-adapters
description: "Third-party agents (ADP-009): declared under adapters: in the runtime config, run as child processes over a stdin/stdout JSON protocol, env allow-list only, adapters: exempt from the secret-key scan. Read before changing the subprocess adapter, the config adapters section, or registering an agent."
metadata:
  type: project
  modified: 2026-12-05
---

# Custom adapters

Decided in ADP-009 (#80), 2026-12-05. Code: `runtime/internal/adapters/subprocess`, `runtime/internal/cli/custom_adapters.go`, `runtime/internal/config` (`CustomAdapter`), `runtime/examples/custom-adapter`. Authoring guide: `docs/adapters/custom-adapters.md`. Builds on [[adapter-interface]] and [[agent-discovery]].

- **Config-driven, not a Go plugin.** Agents are declared under `adapters:` in the runtime config. A Go plugin would need a rebuild and shares the runtime's memory and keychain access, so it was rejected.
- **Child process protocol.** One JSON request on stdin (`konduite.adapter/v1`, `untrusted` always true). Stdout is JSON lines: `output`, then exactly one of `completed` or `failed`. The first terminal line wins. Exit 0 without one, or non-zero exit, is failed. Unknown types are failed.
- **Limits and isolation.** Stdout is capped at 1 MiB, then the child is killed and the execution fails. Stderr is discarded so prompt text never reaches logs. The child env is `PATH`, `HOME` and only the `env_allow` names. Cancel kills the child whatever `supports_cancel` says.
- **Secrets stay out of the file.** `args` holds fixed arguments only. A credential reaches the child through an env var named in `env_allow`. `findSecretKey` skips the `adapters` subtree: strict decoding rejects unknown keys there, and `session_scope` would otherwise trip the `session` marker. Top-level secret keys are still refused.
- **Startup validation.** Provider pattern and length, command, env names and `Capabilities.Validate()` are checked by `subprocess.New`. Duplicates and `echo` are `ErrDuplicateProvider`. Any bad entry stops `agenthub start` before the inbox opens.
- **Tested against the contract.** `TestContract` runs the helper-process child (the test binary re-executed). `TestExampleAdapterPassesContract` builds the reference agent and runs the same suite, so the doc example cannot drift.
- **Not supported.** Session listing (`SupportsSessionList` is forced false), streaming partial output beyond `output` lines, hot reload.
