import test from 'node:test';
import assert from 'node:assert/strict';

import { createHttpTransport } from '../src/http-transport.js';
import { eventPublicationTransport } from '../src/event-publication.js';
import { createGregaleFetch, currentGregaleAsyncHop, GREGALE_ASYNC_HOP_HEADER, withGregaleRequestContext } from '../src/index.js';

function recordingTransport() {
  const seen: Array<string | null> = [];
  const transport = createHttpTransport({
    fetch: async (_input, init) => {
      seen.push(new Headers(init?.headers).get(GREGALE_ASYNC_HOP_HEADER));
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    },
  });
  return { seen, transport };
}

test('API mutations made while handling a delivery forward its async hop', async () => {
  const { seen, transport } = recordingTransport();
  await withGregaleRequestContext({ [GREGALE_ASYNC_HOP_HEADER]: '3' }, async () => {
    assert.equal(currentGregaleAsyncHop(), '3');
    await transport('https://api.gregale.test/v1/apps/a/invocations', { method: 'POST', body: '{}' });
    await transport('https://api.gregale.test/v1/apps/a/events', { method: 'POST', headers: { [GREGALE_ASYNC_HOP_HEADER]: '9' }, body: '{}' });
    await transport('https://api.gregale.test/v1/apps/a', { method: 'GET' });
  });
  await transport('https://api.gregale.test/v1/apps/a/invocations', { method: 'POST', body: '{}' });
  // Forwarded, explicit wins, reads carry nothing, outside a delivery nothing.
  assert.deepEqual(seen, ['3', '9', null, null]);
});

test('an invalid inbound hop is not forwarded and concurrent handlers stay isolated', async () => {
  const { seen, transport } = recordingTransport();
  for (const bad of ['0', '-1', 'abc', '1.5', '12345678901']) {
    await withGregaleRequestContext({ [GREGALE_ASYNC_HOP_HEADER]: bad }, async () => {
      assert.equal(currentGregaleAsyncHop(), undefined, bad);
      await transport('https://api.gregale.test/v1/x', { method: 'POST', body: '{}' });
    });
  }
  assert.deepEqual(seen, [null, null, null, null, null]);

  const hops = await Promise.all(['1', '2', '16'].map(hop => withGregaleRequestContext({ [GREGALE_ASYNC_HOP_HEADER]: hop }, async () => {
    await new Promise(resolve => setTimeout(resolve, 5));
    return currentGregaleAsyncHop();
  })));
  assert.deepEqual(hops, ['1', '2', '16']);
});

test('managed service calls forward the hop; external calls do not', async () => {
  const seen: Array<[string, string | null]> = [];
  const fetchImpl = createGregaleFetch(async (input, init) => {
    const url = input instanceof Request ? input.url : String(input);
    seen.push([new URL(url).hostname, new Headers(init?.headers).get(GREGALE_ASYNC_HOP_HEADER)]);
    return new Response(null, { status: 202 });
  });
  await withGregaleRequestContext({ [GREGALE_ASYNC_HOP_HEADER]: '7' }, async () => {
    await fetchImpl('http://mailer.internal:10081/', { method: 'POST', headers: { 'X-Gregale-Invoke': 'async' }, body: '{}' });
    await fetchImpl('https://payments.example.test/', { method: 'POST', body: '{}' });
  });
  assert.deepEqual(seen, [['mailer.internal', '7'], ['payments.example.test', null]]);
});

test('a typed event publication made while handling a delivery forwards its hop', async () => {
  const seen: Array<string | null> = [];
  const fetcher = (async (_input: RequestInfo | URL, init?: RequestInit) => {
    seen.push(new Headers(init?.headers).get(GREGALE_ASYNC_HOP_HEADER));
    return new Response('{}', { status: 202 });
  }) as typeof fetch;
  const scope = { base_url: 'https://api.gregale.test' } as Parameters<typeof eventPublicationTransport>[0];
  const send = eventPublicationTransport(scope, 'tok', fetcher, true);
  await withGregaleRequestContext({ [GREGALE_ASYNC_HOP_HEADER]: '4' }, () => send('app', '{}', false, { timeoutMs: 5000 }));
  await send('app', '{}', false, { timeoutMs: 5000 });
  // Outbox recovery publishes rows other requests staged: never the recovering request's hop.
  const recovery = eventPublicationTransport(scope, 'tok', fetcher);
  await withGregaleRequestContext({ [GREGALE_ASYNC_HOP_HEADER]: '16' }, () => recovery('app', '{}', false, { timeoutMs: 5000 }));
  assert.deepEqual(seen, ['4', null, null]);
});
