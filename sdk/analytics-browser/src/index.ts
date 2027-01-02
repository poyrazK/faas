// Product analytics from a web page (ADR-20261220100138 §8). Nothing here
// throws into the page: a call the API would refuse is dropped, and `debug`
// says why on the console.
import { openIdentity } from './identity.js';

const DEFAULT_URL = 'https://api.gregale.dev';
const NAME = /^[a-z][a-z0-9_.-]{0,63}$/;
const KEY = /^[a-z][a-z0-9_]{0,63}$/;
const SUBJECT = /^[\x21-\x7e]{1,128}$/;
const MAX_PROPERTIES = 10;
const MAX_VALUE_BYTES = 256;
const MAX_VALUE = 1_000_000_000_000;
const BATCH = 100;
const MAX_REF_BYTES = 256;
// The API refuses a larger body, and browsers refuse keepalive requests
// (the ones that outlive the page) past 64 KiB in flight together.
const MAX_BODY_BYTES = 60_000;
const MAX_KEEPALIVE_BYTES = 64 * 1024;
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
  /**
   * Send `page_viewed` with the page's `path` on load and on every client-side
   * navigation. The first one also says where the visitor came from:
   * `referrer`, `utm_source`, `utm_medium` and `utm_campaign`.
   */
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

const UTM = ['utm_source', 'utm_medium', 'utm_campaign'];
// An @, also one a mail tool encoded more than once.
const ADDRESS = /@|%(25)*40/i;

// arrival is where a page load came from: the other site's host and the
// campaign tags of the link. Nothing else of either address is read, since a
// query string can hold tokens.
function arrival(): Properties {
  const out: Properties = {};
  // A reload or the back button repeats the address of an earlier arrival.
  const [load] = performance.getEntriesByType?.('navigation') ?? [];
  const type = (load as PerformanceNavigationTiming | undefined)?.type;
  if (type === 'reload' || type === 'back_forward') return out;
  const site = (host: string) => host.replace(/^www\./, '');
  try {
    const { host } = new URL(document.referrer);
    if (host && site(host) !== site(location.host)) out.referrer = host;
  } catch { /* typed in, a bookmark, or the other site hides it */ }
  const query = new URLSearchParams(location.search);
  for (const key of UTM) {
    const value = query.get(key)?.trim();
    // Some mail tools put the recipient's address in a tag.
    if (value && !ADDRESS.test(value)) out[key] = value;
  }
  return out;
}

const inBrowser = () => typeof window !== 'undefined' && typeof document !== 'undefined';
const bytes = (s: string) => new TextEncoder().encode(s).length;

// One client per key and page, even when two copies of this module load: a
// second one would record every page view twice.
const CLIENTS = Symbol.for('gregale.analytics.clients');
type Clients = Map<string, (options: AnalyticsOptions) => Analytics>;

/**
 * Creates the page's analytics client. On a server it does nothing. Calling
 * it again with the same key returns the same client with the new options.
 */
export function createAnalytics(options: AnalyticsOptions): Analytics {
  if (!inBrowser()) return inert;
  if (typeof options?.key !== 'string' || !options.key.startsWith('gik_p_')) {
    // Always said: a server key in a page is a leaked secret.
    console.error('[gregale analytics] key must be a browser ingest key (gik_p_…); nothing is sent');
    return inert;
  }
  const page = window as unknown as Record<symbol, Clients | undefined>;
  const clients = (page[CLIENTS] ??= new Map());
  const id = `${options.key} ${options.apiUrl ?? DEFAULT_URL}`;
  const existing = clients.get(id);
  if (existing) return existing(options);
  const client = new Client(options);
  const api = client.api();
  clients.set(id, (next: AnalyticsOptions) => { client.configure(next); return api; });
  return api;
}

class Client {
  private queue: Item[] = [];
  private timer: ReturnType<typeof setTimeout> | undefined;
  private sending: Promise<void> | undefined;
  private failures = 0;
  private waiting = false; // the API is busy: a retry is scheduled
  private keepaliveBytes = 0; // in flight
  private customerRef: string | undefined;
  private path: string | undefined;
  private arrival: Properties = {};
  private watching = false;
  private identified = '';
  private identifiedUser: string | undefined; // whom this tab last named
  private identity;
  private readonly url: string;

