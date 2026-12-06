# Runtime connection and delivery load test

OBS-008 (#39). The load test puts many runtimes on real WebSockets at once, posts messages through the API, and measures how long each runtime delivery takes from message creation to runtime acknowledgement.

It is a Go test in `backend/e2e/load_test.go`, not k6. It reuses the M1 gate's stack (Postgres and NATS in testcontainers, the real API router, the runtime gateway, outbox relay, router consumer and pusher), so the numbers come from the same path the gate exercises. A k6 script would need a second copy of the runtime protocol and the token exchange.

## Running it

```sh
make load-test
LOAD_RUNTIMES=100 LOAD_RATE=5 LOAD_MESSAGES=200 make load-test
```

Needs Docker (testcontainers). The test carries the `integration && load` build tags. `make test`, `make test-integration` and CI leave it out.

| Variable | Default | Meaning |
|---|---|---|
| `LOAD_RUNTIMES` | 25 | Runtimes connected at the same time, each with one echo agent in one conversation |
| `LOAD_MESSAGES` | 200 | Messages posted by one user into that conversation |
| `LOAD_RATE` | 20 | Messages per second sent by the poster |
| `LOAD_CONCURRENCY` | 8 | Maximum POSTs in flight |

Each message fans out to every runtime, so a run produces `LOAD_RUNTIMES x LOAD_MESSAGES` deliveries.

## What is measured

- **Delivery latency**: `message_deliveries.acknowledged_at` minus `messages.created_at`, for every runtime delivery in the run. This covers the outbox, NATS, the router, the push and the runtime's ack. P50, P95, P99 and max are reported.
- **Acknowledgement**: every delivery reaches `acknowledged`, counted from the `message.acknowledged` events and the delivery rows.
- **Duplicate execution**: each runtime invokes its adapter exactly once per message. The runtime side is the frame-level client from the M1 gate, which dedupes by frame id.
- **Post failures**: every POST returns 201.

The test waits on the event channel with a three-minute deadline. It does not sleep or poll.

## Thresholds

| Threshold | Source | Rule |
|---|---|---|
| Delivery P95 | ADR-007 (creation to acknowledgement) | at most 2 s |
| Acknowledged deliveries | ADR-006 at-least-once delivery | all of them |
| Duplicate adapter runs | ADR-006 idempotency | none |
| Message POSTs | API | none failed |

`thresholdViolations` in `backend/e2e/loadstats_test.go` holds the rules. The unit tests for it run in `make test`.

## Results

Single runs on a laptop (arm64, Docker Desktop, Postgres and NATS in containers, 8 posters, 200 messages). These are not production numbers. Rerun on the target hardware before you rely on them.

| Runtimes | Rate (msg/s) | Deliveries | P50 | P95 | P99 | Max | Result |
|---|---|---|---|---|---|---|---|
| 25 | 20 | 5,000 | 0.039 s | 0.769 s | 0.899 s | 0.933 s | pass |
| 25 | 40 | 5,000 | 0.096 s | 0.448 s | 0.473 s | 0.485 s | pass |
| 100 | 5 | 20,000 | 0.174 s | 1.076 s | 1.285 s | 1.382 s | pass |
| 100 | 10 | 20,000 | 1.142 s | 2.406 s | 2.455 s | 2.492 s | fail (P95) |
| 25 | 20 (repeat) | 5,000 | 0.023 s | 0.095 s | 0.302 s | 0.352 s | pass |
| 25 | burst (about 200 msg/s) | 5,000 | 3.786 s | 5.407 s | 5.553 s | 5.571 s | fail (P95) |
| 100 | burst (about 200 msg/s) | 20,000 | 9.476 s | 24.832 s | 25.607 s | 25.784 s | fail (P95) |
| 100 | 10 (repeat) | 20,000 | 1.026 s | 4.634 s | 5.032 s | 5.122 s | fail (P95) |

The two burst rows came from an earlier build of the test that had no pacing. They sent all 200 messages as fast as the eight posters could, so latency is mostly queueing behind the fan-out.

Repeats of the same configuration moved a lot. 25 runtimes at 20/s gave P95 0.77 s, then 0.10 s. 100 runtimes at 10/s gave P95 2.41 s, then 4.63 s. Treat any single run as a sample, not a result.

## What this says

- On this setup, the P95 budget held in every run at 25 runtimes at 20 messages per second and at 100 runtimes at 5 messages per second (one run each). It broke in both runs at 100 runtimes at 10 messages per second, about 1,000 deliveries per second.
- Latency grows with the fan-out rate (messages times runtimes per second), not with the number of runtimes alone. A message to 100 runtimes costs 100 deliveries.
- The pipeline delivered 20,000 of 20,000 deliveries with no duplicate runs in every run, including the failing ones. The failures are latency, not correctness.

## Gaps

- Results vary a lot between runs of the same configuration. Repeat each configuration several times and quote the spread, not one run.
- No profile yet of where the time goes at 100 runtimes (router, pusher, relay or database). The next step is to profile that run before tuning anything.
- Connections are opened once and held. Connection churn, reconnect storms and ramp-up are not measured.
- Runtime-side time (adapter and inbox) is not included. The test's runtime client only records frames and acks.
- Runs on one machine with containers, so the database and NATS compete with the load generator for CPU.
