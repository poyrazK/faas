import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';
import { createAnalytics } from '../dist/index.js';

let page;

// A page: storage, cookies, history and a fetch that records each batch.
function openPage({ storage = new Map(), blockStorage = false, statuses = [] } = {}) {
  const target = new EventTarget();
  const doc = new EventTarget();
  const cookies = new Map();
  Object.defineProperty(doc, 'cookie', {
    configurable: true,
    get: () => [...cookies].map(([k, v]) => `${k}=${v}`).join('; '),
    set: (line) => { const [k, v] = line.split(';')[0].split('='); cookies.set(k, v); },
  });
  doc.visibilityState = 'visible';
  const batches = [];
  const warnings = [];
  const loc = { pathname: '/', protocol: 'https:' };
  const go = (_s, _t, url) => { loc.pathname = new URL(url, 'https://shop.example').pathname; };
  const set = (name, value) => Object.defineProperty(globalThis, name, { value, configurable: true, writable: true });
  set('window', globalThis);
  set('document', doc);
  set('location', loc);
  set('history', { pushState: go, replaceState: go });
  set('navigator', { onLine: true });
  set('addEventListener', target.addEventListener.bind(target));
  set('localStorage', {
    getItem: (k) => { if (blockStorage) throw new Error('blocked'); return storage.get(k) ?? null; },
    setItem: (k, v) => { if (blockStorage) throw new Error('blocked'); storage.set(k, v); },
  });
  set('fetch', async (url, init) => {
    const next = statuses.shift() ?? 200;
    batches.push({ url, init, body: JSON.parse(init.body), status: next });
    if (next === 'fail') throw new TypeError('Failed to fetch');
    return new Response(JSON.stringify(next === 200 ? { dropped: { name_limit: 1 } } : { detail: 'no' }), { status: next });
  });
  console.warn = (m) => warnings.push(m);
  console.error = (m) => warnings.push(m);
  return { target, doc, storage, cookies, batches, warnings, events: () => batches.filter((b) => b.status === 200).flatMap((b) => b.body.events) };
}

const open = (options = {}) => createAnalytics({ key: 'gik_p_test', debug: true, ...options });

beforeEach(() => { page = openPage(); });

test('events carry one anonymous visitor across page loads', async () => {
  const a = open();
  a.track('landing_viewed', { page: 'home', visits: 2, paid: false }, 500);
  await a.flush();
  const b = open();
  b.track('pricing_viewed');
  await b.flush();
  const [first, second] = page.events();
  assert.match(first.subject, /^anon_[0-9a-f]{32}$/);
  assert.equal(second.subject, first.subject);
  assert.deepEqual(first.properties, { page: 'home', visits: '2', paid: 'false' });
  assert.equal(first.value, 500);
  assert.equal('customer_ref' in first, false);
  const { url, init } = page.batches[0];
  assert.equal(url, 'https://api.gregale.dev/v1/events');
  assert.equal(init.headers.Authorization, 'Bearer gik_p_test');
  assert.equal(init.keepalive, true);
});

test('identify links the anonymous visitor once and later events are the user\'s', async () => {
  const a = open();
  a.track('landing_viewed');
  a.identify('user_17', { plan: 'pro' });
  a.identify('user_17', { plan: 'pro' });
  a.setCustomer('acct_42');
  a.track('order_completed');
  a.set({ plan: 'free', trial: null });
  await a.flush();
  const { events, identities, profiles } = page.batches[0].body;
  assert.deepEqual(identities, [{ anonymous_id: events[0].subject, subject: 'user_17', properties: { plan: 'pro' } }]);
  assert.equal(events[1].subject, 'user_17');
  assert.equal(events[1].customer_ref, 'acct_42');
  assert.deepEqual(profiles, [{ subject: 'user_17', properties: { plan: 'free' }, unset: ['trial'] }]);
});

test('sign-out, or another user signing in, starts a new anonymous visitor', async () => {
  const a = open();
  a.track('one');
  a.identify('user_1');
  a.identify('user_2');
  a.reset();
  a.track('two');
  a.identify('user_2');
  await a.flush();
  const { events, identities } = page.batches[0].body;
  assert.equal(identities.length, 3);
  assert.equal(new Set(identities.map((i) => i.anonymous_id)).size, 3);
  assert.equal(events[1].subject, identities[2].anonymous_id);
});

