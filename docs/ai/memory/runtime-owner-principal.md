---
name: runtime-owner-principal
description: "How a runtime token acts as the person who registered it (/v1/runtime/me): workspace scope, socket lifetime, and what a new owner route must do"
metadata:
  type: project
  modified: 2026-12-06
---

# Runtime owner principal (CHAT-001, CHAT-002)

- `runtimeauth.MintUser` makes `Principal{KindUser, owner, WorkspaceScope}` from a verified, unrevoked runtime token. `UserMiddleware` ignores `X-Agent-ID`.
- `authz.Can` enforces the scope. `authz.Project(id)` has no workspace, so `canProject` checks it again after the lookup. A new path through `Can` must keep both.
- Never rebuild the caller's principal from the user id alone: it drops the scope.
- Owner routes reuse the user handlers via `OwnerRoutes(asOwner)`; register them in `cmd/api/main.go` public routes and `backend/e2e/harness_test.go`. Only mount routes whose every check goes through `Can`.
- A dashboard ticket is checked once, so scoped sockets close with 1013 after 5 minutes; clients reconnect with a new ticket and catch up.

Related: [[agent-posting]], [[workspace-authorization]], [[chat-clients]]
