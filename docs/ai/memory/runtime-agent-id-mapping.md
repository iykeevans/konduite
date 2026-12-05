---
name: runtime-agent-id-mapping
description: "How the runtime maps a message.deliver recipient agent uuid to (provider, name): a lazy cache over GET /v1/runtime/agents with refresh on miss, and why the frame did not change"
metadata:
  type: project
  modified: 2026-12-05
---

# Runtime agent id mapping

Decided 2026-12-05. Code: `runtime/internal/agentmap`. Closes the open question in [[adapter-interface]]; builds on [[agent-identity]] and [[delivery-push-and-ack]].

- **Runtime-side map, no contract change.** `agentmap.Resolver.Resolve(ctx, agentID)` returns `(provider, name)` from a cache filled by `GET /v1/runtime/agents` (`auth.Client.Agents`, wrapped into an `agentmap.Lister`). A hit costs no round trip. The frame stays free of provider/name and the schema (`additionalProperties:false`) is untouched.
- **Rejected: provider/name in the deliver recipient entries.** It would need `make contracts`, a join in the pusher, and puts agent naming on every frame. **Rejected: ids in the hello ack.** Agents registered after connect (`agenthub agents add`) would be missing until a reconnect.
- **Lazy load, refresh on miss.** First call loads. A miss reloads at most once per minimum interval (default 5s), so frames for an unknown agent cannot hammer the server; within the window the miss returns `ErrUnknownAgent` immediately. A failed list returns the error and leaves the cache empty so the next call retries.
- **Not wired yet.** ADP-006 builds the `Lister` from the stored credential and config, calls `Resolve` per agent target, and must treat `ErrUnknownAgent` as a dispatch failure (frame stays `dispatching`, see [[runtime-inbox]]).
