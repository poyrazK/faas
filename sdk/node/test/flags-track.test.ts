import test from 'node:test';
import assert from 'node:assert/strict';
import { GregaleFlags, GREGALE_FLAG_CONTEXT_HEADER, type FlagsBundle } from '../src/flags.js';

// ADR 20261115163113 §2: track() records conversion events for the request's
// verified customer and sends them in batches to /v1/runtime/flags/events.
const tenant = '00000000-0000-4000-8000-000000000001';
const bundle: FlagsBundle = { environment_id: 'env', version: 1, flags: [], groups: {} } as unknown as FlagsBundle;

type Sent = { url: string; body?: { events: Array<Record<string, unknown>> }; capabilities: string };

function client(sent: Sent[], status = 200, accepted?: number): GregaleFlags {
  return new GregaleFlags({
    apiURL: 'https://api.example.com', identityEndpoint: 'http://127.0.0.1/token', now: () => Date.UTC(2026, 10, 15, 12),
    fetch: async (input, init) => {
      const url = String(input);
      if (url.includes('127.0.0.1')) return new Response(JSON.stringify({ access_token: 'token' }));
      if (url.endsWith('/v1/runtime/flags')) return new Response(JSON.stringify(bundle));
      const body = JSON.parse(String(init?.body)) as Sent['body'];
      sent.push({ url, body, capabilities: new Headers(init?.headers).get('X-Faas-Flags-Capabilities') ?? '' });
      return new Response(JSON.stringify({ accepted: accepted ?? body?.events.length ?? 0 }), { status });
    },
  });
}

test('track sends the verified customer, name, value and time', async () => {
  const sent: Sent[] = [];
  const flags = client(sent);
  await flags.start();
  flags.close();
  const ok = await flags.runRequest({ [GREGALE_FLAG_CONTEXT_HEADER]: tenant }, () => [
    flags.track('order_completed', { value: 1200 }),
    flags.track('signup'),
  ]);
  assert.deepEqual(ok, [true, true]);
  await flags.flush();
  assert.equal(sent.length, 1);
  assert.equal(sent[0]!.url, 'https://api.example.com/v1/runtime/flags/events');
  assert.match(sent[0]!.capabilities, /track-v1/);
  assert.deepEqual(sent[0]!.body?.events, [
    { name: 'order_completed', customer_id: tenant, value: 1200, at: '2026-11-15T12:00:00.000Z' },
    { name: 'signup', customer_id: tenant, at: '2026-11-15T12:00:00.000Z' },
  ]);
  assert.equal(flags.droppedEvents(), 0);
});

// ADR 20261117084505 §1: events carry properties, the request's subject and
// every flag decision the request made before track().
test('track sends properties, the subject and the request flag decisions', async () => {
  const sent: Sent[] = [];
  const flags = client(sent);
  await flags.start();
  flags.close();
  await flags.runRequest({ [GREGALE_FLAG_CONTEXT_HEADER]: tenant }, () => flags.withSubject('user-1', () => {
    flags.boolean('new-checkout', false);
    flags.variant('pricing', 'control');
    assert.equal(flags.track('order_completed', { properties: { plan: 'pro' } }), true);
    assert.equal(flags.track('signup', { subject: 'user-2' }), true);
  }));
  await flags.flush();
  assert.match(sent[0]!.capabilities, /track-v2/);
  assert.deepEqual(sent[0]!.body?.events, [
    { name: 'order_completed', customer_id: tenant, at: '2026-11-15T12:00:00.000Z', subject: 'user-1', properties: { plan: 'pro' }, flags: { 'new-checkout': 'false', pricing: 'control' } },
    { name: 'signup', customer_id: tenant, at: '2026-11-15T12:00:00.000Z', subject: 'user-2', flags: { 'new-checkout': 'false', pricing: 'control' } },
  ]);
  const invalid = await flags.runRequest({ [GREGALE_FLAG_CONTEXT_HEADER]: tenant }, () => [
    flags.track('signup', { properties: { 'Bad Key': 'x' } }),
    flags.track('signup', { properties: Object.fromEntries(Array.from({ length: 11 }, (_, i) => [`k${i}`, 'v'])) }),
    flags.track('signup', { properties: { plan: 'x'.repeat(257) } }),
  ]);
  assert.deepEqual(invalid, [false, false, false]);
});

test('track drops events without a verified customer or with invalid input', async () => {
  const sent: Sent[] = [];
  const flags = client(sent);
  assert.equal(flags.track('signup'), false, 'outside runRequest');
  const results = await flags.runRequest({}, () => flags.track('signup'));
  assert.equal(results, false, 'no verified customer');
  const invalid = await flags.runRequest({ [GREGALE_FLAG_CONTEXT_HEADER]: tenant }, () => [
    flags.track('Bad Name'), flags.track('signup', { value: 1.5 }), flags.track('signup', { value: 2e12 }),
  ]);
  assert.deepEqual(invalid, [false, false, false]);
  await flags.flush();
  assert.equal(sent.length, 0);
  assert.equal(flags.droppedEvents(), 5);
});

