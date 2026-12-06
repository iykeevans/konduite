---
name: adapter-interface
description: "The AgentAdapter contract (ADP-001): Start/handle/events, cancel by context, resume inside Start, optional SessionLister, InputFromDeliver, and the shared adaptertest suite every adapter must pass"
metadata:
  type: project
  modified: 2026-12-05
---

# Adapter interface

Decided in ADP-001, 2026-12-05. Code: `runtime/internal/adapters/{adapter,input}.go`, `adaptertest/contract.go`, `echo/echo.go`. Builds on [[runtime-inbox]] and [[agent-identity]].

- **Small surface**: `Provider`, `Detect`, `Capabilities`, `Start`. `Start` returns an `ExecutionHandle` (`ID`, `SessionID`, `Events`). Events are `started`, `output`, then exactly one of `completed`, `failed`, `canceled`; the channel closes after the terminal event. `Seq` starts at 1 and rises.
- **Cancel is the context passed to `Start`.** There is no `Cancel()` method. The adapter emits `canceled`. An already-canceled ctx returns its error and no handle. Cursor cannot cancel cleanly, so it must set `SupportsCancel=false`.
- **Resume is part of `Start`.** A non-empty `AgentInput.SessionID` resumes; without `SupportsResume` it returns `ErrResumeUnsupported`.
- **Capabilities are the wire contract (ADP-002).** `Capabilities` has `SupportsResume`, `SupportsCancel`, `SupportsStreaming` and `SessionScope`. `Announced()` returns the `runtime.hello` form: every flag is sent (an explicit false is kept) and `session_scope` is omitted when empty. `Validate()` enforces the 64-character wire limit, and the contract suite checks it. `SupportsSessionList` is local only and is never announced. Callers branch on flags, never on provider name.
- **Session listing is optional.** `SessionLister` is implemented only when `Capabilities.SupportsSessionList` is true; the contract suite checks both directions.
- **The caller must drain `Events`.** An adapter may block on an unread channel. Adapters never retry; the inbox dedupes.
- **`InputFromDeliver(frame, target)`** is pure and builds one `AgentInput` per agent target of a `message.deliver` frame (one execution per agent). Runtime targets, missing ids and unknown message types are errors. Wiring the dispatcher is ADP-006/RT-006.
- **Content is untrusted and never logged**, same for session titles.
- **Every adapter runs `adaptertest.Run(t, newAdapter)`** in its own tests. Add new rules there, not per adapter.
- The runtime maps a delivery's agent uuid to provider and name with `agentmap` ([[runtime-agent-id-mapping]]).
