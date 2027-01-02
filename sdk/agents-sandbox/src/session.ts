// A Gregale sandbox session as an OpenAI Agents SDK SandboxSession
// (ADR-20261027090013 §8). Every call goes to the session's VM through the
// Gregale data plane, with a session token re-minted from the API key as it
// nears expiry; the token is never part of the session's state.

import { randomBytes } from 'node:crypto';
import { DesktopRuns } from './desktop-runs.js';
import { readFile as readLocalFile, readdir, stat as statLocal } from 'node:fs/promises';
import { join as joinLocal } from 'node:path';
import { applyDiff, type Editor, type ToolOutputImage } from '@openai/agents-core';
import {
  Manifest,
  SandboxError,
  SandboxLifecycleError,
  SandboxUnsupportedFeatureError,
  type Entry,
  type ExecCommandArgs,
  type ExposedPortEndpoint,
  type ListDirectoryArgs,
  type MaterializeEntryArgs,
  type ReadFileArgs,
  type SandboxDirectoryEntry,
  type SandboxExecResult,
  type SandboxSession,
  type SandboxSessionState,
  type ViewImageArgs,
  type WorkspaceArchiveData,
  type WriteStdinArgs,
} from '@openai/agents-core/sandbox';
import { GregaleApiError, type SandboxApi, type SandboxPortView, type SandboxView } from './api.js';
import { packageRulesWire, type GregalePackageRules, type GregaleSandboxCredential } from './client.js';
import { browserRecording, type BrowserRecordingView, type GregaleBrowserRecording, type GregaleRecordingEvent } from './recording.js';
import { checkpoint as checkpointOf, type CheckpointView, type GregaleCheckpoint } from './storage.js';
import { gzipped, tar, type TarEntry } from './tar.js';

/** The workspace every Gregale session has. */
export const WORKSPACE_ROOT = '/workspace';

/**
 * One browser action (ADR-20261128180713 §3): `kind` and the fields it
 * takes. `text` is typed and never shown back.
 */
export type GregaleBrowserAction = {
  kind:
    | 'navigate'
    | 'click'
    | 'type'
    | 'press'
    | 'scroll'
    | 'back'
    | 'snapshot'
    | 'select'
    | 'hover'
    | 'wait'
    | 'upload'
    | 'tab_open'
    | 'tab_switch'
    | 'tab_close'
    | 'network'
    | 'console'
    | 'network_body'
    | 'har'
    | 'storage_state_import'
    | 'storage_state_export'
    | 'pdf'
    | 'extract'
    | 'drag'
    | 'check'
    | 'request_help'
    | 'type_secret';
  url?: string;
  ref?: number;
  /**
   * A CSS selector naming the element in place of `ref` (its first rendered
   * match), on click, hover, type, select, upload, drag and check; or what a
   * `waitFor: 'selector'` waits for (ADR-20261211201414 §1, §5).
   */
  selector?: string;
  /** A click's mouse button; `left` by default (ADR-20261211201414 §2). */
  button?: 'left' | 'middle' | 'right';
  /** A click's count: 2 double-clicks; 1 by default (ADR-20261211201414 §2). */
  clickCount?: number;
  /** A drag's target: a ref from the last snapshot, or a CSS selector (ADR-20261211201414 §3). */
  toRef?: number;
  toSelector?: string;
  /** The state a check sets: true ticks, false unticks (ADR-20261211201414 §4). */
  checked?: boolean;
  /**
   * Why a request_help asks the account holder to help in the live view
   * (ADR-20261202083459 amendment 1).
   */
  reason?: 'payment' | 'sign_in' | 'verification_code' | 'captcha' | 'confirmation' | 'other';
  /**
   * The typed credential (`use: 'type'`) a type_secret types into its ref or
   * selector; the value is never sent or returned (ADR-20261202083459
   * amendment 2).
   */
  name?: string;
  text?: string;
  submit?: boolean;
  key?: string;
  direction?: 'up' | 'down';
  values?: string[];
  waitFor?: 'text' | 'ref_gone' | 'url_contains' | 'load' | 'ms' | 'selector' | 'network_idle';
  waitMs?: number;
  paths?: string[];
  tab?: number;
  maxChars?: number;
  screenshot?: boolean;
  /**
   * With `screenshot`: the whole page, not the viewport (ADR-20261208072512
   * §1); each side at most 16384 px, the JPEG within 1 MiB.
   */
  fullPage?: boolean;
  /** A pdf action's file and print options (ADR-20261208072512 §2). */
  pdf?: GregalePdfOptions;
  /** An extract action's model, schema and page part (ADR-20261210083758 §1). */
  extract?: GregaleExtractOptions;
  /** The capture reads' fields (ADR-20261206083500 §4). */
  limit?: number;
  after?: number;
  urlContains?: string;
  errorsOnly?: boolean;
  level?: 'all' | 'warning' | 'error';
  entry?: number;
  path?: string;
  /**
   * Answers the tab's open JavaScript dialog, or the first one the action
   * opens (ADR-20261206152828 §3): OK with `accept`, and `text` for a
   * prompt. Not on capture reads.
   */
  dialog?: { accept: boolean; text?: string };
  /**
   * The workspace file a storage state action reads or writes
   * (ADR-20261206194509 §2); `remove` deletes an imported one once read.
   */
  storageState?: { path?: string; remove?: boolean };
};

/**
 * A browser's logins in Playwright's storageState format (ADR-20261206194509
 * §1): its cookies, and the localStorage of each origin. It holds session
 * cookies: keep it like a password.
 */
export type GregaleStorageState = {
  cookies: Array<{
    name: string;
    value: string;
    domain: string;
    path: string;
    expires: number;
    httpOnly: boolean;
    secure: boolean;
    sameSite: 'Strict' | 'Lax' | 'None';
  }>;
  origins: Array<{ origin: string; localStorage: Array<{ name: string; value: string }> }>;
};

/** What a storage state import applied; expired or malformed cookies are skipped. */
export type GregaleStorageStateLoaded = { cookies: number; origins: number; skipped: number };

/** The largest storage state a session imports or exports: 4 MiB. */
const STORAGE_STATE_MAX_BYTES = 4 << 20;

// How long extract() waits for its action: the page read (an action's
// usual 120 s wait), the model's answer (pkg/api's
// SandboxBrowserExtractTimeoutSec, 120 s) and agentd's slack.
const EXTRACT_TIMEOUT_MS = 120_000 + 120_000 + 30_000;

/**
 * A JavaScript dialog a page action's result reports (ADR-20261206152828
 * §4): `result.dialogs` lists those that opened during the action, and
 * `result.dialog_open` is one still open on the action's tab.
 */
export type GregaleBrowserDialog = {
  type: 'alert' | 'confirm' | 'prompt' | 'beforeunload';
  message: string;
  url?: string;
  default_prompt?: string;
  answer: 'accepted' | 'dismissed' | 'open';
  by?: 'policy' | 'action' | 'person' | 'client';
  tab?: number;
};

/** One request in a browser session's network capture; secret header values read [redacted]. */
export type GregaleNetworkEntry = {
  seq: number;
  tab?: number;
  state: 'pending' | 'done' | 'failed';
  method: string;
  url: string;
  url_truncated?: boolean;
  type?: string;
  status?: number;
  status_text?: string;
  mime_type?: string;
  error?: string;
  from_cache?: boolean;
  initiator?: string;
  started_at: string;
  duration_ms?: number;
  encoded_bytes?: number;
  request_headers?: Record<string, string>;
  response_headers?: Record<string, string>;
  request_body_bytes?: number;
  has_body?: boolean;
};

/** A page of a browser session's requests; read the next with `after: nextAfter`. */
export type GregaleNetworkPage = { entries: GregaleNetworkEntry[]; nextAfter: number; dropped: number; pending: number };

/** One console message, uncaught exception (`source: exception`) or browser log entry. */
export type GregaleConsoleEntry = {
  seq: number;
  tab?: number;
  time: string;
  level: string;
  source: 'console' | 'exception' | 'log';
  text: string;
  text_truncated?: boolean;
  url?: string;
  line?: number;
};

/** A page of a browser session's console; read the next with `after: nextAfter`. */
export type GregaleConsolePage = { entries: GregaleConsoleEntry[]; nextAfter: number; dropped: number };

/** One request's kept body: text, or base64 when `encoding` says so. */
/**
 * A browser request rule (ADR-20261214102716): `url` is a glob over the whole
 * URL (`**` anything, `*` anything but `/`); `resourceTypes` and `methods`
 * narrow it. `block` fails the request, `modify` changes its headers or URL,
 * `mock` answers it in the browser (only for hosts the session's network
 * allows). A secret header (Authorization, Cookie, ...) takes only a
 * brokered credential's placeholder.
 */
export type GregaleRequestRule = {
  id: string;
  url?: string;
  resourceTypes?: string[];
  methods?: string[];
} & (
  | { action: 'block' }
  | { action: 'modify'; setHeaders?: Record<string, string>; removeHeaders?: string[]; redirectUrl?: string }
  | { action: 'mock'; status?: number; headers?: Record<string, string>; body?: string; bodyBase64?: string; bodyPath?: string }
);

/** A browser session's request rules and, while its browser runs, each rule's hits. */
export type GregaleRequestRules = {
  rules: GregaleRequestRule[];
  blockResourceTypes: string[];
  revision: number;
  appliedRevision: number;
  hits: { id: string; hits: number }[];
};

type RequestRuleWire = Record<string, unknown> & { id: string; action: string };

