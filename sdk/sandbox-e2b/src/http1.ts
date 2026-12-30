// The transport the client uses on a Node whose own fetch would make a
// session's calls wait for each other.
//
// Node's fetch (undici) speaks HTTP/2 to the Gregale API from undici 8
// (Node 26). On an HTTP/2 connection it sends a POST only when nothing else
// is in flight there, so a short command waited for a long one to end, and
// every call waited behind an open file watch or command stream. HTTP/1.1
// gives each call its own connection, as fetch did on Node 20 to 24.
//
// The client's requests are simple (a string or bytes for a body, no
// redirects to follow), so this is a small fetch over node:https and not a
// general one.

type NodeRequest = { on(event: string, listener: (arg: never) => void): void; end(body?: Uint8Array | string): void; destroy(err?: Error): void };
type NodeResponse = {
  statusCode?: number;
  statusMessage?: string;
  headers: Record<string, string | string[] | undefined>;
  destroy(err?: Error): void;
  once(event: string, listener: () => void): void;
};
type NodeHTTP = {
  Agent: new (options: { keepAlive: boolean }) => unknown;
  request(url: URL, options: { method: string; headers: Record<string, string>; agent: unknown }, onResponse: (res: NodeResponse) => void): NodeRequest;
};

/** Whether this runtime's fetch sends one POST at a time on a connection. */
export function fetchSerializesPosts(versions: Record<string, string | undefined> | undefined = globalThis.process?.versions): boolean {
  const undici = versions?.node ? versions.undici : undefined;
  return !!undici && Number.parseInt(undici, 10) >= 8;
}

// The runtime's own fetch, as it was when this module loaded.
const runtimeFetch = globalThis.fetch;

/**
 * The fetch the client uses when none is passed: the runtime's, or HTTP/1.1
 * where the runtime's would serialize calls.
 *
 * The choice is made on every call, and HTTP/1.1 is used only while
 * `globalThis.fetch` is still the runtime's own. A fetch put in its place (a
 * test stub, a tracing or proxy wrapper) is called as before: going around it
 * would send a stubbed test to the network and drop the wrapper's work. A
 * wrapper installed before this module loads cannot be told from the
 * runtime's; pass it as the client's `fetch` option.
 */
export function defaultFetch(versions?: Record<string, string | undefined>): typeof fetch {
  const serializes = fetchSerializesPosts(versions ?? globalThis.process?.versions);
  return (input, init) => (serializes && globalThis.fetch === runtimeFetch ? http1Fetch : globalThis.fetch)(input, init);
}

// How long a call waits for the response to start, as the runtime's fetch
// does (undici's headersTimeout). A stream is not cut once it has started.
const HEADERS_TIMEOUT_MS = 300_000;

const agents = new Map<string, unknown>();
const NO_BODY = new Set([101, 204, 205, 304]);

function abortReason(signal: AbortSignal): Error {
  return signal.reason instanceof Error ? signal.reason : new DOMException('This operation was aborted', 'AbortError');
}

/** fetch over HTTP/1.1 with keep-alive, for the requests this client makes. */
export const http1Fetch: typeof fetch = (input, init = {}) => http1FetchWithin(HEADERS_TIMEOUT_MS, input, init);

/** http1Fetch with the wait for the response to start given, for tests. */
export async function http1FetchWithin(headersTimeoutMs: number, input: Parameters<typeof fetch>[0], init: RequestInit = {}): Promise<Response> {
  const url = new URL(typeof input === 'string' || input instanceof URL ? input : input.url);
  const signal = init.signal ?? undefined;
  if (signal?.aborted) throw abortReason(signal);
  const lib = (await import(url.protocol === 'http:' ? 'node:http' : 'node:https')) as unknown as NodeHTTP;
  const { Readable } = await import('node:stream');
  let agent = agents.get(url.protocol);
  if (!agent) {
    agent = new lib.Agent({ keepAlive: true });
    agents.set(url.protocol, agent);
  }
  const headers: Record<string, string> = {};
  new Headers(init.headers).forEach((value, name) => {
    headers[name] = value;
  });
  let body: Uint8Array | string | undefined;
  if (typeof init.body === 'string') body = init.body;
  else if (init.body instanceof Uint8Array) body = init.body;
  else if (init.body instanceof ArrayBuffer) body = new Uint8Array(init.body);
  else if (init.body != null) throw new TypeError('http1Fetch sends a string or bytes as a body');
  if (body !== undefined) headers['content-length'] = String(typeof body === 'string' ? Buffer.byteLength(body) : body.byteLength);

  return await new Promise<Response>((resolve, reject) => {
    let response: NodeResponse | undefined;
    // The signal may outlive this call (one signal for a whole run), so the
    // listener goes when the call ends: the answer read to its end, an
    // error, or the abort itself.
    const done = () => {
      clearTimeout(waiting);
      signal?.removeEventListener('abort', onAbort);
    };
    const req = lib.request(url, { method: init.method ?? 'GET', headers, agent }, (res) => {
      response = res;
      clearTimeout(waiting);
      res.once('close', done);
      const out = new Headers();
      for (const [name, value] of Object.entries(res.headers)) {
        for (const v of Array.isArray(value) ? value : value === undefined ? [] : [value]) out.append(name, v);
      }
      const status = res.statusCode ?? 0;
      const stream = NO_BODY.has(status) || init.method === 'HEAD' ? null : (Readable.toWeb(res as never) as unknown as ReadableStream<Uint8Array>);
      if (stream === null) (res as unknown as { resume(): void }).resume();
      resolve(new Response(stream, { status, statusText: res.statusMessage ?? '', headers: out }));
    });
    const onAbort = () => {
      const reason = abortReason(signal!);
      // Before the answer the call rejects; after it the body's reader does.
      if (response) response.destroy(reason);
      req.destroy(reason);
    };
    const waiting = setTimeout(() => {
      req.destroy(new Error(`no response headers within ${headersTimeoutMs} ms`));
    }, headersTimeoutMs);
    (waiting as unknown as { unref?: () => void }).unref?.();
    signal?.addEventListener('abort', onAbort, { once: true });
    req.on('error', ((err: Error) => {
      if (!response) done();
      reject(signal?.aborted ? abortReason(signal) : new TypeError('fetch failed', { cause: err }));
    }) as never);
    req.end(body);
  });
}
