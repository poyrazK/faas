import { AsyncLocalStorage } from 'node:async_hooks';
import { GREGALE_FLAG_PROPAGATION_HEADER, type GregaleFlags } from './flags.js';

/** Header carrying a deployment-scoped pin for a public app request. */
export const GREGALE_REVISION_HEADER = 'X-Gregale-Revision';

/** Header carrying an immutable project deployment graph. */
export const GREGALE_RELEASE_HEADER = 'X-Gregale-Release';

/** Opaque platform-signed deadline for a participating managed HTTP chain. */
export const GREGALE_REQUEST_DEADLINE_HEADER = 'X-Gregale-Request-Deadline';

/**
 * Time the request may still run, in milliseconds. Gregale sets it on every
 * request it forwards to an app; on a call to another app's service it tells
 * the service proxy when the caller's own request runs out, so the call ends
 * then (ADR-20261102082606).
 */
export const GREGALE_DEADLINE_MS_HEADER = 'X-Faas-Deadline-Ms';

/**
 * How many async enqueues led to the delivery being handled. Gregale sets it
 * on each async delivery; the SDK forwards it on the API calls a handler makes,
 * so work enqueued from a handler counts one hop more and a loop between
 * functions is dead-lettered at the hop limit.
 */
export const GREGALE_ASYNC_HOP_HEADER = 'X-Gregale-Async-Hop';

/** Longest accepted X-Faas-Deadline-Ms: a day, beyond any plan's budget. */
const DEADLINE_MS_MAX = 24 * 60 * 60 * 1000;

const RELEASE_UUID_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

const releaseContext = new AsyncLocalStorage<string | undefined>();
const deadlineContext = new AsyncLocalStorage<string | undefined>();
/** Absolute Date.now() time the current request runs out. */
const deadlineAtContext = new AsyncLocalStorage<number | undefined>();
const asyncHopContext = new AsyncLocalStorage<string | undefined>();
/** The verified customer (platform tenant) of the current request. */
const customerContext = new AsyncLocalStorage<string | undefined>();

/** Header Gregale stamps with the request's verified customer (platform tenant) ID; clients cannot author it. */
export const GREGALE_PLATFORM_TENANT_HEADER = 'X-Faas-Platform-Tenant-Id';

/** Header naming the customer an AI gateway call serves (ADR-20261212122309). */
export const AI_CUSTOMER_HEADER = 'X-Gregale-AI-Customer';

const TENANT_UUID_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function cleanTenant(value: string | null | undefined): string | undefined {
  const tenant = value?.trim();
  return tenant && TENANT_UUID_PATTERN.test(tenant) ? tenant.toLowerCase() : undefined;
}

/**
 * Whether a URL is a call through the app's AI gateway: an integration
 * (`/i/`), route (`/r/`) or prompt (`/p/`) under GREGALE_OUTBOUND_URL.
 */
export function isAIGatewayURL(url: URL, env: Record<string, string | undefined> = process.env): boolean {
  const raw = env.GREGALE_OUTBOUND_URL;
  if (!raw) return false;
  let base: URL;
  try {
    base = new URL(raw);
  } catch {
    return false;
  }
  if (url.origin !== base.origin) return false;
  const prefix = base.pathname.replace(/\/+$/, '');
  return ['/i/', '/r/', '/p/'].some((kind) => url.pathname.startsWith(prefix + kind));
}

/**
 * The verified customer (platform tenant UUID) of the request being handled,
 * from the X-Faas-Platform-Tenant-Id header Gregale stamps. Undefined outside
 * a request, or for an anonymous one.
 */
export function currentGregaleCustomer(): string | undefined {
  return customerContext.getStore();
}

/**
 * Header Gregale stamps with the plan features of the request's verified
 * customer: comma-separated keys, `*` for every feature or `-` for none.
 * Clients cannot author it (ADR-20261221215854).
 */
export const GREGALE_PLATFORM_TENANT_FEATURES_HEADER = 'X-Faas-Platform-Tenant-Features';