/** requestRulesWire is rules as the API takes them. */
export function requestRulesWire(rules: GregaleRequestRule[] | undefined): RequestRuleWire[] | undefined {
  if (!rules?.length) return undefined;
  return rules.map((r) => {
    const o: RequestRuleWire = { id: r.id, action: r.action };
    if (r.url !== undefined) o.url = r.url;
    if (r.resourceTypes?.length) o.resource_types = r.resourceTypes;
    if (r.methods?.length) o.methods = r.methods;
    if (r.action === 'modify') {
      if (r.setHeaders) o.set_headers = r.setHeaders;
      if (r.removeHeaders?.length) o.remove_headers = r.removeHeaders;
      if (r.redirectUrl) o.redirect_url = r.redirectUrl;
    } else if (r.action === 'mock') {
      if (r.status !== undefined) o.status = r.status;
      if (r.headers) o.headers = r.headers;
      if (r.body !== undefined) o.body = r.body;
      if (r.bodyBase64 !== undefined) o.body_base64 = r.bodyBase64;
      if (r.bodyPath !== undefined) o.body_path = r.bodyPath;
    }
    return o;
  });
}

function requestRuleFromWire(o: Record<string, any>): GregaleRequestRule {
  const base = { id: o.id, ...(o.url !== undefined ? { url: o.url } : {}),
    ...(o.resource_types ? { resourceTypes: o.resource_types } : {}), ...(o.methods ? { methods: o.methods } : {}) };
  if (o.action === 'modify') {
    return { ...base, action: 'modify', ...(o.set_headers ? { setHeaders: o.set_headers } : {}),
      ...(o.remove_headers ? { removeHeaders: o.remove_headers } : {}), ...(o.redirect_url ? { redirectUrl: o.redirect_url } : {}) };
  }
  if (o.action === 'mock') {
    return { ...base, action: 'mock', ...(o.status !== undefined ? { status: o.status } : {}), ...(o.headers ? { headers: o.headers } : {}),
      ...(o.body !== undefined ? { body: o.body } : {}), ...(o.body_base64 !== undefined ? { bodyBase64: o.body_base64 } : {}),
      ...(o.body_path !== undefined ? { bodyPath: o.body_path } : {}) };
  }
  return { ...base, action: 'block' };
}

type RequestRulesView = {
  request_rules?: Record<string, any>[];
  block_resource_types?: string[];
  revision: number;
  applied_revision: number;
  hits?: { id: string; hits: number }[];
};

function requestRulesFromView(v: RequestRulesView): GregaleRequestRules {
  return { rules: (v.request_rules ?? []).map(requestRuleFromWire), blockResourceTypes: v.block_resource_types ?? [],
    revision: v.revision, appliedRevision: v.applied_revision, hits: v.hits ?? [] };
}

export type GregaleNetworkBody = { entry: number; mimeType: string; encoding: 'text' | 'base64'; body: string; truncated: boolean };

/**
 * Print options for `pdf()` (ADR-20261208072512 §2): Playwright's
 * `page.pdf()` options. Lengths are CSS lengths such as `1cm`, `0.5in`,
 * `10mm` or `20px`.
 */
export type GregalePdfOptions = {
  /** Where to write it under /workspace; /workspace/page.pdf by default. */
  path?: string;
  format?: 'Letter' | 'Legal' | 'Tabloid' | 'Ledger' | 'A0' | 'A1' | 'A2' | 'A3' | 'A4' | 'A5' | 'A6';
  width?: string;
  height?: string;
  landscape?: boolean;
  /** 0.1 to 2. */
  scale?: number;
  printBackground?: boolean;
  /** Such as `1-5, 8, 11-13`. */
  pageRanges?: string;
  margin?: { top?: string; right?: string; bottom?: string; left?: string };
  displayHeaderFooter?: boolean;
  /** HTML; elements with class date, title, url, pageNumber or totalPages are filled in. */
  headerTemplate?: string;
  footerTemplate?: string;
  preferCSSPageSize?: boolean;
  /** Bookmarks from the headings. */
  outline?: boolean;
  /** An accessible (tagged) PDF. */
  tagged?: boolean;
};

/** A printed PDF: the workspace file, its bytes, and the kept copy's URL. */
export type GregalePdf = { path: string; bytes: number; pdfUrl: string; data: Uint8Array };

/**
 * What `extract()` asks (ADR-20261210083758 §1): a model reads the page,
 * or a CSS selector's part of it, through one of the account's AI gateway
 * integrations and answers JSON matching `schema`.
 */
export type GregaleExtractOptions = {
  /** One of the account's AI gateway integrations; its provider bills it. */
  integrationId: string;
  /** The model to ask, as the integration's provider names it. */
  model: string;
  /** The answer's JSON Schema; its top level is an object. */
  schema: Record<string, unknown>;
  /** What to extract, in words; the schema's descriptions by default. */
  instruction?: string;
  /** Read only the elements this CSS selector matches; the whole page by default. */
  selector?: string;
};

/**
 * An extraction's answer (ADR-20261210083758 §4). `data` is page content
 * a model read: it can be wrong.
 */
export type GregaleExtracted<T = unknown> = {
  data: T;
  url: string;
  title?: string;
  pageTruncated: boolean;
  integrationId: string;
  model: string;
  aiRequestId?: string;
  usage: { inputTokens: number; outputTokens: number; calls: number };
};

/** A browser action's end: the page snapshot as `result`, or why it failed. */
export type GregaleBrowserActionResult = {
  seq: number;
  kind: string;
  exitCode?: number;
  result?: unknown;
  output?: string;
  screenshotUrl?: string;
  /** Serves a pdf action's kept PDF for a day after the session ends. */
  pdfUrl?: string;
};

/** A live view link for a person, valid until `expiresAt`. */
export type GregaleLiveView = { url: string; mode: 'view' | 'control'; expiresAt: string };

type ActionResultView = {
  seq: number;
  kind: string;
  state: string;
  exit_code?: number;
  result?: unknown;
  output?: string;
  screenshot_url?: string;
  pdf_url?: string;
};

/** The pdf field of an action's body, in the API's snake case. */
/** The extract field of an action's body, in the API's snake case. */
function extractBody(e: GregaleExtractOptions | undefined): Record<string, unknown> | undefined {
  if (e === undefined) {
    return undefined;
  }
  return { integration_id: e.integrationId, model: e.model, schema: e.schema, instruction: e.instruction, selector: e.selector };
}

function pdfBody(p: GregalePdfOptions | undefined): Record<string, unknown> | undefined {
  if (p === undefined) {
    return undefined;
  }
  return {
    path: p.path,
    format: p.format,
    width: p.width,
    height: p.height,
    landscape: p.landscape,
    scale: p.scale,
    print_background: p.printBackground,
    page_ranges: p.pageRanges,
    margin: p.margin,
    display_header_footer: p.displayHeaderFooter,
    header_template: p.headerTemplate,
    footer_template: p.footerTemplate,
    prefer_css_page_size: p.preferCSSPageSize,
    outline: p.outline,
    tagged: p.tagged,
  };
}

function browserActionBody(a: GregaleBrowserAction): Record<string, unknown> {
  return {
    kind: a.kind,
    url: a.url,
    ref: a.ref,
    text: a.text,
    submit: a.submit,
    key: a.key,
    direction: a.direction,
    values: a.values,
    wait_for: a.waitFor,
    wait_ms: a.waitMs,
    paths: a.paths,
    tab: a.tab,
    max_chars: a.maxChars,
    screenshot: a.screenshot,
    full_page: a.fullPage,
    pdf: pdfBody(a.pdf),
    extract: extractBody(a.extract),
    limit: a.limit,
    after: a.after,
    url_contains: a.urlContains,
    errors_only: a.errorsOnly,
    level: a.level,
    entry: a.entry,
    path: a.path,
    dialog: a.dialog,
    storage_state: a.storageState,
    selector: a.selector,
    button: a.button,
    click_count: a.clickCount,
    to_ref: a.toRef,
    to_selector: a.toSelector,
    checked: a.checked,
    reason: a.reason,
    name: a.name,
  };
}

/** A fresh temporary workspace path for a storage state file (ADR-20261206194509 §5). */
function storageStateTemp(): string {
  return `${WORKSPACE_ROOT}/.gregale-storage-state-${randomBytes(8).toString('hex')}.json`;
}

/** The guest port the sandbox browser serves its DevTools protocol on. */
export const BROWSER_CDP_PORT = 9222;

/**
 * A running sandbox browser (ADR-20261112121456 phase 2). Connect with
 * Playwright's `chromium.connectOverCDP(cdpUrl, { headers })` or Puppeteer's
 * `connect({ browserURL: cdpUrl, headers })`. The headers carry the private
 * preview token; it is not kept in the session's state.
 */
export type GregaleBrowser = {
  cdpUrl: string;
  headers: Record<string, string>;
  tokenExpiresAt?: string;
};

/** What a Gregale session's state holds besides the SDK's own fields. */
export interface GregaleSandboxSessionState extends SandboxSessionState {
  backendId: 'gregale';
  sandboxId: string;
  apiBase: string;
  /** The manifest's environment, sent with every command. Never serialized. */
  environment?: Record<string, string>;
}

/** A server-side persisted workspace (workspace:persist). */
export type GregaleWorkspaceSnapshot = {
  snapshotId: string;
  bytes: number;
  sha256: string;
  entries: number;
  expiresAt: string;
};

export type GregaleSessionOptions = {
  /** Visibility of ports resolveExposedPort exposes; private by default. */
  portVisibility?: 'private' | 'public';
  /**
   * The only client addresses and CIDR ranges that reach the ports
   * resolveExposedPort and exposeTcpPort expose; a private port still needs
   * its token. Left out, a port keeps the list it has. A network with IPv6
   * needs its IPv6 range in the list too.
   */
  portAllowedIps?: string[];
  /** How long to wait for a session to boot; 120 s by default. */
  readyTimeoutMs?: number;
};

type ExecResponse = {
  stdout: string;
  stderr: string;
  exit_code: number;
  timed_out?: boolean;
  wall_time_s: number;
};

type ExecOutput = {
  handle: string;
  running: boolean;
  exit_code?: number;
  stdout: string | null;
  stderr: string | null;
  stdout_offset: number;
  stderr_offset: number;
};

type FileInfo = { path: string; type: 'file' | 'dir' | 'symlink' | 'other'; size: number };

