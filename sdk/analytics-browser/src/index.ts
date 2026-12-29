// Product analytics from a web page (ADR-20261220100138 §8). Nothing here
// throws into the page: a call the API would refuse is dropped, and `debug`
// says why on the console.
import { openIdentity, type Identity } from './identity.js';

const DEFAULT_URL = 'https://api.gregale.dev';
const NAME = /^[a-z][a-z0-9_.-]{0,63}$/;
const KEY = /^[a-z][a-z0-9_]{0,63}$/;
const SUBJECT = /^[\x21-\x7e]{1,128}$/;
const MAX_PROPERTIES = 10;
const MAX_VALUE_BYTES = 256;
const MAX_VALUE = 1_000_000_000_000;
const BATCH = 100;
// Browsers refuse keepalive requests over 64 KiB in flight, and the API a
// larger body.
const MAX_BODY_BYTES = 60_000;
// Events waiting while the page is offline or the API is busy.
const MAX_QUEUE = 1000;
const FLUSH_MS = 1000;
const RETRY_MS = [1000, 5000, 30_000];

export type PropertyValue = string | number | boolean;
export type Properties = Record<string, PropertyValue>;

export interface AnalyticsOptions {
  /** A browser ingest key (gik_p_…) that allows this page's origin. */
  key: string;
  /** Your ID for the customer the visitor belongs to, once you know it. */
  customerRef?: string;
  /** Send `page_viewed` with the page's `path` on load and on every client-side navigation. */
  pageviews?: boolean;
  /** Where the visitor's identifier is kept. `memory` stores nothing on the device. Default `browser`. */
  persistence?: 'browser' | 'memory';
  /** Log dropped events and why to the console. */
  debug?: boolean;
  /** API address, for tests. */
  apiUrl?: string;
}

export interface Analytics {
  /** Record an event. `value` is a whole number, such as cents. */
  track(name: string, properties?: Properties, value?: number): void;
  /** Say who the visitor is. Their earlier events on this device count as this user's. */
  identify(subject: string, properties?: Properties): void;
  /** Set profile properties of the signed-in user; null removes one. */
  set(properties: Record<string, PropertyValue | null>): void;
  /** Name the customer later events belong to; null for none. */
  setCustomer(customerRef: string | null): void;
  /** Forget the user and start a new anonymous visitor. Call it on sign-out. */
  reset(): void;
  /** Send what is waiting now. */
  flush(): Promise<void>;
}

type Item =
  | { kind: 'events'; body: Record<string, unknown> }
  | { kind: 'identities'; body: Record<string, unknown> }
  | { kind: 'profiles'; body: Record<string, unknown> };

const inBrowser = () => typeof window !== 'undefined' && typeof document !== 'undefined';
const bytes = (s: string) => new TextEncoder().encode(s).length;

/** Creates the page's analytics client. On a server it does nothing. */
export function createAnalytics(options: AnalyticsOptions): Analytics {
  if (!inBrowser()) return inert;
  const warn = (message: string) => {
    if (options.debug) console.warn(`[gregale analytics] ${message}`);
  };
  if (typeof options?.key !== 'string' || !options.key.startsWith('gik_p_')) {
    // Always said: a server key in a page is a leaked secret.
    console.error('[gregale analytics] key must be a browser ingest key (gik_p_…); nothing is sent');
    return inert;
  }
  return new Client(options, openIdentity(options.persistence !== 'memory'), warn).api();
}

class Client {
  private queue: Item[] = [];
  private timer: ReturnType<typeof setTimeout> | undefined;
  private sending: Promise<void> | undefined;
  private failures = 0;
  private customerRef: string | undefined;
  private path: string | undefined;
  private identified = '';
  private readonly url: string;

  constructor(private readonly options: AnalyticsOptions, private readonly identity: Identity, private readonly warn: (m: string) => void) {
    this.url = `${(options.apiUrl ?? DEFAULT_URL).replace(/\/+$/, '')}/v1/events`;
    this.customerRef = options.customerRef || undefined;
    addEventListener('pagehide', () => this.sendAllNow());
    document.addEventListener('visibilitychange', () => {
      // Mobile browsers often end a hidden page without a pagehide.
      if (document.visibilityState === 'hidden') this.sendAllNow();
    });
    addEventListener('online', () => this.schedule(0));
    if (options.pageviews) this.watchPages();
  }

  api(): Analytics {
    return {
      track: (n, p, v) => this.guard(() => this.track(n, p, v)),
      identify: (s, p) => this.guard(() => this.identify(s, p)),
      set: (p) => this.guard(() => this.set(p)),
      setCustomer: (ref) => this.guard(() => { this.customerRef = ref || undefined; }),
      reset: () => this.guard(() => { this.identity.reset(); this.customerRef = undefined; this.identified = ''; }),
      flush: () => this.flush().catch(() => {}),
    };
  }

  private guard(run: () => void): void {
    try {
      run();
    } catch (err) {
      this.warn(String(err));
    }
  }

  private track(name: string, properties: Properties = {}, value?: number): void {
    if (typeof name !== 'string' || !NAME.test(name)) return this.warn(`event dropped: invalid name ${JSON.stringify(name)}`);
    if (value !== undefined && (!Number.isInteger(value) || Math.abs(value) > MAX_VALUE)) {
      return this.warn(`event ${name} dropped: value must be a whole number, such as cents`);
    }
    const event: Record<string, unknown> = {
      name, subject: this.identity.subject(), properties: this.clean(name, properties), at: new Date().toISOString(),
    };
    if (value !== undefined) event.value = value;
    if (this.customerRef) event.customer_ref = this.customerRef;
    this.push({ kind: 'events', body: event });
  }

