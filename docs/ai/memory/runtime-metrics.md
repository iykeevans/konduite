---
name: runtime-metrics
description: "OBS-009 runtime metrics export: otlp_endpoint config key (off by default, OTEL_* env not read), telemetry.SetupMetrics and flush on exit in start and mcp, the shared runmetrics recorder for adapters, outcomes and label rules; read before adding adapter metrics or another exporter"
metadata:
  type: project
  modified: 2026-12-06
---

# Runtime metrics

Decided in OBS-009 (#240), 2026-12-06. Code: `runtime/internal/telemetry`, `runtime/internal/cli/metrics.go`, `runtime/internal/adapters/runmetrics`.

- **Off by default.** `otlp_endpoint` in the runtime config is an http(s) base URL such as `http://localhost:4318`; `/v1/metrics` is appended. It goes through `validateURL`, so credentials in the URL are refused. There is no headers or auth option: the secret-key scan would refuse such keys and secrets stay out of the file.
- **`OTEL_EXPORTER_OTLP_*` env is not read.** The ticket says config, and a shell that exports those vars for the backend must not switch on runtime export by accident. The backend does read them (`backend/internal/platform/metrics`).
- **Setup and flush.** `agenthub start` and `agenthub mcp` call `cli.setupMetrics` after the logger is built and before adapters are constructed, because adapters read the global provider. It returns a flush that runs on exit with a 5 s timeout and its own context, so it survives a canceled signal context. `mcp` is short-lived, so without the flush it would lose its last 60 s window. A setup error is a warning, never fatal.
- **Exporter errors go to the runtime logger** via `otel.SetErrorHandler`, never the default stderr format. `mcp` keeps stdout for the protocol.
- **Shared recorder.** `runmetrics.New(mp, provider)` makes `konduite.runtime.<provider>.executions` (counter) and `.execution.duration` (histogram, seconds). The only label is `outcome`: `completed`, `failed`, `canceled`, `start_failed`. Codex and Claude Code use it. The Claude Code provider string is `claude_code`, so its names are `konduite.runtime.claude_code.*`.
- **To add metrics for a new adapter:** call `runmetrics.New(mp, Provider)`, take `began` before the process starts, call `Observe` once per execution at the terminal event, and once for a start failure after input validation. Reject-before-start (missing message id, canceled ctx, bad session id) is not counted.
- **Labels stay bounded.** Never ids, prompt text, paths or URLs. Resource attributes are `service.name=agenthub` and `service.version`.
- **Claude Code lazy provider.** `WithMeterProvider` is optional; the global provider is read on the first run, so one installed after `New` still applies.
- **Live-verified 2026-12-06.** A real Codex run with `otlp_endpoint=http://localhost:4318` showed up in Prometheus as `konduite_runtime_codex_executions_total{outcome="completed",exported_job="agenthub"}` about 20 s after the flush. Query by the `_total` suffix; the collector's Prometheus exporter adds it.

Related: [[codex-adapter]], [[claude-code-adapter]], [[mcp-server]], [[execution-metrics]], [[tracing]]
