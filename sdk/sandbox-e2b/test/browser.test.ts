// adr: 20261201180101 §1 — the TypeScript shim drives the sandbox browser as
// the Python shim does: create options reach apid only with browser: true,
// browser() exposes the DevTools port privately, actions run to their end
// through the actions API, kept screenshots and PDFs come back as bytes, and
// storage state passes through a temporary workspace file Gregale removes.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { InvalidArgumentError, Sandbox, SandboxError } from '../src/index.js';

const API = 'https://api.gregale.test';
const ID = '6c1f0a3e-8a52-4a6f-9d0e-2b7c5e4d1a90';
const JPEG = Uint8Array.from([0xff, 0xd8, 0xff, 0xe0, 1, 2, 3]);
const PDF = Uint8Array.from([0x25, 0x50, 0x44, 0x46, 4, 5]);

type Action = { seq: number; body: Record<string, unknown> };

class FakeBrowser {
  created?: Record<string, unknown>;
  actions: Action[] = [];
  polls = 0;
  execs: string[][] = [];
  files = new Map<string, Uint8Array>();
  removed: string[] = [];
  rules: Record<string, unknown> = {};
  /** What an action answers, by kind; exit 0 with an empty result by default. */
  answer: (a: Action) => Record<string, unknown> = () => ({});

  fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const auth = new Headers(init.headers).get('Authorization');
    const method = init.method ?? 'GET';
    const text = typeof init.body === 'string' ? init.body : '';
    const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    const base = `/v1/sandboxes/${ID}`;
    const sub = url.pathname.slice(base.length);
    const view = () => ({
      id: ID, state: 'ready', kind: 'ephemeral', preset: 'codex', ram_mb: 1024, network: { mode: 'web' }, idle_timeout_s: 300,
      expires_at: '2026-12-16T04:00:00Z', created_at: '2026-12-16T00:00:00Z',
      token: 'sbx-1', token_expires_at: new Date(Date.now() + 900_000).toISOString(),
    });
    if (auth === 'Bearer key-1') {
      if (method === 'POST' && url.pathname === '/v1/sandboxes') {
        this.created = JSON.parse(text);
        return json(201, view());
      }
      if (method === 'GET' && url.pathname === base) return json(200, view());
      if (method === 'POST' && sub === '/ports') {
        const req = JSON.parse(text);
        return json(201, { port: req.port, url: `https://${req.port}-${ID}.preview.test`, preview_token: `tok-${req.port}`, preview_token_expires_at: '2026-12-16T01:00:00Z' });
      }
      if (method === 'POST' && sub === '/actions') {
        const a = { seq: this.actions.length + 1, body: JSON.parse(text) };
        this.actions.push(a);
        return json(202, { seq: a.seq, state: 'queued' });
      }
      const action = /^\/actions\/(\d+)(?:\/(screenshot|pdf))?$/.exec(sub);
      if (action && method === 'GET') {
        const a = this.actions[Number(action[1]) - 1]!;
        if (action[2] === 'screenshot') return new Response(JPEG, { status: 200, headers: { 'Content-Type': 'image/jpeg' } });
        if (action[2] === 'pdf') return new Response(PDF, { status: 200, headers: { 'Content-Type': 'application/pdf' } });
        assert.equal(url.searchParams.get('wait'), '20');
        // The first poll of each action is still running.
        if (this.polls++ % 2 === 0) return json(200, { seq: a.seq, kind: a.body.kind, state: 'running' });
        return json(200, { seq: a.seq, kind: a.body.kind, state: 'done', exit_code: 0, result: {}, ...this.answer(a) });
      }
      if (sub === '/browser/request-rules') {
        if (method === 'PUT') this.rules = { ...JSON.parse(text), revision: 2, applied_revision: 1 };
        return json(200, this.rules);
      }
      return json(404, { code: 'not_found', status: 404 });
    }
    if (auth !== 'Bearer sbx-1') return new Response('404 page not found', { status: 404 });
    if (method === 'POST' && sub === '/exec') {
      const req = JSON.parse(text) as { cmd: string[] };
      this.execs.push(req.cmd);
      return json(200, { stdout: '', stderr: '', exit_code: 0, wall_time_s: 0.01 });
    }
    const path = url.searchParams.get('path') ?? '';
    if (method === 'PUT' && sub === '/files') {
      this.files.set(path, new Uint8Array(await new Response(init.body as BodyInit).arrayBuffer()));
      return json(200, { path, bytes: this.files.get(path)!.byteLength });
    }
    if (method === 'GET' && sub === '/files') {
      const data = this.files.get(path);
      return data ? new Response(data, { status: 200 }) : json(404, { code: 'sandbox_file_not_found', status: 404 });
    }
    if (method === 'POST' && sub === '/files:remove') {
      const req = JSON.parse(text) as { path: string };
      this.removed.push(req.path);
      this.files.delete(req.path);
      return new Response(null, { status: 204 });
    }
    return new Response('404 page not found', { status: 404 });
  };
}

