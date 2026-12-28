import { createHash } from 'node:crypto';
import { AsyncLocalStorage } from 'node:async_hooks';

export interface ProgressiveRollout {
  stages: number[]; current_stage: number; auto_advance?: boolean; minimum_used_requests: number;
  maximum_http_5xx_rate_basis_points: number; maximum_p95_latency_ms: number; window_seconds: number;
}
export interface FlagCondition { attribute: string; op: 'in' | 'not_in' | 'ends_with'; values: string[] }
export interface FlagRule { id: string; customers?: string[]; group?: string; subjects?: string[]; attributes?: FlagCondition[]; rollout?: number; rollout_unit?: 'customer' | 'subject'; value: boolean; progression?: ProgressiveRollout }
/** A running experiment on a weighted rule: its layer slice and the environment holdout apply (ADR 20261119173702 §2). */
export interface RuleExperiment { key: string; control: string; unit: 'customer' | 'subject'; layer?: string; from?: number; to?: number }
export interface VariantFlagRule { id: string; customers?: string[]; group?: string; subjects?: string[]; attributes?: FlagCondition[]; rollout?: number; rollout_unit?: 'customer' | 'subject'; value?: string; experiment?: RuleExperiment }
export interface FlagHoldout { seed: string; basis_points: number }
export interface FlagLayer { key: string; seed: string }
export interface WeightedVariant { key: string; weight: number }
export interface FeatureFlag { key: string; description?: string; type?: 'boolean'; enabled: boolean; killed?: boolean; default: boolean; seed: string; rules: FlagRule[]; variants?: never }
export type BooleanFeatureFlag = FeatureFlag;
export interface VariantFeatureFlag { key: string; description?: string; type: 'variant'; enabled: boolean; killed?: boolean; default: string; seed: string; rules: VariantFlagRule[]; variants: WeightedVariant[] }
export type FlagDefinition = FeatureFlag | VariantFeatureFlag;
export interface FlagsBundle { environment_id: string; version: number; flags: FlagDefinition[]; groups: Record<string, string[]>; holdout?: FlagHoldout; layers?: FlagLayer[] }
export interface FlagDecision {
  flag: string; value: boolean; config_version: number; rule_id?: string;
  reason: string; bucket?: number; source: 'configuration' | 'fallback' | 'inherited'; inherited_from?: FlagDecisionOrigin;
}
export interface VariantFlagDecision {
  flag: string; type: 'variant'; value: string; config_version: number; rule_id?: string;
  reason: string; bucket?: number; rollout_bucket?: number; source: 'configuration' | 'fallback' | 'inherited'; inherited_from?: FlagDecisionOrigin;
}
export interface FlagDecisionOrigin { app_id: string; environment_id: string }
export type BooleanFlagDecision = FlagDecision;
export interface VariantFlagEvidence extends VariantFlagDecision { used: boolean }
export interface FlagEvidence extends FlagDecision { used: boolean }
export type AnyFlagDecision = FlagDecision | VariantFlagDecision;
export type AnyFlagEvidence = FlagEvidence | VariantFlagEvidence;
export type FlagRequestHeaders = HeadersInit | Record<string, string | string[] | undefined>;
export const GREGALE_FLAG_EVIDENCE_HEADER = 'X-Faas-Flag-Evidence';
export const GREGALE_FLAG_CONTEXT_HEADER = 'X-Faas-Platform-Tenant-Id';
export const GREGALE_FLAG_PROPAGATION_HEADER = 'X-Faas-Flag-Context';
export const GREGALE_CLIENT_COUNTRY_HEADER = 'X-Faas-Client-Country';
export const GREGALE_CLIENT_UA_FAMILY_HEADER = 'X-Faas-Client-Ua-Family';
/** Flags killed in this request's environment, stamped by Gregale's gateway. */
export const GREGALE_FLAG_KILLS_HEADER = 'X-Faas-Flag-Kills';
/** Parse the gateway kill header: valid flag keys, at most 100. */
export function parseFlagKills(value: string | null | undefined): Set<string> {
  const out = new Set<string>();
  for (const part of (value ?? '').split(',')) { const key = part.trim(); if (FLAG_KEY.test(key)) out.add(key); if (out.size >= 100) break; }
  return out;
}
/** The verified customer's analytics cohorts, stamped by Gregale's gateway: sorted keys, or "-" for none. */
export const GREGALE_FLAG_COHORTS_HEADER = 'X-Faas-Flag-Cohorts';
/** The verified customer's tenant plan name, stamped by Gregale's gateway, or "-" for none (gregale.tenant_plan). */
export const GREGALE_FLAG_TENANT_PLAN_HEADER = 'X-Faas-Flag-Tenant-Plan';
const TENANT_PLAN = /^([a-z0-9][a-z0-9-]{0,62}|-)$/;
/** Parse a gregale.cohort value: cohort keys, or undefined when malformed. */
export function parseFlagCohorts(value: string | null | undefined): string[] | undefined {
  if (value === '-') return [];
  if (!value) return undefined;
  const keys = value.split(',');
  return keys.length <= 20 && keys.every(k => FLAG_KEY.test(k)) ? keys : undefined;
}
/** Request attributes for rule conditions: gregale.* from the gateway, app.* from the application. */
export type FlagAttributes = Record<string, string>;
const APP_ATTRIBUTE_NAME = /^[a-z][a-z0-9_]{0,31}$/;
const ATTRIBUTE_NAME = /^(gregale\.(country|ua_family|cohort|tenant_plan)|app\.[a-z][a-z0-9_]{0,31})$/;
const MAX_APP_ATTRIBUTES = 16;
export function validFlagAttributeValue(value: unknown): value is string {
  return typeof value === 'string' && /^[\x20-\x7e]{1,128}$/.test(value);
}
/** Every condition must hold; a missing or invalid attribute never matches. */
export function matchFlagConditions(conditions: FlagCondition[] | undefined, attributes: FlagAttributes | undefined): boolean {
  for (const c of conditions ?? []) {
    const value = attributes?.[c.attribute];
    if (c.attribute === 'gregale.cohort') {
      // in: a member of any listed cohort; not_in: of none (ADR 20261119102741 §4).
      const cohorts = parseFlagCohorts(value);
      if (!cohorts) return false;
      const member = c.values.some(v => cohorts.includes(v));
      if (c.op === 'in' ? !member : c.op === 'not_in' ? member : true) return false;
      continue;
    }
    if (!validFlagAttributeValue(value)) return false;
    if (c.op === 'in') { if (!c.values.includes(value)) return false; }
    else if (c.op === 'not_in') { if (c.values.includes(value)) return false; }
    else if (c.op === 'ends_with') { if (!c.values.some(suffix => value.endsWith(suffix))) return false; }
    else return false;
  }
  return true;
}
const CUSTOMER_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const FLAG_KEY = /^[a-z][a-z0-9_-]{0,63}$/;
/** Conversion event names (ADR 20261115163113). */
const EVENT_NAME = /^[a-z][a-z0-9_.-]{0,63}$/;
// guest-init's token fetch from the host takes up to 4 s on a cold instance.
const IDENTITY_TIMEOUT_MS = 5_000;
// Workload identity tokens are reused until shortly before they expire, at most this long.
const IDENTITY_CACHE_MAX_S = 3600;
const EVENT_BATCH = 100;
const EVENT_QUEUE_MAX = 1000;
const EVENT_FLUSH_MS = 5000;
const EVENT_MAX_ABS_VALUE = 1_000_000_000_000;
/** Capabilities this SDK advertises to the runtime endpoint. */
export const GREGALE_FLAG_SDK_CAPABILITIES = 'subject-targeting-v1, attribute-targeting-v1, kill-v1, track-v1, track-v2, cohort-targeting-v1, tenant-plan-targeting-v1, experiment-layers-v1, subject-exposures-v1, identify-v1, profile-v1';
/** Product analytics event bounds (ADR 20261117084505). */
const EVENT_PROPERTY_KEY = /^[a-z][a-z0-9_]{0,63}$/;
const EVENT_MAX_PROPERTIES = 10;
const EVENT_PROPERTY_MAX_BYTES = 256;
const EVENT_MAX_FLAGS = 32;
/** One event as sent to the runtime events endpoint. */
interface QueuedFlagEvent { name: string; customer_id: string; value?: number; at: string; subject?: string; properties?: Record<string, string>; flags?: Record<string, string> }
/** One subject experiment exposure (ADR 20261119173702 §1). */
interface QueuedFlagExposure { flag: string; rule_id: string; variant: string; customer_id: string; subject: string; at: string }
const EXPOSURE_BATCH = 100;
const EXPOSURE_QUEUE_MAX = 1000;
const EXPOSURE_DEDUPE_MS = 3_600_000;
const EXPOSURE_DEDUPE_MAX = 10_000;
/** Options for track(). value is an integer, such as cents. properties are up to 10
 * string values for product analytics breakdowns and filters. subject overrides the
 * request's subject (withSubject) as the end user; Gregale stores only its hash. */
