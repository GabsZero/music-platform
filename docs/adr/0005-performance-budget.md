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