async function create(fake: FakeBrowser, opts: Record<string, unknown> = {}): Promise<Sandbox> {
  return Sandbox.create({ apiKey: 'key-1', apiBase: API, fetch: fake.fetch, browser: true, ...opts });
}

test('browser create options reach apid only with browser: true', async () => {
  const fake = new FakeBrowser();
  await create(fake, {
    browserProfile: { name: 'shop', mode: 'read_only' },
    captureBodies: true,
    allowPaymentFrames: true,
    dialogs: 'leave',
    requestRules: [{ id: 'ads', url: '**/ads/**', action: 'block' }],
    blockResourceTypes: ['font'],
  });
  assert.equal(fake.created?.browser, true);
  assert.deepEqual(fake.created?.browser_profile, { name: 'shop', mode: 'read_only' });
  assert.equal(fake.created?.capture_bodies, true);
  assert.equal(fake.created?.allow_payment_frames, true);
  assert.equal(fake.created?.dialogs, 'leave');
  assert.deepEqual(fake.created?.request_rules, [{ id: 'ads', url: '**/ads/**', action: 'block' }]);
  assert.deepEqual(fake.created?.block_resource_types, ['font']);

  const plain = new FakeBrowser();
  await Sandbox.create({ apiKey: 'key-1', apiBase: API, fetch: plain.fetch });
  assert.equal('browser' in (plain.created ?? {}), false, 'a session without the browser sends no browser key');

  await assert.rejects(Sandbox.create({ apiKey: 'key-1', apiBase: API, fetch: plain.fetch, captureBodies: true, dialogs: 'accept' }), (err: Error) => {
    assert.ok(err instanceof InvalidArgumentError);
    assert.match(err.message, /captureBodies, dialogs need browser: true/);
    return true;
  });
  await assert.rejects(create(plain, { dialogs: 'ignore' as never }), InvalidArgumentError);
});

test('browser() exposes the DevTools port privately with its token', async () => {
  const fake = new FakeBrowser();
  const sbx = await create(fake);
  const b = await sbx.browser();
  assert.equal(b.cdpUrl, `https://9222-${ID}.preview.test`);
  assert.deepEqual(b.headers, { Authorization: 'Bearer tok-9222' });
  assert.equal(b.tokenExpiresAt, '2026-12-16T01:00:00Z');
  assert.equal(fake.execs.length, 1, 'a running browser is not started again');
  assert.equal(sbx.getHost(9222), `9222-${ID}.preview.test`);
});

test('browserAct runs one action to its end; a failed one throws its output', async () => {
  const fake = new FakeBrowser();
  const sbx = await create(fake);
  fake.answer = () => ({ result: { url: 'https://example.com/', title: 'Example' } });
  const res = await sbx.browserAct('click', { selector: '#row', click_count: 2, ref: undefined });
  assert.deepEqual(fake.actions[0]!.body, { selector: '#row', click_count: 2, kind: 'click' });
  assert.equal(res.state, 'done');
  assert.deepEqual(res.result, { url: 'https://example.com/', title: 'Example' });

  fake.answer = () => ({ exit_code: 1, output: 'no element matches #gone\n' });
  await assert.rejects(sbx.browserAct('click', { selector: '#gone' }), (err: Error) => {
    assert.ok(err instanceof SandboxError);
    assert.equal(err.message, 'no element matches #gone');
    return true;
  });
});

