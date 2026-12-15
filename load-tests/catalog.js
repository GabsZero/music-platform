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
//
// Why dropped iterations fail the run: with an arrival-rate executor, when the service
// slows down k6 runs out of VUs and skips requests. Skipped requests have no latency,
// so they never reach the p95. Without this check, overload can make the p95 look *better*.
import http from 'k6/http';
import { check } from 'k6';

const BASE = __ENV.CATALOG_URL || 'http://localhost:8081';
const PROFILE = __ENV.PROFILE || 'budget';
const TRACKS = ['trk_0001', 'trk_0002', 'trk_0003', 'trk_0004'];

const BUDGET = { p95: 200, p99: 400 };
const STRESS_RATES = (__ENV.STRESS_RATES || '250,500,1000,1500,2000,3000').split(',').map(Number);
const STRESS_STEP_SECONDS = 20;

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
  STRESS_RATES.forEach((rate, i) => {
    const name = `rate_${String(rate).padStart(4, '0')}`;
    // Enough VUs to hold the budget latency with margin: rate x 0.4s.
    const vus = Math.max(50, Math.ceil(rate * 0.4));
    scenarios[name] = arrivalRate(rate, `${STRESS_STEP_SECONDS}s`, `${i * STRESS_STEP_SECONDS}s`, vus);
    thresholds = { ...thresholds, ...budgetThresholds(name, true) };
  });
  return { scenarios, thresholds };
}

export const options = {
  ...(PROFILE === 'stress' ? stressProfile() : budgetProfile()),
  summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
};

export default function () {
  const id = TRACKS[Math.floor(Math.random() * TRACKS.length)];
  const res = http.get(`${BASE}/tracks/${id}`, { tags: { name: 'GET /tracks/{id}' } });
  check(res, { 'status 200': (r) => r.status === 200 });
}
