// The sandbox browser, a Gregale extension (E2B has no browser call): its
// DevTools endpoint (ADR-20261201180101 §1), actions (ADR-20261211201414),
// network and console capture (ADR-20261206083500), dialogs
// (ADR-20261206152828 §3), logins as Playwright storageState
// (ADR-20261206194509), PDFs and full-page screenshots (ADR-20261208072512),
// structured extraction (ADR-20261210083758) and request rules
// (ADR-20261214102716). Every call but browser() needs a session created
// with `browser: true`. The Python shim's Sandbox.browser* calls do the same.

import { randomBytes } from 'node:crypto';

import type { Commands } from './commands.js';
import type { Connection } from './connection.js';
import { CommandExitError, InvalidArgumentError, SandboxError } from './errors.js';
import { WORKSPACE, type Filesystem } from './filesystem.js';

export const BROWSER_CMD = 'gregale-browser';
export const BROWSER_CDP_PORT = 9222;
/** Each long poll for a browser action's end, in seconds. */
const ACTION_POLL_S = 20;
const START_MAX_S = 120;
/** The largest storage state a session imports or exports (pkg/api's SandboxBrowserStorageStateMaxBytes). */
export const STORAGE_STATE_MAX_BYTES = 4 << 20;

/** Where the sandbox browser's DevTools protocol answers: `cdpUrl` with `headers` (the preview token) until `tokenExpiresAt`. */
export type BrowserEndpoint = { cdpUrl: string; headers: Record<string, string>; tokenExpiresAt?: string };

/** A finished browser action as the actions API answers it. */
export type BrowserAction = {
  seq: number;
  kind: string;
  state: string;
  exit_code?: number;
  output?: string;
  result?: Record<string, unknown>;
  screenshot_url?: string;
  pdf_url?: string;
  [key: string]: unknown;
};

/** Playwright's page.pdf() options, in the actions API's snake case. */
export type BrowserPdfOpts = {
  path?: string;
  format?: string;
  width?: string;
  height?: string;
  landscape?: boolean;
  scale?: number;
  printBackground?: boolean;
  pageRanges?: string;
  margin?: { top?: string; right?: string; bottom?: string; left?: string };
  displayHeaderFooter?: boolean;
  headerTemplate?: string;
  footerTemplate?: string;
  preferCssPageSize?: boolean;
  outline?: boolean;
  tagged?: boolean;
};

export type BrowserPdf = { path?: string; bytes?: number; pdfUrl: string; data: Uint8Array };

export type BrowserExtractOpts = { integrationId: string; model: string; instruction?: string; selector?: string };

export type BrowserRequestRules = {
  request_rules?: Record<string, unknown>[];
  block_resource_types?: string[];
  revision?: number;
  applied_revision?: number;
  hits?: Record<string, unknown>;
};

type PortView = { port: number; url: string; preview_token?: string; preview_token_expires_at?: string };

/** What the browser calls need from a Sandbox. */
export type BrowserDeps = { conn: Connection; commands: Commands; files: Filesystem; keepPort: (view: PortView) => void };

/** Drops undefined values, so the API sees only the fields a caller set. */
function defined(fields: Record<string, unknown>): Record<string, unknown> {
  return Object.fromEntries(Object.entries(fields).filter(([, v]) => v !== undefined));
}

export async function startBrowser(d: BrowserDeps, timeoutMs = 30_000): Promise<BrowserEndpoint> {
  const wait = Math.max(1, Math.min(Math.ceil(timeoutMs / 1000), START_MAX_S));
  try {
    await d.commands.run(`${BROWSER_CMD} --wait 1`, { timeoutMs: 15_000 });
  } catch (err) {
    if (!(err instanceof CommandExitError)) throw err;
    // It runs until Chromium exits, so it goes in the background.
    await d.commands.run(BROWSER_CMD, { background: true });
    try {
      await d.commands.run(`${BROWSER_CMD} --wait ${wait}`, { timeoutMs: (wait + 15) * 1000 });
    } catch (waitErr) {
      if (!(waitErr instanceof CommandExitError)) throw waitErr;
      throw new SandboxError(`the sandbox browser did not start within ${wait} s: ${(waitErr.stdout + waitErr.stderr).trim()}`);
    }
  }
  const view = await d.conn.control<PortView>('POST', '/ports', { json: { port: BROWSER_CDP_PORT, visibility: 'private' } });
  d.keepPort(view);
  return {
    cdpUrl: view.url,
    headers: view.preview_token ? { Authorization: `Bearer ${view.preview_token}` } : {},
    tokenExpiresAt: view.preview_token_expires_at,
  };
}

/** Runs a browser action to its end and returns it; one that did not exit 0 throws its output. */
export async function browserAction(d: BrowserDeps, body: Record<string, unknown>, signal?: AbortSignal): Promise<BrowserAction> {
  const accepted = await d.conn.control<{ seq: number }>('POST', '/actions', { json: body, signal });
  let res: BrowserAction;
  do {
    res = await d.conn.control<BrowserAction>('GET', `/actions/${accepted.seq}`, { query: { wait: ACTION_POLL_S }, signal });
  } while (res.state !== 'done');
  if (res.exit_code !== 0) throw new SandboxError((res.output ?? '').trim() || `browser ${String(body.kind)} failed`);
  return res;
}

