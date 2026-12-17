// adr: 20261027090013 §12 — a Gregale session is a Deep Agents sandbox
// backend: execute maps to POST …/exec with the command's timeout, output and
// exit code come back the way Deep Agents expects (stderr tagged, a timeout as
// 124), file transfers go through the session's file API one result per file,
// and Deep Agents' own file tools work over those three primitives.

import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { test } from 'node:test';
import { isSandboxBackend } from 'deepagents';
import { CommandExitError, NotFoundError, Sandbox } from '@gregale/sandbox-e2b';
import { DEFAULT_TIMEOUT_S, GregaleSandbox } from '../src/index.js';

const API = 'https://api.gregale.test';
const ID = '0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10';

type Exec = { cmd: string[]; timeout_ms?: number };

/** Just enough of apid and the gateway for one ready session. */
class FakeGregale {
  execs: Exec[] = [];
  answer: Record<string, unknown> = { stdout: '', stderr: '', exit_code: 0, wall_time_s: 0.01 };
  /** POST …/exec refuses with this problem instead of answering. */
  refuse?: { status: number; code: string; detail: string };
  files = new Map<string, Uint8Array>();
  ended = false;

  fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const method = init.method ?? 'GET';
    const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    const base = `/v1/sandboxes/${ID}`;
    const view = {
      id: ID, state: 'ready', kind: 'ephemeral', preset: 'ubuntu', ram_mb: 1024, network: { mode: 'registries' }, idle_timeout_s: 300,
      expires_at: '2026-12-16T04:00:00Z', created_at: '2026-12-16T00:00:00Z',
      token: 'sbx-1', token_expires_at: new Date(Date.now() + 900_000).toISOString(),
    };
    if (method === 'POST' && url.pathname === '/v1/sandboxes') return json(201, view);
    if (method === 'GET' && url.pathname === base) return json(200, view);
    if (method === 'POST' && url.pathname === `${base}/exec`) {
      this.execs.push(JSON.parse(String(init.body)));
      if (this.refuse) return json(this.refuse.status, { code: this.refuse.code, detail: this.refuse.detail });
      return json(200, this.answer);
    }
    if (url.pathname === `${base}/files`) {
      if (this.ended) return json(404, { code: 'sandbox_not_found', detail: 'the session has ended' });
      const path = url.searchParams.get('path')!;
      if (method === 'PUT') {
        this.files.set(path, new Uint8Array(await new Response(init.body).arrayBuffer()));
        return new Response(null, { status: 204 });
      }
      const data = this.files.get(path);
      if (!data) return json(404, { code: 'sandbox_entry_not_found', detail: `${path}: no such file` });
      return new Response(data, { status: 200, headers: { 'Content-Type': 'application/octet-stream' } });
    }
    return json(404, { code: 'not_found', detail: `${method} ${url.pathname}` });
  };
}

async function throughTheShim(): Promise<{ fake: FakeGregale; backend: GregaleSandbox }> {
  const fake = new FakeGregale();
  const sandbox = await Sandbox.create('ubuntu', { apiKey: 'key-1', apiBase: API, fetch: fake.fetch });
  return { fake, backend: new GregaleSandbox({ sandbox }) };
}

const bytes = (s: string) => new TextEncoder().encode(s);

test('is a Deep Agents sandbox backend named by the session id', async () => {
  const { backend } = await throughTheShim();
  assert.ok(isSandboxBackend(backend));
  assert.equal(backend.id, ID);
  assert.throws(() => new GregaleSandbox({ sandbox: backend.sandbox, timeout: 0 }), RangeError);
});

test('execute sends the command and its timeout', async () => {
  const { fake, backend } = await throughTheShim();
  fake.answer = { stdout: 'hi\n', stderr: '', exit_code: 0, wall_time_s: 0.01 };
  assert.deepEqual(await backend.execute('echo hi'), { output: 'hi\n', exitCode: 0, truncated: false });
  assert.deepEqual(fake.execs.at(-1)!.cmd, ['/bin/bash', '-l', '-c', 'echo hi']);
  assert.equal(fake.execs.at(-1)!.timeout_ms, DEFAULT_TIMEOUT_S * 1000);
  await backend.execute('sleep 1', { timeout: 30 });
  assert.equal(fake.execs.at(-1)!.timeout_ms, 30_000);
  // 0 asks some backends for no limit; Gregale always has one.
  await backend.execute('sleep 1', { timeout: 0 });
  assert.equal(fake.execs.at(-1)!.timeout_ms, DEFAULT_TIMEOUT_S * 1000);
});

test('a failing command is a result, not an exception', async () => {
  const { fake, backend } = await throughTheShim();
  fake.answer = { stdout: 'partial\n', stderr: 'boom\n', exit_code: 2, wall_time_s: 0.01 };
  assert.deepEqual(await backend.execute('false'), { output: 'partial\n\n<stderr>boom</stderr>', exitCode: 2, truncated: false });
});

test('a timeout reports 124 with the partial output', async () => {
  const { fake, backend } = await throughTheShim();
  fake.answer = { stdout: 'tick\n', stderr: '', exit_code: -1, timed_out: true, wall_time_s: 5 };
  const res = await backend.execute('sleep 99', { timeout: 5 });
  assert.equal(res.exitCode, 124);
  assert.equal(res.output, 'Command timed out after 5 seconds\ntick\n');
});

