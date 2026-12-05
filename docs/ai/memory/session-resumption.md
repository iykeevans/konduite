---
name: session-resumption
description: "Runtime half of ADP-005: conversation+agent to provider session mapping in the execution Dispatcher, resume only when SupportsResume, one fresh retry on a failed resume, in-memory store and the server linkage still missing"
metadata:
  type: project
  modified: 2026-12-05
---

# Session resumption (runtime)

Partly decided in ADP-005 (#76), 2026-12-05. Code: `runtime/internal/execution/sessions.go` (`SessionStore`, `MemorySessions`) and `dispatcher.go` (`startAdapter`, `recordSession`). Builds on [[adapter-interface]] and [[task-execution-dispatch]].

- **Key is (conversation id, agent id).** One stored session per pair; the latest started session replaces the old one.
- **Resume only on `SupportsResume`.** The dispatcher never sets `AgentInput.SessionID` for an adapter that does not declare it, so `ErrResumeUnsupported` cannot happen from the dispatcher.
- **A failed resume is retried once as a fresh start,** unless the context is canceled. A failed fresh start is final, as before. Session ids are not logged (they can hold prompt text).
- **The session is recorded at Start,** from `ExecutionHandle.SessionID()`, not at completion. A write failure is logged and the run continues.
- **Store is in-memory.** A restart forgets the mapping, so resumption only works within one runtime process until a persistent store (bbolt) is added.
- **Gaps:** no Claude Code adapter yet (ADP-003 is the only planned provider with `SupportsResume`); the server does not record the resume linkage (`agent_sessions.conversation_id` stays unset); no per-agent serialization, so overlapping runs in one conversation can start from the same stored session.
