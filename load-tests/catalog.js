// Load tests for the catalog read path (docs/adr/0005-performance-budget.md).
//
//   PROFILE=budget (default, `make load-test`)
//     warmup: 10s at 50 req/s. Measured and shown, never fails the run (cold start lives here).
//     steady: 60s at 200 req/s. Fails on p95 >= 200ms, p99 >= 400ms, >1% errors,
//             or ANY dropped iteration.
//
//   PROFILE=stress (`make stress-test`)
//     A staircase of fixed rates, 20s each. Every step has its own thresholds; the run
//     aborts at the first step that breaks the budget, which is the answer.
//     Rates can be overridden: STRESS_RATES=100,150,200,250
//     STRESS_WARMUP=3m first runs the lowest rate for that long, unmeasured, so the
//     cache reaches steady state before the staircase (otherwise it measures a cold cache).
//
//   MISS_RATIO (both profiles, default 0)
//     Fraction of requests sent to a unique, never-seen track id. Each one is a
//     guaranteed cache miss: a DynamoDB GetItem that returns 404. The rest go to the
//     seeded tracks, which stay cached. So storage load is exactly rate x MISS_RATIO,
//     and the run shows how much of the load the cache must absorb to hold the budget.
//     Without it, the 4 seeded ids are all cache hits after the first second.
//
//   CATALOG_SIZE (both profiles, default 0)
//     Request the synthetic catalog written by `make seed-synthetic` (trk_000001 …)
//     instead of the 4 hand-written tracks. Must match SEED_TRACKS. Ids follow a Zipf
//     distribution, like real listening: a few hits get most plays, a long tail gets
//     few. ZIPF_S sets the skew (default 1.0; higher means more concentrated).
//     The cache hit rate then emerges from popularity, TTL and cache size.
//
// Why dropped iterations fail the run: with an arrival-rate executor, when the service
// slows down k6 runs out of VUs and skips requests. Skipped requests have no latency,
// so they never reach the p95. Without this check, overload can make the p95 look *better*.
import http from 'k6/http';
import { check } from 'k6';
import { SharedArray } from 'k6/data';

const BASE = __ENV.CATALOG_URL || 'http://localhost:8081';
const PROFILE = __ENV.PROFILE || 'budget';
const TRACKS = ['trk_0001', 'trk_0002', 'trk_0003', 'trk_0004'];
const MISS_RATIO = Number(__ENV.MISS_RATIO || 0);
const CATALOG_SIZE = Number(__ENV.CATALOG_SIZE || 0);
const ZIPF_S = Number(__ENV.ZIPF_S || 1);
if (!(Number.isInteger(CATALOG_SIZE) && CATALOG_SIZE >= 0 && CATALOG_SIZE <= 999999)) {
  throw new Error(`CATALOG_SIZE must be an integer between 0 and 999999, got "${__ENV.CATALOG_SIZE}"`);
}
if (!(ZIPF_S > 0)) {
  throw new Error(`ZIPF_S must be positive, got "${__ENV.ZIPF_S}"`);
}

// Cumulative Zipf distribution over ranks 1..CATALOG_SIZE: P(rank k) ∝ 1 / k^s.
// Built once and shared read-only by all VUs (thousands of VUs each holding a copy
// would cost gigabytes).
const zipfCdf = new SharedArray('zipf-cdf', () => {
  const weights = [];
  let total = 0;
  for (let k = 1; k <= CATALOG_SIZE; k++) {
    total += 1 / Math.pow(k, ZIPF_S);
    weights.push(total);
  }
  return weights.map((w) => w / total);
});

// Binary search for the first rank whose cumulative probability reaches u.
function zipfRank() {
  const u = Math.random();
  let lo = 0;
  let hi = zipfCdf.length - 1;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (zipfCdf[mid] < u) lo = mid + 1;
    else hi = mid;
  }
  return lo + 1;
}

function knownTrackId() {
  if (CATALOG_SIZE > 0) {
    // Rank k maps to trk_00000k: the most popular tracks are the first ids.
    return `trk_${String(zipfRank()).padStart(6, '0')}`;
  }
  return TRACKS[Math.floor(Math.random() * TRACKS.length)];
}
if (!(MISS_RATIO >= 0 && MISS_RATIO <= 1)) {
  throw new Error(`MISS_RATIO must be between 0 and 1, got "${__ENV.MISS_RATIO}"`);
}

