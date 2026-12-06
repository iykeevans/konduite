---
name: failure-suite
description: "MSG-014 fault suite in backend/e2e/failure_test.go: how each fault is injected, why NATS faults go through Toxiproxy, and what is still not covered; read before adding a fault case or touching natstest"
metadata:
  type: project
  modified: 2026-12-05
---

# Failure suite (MSG-014)

Code: `backend/e2e/failure_test.go` on the M1 harness (`harness_test.go`). Build tag `integration`.

- **Injection points are controlled by the test, not timed.** The router is stopped and restarted (`stack.stopRouter`, `stack.startRouter`); the router handler is wrapped to fail after a successful commit (simulates a crash before the ack, NATS redelivers); a trigger on `messages` aborts the transaction for one marker content; `pg_terminate_backend` cuts pool connections between requests; a pending delivery's `created_at` is aged past the TTL before `SweepOnce`.
- **NATS outages go through Toxiproxy.** `natstest.NewBehindProxy` puts the NATS container behind a Toxiproxy on a shared docker network. `Proxy.Disable`/`Enable` cut and restore the link on the same address. Do not restart the NATS container instead: docker gives it a new host port and the nats.go client keeps dialing the old one (observed: publishes hit the 5s deadline forever).
- **Dead letters:** a malformed `message.created` payload is `nats.Permanent`, so it is dead-lettered on attempt 1 and the queue keeps moving. Read with `bus.Client.DeadLetters`.
- **Relay:** the outbox relay retries a failed pass with backoff (500ms, 1s, 2s ...) and has a poll safety net, so a NATS outage after commit is recovered without a notification.
- **Not covered:** a real NATS process restart (JetStream store recovery), a Postgres failover to another server (only dropped connections), and toxics other than disable (latency, reset_peer, partial writes). Those need a stable-address Postgres proxy and a NATS restart with a persistent store.
- The first run of a fresh machine pulls `ghcr.io/shopify/toxiproxy:2.12.0`; that can add about two minutes to the first outage test.

Related: [[m1-roundtrip-gate]], [[consumer-retry-and-dlq]], [[delivery-sweeper]], [[message-routing]]
