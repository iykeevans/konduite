---
name: agent-discovery
description: "How the runtime finds installed agent CLIs at startup (RT-008) and what goes into runtime.hello: read before adding an adapter, changing the hello frame, or touching runtime/internal/discovery"
metadata:
  type: project
  modified: 2026-12-05
---

# Agent discovery

Decided in RT-008 (#47), 2026-12-05. Code: `runtime/internal/discovery`, wired in `runtime/internal/cli/start.go`.

- **Detect runs once, before the first dial.** Each enabled adapter's `Detect` runs concurrently under a 5 s budget (`discovery.DefaultTimeout`). The server closes a socket whose hello is late (4001), so a slow adapter is skipped, not waited on. Reconnects reuse the same hello; a newly installed CLI shows up after the next `agenthub start`.
- **Only installed, valid adapters are announced.** Errors, timeouts, `Installed: false`, a provider the schema rejects (`^[a-z][a-z0-9_]*$`, 64 chars), capabilities that fail `Capabilities.Validate()` (session scope over 64 chars) and duplicates are logged and left out. One bad adapter never drops the others, and the hello must validate, so an invalid value would otherwise fail the whole frame.
- **Every capability flag is announced (AGENT-003, 2026-12-05).** `announce` uses `Capabilities.Announced()`, so `session_scope` goes on the wire and explicit false flags are kept. Never hand-build the hello capabilities: a hand-built copy silently dropped `session_scope` before AGENT-003. The backend stores the announced object as-is on each hello (`agents.capabilities`), so a re-hello replaces it and an omitted block resets it to `{}`.
- **Name defaults to the provider.** A detected `claude_code` announces as `claude_code/claude_code`. `agenthub agents register --provider X --name Y` must use the same name to match it, so a later per-machine name override needs to change both sides.
- **Local paths never leave the machine.** `Detection.Path` is not in the schema and is not logged; only the version and the capability flags are announced.
- **The `Detector` interface** is the adapter's `Provider`, `Detect` and `Capabilities`, so tests use fakes. `discovery.Run` always returns a non-nil slice so the hello marshals `agents: []`.

Related: [[runtime-presence]], [[agent-identity]], [[runtime-cli-auth]]
