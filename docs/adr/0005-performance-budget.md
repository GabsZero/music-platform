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

### 2026-12-15: a read-through cache moves the ceiling from LocalStack to the catalog's CPU
The catalog now has an in-process read-through cache in front of DynamoDB
(`services/catalog/internal/storage/cache`). Found tracks are kept for 60s, the same
`max-age` the API sends, and "not found" for 10s. Concurrent misses for one id share
a single GetItem. `CATALOG_CACHE_TTL=0` turns the cache off, which is how the
baseline below was measured.

Without cache (`CATALOG_CACHE_TTL=0`):

| Rate | p95 | p99 | Result |
|---|---|---|---|
| 250 req/s, cold (run started 1s after the catalog) | 443ms | 572ms | **budget broken** |
| 250 req/s, warm | 58ms | 179ms | pass |
| 500 req/s, warm | 1.16s | 1.42s | **budget broken**, 493 dropped iterations |

With cache, every request to one of the 4 seeded ids (`MISS_RATIO=0`, the best case):

| Rate | p95 | p99 | Result |
|---|---|---|---|
| 250 → 3000 req/s | 0.19–0.33ms | 0.33–2.4ms | pass |
| 4000 req/s | 4.8ms | 36ms | pass |
| 6000 req/s | 363ms | 424ms | **budget broken** |

At 6000 req/s the catalog used ~48% CPU against its 0.5 CPU limit. It is now limited
by its own CPU quota, not by storage. k6 stayed below one core, so the load generator
was not the limit.

With cache, 10% of requests to unique unknown ids (`MISS_RATIO=0.1`). Each of these
is a guaranteed miss, so storage load is exactly 10% of the rate:

| Rate | GetItem/s | p95 | p99 | Result |
|---|---|---|---|---|
| 250 → 1500 req/s | 25–150 | 5.0–8.6ms | 6.6–24ms | pass |
| 2000 req/s | 200 | 25ms | 98ms | pass |
| 3000 req/s | 300 | 194ms | 703ms | **p99 broken** |

The break comes at the same 200–250 GetItem/s as the first finding. Cache hits stay
sub-millisecond, but the misses queue on LocalStack and fill the tail. The p99
breaks before the p95 because misses are only 10% of requests.

Consequences:
- Storage load is `rate × miss ratio`. The cache holds the budget as long as that
  stays under what the data layer can serve. Locally that is ~200 GetItem/s.
- The 4000–6000 req/s ceiling is a best case for one container at 0.5 CPU. Every
  request is a hit, the catalog has 4 tracks and the payloads are tiny. It is not a
  capacity claim for production.
- The miss ratio of real traffic is the number that matters, and it is not measured
  yet. `catalog.cache.lookups{result}` reports it once there is real traffic. Locally,
  a seed with many more tracks and a skewed (Zipf-like) id distribution would be the
  next step toward a realistic hit rate.

Reproduce: `CATALOG_CACHE_TTL=0 docker compose up -d catalog` for the baseline,
`docker compose up -d catalog` to turn the cache back on, then
`make stress-test`, `MISS_RATIO=0.1 make stress-test` or
`STRESS_RATES=4000,6000,8000 make stress-test`.

### 2026-12-15: with a long-tail catalog, the TTL decides the load on storage, not the cache size
Setup: 50,000 synthetic tracks (`make seed-synthetic`). k6 picks ids with a Zipf
distribution, s = 1.0 (`CATALOG_SIZE=50000`), so a few tracks get most requests and
a long tail gets few. The hit rate is read from `catalog.cache.lookups` in Prometheus.

**Cold cache** (staircase starts right after the catalog starts):

| Cache | Hit rate, first 60s | Misses/s | Result |
|---|---|---|---|
| TTL 60s, 10k entries | 54% → 70% | 105 → 148 | **breaks at 1000 req/s** |
| TTL 60s, 100k entries | 53% → 68% | 110 → 159 | **breaks at 1000 req/s** |
| TTL 300s, 100k entries | 55% → 70% | 106 → 149 | **breaks at 1000 req/s** |

Neither the size nor the TTL helps here: in the first minute every distinct id is a
miss, whatever the settings. Each deploy or restart starts like this.

**Warm cache** (`STRESS_WARMUP=3m` at 500 req/s first, 100k entries):

| Rate | TTL 60s: misses/s (hit) | TTL 300s: misses/s (hit) |
|---|---|---|
| 500 req/s | 135 (73%) | 57 (89%) |
| 1000 req/s | **breaks**: p95 291ms, p99 471ms | 112 (89%), p95 8ms |
| 1500 req/s | — | 143 (90%), p95 8ms |
| 2000 req/s | — | 158 (92%), p95 11ms |
| 3000 req/s | — | 192 (94%), p95 28ms, p99 109ms |

A simple model predicts this well. Each track cycles through one miss, then hits for
TTL seconds, so with Poisson arrivals at rate λ a track misses λ / (1 + λ·TTL) times
per second. Summed over the Zipf distribution, the model predicts 131 misses/s at
500 req/s with TTL 60s (135 measured) and 206/s at 1000 req/s, at the ~200–250
GetItem/s LocalStack ceiling. With TTL 300s it predicts 93/s at 1000 req/s and
129/s at 3000 req/s. The measurements run a little higher because a 3-minute warm-up
does not fill a 5-minute TTL.

Consequences:
- **The TTL is the lever.** Every cached track goes back to storage once per TTL,
  so on average misses/s ≤ catalog size / TTL, whatever the traffic. A bigger cache
  only matters if it cannot hold the tracks requested within one TTL. Here, 10k
  entries and 100k entries behaved the same.
- **Choosing the TTL is a freshness decision.** A metadata edit shows up after at
  most TTL + the client's `max-age` + `stale-while-revalidate`. Today that is
  60s + 60s + 300s. A 300s TTL would make it 300s + 60s + 300s. Not decided here:
  the default stays 60s.
- **Cold starts are the real risk.** A new container sends every distinct id to
  storage for its first minute. Options, not decided: warm the top-N tracks before
  accepting traffic, roll deploys out gradually, or use a shared cache (Redis /
  ElastiCache) that outlives the container.
- These numbers depend on s = 1.0 and on the LocalStack ceiling. With s = 1.2 the
  model predicts half the misses. Real popularity skew should come from activity
  data once that service exists.

Reproduce:
```sh
make seed-synthetic                                        # 50k tracks, ~20s
CATALOG_CACHE_TTL=300s CATALOG_CACHE_MAX_ENTRIES=100000 docker compose up -d catalog
CATALOG_SIZE=50000 STRESS_WARMUP=3m STRESS_RATES=500,1000,1500,2000,3000 make stress-test
```