const BUDGET = { p95: 200, p99: 400 };
const STRESS_RATES = (__ENV.STRESS_RATES || '250,500,1000,1500,2000,3000').split(',').map(Number);
const STRESS_STEP_SECONDS = 20;
const STRESS_WARMUP_SECONDS = parseDuration(__ENV.STRESS_WARMUP || '0s');

// Accepts k6-style "90s", "3m" or a bare number of seconds.
function parseDuration(text) {
  const m = /^(\d+)(s|m)?$/.exec(text);
  if (!m) throw new Error(`STRESS_WARMUP must look like 90s or 3m, got "${text}"`);
  return Number(m[1]) * (m[2] === 'm' ? 60 : 1);
}

// All VUs are allocated up front. If k6 has to create VUs mid-run it drops iterations
// while doing so, and those drops would be k6's fault, not the service's. With every VU
// ready, a drop means requests in flight really exceeded `vus` (= rate x latency).
function arrivalRate(rate, duration, startTime, vus) {
  return {
    executor: 'constant-arrival-rate',
    rate,
    timeUnit: '1s',
    duration,
    startTime,
    preAllocatedVUs: vus,
    maxVUs: vus,
  };
}

// abort=true stops the whole run on the first breach (used by the stress staircase:
// once a step breaks the budget, higher rates add nothing but load on the machine).
function budgetThresholds(scenario, abort = false) {
  const t = (threshold) => (abort ? { threshold, abortOnFail: true, delayAbortEval: '5s' } : threshold);
  return {
    [`http_req_duration{scenario:${scenario}}`]: [t(`p(95)<${BUDGET.p95}`), t(`p(99)<${BUDGET.p99}`)],
    [`http_req_failed{scenario:${scenario}}`]: [t('rate<0.01')],
    [`dropped_iterations{scenario:${scenario}}`]: [t('count==0')],
  };
}

function budgetProfile() {
  return {
    scenarios: {
      warmup: arrivalRate(50, '10s', '0s', 50),
      steady: arrivalRate(200, '1m', '10s', 100),
    },
    thresholds: {
      // Always passes: it only makes the warm-up numbers appear in the summary.
      'http_req_duration{scenario:warmup}': ['max>=0'],
      ...budgetThresholds('steady'),
    },
  };
}

function stressProfile() {
  const scenarios = {};
  let thresholds = {};
  const offset = STRESS_WARMUP_SECONDS;
  if (offset > 0) {
    const rate = Math.min(...STRESS_RATES);
    scenarios.warmup = arrivalRate(rate, `${offset}s`, '0s', Math.max(50, Math.ceil(rate * 0.4)));
    // Always passes: it only makes the warm-up numbers appear in the summary.
    thresholds['http_req_duration{scenario:warmup}'] = ['max>=0'];
  }
  STRESS_RATES.forEach((rate, i) => {
    const name = `rate_${String(rate).padStart(4, '0')}`;
    // Enough VUs to hold the budget latency with margin: rate x 0.4s.
    const vus = Math.max(50, Math.ceil(rate * 0.4));
    scenarios[name] = arrivalRate(rate, `${STRESS_STEP_SECONDS}s`, `${offset + i * STRESS_STEP_SECONDS}s`, vus);
    thresholds = { ...thresholds, ...budgetThresholds(name, true) };
  });
  return { scenarios, thresholds };
}

export const options = {
  ...(PROFILE === 'stress' ? stressProfile() : budgetProfile()),
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

// For unknown ids a 404 is the correct answer, so it must not count as a failed request.
const unknownIdResponse = http.expectedStatuses(404);

export default function () {
  if (Math.random() < MISS_RATIO) {
    // VU + iteration is unique within a run, so the id has never been cached.
    const id = `miss_${__VU}_${__ITER}`;
    const res = http.get(`${BASE}/tracks/${id}`, {
      tags: { name: 'GET /tracks/{id}', kind: 'unknown' },
      responseCallback: unknownIdResponse,
    });
    check(res, { 'unknown id: 404': (r) => r.status === 404 });
    return;
  }

  const id = knownTrackId();
  const res = http.get(`${BASE}/tracks/${id}`, { tags: { name: 'GET /tracks/{id}', kind: 'known' } });
  check(res, { 'known id: 200': (r) => r.status === 200 });
}