/** A background command the shell tool can poll by its session ID. */
type Process = { handle: string; stdoutOffset: number; stderrOffset: number; started: number };

// A paused persistent session is live: it resumes (ADR-20261122132055).
const PAUSED_STATES = new Set(['pausing', 'paused', 'resuming']);
const LIVE_STATES = new Set(['queued', 'starting', 'ready', 'frozen', ...PAUSED_STATES]);
const PLACED_STATES = new Set(['ready', 'frozen']);
// A call's token works in these: a paused session's token names no VM, and
// the data plane resumes the session on the call (ADR-20261122132055).
const CALLABLE_STATES = new Set([...PLACED_STATES, ...PAUSED_STATES]);
const DEFAULT_YIELD_MS = 10_000;
const POLL_MS = 200;
const TOKEN_MARGIN_MS = 60_000;

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

/** A shell word, single-quoted. */
export function shellQuote(word: string): string {
  return `'${word.replaceAll("'", `'\\''`)}'`;
}

/**
 * A session's charge (ADR-20261214155209 amendment 1): basis is "included"
 * while the plan's monthly allowance covers it (amountMillicents 0) and
 * "overage" once part of it is past the allowance. billed is false until
 * sandbox billing is live; until then it is what the session would cost.
 */
export interface GregaleSessionCharge {
  amountMillicents: number;
  rateMillicentsPerGbHour: number;
  basis: string;
  billed: boolean;
}

/**
 * A session's measured use so far and its charge
 * (GregaleSandboxSession.usage, ADR-20261214155209 §1 and amendment 1).
 * Figures lag the session by up to a minute.
 */
export interface GregaleSessionUsage {
  measuredSeconds: number;
  runningSeconds: number;
  /** Paused time, frozen time included. */
  pausedSeconds: number;
  frozenSeconds: number;
  /** GiB of private memory held for an hour while running. */
  gbHours: number;
  peakMemoryMb: number;
  /** True once the session ended and its last report is in. */
  final: boolean;
  /** RFC 3339; absent before the first report. */
  updatedAt?: string;
  /** Absent from an apid older than amendment 1. */
  charge?: GregaleSessionCharge;
  /** @deprecated Read charge: the session's GB-hours at the overage rate, never billed. */
  estimate: { amountMillicents: number; rateMillicentsPerGbHour: number; basis: string; billed: boolean };
}

/** One sampling interval of a running session. */
export interface GregaleStatsSample {
  /** RFC 3339. */
  at: string;
  /** CPU time as a share of the session's vCPUs; 100 = all busy. */
  cpuPercent: number;
  /** Private memory. */
  memoryBytes: number;
  rxBytes: number;
  txBytes: number;
}

/**
 * A running session's live stats (GregaleSandboxSession.stats,
 * ADR-20261214155209 §2): samples every intervalSeconds over the last hour,
 * oldest first, and how full /workspace was at the guest's last answer.
 */
export interface GregaleSessionStats {
  state: 'running' | 'frozen';
  vcpus: number;
  memoryLimitMb: number;
  intervalSeconds: number;
  current?: GregaleStatsSample;
  history: GregaleStatsSample[];
  disk?: { usedBytes: number; totalBytes: number; at: string };
}

type StatsSampleView = { at: string; cpu_percent: number; memory_bytes: number; rx_bytes: number; tx_bytes: number };

function statsSample(s: StatsSampleView): GregaleStatsSample {
  return { at: s.at, cpuPercent: s.cpu_percent, memoryBytes: s.memory_bytes, rxBytes: s.rx_bytes, txBytes: s.tx_bytes };
}

/** A signed link to one workspace file (GregaleSandboxSession.fileLink). */
export interface GregaleFileLink {
  /** Absolute URL; it carries the link's token. */
  url: string;
  /** The file, relative to /workspace. */
  path: string;
  op: 'read' | 'write';
  /** RFC 3339. */
  expiresAt: string;
}

/**
 * A guest port's public TCP port (GregaleSandboxSession.exposeTcpPort). It is
 * open to anyone who knows the address, whatever the preview's visibility,
 * and needs no token. A paused session refuses its connections until it
 * resumes; a connection never resumes it.
 */
export interface GregaleTcpPort {
  /** The guest port. */
  port: number;
  /** Where a client connects: host and publicPort, and both as host:port. */
  host: string;
  publicPort: number;
  address: string;
}

/** Splits a host:port address; an IPv6 host comes in brackets. */
export function splitTcpAddress(address: string): { host: string; port: number } {
  const at = address.lastIndexOf(':');
  const port = Number(address.slice(at + 1));
  const host = address.slice(0, at);
  const bracketed = /^\[([^\]]+)\]$/.exec(host);
  // An IPv6 host must come in brackets, or its last group reads as the port.
  if (at <= 0 || !Number.isInteger(port) || port <= 0 || port > 65535 || (!bracketed && host.includes(':'))) {
    throw new SandboxError(`the API answered a TCP address that is not host:port: ${address}`, 'provider_error', { address });
  }
  return { host: bracketed ? bracketed[1]! : host, port };
}

/** The workspace-relative path of p, or undefined when p is outside it. */
export function workspaceRelative(p: string): string | undefined {
  let rel: string;
  if (p.startsWith('/')) {
    if (p === WORKSPACE_ROOT) return '.';
    if (!p.startsWith(`${WORKSPACE_ROOT}/`)) return undefined;
    rel = p.slice(WORKSPACE_ROOT.length + 1);
  } else {
    rel = p;
  }
  const parts: string[] = [];
  for (const part of rel.split('/')) {
    if (part === '' || part === '.') continue;
    if (part === '..') {
      if (parts.length === 0) return undefined;
      parts.pop();
    } else {
      parts.push(part);
    }
  }
  return parts.length === 0 ? '.' : parts.join('/');
}

function runAsArg(runAs: string | undefined): string | undefined {
  if (runAs === undefined || runAs === '' || runAs === 'app') return undefined;
  if (runAs === 'root') return 'root';
  throw new SandboxUnsupportedFeatureError(`Gregale sandboxes run commands as "app" or "root", not "${runAs}"`, { runAs });
}

function decode(b64: string | null | undefined): string {
  return b64 ? Buffer.from(b64, 'base64').toString('utf8') : '';
}

/** Output shortened to about maxTokens tokens, keeping its head and tail. */
function truncate(output: string, maxTokens?: number): { text: string; originalTokens?: number } {
  if (maxTokens === undefined) return { text: output };
  const bytes = Buffer.byteLength(output);
  const budget = Math.max(0, maxTokens) * 4;
  if (bytes <= budget) return { text: output };
  const half = Math.floor(budget / 2);
  const buf = Buffer.from(output);
  const head = buf.subarray(0, half).toString('utf8').replace(/�+$/, '');
  const tail = buf.subarray(bytes - half).toString('utf8').replace(/^�+/, '');
  const originalTokens = Math.ceil(bytes / 4);
  return { text: `${head}\n…${originalTokens - maxTokens} tokens truncated…\n${tail}`, originalTokens };
}

function formatExec(args: { output: string; wallSeconds: number; exitCode?: number; sessionId?: number; maxTokens?: number }): string {
  const { text, originalTokens } = truncate(args.output, args.maxTokens);
  const lines = [`Chunk ID: ${randomBytes(3).toString('hex')}`, `Wall time: ${args.wallSeconds.toFixed(4)} seconds`];
  if (args.sessionId !== undefined) lines.push(`Process running with session ID ${args.sessionId}`);
  else if (args.exitCode !== undefined) lines.push(`Process exited with code ${args.exitCode}`);
  if (originalTokens !== undefined) lines.push(`Original token count: ${originalTokens}`);
  lines.push('Output:', text);
  return lines.join('\n');
}

const MEDIA_TYPES: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
};

export class GregaleSandboxSession implements SandboxSession<GregaleSandboxSessionState> {
  readonly state: GregaleSandboxSessionState;
  readonly #api: SandboxApi;
  readonly #options: GregaleSessionOptions;
  #token?: { value: string; expires: number };
  readonly #processes = new Map<number, Process>();
  #nextProcess = 1;
  #closed = false;
  /** Set once this session asked for a resume, so a refusal ends the wait. */
  #resumeAsked = false;

  constructor(args: { state: GregaleSandboxSessionState; api: SandboxApi; options?: GregaleSessionOptions }) {
    this.state = args.state;
    this.#api = args.api;
    this.#options = args.options ?? {};
  }

  get sandboxId(): string {
    return this.state.sandboxId;
  }

  /**
   * Gregale only: hosted computer-use runs on a desktop session
   * (ADR-20261215080439). run() starts one and waits for its answer.
   */
  get desktopRuns(): DesktopRuns {
    return new DesktopRuns(this.#api, this.sandboxId);
  }

  // ---- lifecycle -------------------------------------------------------

  /** Reads the session, keeping the token its read minted. */
  async refresh(): Promise<SandboxView> {
    const view = await this.#api.control<SandboxView>('GET', `/v1/sandboxes/${this.sandboxId}`);
    if (view.token && view.token_expires_at) {
      this.#token = { value: view.token, expires: Date.parse(view.token_expires_at) };
    } else {
      this.#token = undefined;
    }
    return view;
  }

  /** Waits until the session runs on a node, or fails if it ended. */
  async waitReady(): Promise<void> {
    await this.#waitFor(PLACED_STATES);
  }

  /** Waits until a read mints a token in one of states, or fails if the session ended. */
  async #waitFor(states: Set<string>): Promise<void> {
    const deadline = Date.now() + (this.#options.readyTimeoutMs ?? 120_000);
    let delay = 250;
    for (;;) {
      const view = await this.refresh();
      if (!LIVE_STATES.has(view.state) || view.close_requested_at) {
        throw new SandboxLifecycleError(
          `Gregale sandbox ${this.sandboxId} is ${view.state}${view.outcome ? `: ${view.outcome.code}${view.outcome.message ? ` (${view.outcome.message})` : ''}` : ''}`,
          { sandboxId: this.sandboxId, state: view.state },
        );
      }
      if (states.has(view.state) && this.#token) return;
      if (this.#resumeAsked && view.state === 'paused' && !view.resume_requested_at && view.outcome) {
        // agentd refused the resume and put the session back to paused,
        // saying why (ADR-20261209094558 amendment 1).
        throw new SandboxLifecycleError(
          `Gregale sandbox ${this.sandboxId} did not resume: ${view.outcome.code}${view.outcome.message ? ` (${view.outcome.message})` : ''}`,
          { sandboxId: this.sandboxId, state: view.state, code: view.outcome.code },
        );
      }
      if (Date.now() >= deadline) {
        throw new SandboxLifecycleError(`Gregale sandbox ${this.sandboxId} did not start within ${this.#options.readyTimeoutMs ?? 120_000} ms`, {
          sandboxId: this.sandboxId,
          state: view.state,
        });
      }
      await sleep(delay);
      delay = Math.min(delay * 2, 2_000);
    }
  }

  async running(): Promise<boolean> {
    if (this.#closed) return false;
    const view = await this.refresh();
    return LIVE_STATES.has(view.state) && !PAUSED_STATES.has(view.state) && !view.close_requested_at;
  }

  /**
   * Gregale only: sets how long a persistent session stays paused before it
   * is deleted, in seconds (1 hour to 100 years); 0 goes back to the plan's.
   * A paused session's clock starts again from this call.
   */
  async setPausedRetention(seconds: number): Promise<void> {
    await this.#api.control('PATCH', `/v1/sandboxes/${this.sandboxId}`, { json: { paused_retention_s: seconds } });
  }

  /**
   * Gregale only: pauses a persistent session. Its memory and /workspace
   * are kept; client.resume() resumes it. Resolves once it is paused; false
   * when it already was. mode "filesystem" keeps the files alone: it pauses
   * faster, and processes start again on resume.
   */
  async pause(options: { mode?: 'full' | 'filesystem' } = {}): Promise<boolean> {
    const view = await this.refresh();
    if (view.kind !== 'persistent') {
      throw new SandboxUnsupportedFeatureError('only a session created with options.kind "persistent" pauses; an ephemeral one freezes on its own when idle', {
        sandboxId: this.sandboxId,
      });
    }
    if (view.state === 'paused') return false;
    await this.#api.control('POST', `/v1/sandboxes/${this.sandboxId}/pause`, { json: options.mode ? { mode: options.mode } : {} });
    this.#processes.clear();
    const timeout = this.#options.readyTimeoutMs ?? 120_000;
    const deadline = Date.now() + timeout;
    for (let delay = 250; ; delay = Math.min(delay * 2, 2_000)) {
      const now = await this.refresh();
      if (now.state === 'paused') return true;
      if (!LIVE_STATES.has(now.state)) {
        throw new SandboxLifecycleError(`Gregale sandbox ${this.sandboxId} is ${now.state}${now.outcome ? `: ${now.outcome.code}` : ''}`, {
          sandboxId: this.sandboxId,
          state: now.state,
        });
      }
      if (Date.now() >= deadline) {
        throw new SandboxLifecycleError(`Gregale sandbox ${this.sandboxId} did not pause within ${timeout} ms`, { sandboxId: this.sandboxId, state: now.state });
      }
      await sleep(delay);
    }
  }

  /**
   * Gregale only: changes the session's domain rules or brokered
   * credentials while it lives (ADR-20261210094342). allow and deny replace
   * the session's rules whole when either is given; credentials replace its
   * credentials whole, and [] removes them; packages replaces its own package
   * rules, and needs credentials given again when the session has any. What is
   * not given is kept. policy
   * moves the session to a named network policy, or off it with 'none', and
   * drops the session's own rules unless allow or deny give them again. A
   * running session applies the change before this resolves, cutting
   * connections to addresses it no longer allows; a paused one takes it
   * when it resumes. Resolves to 'live' or 'next_start'.
   */
  async updateNetwork(update: { policy?: string; allow?: string[]; deny?: string[]; credentials?: GregaleSandboxCredential[]; packages?: GregalePackageRules }): Promise<'live' | 'next_start'> {
    // An unset variable passed as '' must not clear the session's own rules.
    if (update.policy === '') throw new TypeError("updateNetwork: policy is empty; name a network policy, or give 'none' to leave it");
    const json: Record<string, unknown> = {};
    if (update.policy !== undefined || update.allow !== undefined || update.deny !== undefined) {
      json.network = { policy: update.policy, allow: update.allow ?? [], deny: update.deny ?? [] };
    }
    if (update.credentials !== undefined) json.credentials = update.credentials;
    if (update.packages !== undefined) json.packages = packageRulesWire(update.packages);
    if (Object.keys(json).length === 0) throw new TypeError('updateNetwork: give policy, allow, deny, credentials or packages');
    const out = await this.#api.control<{ applied: 'live' | 'next_start' }>('PATCH', `/v1/sandboxes/${this.sandboxId}/network`, { json });
    return out.applied;
  }

  /**
   * Gregale only: the session's measured use so far and its charge
   * (ADR-20261214155209 §1, amendment 1). Works for any session the key can still read,
   * ended ones included.
   */
  async usage(): Promise<GregaleSessionUsage> {
    const u = await this.#api.control<{
      measured_seconds: number;
      running_seconds: number;
      paused_seconds: number;
      frozen_seconds: number;
      gb_hours: number;
      peak_memory_mb: number;
      final: boolean;
      updated_at?: string;
      charge?: { amount_millicents: number; rate_millicents_per_gb_hour: number; basis: string; billed: boolean };
      estimate: { amount_millicents: number; rate_millicents_per_gb_hour: number; basis: string; billed: boolean };
    }>('GET', `/v1/sandboxes/${this.sandboxId}/usage`);
    return {
      measuredSeconds: u.measured_seconds,
      runningSeconds: u.running_seconds,
      pausedSeconds: u.paused_seconds,
      frozenSeconds: u.frozen_seconds,
      gbHours: u.gb_hours,
      peakMemoryMb: u.peak_memory_mb,
      final: u.final,
      ...(u.updated_at ? { updatedAt: u.updated_at } : {}),
      ...(u.charge
        ? {
            charge: {
              amountMillicents: u.charge.amount_millicents,
              rateMillicentsPerGbHour: u.charge.rate_millicents_per_gb_hour,
              basis: u.charge.basis,
              billed: u.charge.billed,
            },
          }
        : {}),
      estimate: {
        amountMillicents: u.estimate.amount_millicents,
        rateMillicentsPerGbHour: u.estimate.rate_millicents_per_gb_hour,
        basis: u.estimate.basis,
        billed: u.estimate.billed,
      },
    };
  }

  /**
   * Gregale only: a running session's live CPU, memory, network and disk
   * (ADR-20261214155209 §2), or undefined when it is not running. Reading
   * them never resumes, thaws or keeps the session awake.
   */
  async stats(): Promise<GregaleSessionStats | undefined> {
    const view = await this.refresh();
    if (view.state !== 'ready' && view.state !== 'frozen') return undefined;
    let s: {
      state: 'running' | 'frozen';
      vcpus: number;
      memory_limit_mb: number;
      interval_seconds: number;
      current?: StatsSampleView;
      history: StatsSampleView[];
      disk?: { used_bytes: number; total_bytes: number; at: string };
    };
    try {
      s = await this.#json<typeof s>('GET', '/stats');
    } catch (err) {
      // Paused or moved since the read, or a node without live stats.
      if (err instanceof GregaleApiError && (err.code === 'sandbox_not_ready' || err.code === 'sandbox_unsupported')) return undefined;
      throw err;
    }
    return {
      state: s.state,
      vcpus: s.vcpus,
      memoryLimitMb: s.memory_limit_mb,
      intervalSeconds: s.interval_seconds,
      ...(s.current ? { current: statsSample(s.current) } : {}),
      history: (s.history ?? []).map(statsSample),
      ...(s.disk ? { disk: { usedBytes: s.disk.used_bytes, totalBytes: s.disk.total_bytes, at: s.disk.at } } : {}),
    };
  }

  /**
   * Asks for a paused persistent session's resume; waitReady then waits for
   * it, and throws if the resume is refused. acceptOlderVolumeVersions
   * accepts booting a session whose named volume's newer copy was lost with
   * its node from the newest stored version (ADR-20261209094558 amendment 1);
   * without it that resume throws a GregaleApiError or SandboxLifecycleError
   * with code sandbox_volume_version_behind.
   */
  async resumeIfPaused(options: { acceptOlderVolumeVersions?: boolean } = {}): Promise<void> {
    if (this.#closed) return;
    const view = await this.refresh();
    if (view.state === 'paused' || view.state === 'pausing') {
      this.#resumeAsked = true;
      await this.#api.control('POST', `/v1/sandboxes/${this.sandboxId}/resume`, {
        json: options.acceptOlderVolumeVersions ? { accept_older_volume_versions: true } : {},
      });
    }
  }

  /**
   * Gregale only: saves the running session as a reusable checkpoint, its
   * memory, root filesystem and /workspace captured without stopping it
   * (ADR-20261209094558 §1). Resolves once the checkpoint is ready, or at
   * once with wait false (state saving). client.startCheckpoint(name) and
   * create's options.checkpoint start sessions from it.
   */
  async checkpoint(
    name: string,
    options: { labels?: Record<string, string>; wait?: boolean; timeoutMs?: number } = {},
  ): Promise<GregaleCheckpoint> {
    let k = checkpointOf(
      await this.#api.control<CheckpointView>('POST', `/v1/sandboxes/${this.sandboxId}/checkpoints`, { json: { name, labels: options.labels } }),
    );
    if (options.wait === false) return k;
    const timeout = options.timeoutMs ?? 600_000;
    const deadline = Date.now() + timeout;
    for (let delay = 500; k.state === 'saving'; delay = Math.min(delay * 2, 5_000)) {
      if (Date.now() >= deadline) {
        throw new SandboxLifecycleError(`checkpoint ${name} was not ready within ${timeout} ms`, { sandboxId: this.sandboxId, checkpoint: name });
      }
      await sleep(delay);
      k = checkpointOf(await this.#api.control<CheckpointView>('GET', `/v1/sandbox-checkpoints/${encodeURIComponent(k.id)}`));
    }
    if (k.state === 'failed') {
      throw new SandboxLifecycleError(`checkpoint ${name} failed${k.error ? `: ${k.error.code}${k.error.message ? ` (${k.error.message})` : ''}` : ''}`, {
        sandboxId: this.sandboxId,
        checkpoint: name,
        code: k.error?.code,
      });
    }
    return k;
  }

  /** Closes the session; its VM and workspace go with it. */
  async delete(): Promise<void> {
    if (this.#closed) return;
    this.#closed = true;
    this.#processes.clear();
    try {
      await this.#api.control('DELETE', `/v1/sandboxes/${this.sandboxId}`);
    } catch (err) {
      if (!(err instanceof GregaleApiError && err.status === 404)) throw err;
    }
  }

  /** Pauses a persistent session (client.resume() resumes it); closes an ephemeral one. */
  async stop(): Promise<void> {
    if (!this.#closed && (await this.refresh()).kind === 'persistent') {
      await this.pause();
      return;
    }
    await this.delete();
  }

  async shutdown(): Promise<void> {
    await this.delete();
  }

  async close(): Promise<void> {
    await this.delete();
  }

  // ---- data plane ------------------------------------------------------

  async #currentToken(): Promise<string> {
    if (this.#closed) {
      throw new SandboxLifecycleError(`Gregale sandbox ${this.sandboxId} is closed`, { sandboxId: this.sandboxId });
    }
    if (!this.#token || this.#token.expires - TOKEN_MARGIN_MS <= Date.now()) {
      // Not waitReady: a paused session would never get there, while its
      // fresh token makes the call resume it.
      await this.#waitFor(CALLABLE_STATES);
    }
    return this.#token!.value;
  }

  /**
   * A data-plane call. A fresh token an answer carries (the call resumed the
   * session, or found it moved; ADR-20261122132055 §1) is kept for the next
   * calls. A token the data plane no longer takes (expired, or minted before
   * the session was placed) is re-minted once, unless the refusal itself
   * carried a fresh one (an upload that met the old VM), which the retry uses.
   */
  async #call(method: string, path: string, args: Parameters<SandboxApi['data']>[3] = {}): Promise<Response> {
    const url = `/v1/sandboxes/${this.sandboxId}${path}`;
    try {
      return this.#adopt(await this.#api.data(method, url, await this.#currentToken(), args));
    } catch (err) {
      if (!(err instanceof GregaleApiError)) throw err;
      const fresh = this.#adoptHeaders(err.headers);
      const stale = (err.status === 404 && err.code === '') || err.code === 'sandbox_not_ready';
      if (!stale) throw err;
      if (!fresh) this.#token = undefined;
      return this.#adopt(await this.#api.data(method, url, await this.#currentToken(), args));
    }
  }

  #adopt(res: Response): Response {
    this.#adoptHeaders(res.headers);
    return res;
  }

  /** Keeps a fresh token from an answer's headers; reports whether there was one. */
  #adoptHeaders(headers?: Headers): boolean {
    const value = headers?.get('X-Gregale-Sandbox-Token');
    const expires = Date.parse(headers?.get('X-Gregale-Sandbox-Token-Expires-At') ?? '');
    if (!value || Number.isNaN(expires)) return false;
    this.#token = { value, expires };
    return true;
  }

  async #json<T>(method: string, path: string, args: Parameters<SandboxApi['data']>[3] = {}): Promise<T> {
    return (await (await this.#call(method, path, args)).json()) as T;
  }

  // ---- commands --------------------------------------------------------

  #argv(args: ExecCommandArgs, background: boolean): string[] {
    if (args.tty && !background) {
      throw new SandboxUnsupportedFeatureError('a terminal command must run with execCommand, where write_stdin reaches it; run exec without tty', {});
    }
    return [args.shell ?? '/bin/sh', args.login ? '-lc' : '-c', args.cmd];
  }

  #execBody(args: ExecCommandArgs, background: boolean) {
    return {
      cmd: this.#argv(args, background),
      workdir: args.workdir,
      env: this.state.environment && Object.keys(this.state.environment).length > 0 ? this.state.environment : undefined,
      run_as: runAsArg(args.runAs),
      background: background || undefined,
      // A terminal command runs in the background, where write_stdin
      // reaches it (ADR-20261027090013 step 12).
      tty: (background && args.tty) || undefined,
    };
  }

  /** Runs a command to completion. */
  async exec(args: ExecCommandArgs): Promise<SandboxExecResult> {
    const res = await this.#json<ExecResponse>('POST', '/exec', { json: this.#execBody(args, false) });
    const { text, originalTokens } = truncate(res.stdout + res.stderr, args.maxOutputTokens);
    return {
      output: text,
      stdout: res.stdout,
      stderr: res.stderr,
      wallTimeSeconds: res.wall_time_s,
      exitCode: res.exit_code,
      ...(originalTokens !== undefined ? { originalTokenCount: originalTokens } : {}),
    };
  }

  /**
   * Runs a command for up to yieldTimeMs. A command still running then keeps
   * running in the background under a session ID that writeStdin polls.
   */
  async execCommand(args: ExecCommandArgs): Promise<string> {
    const started = Date.now();
    const { handle } = await this.#json<{ handle: string }>('POST', '/exec', { json: this.#execBody(args, true) });
    const proc: Process = { handle, stdoutOffset: 0, stderrOffset: 0, started };
    const { output, exitCode } = await this.#poll(proc, args.yieldTimeMs ?? DEFAULT_YIELD_MS);
    const wallSeconds = (Date.now() - started) / 1000;
    if (exitCode !== undefined) {
      return formatExec({ output, wallSeconds, exitCode, maxTokens: args.maxOutputTokens });
    }
    const sessionId = this.#nextProcess++;
    this.#processes.set(sessionId, proc);
    return formatExec({ output, wallSeconds, sessionId, maxTokens: args.maxOutputTokens });
  }

  /** Writes chars to a background command's stdin, if any, then polls its output. */
  async writeStdin(args: WriteStdinArgs): Promise<string> {
    const proc = this.#processes.get(args.sessionId);
    if (!proc) {
      throw new SandboxError(`no running command has session ID ${args.sessionId}`, 'pty_session_not_found', { sessionId: args.sessionId });
    }
    if (args.chars) {
      await this.#json('POST', `/exec/${proc.handle}/input`, { json: { data: Buffer.from(args.chars).toString('base64') } });
    }
    const started = Date.now();
    const { output, exitCode } = await this.#poll(proc, args.yieldTimeMs ?? 250);
    const wallSeconds = (Date.now() - started) / 1000;
    if (exitCode !== undefined) {
      this.#processes.delete(args.sessionId);
      return formatExec({ output, wallSeconds, exitCode, maxTokens: args.maxOutputTokens });
    }
    return formatExec({ output, wallSeconds, sessionId: args.sessionId, maxTokens: args.maxOutputTokens });
  }

  /** Output since the last read, until the command ends or yieldMs passes. */
  async #poll(proc: Process, yieldMs: number): Promise<{ output: string; exitCode?: number }> {
    const deadline = Date.now() + yieldMs;
    let output = '';
    for (;;) {
      const out = await this.#json<ExecOutput>('GET', `/exec/${proc.handle}`, {
        query: { stdout_offset: proc.stdoutOffset, stderr_offset: proc.stderrOffset },
      });
      const stdout = decode(out.stdout);
      const stderr = decode(out.stderr);
      output += stdout + stderr;
      const progressed = out.stdout_offset !== proc.stdoutOffset || out.stderr_offset !== proc.stderrOffset;
      proc.stdoutOffset = out.stdout_offset;
      proc.stderrOffset = out.stderr_offset;
      if (!out.running) {
        // Read on until the ended command's output is drained.
        if (progressed) continue;
        return { output, exitCode: out.exit_code ?? 0 };
      }
      const left = deadline - Date.now();
      if (left <= 0) return { output };
      await sleep(Math.min(POLL_MS, left));
    }
  }

  supportsPty(): boolean {
    // The shell capability offers write_stdin only to sessions with a PTY;
    // Gregale's writes to a background command's stdin and polls its output.
    return true;
  }

  // ---- files -----------------------------------------------------------

  async #stat(path: string): Promise<FileInfo | undefined> {
    const rel = workspaceRelative(path);
    if (rel === undefined) {
      const res = await this.exec({ cmd: `if [ -d ${shellQuote(path)} ]; then echo dir; elif [ -e ${shellQuote(path)} ]; then echo file; fi` });
      const kind = res.stdout.trim();
      return kind === 'dir' || kind === 'file' ? { path, type: kind, size: 0 } : undefined;
    }
    try {
      return await this.#json<FileInfo>('GET', '/files:stat', { query: { path: rel } });
    } catch (err) {
      if (err instanceof GregaleApiError && err.code === 'sandbox_entry_not_found') return undefined;
      throw err;
    }
  }

  async pathExists(path: string): Promise<boolean> {
    return (await this.#stat(path)) !== undefined;
  }

  async directoryExists(path: string): Promise<boolean> {
    return (await this.#stat(path))?.type === 'dir';
  }

  async readFile(args: ReadFileArgs): Promise<Uint8Array> {
    const rel = workspaceRelative(args.path);
    let data: Uint8Array;
    if (rel === undefined) {
      const res = await this.exec({ cmd: `base64 < ${shellQuote(args.path)}`, runAs: args.runAs });
      if (res.exitCode !== 0) {
        throw new SandboxError(`cannot read ${args.path}: ${res.stderr.trim()}`, 'workspace_read_not_found', { path: args.path });
      }
      data = new Uint8Array(Buffer.from(res.stdout.replace(/\s+/g, ''), 'base64'));
    } else {
      try {
        data = new Uint8Array(await (await this.#call('GET', '/files', { query: { path: rel }, accept: 'application/octet-stream' })).arrayBuffer());
      } catch (err) {
        if (err instanceof GregaleApiError && err.code === 'sandbox_entry_not_found') {
          throw new SandboxError(`no such file: ${args.path}`, 'workspace_read_not_found', { path: args.path });
        }
        throw err;
      }
    }
    if (args.maxBytes !== undefined && data.length > args.maxBytes) {
      throw new SandboxError(`${args.path} is ${data.length} bytes, over maxBytes ${args.maxBytes}`, 'workspace_archive_read_error', {
        path: args.path,
        bytes: data.length,
      });
    }
    return data;
  }

  /** Replaces a workspace file, creating its parent directories. */
  async writeFile(path: string, data: string | Uint8Array): Promise<void> {
    const rel = workspaceRelative(path);
    if (rel === undefined || rel === '.') {
      throw new SandboxError(`${path} is outside ${WORKSPACE_ROOT}`, 'path_resolution_error', { path });
    }
    const body = typeof data === 'string' ? new TextEncoder().encode(data) : data;
    await this.#call('PUT', '/files', { query: { path: rel, parents: true }, body });
  }

  async #remove(path: string): Promise<void> {
    const rel = workspaceRelative(path);
    if (rel === undefined || rel === '.') {
      throw new SandboxError(`${path} is outside ${WORKSPACE_ROOT}`, 'path_resolution_error', { path });
    }
    await this.#call('POST', '/files:remove', { json: { path: rel } });
  }

  async listDir(args: ListDirectoryArgs): Promise<SandboxDirectoryEntry[]> {
    const rel = workspaceRelative(args.path);
    if (rel === undefined) {
      throw new SandboxUnsupportedFeatureError(`Gregale lists directories inside ${WORKSPACE_ROOT} only; use a command for ${args.path}`, {
        path: args.path,
      });
    }
    const list = await this.#json<{ entries: FileInfo[] }>('GET', '/files:list', { query: { path: rel, depth: 1 } });
    return list.entries
      .filter((e) => e.path !== rel && e.path !== '.')
      .map((e) => ({
        name: e.path.slice(e.path.lastIndexOf('/') + 1),
        path: `${WORKSPACE_ROOT}/${e.path}`,
        type: e.type === 'file' || e.type === 'dir' ? e.type : 'other',
      }));
  }

  async viewImage(args: ViewImageArgs): Promise<ToolOutputImage> {
    const data = await this.readFile({ path: args.path, runAs: args.runAs, maxBytes: 20 << 20 });
    const ext = args.path.slice(args.path.lastIndexOf('.') + 1).toLowerCase();
    return { type: 'image', image: { data: Buffer.from(data).toString('base64'), mediaType: MEDIA_TYPES[ext] ?? 'image/png' } };
  }

  createEditor(runAs?: string): Editor {
    runAsArg(runAs);
    return {
      createFile: async (op) => {
        await this.writeFile(op.path, applyDiff('', op.diff, 'create'));
        return { status: 'completed', output: `Created ${op.path}` };
      },
      updateFile: async (op) => {
        const before = new TextDecoder().decode(await this.readFile({ path: op.path }));
        const target = op.moveTo ?? op.path;
        await this.writeFile(target, applyDiff(before, op.diff));
        if (op.moveTo && workspaceRelative(op.moveTo) !== workspaceRelative(op.path)) await this.#remove(op.path);
        return { status: 'completed', output: op.moveTo ? `Updated ${op.path} and moved it to ${op.moveTo}` : `Updated ${op.path}` };
      },
      deleteFile: async (op) => {
        await this.#remove(op.path);
        return { status: 'completed', output: `Deleted ${op.path}` };
      },
    };
  }

  // ---- manifest --------------------------------------------------------

  async materializeEntry(args: MaterializeEntryArgs): Promise<void> {
    await this.#materialize([[args.path, args.entry]]);
  }

  async applyManifest(manifest: Manifest): Promise<void> {
    validateManifest(manifest);
    await this.#materialize(Object.entries(manifest.validatedEntries()));
    this.state.manifest = manifest;
  }

  async #materialize(entries: [string, Entry][]): Promise<void> {
    const files: TarEntry[] = [];
    const repos: { path: string; entry: Extract<Entry, { type: 'git_repo' }> }[] = [];
    for (const [path, entry] of entries) {
      await collect(path, entry, files, repos);
    }
    if (files.length > 0) await this.hydrateWorkspace(tar(files));
    for (const repo of repos) await this.#clone(repo.path, repo.entry);
  }

  async #clone(path: string, entry: Extract<Entry, { type: 'git_repo' }>): Promise<void> {
    const rel = entryPath(path);
    const host = entry.host ?? 'github.com';
    const url = /^[a-z]+:\/\//.test(entry.repo) ? entry.repo : `https://${host}/${entry.repo.replace(/\.git$/, '')}.git`;
    const dest = `${WORKSPACE_ROOT}/${rel}`;
    const checkout = entry.subpath ? `/tmp/gregale-git-${randomBytes(4).toString('hex')}` : dest;
    const script = [
      'set -e',
      `mkdir -p ${shellQuote(checkout)}`,
      `cd ${shellQuote(checkout)}`,
      'git init -q',
      `git remote add origin ${shellQuote(url)}`,
      `git fetch -q --depth 1 origin ${shellQuote(entry.ref ?? 'HEAD')}`,
      'git checkout -q FETCH_HEAD',
      ...(entry.subpath
        ? [`mkdir -p ${shellQuote(dest)}`, `cp -a ${shellQuote(`${checkout}/${entry.subpath}`)}/. ${shellQuote(dest)}/`, `rm -rf ${shellQuote(checkout)}`]
        : []),
    ].join('\n');
    const res = await this.exec({ cmd: script });
    if (res.exitCode !== 0) {
      throw new SandboxError(`git checkout of ${entry.repo} into ${dest} failed: ${(res.stderr || res.stdout).trim()}`, 'git_clone_error', {
        repo: entry.repo,
        path: dest,
      });
    }
  }

  // ---- workspace -------------------------------------------------------

  /** The workspace as a tar archive, built in the guest and downloaded. */
  async persistWorkspace(): Promise<Uint8Array> {
    const name = `.gregale-persist-${randomBytes(6).toString('hex')}.tar`;
    const res = await this.exec({ cmd: `tar -C ${WORKSPACE_ROOT} --exclude=./${name} -cf ${WORKSPACE_ROOT}/${name} .` });
    try {
      if (res.exitCode !== 0) {
        throw new SandboxError(`archiving the workspace failed: ${res.stderr.trim()}`, 'workspace_archive_read_error', {});
      }
      return await this.readFile({ path: `${WORKSPACE_ROOT}/${name}` });
    } finally {
      await this.#remove(name).catch(() => undefined);
    }
  }

  /** Unpacks a tar (or tar.gz) archive into the workspace. */
  async hydrateWorkspace(data: WorkspaceArchiveData): Promise<void> {
    const bytes =
      typeof data === 'string' ? new Uint8Array(Buffer.from(data, 'latin1')) : data instanceof Uint8Array ? data : new Uint8Array(data);
    await this.#call('POST', '/workspace:hydrate', { body: gzipped(bytes), contentType: 'application/gzip' });
  }

  /**
   * Persists the workspace on Gregale's side. A later create with
   * `snapshotId` starts from it; nothing is downloaded.
   */
  async persistSnapshot(path?: string): Promise<GregaleWorkspaceSnapshot> {
    const res = await this.#json<{ snapshot_id: string; bytes: number; sha256: string; entries: number; expires_at: string }>(
      'POST',
      '/workspace:persist',
      { json: path ? { path } : {} },
    );
    return { snapshotId: res.snapshot_id, bytes: res.bytes, sha256: res.sha256, entries: res.entries, expiresAt: res.expires_at };
  }

  // ---- browser ---------------------------------------------------------

  /**
   * Runs one action on a browser session's page (ADR-20261128180713 §3) and
   * waits for its end. The result carries the page snapshot, or why the
   * action failed in `output`. Refused while a person holds control in the
   * live view, and on a session whose browser an agent's gregale_browser
   * drives.
   */
  async browserAction(action: GregaleBrowserAction, options: { timeoutMs?: number } = {}): Promise<GregaleBrowserActionResult> {
    const base = `/v1/sandboxes/${this.sandboxId}/actions`;
    const accepted = await this.#api.control<{ seq: number }>('POST', base, { json: browserActionBody(action) });
    const deadline = Date.now() + (options.timeoutMs ?? 120_000);
    for (;;) {
      const wait = Math.max(0, Math.min(30, Math.ceil((deadline - Date.now()) / 1000)));
      const res = await this.#api.control<ActionResultView>('GET', `${base}/${accepted.seq}`, { query: { wait } });
      if (res.state === 'done') {
        return {
          seq: res.seq,
          kind: res.kind,
          ...(res.exit_code !== undefined ? { exitCode: res.exit_code } : {}),
          ...(res.result !== undefined ? { result: res.result } : {}),
          ...(res.output ? { output: res.output } : {}),
          ...(res.screenshot_url ? { screenshotUrl: res.screenshot_url } : {}),
          ...(res.pdf_url ? { pdfUrl: res.pdf_url } : {}),
        };
      }
      if (Date.now() >= deadline) {
        throw new SandboxError(`browser action ${accepted.seq} did not end within ${options.timeoutMs ?? 120_000} ms`, 'runtime_error', {
          seq: accepted.seq,
        });
      }
    }
  }

  /**
   * Lists the browser's recent requests in the order they last changed
   * (ADR-20261206083500): method, URL, status, timing, sizes and headers,
   * secret values redacted. Page on with `after: page.nextAfter`; a request
   * listed while pending is listed again once it ends, so keep entries by
   * `seq`. Each read counts against the session's capture reads.
   */
  async browserNetwork(
    options: { limit?: number; after?: number; urlContains?: string; errorsOnly?: boolean } = {},
  ): Promise<GregaleNetworkPage> {
    const r = await this.#captureRead<{ entries: GregaleNetworkEntry[]; next_after: number; dropped: number; pending: number }>({
      kind: 'network',
      ...options,
    });
    return { entries: r.entries, nextAfter: r.next_after, dropped: r.dropped, pending: r.pending };
  }

  /** Lists the browser's recent console messages, uncaught exceptions and log entries, oldest first. */
  async browserConsole(options: { limit?: number; after?: number; level?: 'all' | 'warning' | 'error' } = {}): Promise<GregaleConsolePage> {
    const r = await this.#captureRead<{ entries: GregaleConsoleEntry[]; next_after: number; dropped: number }>({ kind: 'console', ...options });
    return { entries: r.entries, nextAfter: r.next_after, dropped: r.dropped };
  }

  /** Reads one request's response body (at most 128 KiB); needs a session created with captureBodies. */
  async browserNetworkBody(entry: number): Promise<GregaleNetworkBody> {
    const r = await this.#captureRead<{ entry: number; mime_type?: string; encoding: 'text' | 'base64'; body: string; truncated?: boolean }>({
      kind: 'network_body',
      entry,
    });
    return { entry: r.entry, mimeType: r.mime_type ?? '', encoding: r.encoding, body: r.body, truncated: r.truncated === true };
  }

  /**
   * Reads the browser's request rules (ADR-20261214102716) and, while it
   * runs, how many requests each rule handled.
   */
  async browserRequestRules(): Promise<GregaleRequestRules> {
    return requestRulesFromView(await this.#api.control<RequestRulesView>('GET', `/v1/sandboxes/${this.sandboxId}/browser/request-rules`));
  }

  /**
   * Replaces the running browser's request rules; `{}` clears them.
   * `appliedRevision < revision` means the browser takes them once its
   * queued actions are done.
   */
  async setBrowserRequestRules(set: { rules?: GregaleRequestRule[]; blockResourceTypes?: string[] }): Promise<GregaleRequestRules> {
    const json = { request_rules: requestRulesWire(set.rules), block_resource_types: set.blockResourceTypes?.length ? set.blockResourceTypes : undefined };
    return requestRulesFromView(await this.#api.control<RequestRulesView>('PUT', `/v1/sandboxes/${this.sandboxId}/browser/request-rules`, { json }));
  }

  /**
   * Writes the browser's captured requests as a HAR 1.2 file in the
   * workspace and returns where; read it with `readFile`.
   */
  async browserHar(path?: string): Promise<{ path: string; entries: number; bytes: number }> {
    return await this.#captureRead<{ path: string; entries: number; bytes: number }>({ kind: 'har', ...(path ? { path } : {}) });
  }

  /**
   * Loads logins into the browser (ADR-20261206194509): a Playwright
   * storageState, as an object or its JSON text. Cookies and localStorage
   * are applied on top of the browser's own. The file passes through a
   * temporary workspace file the action deletes; Gregale keeps no copy.
   */
  async loadStorageState(state: GregaleStorageState | string): Promise<GregaleStorageStateLoaded> {
    const text = typeof state === 'string' ? state : JSON.stringify(state);
    const data = new TextEncoder().encode(text);
    if (data.length > STORAGE_STATE_MAX_BYTES) {
      throw new SandboxError(`the storage state is ${data.length} bytes, over 4 MiB`, 'runtime_error', { bytes: data.length });
    }
    const path = storageStateTemp();
    await this.writeFile(path, data);
    try {
      return await this.#captureRead<GregaleStorageStateLoaded>({ kind: 'storage_state_import', storageState: { path, remove: true } });
    } catch (err) {
      // A refused or failed action may not have read (and removed) it.
      await this.#remove(path).catch(() => undefined);
      throw err;
    }
  }

  /**
   * Returns the browser's logins as a Playwright storageState: its cookies
   * and the localStorage of the origins it has visited. Pass it to
   * Playwright's `newContext({ storageState })` or another session's
   * `loadStorageState`. It holds session cookies: keep it like a password.
   */
  async storageState(): Promise<GregaleStorageState> {
    const path = storageStateTemp();
    try {
      await this.#captureRead<unknown>({ kind: 'storage_state_export', storageState: { path } });
      const data = await this.readFile({ path, maxBytes: STORAGE_STATE_MAX_BYTES });
      return JSON.parse(new TextDecoder().decode(data)) as GregaleStorageState;
    } finally {
      await this.#remove(path).catch(() => undefined);
    }
  }

  /**
   * Prints the browser's active tab to a PDF (ADR-20261208072512), with
   * Playwright's `page.pdf()` options. The file is written into the
   * workspace (`/workspace/page.pdf` by default), and Gregale keeps a copy
   * for a day after the session ends at `pdfUrl`; `data` is that copy.
   */
  async pdf(options: GregalePdfOptions = {}): Promise<GregalePdf> {
    const res = await this.browserAction({ kind: 'pdf', pdf: options });
    if (res.exitCode !== 0 || res.result === undefined) {
      throw new SandboxError(res.output || 'browser pdf failed', 'runtime_error', { seq: res.seq });
    }
    const written = res.result as { path: string; bytes: number };
    if (!res.pdfUrl) {
      throw new SandboxError(`the PDF was written to ${written.path} but Gregale could not keep a copy; read it with readFile`,
        'runtime_error', { seq: res.seq, path: written.path });
    }
    const data = await this.#api.controlBytes('GET', res.pdfUrl);
    return { path: written.path, bytes: written.bytes, pdfUrl: res.pdfUrl, data };
  }

  /**
   * Has a model read the browser's page and answer JSON matching
   * `options.schema` (ADR-20261210083758), through one of the account's AI
   * gateway integrations; its provider bills that integration's account.
   * A failed extraction throws with its code (such as
   * `sandbox_extract_invalid_output`) in the error's details.
   */
  async extract<T = unknown>(options: GregaleExtractOptions): Promise<GregaleExtracted<T>> {
    const res = await this.browserAction({ kind: 'extract', extract: options }, { timeoutMs: EXTRACT_TIMEOUT_MS });
    if (res.exitCode !== 0 || res.result === undefined) {
      let failed: { code?: string; detail?: string } = {};
      try {
        failed = JSON.parse(res.output ?? '') as { code?: string; detail?: string };
      } catch {
        // The output is plain words.
      }
      throw new SandboxError(failed.detail || res.output || 'browser extract failed', 'runtime_error',
        { seq: res.seq, code: failed.code ?? 'sandbox_extract_failed' });
    }
    const r = res.result as {
      data: T; url: string; title?: string; page_truncated?: boolean; integration_id: string; model: string; ai_request_id?: string;
      usage?: { input_tokens?: number; output_tokens?: number; calls?: number };
    };
    return {
      data: r.data, url: r.url, title: r.title, pageTruncated: r.page_truncated ?? false, integrationId: r.integration_id, model: r.model,
      aiRequestId: r.ai_request_id,
      usage: { inputTokens: r.usage?.input_tokens ?? 0, outputTokens: r.usage?.output_tokens ?? 0, calls: r.usage?.calls ?? 0 },
    };
  }

  async #captureRead<T>(action: GregaleBrowserAction): Promise<T> {
    const res = await this.browserAction(action);
    if (res.exitCode !== 0 || res.result === undefined) {
      throw new SandboxError(res.output || `browser ${action.kind} failed`, 'runtime_error', { seq: res.seq });
    }
    return res.result as T;
  }

  /**
   * Opens a live view of the session's browser for a person (ADR-20261128180713
   * §1). With `control` they can take over; agent actions are refused
   * (`browser_human_control`) while they hold it. The URL carries a short-lived token: hand it to the person, not
   * to a model.
   */
  async openLiveView(options: { control?: boolean } = {}): Promise<GregaleLiveView> {
    const view = await this.#api.control<{ url: string; mode: 'view' | 'control'; expires_at: string }>(
      'POST',
      `/v1/sandboxes/${this.sandboxId}/live`,
      { json: options.control ? { control: true } : {} },
    );
    return { url: view.url, mode: view.mode, expiresAt: view.expires_at };
  }

  /**
   * Saves the browser profile this session holds read_write now, rather
   * than at close or hand-back. The save becomes the profile's current one.
   */
  async saveBrowserProfile(): Promise<{ bytes: number; sha256: string }> {
    return await this.#json<{ bytes: number; sha256: string }>('POST', '/browser-profile:save');
  }

  /**
   * Saves the desktop profile this desktop session holds read_write now,
   * rather than at close or hand-back.
   */
  async saveDesktopProfile(): Promise<{ bytes: number; sha256: string }> {
    return await this.#json<{ bytes: number; sha256: string }>('POST', '/desktop-profile:save');
  }

  /**
   * This session's browser recording, for a session created with record:
   * its segments and the replay page (playerUrl, relative to the API base).
   */
  async recording(): Promise<GregaleBrowserRecording> {
    return browserRecording(await this.#api.control<BrowserRecordingView>('GET', `/v1/sandboxes/${this.sandboxId}/recording`));
  }

  /** The recording's events in order, each action joined to its result. */
  async recordingTimeline(): Promise<{ events: GregaleRecordingEvent[] }> {
    return await this.#api.control<{ events: GregaleRecordingEvent[] }>('GET', `/v1/sandboxes/${this.sandboxId}/recording/timeline`);
  }

  // ---- ports -----------------------------------------------------------

  /**
   * Starts the sandbox's headless Chromium, if it is not running, and
   * exposes its DevTools protocol privately at a preview URL. Pages reach the
   * web only in a session created with `network: { mode: 'web' }`.
   */
  async startBrowser(options: { timeoutSeconds?: number } = {}): Promise<GregaleBrowser> {
    const wait = Math.max(1, Math.min(options.timeoutSeconds ?? 30, 120));
    const running = await this.exec({ cmd: 'gregale-browser --wait 1' });
    if (running.exitCode !== 0) {
      await this.#json('POST', '/exec', { json: this.#execBody({ cmd: 'gregale-browser' }, true) });
      const ready = await this.exec({ cmd: `gregale-browser --wait ${wait}` });
      if (ready.exitCode !== 0) {
        throw new SandboxError(`the sandbox browser did not start within ${wait} s`, 'exposed_port_unavailable', { output: ready.output });
      }
    }
    const view = await this.#api.control<SandboxPortView>('POST', `/v1/sandboxes/${this.sandboxId}/ports`, {
      json: { port: BROWSER_CDP_PORT, visibility: 'private' },
    });
    return {
      cdpUrl: view.url,
      headers: view.preview_token ? { Authorization: `Bearer ${view.preview_token}` } : {},
      ...(view.preview_token_expires_at ? { tokenExpiresAt: view.preview_token_expires_at } : {}),
    };
  }

  /**
   * Gregale only: a short-lived signed URL that reads (`op: 'read'`, the
   * default) or writes (`op: 'write'`) one file inside /workspace with no API
   * key or session token, for a browser, a CI job or an end user
   * (ADR-20261027090013 item 15). GET a read link; PUT the bytes, or POST
   * them raw or as a form's file, to a write link. `expiresInS` defaults to
   * 900 and is at most 86,400. A link stops working when the session ends;
   * a request on it resumes a paused persistent session. The URL carries
   * its token, so it is never kept in the session's state.
   */
  async fileLink(path: string, options: { op?: 'read' | 'write'; expiresInS?: number } = {}): Promise<GregaleFileLink> {
    const rel = workspaceRelative(path);
    if (rel === undefined || rel === '.') {
      throw new SandboxError(`a file link reaches one file inside ${WORKSPACE_ROOT}; ${path} is not one`, 'workspace_read_not_found', { path });
    }
    const view = await this.#api.control<{ path: string; op: 'read' | 'write'; url: string; expires_at: string }>(
      'POST',
      `/v1/sandboxes/${this.sandboxId}/file-links`,
      { json: { path: rel, op: options.op, expires_in_s: options.expiresInS } },
    );
    // apid answers an absolute path; it goes under the API base as data calls
    // do, so a base with a path prefix (a proxy) keeps it.
    const url = view.url.startsWith('/') ? `${this.#api.apiBase.replace(/\/+$/, '')}${view.url}` : view.url;
    return { url, path: view.path, op: view.op, expiresAt: view.expires_at };
  }

  /**
   * Exposes a guest port at its preview URL. A private port's endpoint
   * carries its preview token in `query`; it is not kept in the session's
   * state, so a serialized run never holds it.
   */
  async resolveExposedPort(port: number): Promise<ExposedPortEndpoint> {
    const view = await this.#api.control<SandboxPortView>('POST', `/v1/sandboxes/${this.sandboxId}/ports`, {
      json: { port, visibility: this.#options.portVisibility ?? 'private', ...this.#portAllowlist() },
    });
    this.#checkAllowlist(view);
    const url = new URL(view.url);
    return {
      host: url.hostname,
      port: 443,
      tls: true,
      url: view.url,
      ...(view.preview_token ? { query: `gregale_preview_token=${encodeURIComponent(view.preview_token)}`, token: view.preview_token } : {}),
      ...(view.preview_token_expires_at ? { tokenExpiresAt: view.preview_token_expires_at } : {}),
    };
  }

  /**
   * Gives a guest port a public TCP port on the edge, for Postgres, Redis, a
   * language server or SSH, within the plan's SandboxTCPPublicPortsMax. The
   * port is also exposed at its preview URL, with the session's
   * portVisibility. Calling it again answers the port the guest port holds.
   * The public port is given up by releaseTcpPort, or when the session ends.
   */
  async exposeTcpPort(port: number): Promise<GregaleTcpPort> {
    const view = await this.#exposeTcp(port, true, this.#options.portVisibility ?? 'private', this.#portAllowlist());
    this.#checkAllowlist(view);
    if (!view.tcp_address) {
      throw new SandboxError(`this Gregale gives sandbox port ${port} no public TCP port; the port stays exposed at its preview URL`, 'exposed_port_unavailable', { port });
    }
    const { host, port: publicPort } = splitTcpAddress(view.tcp_address);
    return { port, host, publicPort, address: view.tcp_address };
  }

  /**
   * Gives up a guest port's public TCP port; its preview URL stays, with its
   * visibility. A port not exposed, or holding no TCP port, is left alone.
   * The public port may go to another session at once.
   */
  async releaseTcpPort(port: number): Promise<void> {
    let current: SandboxPortView;
    try {
      current = await this.#api.control<SandboxPortView>('GET', `/v1/sandboxes/${this.sandboxId}/ports/${port}`);
    } catch (err) {
      if (err instanceof GregaleApiError && err.status === 404) return;
      throw err;
    }
    if (!current.tcp_address) return;
    const view = await this.#exposeTcp(port, false, current.visibility);
    if (view.tcp_address) {
      // An apid that ignores tcp keeps the port open to anyone.
      throw new SandboxError(`this Gregale did not give up sandbox port ${port}'s public TCP port ${view.tcp_address}`, 'provider_error', { port });
    }
  }

  #exposeTcp(port: number, tcp: boolean, visibility: 'private' | 'public', extra: { allowed_ips?: string[] } = {}): Promise<SandboxPortView> {
    return this.#api.control<SandboxPortView>('POST', `/v1/sandboxes/${this.sandboxId}/ports`, { json: { port, visibility, tcp, ...extra } });
  }

  #portAllowlist(): { allowed_ips?: string[] } {
    return this.#options.portAllowedIps ? { allowed_ips: this.#options.portAllowedIps } : {};
  }

  /** An apid that ignores allowed_ips leaves the port open. */
  #checkAllowlist(view: SandboxPortView): void {
    if (this.#options.portAllowedIps?.length && !view.allowed_ips?.length) {
      throw new SandboxError(`this Gregale did not restrict sandbox port ${view.port} to portAllowedIps; the port stays exposed without the restriction`, 'provider_error', { port: view.port });
    }
  }
}

