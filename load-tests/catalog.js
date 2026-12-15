// Performance budget check for the catalog read path (docs/adr/0005-performance-budget.md).
// The run fails if p95 >= 200ms or more than 1% of requests error.
import http from 'k6/http';
import { check } from 'k6';

const BASE = __ENV.CATALOG_URL || 'http://localhost:8081';
const TRACKS = ['trk_0001', 'trk_0002', 'trk_0003', 'trk_0004'];

export const options = {
  scenarios: {
    steady: {
      executor: 'constant-arrival-rate',
      rate: 200, // requests per second
      timeUnit: '1s',
      duration: '1m',
      preAllocatedVUs: 50,
    },
  },
  thresholds: {
    http_req_duration: ['p(95)<200', 'p(99)<400'],
    http_req_failed: ['rate<0.01'],
  },
};

export default function () {
  const id = TRACKS[Math.floor(Math.random() * TRACKS.length)];
  const res = http.get(`${BASE}/tracks/${id}`, { tags: { name: 'GET /tracks/{id}' } });
  check(res, { 'status 200': (r) => r.status === 200 });
}