export async function browserCapture(d: BrowserDeps, body: Record<string, unknown>): Promise<Record<string, unknown>> {
  return { ...((await browserAction(d, defined(body))).result ?? {}) };
}

export async function answerDialog(d: BrowserDeps, accept: boolean, text?: string): Promise<Record<string, unknown>> {
  if (text !== undefined && !accept) throw new InvalidArgumentError('text goes with accept: true');
  const dialog: Record<string, unknown> = { accept };
  if (text) dialog.text = text;
  return browserCapture(d, { kind: 'snapshot', dialog });
}

function storageStateTemp(): string {
  return `${WORKSPACE}/.gregale-storage-state-${randomBytes(8).toString('hex')}.json`;
}

async function removeQuietly(files: Filesystem, path: string): Promise<void> {
  try {
    await files.remove(path);
  } catch {
    // Best effort: the session's end removes it anyway.
  }
}

export async function loadStorageState(d: BrowserDeps, state: Record<string, unknown> | string | Uint8Array): Promise<Record<string, unknown>> {
  const data = state instanceof Uint8Array ? state : new TextEncoder().encode(typeof state === 'string' ? state : JSON.stringify(state));
  if (data.byteLength > STORAGE_STATE_MAX_BYTES) throw new InvalidArgumentError(`the storage state is ${data.byteLength} bytes, over 4 MiB`);
  const path = storageStateTemp();
  await d.files.write(path, data);
  try {
    return await browserCapture(d, { kind: 'storage_state_import', storage_state: { path, remove: true } });
  } catch (err) {
    // A refused or failed action may not have read (and removed) it.
    await removeQuietly(d.files, path);
    throw err;
  }
}

export async function exportStorageState(d: BrowserDeps): Promise<Record<string, unknown>> {
  const path = storageStateTemp();
  try {
    await browserCapture(d, { kind: 'storage_state_export', storage_state: { path } });
    const data = await d.files.read(path, { format: 'bytes' });
    if (data.byteLength > STORAGE_STATE_MAX_BYTES) throw new SandboxError(`the storage state is ${data.byteLength} bytes, over 4 MiB`);
    return JSON.parse(new TextDecoder().decode(data)) as Record<string, unknown>;
  } finally {
    await removeQuietly(d.files, path);
  }
}

export async function printPdf(d: BrowserDeps, opts: BrowserPdfOpts = {}): Promise<BrowserPdf> {
  const pdf = defined({
    path: opts.path,
    format: opts.format,
    width: opts.width,
    height: opts.height,
    landscape: opts.landscape || undefined,
    scale: opts.scale,
    print_background: opts.printBackground || undefined,
    page_ranges: opts.pageRanges,
    margin: opts.margin,
    display_header_footer: opts.displayHeaderFooter || undefined,
    header_template: opts.headerTemplate,
    footer_template: opts.footerTemplate,
    prefer_css_page_size: opts.preferCssPageSize || undefined,
    outline: opts.outline || undefined,
    tagged: opts.tagged || undefined,
  });
  const res = await browserAction(d, { kind: 'pdf', pdf });
  const written = (res.result ?? {}) as { path?: string; bytes?: number };
  if (!res.pdf_url) {
    throw new SandboxError(`the PDF was written to ${written.path} but Gregale could not keep a copy; read it with files.read`);
  }
  const data = await d.conn.controlBytes('GET', `/actions/${res.seq}/pdf`);
  return { path: written.path, bytes: written.bytes, pdfUrl: res.pdf_url, data };
}

export async function screenshot(d: BrowserDeps, fullPage = false): Promise<Uint8Array> {
  const res = await browserAction(d, defined({ kind: 'snapshot', screenshot: true, full_page: fullPage || undefined }));
  if (!res.screenshot_url) {
    if ((res.result ?? {}).screenshot_withheld) {
      throw new SandboxError('card details on the page could not be covered; try again once the page has settled');
    }
    const tooLarge = (res.result ?? {}).screenshot_too_large;
    throw new SandboxError(tooLarge ? "the page's image is over 1 MiB; take the viewport instead" : 'the screenshot was not kept');
  }
  return d.conn.controlBytes('GET', `/actions/${res.seq}/screenshot`);
}

export async function extract(d: BrowserDeps, schema: Record<string, unknown>, opts: BrowserExtractOpts): Promise<Record<string, unknown>> {
  const body = defined({
    integration_id: opts.integrationId,
    model: opts.model,
    schema,
    instruction: opts.instruction,
    selector: opts.selector,
  });
  let res: BrowserAction;
  try {
    res = await browserAction(d, { kind: 'extract', extract: body });
  } catch (err) {
    // A failed extraction's output is a problem document with a stable code.
    let failed: unknown;
    try {
      failed = JSON.parse((err as Error).message);
    } catch {
      throw err;
    }
    const f = failed as { code?: string; detail?: string } | null;
    if (!f || typeof f !== 'object' || !f.code) throw err;
    throw new SandboxError(`${f.detail || 'browser extract failed'} (${f.code})`);
  }
  return { ...(res.result ?? {}) };
}