export interface FlagTrackOptions { value?: number; properties?: Record<string, string>; subject?: string }

function validEventProperties(props: Record<string, string> | undefined): boolean {
  if (props === undefined) return true;
  const entries = Object.entries(props);
  return entries.length <= EVENT_MAX_PROPERTIES && entries.every(([k, v]) => EVENT_PROPERTY_KEY.test(k) && typeof v === 'string' && Buffer.byteLength(v) <= EVENT_PROPERTY_MAX_BYTES);
}

export function flagBucket(seed: string, key: string, customer: string): number {
  return createHash('sha256').update(`${seed}\0${key}\0${customer}`).digest().readUInt32BE(0) % 10000;
}
export function flagVariantBucket(seed: string, key: string, customer: string): number {
  return createHash('sha256').update(`${seed}\0${key}\0variant\0${customer}`).digest().readUInt32BE(0) % 10000;
}
export function flagSubjectBucket(seed: string, key: string, customer: string, subject: string): number {
  return createHash('sha256').update(`${seed}\0${key}\0subject\0${customer}\0${subject}`).digest().readUInt32BE(0) % 10000;
}
export function flagSubjectVariantBucket(seed: string, key: string, customer: string, subject: string): number {
  return createHash('sha256').update(`${seed}\0${key}\0variant\0subject\0${customer}\0${subject}`).digest().readUInt32BE(0) % 10000;
}
function bucketOf(...parts: string[]): number {
  return createHash('sha256').update(parts.join('\0')).digest().readUInt32BE(0) % 10000;
}
/** SHA-256(seed NUL "layer" NUL customer [NUL subject]) mod 10000 (ADR 20261119173702 §2). */
export function flagLayerBucket(seed: string, customer: string, subject?: string): number {
  return subject === undefined ? bucketOf(seed, 'layer', customer) : bucketOf(seed, 'layer', customer, subject);
}
/** SHA-256(seed NUL "holdout" NUL customer) mod 10000; the holdout is per customer. */
export function flagHoldoutBucket(seed: string, customer: string): number {
  return bucketOf(seed, 'holdout', customer);
}
/** Whether the unit is in the experiment's layer slice, and whether the holdout holds the customer out. */
function experimentGate(bundle: FlagsBundle, x: RuleExperiment, customer: string, subject: string | undefined): { inSlice: boolean; held: boolean } {
  if (x.layer) {
    const layer = bundle.layers?.find(l => l.key === x.layer);
    if (!layer) return { inSlice: false, held: false };
    const b = flagLayerBucket(layer.seed, customer, x.unit === 'subject' ? subject : undefined);
    if (b < (x.from ?? 0) || b >= (x.to ?? 0)) return { inSlice: false, held: false };
  }
  const h = bundle.holdout;
  return { inSlice: true, held: !!h && h.basis_points > 0 && flagHoldoutBucket(h.seed, customer) < h.basis_points };
}
export function validFlagSubjectID(value: unknown): value is string {
  return typeof value === 'string' && /^[\x21-\x7e]{1,128}$/.test(value);
}
/** Pure evaluator. customer must come from trusted server-side middleware. */
export function evaluateFlag(bundle: FlagsBundle, key: string, customer: string | undefined, fallback: boolean, subject?: string, attributes?: FlagAttributes, kills?: Iterable<string>): FlagDecision {
  const d: FlagDecision = { flag: key, value: fallback, config_version: bundle.version, reason: 'flag_missing', source: 'fallback' };
  const f = bundle.flags.find(flag => flag.key === key);
  if (isKilled(key, f, kills)) return { ...d, reason: 'killed' };
  if (!f) return d;
  if (f.type === 'variant') return { ...d, reason: 'type_mismatch' };
  d.value = f.default; d.source = 'configuration'; d.reason = 'default';
  if (!f.enabled) return { ...d, reason: 'disabled' };
  if (!customer) return { ...d, reason: 'customer_missing' };
  if (!validFlagSubjectID(subject)) subject = undefined;
  let subjectMissing = false;
  for (const rule of f.rules) {
    if (rule.customers?.length && !rule.customers.includes(customer)) continue;
    if (rule.group && !bundle.groups[rule.group]?.includes(customer)) continue;
    if (rule.attributes?.length && !matchFlagConditions(rule.attributes, attributes)) continue;
    const subjectScoped = !!rule.subjects?.length || rule.rollout_unit === 'subject';
    if (subjectScoped && !subject) { subjectMissing = true; continue; }
    if (rule.subjects?.length && !rule.subjects.includes(subject!)) continue;
    let bucket: number | undefined;
    if (rule.rollout !== undefined) {
      bucket = rule.rollout_unit === 'subject' ? flagSubjectBucket(f.seed, f.key, customer, subject!) : flagBucket(f.seed, f.key, customer);
      if (bucket >= rule.rollout) continue;
    }
    return { ...d, value: rule.value, rule_id: rule.id, reason: 'rule_match', ...(bucket === undefined ? {} : { bucket }) };
  }
  if (subjectMissing) return { ...d, reason: 'subject_missing' };
  return d;
}
/** Pure named-variant evaluator with deterministic weighted allocation. */
export function evaluateVariant(bundle: FlagsBundle, key: string, customer: string | undefined, fallback: string, subject?: string, attributes?: FlagAttributes, kills?: Iterable<string>): VariantFlagDecision {
  const d: VariantFlagDecision = { flag: key, type: 'variant', value: fallback, config_version: bundle.version, reason: 'flag_missing', source: 'fallback' };
  const f = bundle.flags.find(flag => flag.key === key);
  if (isKilled(key, f, kills)) return { ...d, reason: 'killed' };
  if (!f) return d;
  if (f.type !== 'variant') return { ...d, reason: 'type_mismatch' };
  d.value = f.default; d.source = 'configuration'; d.reason = 'default';
  if (!f.enabled) return { ...d, reason: 'disabled' };
  if (!customer) return { ...d, reason: 'customer_missing' };
  if (!validFlagSubjectID(subject)) subject = undefined;
  let subjectMissing = false;
  for (const rule of f.rules) {
    if (rule.customers?.length && !rule.customers.includes(customer)) continue;
    if (rule.group && !bundle.groups[rule.group]?.includes(customer)) continue;
    if (rule.attributes?.length && !matchFlagConditions(rule.attributes, attributes)) continue;
    const subjectScoped = !!rule.subjects?.length || rule.rollout_unit === 'subject';
    if (subjectScoped && !subject) { subjectMissing = true; continue; }
    if (rule.subjects?.length && !rule.subjects.includes(subject!)) continue;
    if (rule.experiment) {
      const gate = experimentGate(bundle, rule.experiment, customer, subject);
      if (!gate.inSlice) continue;
      if (gate.held) return { ...d, value: rule.experiment.control, rule_id: rule.id, reason: 'holdout' };
    }
    let rolloutBucket: number | undefined;
    if (rule.rollout !== undefined) {
      rolloutBucket = rule.rollout_unit === 'subject' ? flagSubjectBucket(f.seed, f.key, customer, subject!) : flagBucket(f.seed, f.key, customer);
      if (rolloutBucket >= rule.rollout) continue;
    }
    if (rule.value !== undefined) return { ...d, value: rule.value, rule_id: rule.id, reason: 'rule_match', ...(rolloutBucket === undefined ? {} : { rollout_bucket: rolloutBucket }) };
    const bucket = subjectScoped ? flagSubjectVariantBucket(f.seed, f.key, customer, subject!) : flagVariantBucket(f.seed, f.key, customer);
    return { ...d, value: chooseVariant(f.variants, bucket), rule_id: rule.id, reason: 'rule_match', bucket, ...(rolloutBucket === undefined ? {} : { rollout_bucket: rolloutBucket }) };
  }
  if (subjectMissing) return { ...d, reason: 'subject_missing' };
  return d;
}
/** A kill (bundle or gateway header) serves the application's fallback. */
function isKilled(key: string, f: FlagDefinition | undefined, kills: Iterable<string> | undefined): boolean {
  if (f?.killed === true) return true;
  for (const k of kills ?? []) if (k === key) return true;
  return false;
}
function chooseVariant(variants: WeightedVariant[], bucket: number): string {
  for (const variant of variants) {
    if (bucket < variant.weight) return variant.key;
    bucket -= variant.weight;
  }
  return '';
}

