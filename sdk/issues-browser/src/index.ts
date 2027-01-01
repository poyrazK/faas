// Unhandled errors of a web page, sent to Gregale Issues (ADR-20261230093736).
// Nothing here throws into the page, and nothing here is reported as an error
// of the page.
import { pathOf, watchActivity, type Activity } from './activity.js';

const DEFAULT_URL = 'https://api.gregale.dev';
const TYPE_BYTES = 256;
const MESSAGE_BYTES = 2048;
const STACK_BYTES = 16 * 1024;
const USER_BYTES = 128;
const BATCH = 10;
// Browsers refuse keepalive requests over 64 KiB in flight, and the API a
// larger body.
const MAX_BODY_BYTES = 60_000;
// An error in a render loop or a timer repeats without end. The first few say
// everything, and the rest would use up the app's allowance.
const MAX_SAME = 5;
const MAX_PER_PAGE = 100;
const FLUSH_MS = 1000;
const RETRY_MS = [1000, 5000, 30_000];

export type { Activity };

export interface IssueEvent {
  event_id: string;
  occurred_at: string;
  exception_type: string;
  message: string;
  stack_trace?: string;
  /** The page's path, without its query string. */
  page: string;
  deployment_id?: string;
  user_id?: string;
  tags?: Record<string, string>;
  activity?: Activity[];
}

export interface IssuesOptions {
  /** A browser key (gib_…) that allows this page's origin. */
  key: string;
  /** The deployment that built this page. Without it, errors are filed under the live one. */
  deploymentId?: string;
  /** Your own opaque ID for the user, up to 128 bytes. Not an email address. */
  userId?: string;
  /** Added to every error. */
  tags?: Record<string, string>;
  /** Record page changes and failed requests before an error. Default true. */
  activity?: boolean;
  /** Change an error before it is sent, or return null to drop it. */
  beforeSend?: (event: IssueEvent) => IssueEvent | null;
  /** Log dropped errors and why to the console. */
  debug?: boolean;
  /** API address, for tests. */
  apiUrl?: string;
}

export interface Issues {
  /** Report an error your code caught, such as in a React error boundary. */
  captureError(error: unknown, tags?: Record<string, string>): void;
  /** Name the user later errors belong to; null on sign-out. */
  setUser(userId: string | null): void;
  /** Send what is waiting now. */
  flush(): Promise<void>;
  /** Stop reporting and remove everything this added to the page. */
  stop(): void;
}

const encoder = new TextEncoder();
const bytes = (s: string) => encoder.encode(s).length;

// cut shortens text to a number of bytes without splitting a character.
function cut(text: string, max: number): string {
  if (bytes(text) <= max) return text;
  return new TextDecoder().decode(encoder.encode(text).slice(0, max)).replace(/\uFFFD+$/, '');
}

const inert: Issues = { captureError() {}, setUser() {}, flush: () => Promise.resolve(), stop() {} };

let active: Issues | undefined;

/**
 * Starts reporting the page's unhandled errors and rejected promises. A
 * second call returns the first call's client. On a server it does nothing.
 */
export function initIssues(options: IssuesOptions): Issues {
  if (typeof window === 'undefined' || typeof document === 'undefined') return inert;
  if (typeof options?.key !== 'string' || !options.key.startsWith('gib_')) {
    // Always said: any other key in a page is a leaked secret.
    console.error('[gregale issues] key must be a browser key (gib_…); no errors are reported');
    return inert;
  }
  if (active) return active;
  try {
    active = new Client(options, () => { active = undefined; }).api();
    return active;
  } catch (err) {
    console.error('[gregale issues] could not start; no errors are reported', err);
    return inert;
  }
}

class Client {
  private queue: IssueEvent[] = [];
  private timer: ReturnType<typeof setTimeout> | undefined;
  private sending: Promise<void> | undefined;
  private failures = 0;
  private reported = 0;
  private readonly seen = new WeakSet<object>();
  private readonly same = new Map<string, number>();
  private userId: string | undefined;
  private readonly url: string;
  private readonly activity: ReturnType<typeof watchActivity> | undefined;
  private readonly listeners = new AbortController();
  // Kept from before activity recording wraps it, so sending is never recorded.
  private readonly fetch = globalThis.fetch.bind(globalThis);