  constructor(private options: AnalyticsOptions) {
    this.identity = openIdentity(options.persistence !== 'memory');
    // Read now: the app's router may drop the query before the first view.
    this.guard(() => { this.arrival = arrival(); });
    this.url = `${(options.apiUrl ?? DEFAULT_URL).replace(/\/+$/, '')}/v1/events`;
    if (options.customerRef !== undefined) this.setCustomer(options.customerRef);
    addEventListener('pagehide', () => this.sendAllNow());
    document.addEventListener('visibilitychange', () => {
      // Mobile browsers often end a hidden page without a pagehide.
      if (document.visibilityState === 'hidden') this.sendAllNow();
    });
    addEventListener('online', () => this.reschedule(0));
    if (options.pageviews) this.watchPages();
  }

  // configure applies the options of a repeated createAnalytics call, such as
  // storing the identifier once the visitor has agreed to it.
  configure(options: AnalyticsOptions): void {
    this.guard(() => {
      const persist = options.persistence !== 'memory';
      if (persist !== (this.options.persistence !== 'memory')) this.identity = openIdentity(persist, this.identity.saved());
      this.options = options;
      if (options.customerRef !== undefined) this.setCustomer(options.customerRef);
      if (options.pageviews) this.watchPages();
    });
  }

  private warn(message: string): void {
    if (this.options.debug) console.warn(`[gregale analytics] ${message}`);
  }

