import http from 'k6/http';
import { Counter } from 'k6/metrics';

const s500 = new Counter('st_500');
const s502 = new Counter('st_502');
const sOther = new Counter('st_other');

const BASE = 'https://issload-1208.gregale.app';
const PATHS = ['/fail500/orders', '/fail500/users', '/fail502/payments', '/fail502/search'];

export const options = {
  scenarios: {
    errors: { executor: 'constant-arrival-rate', rate: 50, timeUnit: '1s', duration: '10m', preAllocatedVUs: 60, maxVUs: 200 },
  },
  summaryTrendStats: ['avg', 'p(50)', 'p(95)', 'p(99)', 'max'],
};

export default function () {
  const p = PATHS[Math.floor(Math.random() * PATHS.length)];
  const r = http.get(BASE + p, { timeout: '15s', tags: { path: p } });
  if (r.status === 500) s500.add(1);
  else if (r.status === 502) s502.add(1);
  else {
    sOther.add(1, { status: String(r.status) });
    if (Math.random() < 0.05) console.warn(`status ${r.status} on ${p}: ${String(r.body).slice(0, 200)}`);
  }
}
