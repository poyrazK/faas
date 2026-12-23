import test from 'node:test';
import assert from 'node:assert/strict';

import {
  AI_CUSTOMER_HEADER,
  AIGatewayError,
  aiGatewayHeaders,
  createGregaleFetch,
  currentGregaleCustomer,
  isValidAICustomer,
  withAIGatewayHeaders,
  withGregaleRequestContext,
} from '../src/preview.js';

// ADR-20261212122309: AI gateway calls made while handling a verified
// customer's request name that customer; an explicit header wins, and no
// other destination ever receives it.

const TENANT = '3f2b6c1e-8d4a-4b2f-9c7e-1a2b3c4d5e6f';

function recorder() {
  const seen: Headers[] = [];
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    seen.push(new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined)));
    return new Response('{}');
  }) as typeof fetch;
  return { seen, fetchImpl };
}

test('isValidAICustomer accepts a tenant UUID or ref:EXTERNAL_REF', () => {
  assert.equal(isValidAICustomer(TENANT), true);
  assert.equal(isValidAICustomer('ref:acme'), true);
  assert.equal(isValidAICustomer('ref:' + 'x'.repeat(256)), true);
  for (const bad of ['acme', 'ref:', 'ref:' + 'x'.repeat(257), '00000000-0000-0000-0000-000000000000', 'ref:a\nb']) {
    assert.equal(isValidAICustomer(bad), false, bad);
  }
  assert.deepEqual(aiGatewayHeaders({ customer: 'ref:acme' }), { [AI_CUSTOMER_HEADER]: 'ref:acme' });
  assert.throws(() => aiGatewayHeaders({ customer: 'acme' }), AIGatewayError);
});

test('the request context carries only a verified tenant UUID', () => {
  assert.equal(currentGregaleCustomer(), undefined);
  withGregaleRequestContext({ 'X-Faas-Platform-Tenant-Id': TENANT.toUpperCase() }, () => {
    assert.equal(currentGregaleCustomer(), TENANT);
  });
  withGregaleRequestContext({ 'X-Faas-Platform-Tenant-Id': 'not-a-uuid' }, () => {
    assert.equal(currentGregaleCustomer(), undefined);
  });
});

test('withAIGatewayHeaders names the request customer unless the call names one', async () => {
  const { seen, fetchImpl } = recorder();
  const wrapped = withAIGatewayHeaders(fetchImpl);
  await wrapped('http://relay/i/int-1/v1/chat/completions');
  await withGregaleRequestContext({ 'X-Faas-Platform-Tenant-Id': TENANT }, async () => {
    await wrapped('http://relay/i/int-1/v1/chat/completions');
    await wrapped('http://relay/i/int-1/v1/chat/completions', { headers: { [AI_CUSTOMER_HEADER]: 'ref:other' } });
    await withAIGatewayHeaders(fetchImpl, { customer: 'ref:fixed' })('http://relay/i/int-1/v1/chat/completions');
  });
  assert.deepEqual(seen.map((h) => h.get(AI_CUSTOMER_HEADER)), [null, TENANT, 'ref:other', 'ref:fixed']);
});

test('createGregaleFetch adds the customer only to AI gateway calls', async () => {
  const previous = process.env.GREGALE_OUTBOUND_URL;
  process.env.GREGALE_OUTBOUND_URL = 'http://127.0.0.1:2774/';
  try {
    const { seen, fetchImpl } = recorder();
    const gregaleFetch = createGregaleFetch(fetchImpl);
    await withGregaleRequestContext({ 'X-Faas-Platform-Tenant-Id': TENANT }, async () => {
      await gregaleFetch('http://127.0.0.1:2774/i/int-1/v1/chat/completions', { method: 'POST' });
      await gregaleFetch('http://127.0.0.1:2774/r/route-1/v1/chat/completions');
      await gregaleFetch('http://127.0.0.1:2774/p/support-reply');
      await gregaleFetch('http://127.0.0.1:2774/p/x', { headers: { [AI_CUSTOMER_HEADER]: 'ref:acme' } });
      await gregaleFetch('http://127.0.0.1:2774/healthz');
      await gregaleFetch('https://api.openai.com/v1/chat/completions');
      await gregaleFetch('http://billing.svc.gregale/i/int-1');
    });
    await gregaleFetch('http://127.0.0.1:2774/i/int-1/v1/chat/completions');
    assert.deepEqual(seen.map((h) => h.get(AI_CUSTOMER_HEADER)), [TENANT, TENANT, TENANT, 'ref:acme', null, null, null, null]);
  } finally {
    if (previous === undefined) delete process.env.GREGALE_OUTBOUND_URL;
    else process.env.GREGALE_OUTBOUND_URL = previous;
  }
});
