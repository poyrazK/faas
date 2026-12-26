// src/function-batch.ts: one handler call for several requests
// (ADR-20261225210000).
//
//   import { batched } from '@gregale/sdk-node/functions/runtime';
//   export const config = { concurrency: 16 };
//   export const handler = batched(async (events) => {
//     const vectors = await model.embed(events.map((e) => e.body.text));
//     return vectors.map((vector) => ({ body: { vector } }));
//   }, { maxSize: 16, waitMs: 20 });
//
// The function's `concurrency` lets one worker take several requests at once;
// batched groups those that arrive together. Every request stays open until
// its batch answers, so nothing runs while the instance is parked.

import { captureRequestContext, runInSharedRequestContext, type CapturedRequestContext } from './release-context.js';

/** How long after its first request a batch waits by default, in ms. */
export const BATCH_DEFAULT_WAIT_MS = 10;
/** The longest a batch may wait for more requests, in ms. */
export const BATCH_MAX_WAIT_MS = 60_000;

export interface BatchOptions {
  /**
   * The most requests in one call. A worker holds at most the function's
   * `concurrency` requests, so set that to at least maxSize.
   */
  maxSize: number;
  /** How long after its first request a batch waits for more; 10 ms by default. */
  waitMs?: number;
}

/** What a batch handler gets besides the events. */
export interface BatchContext<C> {
  /** Each request's own context, in the events' order. */
  contexts: C[];
  /** Aborts once every request of the batch was cancelled. */
  signal: AbortSignal;
}

interface Waiting<E, C, R> {
  event: E;
  ctx: C;
  context: CapturedRequestContext;
  resolve: (result: R) => void;
  reject: (reason: unknown) => void;
  settled: boolean;
}

interface CancellableContext {
  signal?: AbortSignal;
}

/**
 * Turns a handler of many events into a function handler. `handle` gets the
 * events of one batch and returns one result per event, in the same order. A
 * result that is an Error fails that request only; a throw, or an answer of
 * another length, fails every request of the batch.
 */
export function batched<E = any, C = any, R = unknown>(
  handle: (events: E[], batch: BatchContext<C>) => Promise<(R | Error)[]> | (R | Error)[],
  options: BatchOptions,
): (event: E, ctx: C) => Promise<R> {
  const { maxSize, waitMs } = checked(options);
  const limit = Math.min(maxSize, workerConcurrency(maxSize));
  if (limit < maxSize) {
    console.warn(`gregale: batched maxSize is ${maxSize}, but a worker of this function takes ${limit} request${limit === 1 ? '' : 's'} at once; set its concurrency to ${maxSize} or more`);
  }
  let queue: Waiting<E, C, R>[] = [];
  let timer: ReturnType<typeof setTimeout> | undefined;
  const flush = () => {
    clearTimeout(timer);
    timer = undefined;
    const items = queue;
    queue = [];
    if (items.length > 0) void run(handle, items);
  };
  return (event, ctx) => new Promise<R>((resolve, reject) => {
    const signal = (ctx as CancellableContext | undefined)?.signal;
    if (signal?.aborted) {
      reject(signal.reason);
      return;
    }
    const item: Waiting<E, C, R> = { event, ctx, context: captureRequestContext(), resolve, reject, settled: false };
    queue.push(item);
    // A request cancelled while it waits leaves the batch.
    signal?.addEventListener('abort', () => {
      const at = queue.indexOf(item);
      if (at < 0) return;
      queue.splice(at, 1);
      if (queue.length === 0) flush();
      reject(signal.reason);
    }, { once: true });
    if (queue.length >= limit) flush();
    else timer ??= setTimeout(flush, waitMs);
  });
}

async function run<E, C, R>(handle: (events: E[], batch: BatchContext<C>) => Promise<(R | Error)[]> | (R | Error)[], items: Waiting<E, C, R>[]): Promise<void> {
  const controller = new AbortController();
  let live = items.length;
  for (const item of items) {
    const signal = (item.ctx as CancellableContext | undefined)?.signal;
    signal?.addEventListener('abort', () => {
      if (item.settled) return;
      live--;
      // The last request to go keeps its slot until the handler has stopped.
      if (live === 0) controller.abort(signal.reason);
      else fail(item, signal.reason);
    }, { once: true });
  }
  try {
    const results = await runInSharedRequestContext(items.map((i) => i.context), () =>
      handle(items.map((i) => i.event), { contexts: items.map((i) => i.ctx), signal: controller.signal }));
    if (!Array.isArray(results) || results.length !== items.length) {
      const got = Array.isArray(results) ? `${results.length} results` : typeof results;
      throw new TypeError(`a batched handler returns one result per event: got ${got} for ${items.length} events`);
    }
    items.forEach((item, i) => {
      const result = results[i] as R | Error;
      if (result instanceof Error) fail(item, result);
      else if (!item.settled) {
        item.settled = true;
        item.resolve(result);
      }
    });
  } catch (err) {
    for (const item of items) fail(item, err);
  }
}

function fail<E, C, R>(item: Waiting<E, C, R>, reason: unknown): void {
  if (item.settled) return;
  item.settled = true;
  item.reject(reason);
}

function checked(options: BatchOptions): Required<BatchOptions> {
  const { maxSize, waitMs = BATCH_DEFAULT_WAIT_MS } = options ?? {};
  if (!Number.isInteger(maxSize) || maxSize < 1) throw new RangeError('batched maxSize must be a whole number of at least 1');
  if (!(waitMs >= 0 && waitMs <= BATCH_MAX_WAIT_MS)) throw new RangeError(`batched waitMs must be from 0 to ${BATCH_MAX_WAIT_MS}`);
  return { maxSize, waitMs };
}

/** The requests this worker takes at once; outside a Gregale worker, no limit. */
function workerConcurrency(otherwise: number): number {
  const env = globalThis.process?.env ?? {};
  if (env.FAAS_PERSISTENT_WORKER !== '1') return otherwise;
  return Math.max(Number.parseInt(env.FAAS_FUNCTION_CONCURRENCY ?? '1', 10) || 1, 1);
}