  private identify(subject: string, properties?: Properties): void {
    // A user that has not loaded yet must not become the user "undefined".
    subject = typeof subject === 'number' ? String(subject) : subject;
    if (typeof subject !== 'string' || !SUBJECT.test(subject)) return this.warn('identify dropped: the user ID must be 1 to 128 visible ASCII characters');
    const body: Record<string, unknown> = { anonymous_id: this.identity.identify(subject), subject };
    if (properties) body.properties = this.clean('identify', properties);
    // Apps call identify on every render; the same call again says nothing new.
    const call = JSON.stringify(body);
    if (call === this.identified) return;
    this.identified = call;
    this.push({ kind: 'identities', body });
  }

  private set(properties: Record<string, PropertyValue | null>): void {
    const subject = this.identity.user();
    if (!subject) return this.warn('set dropped: call identify first; anonymous visitors have no profile');
    const unset = Object.keys(properties).filter((k) => properties[k] === null && KEY.test(k));
    const values = Object.fromEntries(Object.entries(properties).filter(([, v]) => v !== null)) as Properties;
    this.push({ kind: 'profiles', body: { subject, properties: this.clean('set', values), ...(unset.length ? { unset } : {}) } });
  }

  // clean keeps the properties the API accepts: one it refuses would cost
  // the whole event.
  private clean(what: string, properties: Properties): Record<string, string> {
    const out: Record<string, string> = {};
    for (const [key, value] of Object.entries(properties)) {
      if (value === undefined || value === null) continue;
      const text = String(value).toWellFormed?.() ?? String(value);
      if (!KEY.test(key) || bytes(text) > MAX_VALUE_BYTES || Object.keys(out).length >= MAX_PROPERTIES) {
        this.warn(`${what}: property ${JSON.stringify(key)} left off (snake_case keys, values up to ${MAX_VALUE_BYTES} bytes, at most ${MAX_PROPERTIES})`);
        continue;
      }
      out[key] = text;
    }
    return out;
  }

  private push(item: Item): void {
    if (this.queue.length >= MAX_QUEUE) return this.warn('dropped: too many events are waiting');
    this.queue.push(item);
    if (this.failures === 0) this.schedule(FLUSH_MS);
  }

  private schedule(ms: number): void {
    if (ms === 0) clearTimeout(this.timer);
    else if (this.timer !== undefined) return;
    this.timer = setTimeout(() => { this.timer = undefined; void this.flush().catch(() => {}); }, ms);
  }

  // take removes the next batch from the queue, within the API's limits.
  private take(): Item[] {
    const counts = { events: 0, identities: 0, profiles: 0 };
    let size = 64;
    let n = 0;
    for (const item of this.queue) {
      size += bytes(JSON.stringify(item.body)) + 1;
      if (++counts[item.kind] > BATCH || (n > 0 && size > MAX_BODY_BYTES)) break;
      n++;
    }
    return this.queue.splice(0, n);
  }

  private post(items: Item[]): Promise<Response> {
    const of = (kind: Item['kind']) => items.filter((i) => i.kind === kind).map((i) => i.body);
    const identities = of('identities');
    const profiles = of('profiles');
    return fetch(this.url, {
      method: 'POST', keepalive: true, credentials: 'omit',
      headers: { Authorization: `Bearer ${this.options.key}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ events: of('events'), ...(identities.length ? { identities } : {}), ...(profiles.length ? { profiles } : {}) }),
    });
  }

  private flush(): Promise<void> {
    this.sending ??= this.drain().finally(() => { this.sending = undefined; });
    return this.sending;
  }

  private async drain(): Promise<void> {
    while (this.queue.length > 0 && navigator.onLine !== false) {
      const items = this.take();
      let response: Response;
      try {
        response = await this.post(items);
      } catch {
        // The request may have arrived, so sending it again could count the
        // events twice.
        this.warn(`${items.length} dropped: the request failed; check the key's allowed origins`);
        continue;
      }
      if (response.status === 429 || response.status === 503) {
        // Refused before anything was counted, so it is safe to send again.
        const wait = RETRY_MS[this.failures++];
        if (wait === undefined) {
          this.failures = 0;
          this.warn(`${items.length} dropped: the API stayed busy`);
          continue;
        }
        this.queue.unshift(...items);
        this.schedule(wait);
        return;
      }
      this.failures = 0;
      if (this.options.debug) await this.explain(response, items.length);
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
    if (body.identities?.conflict) this.warn('identify refused: this visitor is already linked to another user; call reset() on sign-out');
    if (body.profiles?.unknown_subject) this.warn('profile not changed: a page can change a profile only after your server created it');
    const why: Record<string, string> = {
      quota: 'over the monthly event quota',
      unknown_customer: 'no customer has this customerRef',
      name_limit: 'an anonymous visitor cannot add an event name; send it once from your server first',
      invalid: 'refused as invalid',
    };
    for (const [reason, count] of Object.entries(body.dropped ?? {})) {
      if (count) this.warn(`${count} dropped: ${why[reason] ?? reason}`);
    }
  }

  private watchPages(): void {
    const view = () => this.guard(() => {
      if (location.pathname === this.path) return;
      this.path = location.pathname;
      // The path only: query strings and fragments can hold tokens.
      this.track('page_viewed', { path: this.path });
    });
    for (const method of ['pushState', 'replaceState'] as const) {
      const original = history[method];
      history[method] = function (this: History, ...args: Parameters<History['pushState']>) {
        original.apply(this, args);
        view();
      };
    }
    addEventListener('popstate', view);
    view();
  }
}

const inert: Analytics = {
  track() {}, identify() {}, set() {}, setCustomer() {}, reset() {}, flush: () => Promise.resolve(),
};