  api(): Analytics {
    return {
      track: (n, p, v) => this.guard(() => this.track(n, p, v)),
      identify: (s, p) => this.guard(() => this.identify(s, p)),
      set: (p) => this.guard(() => this.set(p)),
      setCustomer: (ref) => this.guard(() => this.setCustomer(ref)),
      reset: () => this.guard(() => { this.identity.reset(); this.customerRef = undefined; this.identified = ''; this.identifiedUser = undefined; }),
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

  private setCustomer(ref: unknown): void {
    if (ref === null || ref === undefined || ref === '') {
      this.customerRef = undefined;
      return;
    }
    // The API takes text; a number would cost the whole batch.
    const text = typeof ref === 'number' ? String(ref) : ref;
    if (typeof text !== 'string' || bytes(text) > MAX_REF_BYTES) {
      this.customerRef = undefined;
      return this.warn(`customer ignored: the ID must be text of up to ${MAX_REF_BYTES} bytes`);
    }
    this.customerRef = text;
  }

  // signedOutElsewhere reports that another tab signed out, or changed, the
  // user this tab named.
  private signedOutElsewhere(): boolean {
    return this.identifiedUser !== undefined && this.identity.user() !== this.identifiedUser;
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
    if (this.customerRef && !this.signedOutElsewhere()) event.customer_ref = this.customerRef;
    this.push({ kind: 'events', body: event });
  }

  private identify(subject: string, properties?: Properties): void {
    // A user that has not loaded yet must not become the user "undefined".
    subject = typeof subject === 'number' ? String(subject) : subject;
    if (typeof subject !== 'string' || !SUBJECT.test(subject)) return this.warn('identify dropped: the user ID must be 1 to 128 visible ASCII characters');
    // This tab still shows the user another tab signed out. Its next render
    // must not sign them in again for whoever uses the device next.
    if (subject === this.identifiedUser && this.signedOutElsewhere()) {
      return this.warn('identify ignored: another tab signed this user out; call reset() before they sign in again here');
    }
    this.identifiedUser = subject;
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
    const unset = Object.keys(properties).filter((k) => properties[k] === null && KEY.test(k)).slice(0, MAX_PROPERTIES);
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
    this.schedule(FLUSH_MS);
  }

  // schedule sends the queue after ms, or at the time already set.
  private schedule(ms: number): void {
    if (this.timer !== undefined) return;
    this.timer = setTimeout(() => {
      this.timer = undefined;
      this.waiting = false;
      void this.flush().catch(() => {});
    }, ms);
  }

  private reschedule(ms: number): void {
    clearTimeout(this.timer);
    this.timer = undefined;
    this.schedule(ms);
  }

  // take removes the next batch from the queue, within limit bytes and the
  // API's counts. It returns none when the first item alone is over limit.
  private take(limit: number): Item[] {
    const counts = { events: 0, identities: 0, profiles: 0 };
    let size = 128; // the body around the items
    let n = 0;
    for (const item of this.queue) {
      size += bytes(JSON.stringify(item.body)) + 1;
      if (++counts[item.kind] > BATCH || size > limit) break;
      n++;
    }
    return this.queue.splice(0, n);
  }

  private async post(items: Item[]): Promise<Response> {
    const of = (kind: Item['kind']) => items.filter((i) => i.kind === kind).map((i) => i.body);
    const identities = of('identities');
    const profiles = of('profiles');
    const body = JSON.stringify({
      // The API corrects the events' times by this when the device's clock is wrong.
      sent_at: new Date().toISOString(),
      events: of('events'), ...(identities.length ? { identities } : {}), ...(profiles.length ? { profiles } : {}),
    });
    const size = bytes(body);
    const keepalive = this.keepaliveBytes + size <= MAX_KEEPALIVE_BYTES;
    if (keepalive) this.keepaliveBytes += size;
    try {
      return await fetch(this.url, {
        method: 'POST', keepalive, credentials: 'omit',
        headers: { Authorization: `Bearer ${this.options.key}`, 'Content-Type': 'application/json' },
        body,
      });
    } finally {
      if (keepalive) this.keepaliveBytes -= size;
    }
  }

  private flush(): Promise<void> {
    this.sending ??= this.drain().finally(() => { this.sending = undefined; });
    return this.sending;
  }

  private async drain(): Promise<void> {
    while (this.queue.length > 0 && navigator.onLine !== false) {
      const items = this.take(MAX_BODY_BYTES);
      if (items.length === 0) {
        this.queue.shift(); // never sendable; waiting for it would stop the rest
        this.warn('1 dropped: too large');
      } else if (!await this.deliver(items)) return;
    }
  }

  // deliver sends one batch. It returns false when the API is busy and the
  // batch waits for a retry.
  private async deliver(items: Item[]): Promise<boolean> {
    let response: Response;
    try {
      response = await this.post(items);
    } catch {
      // The request may have arrived, so sending it again could count the
      // events twice.
      this.warn(`${items.length} dropped: the request failed; check the key's allowed origins`);
      return true;
    }
    // Refused before anything was counted, so it is safe to send again.
    if (response.status === 429 || response.status === 503) return !this.retry(items);
    this.failures = 0;
    if (this.options.debug) await this.explain(response, items.length);
    return true;
  }

  // retry puts a refused batch back, unless the API stayed busy too long.
  private retry(items: Item[]): boolean {
    if (!this.waiting) {
      const wait = RETRY_MS[this.failures++];
      if (wait === undefined) {
        this.failures = 0;
        this.warn(`${items.length} dropped: the API stayed busy`);
        return false;
      }
      this.waiting = true;
      this.reschedule(wait);
    }
    this.queue.unshift(...items);
    return true;
  }

  // sendAllNow sends what fits in requests that outlive the page, all at
  // once, because the page may be gone before one is answered. The rest goes
  // out as usual if the page stays, as when only its tab was hidden.
  private sendAllNow(): void {
    if (navigator.onLine === false) return; // the page may come back
    while (this.queue.length > 0) {
      const items = this.take(Math.min(MAX_BODY_BYTES, MAX_KEEPALIVE_BYTES - this.keepaliveBytes));
      if (items.length === 0) break;
      void this.deliver(items).catch(() => {});
    }
    if (this.queue.length > 0 && !this.waiting) this.reschedule(0);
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
    if (this.watching) return;
    this.watching = true;
    const view = () => this.guard(() => {
      if (location.pathname === this.path) return;
      this.path = location.pathname;
      // The path only: query strings and fragments can hold tokens.
      this.track('page_viewed', { path: this.path, ...this.arrival });
      this.arrival = {};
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
