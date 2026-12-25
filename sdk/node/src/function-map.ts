// src/function-map.ts — a function's map(): one durable async invocation per
// input (ADR-20261225120000). MapRun sends inputs in batches, keeps at most
// WINDOW of them unfinished so one read covers them all, and waits when the
// callee's plan says it is full.

import type { FunctionCallError, FunctionInvocationStatus } from './functions-runtime.js';

/** One input's outcome in a map. */
export type MapResult<Out = unknown> =
  | { ok: true; index: number; invocationId: string; value: Out }
  | { ok: false; index: number; invocationId: string | null; error: FunctionCallError };

export interface FunctionMapOptions {
  /** Yield results in input order (the default) or as they finish. */
  ordered?: boolean;
  /** Request path on the callee; defaults to "/". */
  path?: string;
  /** Extra headers for every input's invocation. */
  headers?: Record<string, string>;
  /** Stops waiting; inputs already sent keep running. */
  signal?: AbortSignal;
}

/** A map whose inputs are all queued. */
export interface FunctionMap<Out = unknown> {
  /**
   * One id per input, in order; null for an input that was refused. Save them
   * to collect the results from a later request with attachMap(ids).
   */
  readonly invocationIds: readonly (string | null)[];
  /** Yield each input's result, waiting for the ones still running. */
  results(options?: { ordered?: boolean; signal?: AbortSignal }): AsyncGenerator<MapResult<Out>, void, undefined>;
}

/**
 * sendMap could not queue every input. invocationIds holds the ids of the ones
 * it did queue, which keep running: collect them with attachMap. cause is what
 * went wrong. Inputs past the end of invocationIds were not sent, except that a
 * request cut off by a network error may still have queued its batch.
 */
export class FunctionMapSendError extends Error {
  readonly invocationIds: readonly (string | null)[];
  constructor(name: string, invocationIds: readonly (string | null)[], cause: unknown) {
    super(`function ${name}: the map stopped after ${invocationIds.length} inputs: ${cause instanceof Error ? cause.message : String(cause)}`, { cause });
    this.name = 'FunctionMapSendError';
    this.invocationIds = invocationIds;
  }
}

type Problem = Record<string, unknown>;
export type MapErrorFactory = (status: number, problem: Problem | undefined, body: string) => FunctionCallError;

export interface MapTarget {
  function: string;
  platformURL: string;
  fetch: typeof globalThis.fetch;
  error: MapErrorFactory;
}

const BATCH_INPUTS = 100;
const BATCH_BYTES = 7 * 1024 * 1024;
const WINDOW = 1000;
const WAIT_SECONDS = 20;
const MAX_UNAVAILABLE = 5;
/** How long a batch that has inputs waits for a slow source's next one. */
const LINGER_MS = 20;
/** How long results are waited for while a slow source has no input ready. */
const SOURCE_WAIT_SECONDS = 1;
/** The longest pause before trying again; tests shorten it. */
export const mapBackoff = { ms: 5_000 };

interface Unsent { index: number; json: string }
type Source<T> = Iterator<T> | AsyncIterator<T>;

function sourceOf<T>(items: Iterable<T> | AsyncIterable<T>): Source<T> {
  return Symbol.asyncIterator in items ? items[Symbol.asyncIterator]() : items[Symbol.iterator]();
}

/** The promise's value, or undefined when ms pass first. */
async function within<T>(promise: Promise<T>, ms: number): Promise<T | undefined> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<undefined>((resolve) => { timer = setTimeout(resolve, ms, undefined); });
  try {
    return await Promise.race([promise, late]);
  } finally {
    clearTimeout(timer);
  }
}

const byteLength = (s: string): number => new TextEncoder().encode(s).length;

class MapRun<Out> {
  readonly ids: (string | null)[] = [];
  private readonly unsent: Unsent[] = [];
  private readonly running = new Map<string, number>();
  private ready: MapResult<Out>[] = [];
  private nextInput = 0;
  private attached = 0;
  private drained = false;
  /** An async source's next input, asked for but not here yet. */
  private pulling: Promise<IteratorResult<unknown>> | undefined;
  private retryAt = 0;
  private unavailable = 0;

  constructor(
    private readonly target: MapTarget,
    private readonly options: FunctionMapOptions,
    private readonly inputs: Source<unknown>,
    private readonly saved: readonly (string | null)[] = [],
  ) {}

  get waiting(): boolean { return this.running.size > 0; }
  get sending(): boolean { return !this.drained || this.unsent.length > 0; }
  get attaching(): boolean { return this.attached < this.saved.length; }

  takeReady(): MapResult<Out>[] {
    const ready = this.ready;
    this.ready = [];
    return ready;
  }

