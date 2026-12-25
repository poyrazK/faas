import test from 'node:test';
import assert from 'node:assert/strict';

import { mapBackoff } from '../src/function-map.js';
import { createFunctions, FunctionCallError, type FunctionClient, type MapResult } from '../src/functions-runtime.js';

mapBackoff.ms = 10;

interface PlatformOptions {
  backlog?: number;
  fail?: number[];
  tooBig?: number;
  newestFirst?: boolean;
  refuseSends?: Response[];
  dropReads?: number;
}

/** The map routes of api.svc.gregale, with a small callee behind them. */
function platform(options: PlatformOptions = {}) {
  const values = new Map<string, number>();
  const running = new Set<string>();
  const requests: { url: URL; headers: Headers }[] = [];
  let drops = options.dropReads ?? 0;
  const map = (inputs: number[]): Response => {
    assert.ok(inputs.length <= 100);
    const ids: string[] = [];
    for (const value of inputs) {
      if (options.backlog !== undefined && running.size >= options.backlog) {
        return Response.json({ invocation_ids: ids, refused: { status: 429, code: 'plan_async_backlog' } }, { status: 202 });
      }
      if (value === options.tooBig) {
        return Response.json({ invocation_ids: ids, refused: { status: 413, code: 'plan_source_bytes' } }, { status: 202 });
      }
      const id = `inv-${values.size + 1}`;
      values.set(id, value);
      running.add(id);
      ids.push(id);
    }
    return Response.json({ invocation_ids: ids }, { status: 202 });
  };
  const results = (ids: string[]): Response => {
    assert.ok(ids.length <= 1000);
    const missing = ids.filter((id) => !values.has(id));
    const done = (options.newestFirst ? [...ids].reverse() : ids).filter((id) => values.has(id)).slice(0, 7);
    return Response.json({
      missing,
      results: done.map((id) => {
        running.delete(id);
        const value = values.get(id) as number;
        return options.fail?.includes(value)
          ? { id, state: 'failed', done: true, attempts: 3, error: 'boom' }
          : { id, state: 'completed', done: true, attempts: 1, result: value * 2 };
      }),
    });
  };
  const fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input));
    requests.push({ url, headers: new Headers(init?.headers) });
    const body = JSON.parse(String(init?.body)) as { inputs: number[]; invocation_ids: string[] };
    if (url.pathname === '/v1/invocations/results') {
      if (drops-- > 0) throw new TypeError('fetch failed');
      return results(body.invocation_ids);
    }
    assert.equal(url.pathname, '/v1/function-maps/resize');
    return options.refuseSends?.shift() ?? map(body.inputs);
  }) as typeof globalThis.fetch;
  type Fns = { resize: { input: number; output: number } };
  const fns = createFunctions<Fns>({ functions: { resize: 'shop-resize' }, env: {}, fetch });
  return { resize: fns.resize as FunctionClient<{ input: number; output: number }>, requests, values };
}

const range = (n: number): number[] => Array.from({ length: n }, (_, i) => i);

async function all<T>(items: AsyncIterable<T>): Promise<T[]> {
  const out: T[] = [];
  for await (const item of items) out.push(item);
  return out;
}

const valuesOf = (results: MapResult<number>[]): (number | null)[] => results.map((r) => (r.ok ? r.value : null));

test('map yields every result in input order', async () => {
  const p = platform({ newestFirst: true });
  assert.deepEqual(valuesOf(await all(p.resize.map(range(250), { path: 'small' }))), range(250).map((i) => i * 2));
  assert.equal(p.requests[0]?.url.searchParams.get('path'), '/small');
  assert.equal(p.requests[0]?.headers.get('x-gregale-function-call'), '1');
});

test('unordered map yields as results finish, from an async iterable', async () => {
  async function* inputs() { yield* range(100); }
  const results = await all(platform({ newestFirst: true }).resize.map(inputs(), { ordered: false }));
  assert.equal(results[0]?.index, 99);
  assert.equal(results.length, 100);
});

test('a failed input is an error beside the results', async () => {
  const results = await all(platform({ fail: [3], tooBig: 1 }).resize.map(range(6)));
  assert.deepEqual(valuesOf(results), [0, null, 4, null, 8, 10]);
  const [, big, , failed] = results;
  assert.ok(big && !big.ok && big.invocationId === null && big.error.status === 413);
  assert.ok(failed && !failed.ok && failed.error instanceof FunctionCallError && failed.error.code === 'function_invocation_failed');
});

test('a full backlog waits for results and loses no input', async () => {
  const p = platform({ backlog: 30 });
  assert.deepEqual(valuesOf(await all(p.resize.map(range(200)))), range(200).map((i) => i * 2));
  assert.equal(p.values.size, 200);
});

test('a rate-limited send is retried; a refused or unavailable one raises', async () => {
  const limited = Response.json({ code: 'function_send_rate_limited' }, { status: 429, headers: { 'retry-after': '1' } });
  assert.equal((await all(platform({ refuseSends: [limited] }).resize.map(range(3)))).length, 3);
  const gated = Response.json({ code: 'plan_feature_gated' }, { status: 402 });
  await assert.rejects(all(platform({ refuseSends: [gated] }).resize.map(range(3))), { code: 'plan_feature_gated' });
  const down = range(9).map(() => Response.json({ code: 'capacity' }, { status: 503 }));
  await assert.rejects(all(platform({ refuseSends: down }).resize.map(range(3))), { status: 503 });
});

test('a sent map is collected later from its ids', async () => {
  const p = platform({ tooBig: 1, fail: [2] });
  const sent = await p.resize.sendMap(range(1500));
  assert.equal(sent.invocationIds[1], null);
  const saved = JSON.parse(JSON.stringify(sent.invocationIds)) as (string | null)[];
  for (const map of [sent, p.resize.attachMap(saved)]) {
    const results = await all(map.results());
    assert.deepEqual(results.map((r) => r.index), range(1500));
    assert.deepEqual(results.filter((r) => !r.ok).map((r) => r.index), [1, 2]);
  }
});

test('expired results, empty maps, dropped reads and aborts', async () => {
  const [gone] = await all(platform().resize.attachMap(['gone']).results());
  assert.ok(gone && !gone.ok && gone.error.code === 'function_invocation_missing');
  const empty = platform();
  assert.deepEqual(await all(empty.resize.map([])), []);
  assert.equal(empty.requests.length, 0);
  assert.deepEqual(valuesOf(await all(platform({ dropReads: 1 }).resize.map([1, 2]))), [2, 4]);
  mapBackoff.ms = 60_000;
  try {
    const signal = AbortSignal.timeout(20);
    await assert.rejects(all(platform({ backlog: 0 }).resize.map([1], { signal })), { name: 'TimeoutError' });
  } finally {
    mapBackoff.ms = 10;
  }
});
