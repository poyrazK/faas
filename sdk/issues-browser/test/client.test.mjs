import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, test } from 'node:test';
import vm from 'node:vm';
import { initIssues } from '../dist/index.js';

const API = 'https://api.gregale.dev/v1/issue-events/browser';
let page;
let client;

// A page: its events, history, requests and an API that records each batch.
function openPage() {
  const target = new EventTarget();
  const doc = new EventTarget();
  doc.visibilityState = 'visible';
  doc.currentScript = null;
  const loc = new URL('https://shop.example/cart?token=secret#pay');
  const go = (_s, _t, url) => { loc.href = new URL(url, loc.href).href; };
  const state = { batches: [], warnings: [], statuses: [], answer: { accepted: 1, dropped: {} }, site: async () => new Response('', { status: 200 }) };
  class XHR extends EventTarget {
    status = 0;
    open() {}
    finish(event, status) { this.status = status; this.dispatchEvent(new Event(event)); }
  }
  const set = (name, value) => Object.defineProperty(globalThis, name, { value, configurable: true, writable: true });
  set('window', globalThis);
  set('document', doc);
  set('location', loc);
  set('history', { pushState: go, replaceState: go });
  set('navigator', { onLine: true });
  set('addEventListener', target.addEventListener.bind(target));
  set('removeEventListener', target.removeEventListener.bind(target));
  set('XMLHttpRequest', XHR);
  set('fetch', async (url, init) => {
    if (url !== API) return state.site(url, init);
    const status = state.statuses.shift() ?? 200;
    state.batches.push({ init, status, events: JSON.parse(init.body).events });
    if (status === 'fail') throw new TypeError('Failed to fetch');
    return new Response(JSON.stringify(status === 200 ? state.answer : { detail: 'no' }), { status });
  });
  console.warn = (m) => state.warnings.push(m);
  console.error = (m) => state.warnings.push(m);
  return Object.assign(state, {
    doc, set,
    raise: (type, fields) => target.dispatchEvent(Object.assign(new Event(type), fields)),
    events: () => state.batches.filter((b) => b.status === 200).flatMap((b) => b.events),
  });
}

const open = (options = {}) => (client = initIssues({ key: 'gib_test', debug: true, ...options }));

beforeEach(() => { page = openPage(); });
afterEach(() => { client?.stop(); client = undefined; });

test('an unhandled error is sent with its page path and no query string', async () => {
  const issues = open({ deploymentId: 'dep-1', userId: 'user_17', tags: { area: 'cart', n: 1 } });
  const error = new TypeError('x is undefined');
  page.raise('error', { error });
  await issues.flush();
  const [event] = page.events();
  assert.match(event.event_id, /^[0-9a-f-]{36}$/);
  assert.deepEqual(
    { type: event.exception_type, message: event.message, page: event.page, dep: event.deployment_id, user: event.user_id, tags: event.tags },
    { type: 'TypeError', message: 'x is undefined', page: '/cart', dep: 'dep-1', user: 'user_17', tags: { area: 'cart', n: '1' } },
  );
  assert.equal(event.stack_trace, error.stack);
  assert.equal(JSON.stringify(event).includes('secret'), false);
  const { init } = page.batches[0];
  assert.equal(init.headers.Authorization, 'Bearer gib_test');
  assert.equal(init.keepalive, true);
  assert.equal(init.credentials, 'omit');
});

test('rejected promises and thrown values are described without sending the value', async () => {
  const issues = open();
  page.raise('unhandledrejection', { reason: new RangeError('late') });
  page.raise('unhandledrejection', { reason: 'plain text' });
  page.raise('unhandledrejection', { reason: { password: 'hunter2' } });
  page.raise('unhandledrejection', { reason: undefined });
  await issues.flush();
  assert.deepEqual(page.events().map((e) => `${e.exception_type}: ${e.message}`),
    ['RangeError: late', 'Error: plain text', 'Error: Object was thrown, not an Error', 'Error: undefined']);
});