  async pause(): Promise<void> {
    const ms = this.retryAt - Date.now();
    if (ms <= 0) return;
    const signal = this.options.signal;
    signal?.throwIfAborted();
    await new Promise<void>((resolve, reject) => {
      const abort = (): void => { clearTimeout(timer); reject(signal?.reason as Error); };
      const timer = setTimeout(() => { signal?.removeEventListener('abort', abort); resolve(); }, ms);
      signal?.addEventListener('abort', abort, { once: true });
    });
  }

  /**
   * Send one batch, unless the map is drained, full or backing off. With
   * results to collect, a source that has no input ready is not waited for.
   */
  async send(window: number, collecting = true): Promise<void> {
    if (Date.now() < this.retryAt) return;
    const batch = await this.nextBatch(Math.min(BATCH_INPUTS, window - this.running.size), collecting && this.waiting);
    if (!batch.length) return;
    const url = `${this.target.platformURL}/v1/function-maps/${encodeURIComponent(this.target.function)}?path=${encodeURIComponent(this.path())}`;
    const res = await this.post(url, `{"inputs":[${batch.map((item) => item.json).join(',')}]}`);
    const text = await res.text();
    const body = parseObject(text);
    const accepted = res.ok && Array.isArray(body?.invocation_ids) ? (body.invocation_ids as string[]) : [];
    batch.slice(0, accepted.length).forEach((item, i) => {
      const id = accepted[i] as string;
      this.ids[item.index] = id;
      this.running.set(id, item.index);
    });
    const rest = batch.slice(accepted.length);
    if (!rest.length) {
      this.unavailable = 0;
      return;
    }
    const problem = res.ok ? (body?.refused as Problem | undefined) : body;
    const status = res.ok ? Number(problem?.status ?? 500) : res.status;
    const error = this.target.error(status, problem, text);
    if (status === 429 || status === 503) {
      this.backOff(error, res.headers.get('retry-after'), accepted.length > 0);
    } else if (status === 413 && (res.ok || rest.length === 1)) {
      // Only this input is too large; the ones after it were not tried.
      const { index } = rest.shift() as Unsent;
      this.ids[index] = null;
      this.ready.push({ ok: false, index, invocationId: null, error });
    } else {
      throw error;
    }
    this.unsent.unshift(...rest);
  }

  /** Read what has finished, holding the request while nothing has. */
  async collect(): Promise<void> {
    let wait = WAIT_SECONDS;
    if (this.sending && this.running.size < WINDOW) wait = Math.max(this.pulling ? SOURCE_WAIT_SECONDS : 0, Math.ceil((this.retryAt - Date.now()) / 1000));
    const url = `${this.target.platformURL}/v1/invocations/results${wait > 0 ? `?wait=${wait}` : ''}`;
    const request = JSON.stringify({ invocation_ids: [...this.running.keys()] });
    let res: Response | undefined;
    let text = '';
    try {
      res = await this.post(url, request);
      text = await res.text();
    } catch (err) {
      // A read is safe to repeat; an abort is the caller's.
      this.options.signal?.throwIfAborted();
      if (!(err instanceof Error)) throw err;
      res = undefined;
    }
    const body = parseObject(text);
    if (!res || res.status === 429 || res.status === 503) {
      this.backOff(this.target.error(503, body, 'map results are unavailable'), null, false);
      await this.pause();
      return;
    }
    if (!res.ok || !body) throw this.target.error(res.status, body, text);
    this.unavailable = 0;
    this.settle((body.results ?? []) as FunctionInvocationStatus[], (body.missing ?? []) as string[]);
  }

  /** Start watching saved ids, up to the window. */
  attach(): void {
    for (; this.attaching && this.running.size < WINDOW; this.attached++) {
      const index = this.attached;
      const id = this.saved[index];
      if (id) {
        this.running.set(id, index);
        continue;
      }
      const error = this.target.error(413, { code: 'function_map_input_refused', detail: 'this input was refused when the map was sent' }, '');
      this.ready.push({ ok: false, index, invocationId: null, error });
    }
  }

  private settle(results: FunctionInvocationStatus[], missing: string[]): void {
    if (results.length) this.retryAt = 0;
    const take = (id: string): number | undefined => {
      const index = this.running.get(id);
      this.running.delete(id);
      return index;
    };
    for (const status of results) {
      const index = take(status.id);
      if (index === undefined) continue;
      if (status.state === 'completed') {
        this.ready.push({ ok: true, index, invocationId: status.id, value: status.result as Out });
        continue;
      }
      const detail = status.error ?? status.state;
      const error = this.target.error(500, { code: 'function_invocation_failed', detail, invocation: status }, detail);
      this.ready.push({ ok: false, index, invocationId: status.id, error });
    }
    for (const id of missing) {
      const index = take(id);
      if (index === undefined) continue;
      const error = this.target.error(404, { code: 'function_invocation_missing', detail: 'this function did not send the invocation, or its result has expired' }, '');
      this.ready.push({ ok: false, index, invocationId: id, error });
    }
  }

