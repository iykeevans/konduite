---
name: failure-suite
description: "MSG-014 fault suite in backend/e2e/failure_test.go and real_faults_test.go: how each fault is injected, the Postgres and NATS Toxiproxy and restart helpers, and what is still not covered; read before adding a fault case or touching natstest"
metadata:
  type: project
  modified: 2026-12-06
---

# Failure suite (MSG-014)

Code: `backend/e2e/failure_test.go` on the M1 harness (`harness_test.go`). Build tag `integration`.

- **Injection points are controlled by the test, not timed.** The router is stopped and restarted (`stack.stopRouter`, `stack.startRouter`); the router handler is wrapped to fail after a successful commit (simulates a crash before the ack, NATS redelivers); a trigger on `messages` aborts the transaction for one marker content; `pg_terminate_backend` cuts pool connections between requests; a pending delivery's `created_at` is aged past the TTL before `SweepOnce`.
- **Real faults (`real_faults_test.go`).** `dbtest.NewBehindProxy` gives a dedicated Postgres behind Toxiproxy (`Faulty.App` through the proxy, `Faulty.Direct` for assertions). A pgx `QueryTracer` fires the fault at an exact statement: cut before the outbox insert of a message write (rolls back, retry creates once), or `Blackhole` before `COMMIT` then cut once a trigger's NOTIFY shows the commit landed (answer lost, retry returns the stored message with 200). `natstest.Proxy.StopServer`/`StartServer` stop and start the real NATS container with its file store; with the proxy's stable address the clients reconnect. A relay worker is killed by `pg_terminate_backend` on its claim connection from a publisher wrapper after half the batch; a second pass republishes and the stream's message id dedupe keeps the count exact. `faultproxy` holds the shared Toxiproxy client.
- **NATS outages go through Toxiproxy.** `natstest.NewBehindProxy` puts the NATS container behind a Toxiproxy on a shared docker network. `Proxy.Disable`/`Enable` cut and restore the link on the same address. Restarting the container without the proxy gives it a new host port and the nats.go client keeps dialing the old one (observed: publishes hit the 5s deadline forever); behind the proxy the upstream is the docker network alias, so a restart is safe.
- **Dead letters:** a malformed `message.created` payload is `nats.Permanent`, so it is dead-lettered on attempt 1 and the queue keeps moving. Read with `bus.Client.DeadLetters`.
- **Relay:** the outbox relay retries a failed pass with backoff (500ms, 1s, 2s ...) and has a poll safety net, so a NATS outage after commit is recovered without a notification.
- **Not covered:** a Postgres failover to another server (only a cut link to one server), a worker killed as a separate OS process (the relay case kills its database session in-process, which leaves the same database state), and toxics other than disable and blackhole (latency, partial writes).
- The first run of a fresh machine pulls `ghcr.io/shopify/toxiproxy:2.12.0`; that can add about two minutes to the first outage test.

Related: [[m1-roundtrip-gate]], [[consumer-retry-and-dlq]], [[delivery-sweeper]], [[message-routing]]
