# music-platform

A music streaming platform built as an exercise in distributed, event-driven
architecture: polyglot services, AWS serverless primitives (emulated locally with
LocalStack), contract-first events, end-to-end tracing and an explicit performance budget.

Music comes from CC-licensed sources (Free Music Archive dataset).

## Architecture

```
                 ┌──────────── Next.js (web + BFF) ────────────┐
                 │                                             │
        catalog (Go)   playlist (Go)   playback (Go)   search (Typesense)
            │               │               │
        DynamoDB        DynamoDB        signed URLs ──► S3 media (CDN)
                                            │
                                   TrackPlayed ──► EventBridge ──► SQS ──► activity (Rust)
                                                                              │
S3 uploads ──► EventBridge ──► ingestion (Rust) ──► TrackTranscoded         data lake (S3)
                                                                              │
                                              recommendation (Python, scheduled) ──► DynamoDB
```

| Service | Language | Status |
|---|---|---|
| [catalog](services/catalog) | Go | `GET /tracks/{id}` |
| [playlist](services/playlist) | Go | planned |
| [playback](services/playback) | Go | `POST /plays` → `TrackPlayed` |
| [ingestion](services/ingestion) | Rust | planned |
| [activity](services/activity) | Rust | planned |
| [recommendation](services/recommendation) | Python | planned |
| [web](apps/web) | TypeScript / Next.js | planned |

Why each language: [ADR 0001](docs/adr/0001-polyglot-services.md).

## Performance budget

API reads p95 < 200ms, pages TTFB p95 < 200ms and LCP < 1s.
Checked by k6 thresholds, not just stated. See [ADR 0005](docs/adr/0005-performance-budget.md).

## Running locally

Requirements: Docker, Make, Go 1.26, Node 24 (for contract validation).

```sh
cp .env.example .env        # add your free LocalStack auth token
make up                     # LocalStack + Grafana, Terraform apply, seed, services
curl localhost:8081/tracks/trk_0001
make load-test              # k6, fails if p95 >= 200ms
make down
```

Grafana (logs, traces, metrics): http://localhost:3000

Other targets: `make help`.

## Repository layout

| Path | Contents |
|---|---|
| `apps/` | Next.js frontend and BFF |
| `services/` | Backend services, one folder each |
| `contracts/events/` | JSON Schema + AsyncAPI for domain events ([ADR 0003](docs/adr/0003-json-schema-event-contracts.md)) |
| `contracts/http/` | OpenAPI per service |
| `infra/terraform/` | AWS resources; targets LocalStack or real AWS ([ADR 0002](docs/adr/0002-localstack-for-aws.md)) |
| `infra/observability/` | Grafana dashboards ([ADR 0004](docs/adr/0004-observability-otel-grafana.md)) |
| `load-tests/` | k6 scripts |
| `docs/adr/` | Architecture decision records |
