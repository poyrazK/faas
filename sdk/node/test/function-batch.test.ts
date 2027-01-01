import test from 'node:test';
import assert from 'node:assert/strict';
import { setTimeout as sleep } from 'node:timers/promises';

import { batched } from '../src/functions-runtime.js';
import {
  currentGregaleCustomer, currentGregaleRelease, gregaleRequestTimeRemainingMs, withGregaleRequestContext,
} from '../src/release-context.js';

const all = <T>(work: Promise<T>[]) => Promise.allSettled(work).then((r) => r.map((x) => (x.status === 'fulfilled' ? x.value : `failed: ${(x.reason as Error).message}`)));

test('batched groups concurrent requests up to maxSize', async () => {
  const sizes: number[] = [];
  const handler = batched<number, string, number>(async (events, batch) => {
    sizes.push(events.length);
    assert.deepEqual(batch.contexts, events.map((e) => `ctx-${e}`));
    return events.map((e) => e * 10);
  }, { maxSize: 4, waitMs: 30 });
  assert.deepEqual(await Promise.all([0, 1, 2, 3, 4, 5].map((i) => handler(i, `ctx-${i}`))), [0, 10, 20, 30, 40, 50]);
  assert.deepEqual(sizes, [4, 2]);
});

test('an Error result fails its request only', async () => {
  const handler = batched<number, undefined, number>((events) => events.map((e) => (e === 1 ? new Error('bad item') : e)), { maxSize: 3 });
  assert.deepEqual(await all([0, 1, 2].map((i) => handler(i, undefined))), [0, 'failed: bad item', 2]);
});

test('a throw or a wrong answer fails the batch', async () => {
  const thrown = batched(async () => { throw new Error('down'); }, { maxSize: 2 });
  assert.deepEqual(await all([thrown(1, {}), thrown(2, {})]), ['failed: down', 'failed: down']);
  const short = batched(() => [1], { maxSize: 2 });
  assert.deepEqual(await all([short(1, {}), short(2, {})]), Array(2).fill('failed: a batched handler returns one result per event: got 1 results for 2 events'));
});

test('cancelled requests leave the batch', async () => {
  const seen: string[][] = [];
  let aborted = false;
  const handler = batched<string, { signal: AbortSignal }, string>(async (events, batch) => {
    seen.push(events);
    if (events.includes('x')) await sleep(5_000, undefined, { signal: batch.signal }).catch(() => { aborted = true; });
    else await sleep(30);
    return events;
  }, { maxSize: 2, waitMs: 20 });
  const call = (event: string) => {
    const c = new AbortController();
    return { done: handler(event, { signal: c.signal }).catch((e: Error) => `failed: ${e.message}`), cancel: () => c.abort(new Error('gone')) };
  };
  const waiting = call('a');
  waiting.cancel();
  assert.equal(await waiting.done, 'failed: gone');
  assert.equal(await call('b').done, 'b');
  assert.deepEqual(seen, [['b']]);

  const gone = call('a');
  const kept = call('b');
  gone.cancel();
  assert.equal(await gone.done, 'failed: gone');
  assert.equal(await kept.done, 'b');

  const both = [call('x'), call('y')];
  both.forEach((c) => c.cancel());
  await Promise.all(both.map((c) => c.done));
  assert.equal(aborted, true);
});

test('a worker of one request does not wait', async (t) => {
  const warn = t.mock.method(console, 'warn', () => undefined);
  process.env.FAAS_PERSISTENT_WORKER = '1';
  t.after(() => { delete process.env.FAAS_PERSISTENT_WORKER; });
  const handler = batched<string, undefined, string>((events) => events, { maxSize: 8, waitMs: 30_000 });
  assert.equal(await handler('only', undefined), 'only');
  assert.match(String(warn.mock.calls[0]?.arguments[0]), /set its concurrency to 8 or more/);
});

test('batched refuses bad options', () => {
  for (const bad of [{ maxSize: 0 }, { maxSize: 2.5 }, { maxSize: 2, waitMs: -1 }, { maxSize: 2, waitMs: 60_001 }]) {
    assert.throws(() => batched(() => [], bad), RangeError);
  }
});

test('a batch runs in the live request with the most time, and names only a shared customer', async () => {
  const acme = '11111111-1111-4111-8111-111111111111';
  const other = '22222222-2222-4222-8222-222222222222';
  const seen: { left: number | undefined; customer: string | undefined; release: string | undefined }[] = [];
  const handler = batched<string, { signal?: AbortSignal }, string>((events) => {
    seen.push({ left: gregaleRequestTimeRemainingMs(), customer: currentGregaleCustomer(), release: currentGregaleRelease() });
    return events;
  }, { maxSize: 3, waitMs: 20 });
  const call = (ms: number, customer: string, signal?: AbortSignal) => withGregaleRequestContext({
    'X-Faas-Deadline-Ms': String(ms), 'X-Faas-Platform-Tenant-Id': customer, 'X-Gregale-Release': 'r1',
  }, () => handler(customer, { signal }));

  const gone = new AbortController();
  const cancelled = call(90_000, other, gone.signal).catch(() => 'cancelled');
  gone.abort(new Error('gone'));
  await Promise.all([cancelled, call(1_000, acme), call(60_000, acme)]);
  await Promise.all([call(1_000, acme), call(60_000, other)]);
  assert.equal(seen.length, 2);
  for (const { left, release } of seen) {
    assert.ok(left! > 50_000 && left! <= 60_000, `time left ${left}`);
    assert.equal(release, 'r1');
  }
  assert.deepEqual(seen.map((s) => s.customer), [acme, undefined]);
});