  constructor(private readonly options: IssuesOptions, private readonly stopped: () => void) {
    this.url = `${(options.apiUrl ?? DEFAULT_URL).replace(/\/+$/, '')}/v1/issue-events/browser`;
    this.setUser(options.userId ?? null);
    if (options.activity !== false) this.activity = watchActivity(this.url);
    const signal = this.listeners.signal;
    addEventListener('error', (e) => this.guard(() => this.onError(e)), { signal });
    addEventListener('unhandledrejection', (e) => this.guard(() => this.capture(e.reason)), { signal });
    addEventListener('pagehide', () => this.sendAllNow(), { signal });
    document.addEventListener('visibilitychange', () => {
      // Mobile browsers often end a hidden page without a pagehide.
      if (document.visibilityState === 'hidden') this.sendAllNow();
    }, { signal });
    addEventListener('online', () => this.schedule(0), { signal });
  }

  api(): Issues {
    return {
      captureError: (error, tags) => this.guard(() => this.capture(error, tags)),
      setUser: (id) => this.guard(() => this.setUser(id)),
      flush: () => this.flush().catch(() => {}),
      stop: () => this.guard(() => {
        if (this.listeners.signal.aborted) return;
        this.listeners.abort();
        this.activity?.stop();
        this.sendAllNow();
        this.stopped();
      }),
    };
  }

  private warn(message: string): void {
    if (this.options.debug) console.warn(`[gregale issues] ${message}`);
  }

  private guard(run: () => void): void {
    try {
      run();
    } catch (err) {
      this.warn(String(err));
    }
  }

  private setUser(id: string | null): void {
    if (id !== null && (typeof id !== 'string' || id === '' || bytes(id) > USER_BYTES)) {
      this.userId = undefined;
      return this.warn(`user ID left off: it must be text of up to ${USER_BYTES} bytes`);
    }
    this.userId = id ?? undefined;
  }

  private onError(e: ErrorEvent): void {
    if (e.error !== null && e.error !== undefined) return this.capture(e.error);
    // The browser hides an error from another site's script; there is nothing
    // in it to act on.
    if (!e.filename) return this.warn('error dropped: the browser hides errors of scripts from another site; add crossorigin="anonymous" to their script tag');
    this.report('Error', e.message, `@${e.filename}:${e.lineno}:${e.colno}`);
  }

  private capture(error: unknown, tags?: Record<string, string>): void {
    if (typeof error === 'object' && error !== null) {
      // A framework may report an error it caught and then throw it again.
      if (this.seen.has(error)) return;
      this.seen.add(error);
      const { name, message, stack } = error as { name?: unknown; message?: unknown; stack?: unknown };
      if (typeof message === 'string') {
        return this.report(typeof name === 'string' && name ? name : 'Error', message, typeof stack === 'string' ? stack : '', tags);
      }
      // The value itself is not sent: it can hold anything.
      return this.report('Error', `${error.constructor?.name ?? 'Object'} was thrown, not an Error`, '', tags);
    }
    this.report('Error', String(error), '', tags);
  }