export interface GregaleFlagsOptions {
  /** Public apid base URL, e.g. https://api.gregale.dev. HTTPS required. */
  apiURL: string;
  /** Loopback URL supplied by guest-init. Defaults to FAAS_WORKLOAD_IDENTITY_ENDPOINT. */
  identityEndpoint?: string;
  fetch?: typeof globalThis.fetch;
  refreshMs?: number;
  /** At most 60s. Once stale, evaluation returns the call's explicit fallback. */
  maxStaleMs?: number;
  timeoutMs?: number;
  now?: () => number;
}
type PropagatedDecision =
  | (FlagDecision & { source: 'configuration' | 'fallback'; origin: FlagDecisionOrigin })
  | (VariantFlagDecision & { source: 'configuration' | 'fallback'; origin: FlagDecisionOrigin });
type RequestFlags = { customer?: string; subject?: string; attributes: FlagAttributes; kills: Set<string>; bundle?: FlagsBundle; fresh: boolean; evidence: Map<string, AnyFlagEvidence>; inherited: Map<string, PropagatedDecision> };

/** Server-only client. Refresh is asynchronous; all checks in a request share one snapshot. */
export class GregaleFlags {
  private bundle?: FlagsBundle;
  private refreshedAt = Number.NEGATIVE_INFINITY;
  private refreshing?: Promise<void>;
  private timer?: ReturnType<typeof setInterval>;
  private readonly requests = new AsyncLocalStorage<RequestFlags>();
  private readonly fetchImpl: typeof globalThis.fetch;
  private readonly now: () => number;
  private identity?: { token: string; refreshAt: number };
  private readonly maxStaleMs: number;
  private readonly timeoutMs: number;
  private readonly refreshMs: number;
  private readonly apiURL: URL;
  private readonly eventsURL: URL;
  private readonly identityURL: URL;
  private events: QueuedFlagEvent[] = [];
  private exposures: QueuedFlagExposure[] = [];
  private identities: Array<{ anonymous_id: string; subject: string }> = [];
  private profiles: Array<{ subject: string; properties?: Record<string, string>; unset?: string[] }> = [];
  private exposed = new Map<string, number>();
  private eventsDropped = 0;
  private flushing?: Promise<void>;
  private eventTimer?: ReturnType<typeof setInterval>;