test('blocked storage falls back to a cookie, and memory stores nothing', async () => {
  page = openPage({ blockStorage: true });
  open().track('one');
  const b = open();
  b.track('two');
  await b.flush();
  assert.equal(page.cookies.size, 1);
  assert.match(page.events()[0].subject, /^anon_/);
  assert.match(decodeURIComponent(page.cookies.get('gregale_analytics')), new RegExp(page.events()[0].subject));

  page = openPage();
  const m = open({ persistence: 'memory' });
  m.track('one');
  await m.flush();
  assert.equal(page.storage.size + page.cookies.size, 0);
  assert.equal(page.events().length, 1);
});

test('what the API would refuse is left out and explained, never thrown', async () => {
  const a = open();
  a.track('Bad Name');
  a.track('half', {}, 1.5);
  a.identify('has space');
  a.identify(undefined);
  a.identify(null);
  a.set({ plan: 'pro' });
  a.track('ok', { BadKey: 'x', long: 'é'.repeat(200), good: 'y', gone: undefined, bad: '\ud800' });
  a.track('many', Object.fromEntries(Array.from({ length: 12 }, (_, i) => [`k${i}`, i])));
  a.track(undefined);
  a.set(null);
  await a.flush();
  const [ok, many, ...rest] = page.events();
  assert.deepEqual(ok.properties, { good: 'y', bad: '\ufffd' });
  assert.equal(Object.keys(many.properties).length, 10);
  assert.equal(rest.length, 0);
  assert.equal('identities' in page.batches[0].body, false);
  assert.ok(page.warnings.some((w) => w.includes('send it once from your server first')));
});

test('batches hold at most 100 events and 60 kB', async () => {
  const a = open();
  for (let i = 0; i < 250; i++) a.track('small');
  for (let i = 0; i < 60; i++) a.track('big', Object.fromEntries(Array.from({ length: 8 }, (_, k) => [`k${k}`, 'x'.repeat(250)])));
  await a.flush();
  assert.equal(page.events().length, 310);
  for (const { init, body } of page.batches) {
    assert.ok(body.events.length <= 100);
    assert.ok(init.body.length <= 64 * 1024, `${init.body.length} bytes`);
  }
});

test('a busy answer is retried; a failed request is not, so nothing counts twice', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  page = openPage({ statuses: [503, 429, 200, 'fail', 200] });
  const a = open();
  a.track('one');
  await a.flush();
  assert.equal(page.events().length, 0);
  for (const ms of [1000, 5000]) {
    t.mock.timers.tick(ms);
    await a.flush();
  }
  assert.deepEqual(page.events().map((e) => e.name), ['one']);
  a.track('lost');
  await a.flush();
  a.track('two');
  await a.flush();
  assert.deepEqual(page.events().map((e) => e.name), ['one', 'two']);
});

test('leaving the page sends what is waiting; offline it waits', async () => {
  const a = open();
  navigator.onLine = false;
  a.track('one');
  await a.flush();
  page.target.dispatchEvent(new Event('pagehide'));
  assert.equal(page.batches.length, 0);
  navigator.onLine = true;
  page.target.dispatchEvent(new Event('pagehide'));
  a.track('two');
  page.doc.visibilityState = 'hidden';
  page.doc.dispatchEvent(new Event('visibilitychange'));
  assert.deepEqual(page.batches.flatMap((b) => b.body.events.map((e) => e.name)), ['one', 'two']);
});

test('pageviews follow client-side navigation and leave out the query', async () => {
  const a = open({ pageviews: true });
  history.pushState({}, '', '/pricing?token=secret#x');
  history.replaceState({}, '', '/pricing?other=1');
  location.pathname = '/';
  page.target.dispatchEvent(new Event('popstate'));
  await a.flush();
  assert.deepEqual(page.events().map((e) => [e.name, e.properties.path]), [['page_viewed', '/'], ['page_viewed', '/pricing'], ['page_viewed', '/']]);
});

test('a server key is refused and a server render does nothing', async () => {
  const a = open({ key: 'gik_s_secret' });
  a.track('one');
  await a.flush();
  assert.equal(page.batches.length, 0);
  assert.ok(page.warnings[0].includes('browser ingest key'));
  delete globalThis.window;
  const s = open();
  s.track('one');
  s.identify('u');
  await s.flush();
  assert.equal(page.batches.length, 0);
});