test('an error without an object uses its position, and a hidden one is dropped', async () => {
  const issues = open();
  page.raise('error', { error: null, message: 'SyntaxError: bad', filename: 'https://shop.example/app.js', lineno: 3, colno: 7 });
  page.raise('error', { error: null, message: 'Script error.', filename: '', lineno: 0, colno: 0 });
  await issues.flush();
  assert.deepEqual(page.events().map((e) => e.stack_trace), ['@https://shop.example/app.js:3:7']);
  assert.match(page.warnings.join('\n'), /crossorigin/);
});

test('one error object is sent once, and a repeating error five times', async () => {
  const issues = open();
  const error = new Error('caught, then thrown again');
  issues.captureError(error, { boundary: 'root' });
  page.raise('error', { error });
  const stack = 'Error: loop\n    at draw (https://shop.example/app.js:1:2)';
  for (let i = 0; i < 50; i++) issues.captureError(Object.assign(new Error('loop'), { stack }));
  await issues.flush();
  const messages = page.events().map((e) => e.message);
  assert.equal(messages.filter((m) => m === 'loop').length, 5);
  assert.equal(messages.length, 6);
  assert.deepEqual(page.events()[0].tags, { boundary: 'root' });
});

test('a page sends at most 100 errors, 10 in a batch', async () => {
  const issues = open();
  for (let i = 0; i < 150; i++) issues.captureError(new Error(`error ${i}`));
  await issues.flush();
  assert.equal(page.events().length, 100);
  assert.equal(page.batches.length, 10);
});

test('page changes and failed requests before an error are attached, as paths', async () => {
  page.site = async (url) => {
    if (url.includes('/down')) throw new TypeError('Failed to fetch');
    if (url.includes('/cancelled')) throw new DOMException('stop', 'AbortError');
    return new Response('', { status: url.includes('/missing') ? 404 : 200 });
  };
  const issues = open();
  history.pushState({}, '', '/checkout?coupon=secret');
  history.replaceState({}, '', '/checkout?step=2');
  await fetch('/api/ok');
  await fetch('/api/missing?email=secret', { method: 'post' });
  await fetch(new Request('https://other.example/down', { method: 'PUT' }).url, { method: 'PUT' }).catch(() => {});
  await fetch('/api/cancelled').catch(() => {});
  const xhr = new XMLHttpRequest();
  xhr.open('GET', '/api/first');
  xhr.finish('load', 200);
  xhr.open('GET', '/api/second?q=secret');
  xhr.finish('load', 500);
  xhr.open('DELETE', '/api/third');
  xhr.finish('error', 0);
  await new Promise(setImmediate);
  issues.captureError(new Error('boom'));
  await issues.flush();
  assert.deepEqual(page.events()[0].activity.map(({ occurred_at, ...a }) => a), [
    { kind: 'navigation', path: '/checkout' },
    { kind: 'request', path: '/api/missing', method: 'POST', status: 404 },
    { kind: 'request', path: '/down', method: 'PUT', status: 0 },
    { kind: 'request', path: '/api/second', method: 'GET', status: 500 },
    { kind: 'request', path: '/api/third', method: 'DELETE', status: 0 },
  ]);
  assert.equal(JSON.stringify(page.batches).includes('secret'), false);
});

test('activity keeps the newest 16 and can be turned off', async () => {
  let issues = open();
  for (let i = 0; i < 20; i++) history.pushState({}, '', `/p${i}`);
  issues.captureError(new Error('a'));
  await issues.flush();
  assert.deepEqual([page.events()[0].activity.length, page.events()[0].activity[0].path], [16, '/p4']);
  issues.stop();
  const { pushState } = history;
  issues = open({ activity: false });
  assert.equal(history.pushState, pushState);
  issues.captureError(new Error('b'));
  await issues.flush();
  assert.equal('activity' in page.events()[1], false);
});

test('the page still sees its own request results and errors', async () => {
  const answer = new Response('body', { status: 500 });
  const failure = new TypeError('Failed to fetch');
  page.site = async (url) => { if (url === '/fail') throw failure; return answer; };
  open();
  assert.equal(await fetch('/x'), answer);
  await assert.rejects(fetch('/fail'), (err) => err === failure);
});