  constructor(options: GregaleFlagsOptions) {
    this.apiURL = new URL('/v1/runtime/flags', options.apiURL);
    this.eventsURL = new URL('/v1/runtime/flags/events', options.apiURL);
    if (this.apiURL.protocol !== 'https:') throw new Error('Flags API requires HTTPS');
    this.identityURL = new URL(options.identityEndpoint ?? process.env.FAAS_WORKLOAD_IDENTITY_ENDPOINT ?? '');
    if (this.identityURL.protocol !== 'http:' || !['127.0.0.1', '[::1]', 'localhost'].includes(this.identityURL.hostname)) throw new Error('Workload identity endpoint must be loopback HTTP');
    this.identityURL.searchParams.set('audience', 'gregale:flags');
    this.fetchImpl = options.fetch ?? globalThis.fetch;
    this.now = options.now ?? Date.now;
    this.maxStaleMs = options.maxStaleMs ?? 60_000;
    this.refreshMs = options.refreshMs ?? 15_000;
    this.timeoutMs = options.timeoutMs ?? 2000;
    if (!(this.maxStaleMs > 0 && this.maxStaleMs <= 60_000 && this.refreshMs > 0 && this.refreshMs <= this.maxStaleMs && this.timeoutMs > 0 && this.timeoutMs <= 10_000)) throw new Error('Invalid Flags refresh or timeout bounds');
  }
  async start(): Promise<void> {
    // Application startup remains available with explicit fallback behavior.
    await this.refresh().catch(() => {});
    if (!this.timer) { this.timer = setInterval(() => { void this.refresh().catch(() => {}); }, this.refreshMs); this.timer.unref(); }
    if (!this.eventTimer) { this.eventTimer = setInterval(() => { void this.flush().catch(() => {}); }, EVENT_FLUSH_MS); this.eventTimer.unref(); }
  }
  /** Stops background refresh and event delivery; call flush() first to send queued events. */
  close(): void {
    if (this.timer) clearInterval(this.timer);
    if (this.eventTimer) clearInterval(this.eventTimer);
    this.timer = undefined; this.eventTimer = undefined;
  }
  refresh(): Promise<void> {
    if (this.refreshing) return this.refreshing;
    this.refreshing = this.load().finally(() => { this.refreshing = undefined; });
    return this.refreshing;
  }
  private async load(): Promise<void> {
    const token = await this.identityToken();
    const signal = AbortSignal.timeout(this.timeoutMs);
    const response = await this.fetchImpl(this.apiURL, { signal, redirect: 'error', cache: 'no-store', headers: { Authorization: `Bearer ${token}`, 'X-Faas-Flags-Capabilities': GREGALE_FLAG_SDK_CAPABILITIES } });
    if (response.status === 401) this.identity = undefined;
    if (!response.ok) throw new Error(`Flags refresh failed (${response.status})`);
    // Configuration is bounded to 256 KiB; the runtime envelope adds scope/version.
    const next = validateBundle(await boundedJSON(response, 262_144 + 1024));
    if (this.bundle && (next.environment_id !== this.bundle.environment_id || next.version < this.bundle.version)) throw new Error('Flags configuration scope or version regressed');
    this.bundle = next;
    this.refreshedAt = this.now();
  }
  /** The workload identity token, reused until shortly before it expires. Its fetch has
   * its own budget (IDENTITY_TIMEOUT_MS): guest-init may take up to 4 s to get a token
   * from the host on a cold instance. */
  private async identityToken(): Promise<string> {
    const now = this.now();
    if (this.identity && now < this.identity.refreshAt) return this.identity.token;
    const signal = AbortSignal.timeout(Math.max(this.timeoutMs, IDENTITY_TIMEOUT_MS));
    const identity = await this.fetchImpl(this.identityURL, { signal, redirect: 'error', cache: 'no-store' });
    if (!identity.ok) throw new Error('Flags workload identity unavailable');
    const token = await boundedJSON(identity, 16_384) as { access_token?: string; expires_in?: number };
    if (typeof token.access_token !== 'string' || !token.access_token || token.access_token.length > 8192) throw new Error('Invalid workload identity');
    this.identity = undefined;
    const expiresIn = token.expires_in;
    if (typeof expiresIn === 'number' && Number.isSafeInteger(expiresIn) && expiresIn > 0 && expiresIn <= IDENTITY_CACHE_MAX_S) {
      const lifetimeMs = expiresIn * 1000;
      this.identity = { token: token.access_token, refreshAt: now + Math.max(lifetimeMs - 60_000, lifetimeMs / 2) };
    }
    return token.access_token;
  }
  /** Records an event for this request's verified customer, for experiments (ADR
   * 20261115163113) and product analytics (ADR 20261117084505). The event carries the
   * request's subject and every flag decision the request has made so far. Call within
   * runRequest. Returns false, and counts the event in droppedEvents(), when there is no
   * verified customer, the name, value, properties or subject are invalid, or the local
   * queue is full. Events are sent in batches every 5 s; await flush() before exit. */
  track(name: string, options: FlagTrackOptions = {}): boolean {
    const request = this.requests.getStore();
    const value = options.value ?? 0;
    const subject = options.subject ?? request?.subject;
    if (!request?.customer || !EVENT_NAME.test(name) || !Number.isSafeInteger(value) || Math.abs(value) > EVENT_MAX_ABS_VALUE ||
      !validEventProperties(options.properties) || (subject !== undefined && !validFlagSubjectID(subject)) || this.events.length >= EVENT_QUEUE_MAX) {
      this.eventsDropped += 1;
      return false;
    }
    const event: QueuedFlagEvent = { name, customer_id: request.customer, at: new Date(this.now()).toISOString() };
    if (value !== 0) event.value = value;
    if (subject !== undefined) event.subject = subject;
    if (options.properties && Object.keys(options.properties).length > 0) event.properties = { ...options.properties };
    const flags: Record<string, string> = {};
    for (const [key, decision] of request.evidence) {
      if (Object.keys(flags).length >= EVENT_MAX_FLAGS) break;
      flags[key] = String(decision.value);
    }
    if (Object.keys(flags).length > 0) event.flags = flags;
    this.events.push(event);
    if (this.events.length >= EVENT_BATCH) void this.flush().catch(() => {});
    return true;
  }
  /** Queues one subject exposure, at most once an hour per flag, customer, subject and variant. */
  private recordExposure(d: VariantFlagDecision, customer: string, subject: string): void {
    const now = this.now();
    const dedupeKey = `${d.flag}\0${customer}\0${subject}\0${d.value}`;
    const seen = this.exposed.get(dedupeKey);
    if (seen !== undefined && now - seen < EXPOSURE_DEDUPE_MS) return;
    if (this.exposed.size >= EXPOSURE_DEDUPE_MAX) this.exposed.clear();
    if (this.exposures.length >= EXPOSURE_QUEUE_MAX) { this.eventsDropped += 1; return; }
    this.exposed.set(dedupeKey, now);
    this.exposures.push({ flag: d.flag, rule_id: d.rule_id ?? '', variant: d.value, customer_id: customer, subject, at: new Date(now).toISOString() });
    if (this.exposures.length >= EXPOSURE_BATCH) void this.flush().catch(() => {});
  }
  /** Says the anonymous identifier anonymousId (for example one your front end kept
   * before sign-in) is the user subject (ADR-20261220100138). Product analytics then counts
   * the anonymous identifier's events, past and future, as the user's; experiments are not
   * affected. Only hashes of both are stored. Returns false, and counts it in
   * droppedEvents(), when either identifier is invalid or the local queue is full. Sent with
   * the next event batch. */
  identify(anonymousId: string, subject: string): boolean {
    if (!validFlagSubjectID(anonymousId) || !validFlagSubjectID(subject) || this.identities.length >= EVENT_QUEUE_MAX) {
      this.eventsDropped += 1;
      return false;
    }
    this.identities.push({ anonymous_id: anonymousId, subject });
    if (this.identities.length >= EVENT_BATCH) void this.flush().catch(() => {});
    return true;
  }
  /** Sets values on a user's profile and removes the unset keys; other keys keep their
   * values (ADR-20261220100138). A profile holds up to 10 current string values, such as
   * plan or company, that product analytics filters subject queries by (profile.plan) and
   * breaks them down by (profile:plan). Keys and values follow event properties; only a hash
   * of subject is stored. Returns false, and counts it in droppedEvents(), when the subject,
   * a key or a value is invalid, when nothing is set or unset, or when the local queue is
   * full. Sent with the next event batch. */
  setProfile(subject: string, properties: Record<string, string> = {}, unset: string[] = []): boolean {
    const keys = Object.keys(properties).length;
    if (!validFlagSubjectID(subject) || !validEventProperties(properties) || unset.length > EVENT_MAX_PROPERTIES ||
      !unset.every((k) => EVENT_PROPERTY_KEY.test(k)) || keys + unset.length === 0 || this.profiles.length >= EVENT_QUEUE_MAX) {
      this.eventsDropped += 1;
      return false;
    }
    const change: { subject: string; properties?: Record<string, string>; unset?: string[] } = { subject };
    if (keys > 0) change.properties = { ...properties };
    if (unset.length > 0) change.unset = [...unset];
    this.profiles.push(change);
    if (this.profiles.length >= EVENT_BATCH) void this.flush().catch(() => {});
    return true;
  }
  /** Events dropped locally or refused by the API since this client started. */
  droppedEvents(): number { return this.eventsDropped; }
  /** Sends queued events now. A failed batch is dropped and counted, never retried forever. */
  flush(): Promise<void> {
    if (this.flushing) return this.flushing;
    this.flushing = this.sendEvents().finally(() => { this.flushing = undefined; });
    return this.flushing;
  }
  private async sendEvents(): Promise<void> {
    while (this.events.length > 0 || this.exposures.length > 0 || this.identities.length > 0 || this.profiles.length > 0) {
      const batch = this.events.splice(0, EVENT_BATCH);
      const exposures = this.exposures.splice(0, EXPOSURE_BATCH);
      const identities = this.identities.splice(0, EVENT_BATCH);
      const body: Record<string, unknown> = { events: batch };
      if (exposures.length > 0) body.exposures = exposures;
      if (identities.length > 0) body.identities = identities;
      const profiles = this.profiles.splice(0, EVENT_BATCH);
      if (profiles.length > 0) body.profiles = profiles;
      try {
        const token = await this.identityToken();
        const signal = AbortSignal.timeout(this.timeoutMs);
        const response = await this.fetchImpl(this.eventsURL, {
          method: 'POST', signal, redirect: 'error', cache: 'no-store',
          headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json', 'X-Faas-Flags-Capabilities': GREGALE_FLAG_SDK_CAPABILITIES },
          body: JSON.stringify(body),
        });
        if (response.status === 401) this.identity = undefined;
        if (!response.ok) { this.eventsDropped += batch.length; continue; }
        const result = await boundedJSON(response, 16_384) as { accepted?: number };
        if (typeof result.accepted === 'number' && result.accepted < batch.length) this.eventsDropped += batch.length - result.accepted;
      } catch {
        this.eventsDropped += batch.length;
      }
    }
  }
  /** Call only on requests delivered by Gregale's gateway, which replaces reserved headers.
   * Refresh on resume when stale; a bounded refresh failure uses explicit fallbacks. */
  async runRequest<T>(headers: FlagRequestHeaders, handler: () => T | Promise<T>): Promise<T> {
    const age = this.now() - this.refreshedAt;
    if (!this.bundle || age < 0 || age > this.maxStaleMs) await this.refresh().catch(() => {});
    const currentAge = this.now() - this.refreshedAt;
    const normalized = headers instanceof Headers || Array.isArray(headers) ? new Headers(headers) : new Headers(
      Object.entries(headers).filter((entry): entry is [string, string | string[]] => entry[1] !== undefined).map(([key, value]): [string, string] => [key, Array.isArray(value) ? value.join(', ') : value]));
    const rawCustomer = normalized.get(GREGALE_FLAG_CONTEXT_HEADER) ?? '';
    const decodedPropagation = decodePropagationHeader(normalized.get(GREGALE_FLAG_PROPAGATION_HEADER));
    const propagated = decodedPropagation && rawCustomer && rawCustomer.toLowerCase() !== decodedPropagation.customer_id
      ? undefined
      : decodedPropagation;
    const customer = propagated?.customer_id ?? (CUSTOMER_ID.test(rawCustomer) ? rawCustomer : undefined);
    const attributes: FlagAttributes = {};
    const country = normalized.get(GREGALE_CLIENT_COUNTRY_HEADER) ?? '';
    if (/^[A-Z]{2}$/.test(country)) attributes['gregale.country'] = country;
    const uaFamily = normalized.get(GREGALE_CLIENT_UA_FAMILY_HEADER) ?? '';
    if (FLAG_KEY.test(uaFamily)) attributes['gregale.ua_family'] = uaFamily;
    const cohorts = normalized.get(GREGALE_FLAG_COHORTS_HEADER) ?? '';
    if (parseFlagCohorts(cohorts)) attributes['gregale.cohort'] = cohorts;
    const tenantPlan = normalized.get(GREGALE_FLAG_TENANT_PLAN_HEADER) ?? '';
    if (TENANT_PLAN.test(tenantPlan)) attributes['gregale.tenant_plan'] = tenantPlan;
    const request: RequestFlags = {
      customer, attributes, kills: parseFlagKills(normalized.get(GREGALE_FLAG_KILLS_HEADER)), bundle: this.bundle,
      fresh: !!this.bundle && currentAge >= 0 && currentAge <= this.maxStaleMs,
      evidence: new Map(), inherited: propagated?.decisions ?? new Map(),
    };
    return this.requests.run(request, handler);
  }
  /** Bind an opaque end-user ID after application authentication, within runRequest. */
  withSubject<T>(subjectID: string, handler: () => T | Promise<T>): Promise<T> {
    const request = this.requests.getStore();
    if (!request) throw new Error('Subject context requires runRequest');
    if (!validFlagSubjectID(subjectID)) throw new Error('Invalid opaque subject ID');
    return this.requests.run({ ...request, subject: subjectID }, async () => await handler());
  }
  /** Bind application attributes (app.<name>) after authenticating the user, within runRequest.
   * Names are lowercase identifiers; invalid values are dropped and read as missing. */
  withAttributes<T>(attributes: Record<string, string>, handler: () => T | Promise<T>): Promise<T> {
    const request = this.requests.getStore();
    if (!request) throw new Error('Attribute context requires runRequest');
    const next: FlagAttributes = { ...request.attributes };
    let count = Object.keys(next).filter(name => name.startsWith('app.')).length;
    for (const [name, value] of Object.entries(attributes)) {
      if (!APP_ATTRIBUTE_NAME.test(name)) throw new Error(`Invalid flag attribute name ${name}`);
      if (!(`app.${name}` in next)) count += 1;
      if (count > MAX_APP_ATTRIBUTES) throw new Error(`At most ${MAX_APP_ATTRIBUTES} application attributes per request`);
      if (validFlagAttributeValue(value)) next[`app.${name}`] = value; else delete next[`app.${name}`];
    }
    return this.requests.run({ ...request, attributes: next }, async () => await handler());
  }
  boolean(key: string, fallback: boolean): FlagDecision {
    const r = this.requests.getStore();
    if (!r) throw new Error('Flag checks require runRequest');
    const prior = r.evidence.get(key);
    if (prior) return typeof prior.value === 'boolean' ? { ...prior } : { flag: key, value: fallback, config_version: prior.config_version, reason: 'type_mismatch', source: 'fallback' };
    if (r.kills.has(key) || (r.fresh && r.bundle?.flags.find(f => f.key === key)?.killed === true)) {
      const d: FlagDecision = { flag: key, value: fallback, config_version: r.bundle?.version ?? 0, reason: 'killed', source: 'fallback' };
      if (r.evidence.size < 32) r.evidence.set(key, { ...d, used: false });
      return d;
    }
    const inherited = r.inherited.get(key);
    if (inherited) {
      const d: FlagDecision = typeof inherited.value === 'boolean'
        ? { ...inherited, source: 'inherited', inherited_from: { ...inherited.origin } }
        : { flag: key, value: fallback, config_version: r.bundle?.version ?? inherited.config_version, reason: 'type_mismatch', source: 'fallback' };
      if (r.evidence.size < 32) r.evidence.set(key, { ...d, used: false });
      return { ...d };
    }
    const d: FlagDecision = r.fresh && r.bundle ? evaluateFlag(r.bundle, key, r.customer, fallback, r.subject, r.attributes, r.kills) : { flag: key, value: fallback, config_version: r.bundle?.version ?? 0, reason: 'configuration_stale', source: 'fallback' };
    if (r.evidence.size < 32) r.evidence.set(key, { ...d, used: false });
    return d;
  }
  variant(key: string, fallback: string): VariantFlagDecision {
    const r = this.requests.getStore();
    if (!r) throw new Error('Flag checks require runRequest');
    const prior = r.evidence.get(key);
    if (prior) return typeof prior.value === 'string' ? { ...prior, type: 'variant' } : { flag: key, type: 'variant', value: fallback, config_version: prior.config_version, reason: 'type_mismatch', source: 'fallback' };
    if (r.kills.has(key) || (r.fresh && r.bundle?.flags.find(f => f.key === key)?.killed === true)) {
      const d: VariantFlagDecision = { flag: key, type: 'variant', value: fallback, config_version: r.bundle?.version ?? 0, reason: 'killed', source: 'fallback' };
      if (r.evidence.size < 32) r.evidence.set(key, { ...d, used: false });
      return d;
    }
    const inherited = r.inherited.get(key);
    if (inherited) {
      const d: VariantFlagDecision = typeof inherited.value === 'string'
        ? { ...inherited, type: 'variant', source: 'inherited', inherited_from: { ...inherited.origin } }
        : { flag: key, type: 'variant', value: fallback, config_version: r.bundle?.version ?? inherited.config_version, reason: 'type_mismatch', source: 'fallback' };
      if (r.evidence.size < 32) r.evidence.set(key, { ...d, used: false });
      return { ...d };
    }
    const d: VariantFlagDecision = r.fresh && r.bundle ? evaluateVariant(r.bundle, key, r.customer, fallback, r.subject, r.attributes, r.kills) : { flag: key, type: 'variant', value: fallback, config_version: r.bundle?.version ?? 0, reason: 'configuration_stale', source: 'fallback' };
    if (r.evidence.size < 32) r.evidence.set(key, { ...d, used: false });
    if (d.reason === 'rule_match' && r.customer && r.subject && r.bundle) {
      const rule = (r.bundle.flags.find(f => f.key === key) as VariantFeatureFlag | undefined)?.rules.find(x => x.id === d.rule_id);
      if (rule?.experiment?.unit === 'subject') this.recordExposure(d, r.customer, r.subject);
    }
    return d;
  }
  /** Mark at the point the selected application path is entered. */
  used(key: string): void {
    const request = this.requests.getStore();
    const d = request?.evidence.get(key);
    // Evidence overflow must not interrupt the application's selected behavior.
    if (!d && request && request.evidence.size >= 32) return;
    if (!d) throw new Error('Flag must be evaluated before marking exposure');
    d.used = true;
  }
  evidence(): AnyFlagEvidence[] { return [...(this.requests.getStore()?.evidence.values() ?? [])].map(d => ({ ...d })); }
  /** Put on the app response before headers are sent; the gateway consumes and removes it. */
  responseEvidence(): string { return Buffer.from(JSON.stringify(this.evidence())).toString('base64url'); }
  /**
   * Build a bounded context for createGregaleFetch. Only explicitly used
   * decisions from this request are eligible for managed-service propagation.
   */
  propagationHeader(): string | undefined {
    const request = this.requests.getStore();
    if (!request?.customer) return undefined;
    const appID = process.env.FAAS_APP_ID ?? '';
    const decisions: PropagatedDecision[] = [];
    for (const evidence of request.evidence.values()) {
      if (!evidence.used) continue;
      const inherited = evidence.source === 'inherited' ? evidence.inherited_from : undefined;
      const origin = inherited ?? (UUID.test(appID) && request.bundle && UUID.test(request.bundle.environment_id)
        ? { app_id: appID, environment_id: request.bundle.environment_id }
        : undefined);
      if (!origin) continue;
      const source = evidence.source === 'inherited'
        ? (isFallbackReason(evidence.reason) ? 'fallback' : 'configuration')
        : evidence.source;
      const { used: _used, source: _source, inherited_from: _inheritedFrom, ...decision } = evidence;
      decisions.push({ ...decision, source, origin } as PropagatedDecision);
    }
    if (decisions.length === 0) return undefined;
    decisions.sort((a, b) => a.flag.localeCompare(b.flag));
    const encoded = Buffer.from(JSON.stringify({ version: 1, customer_id: request.customer, decisions })).toString('base64url');
    return Buffer.byteLength(Buffer.from(encoded, 'base64url')) <= MAX_PROPAGATION_CONTEXT_BYTES && encoded.length <= MAX_PROPAGATION_CONTEXT_HEADER_BYTES
      ? encoded
      : undefined;
  }
}

