# Alerting runbook

Alert rules live in `infrastructure/observability/alerts.yml`. Services export OTLP metrics to the OTel collector, which exposes them to Prometheus on `:8889`. Locally, `make infra-up` starts Prometheus on http://localhost:9090. In production, load the same rule file into your Prometheus-compatible ruler and route `severity: page` to the pager and `severity: ticket` to the queue. The receiver and its credentials are deployment config and stay out of the repo.

Validate rule changes with:

```
docker run --rm --entrypoint sh -v "$PWD/infrastructure/observability":/w -w /w prom/prometheus:v3.5.0 \
  -c "promtool check rules alerts.yml && promtool test rules alerts_test.yml"
```

Metric names below are the OTel names from the code, as Prometheus renders them.

## DeadLetterStreamGrowing

Metric: `konduite_nats_dlq_messages` (`konduite.nats.dlq.messages`, worker).

A consumer gave up on messages and moved them to the dead-letter stream. Find the subject and error in the worker logs, fix the cause, then replay with the admin replay endpoint (see the consumer retry note in `docs/ai/memory/consumer-retry-and-dlq.md`). `DeadLetterStreamNotEmpty` is the ticket-level reminder when the stream is not draining.

## ConsumerLagHigh

Metric: `konduite_nats_consumer_pending` per `stream` and `consumer`. `konduite_nats_consumer_ack_pending` shows messages delivered but not acknowledged: a high value there with low pending points at a stuck handler, not a slow one. Check that the worker is running and its logs for a failing handler.

## RuntimeDisconnectSpike

Metrics: `konduite_gateway_reconnects_total` and `konduite_gateway_connections_active` (API). A reconnect burst or a sudden drop in open connections usually means an API deploy or restart, a proxy or load balancer idle timeout, or a network event. Check for a recent API deploy first. Runtimes reconnect on their own; deliveries missed while one is offline stay in `message_deliveries`.

## RuntimeConnectionSilent

Metric: `konduite_gateway_last_frame_age_seconds`, the age of the quietest open connection. A connection silent past the heartbeat interval is probably half-open. Check the runtime's network; if the alert stays up, restart the API.

## Not alerted yet

- Delivery P95 above 2 seconds: no delivery latency metric exists. Add a histogram around outbox publish to runtime ack, then add a `histogram_quantile(0.95, ...) > 2` rule.
- Slack failures: the Slack integration exports no metric. Add a counter of failed Slack API calls, then alert on its rate.