/** Request headers: a Web Headers or the plain object Node and Express give. */
export type GregaleRequestHeaders = Headers | Record<string, string | string[] | undefined>;

const TENANT_FEATURE_PATTERN = /^[a-z0-9][a-z0-9_-]{0,39}$/;

/**
 * Whether the verified customer making this request has a plan feature.
 * Pass the request (Web, Node or Express) or its headers. False when Gregale
 * sent no feature list: no verified customer, API monetization off, or the
 * features could not be read.
 */
export function tenantHasFeature(request: { headers: GregaleRequestHeaders } | GregaleRequestHeaders, feature: string): boolean {
  if (!TENANT_FEATURE_PATTERN.test(feature)) return false;
  const inner = request instanceof Headers ? undefined : request.headers;
  const headers = (inner && typeof inner === 'object' && !Array.isArray(inner) ? inner : request) as GregaleRequestHeaders;
  let value: string | null | undefined;
  if (headers instanceof Headers) {
    value = headers.get(GREGALE_PLATFORM_TENANT_FEATURES_HEADER);
  } else {
    const name = GREGALE_PLATFORM_TENANT_FEATURES_HEADER.toLowerCase();
    const raw = Object.entries(headers).find(([key]) => key.toLowerCase() === name)?.[1];
    value = Array.isArray(raw) ? (raw.length === 1 ? raw[0] : undefined) : raw;
  }
  const features = value?.split(',').map((key) => key.trim()) ?? [];
  return features.includes(feature) || (features.length === 1 && features[0] === '*');
}

/** A positive integer hop, or undefined; Gregale treats anything else as absent. */
function cleanAsyncHop(value: string | null | undefined): string | undefined {
  const hop = value?.trim();
  return hop && /^[1-9]\d{0,8}$/.test(hop) ? hop : undefined;
}

function parseDeadlineMs(value: string | null | undefined): number | undefined {
  if (!value || !/^\s*\d{1,9}\s*$/.test(value)) return undefined;
  const ms = Number(value.trim());
  return ms > 0 && ms <= DEADLINE_MS_MAX ? ms : undefined;
}

/**
 * The header value for a managed call: the time left (never below 1, so the
 * proxy refuses a call for a request that has run out instead of waking the
 * target), or the caller's own shorter value.
 */
function deadlineMsFor(deadlineAt: number, own: string | null): string {
  const remaining = Math.max(Math.floor(deadlineAt - Date.now()), 1);
  const explicit = parseDeadlineMs(own);
  return String(explicit !== undefined && explicit < remaining ? explicit : remaining);
}

function cleanDeadline(value: string | null | undefined): string | undefined {
  return value && value.length <= 2048 && /^[A-Za-z0-9._-]+$/.test(value) ? value : undefined;
}

function cleanRelease(value: string | null | undefined): string | undefined {
  const release = value?.trim();
  return release && !/[\s,]/.test(release) ? release : undefined;
}

/**
 * Run a request handler in the release context selected by Gregale. Pass the
 * inbound request's release header; the context is isolated across concurrent
 * async handlers.
 *
 * Revision pins are intentionally not captured here: they are scoped to the
 * app that received them and must not follow an internal service call.
 */
export function withGregaleReleaseContext<T>(release: string | null | undefined, handler: () => T): T {
  return releaseContext.run(cleanRelease(release), handler);
}

/**
 * Capture the release, the signed deadline, the time the request has left
 * (`X-Faas-Deadline-Ms`), the async hop and the verified customer from a Web
 * Request or Headers object and run a handler.
 */