// ---- manifest entries ----------------------------------------------------

/** Refuses what a Gregale session cannot do, naming the field or entry. */
export function validateManifest(manifest: Manifest): void {
  if (manifest.root !== WORKSPACE_ROOT) {
    throw new SandboxUnsupportedFeatureError(`Gregale sessions have their workspace at ${WORKSPACE_ROOT}; the manifest's root is ${manifest.root}`, {
      root: manifest.root,
    });
  }
  for (const [field, list] of [
    ['users', manifest.users],
    ['groups', manifest.groups],
    ['extraPathGrants', manifest.extraPathGrants],
  ] as const) {
    if (list.length > 0) {
      throw new SandboxUnsupportedFeatureError(`Gregale sessions do not support manifest ${field} yet`, { field });
    }
  }
  const check = (path: string, entry: Entry) => {
    switch (entry.type) {
      case 'file':
      case 'local_file':
      case 'local_dir':
      case 'git_repo':
        break;
      case 'dir':
        for (const [name, child] of Object.entries(entry.children ?? {})) check(`${path}/${name}`, child);
        break;
      default:
        throw new SandboxUnsupportedFeatureError(`Gregale sessions do not support ${entry.type} entries (manifest entry "${path}")`, {
          path,
          type: entry.type,
        });
    }
    if ('group' in entry && entry.group !== undefined) {
      throw new SandboxUnsupportedFeatureError(`Gregale sessions do not set entry groups (manifest entry "${path}")`, { path });
    }
  };
  for (const [path, entry] of Object.entries(manifest.entries)) check(path, entry);
}

