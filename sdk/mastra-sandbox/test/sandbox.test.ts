// adr: 20261027090013 §12 — a Gregale session is a Mastra workspace sandbox:
// start creates a session or reconnects to one, a command's arguments, cwd,
// env overlay and timeout reach POST …/exec, a failing or timed-out command is
// a result rather than an exception, files go through the file API, a port's
// preview URL carries its token, an ephemeral session is not paused, and
// Mastra's own execute-command tool runs through the provider.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { WORKSPACE_TOOLS, Workspace, createWorkspaceTools } from '@mastra/core/workspace';
import { GregaleSandbox, shellQuote } from '../src/index.js';

const API = 'https://api.gregale.test';
const ID = '6c1f0a3e-8a52-4a6f-9d0e-2b7c5e4d1a90';

type Exec = { cmd: string[]; workdir?: string; env?: Record<string, string>; timeout_ms?: number };

class FakeGregale {
  kind: 'ephemeral' | 'persistent' = 'ephemeral';
  state = 'ready';
  creates: Record<string, unknown>[] = [];
  reads = 0;
  execs: Exec[] = [];
  files = new Map<string, string>();
  paused = 0;
  deleted = 0;
  /** The session has ended: calls answer 404 sandbox_not_found until the next create. */
  gone = false;
  /** DELETE fails this many times first. */
  failDeletes = 0;
  /** What POST …/exec answers. */
  answer: Record<string, unknown> = { stdout: '', stderr: '', exit_code: 0, wall_time_s: 0.01 };

  fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const method = init.method ?? 'GET';
    const headers = new Headers(init.headers);
    const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    const base = `/v1/sandboxes/${ID}`;
    const sub = url.pathname.slice(base.length);
    const view = () => ({
      id: ID, state: this.state, kind: this.kind, preset: 'ubuntu', ram_mb: 1024, network: { mode: 'registries' }, idle_timeout_s: 300,
      expires_at: '2026-12-16T04:00:00Z', created_at: '2026-12-16T00:00:00Z',
      token: 'sbx-1', token_expires_at: new Date(Date.now() + 900_000).toISOString(),
    });
    if (method === 'POST' && url.pathname === '/v1/sandboxes') {
      this.creates.push(JSON.parse(String(init.body)));
      this.gone = false;
      return json(201, view());
    }
    if (!url.pathname.startsWith(base)) return json(404, { code: 'not_found', detail: url.pathname });
    if (this.gone && !(method === 'POST' && url.pathname === '/v1/sandboxes')) {
      return json(404, { code: 'sandbox_not_found', detail: 'the session has ended' });
    }
    if (method === 'GET' && sub === '') {
      this.reads++;
      return json(200, view());
    }
    if (method === 'DELETE' && sub === '') {
      if (this.failDeletes > 0) {
        this.failDeletes--;
        return json(400, { code: 'validation', detail: 'try again' });
      }
      this.deleted++;
      return new Response(null, { status: 204 });
    }
    if (method === 'POST' && sub === '/pause') {
      this.paused++;
      this.state = 'paused';
      return json(202, view());
    }
    if (method === 'POST' && sub === '/exec') {
      this.execs.push(JSON.parse(String(init.body)));
      if (headers.get('Accept') === 'text/event-stream') {
        const a = this.answer;
        const frames = [
          a.stdout ? `event: stdout\ndata: ${JSON.stringify(a.stdout)}\n\n` : '',
          a.stderr ? `event: stderr\ndata: ${JSON.stringify(a.stderr)}\n\n` : '',
          `event: result\ndata: ${JSON.stringify({ ...a, stdout: '', stderr: '' })}\n\n`,
        ].join('');
        return new Response(frames, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
      }
      return json(200, this.answer);
    }
    if (sub === '/files' && method === 'PUT') {
      this.files.set(url.searchParams.get('path')!, await new Response(init.body).text());
      return new Response(null, { status: 204 });
    }
    if (method === 'POST' && sub === '/ports') {
      const req = JSON.parse(String(init.body));
      return json(201, { port: req.port, url: `https://${req.port}-${ID}.preview.test`, preview_token: req.visibility === 'public' ? undefined : `tok-${req.port}` });
    }
    return json(404, { code: 'not_found', detail: `${method} ${sub}` });
  };
}

function sandbox(fake: FakeGregale, opts: ConstructorParameters<typeof GregaleSandbox>[0] = {}) {
  return new GregaleSandbox({ ...opts, sandboxOptions: { apiKey: 'key-1', apiBase: API, fetch: fake.fetch, ...opts.sandboxOptions } });
}

test('start creates a session once, then reconnects to it', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake, { sandboxOptions: { network: 'web' } });
  assert.deepEqual(await sbx.start(), { outcome: 'created' });
  assert.equal(sbx.status, 'running');
  assert.equal(sbx.sandboxId, ID);
  assert.equal(fake.creates.length, 1);
  assert.equal(fake.creates[0]!.preset ?? fake.creates[0]!.template, 'ubuntu');
  // An ephemeral session cannot pause; stop leaves it to freeze when idle.
  await sbx._stop();
  assert.equal(sbx.status, 'stopped');
  assert.equal(fake.paused, 0);
  assert.deepEqual(await sbx.start(), { outcome: 'connected' });
  assert.equal(fake.creates.length, 1);
  await sbx._destroy();
  assert.equal(fake.deleted, 1);
  assert.equal(sbx.status, 'destroyed');
});

test('a persistent session pauses on stop and a sandboxId reattaches', async () => {
  const fake = new FakeGregale();
  fake.kind = 'persistent';
  const sbx = sandbox(fake, { sandboxId: ID });
  assert.deepEqual(await sbx.start(), { outcome: 'connected' });
  assert.equal(fake.creates.length, 0);
  await sbx._stop();
  assert.equal(fake.paused, 1);
});