export function withGregaleRequestContext<T>(headers: HeadersInit, handler: () => T): T {
  const inbound = new Headers(headers);
  const deadlineMs = parseDeadlineMs(inbound.get(GREGALE_DEADLINE_MS_HEADER));
  return customerContext.run(cleanTenant(inbound.get(GREGALE_PLATFORM_TENANT_HEADER)), () => asyncHopContext.run(cleanAsyncHop(inbound.get(GREGALE_ASYNC_HOP_HEADER)), () =>
    deadlineAtContext.run(deadlineMs === undefined ? undefined : Date.now() + deadlineMs, () =>
      deadlineContext.run(cleanDeadline(inbound.get(GREGALE_REQUEST_DEADLINE_HEADER)), () =>
        withGregaleReleaseContext(inbound.get(GREGALE_RELEASE_HEADER), handler)))));
}

/** @internal The request context a call was made in, to run work for it later. */
export interface CapturedRequestContext {
  enter: <T>(work: () => T) => T;
  release: string | undefined;
  deadlineAt: number | undefined;
  asyncHop: string | undefined;
  customer: string | undefined;
}

/** @internal */
export function captureRequestContext(): CapturedRequestContext {
  return {
    enter: AsyncLocalStorage.snapshot(),
    release: releaseContext.getStore(),
    deadlineAt: deadlineAtContext.getStore(),
    asyncHop: asyncHopContext.getStore(),
    customer: customerContext.getStore(),
  };
}

/**
 * Runs work done for several requests at once. It gets the context of the
 * request that may run longest, so it is not cut short by another's deadline.
 * A release or a customer the requests do not share is left out, so that work
 * for several customers is never counted as one customer's. The async hop is
 * the highest, so a loop between functions still ends.
 * @internal
 */
export function runInSharedRequestContext<T>(contexts: CapturedRequestContext[], work: () => T): T {
  const [first] = contexts;
  if (!first) return work();
  const longest = contexts.reduce((a, b) => ((b.deadlineAt ?? Infinity) > (a.deadlineAt ?? Infinity) ? b : a));
  const shared = (key: 'release' | 'customer') => (contexts.every((c) => c[key] === first[key]) ? first[key] : undefined);
  const hops = contexts.map((c) => Number(c.asyncHop ?? 0));
  const hop = Math.max(...hops);
  return longest.enter(() => customerContext.run(shared('customer'), () =>
    asyncHopContext.run(hop > 0 ? String(hop) : undefined, () => releaseContext.run(shared('release'), work))));
}

/**
 * Gregale's function adapters run each handler call inside this request
 * context when the handler has loaded the SDK, so a function needs no wrapper
 * of its own (ADR-20261102082606 amendment 2). The first SDK copy loaded
 * registers; a second copy in the same process does not replace it.
 */
const REQUEST_CONTEXT_HOOK = Symbol.for('gregale.sdk.requestContext.v1');
const hooks = globalThis as unknown as Record<symbol, unknown>;
if (typeof hooks[REQUEST_CONTEXT_HOOK] !== 'function') {
  hooks[REQUEST_CONTEXT_HOOK] = withGregaleRequestContext;
}

/**
 * Render the selected Gregale release as an HTML meta tag for an SSR page.
 * The value is emitted only when it has the UUID form accepted by the public
 * release-pin API, so untrusted header values cannot inject markup.
 */
export function gregaleReleaseMetaTag(headers: HeadersInit): string {
  const release = cleanRelease(new Headers(headers).get(GREGALE_RELEASE_HEADER));
  if (!release || !RELEASE_UUID_PATTERN.test(release)) return '';
  return `<meta name="gregale-release" content="${release.toLowerCase()}">`;
}

/** Return the current request's release, when one was selected. */
export function currentGregaleRelease(): string | undefined {
  return releaseContext.getStore();
}

/**
 * Milliseconds the current request may still run, when the handler runs in
 * `withGregaleRequestContext` and Gregale sent `X-Faas-Deadline-Ms`. Zero once
 * it has run out.
 */
export function gregaleRequestTimeRemainingMs(): number | undefined {
  const deadlineAt = deadlineAtContext.getStore();
  return deadlineAt === undefined ? undefined : Math.max(Math.floor(deadlineAt - Date.now()), 0);
}