test('output cut at the plan cap is marked truncated', async () => {
  const { fake, backend } = await throughTheShim();
  fake.answer = { stdout: 'x'.repeat(10), stderr: '', exit_code: 0, output_truncated: true, wall_time_s: 0.01 };
  assert.equal((await backend.execute('yes')).truncated, true);
  fake.answer = { stdout: 'x', stderr: '', exit_code: 1, output_truncated: true, wall_time_s: 0.01 };
  const failed = await backend.execute('yes; false');
  assert.deepEqual([failed.exitCode, failed.truncated], [1, true]);
  fake.answer = { stdout: 'x', stderr: '', exit_code: 0, wall_time_s: 0.01 };
  assert.equal((await backend.execute('echo x')).truncated, false);
});

test('an API failure is an error result the agent can read', async () => {
  const { fake, backend } = await throughTheShim();
  fake.refuse = { status: 400, code: 'validation', detail: 'timeout_ms is above the plan cap' };
  const res = await backend.execute('echo hi', { timeout: 99_999 });
  assert.equal(res.exitCode, 1);
  assert.match(res.output, /^Error: .*plan cap/);
});

test('an ended session is not a missing file', async () => {
  const { fake, backend } = await throughTheShim();
  fake.ended = true;
  const [down] = await backend.downloadFiles(['/workspace/a.txt']);
  const [up] = await backend.uploadFiles([['/workspace/a.txt', bytes('x')]]);
  for (const err of [down!.error, up!.error]) {
    assert.notEqual(err, 'file_not_found');
    assert.match(String(err), /sandbox session has ended/);
  }
});

test('files round-trip inside the workspace, one result per file', async () => {
  const { fake, backend } = await throughTheShim();
  const up = await backend.uploadFiles([['/workspace/a/b.txt', bytes('hello')], ['relative.txt', bytes('x')]]);
  assert.deepEqual(up, [{ path: '/workspace/a/b.txt', error: null }, { path: 'relative.txt', error: 'invalid_path' }]);
  assert.deepEqual([...fake.files.keys()], ['a/b.txt']);
  const down = await backend.downloadFiles(['/workspace/a/b.txt', '/workspace/missing.txt', 'x']);
  assert.deepEqual(
    down.map((r) => [r.path, r.content && new TextDecoder().decode(r.content), r.error]),
    [['/workspace/a/b.txt', 'hello', null], ['/workspace/missing.txt', null, 'file_not_found'], ['x', null, 'invalid_path']],
  );
});

/**
 * A stand-in session that runs commands with the local bash, so Deep Agents'
 * own file tools exercise the backend's output format end to end.
 */
function localSession(): Sandbox {
  const run = async (cmd: string) => {
    try {
      const stdout = execFileSync('/bin/bash', ['-c', cmd], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
      return { exitCode: 0, stdout, stderr: '' };
    } catch (err) {
      const e = err as { stdout?: string; stderr?: string; status?: number };
      throw new CommandExitError({ exitCode: e.status ?? 1, stdout: e.stdout ?? '', stderr: e.stderr ?? '' });
    }
  };
  const read = async (path: string) => {
    try {
      return new Uint8Array(readFileSync(path));
    } catch {
      throw new NotFoundError(`no such file: ${path}`);
    }
  };
  const write = async (path: string, data: Uint8Array) => {
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, data);
  };
  return { sandboxId: 'local', commands: { run }, files: { read, write } } as unknown as Sandbox;
}

test("Deep Agents' write, read, edit and delete work over the backend", async (t) => {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'gregale-deepagents-')));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const backend = new GregaleSandbox({ sandbox: localSession() });
  const path = `${root}/src/app.py`;
  assert.equal((await backend.write(path, "print('hello')\n")).error, undefined);
  const read = await backend.read(path);
  assert.equal(read.error, undefined);
  assert.match(String(read.content), /print\('hello'\)/);
  const edit = await backend.edit(path, 'hello', 'gregale');
  assert.equal(edit.error, undefined);
  assert.equal(edit.occurrences, 1);
  assert.equal(readFileSync(path, 'utf8'), "print('gregale')\n");
  assert.ok((await backend.read(`${root}/nope.py`)).error);
  assert.equal((await backend.delete(path)).error, undefined);
  assert.ok((await backend.delete(path)).error);
});

test("Deep Agents' ls, grep and glob work over the backend", async (t) => {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'gregale-deepagents-')));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const backend = new GregaleSandbox({ sandbox: localSession() });
  await backend.write(`${root}/a.txt`, 'needle one\n');
  await backend.write(`${root}/sub/b.txt`, 'haystack\nneedle two\n');
  const ls = await backend.ls(root);
  assert.equal(ls.error, undefined);
  assert.deepEqual(ls.files!.map((e) => e.path.replace(/\/$/, '')).sort(), [`${root}/a.txt`, `${root}/sub`]);
  const grep = await backend.grep('needle', root);
  assert.equal(grep.error, undefined);
  assert.deepEqual(grep.matches!.map((m) => [m.path, m.line]).sort(), [[`${root}/a.txt`, 1], [`${root}/sub/b.txt`, 2]]);
  const glob = await backend.glob('**/*.txt', root);
  assert.equal(glob.error, undefined);
  // Deep Agents' sandbox glob answers paths relative to the search base.
  assert.deepEqual(glob.files!.map((m) => m.path).sort(), ['a.txt', 'sub/b.txt']);
});