  private report(type: string, message: string, stack: string, tags?: Record<string, string>): void {
    if (this.listeners.signal.aborted) return;
    const same = `${type}\n${message}\n${stack}`;
    const count = (this.same.get(same) ?? 0) + 1;
    if (count > MAX_SAME || this.reported >= MAX_PER_PAGE) return this.warn('error dropped: this page has reported enough of them');
    this.same.set(same, count);
    this.reported++;
    const all = { ...this.options.tags, ...tags };
    const activity = this.activity?.recent();
    let event: IssueEvent | null = {
      event_id: newID(), occurred_at: new Date().toISOString(),
      exception_type: cut(type, TYPE_BYTES), message: cut(message, MESSAGE_BYTES), page: pathOf(location.href),
      ...(stack ? { stack_trace: cut(stack, STACK_BYTES) } : {}),
      ...(this.options.deploymentId ? { deployment_id: this.options.deploymentId } : {}),
      ...(this.userId ? { user_id: this.userId } : {}),
      ...(Object.keys(all).length ? { tags: Object.fromEntries(Object.entries(all).map(([k, v]) => [k, String(v)])) } : {}),
      ...(activity?.length ? { activity } : {}),
    };
    if (this.options.beforeSend) event = this.options.beforeSend(event);
    if (!event) return;
    this.queue.push(event);
    if (this.failures === 0) this.schedule(FLUSH_MS);
  }

  private schedule(ms: number): void {
    if (ms === 0) clearTimeout(this.timer);
    else if (this.timer !== undefined) return;
    this.timer = setTimeout(() => { this.timer = undefined; void this.flush().catch(() => {}); }, ms);
  }

  // take removes the next batch from the queue, within the API's limits.
  private take(): IssueEvent[] {
    let size = 64;
    let n = 0;
    for (const event of this.queue) {
      size += bytes(JSON.stringify(event)) + 1;
      if (n === BATCH || (n > 0 && size > MAX_BODY_BYTES)) break;
      n++;
    }
    return this.queue.splice(0, n);
  }

  private post(events: IssueEvent[]): Promise<Response> {
    return this.fetch(this.url, {
      method: 'POST', keepalive: true, credentials: 'omit', referrerPolicy: 'no-referrer',
      headers: { Authorization: `Bearer ${this.options.key}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ events }),
    });
  }

  private flush(): Promise<void> {
    this.sending ??= this.drain().finally(() => { this.sending = undefined; });
    return this.sending;
  }

  private async drain(): Promise<void> {
    while (this.queue.length > 0 && navigator.onLine !== false) {
      const events = this.take();
      // Sending an event twice is safe: the API knows it by its ID.
      const response = await this.post(events).catch(() => undefined);
      if (!response || response.status === 429 || response.status >= 500) {
        const wait = RETRY_MS[this.failures++];
        if (wait === undefined) {
          this.failures = 0;
          this.warn(`${events.length} dropped: ${response ? `the API answered ${response.status}` : "the request failed; check the key's allowed origins"}`);
          continue;
        }
        this.queue.unshift(...events);
        this.schedule(wait);
        return;
      }
      this.failures = 0;
      if (this.options.debug) await this.explain(response, events.length);
    }
  }

  // sendAllNow sends the queue without waiting for answers, because the page
  // may be gone before one arrives.
  private sendAllNow(): void {
    if (navigator.onLine === false) return; // the page may come back
    while (this.queue.length > 0) this.post(this.take()).catch(() => {});
  }

  private async explain(response: Response, sent: number): Promise<void> {
    const body = await response.json().catch(() => ({}));
    if (!response.ok) return this.warn(`${sent} dropped: ${response.status} ${body.detail ?? body.title ?? ''}`);
    const why: Record<string, string> = {
      invalid: 'refused as invalid',
      filtered: 'not an error of this page, such as one from a browser extension',
      limit: "over the app's Issues limits",
    };
    for (const [reason, count] of Object.entries(body.dropped ?? {})) {
      if (count) this.warn(`${count} dropped: ${why[reason] ?? reason}`);
    }
  }
}

// newID makes a version 4 UUID. crypto.randomUUID exists only on HTTPS pages
// and localhost.
function newID(): string {
  if (typeof crypto.randomUUID === 'function') return crypto.randomUUID();
  const b = crypto.getRandomValues(new Uint8Array(16));
  b[6] = (b[6]! & 0x0f) | 0x40;
  b[8] = (b[8]! & 0x3f) | 0x80;
  const hex = Array.from(b, (n) => n.toString(16).padStart(2, '0')).join('');
  return hex.replace(/^(.{8})(.{4})(.{4})(.{4})/, '$1-$2-$3-$4-');
}