/**
 * The async hop of the delivery being handled, when the handler runs in
 * `withGregaleRequestContext` and Gregale sent `X-Gregale-Async-Hop`.
 */
export function currentGregaleAsyncHop(): string | undefined {
  return asyncHopContext.getStore();
}

/** Return the opaque deadline selected for this request. Never edit its bytes. */
export function currentGregaleRequestDeadline(): string | undefined {
  return deadlineContext.getStore();
}

function urlOf(input: RequestInfo | URL): URL | undefined {
  try {
    if (input instanceof URL) return input;
    if (input instanceof Request) return new URL(input.url);
    const base = typeof location === 'undefined' ? undefined : location.href;
    return new URL(input, base);
  } catch {
    return undefined;
  }
}

function isManagedGregaleService(url: URL): boolean {
  const host = url.hostname.toLowerCase().replace(/\.$/, '');
  return host.endsWith('.svc.gregale') || host.endsWith('.internal');
}

function isRedirectStatus(status: number): boolean {
  return status === 301 || status === 302 || status === 303 || status === 307 || status === 308;
}

const REDIRECT_BODY_HEADERS = ['content-encoding', 'content-language', 'content-length', 'content-location', 'content-type'];
const REDIRECT_CREDENTIAL_HEADERS = ['authorization', 'proxy-authorization', 'cookie', 'cookie2'];

async function fetchWithFlagContext(
  fetchImpl: typeof globalThis.fetch,
  input: RequestInfo | URL,
  init: RequestInit | undefined,
  headers: Headers,
  flagContext: string,
  deadlineMsAdded: boolean,
): Promise<Response> {
  const redirectMode = init?.redirect ?? (input instanceof Request ? input.redirect : 'follow');
  if (redirectMode !== 'follow') return fetchImpl(input, { ...init, headers });

  let request = new Request(input, { ...init, headers, redirect: 'manual' });
  let managedChain = true;
  for (let redirects = 0; ; redirects++) {
    const destination = new URL(request.url);
    const requestHeaders = new Headers(request.headers);
    if (managedChain && isManagedGregaleService(destination)) {
      requestHeaders.set(GREGALE_FLAG_PROPAGATION_HEADER, flagContext);
    } else {
      requestHeaders.delete(GREGALE_FLAG_PROPAGATION_HEADER);
      requestHeaders.delete(GREGALE_RELEASE_HEADER);
      requestHeaders.delete(GREGALE_REQUEST_DEADLINE_HEADER);
      if (deadlineMsAdded) requestHeaders.delete(GREGALE_DEADLINE_MS_HEADER);
      managedChain = false;
    }

    const requestForFetch = new Request(request.clone(), { headers: requestHeaders, redirect: 'manual' });
    const response = await fetchImpl(requestForFetch, { redirect: 'manual', headers: requestHeaders });
    if (!isRedirectStatus(response.status)) return response;
    const location = response.headers.get('location');
    if (!location) return response;
    if (redirects >= 20) throw new TypeError('fetch failed: maximum redirect reached');

    const target = new URL(location, destination);
    const nextHeaders = new Headers(requestHeaders);
    if (destination.origin !== target.origin) {
      for (const name of REDIRECT_CREDENTIAL_HEADERS) nextHeaders.delete(name);
    }

    let method = request.method;
    const discardBody = (response.status === 301 || response.status === 302) && method === 'POST'
      || response.status === 303 && method !== 'GET' && method !== 'HEAD';
    if (discardBody) {
      method = 'GET';
      for (const name of REDIRECT_BODY_HEADERS) nextHeaders.delete(name);
      request = new Request(target, {
        method,
        headers: nextHeaders,
        redirect: 'manual',
        signal: request.signal,
        credentials: request.credentials,
        cache: request.cache,
        mode: request.mode,
        referrer: request.referrer,
        referrerPolicy: request.referrerPolicy,
        integrity: request.integrity,
        keepalive: request.keepalive,
      });
    } else {
      request = new Request(target, request.clone());
      const existingHeaderNames: string[] = [];
      request.headers.forEach((_value, name) => existingHeaderNames.push(name));
      for (const name of existingHeaderNames) request.headers.delete(name);
      nextHeaders.forEach((value, name) => request.headers.set(name, value));
    }
  }
}