test('flush sends at most 100 events per call and counts refused events', async () => {
  const sent: Sent[] = [];
  const flags = client(sent, 200, 90);
  await flags.runRequest({ [GREGALE_FLAG_CONTEXT_HEADER]: tenant }, () => {
    for (let i = 0; i < 150; i++) flags.track('page_view');
  });
  await flags.flush();
  assert.deepEqual(sent.map(s => s.body?.events.length), [100, 50]);
  // The fake API accepts 90 per call: 10 of the first batch are refused, none of the second.
  assert.equal(flags.droppedEvents(), 10);
  const failing: Sent[] = [];
  const down = client(failing, 503);
  await down.runRequest({ [GREGALE_FLAG_CONTEXT_HEADER]: tenant }, () => { down.track('signup'); });
  await down.flush();
  assert.equal(down.droppedEvents(), 1);
});

test('flush reuses the identity token and gives its fetch room on a cold instance', async () => {
  // guest-init may take up to 4 s to get the first token from the host; the
  // identity fetch has 5 s of its own, so a 2.5 s token still sends the batch.
  let now = Date.UTC(2026, 10, 15, 12);
  let identityCalls = 0;
  const statuses = [200, 401, 200];
  const flags = new GregaleFlags({
    apiURL: 'https://api.example.com', identityEndpoint: 'http://127.0.0.1/token', now: () => now,
    fetch: async (input, init) => {
      const url = String(input);
      if (url.includes('127.0.0.1')) {
        identityCalls += 1;
        if (identityCalls === 1) await new Promise((resolve) => setTimeout(resolve, 2_500));
        return new Response(JSON.stringify({ access_token: `token-${identityCalls}`, expires_in: 300 }));
      }
      if (url.endsWith('/v1/runtime/flags')) return new Response(JSON.stringify(bundle));
      const body = JSON.parse(String(init?.body)) as Sent['body'];
      return new Response(JSON.stringify({ accepted: body?.events.length ?? 0 }), { status: statuses.shift() ?? 200 });
    },
  });
  await flags.start();
  flags.close();
  const sendOne = async () => {
    await flags.runRequest({ [GREGALE_FLAG_CONTEXT_HEADER]: tenant }, () => flags.track('signup'));
    await flags.flush();
  };
  await sendOne(); // start() fetched the slow token; reused here
  assert.equal(identityCalls, 1);
  await sendOne(); // cached token refused with 401, so it is forgotten
  assert.equal(identityCalls, 1);
  await sendOne(); // fresh token after the 401
  assert.equal(identityCalls, 2);
  now += 239_000;
  await sendOne(); // still before expires_in - 60 s
  assert.equal(identityCalls, 2);
  now += 2_000;
  await sendOne();
  assert.equal(identityCalls, 3);
  assert.equal(flags.droppedEvents(), 1);
});

// ADR-20261220100138 §1: identify() queues identities and flush() sends them
// without events; invalid identifiers are refused and counted.
test('identify sends identities and refuses invalid identifiers', async () => {
  const sent: Sent[] = [];
  const flags = client(sent);
  await flags.start();
  flags.close();
  assert.equal(flags.identify('anon-1', 'user-1'), true);
  assert.equal(flags.identify('bad id', 'user-1'), false);
  assert.equal(flags.identify('anon-2', ''), false);
  await flags.flush();
  assert.equal(sent.length, 1);
  assert.match(sent[0]!.capabilities, /identify-v1/);
  assert.deepEqual(sent[0]!.body, { events: [], identities: [{ anonymous_id: 'anon-1', subject: 'user-1' }] });
  assert.equal(flags.droppedEvents(), 2);
});

// ADR-20261220100138 §4: setProfile() queues profile changes and flush() sends
// them without events; invalid changes are refused and counted.
test('setProfile sends profile changes and refuses invalid ones', async () => {
  const sent: Sent[] = [];
  const flags = client(sent);
  await flags.start();
  flags.close();
  assert.equal(flags.setProfile('user-1', { plan: 'pro' }, ['company']), true);
  assert.equal(flags.setProfile('bad id', { plan: 'pro' }), false);
  assert.equal(flags.setProfile('user-1'), false);
  assert.equal(flags.setProfile('user-1', { 'Bad Key': 'x' }), false);
  assert.equal(flags.setProfile('user-1', {}, ['Bad Key']), false);
  await flags.flush();
  assert.equal(sent.length, 1);
  assert.match(sent[0]!.capabilities, /profile-v1/);
  assert.deepEqual(sent[0]!.body, { events: [], profiles: [{ subject: 'user-1', properties: { plan: 'pro' }, unset: ['company'] }] });
  assert.equal(flags.droppedEvents(), 4);
});
