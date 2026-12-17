# music-platform

[![ci](https://github.com/GabsZero/music-platform/actions/workflows/ci.yml/badge.svg)](https://github.com/GabsZero/music-platform/actions/workflows/ci.yml)

A music streaming platform built as an exercise in distributed, event-driven
architecture: polyglot services, AWS serverless primitives (emulated locally with
LocalStack), contract-first events, end-to-end tracing and an explicit performance budget.

Music comes from CC-licensed sources (Free Music Archive dataset).

## Highlights

- **Measured, not assumed.** k6 enforces the latency budget and fails the run on a breach.
  Stress tests found the local bottleneck: LocalStack, at ~200 DynamoDB reads/s.
  Tempo traces confirmed it.
- **A read-through cache moved the ceiling.** Without the cache, the catalog breaks its budget
  between 250 and 500 req/s. With it, the catalog holds 4000 req/s on half a CPU core
  (best case: every request is a hit). With 10% misses it holds 2000 req/s. The numbers
  and their caveats are in [ADR 0005](docs/adr/0005-performance-budget.md#findings).
- **Retries are safe.** Playback derives each `eventId` from `(user, track, startedAt)`,
  so the client can resend a whole batch and each play is still counted once
  ([playback design](services/playback/README.md#design)).
- **Traces cross the event bus.** Every event envelope carries a W3C `traceparent`,
  so one trace runs from the HTTP request to the consumer.
- **Contracts come first.** Events are JSON Schemas with examples, validated in CI. Playback's
  tests check every published event against its schema.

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

Report a play, which publishes a `TrackPlayed` event:

```sh
curl -i localhost:8082/plays -H 'X-User-Id: usr_42' -H 'Content-Type: application/json' \
  -d '{"plays":[{"trackId":"trk_0001","playedMs":31000,"startedAt":"'$(date -u -d '-1 min' +%FT%TZ)'"}]}'
```

Grafana (logs, traces, metrics): http://localhost:3000. To find the request and its
`TrackPlayed publish` span, open Explore → Tempo and run `{resource.service.name="playback"}`.

![Trace of POST /plays: the HTTP span, the TrackPlayed publish span and the EventBridge PutEvents call](docs/img/playback-trace.png)
*A play report: `POST /plays` → `TrackPlayed publish` → `EventBridge.PutEvents`.*

![Trace of GET /tracks/{id} on a cache miss, with the DynamoDB GetItem span](docs/img/catalog-trace.png)
*A catalog read on a cache miss. Almost all of the time is in `DynamoDB.GetItem`, and a hit skips that span.*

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

## Decisions

| ADR | Decision |
|---|---|
| [0001](docs/adr/0001-polyglot-services.md) | One language per service, chosen for its workload |
| [0002](docs/adr/0002-localstack-for-aws.md) | Emulate AWS with LocalStack; the same Terraform deploys to real AWS |
| [0003](docs/adr/0003-json-schema-event-contracts.md) | Event contracts in JSON Schema, documented with AsyncAPI |
| [0004](docs/adr/0004-observability-otel-grafana.md) | OpenTelemetry everywhere, Grafana LGTM locally |
| [0005](docs/adr/0005-performance-budget.md) | Performance budget, and the stress-test findings behind it |

## License

Code: [MIT](LICENSE). The music is not covered by it: each track keeps the
Creative Commons license given by the Free Music Archive.