  /** The source's next input, or undefined when it has none within ms. */
  private async pull(ms: number | undefined): Promise<IteratorResult<unknown> | undefined> {
    if (!this.pulling) {
      const next = this.inputs.next();
      if (!(next instanceof Promise)) return next;
      this.pulling = next;
      // It may fail while results are being read; the next pull reports it.
      next.catch(() => {});
    }
    const next = await (ms === undefined ? this.pulling : within(this.pulling, ms));
    if (next) this.pulling = undefined;
    return next;
  }

  private async nextBatch(room: number, collecting: boolean): Promise<Unsent[]> {
    const batch: Unsent[] = [];
    const until = Date.now() + LINGER_MS;
    let size = 0;
    while (batch.length < room) {
      if (!this.unsent.length) {
        const next = await this.pull(batch.length || collecting ? Math.max(0, until - Date.now()) : undefined);
        if (!next) break;
        if (next.done) {
          this.drained = true;
          break;
        }
        this.unsent.push({ index: this.nextInput++, json: JSON.stringify(next.value ?? null) ?? 'null' });
      }
      const item = this.unsent[0] as Unsent;
      size += byteLength(item.json) + 1;
      if (batch.length && size > BATCH_BYTES) break;
      this.unsent.shift();
      batch.push(item);
    }
    return batch;
  }

  // 429 is the plan's rate or backlog, which drains; 503 may not.
  private backOff(error: FunctionCallError, retryAfter: string | null, progress: boolean): void {
    if (error.status === 503) {
      this.unavailable = progress ? 1 : this.unavailable + 1;
      if (this.unavailable >= MAX_UNAVAILABLE) throw error;
    }
    const asked = Number(retryAfter ?? NaN) * 1000;
    this.retryAt = Date.now() + (asked > 0 ? Math.min(asked, mapBackoff.ms) : mapBackoff.ms);
  }

  private path(): string {
    const path = this.options.path ?? '/';
    return path.startsWith('/') ? path : '/' + path;
  }

  private post(url: string, body: string): Promise<Response> {
    return this.target.fetch(url, {
      method: 'POST', body,
      headers: { ...this.options.headers, 'content-type': 'application/json', accept: 'application/json', 'X-Gregale-Function-Call': '1' },
      ...(this.options.signal ? { signal: this.options.signal } : {}),
    });
  }
}

function parseObject(text: string): Problem | undefined {
  try {
    const parsed: unknown = JSON.parse(text);
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? (parsed as Problem) : undefined;
  } catch {
    return undefined;
  }
}

async function* drive<Out>(run: MapRun<Out>, ordered: boolean): AsyncGenerator<MapResult<Out>, void, undefined> {
  const held = new Map<number, MapResult<Out>>();
  let next = 0;
  for (;;) {
    let failure: { error: unknown } | undefined;
    try {
      run.attach();
      if (run.sending) await run.send(WINDOW);
      if (run.waiting) await run.collect();
      else if (run.sending) await run.pause();
    } catch (error) {
      failure = { error }; // Results that already came in go out first.
    }
    for (const result of run.takeReady()) {
      if (ordered) held.set(result.index, result);
      else yield result;
    }
    for (let result = held.get(next); result; result = held.get(next)) {
      held.delete(next++);
      yield result;
    }
    if (failure) throw failure.error;
    if (!run.waiting && !run.sending && !run.attaching) return;
  }
}

export function mapFunction<Out>(target: MapTarget, inputs: Iterable<unknown> | AsyncIterable<unknown>, options: FunctionMapOptions = {}): AsyncGenerator<MapResult<Out>, void, undefined> {
  return drive(new MapRun<Out>(target, options, sourceOf(inputs)), options.ordered ?? true);
}

export async function sendFunctionMap<Out>(target: MapTarget, inputs: Iterable<unknown> | AsyncIterable<unknown>, options: FunctionMapOptions = {}): Promise<FunctionMap<Out>> {
  const run = new MapRun<Out>(target, options, sourceOf(inputs));
  try {
    while (run.sending) {
      await run.send(Infinity, false);
      if (run.sending) await run.pause();
    }
  } catch (error) {
    if (!run.ids.some((id) => id)) throw error;
    throw new FunctionMapSendError(target.function, run.ids, error);
  }
  return attachFunctionMap(target, run.ids, run.takeReady());
}

export function attachFunctionMap<Out>(target: MapTarget, invocationIds: Iterable<string | null>, refused: MapResult<Out>[] = []): FunctionMap<Out> {
  const ids = [...invocationIds];
  const sent = ids.filter((id) => id);
  if (new Set(sent).size !== sent.length) throw new Error("a map's invocationIds cannot repeat");
  const refusals = new Map(refused.map((result) => [result.index, result]));
  return {
    invocationIds: ids,
    async *results(options = {}) {
      const run = new MapRun<Out>(target, options.signal ? { signal: options.signal } : {}, [][Symbol.iterator](), ids);
      for await (const result of drive(run, options.ordered ?? true)) yield refusals.get(result.index) ?? result;
    },
  };
}
