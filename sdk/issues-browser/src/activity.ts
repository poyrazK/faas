// What the page did just before an error: page changes and failed requests.
// Paths only, because query strings and fragments can hold tokens.

export interface Activity {
  occurred_at: string;
  kind: 'navigation' | 'request';
  path: string;
  method?: string;
  status?: number;
}

/** The API keeps this many per event. */
const MAX = 16;

/** pathOf returns the path of an address, or '' if it is not one. */
export function pathOf(address: string): string {
  try {
    const url = new URL(address, location.href);
    return /^https?:$/.test(url.protocol) ? url.pathname : '';
  } catch {
    return '';
  }
}

/**
 * watchActivity records page changes and failed requests until stop is
 * called. The wrapped functions behave exactly as before: they return the
 * original result, and a failure to record never reaches the page.
 */
export function watchActivity(ignore: string): { recent(): Activity[]; stop(): void } {
  const kept: Activity[] = [];
  let watching = true;
  let current = location.pathname;
  const add = (entry: Omit<Activity, 'occurred_at'>) => {
    if (!watching || !entry.path) return;
    kept.push({ occurred_at: new Date().toISOString(), ...entry });
    if (kept.length > MAX) kept.shift();
  };
  const moved = () => {
    if (location.pathname === current) return;
    current = location.pathname;
    add({ kind: 'navigation', path: current });
  };
  const failed = (address: string, method: string, status: number) => {
    if (address.startsWith(ignore)) return;
    add({ kind: 'request', path: pathOf(address), method: method.toUpperCase(), status });
  };
  const undo = [watchHistory(moved), watchFetch(failed), watchXHR(failed)];
  return {
    recent: () => kept.slice(),
    stop: () => {
      watching = false;
      for (const restore of undo) restore();
    },
  };
}

type Failed = (address: string, method: string, status: number) => void;

const quietly = (run: () => void) => {
  try {
    run();
  } catch {
    // Recording is never worth breaking the page.
  }
};

// replace swaps one method and returns how to put it back. If other code has
// wrapped it since, putting it back would drop that wrapper, so it stays.
function replace<T extends object, K extends keyof T>(target: T, name: K, wrap: (original: T[K]) => T[K]): () => void {
  const original = target[name];
  const wrapped = wrap(original);
  target[name] = wrapped;
  return () => {
    if (target[name] === wrapped) target[name] = original;
  };
}

function watchHistory(moved: () => void): () => void {
  const wrap = (original: History['pushState']): History['pushState'] => function (this: History, ...args) {
    original.apply(this, args);
    quietly(moved);
  };
  const undo = [replace(history, 'pushState', wrap), replace(history, 'replaceState', wrap)];
  const onPop = () => quietly(moved);
  addEventListener('popstate', onPop);
  return () => {
    removeEventListener('popstate', onPop);
    for (const restore of undo) restore();
  };
}

function watchFetch(failed: Failed): () => void {
  if (typeof fetch !== 'function') return () => {};
  return replace(globalThis, 'fetch', (original) => function (this: unknown, ...args: Parameters<typeof fetch>) {
    const result = original.apply(this as typeof globalThis, args);
    const report = (status: number) => quietly(() => {
      const [input, init] = args;
      const request = typeof input === 'object' && 'url' in input ? input : undefined;
      failed(new URL(request?.url ?? String(input), location.href).href, init?.method ?? request?.method ?? 'GET', status);
    });
    // A separate branch of the promise: the page still handles its own.
    result.then(
      (response) => { if (response.status >= 400) report(response.status); },
      // A request the page cancelled did not fail.
      (err) => { if (err?.name !== 'AbortError') report(0); },
    );
    return result;
  } as typeof fetch);
}

function watchXHR(failed: Failed): () => void {
  if (typeof XMLHttpRequest !== 'function') return () => {};
  // One object can be opened many times; it gets one set of listeners.
  const requests = new WeakMap<XMLHttpRequest, { address: string; method: string }>();
  const report = (xhr: XMLHttpRequest, status: number) => quietly(() => {
    const request = requests.get(xhr);
    if (request) failed(request.address, request.method, status);
  });
  return replace(XMLHttpRequest.prototype, 'open', (original) => function (this: XMLHttpRequest, ...args: unknown[]) {
    quietly(() => {
      const known = requests.has(this);
      requests.set(this, { method: String(args[0]), address: new URL(String(args[1]), location.href).href });
      if (known) return;
      this.addEventListener('load', () => { if (this.status >= 400) report(this, this.status); });
      this.addEventListener('error', () => report(this, 0));
      this.addEventListener('timeout', () => report(this, 0));
    });
    return (original as (...a: unknown[]) => void).apply(this, args);
  } as XMLHttpRequest['open']);
}
