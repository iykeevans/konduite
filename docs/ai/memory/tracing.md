---
name: tracing
description: "How OpenTelemetry trace context travels API -> outbox row -> NATS headers -> consumer, where it stops (WebSocket and runtime), and the exporter env: read before adding a hop or consumer"
metadata:
  type: project
  modified: 2026-12-04
---

# Tracing

Decided in OBS-002 (#33), 2026-12-04. Code: `backend/internal/platform/telemetry`, `events.Enqueue`, `outbox/relay.go`, `platform/nats` (`Publish`, `handle`), migration `00026_outbox_trace_context.sql`.

- **Chain:** `otelhttp` server span (wraps `log.Middleware`, skips /healthz and /readyz) -> `outbox.enqueue` span, whose W3C carrier is stored in `outbox_events.trace_context` (jsonb) in the write tx -> relay `outbox.publish` span continues it from the row -> `nats.Client.Publish` injects `traceparent` into the message headers from ctx -> `Consume` extracts it and runs the handler in a `<durable> process` span. DLQ and replay copy non-`Nats-` headers, so the trace survives them.
- **The Publisher interface did not change.** The trace rides in ctx; only `Client.Publish` knows about headers.
- **Exporter:** `telemetry.Setup` installs the propagator always, and an OTLP/HTTP exporter only when `OTEL_EXPORTER_OTLP_ENDPOINT` is set (collector 4318, Jaeger UI 16686). Unset means spans exist but go nowhere.
- **Tests:** `telemetrytest.Use(t)` installs an in-memory exporter; tests using it can't run in parallel. The one-trace-id chain test is `outbox/trace_test.go`.
- **Span errors go through `log.Scrub`.** Never `RecordError` raw error text.
- **Not traced yet:** the gateway's core-NATS `Subscribe` (agenthub.rt.<id>.deliver) drops headers, so the hop to the WebSocket and the runtime is untraced. `frame.json` has `additionalProperties: false`, so a `traceparent` frame field needs a contract change plus runtime support.

Related: [[consumer-retry-and-dlq]], [[message-routing]]
