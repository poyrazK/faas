import http from 'k6/http';
import { Counter } from 'k6/metrics';
import { uuidv4 } from 'https://jslib.k6.io/k6-utils/1.4.0/index.js';

const accepted = new Counter('ev_accepted');
const dup = new Counter('ev_duplicate');
const limited = new Counter('ev_429');
const other = new Counter('ev_other');

const TOKEN = __ENV.TOKEN;
const URL = 'https://api.gregale.dev/v1/apps/issload-1207/issue-events';
const TYPES = ['LoadTypeError', 'LoadRangeError', 'LoadDbTimeout', 'LoadAuthError', 'LoadParseError'];

export const options = {
  scenarios: {
    steady: { executor: 'constant-arrival-rate', rate: 10, timeUnit: '1s', duration: '10m', preAllocatedVUs: 20, maxVUs: 60, tags: { phase: 'steady' } },
    burst: { executor: 'constant-arrival-rate', rate: 30, timeUnit: '1s', duration: '2m', startTime: '10m', preAllocatedVUs: 40, maxVUs: 120, tags: { phase: 'burst' } },
  },
  summaryTrendStats: ['avg', 'p(50)', 'p(95)', 'p(99)', 'max'],
};

export default function () {
  const t = TYPES[Math.floor(Math.random() * TYPES.length)];
  const body = JSON.stringify({
    event_id: uuidv4(),
    occurred_at: new Date().toISOString(),
    exception_type: t,
    message: `${t} during load run`,
    stack_trace: `${t}: during load run\n    at handler (/app/server.js:3:9)\n    at Server.<anonymous> (/app/server.js:2:1)`,
    request_id: uuidv4(),
    route: '/load',
    tags: { run: 'issload-1207' },
  });
  const r = http.post(URL, body, { headers: { Authorization: `Bearer ${TOKEN}`, 'Content-Type': 'application/json' }, timeout: '15s' });
  if (r.status === 202 || r.status === 200) {
    let d = false;
    try { d = r.json('duplicate') === true; } catch (e) {}
    if (d) dup.add(1); else accepted.add(1);
  } else if (r.status === 429) {
    limited.add(1);
  } else {
    other.add(1, { status: String(r.status) });
    if (Math.random() < 0.05) console.warn(`status ${r.status}: ${String(r.body).slice(0, 200)}`);
  }
}
