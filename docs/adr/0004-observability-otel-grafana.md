# 4. OpenTelemetry everywhere, Grafana LGTM locally

Status: accepted · 2026-12-15

## Context
A request crosses services, a bus and queues in four languages. Logs alone
cannot explain where the time went.

## Decision
- Every service exports traces, metrics and logs over OTLP, configured only
  through the standard `OTEL_*` environment variables.
- Locally, `grafana/otel-lgtm` receives everything (Loki, Tempo, Prometheus, Grafana).
- Logs carry the trace id, so Grafana can jump from a log line to its trace and back.
- Trace context crosses async boundaries through the event envelope's `traceparent`.
- HTTP spans are named after the route pattern (`GET /tracks/{id}`), never the raw URL.
- Dashboards are committed under `infra/observability/` and provisioned on startup.

## Consequences
- LocalStack Lambda containers must join the compose network (`LAMBDA_DOCKER_NETWORK`)
  to reach the collector.
