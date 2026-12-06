---
name: runtime-reconnection
description: "How agenthub start keeps the runtime connected (RT-006): supervisor loop, backoff and its stable-reset rule, which close codes stop it, fresh token per dial: read before touching runtime/internal/supervisor or the close codes"
metadata:
  type: project
  modified: 2026-12-05
---

# Runtime reconnection

Decided in RT-006 (#45), 2026-12-05. Code: `runtime/internal/supervisor`, `runtime/internal/cli/start.go`, `config.InboxPath`. Protocol table: `docs/protocols/runtime-websocket.md`.

- **One loop, no delivery state.** `supervisor.Run`: token, dial, run, classify, wait, repeat. The server resends every unacked row on connect under the same frame ids and the inbox re-acks duplicates, so resume needs nothing on the client. Heartbeats live inside `connection.Conn.Run`, so each session gets its own.
- **Backoff** is full jitter, 500ms base, 30s cap. The attempt counter resets only after a session stayed up 30s. Resetting on every successful dial would make a server that accepts then drops produce a reconnect storm.
- **Fresh token every dial** (`auth.Client.AccessToken` exchanges each time, nothing is cached). No refresh timer: the gateway checks the token only at upgrade, so a token expiring mid-session does not matter. Revisit if the server starts closing sockets at token expiry.
- **Stop, don't retry:** 4002 (`ErrReplaced`, exit non-zero), 4003, 4004 (`connection.StatusRevoked`), a 401 at upgrade and a missing or rejected credential (all `ErrLoginRequired`, "run agenthub login"). Everything else reconnects, including 1008 (logged at error, since it means a bug) and handler errors.
- `runtime.hello` announces an empty agent list until RT-008.
- A second `agenthub start` fails at `inbox.Open` (bbolt lock), before it can dial and replace the first.

- **Revocation (RT-010, #49) needs no separate code.** SEC-005 closes a revoked runtime with 4004 and RT-006 maps it to `ErrLoginRequired`, so `agenthub start` stops and says "run agenthub login". Tests: `TestStartStopsWhenReconnectingCannotHelp` (revoked, runtime gone), `TestStartWithARevokedCredentialAsksForLogin`, supervisor `Classify` table, and the e2e revoked case.
- **After reconnect** the runtime reports held and running work first: [[runtime-reconciliation]].

Related: [[runtime-inbox]], [[runtime-presence]], [[runtime-cli-auth]], [[runtime-reconciliation]]