/**
 * Create a fetch function that forwards the current release, signed deadline,
 * the time the request has left and optional flag decisions to managed
 * Gregale service hosts. Revision pins
 * are scoped to the caller app. Deadline and flag carriers are stripped from
 * external calls. Signed calls expose redirects for explicit application handling.
 *
 * Use it once at app startup and wrap inbound handlers with
 * `withGregaleRequestContext(request.headers, handler)`. Pass the request's
 * GregaleFlags instance to enable flag-decision propagation.
 */
export function createGregaleFetch(
  fetchImpl: typeof globalThis.fetch = globalThis.fetch,
  options: { flags?: Pick<GregaleFlags, 'propagationHeader'> } = {},
): typeof globalThis.fetch {
  return async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = urlOf(input);
    const headers = new Headers(input instanceof Request ? input.headers : undefined);
    new Headers(init?.headers).forEach((value, name) => headers.set(name, value));
    headers.delete(GREGALE_FLAG_PROPAGATION_HEADER);
    // An AI gateway call made while handling a verified customer's request
    // is that customer's spend (ADR-20261212122309). An explicit header wins.
    const customer = currentGregaleCustomer();
    if (customer && url && isAIGatewayURL(url) && !headers.has(AI_CUSTOMER_HEADER)) headers.set(AI_CUSTOMER_HEADER, customer);
    if (!url || !isManagedGregaleService(url)) {
      headers.delete(GREGALE_REQUEST_DEADLINE_HEADER);
      return fetchImpl(input, { ...init, headers });
    }

    // A revision is scoped to the current app and must never escape to a
    // downstream service. The graph release is the only cross-service pin.
    headers.delete(GREGALE_REVISION_HEADER);
    const release = cleanRelease(headers.get(GREGALE_RELEASE_HEADER)) ?? currentGregaleRelease();
    if (release) headers.set(GREGALE_RELEASE_HEADER, release);
    else headers.delete(GREGALE_RELEASE_HEADER);
    // Request context wins over an explicit downstream carrier: replacing it
    // would unlink the call from its parent. The gateway verifies the token.
    const deadline = currentGregaleRequestDeadline() ?? cleanDeadline(headers.get(GREGALE_REQUEST_DEADLINE_HEADER));
    if (deadline) headers.set(GREGALE_REQUEST_DEADLINE_HEADER, deadline);
    else headers.delete(GREGALE_REQUEST_DEADLINE_HEADER);
    // The time left bounds the call at the service proxy; it only shortens.
    const deadlineAt = deadlineAtContext.getStore();
    if (deadlineAt !== undefined) headers.set(GREGALE_DEADLINE_MS_HEADER, deadlineMsFor(deadlineAt, headers.get(GREGALE_DEADLINE_MS_HEADER)));
    // A send() to another function is enqueued by the gateway, which counts
    // it one hop past the delivery being handled. An explicit header wins.
    const hop = currentGregaleAsyncHop();
    if (hop && !headers.has(GREGALE_ASYNC_HOP_HEADER)) headers.set(GREGALE_ASYNC_HOP_HEADER, hop);

    const flagContext = options.flags?.propagationHeader();
    if (flagContext) {
      headers.set(GREGALE_FLAG_PROPAGATION_HEADER, flagContext);
      if (!deadline) return fetchWithFlagContext(fetchImpl, input, init, headers, flagContext, deadlineAt !== undefined);
    }

    const redirect = init?.redirect ?? (input instanceof Request ? input.redirect : undefined);
    return fetchImpl(input, { ...init, headers, ...(deadline ? { redirect: redirect === 'error' ? 'error' as const : 'manual' as const } : {}) });
  };
}
