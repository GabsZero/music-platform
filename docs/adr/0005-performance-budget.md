# 5. Performance budget

Status: accepted · 2026-12-15

## Decision
| Target | Budget | How it is checked |
|---|---|---|
| API read endpoints | p95 < 200ms, p99 < 400ms at 200 req/s | k6 thresholds (`make load-test`), fail on breach |
| Page load | TTFB p95 < 200ms, LCP < 1s | Lighthouse with "Slow 4G" throttling |
| Interaction | INP < 200ms | Lighthouse / Web Vitals |
| Async | TrackPlayed processed < 5s p95 after publish | Trace duration in Tempo |

Design rules that follow from it:
- The hot read path never waits on a Lambda cold start: Lambdas do async work only.
- Reads are cacheable by default (`Cache-Control` on catalog responses).
- Recommendations are precomputed; serving them is a single key lookup.

## What local measurement does not cover
Real network round trips to an AWS region, CDN edge behaviour and Lambda cold
starts. These are documented, not measured, while the project runs on LocalStack.
To make local numbers meaningful, service containers get CPU/memory limits
close to small production instances.

## Findings

### 2026-12-15: the local ceiling is LocalStack, not the catalog
`make stress-test` with rates 150 → 400 req/s on `GET /tracks/{id}`:

| Rate | p95 | p99 | Result |
|---|---|---|---|
| 150 req/s | 7ms | 269ms | pass |
| 200 req/s | 11ms | 32ms | pass |
| 250 req/s | 375ms | 463ms | **budget broken**, run aborted |

During a 200 req/s run the catalog container used ~11% CPU (limit 50%), while
LocalStack sat at ~100% of one core. Its gateway is effectively single-core, so
it caps around 200–250 DynamoDB calls per second. Tempo traces confirm it: in
the slow requests, 100% of the time is inside the `DynamoDB.GetItem` span.

LocalStack also stalls for ~300–400ms about once per run. In Tempo, all slow
traces fall in a single second, and every request in flight waits together.
This is why p99 at 150 req/s is worse than at 200 req/s.

Consequences:
- Local stress numbers measure the emulator. They are not a capacity claim for the service.
- To find the catalog's own ceiling, the data layer must stop being the bottleneck.
  A read-through cache in front of DynamoDB is the realistic option, since catalog
  data is read far more often than it changes.
- k6 pre-allocates every VU. Otherwise k6 drops iterations while creating VUs
  mid-run, and those drops look like service failures.
