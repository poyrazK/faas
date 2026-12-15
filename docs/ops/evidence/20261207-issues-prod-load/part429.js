import http from 'k6/http';
import { Counter } from 'k6/metrics';
import { uuidv4 } from 'https://jslib.k6.io/k6-utils/1.4.0/index.js';

const accepted = new Counter('ev_accepted');
const dup = new Counter('ev_duplicate');
const limited = new Counter('ev_429');
const limitedRetryAfter = new Counter('ev_429_with_retry_after');
const limitedProblem = new Counter('ev_429_problem_json');
const server5xx = new Counter('ev_5xx');
const other = new Counter('ev_other');

const TOKEN = __ENV.TOKEN;
const URL = 'https://api.gregale.dev/v1/apps/issload429-1207/issue-events';
const TYPES = ['LoadTypeError', 'LoadRangeError', 'LoadDbTimeout'];

export const options = {
  scenarios: {
    overcap: { executor: 'constant-arrival-rate', rate: 60, timeUnit: '1s', duration: '3m', preAllocatedVUs: 60, maxVUs: 200 },
  },
  summaryTrendStats: ['avg', 'p(50)', 'p(95)', 'p(99)', 'max'],
};

export default function () {
  const t = TYPES[Math.floor(Math.random() * TYPES.length)];
  const body = JSON.stringify({
    event_id: uuidv4(),
    occurred_at: new Date().toISOString(),
    exception_type: t,
    message: `${t} during 429 run`,
    stack_trace: `${t}: during 429 run\n    at handler (/app/server.js:3:9)`,
    request_id: uuidv4(),
    route: '/load',
  });
  const r = http.post(URL, body, { headers: { Authorization: `Bearer ${TOKEN}`, 'Content-Type': 'application/json' }, timeout: '15s' });
  if (r.status === 202 || r.status === 200) {
    let d = false;
    try { d = r.json('duplicate') === true; } catch (e) {}
    if (d) dup.add(1); else accepted.add(1);
  } else if (r.status === 429) {
    limited.add(1);
    if (r.headers['Retry-After']) limitedRetryAfter.add(1);
    if (String(r.headers['Content-Type'] || '').includes('problem+json')) limitedProblem.add(1);
    if (Math.random() < 0.002) console.log(`429 sample: retry-after=${r.headers['Retry-After']} body=${String(r.body).slice(0, 300)}`);
  } else if (r.status >= 500) {
    server5xx.add(1);
    console.warn(`5xx ${r.status}: ${String(r.body).slice(0, 200)}`);
  } else {
    other.add(1);
    if (Math.random() < 0.05) console.warn(`status ${r.status}: ${String(r.body).slice(0, 200)}`);
  }
}
