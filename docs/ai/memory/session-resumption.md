---
name: session-resumption
description: "Runtime half of ADP-005: conversation+agent to provider session mapping in the execution Dispatcher, resume only when SupportsResume, one fresh retry on a failed resume, bbolt store wired in start, session ids reported with runtime.session.updated"
metadata:
  type: project
  modified: 2026-12-06
---

# Session resumption (runtime)

Partly decided in ADP-005 (#76), 2026-12-05. Code: `runtime/internal/execution/sessions.go` (`SessionStore`, `MemorySessions`) and `dispatcher.go` (`startAdapter`, `recordSession`). Builds on [[adapter-interface]] and [[task-execution-dispatch]].

- **Key is (conversation id, agent id).** One stored session per pair; the latest started session replaces the old one.
- **Resume only on `SupportsResume`.** The dispatcher never sets `AgentInput.SessionID` for an adapter that does not declare it, so `ErrResumeUnsupported` cannot happen from the dispatcher.
- **A failed resume is retried once as a fresh start,** unless the context is canceled. A failed fresh start is final, as before. Session ids are not logged (they can hold prompt text).
- **The session is recorded at Start,** from `ExecutionHandle.SessionID()`, not at completion. A write failure is logged and the run continues.
- **Store is the inbox's bbolt file** (`inbox.Session`/`SetSession`, bucket `sessions`), passed as `Options.Sessions` in `start.go`, so a restart keeps the mapping. `MemorySessions` stays for tests.
- **Session ids reach the server as `runtime.session.updated`**, not a new field: `active` when the adapter starts, `idle` when the run ends, never `ended` (the runtime cannot tell the provider session is over). Provider and agent_name come from the resolved agent. Best effort through `Options.SessionReport`: no store, no resend, because the next run reports again. Skipped when the adapter returns no session id or one over 256 characters. Execution ids need no frame: `execution.status` already carries message_id and agent_id, and `frame.json` forbids extra fields.
- **Gaps:** the Claude Code adapter declares `SupportsResume` and maps the stored id to `--resume` (see [[claude-code-adapter]]); an unknown id surfaces as a `Start` error so the fresh-start fallback runs; `agent_sessions.conversation_id` is still unset on the server; no per-agent serialization, so overlapping runs in one conversation can start from the same stored session.