test('screenshots and PDFs come back as the kept bytes', async () => {
  const fake = new FakeBrowser();
  const sbx = await create(fake);
  fake.answer = (a) => (a.body.kind === 'pdf' ? { pdf_url: '/pdf', result: { path: '/workspace/page.pdf', bytes: 6 } } : { screenshot_url: '/shot' });
  assert.deepEqual(await sbx.browserScreenshot({ fullPage: true }), JPEG);
  assert.deepEqual(fake.actions[0]!.body, { kind: 'snapshot', screenshot: true, full_page: true });
  const pdf = await sbx.browserPdf({ format: 'A4', printBackground: true, margin: { top: '1cm' } });
  assert.deepEqual(fake.actions[1]!.body, { kind: 'pdf', pdf: { format: 'A4', print_background: true, margin: { top: '1cm' } } });
  assert.deepEqual(pdf, { path: '/workspace/page.pdf', bytes: 6, pdfUrl: '/pdf', data: PDF });

  fake.answer = () => ({ result: { screenshot_too_large: true } });
  await assert.rejects(sbx.browserScreenshot({ fullPage: true }), /over 1 MiB; take the viewport/);
  fake.answer = () => ({ result: { screenshot_withheld: true } });
  await assert.rejects(sbx.browserScreenshot(), /card details/);
});

test('capture reads, dialogs and request rules use the actions API fields', async () => {
  const fake = new FakeBrowser();
  const sbx = await create(fake);
  await sbx.browserNetwork({ limit: 10, after: 0, urlContains: 'api', errorsOnly: true });
  await sbx.browserConsole({ level: 'error' });
  await sbx.browserNetworkBody(7);
  await sbx.browserHar();
  await sbx.browserAnswerDialog(true, 'yes');
  assert.deepEqual(
    fake.actions.map((a) => a.body),
    [
      { kind: 'network', limit: 10, url_contains: 'api', errors_only: true },
      { kind: 'console', level: 'error' },
      { kind: 'network_body', entry: 7 },
      { kind: 'har' },
      { kind: 'snapshot', dialog: { accept: true, text: 'yes' } },
    ],
  );
  await assert.rejects(sbx.browserAnswerDialog(false, 'no'), InvalidArgumentError);

  const set = await sbx.setBrowserRequestRules({ blockResourceTypes: ['image'] });
  assert.deepEqual(set, { block_resource_types: ['image'], revision: 2, applied_revision: 1 });
  assert.deepEqual(await sbx.browserRequestRules(), set);
});

test('storage state passes through a temporary workspace file', async () => {
  const fake = new FakeBrowser();
  const state = { cookies: [{ name: 'sid', value: 's3cret', domain: 'example.com', path: '/' }], origins: [] };
  fake.answer = (a) => {
    const ss = a.body.storage_state as { path: string } | undefined;
    if (a.body.kind === 'storage_state_import') return { result: { cookies: 1, origins: 0, skipped: 0 } };
    if (a.body.kind === 'storage_state_export') fake.files.set(ss!.path.replace('/workspace/', ''), new TextEncoder().encode(JSON.stringify(state)));
    return {};
  };
  const sbx = await create(fake, { storageState: state });
  const imported = fake.actions[0]!.body;
  assert.equal(imported.kind, 'storage_state_import');
  const importPath = (imported.storage_state as { path: string; remove: boolean }).path;
  assert.match(importPath, /^\/workspace\/\.gregale-storage-state-[0-9a-f]{16}\.json$/);
  assert.equal((imported.storage_state as { remove: boolean }).remove, true);

  assert.deepEqual(await sbx.browserStorageState(), state);
  const exportPath = (fake.actions[1]!.body.storage_state as { path: string }).path;
  assert.notEqual(exportPath, importPath);
  assert.deepEqual(fake.removed, [exportPath.replace('/workspace/', '')], 'the exported file is removed after it is read');

  await assert.rejects(sbx.browserLoadStorageState(new Uint8Array((4 << 20) + 1)), /over 4 MiB/);
});

test('a failed extraction throws its detail and code', async () => {
  const fake = new FakeBrowser();
  const sbx = await create(fake);
  fake.answer = () => ({ exit_code: 1, output: JSON.stringify({ code: 'sandbox_extract_invalid_output', detail: 'the answer did not match the schema' }) });
  await assert.rejects(sbx.browserExtract({ type: 'object' }, { integrationId: 'int-1', model: 'm' }), (err: Error) => {
    assert.equal(err.message, 'the answer did not match the schema (sandbox_extract_invalid_output)');
    return true;
  });
  assert.deepEqual(fake.actions[0]!.body, { kind: 'extract', extract: { integration_id: 'int-1', model: 'm', schema: { type: 'object' } } });

  fake.answer = () => ({ result: { data: { price: 3 }, url: 'https://example.com/' } });
  assert.deepEqual(await sbx.browserExtract({ type: 'object' }, { integrationId: 'int-1', model: 'm', selector: '#p' }), {
    data: { price: 3 },
    url: 'https://example.com/',
  });
});
