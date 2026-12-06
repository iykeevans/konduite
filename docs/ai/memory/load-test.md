---
name: load-test
description: "OBS-008 load test for runtime connections and delivery: why a Go test in backend/e2e instead of k6, the opt-in build tags, the thresholds, and the measured fan-out limit; read before changing the load test or quoting its numbers"
metadata:
  type: project
  modified: 2026-12-05
---

# Load test

Decided in OBS-008 (#39), 2026-12-05. Code: `backend/e2e/load_test.go` (`TestRuntimeLoad`), `backend/e2e/loadstats_test.go` (thresholds and percentiles, unit tested), `make load-test`. Results and gaps: `docs/performance/load-test.md`.

- A Go test, not k6. It reuses the M1 gate's stack; k6 would need its own copy of the runtime frame protocol and the token exchange.
- Build tag `integration && load`. `make test-integration` (tag `integration`) and CI skip it. Opt in with `make load-test`.
- Latency is `message_deliveries.acknowledged_at - messages.created_at`, so it includes the outbox, NATS, router, push and ack.
- Posts are paced (`LOAD_RATE`, default 20/s). A burst measures queueing, not the path. A burst of 200 messages to 25 runtimes gave P95 5.4 s.
- Measured on a laptop, single runs: 100 runtimes at 5/s passes P95 (1.08 s); at 10/s it failed twice (2.41 s, 4.63 s). Runs of the same config vary a lot, so quote spreads. Fan-out (deliveries per second) looks like the limit, not connection count; not profiled yet.