const MAX_PROPAGATION_CONTEXT_BYTES = 8 * 1024;
const MAX_PROPAGATION_CONTEXT_HEADER_BYTES = 12 * 1024;

function isFallbackReason(reason: string): boolean {
  return reason === 'flag_missing' || reason === 'configuration_stale' || reason === 'type_mismatch' || reason === 'killed';
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function hasOnlyKeys(value: Record<string, unknown>, allowed: string[]): boolean {
  return Object.keys(value).every(key => allowed.includes(key));
}

function decodePropagationHeader(value: string | null): { customer_id: string; decisions: Map<string, PropagatedDecision> } | undefined {
  if (!value || value.length > MAX_PROPAGATION_CONTEXT_HEADER_BYTES) return undefined;
  try {
    const raw = Buffer.from(value, 'base64url');
    if (raw.length === 0 || raw.length > MAX_PROPAGATION_CONTEXT_BYTES || raw.toString('base64url') !== value) return undefined;
    const envelope: unknown = JSON.parse(raw.toString('utf8'));
    if (!isRecord(envelope) || !hasOnlyKeys(envelope, ['version', 'customer_id', 'decisions']) || envelope.version !== 1 || typeof envelope.customer_id !== 'string' || !UUID.test(envelope.customer_id) || !Array.isArray(envelope.decisions) || envelope.decisions.length === 0 || envelope.decisions.length > 32) return undefined;
    const decisions = new Map<string, PropagatedDecision>();
    const reasons = new Set(['flag_missing', 'default', 'disabled', 'customer_missing', 'subject_missing', 'rule_match', 'configuration_stale', 'type_mismatch', 'killed', 'holdout']);
    const decisionKeys = ['flag', 'value', 'type', 'config_version', 'rule_id', 'reason', 'bucket', 'rollout_bucket', 'source', 'origin'];
    for (const rawDecision of envelope.decisions) {
      if (!isRecord(rawDecision) || !hasOnlyKeys(rawDecision, decisionKeys)) return undefined;
      const d = rawDecision;
      if (typeof d.flag !== 'string' || !FLAG_KEY.test(d.flag) || decisions.has(d.flag) || !Number.isSafeInteger(d.config_version) || (d.config_version as number) < 0 || !Number.isSafeInteger(d.config_version) || (d.config_version as number) > Number.MAX_SAFE_INTEGER || typeof d.reason !== 'string' || !reasons.has(d.reason) || (d.source !== 'configuration' && d.source !== 'fallback')) return undefined;
      const isVariant = d.type === 'variant';
      if (d.type !== undefined && d.type !== 'boolean' && !isVariant) return undefined;
      if (isVariant ? typeof d.value !== 'string' || !FLAG_KEY.test(d.value) : typeof d.value !== 'boolean') return undefined;
      if (d.rule_id !== undefined && (typeof d.rule_id !== 'string' || !FLAG_KEY.test(d.rule_id))) return undefined;
      for (const bucket of [d.bucket, d.rollout_bucket]) if (bucket !== undefined && (!Number.isInteger(bucket) || (bucket as number) < 0 || (bucket as number) >= 10000)) return undefined;
      const fallbackReason = isFallbackReason(d.reason);
      if ((d.source === 'fallback') !== fallbackReason) return undefined;
      if (d.reason === 'rule_match' ? typeof d.rule_id !== 'string'
        : d.reason === 'holdout' ? typeof d.rule_id !== 'string' || d.bucket !== undefined || d.rollout_bucket !== undefined
          : d.rule_id !== undefined || d.bucket !== undefined || d.rollout_bucket !== undefined) return undefined;
      if (!isRecord(d.origin) || !hasOnlyKeys(d.origin, ['app_id', 'environment_id']) || typeof d.origin.app_id !== 'string' || !UUID.test(d.origin.app_id) || typeof d.origin.environment_id !== 'string' || !UUID.test(d.origin.environment_id)) return undefined;
      const { origin: rawOrigin, ...decision } = d;
      decisions.set(d.flag, { ...decision, origin: rawOrigin } as unknown as PropagatedDecision);
    }
    return { customer_id: envelope.customer_id.toLowerCase(), decisions };
  } catch {
    return undefined;
  }
}

async function boundedJSON(response: Response, max: number): Promise<unknown> {
  if (!response.body) throw new Error('Missing Flags response body');
  const reader = response.body.getReader(); const chunks: Uint8Array[] = []; let size = 0;
  try {
    for (;;) { const { value, done } = await reader.read(); if (done) break; size += value.length; if (size > max) throw new Error('Flags response too large'); chunks.push(value); }
    return JSON.parse(Buffer.concat(chunks).toString('utf8')) as unknown;
  } finally { await reader.cancel(); }
}
function validateBundle(raw: unknown): FlagsBundle {
  const b = raw as FlagsBundle;
  const key = (v: unknown): v is string => typeof v === 'string' && /^[a-z][a-z0-9_-]{0,63}$/.test(v);
  const ids = (v: unknown): v is string[] => Array.isArray(v) && v.length <= 1000 && v.every(id => typeof id === 'string' && CUSTOMER_ID.test(id)) && new Set(v).size === v.length;
  if (!b || typeof b.environment_id !== 'string' || !CUSTOMER_ID.test(b.environment_id) || !Number.isSafeInteger(b.version) || b.version < 0 || !Array.isArray(b.flags) || b.flags.length > 100 || !b.groups || typeof b.groups !== 'object' || Array.isArray(b.groups) || Object.keys(b.groups).length > 100) throw new Error('Invalid Flags bundle');
  for (const [name, members] of Object.entries(b.groups)) if (!key(name) || !ids(members)) throw new Error('Invalid Flags group');
  const seed = (v: unknown): v is string => typeof v === 'string' && v.length >= 1 && v.length <= 128;
  if (b.holdout !== undefined && (!b.holdout || !seed(b.holdout.seed) || !Number.isInteger(b.holdout.basis_points) || b.holdout.basis_points < 0 || b.holdout.basis_points > 2000)) throw new Error('Invalid Flags holdout');
  if (b.layers !== undefined && (!Array.isArray(b.layers) || b.layers.length > 10 || !b.layers.every(l => key(l?.key) && seed(l.seed)) || new Set(b.layers.map(l => l.key)).size !== b.layers.length)) throw new Error('Invalid Flags layers');
  const keys = new Set<string>();
  for (const f of b.flags) {
    const isVariant = f.type === 'variant';
    if (!key(f.key) || keys.has(f.key) || (f.type !== undefined && f.type !== 'boolean' && !isVariant) || typeof f.enabled !== 'boolean' || (f.killed !== undefined && typeof f.killed !== 'boolean') || (isVariant ? typeof f.default !== 'string' : typeof f.default !== 'boolean') || typeof f.seed !== 'string' || !f.seed || f.seed.length > 128 || f.seed.includes('\0') || !Array.isArray(f.rules) || f.rules.length > 32) throw new Error('Invalid Flags definition');
    keys.add(f.key); const rules = new Set<string>();
    const variantKeys = new Set<string>();
    if (isVariant) {
      if (!Array.isArray(f.variants) || f.variants.length < 2 || f.variants.length > 16) throw new Error('Invalid Flags variants');
      let totalWeight = 0;
      for (const variant of f.variants) {
        if (!key(variant.key) || variantKeys.has(variant.key) || !Number.isInteger(variant.weight) || variant.weight < 0 || variant.weight > 10000) throw new Error('Invalid Flags variant');
        variantKeys.add(variant.key); totalWeight += variant.weight;
      }
      if (totalWeight !== 10000 || !variantKeys.has(f.default)) throw new Error('Invalid Flags variant weights or default');
    } else if ('variants' in f) throw new Error('Boolean flag cannot define variants');
    for (const r of f.rules) {
      const validRuleValue = isVariant ? (r.value === undefined || (typeof r.value === 'string' && variantKeys.has(r.value))) : typeof r.value === 'boolean';
      const validSubjects = (value: unknown): value is string[] => Array.isArray(value) && value.length >= 1 && value.length <= 1000 && value.every(validFlagSubjectID) && new Set(value).size === value.length;
      const tenantScoped = !!r.customers?.length || !!r.group;
      const validConditions = r.attributes === undefined || (Array.isArray(r.attributes) && r.attributes.length >= 1 && r.attributes.length <= 8 && r.attributes.every(c =>
        typeof c?.attribute === 'string' && ATTRIBUTE_NAME.test(c.attribute) && ['in', 'not_in', 'ends_with'].includes(c.op) && (c.op !== 'ends_with' || c.attribute.startsWith('app.')) &&
        Array.isArray(c.values) && c.values.length >= 1 && c.values.length <= 100 && c.values.every(validFlagAttributeValue) && new Set(c.values).size === c.values.length));
      if (!key(r.id) || rules.has(r.id) || !validRuleValue || (r.customers !== undefined && !ids(r.customers)) || (r.group !== undefined && (!key(r.group) || !Object.hasOwn(b.groups, r.group))) || (r.subjects !== undefined && !validSubjects(r.subjects)) || (r.rollout_unit !== undefined && r.rollout_unit !== 'customer' && r.rollout_unit !== 'subject') || (r.rollout_unit !== undefined && r.rollout === undefined) || ((!!r.subjects?.length || r.rollout_unit === 'subject') && !tenantScoped) || (r.rollout !== undefined && (!Number.isInteger(r.rollout) || r.rollout < 0 || r.rollout > 10000)) || !validConditions || (!r.customers?.length && !r.group && !r.subjects?.length && !r.attributes?.length && r.rollout === undefined)) throw new Error('Invalid Flags rule');
      const x = (r as VariantFlagRule).experiment;
      if (x !== undefined && (!isVariant || r.value !== undefined || !x || typeof x.key !== 'string' || !/^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$/.test(x.key) || !variantKeys.has(x.control) ||
        (x.unit !== 'customer' && x.unit !== 'subject') || (x.unit === 'subject') !== (r.rollout_unit === 'subject') ||
        (x.layer === undefined ? (x.from !== undefined && x.from !== 0) || (x.to !== undefined && x.to !== 0) :
          !b.layers?.some(l => l.key === x.layer) || !Number.isInteger(x.from ?? 0) || !Number.isInteger(x.to) || (x.from ?? 0) < 0 || (x.from ?? 0) >= (x.to ?? 0) || (x.to ?? 0) > 10000))) throw new Error('Invalid Flags rule experiment');
      rules.add(r.id);
    }
  }
  return b;
}