test('a session this sandbox made that has ended is replaced; a named one fails', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  await sbx.start();
  await sbx._stop();
  fake.gone = true; // idle expiry or its lifetime ended it; the next create brings one back
  assert.deepEqual(await sbx.start(), { outcome: 'created' });
  assert.equal(fake.creates.length, 2);
  assert.equal(sbx.status, 'running');

  const gone = new FakeGregale();
  gone.gone = true;
  await assert.rejects(sandbox(gone, { sandboxId: ID }).start(), /ended/);
  assert.equal(gone.creates.length, 0);
});

test('a failed destroy can be retried', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  await sbx.start();
  fake.failDeletes = 1;
  await assert.rejects(sbx._destroy());
  await sbx._destroy();
  assert.equal(fake.deleted, 1);
});

test('output cut at the plan cap is marked truncated', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  fake.answer = { stdout: 'x', stderr: '', exit_code: 0, output_truncated: true, wall_time_s: 0.01 };
  const res = await sbx.executeCommand('yes');
  assert.equal(res.stdoutTruncated, true);
  assert.match(res.stderr, /output truncated/);
  fake.answer = { stdout: 'x', stderr: '', exit_code: 0, wall_time_s: 0.01 };
  assert.equal((await sbx.executeCommand('echo x')).stdoutTruncated, undefined);
});

test('executeCommand sends quoted args, cwd, the env overlay and the timeout', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake, { env: { A: '1', DROP: undefined }, workingDirectory: '/workspace/app' });
  sbx.setEnv((env) => ({ ...env, B: '2' }));
  fake.answer = { stdout: 'ok\n', stderr: '', exit_code: 0, wall_time_s: 0.01 };
  const res = await sbx.executeCommand('grep', ['-n', "it's here", 'a b.txt'], { timeout: 5_000, env: { C: '3' } });
  assert.equal(res.success, true);
  assert.equal(res.stdout, 'ok\n');
  assert.equal(res.command, `grep -n 'it'\\''s here' 'a b.txt'`);
  const exec = fake.execs.at(-1)!;
  assert.deepEqual(exec.cmd, ['/bin/bash', '-l', '-c', `grep -n 'it'\\''s here' 'a b.txt'`]);
  assert.equal(exec.workdir, '/workspace/app');
  assert.deepEqual(exec.env, { A: '1', B: '2', C: '3' });
  assert.equal(exec.timeout_ms, 5_000);
});

test('a failing command and a timed-out one are results, not exceptions', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  fake.answer = { stdout: '', stderr: 'nope\n', exit_code: 2, wall_time_s: 0.01 };
  const failed = await sbx.executeCommand('false');
  assert.deepEqual([failed.success, failed.exitCode, failed.stderr], [false, 2, 'nope\n']);
  fake.answer = { stdout: 'tick\n', stderr: '', exit_code: -1, timed_out: true, wall_time_s: 2 };
  const slow = await sbx.executeCommand('sleep 99', [], { timeout: 2_000 });
  assert.deepEqual([slow.success, slow.exitCode, slow.timedOut, slow.stdout], [false, 124, true, 'tick\n']);
  assert.match(slow.stderr, /timed out after 2000ms/);
});

test('writeFiles goes through the file API and sets a mode with chmod', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  await sbx.writeFiles([
    { path: '/workspace/a.txt', content: 'alpha' },
    { path: '/workspace/bin/run.sh', content: Buffer.from('#!/bin/sh\n'), mode: 0o755 },
  ]);
  assert.equal(fake.files.get('a.txt'), 'alpha');
  assert.equal(fake.files.get('bin/run.sh'), '#!/bin/sh\n');
  assert.deepEqual(fake.execs.at(-1)!.cmd.at(-1), 'chmod 755 /workspace/bin/run.sh');
});

test('a port URL carries a private port preview token', async () => {
  const fake = new FakeGregale();
  const priv = sandbox(fake);
  assert.equal(await priv.networking.getPortUrl(3000), `https://3000-${ID}.preview.test/?gregale_preview_token=tok-3000`);
  const pub = sandbox(fake, { sandboxOptions: { portVisibility: 'public' } });
  assert.equal(await pub.networking.getPortUrl(8080), `https://8080-${ID}.preview.test/`);
});

test("Mastra's execute-command tool runs through the provider", async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  const workspace = new Workspace({ sandbox: sbx });
  await workspace.init();
  const tools = (await createWorkspaceTools(workspace)) as Record<string, { execute?: (input: unknown, ctx?: unknown) => Promise<unknown> }>;
  const tool = tools[WORKSPACE_TOOLS.SANDBOX.EXECUTE_COMMAND];
  assert.ok(tool?.execute, `tools: ${Object.keys(tools).join(', ')}`);
  fake.answer = { stdout: 'hello from gregale\n', stderr: '', exit_code: 0, wall_time_s: 0.01 };
  const out = await tool.execute({ command: 'echo hello from gregale' }, { workspace });
  assert.match(String(out), /hello from gregale/);
  assert.match(fake.execs.at(-1)!.cmd.at(-1)!, /echo hello from gregale/);
  await workspace.destroy();
  assert.equal(fake.deleted, 1);
});

test('shellQuote leaves plain words and quotes the rest', () => {
  assert.equal(shellQuote('a-b_c/d.e=f:g@h%i+j,k'), 'a-b_c/d.e=f:g@h%i+j,k');
  assert.equal(shellQuote(''), "''");
  assert.equal(shellQuote('$(x)'), "'$(x)'");
});