function entryPath(path: string): string {
  const rel = workspaceRelative(path);
  if (rel === undefined || rel === '.') {
    throw new SandboxError(`manifest entry "${path}" is outside ${WORKSPACE_ROOT}`, 'invalid_manifest_path', { path });
  }
  return rel;
}

async function collect(
  path: string,
  entry: Entry,
  files: TarEntry[],
  repos: { path: string; entry: Extract<Entry, { type: 'git_repo' }> }[],
): Promise<void> {
  const rel = entryPath(path);
  switch (entry.type) {
    case 'file':
      files.push({ type: 'file', path: rel, data: typeof entry.content === 'string' ? new TextEncoder().encode(entry.content) : entry.content });
      return;
    case 'dir':
      files.push({ type: 'dir', path: rel });
      for (const [name, child] of Object.entries(entry.children ?? {})) await collect(`${rel}/${name}`, child, files, repos);
      return;
    case 'local_file':
      files.push({ type: 'file', path: rel, data: new Uint8Array(await readLocalFile(entry.src)), mode: (await statLocal(entry.src)).mode & 0o777 });
      return;
    case 'local_dir':
      await collectLocalDir(entry.src, rel, files);
      return;
    case 'git_repo':
      repos.push({ path: rel, entry });
      return;
    default:
      throw new SandboxUnsupportedFeatureError(`Gregale sessions do not support ${entry.type} entries (manifest entry "${path}")`, { path });
  }
}

async function collectLocalDir(src: string, rel: string, files: TarEntry[]): Promise<void> {
  files.push({ type: 'dir', path: rel });
  for (const dirent of await readdir(src, { withFileTypes: true })) {
    const from = joinLocal(src, dirent.name);
    const to = `${rel}/${dirent.name}`;
    if (dirent.isDirectory()) {
      await collectLocalDir(from, to, files);
    } else if (dirent.isFile()) {
      files.push({ type: 'file', path: to, data: new Uint8Array(await readLocalFile(from)), mode: (await statLocal(from)).mode & 0o777 });
    }
    // Symlinks and special files on the developer's machine are not copied.
  }
}