test('a failed or refused batch is sent again with the same IDs, then given up', async () => {
  const { setTimeout: real } = globalThis;
  const waits = [];
  page.set('setTimeout', (run, ms) => { waits.push(ms); return real(run, 0); });
  try {
    page.statuses = ['fail', 429, 503, 200];
    const issues = open();
    issues.captureError(new Error('kept'));
    while (page.events().length === 0) await new Promise((done) => real(done, 1));
    assert.deepEqual(waits, [1000, 1000, 5000, 30_000]);
    assert.equal(new Set(page.batches.map((b) => b.events[0].event_id)).size, 1);

    page.statuses = ['fail', 'fail', 'fail', 'fail'];
    issues.captureError(new Error('lost'));
    while (!page.warnings.some((w) => /allowed origins/.test(w))) await new Promise((done) => real(done, 1));
    assert.equal(page.batches.length, 8);
  } finally {
    page.set('setTimeout', real);
  }
});

test('hiding the page sends what is waiting; an offline page keeps it', async () => {
  const issues = open();
  navigator.onLine = false;
  issues.captureError(new Error('offline'));
  page.raise('pagehide', {});
  assert.equal(page.batches.length, 0);
  navigator.onLine = true;
  page.doc.visibilityState = 'hidden';
  page.doc.dispatchEvent(new Event('visibilitychange'));
  assert.equal(page.batches.length, 1);
});

test('beforeSend can change or drop an error, and a mistake in it stays quiet', async () => {
  const issues = open({
    beforeSend: (event) => {
      if (event.message === 'drop') return null;
      if (event.message === 'bug') throw new Error('bug in beforeSend');
      return { ...event, message: 'cleaned' };
    },
  });
  for (const m of ['drop', 'bug', 'mail a@b.c']) issues.captureError(new Error(m));
  await issues.flush();
  assert.deepEqual(page.events().map((e) => e.message), ['cleaned']);
});

test('long text is cut on a character boundary, and a bad user ID is left off', async () => {
  const issues = open({ userId: 'x'.repeat(129) });
  issues.captureError(Object.assign(new Error('é'.repeat(5000)), { stack: 'ü'.repeat(40_000) }));
  await issues.flush();
  const [event] = page.events();
  assert.deepEqual([event.message.length, event.stack_trace.length, 'user_id' in event], [1024, 8192, false]);
  assert.match(page.warnings.join('\n'), /user ID left off/);
});

test('stop restores the page and ends reporting', async () => {
  const before = [history.pushState, history.replaceState, fetch, XMLHttpRequest.prototype.open];
  const issues = open();
  assert.notEqual(fetch, before[2]);
  issues.stop();
  assert.deepEqual([history.pushState, history.replaceState, fetch, XMLHttpRequest.prototype.open], before);
  page.raise('error', { error: new Error('after') });
  issues.captureError(new Error('after'));
  await issues.flush();
  assert.equal(page.batches.length, 0);
});

test('a second start returns the first client; a wrong key reports nothing', () => {
  assert.equal(open(), open());
  client.stop();
  const wrong = initIssues({ key: 'fp_live_secret' });
  wrong.captureError(new Error('x'));
  assert.match(page.warnings.join('\n'), /must be a browser key/);
  assert.equal(page.warnings.join('\n').includes('fp_live_secret'), false);
});

test('debug explains what the API dropped', async () => {
  page.answer = { accepted: 0, dropped: { invalid: 0, filtered: 1, limit: 2 } };
  const issues = open();
  issues.captureError(new Error('x'));
  await issues.flush();
  assert.equal(page.warnings.length, 2);
  assert.match(page.warnings.join('\n'), /1 dropped: not an error of this page[^]*2 dropped: over the app/);
});

test('the script tag starts from its data attributes', async () => {
  page.doc.currentScript = { dataset: { key: 'gib_tag', deployment: 'dep-9', activity: 'off' } };
  const { pushState } = history;
  vm.runInThisContext(readFileSync(new URL('../dist/script.js', import.meta.url), 'utf8'));
  client = window.gregaleIssues;
  delete window.gregaleIssues;
  assert.equal(history.pushState, pushState);
  page.raise('error', { error: new Error('from the tag') });
  await client.flush();
  assert.deepEqual([page.events()[0].deployment_id, page.batches[0].init.headers.Authorization], ['dep-9', 'Bearer gib_tag']);
});
