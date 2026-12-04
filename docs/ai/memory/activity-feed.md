---
name: activity-feed
description: "How the project activity feed (COL-006) merges sources and how to plug in a new one: read before adding tasks, blockers, decisions or executions to the feed"
metadata:
  type: project
  modified: 2026-12-04
---

# Activity feed

Built in COL-006 (#95), 2026-12-04. Code: `backend/internal/activity`. Route: `GET /projects/{projectID}/activity`.

- **No table of its own.** The feed is a read-time merge over a `Source` interface; there is no migration. Each source returns items strictly before a `(occurred_at, id)` position, newest first. The service asks every source for `limit+1`, merges, truncates, and the last item's position is the cursor.
- **Only messages are plugged in** (`message_source.go`, project conversations only; workspace-wide conversations are not project activity). Tasks (COL-001), blockers (COL-003), decisions (COL-004) and executions were not on main when it was built.
- **Add a source:** a new file implementing `Source` over its own sqlc query (same `(created_at, id) <` keyset shape as `ListProjectMessageActivity`), plus one line in `DefaultSources` (`sources.go`). Item ids must be unique across sources, which uuids give.
- **Authz:** `project.view` on `authz.Project(id)`; a 403 becomes 404 like the other project routes. Items hold ids and types, never content, so a source must not put message bodies or free text in `Details`.

Related: [[workspace-authorization]], [[domain-handler-pattern]], [[api-envelope-and-error-mapping]]
