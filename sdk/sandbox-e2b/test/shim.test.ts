// adr: 20261027090013 §12 — E2B-style code runs on Gregale by changing the
// import and the API key: Sandbox.create/connect/list/kill, commands in the
// foreground (streamed when callbacks are given) and background, files in
// and outside /workspace, ports and their preview tokens, terminals and
// command input (step 12); unsupported calls fail with an error naming the
// call and the alternative.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { CommandExitError, FilesystemEventType, InvalidArgumentError, NotFoundError, Sandbox, SandboxError, SandboxNotFoundError, UnsupportedError, VolumeVersionBehindError, type FilesystemEvent } from '../src/index.js';

const API = 'https://api.gregale.test';
const ID = '0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10';

type Exec = {
  cmd: string[];
  env?: Record<string, string>;
  run_as?: string;
  workdir?: string;
  timeout_ms?: number;
  background?: boolean;
  tty?: boolean;
  rows?: number;
  cols?: number;
  reseed_on_fork?: boolean;
};

const FORK = 'f0f0f0f0-0000-4000-8000-000000000001';
const FORK2 = 'f0f0f0f0-0000-4000-8000-000000000002';

class FakeGregale {
  state = 'queued';
  kind = 'ephemeral';
  controls: string[] = [];
  forkReq?: Record<string, unknown>;
  /** The second fork of a request fails to start. */
  failFork = false;
  forksDeleted: string[] = [];
  checkpointReq?: Record<string, unknown>;
  checkpointPolls = 0;
  /** ADR-20261209094558 amendment 1: resume bodies, and agentd's refusal. */
  resumeBodies: Record<string, unknown>[] = [];
  pauseBodies: Record<string, unknown>[] = [];
  refuseResume = false;
  outcome?: { code: string; message?: string };
  created?: Record<string, unknown>;
  mcp?: Record<string, unknown>;
  patched?: Record<string, unknown>;
  deleted = 0;
  execs: Exec[] = [];
  files = new Map<string, Uint8Array>();
  ports: Record<string, unknown>[] = [];
  tcpAnswer: string | undefined;
  /** An apid of the previous release answers the address even to tcp: false. */
  keepTcp = false;
  /** An apid of the previous release: it ignores allowed_ips. */
  ignoreAllowlist = false;
  background = new Map<string, { out: string; polls: number; finishAfter: number; exit: number; killed?: boolean }>();
  inputs: { handle: string; data?: string; eof?: boolean; rows?: number; cols?: number }[] = [];
  sessionEnv?: Record<string, string>;
  code: Record<string, unknown>[] = [];
  /** Stream the first result as an "output" event, as a current gateway does. */
  /** The session is from before the files API reached outside /workspace. */
  insideOnly = false;
  runAs: (string | undefined)[] = [];
  reads: Record<string, string>[] = [];
  /** Whether a command read may wait for output. */
  waits: 'yes' | 'no' | 'busy' = 'yes';
  streamOutputs = false;
  watches: Record<string, string>[] = [];
  links: Record<string, unknown>[] = [];
  /** A code /stats answers with instead of samples. */
  statsRefusal?: { status: number; code: string };

  fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const headers = new Headers(init.headers);
    const auth = headers.get('Authorization');
    const method = init.method ?? 'GET';
    const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    const text = typeof init.body === 'string' ? init.body : '';
    const base = `/v1/sandboxes/${ID}`;
    const path = url.pathname;
    if (auth === 'Bearer key-1') {
      if (method === 'POST' && path === '/v1/sandboxes') {
        this.created = JSON.parse(text);
        if (this.created?.kind) this.kind = String(this.created.kind);
        return json(201, this.view());
      }
      if (method === 'POST' && path === `${base}/checkpoints`) {
        this.checkpointReq = JSON.parse(text);
        return json(202, { id: 'kp-1', name: 'warm', state: 'saving' });
      }
      if (method === 'GET' && path === '/v1/sandbox-checkpoints/warm') {
        this.checkpointPolls++;
        return json(200, { id: 'kp-1', name: 'warm', state: this.checkpointPolls >= 2 ? 'ready' : 'saving' });
      }
      if (method === 'GET' && path === `/v1/sandboxes/${FORK2}`) return json(200, { ...this.view(), id: FORK2, state: this.failFork ? 'failed' : 'ready' });
      if (method === 'DELETE' && (path === `/v1/sandboxes/${FORK}` || path === `/v1/sandboxes/${FORK2}`)) {
        this.forksDeleted.push(path.slice('/v1/sandboxes/'.length));
        return json(200, { ...this.view(), state: 'closed' });
      }
      if (method === 'GET' && path === `/v1/sandboxes/${FORK}`) return json(200, { ...this.view(), id: FORK, state: 'ready', kind: 'ephemeral', forked_from: ID });
      if (method === 'POST' && /^\/(pause|resume|fork)$/.test(path.slice(base.length))) {
        const op = path.slice(base.length);
        this.controls.push(op);
        if (op === '/pause') {
          this.pauseBodies.push(text ? JSON.parse(text) : {});
          this.state = 'pausing';
        } else if (op === '/resume') {
          const req = text ? JSON.parse(text) : {};
          this.resumeBodies.push(req);
          this.state = 'resuming';
          this.outcome = undefined;
          if (this.refuseResume && !req.accept_older_volume_versions) {
            this.state = 'paused';
            this.outcome = { code: 'sandbox_volume_version_behind', message: 'accept the older version' };
          }
        }
        else if (op === '/fork') {
          this.forkReq = JSON.parse(text);
          return json(201, { forks: [FORK, FORK2].slice(0, Number(this.forkReq?.count)).map((id) => ({ ...this.view(), id, state: 'queued', kind: 'ephemeral', forked_from: ID })) });
        }
        return json(202, this.view());
      }
      if (method === 'GET' && path === '/v1/sandboxes') return json(200, { items: [this.view()], next_before: '' });
      if (path === `/v1/sandboxes/${'1'.repeat(8)}-0000-0000-0000-000000000000`) return json(404, { code: 'sandbox_not_found', status: 404 });
      if (method === 'GET' && path === base) {
        if (this.state === 'queued' || this.state === 'resuming') this.state = 'ready';
        else if (this.state === 'pausing') this.state = 'paused';
        return json(200, this.view());
      }
      if (method === 'PATCH' && path === base) {
        this.patched = JSON.parse(text);
        return json(200, this.view());
      }
      if (method === 'DELETE' && path === base) {
        this.deleted++;
        this.state = 'closed';
        return json(200, this.view());
      }
      if (method === 'POST' && path === `${base}/ports`) {
        const req = JSON.parse(text);
        this.ports.push(req);
        const tcp = req.tcp === true || (req.tcp === false && this.keepTcp) ? (this.tcpAnswer ?? `tcp.test:${50000 + req.port}`) : '';
        return json(201, {
          port: req.port,
          url: `https://${req.port}-${ID}.preview.test`,
          ...(req.visibility === 'private' ? { preview_token: 'sbxp1.tok' } : {}),
          ...(tcp ? { tcp_public_port: Number(tcp.slice(tcp.lastIndexOf(':') + 1)), tcp_address: tcp } : {}),
          ...(req.allowed_ips?.length && !this.ignoreAllowlist ? { allowed_ips: req.allowed_ips } : {}),
        });
      }
      if (method === 'GET' && path === `${base}/ports`) {
        return json(200, { items: [{ port: 8080, url: `https://8080-${ID}.preview.test` }, { port: 5432, url: `https://5432-${ID}.preview.test`, tcp_public_port: 55432, tcp_address: 'tcp.test:55432' }] });
      }
      if (method === 'POST' && path === `${base}/file-links`) {
        const req = JSON.parse(text);
        this.links.push(req);
        const route = req.op === 'write' ? 'files:upload' : 'files:download';
        return json(201, { path: req.path, op: req.op, url: `${base}/${route}?gregale_file_token=sbxf1.tok`, expires_at: '2026-11-05T01:00:00Z' });
      }
    }
    if (auth !== 'Bearer sbx-1' || !path.startsWith(base)) return new Response('404 page not found', { status: 404 });
    const sub = path.slice(base.length);
    const rel = url.searchParams.get('path') ?? '';
    if (method === 'POST' && sub === '/exec') {
      const req = JSON.parse(text) as Exec;
      this.execs.push(req);
      const script = req.cmd.at(-1) ?? '';
      if (req.background) {
        const handle = `c${this.background.size + 1}`;
        const out = req.tty ? '$ ' : 'serving\n';
        this.background.set(handle, { out, polls: 0, finishAfter: script.includes('server') || req.tty ? 100 : 1, exit: 0 });
        return json(202, { handle, exit_code: 0, wall_time_ms: 0 });
      }
      const exit = script.includes('false') ? 1 : 0;
      if (script.includes('base64 < ')) return json(200, { stdout: Buffer.from('outside').toString('base64') + '\n', stderr: '', exit_code: 0, wall_time_s: 0 });
      if (headers.get('Accept') === 'text/event-stream') {
        const body = ['event: stdout\ndata: "line 1\\n"\n\n', 'event: stderr\ndata: "warn\\n"\n\n', `event: result\ndata: {"exit_code":${exit},"stdout":"","stderr":"","wall_time_s":0.1}\n\n`].join('');
        return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
      }
      return json(200, { stdout: `out:${script}`, stderr: exit ? 'boom' : '', exit_code: exit, wall_time_s: 0.1 });
    }
    if (method === 'GET' && sub === '/exec') {
      return json(200, { commands: [...this.background].map(([handle, c]) => ({ handle, argv: ['/bin/bash', '-l', '-c', 'npm run server'], running: c.polls < c.finishAfter && !c.killed })) });
    }
    const toInput = /^\/exec\/(c\d+)\/input$/.exec(sub);
    if (toInput && method === 'POST') {
      const c = this.background.get(toInput[1]!);
      if (!c) return json(404, { code: 'sandbox_entry_not_found', status: 404 });
      this.inputs.push({ handle: toInput[1]!, ...JSON.parse(text) });
      return json(200, { handle: toInput[1], argv: [], running: true });
    }
    const one = /^\/exec\/(c\d+)$/.exec(sub);
    if (one) {
      const c = this.background.get(one[1]!);
      if (!c) return json(404, { code: 'sandbox_entry_not_found', status: 404 });
      if (method === 'DELETE') {
        c.killed = true;
        c.exit = 137;
        return json(200, {});
      }
      c.polls++;
      const running = c.polls < c.finishAfter && !c.killed;
      const offset = Number(url.searchParams.get('stdout_offset'));
      this.reads.push(Object.fromEntries(url.searchParams));
      const waitFor = url.searchParams.get('wait_for');
      if (waitFor && this.waits === 'busy') return json(429, { code: 'sandbox_busy', status: 429 });
      return json(200, {
        handle: one[1],
        running,
        exit_code: c.exit,
        stdout: Buffer.from(c.out.slice(offset)).toString('base64'),
        stderr: null,
        stdout_offset: c.out.length,
        stderr_offset: 0,
        ...(waitFor && this.waits === 'yes' ? { waited_for: waitFor } : {}),
      });
    }
    if (sub.startsWith('/files')) {
      const named = text && sub !== '/files' ? JSON.parse(text) : {};
      this.runAs.push(url.searchParams.get('run_as') ?? named.run_as);
      const paths = [rel, named.path, named.from, named.to].filter((p): p is string => typeof p === 'string');
      if (this.insideOnly && paths.some((p) => p.startsWith('/'))) return json(422, { code: 'sandbox_unsupported', status: 422, detail: 'files outside /workspace: this session was started before they worked. Start a new session, or use a command' });
      if (sub === '/files:rename' && named.to.startsWith('/tmp/') !== named.from.startsWith('/tmp/')) {
        return json(422, { code: 'sandbox_unsupported', status: 422, detail: `${named.from} and ${named.to} are on different filesystems; move it with a command` });
      }
    }
    switch (`${method} ${sub}`) {
      case 'POST /code': {
        const req = JSON.parse(text);
        this.code.push(req);
        const exec = {
          results: [
            { data: { 'image/png': 'iVBORw0KGgo=', 'text/plain': '<Figure>' } },
            { data: { 'text/plain': '42' }, is_main_result: true },
          ],
          logs: { stdout: ['hi\n'], stderr: [] },
          ...(req.code.includes('1/0') ? { error: { name: 'ZeroDivisionError', value: 'division by zero', traceback: 'Traceback' } } : {}),
          execution_count: 2,
        };
        if (headers.get('Accept') === 'text/event-stream') {
          // A current gateway streams each result as an "output" event as it
          // comes; an older one only lists them in the result.
          const outputs = this.streamOutputs ? `event: output\ndata: ${JSON.stringify(exec.results[0])}\n\nevent: stdout\ndata: "late\\n"\n\n` : '';
          const body = `event: stdout\ndata: "hi\\n"\n\n${outputs}event: result\ndata: ${JSON.stringify({ ...exec, logs: { stdout: [], stderr: [] } })}\n\n`;
          return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
        }
        return json(200, exec);
      }
      case 'POST /code/contexts':
        this.code.push({ create: JSON.parse(text) });
        return json(201, { id: 'abc123', language: 'python', cwd: '/workspace' });
      case 'GET /code/contexts':
        return json(200, { contexts: [{ id: 'default', language: 'python', cwd: '/workspace' }] });
      case 'POST /code/contexts/abc123/restart':
      case 'DELETE /code/contexts/abc123':
        this.code.push({ [method]: sub });
        return json(200, {});
      case 'PUT /env':
        this.sessionEnv = JSON.parse(text).env;
        return json(200, { names: Object.keys(this.sessionEnv ?? {}).sort() });
      case 'GET /files': {
        const f = this.files.get(rel);
        return f ? new Response(f) : json(404, { code: 'sandbox_entry_not_found', status: 404 });
      }
      case 'PUT /files':
        this.files.set(rel, new Uint8Array(init.body as Uint8Array));
        return json(200, { bytes: 1 });
      case 'GET /files:stat':
        if (rel === '/root/.config') return json(403, { code: 'sandbox_permission_denied', status: 403, detail: 'permission denied' });
        if (rel === '/etc/passwd/x') return json(400, { code: 'sandbox_not_a_directory', status: 400, detail: 'not a directory' });
        return this.files.has(rel)
          ? json(200, { path: rel, type: 'file', size: this.files.get(rel)!.length, mode: 0o644, mtime_unix_ms: 0, ...(rel.startsWith('/') ? { owner: 'root', group: 'app' } : {}) })
          : json(404, { code: 'sandbox_entry_not_found', status: 404 });
      case 'GET /files:list':
        return json(200, { entries: [...this.files.keys()].filter((p) => !rel.startsWith('/') || p.startsWith(`${rel}/`)).map((p) => ({ path: p, type: 'file', size: 1, mode: 0o644, mtime_unix_ms: 0, ...(rel.startsWith('/') ? { owner: 'root', group: 'app' } : {}) })) });
      case 'GET /files:watch': {
        this.watches.push(Object.fromEntries(url.searchParams));
        if (rel === 'gone') return json(404, { code: 'sandbox_entry_not_found', status: 404, detail: 'gone does not exist' });
        const body =
          'event: ready\ndata: {}\n\n: keepalive\n\n' +
          'event: change\ndata: {"name":"a.txt","type":"create"}\n\n' +
          'event: change\ndata: {"name":"sub","type":"remove","is_dir":true}\n\n' +
          'event: end\ndata: {"reason":"timeout","events":2}\n\n';
        return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
      }
      case 'POST /files:mkdir':
        if (this.files.has(JSON.parse(text).path)) return json(400, { code: 'sandbox_not_a_directory', status: 400, detail: 'not a directory' });
        return json(200, {});
      case 'POST /files:rename': {
        const { from, to } = JSON.parse(text);
        this.files.set(to, this.files.get(from)!);
        this.files.delete(from);
        return json(200, {});
      }
      case 'POST /files:remove':
        this.files.delete(JSON.parse(text).path);
        return json(200, {});
      case 'POST /workspace:persist':
        return json(200, { snapshot_id: 'snap-1' });
      case 'GET /stats':
        if (this.statsRefusal) return json(this.statsRefusal.status, { code: this.statsRefusal.code, title: 'x', detail: 'y' });
        return json(200, {
          sandbox_id: ID, state: this.state === 'frozen' ? 'frozen' : 'running', vcpus: 2, memory_limit_mb: 2048, interval_seconds: 5,
          history: [
            { at: '2026-12-14T16:00:00Z', cpu_percent: 10, memory_bytes: 100, rx_bytes: 0, tx_bytes: 0 },
            { at: '2026-12-14T16:00:05Z', cpu_percent: 50, memory_bytes: 200, rx_bytes: 7, tx_bytes: 9 },
          ],
          disk: { used_bytes: 1000, total_bytes: 4000, at: '2026-12-14T16:00:05Z' },
        });
    }
    return json(404, { code: 'not_found' });
  };

  view() {
    return {
      id: ID,
      state: this.state,
      kind: this.kind,
      preset: 'codex',
      ram_mb: 2048,
      network: { mode: 'registries' },
      idle_timeout_s: 300,
      expires_at: '2026-11-05T04:00:00Z',
      created_at: '2026-11-05T00:00:00Z',
      labels: { team: 'evals' },
      ...(this.outcome ? { outcome: this.outcome } : {}),
      ...(this.mcp ? { mcp: this.mcp } : {}),
      ...(this.state !== 'ready' && this.state !== 'frozen' && this.state !== 'queued' ? {} : { token: 'sbx-1', token_expires_at: new Date(Date.now() + 900_000).toISOString() }),
    };
  }
}

function setup() {
  const fake = new FakeGregale();
  const opts = { apiKey: 'key-1', apiBase: API, fetch: fake.fetch as typeof fetch };
  return { fake, opts };
}

test('Sandbox.create maps E2B options and waits for the VM', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create('base', { ...opts, timeoutMs: 120_500, metadata: { team: 'evals' }, envs: { CI: '1' }, allowInternetAccess: false, ports: [3000] });
  assert.equal(sbx.sandboxId, ID);
  assert.deepEqual(fake.created, { preset: 'codex', network: { mode: 'none' }, idle_timeout_s: 121, labels: { team: 'evals' } });
  assert.equal(sbx.getHost(3000), `3000-${ID}.preview.test`);
  assert.equal(sbx.previewToken(3000), 'sbxp1.tok');
  assert.throws(() => sbx.getHost(5173), (err) => err instanceof UnsupportedError && /exposePort\(5173\)/.test(err.message));
  // The envs are set in the session, so a command carries none of its own.
  assert.deepEqual(fake.sessionEnv, { CI: '1' });
  await sbx.commands.run('env');
  assert.equal(fake.execs.at(-1)?.env, undefined);
  assert.deepEqual(await sbx.setEnvs({ B: '2', A: '1' }), ['A', 'B']);
  const custom = await Sandbox.create('my-template', opts);
  assert.equal(custom.sandboxId, ID);
  assert.deepEqual(fake.created, { template: 'my-template' });
});

// adr: 20261209094558 §1, §2
test('createCheckpoint waits until ready; create starts from it and attaches volumes', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create('base', opts);
  const k = await sbx.createCheckpoint('warm', { metadata: { team: 'a' }, pollMs: 1 });
  assert.equal(k.state, 'ready');
  assert.deepEqual(fake.checkpointReq, { name: 'warm', labels: { team: 'a' } });
  assert.equal(fake.checkpointPolls, 2);
  await Sandbox.create('base', {
    ...opts,
    checkpoint: 'warm',
    volumes: [{ volume: 'data', mountPath: '/data' }, { volume: 'cache', mountPath: '/cache', mode: 'ro', version: 'v1' }],
  });
  assert.deepEqual(fake.created, {
    checkpoint: 'warm',
    volumes: [
      { volume: 'data', mount_path: '/data', mode: 'rw' },
      { volume: 'cache', mount_path: '/cache', mode: 'ro', version: 'v1' },
    ],
  });
});

test('Sandbox.create names MCP servers and getMcpUrl gives their address', async () => {
  // adr: 20261231093237
  const { fake, opts } = setup();
  const server = { name: 'billing', integration: ID, path: '/mcp', tools: ['lookup'] };
  const sbx = await Sandbox.create('base', { ...opts, mcp: { servers: [server], callsPerDay: 50 } });
  assert.deepEqual(fake.created, { preset: 'codex', mcp: { servers: [server], calls_per_day: 50 } });
  await assert.rejects(sbx.getMcpUrl(), UnsupportedError);
  fake.mcp = { url: 'http://127.0.0.1:2774/mcp', servers: [server] };
  assert.equal(await sbx.getMcpUrl(), 'http://127.0.0.1:2774/mcp');
  // E2B's catalogue: refused before a request is made.
  await assert.rejects(Sandbox.create('base', { ...opts, mcp: { browserbase: { apiKey: 'x' } } as never }), UnsupportedError);
});

test('Sandbox.create asks for Docker', async () => {
  // adr: 20261207161113 §1
  const { fake, opts } = setup();
  await Sandbox.create('base', { ...opts, docker: true });
  assert.deepEqual(fake.created, { preset: 'codex', docker: true });
});

test('Sandbox.create names an egress proxy on a web session', async () => {
  // adr: 20261202083459 §1
  const { fake, opts } = setup();
  await Sandbox.create('base', { ...opts, egressProxy: 'office' });
  assert.deepEqual(fake.created, { preset: 'codex', network: { mode: 'web', egress_proxy: 'office' } });
  await assert.rejects(Sandbox.create('base', { ...opts, network: 'none', egressProxy: 'office' }), (err) => err instanceof InvalidArgumentError);
});

test('Sandbox.create brokers credentials on a web session', async () => {
  // adr: 20261208174206 §1, §6
  const { fake, opts } = setup();
  const credentials = [{ env: 'OPENAI_API_KEY', hosts: ['api.openai.com'], secret: { group: 'ai', key: 'OPENAI' } }];
  await Sandbox.create('base', { ...opts, credentials });
  assert.deepEqual(fake.created, { preset: 'codex', network: { mode: 'web' }, credentials });
  await assert.rejects(Sandbox.create('base', { ...opts, network: 'none', credentials }), (err) => err instanceof InvalidArgumentError);
});

test('Sandbox.create caps the session\'s actions', async () => {
  // adr: 20261203195815 §4
  const { fake, opts } = setup();
  await Sandbox.create('base', { ...opts, maxActions: 40 });
  assert.deepEqual(fake.created, { preset: 'codex', max_actions: 40 });
});

test('Sandbox.create sets the device and user agent', async () => {
  // adr: 20261205144118 §1, §4
  const { fake, opts } = setup();
  await Sandbox.create('base', { ...opts, device: 'pixel-8', userAgent: 'UA/{chrome}' });
  assert.deepEqual(fake.created, { preset: 'codex', device: 'pixel-8', user_agent: 'UA/{chrome}' });
  await Sandbox.create('base', { ...opts, viewport: { width: 768, height: 1024, scale: 2, mobile: true } });
  assert.deepEqual(fake.created, { preset: 'codex', viewport: { width: 768, height: 1024, scale: 2, mobile: true } });
});

test('Sandbox.create sets the locale, timezone and location', async () => {
  // adr: 20261204171327 §1, §5
  const { fake, opts } = setup();
  await Sandbox.create('base', { ...opts, locale: 'de-DE', timezone: 'Europe/Berlin', geolocation: { latitude: 52.52, longitude: 13.405 } });
  assert.deepEqual(fake.created, {
    preset: 'codex', locale: 'de-DE', timezone: 'Europe/Berlin', geolocation: { latitude: 52.52, longitude: 13.405 },
  });
});

test('foreground commands answer results, stream to callbacks and throw on failure', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create(opts);
  const res = await sbx.commands.run('ls -la', { cwd: '/workspace/app', user: 'root', timeoutMs: 5_000, envs: { A: 'b' } });
  assert.equal(res.stdout, 'out:ls -la');
  assert.equal(res.exitCode, 0);
  assert.deepEqual(fake.execs.at(-1), { cmd: ['/bin/bash', '-l', '-c', 'ls -la'], workdir: '/workspace/app', env: { A: 'b' }, run_as: 'root', timeout_ms: 5_000 });
  const seen: string[] = [];
  const streamed = await sbx.commands.run('make', { onStdout: (d) => void seen.push(`o:${d}`), onStderr: (d) => void seen.push(`e:${d}`) });
  assert.deepEqual(seen, ['o:line 1\n', 'e:warn\n']);
  assert.equal(streamed.stdout, 'line 1\n');
  await assert.rejects(sbx.commands.run('false'), (err) => err instanceof CommandExitError && err.exitCode === 1 && err.stderr === 'boom');
  await assert.rejects(sbx.commands.run('id', { user: 'nobody' }), UnsupportedError);
  await assert.rejects(sbx.commands.run('cat', { stdin: true }), UnsupportedError);
});

test('background commands give a pid that list, kill and wait use', async () => {
  const { opts } = setup();
  const sbx = await Sandbox.create(opts);
  const quick = await sbx.commands.run('echo hi', { background: true });
  const result = await quick.wait();
  assert.equal(result.stdout, 'serving\n');
  const server = await sbx.commands.run('npm run server', { background: true });
  assert.equal(server.pid, 2);
  const running = await sbx.commands.list();
  assert.deepEqual(
    running.map((p) => p.pid),
    [2],
  );
  assert.equal(await sbx.commands.kill(server.pid), true);
  await assert.rejects(server.wait(), (err) => err instanceof CommandExitError && err.exitCode === 137);
  assert.equal(await sbx.commands.kill(99), false);
});

test('files outside /workspace use the files API too, and commands on an old session', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create(opts);
  const info = await sbx.files.write('notes/a.txt', 'hello');
  assert.deepEqual(info, { name: 'a.txt', path: '/workspace/notes/a.txt', type: 'file' });
  assert.equal(await sbx.files.read('/workspace/notes/a.txt'), 'hello');
  assert.deepEqual(await sbx.files.read('notes/a.txt', { format: 'bytes' }), new TextEncoder().encode('hello'));
  assert.equal(await sbx.files.exists('notes/a.txt'), true);
  assert.equal(await sbx.files.exists('notes/missing'), false);
  assert.equal((await sbx.files.getInfo('notes/a.txt')).permissions, '-rw-r--r--');
  assert.deepEqual(
    (await sbx.files.list('/workspace')).map((e) => e.path),
    ['/workspace/notes/a.txt'],
  );
  await sbx.files.rename('notes/a.txt', 'notes/b.txt');
  assert.ok(fake.files.has('notes/b.txt'));
  await sbx.files.remove('notes/b.txt');
  assert.equal(fake.files.size, 0);
  await assert.rejects(sbx.files.read('/workspace/missing'), NotFoundError);

  const big = new Uint8Array(300 << 10);
  assert.deepEqual(await sbx.files.write('/tmp/big', big, { user: 'root' }), { name: 'big', path: '/tmp/big', type: 'file' });
  assert.equal(fake.runAs.at(-1), 'root');
  assert.equal((await sbx.files.read('/tmp/big', { format: 'bytes' })).length, big.length);
  assert.equal(fake.runAs.at(-1), undefined);
  assert.deepEqual(
    (await sbx.files.list('/tmp')).map((e) => [e.path, e.name, e.owner]),
    [['/tmp/big', 'big', 'root']],
  );
  assert.equal(await sbx.files.exists('/workspace/../tmp/big'), true);
  assert.equal(await sbx.files.exists('/root/.config'), false);
  assert.equal(await sbx.files.exists('/etc/passwd/x'), false);
  assert.equal(await sbx.files.makeDir('/tmp/new'), true);
  await assert.rejects(sbx.files.makeDir('/tmp/big'), /not a directory/);
  assert.equal((await sbx.files.rename('/tmp/big', '/tmp/big2')).path, '/tmp/big2');
  await sbx.files.remove('/tmp/big2');
  assert.equal(fake.execs.length, 0);
  // Another filesystem: the rename is a move.
  await sbx.files.write('/tmp/there', 'x');
  await sbx.files.write('a', 'x');
  await sbx.files.rename('a', '/tmp/there');
  assert.equal(fake.execs.at(-1)!.cmd.at(-1), "mv -T -- '/workspace/a' '/tmp/there'");
  await assert.rejects(sbx.files.list('/etc', { user: 'nobody' }), UnsupportedError);

  fake.insideOnly = true;
  assert.equal(await sbx.files.read('/home/user/outside.txt'), 'outside');
  await sbx.files.write('/home/user/x.txt', 'abc');
  assert.match(fake.execs.at(-1)!.cmd.at(-1)!, /base64 -d > '\/home\/user\/x.txt'/);
  await assert.rejects(sbx.files.write('/tmp/big', new Uint8Array(300 << 10)), UnsupportedError);
  await assert.rejects(sbx.files.list('/etc'), UnsupportedError);
  const before = fake.execs.length;
  await assert.rejects(sbx.files.rename('/tmp/a', '/tmp/b'), UnsupportedError);
  assert.equal(fake.execs.length, before);
});

test('command output is waited for, and polled when the session cannot wait', async () => {
  for (const waits of ['yes', 'no', 'busy'] as const) {
    const { fake, opts } = setup();
    fake.waits = waits;
    const sbx = await Sandbox.create(opts);
    const cmd = await sbx.commands.run('echo hi', { background: true });
    assert.equal((await cmd.wait()).stdout, 'serving\n');
    assert.deepEqual(
      fake.reads.map((r) => r.wait_for),
      fake.reads.map((_, i) => (waits === 'yes' || i === 0 ? 'output' : undefined)),
      waits,
    );
    assert.ok(fake.reads.length > 1);
  }
});

test('disconnect ends a read that is waiting for output', async () => {
  const { fake, opts } = setup();
  const real = opts.fetch!;
  let waiting = false;
  const held: typeof fetch = (input, init) => {
    if (!String(input).includes('wait_for=output')) return real(input, init);
    waiting = true;
    return new Promise((_, reject) => init!.signal!.addEventListener('abort', () => reject(init!.signal!.reason)));
  };
  const sbx = await Sandbox.create({ ...opts, fetch: held });
  const cmd = await sbx.commands.run('npm run server', { background: true });
  const done = cmd.wait();
  while (!waiting) await new Promise((r) => setTimeout(r, 5));
  await cmd.disconnect();
  await assert.rejects(done, (err) => err instanceof CommandExitError && err.error === 'disconnected');
  assert.ok(fake);
});

test('files.watchDir streams changes until the watch ends', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create(opts);
  const seen: FilesystemEvent[] = [];
  let exited: { err?: Error } | undefined;
  const ended = new Promise<void>((resolve) => {
    void sbx.files
      .watchDir('/workspace/src', (e) => void seen.push(e), {
        recursive: true,
        timeoutMs: 5000,
        onExit: (err) => {
          exited = { err };
          resolve();
        },
      })
      .catch(assert.fail);
  });
  await ended;
  assert.deepEqual(seen, [
    { name: 'a.txt', type: FilesystemEventType.CREATE },
    { name: 'sub', type: FilesystemEventType.REMOVE },
  ]);
  assert.equal(exited?.err, undefined);
  assert.deepEqual(fake.watches[0], { path: 'src', recursive: 'true', timeout_ms: '5000' });
  await assert.rejects(sbx.files.watchDir('gone', () => {}), NotFoundError);
  await assert.rejects(sbx.files.watchDir('/etc', () => {}), UnsupportedError);
});

test('connect, list, setTimeout and kill', async () => {
  const { fake, opts } = setup();
  const first = await Sandbox.create(opts);
  const again = await Sandbox.connect(first.sandboxId, opts);
  assert.equal(again.getHost(8080), `8080-${ID}.preview.test`);
  // A port's public TCP address survives connect from another process.
  assert.equal(again.getTcpAddress(5432), 'tcp.test:55432');
  const page = await Sandbox.list(opts).nextItems();
  assert.deepEqual(
    page.map((i) => [i.sandboxId, i.state, i.memoryMB, i.metadata.team]),
    [[ID, 'running', 2048, 'evals']],
  );
  assert.equal((await again.createSnapshot({ workspaceOnly: true })).snapshotId, 'snap-1');
  await again.setTimeout(60_000);
  assert.deepEqual(fake.patched, { idle_timeout_s: 60 });
  assert.equal(await again.isRunning(), true);
  assert.equal(await again.kill(), true);
  assert.equal(fake.deleted, 1);
  assert.equal(await again.isRunning(), false);
  await assert.rejects(Sandbox.connect('11111111-0000-0000-0000-000000000000', opts), SandboxNotFoundError);
  await assert.rejects(Sandbox.connect('../../v1/keys', opts), /not a Gregale sandbox ID/);
});

// adr: 20261224140700 — allowed_ips is sent only when set, and a control
// plane that ignores it is an error, not an open port taken for a closed one.
test('IP allowlists on ports', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create(opts);
  await sbx.exposePort(3000, { allowedIps: ['203.0.113.0/24'] });
  await sbx.exposePort(3000);
  await sbx.exposePort(3000, { allowedIps: [] });
  assert.deepEqual(fake.ports, [
    { port: 3000, visibility: 'private', allowed_ips: ['203.0.113.0/24'] },
    { port: 3000, visibility: 'private' },
    { port: 3000, visibility: 'private', allowed_ips: [] },
  ]);
  fake.ignoreAllowlist = true;
  await assert.rejects(sbx.exposePort(3000, { allowedIps: ['203.0.113.7'] }), (err) => err instanceof SandboxError && /did not restrict/.test(err.message));
});

// adr: 20261027090013 item 17 — tcp on exposePort is sent only when set:
// left out, the server keeps the port's public TCP port.
test('public TCP ports', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create(opts);
  assert.throws(() => sbx.getTcpAddress(5432), (err) => err instanceof SandboxError && /tcp: true/.test(err.message));
  assert.equal(await sbx.exposePort(5432, { tcp: true }), `5432-${ID}.preview.test`);
  assert.equal(sbx.getTcpAddress(5432), 'tcp.test:55432');
  await sbx.exposePort(5432, { tcp: false });
  assert.throws(() => sbx.getTcpAddress(5432), SandboxError);
  await sbx.exposePort(3000);
  assert.deepEqual(fake.ports, [
    { port: 5432, visibility: 'private', tcp: true },
    { port: 5432, visibility: 'private', tcp: false },
    { port: 3000, visibility: 'private' },
  ]);
  fake.tcpAnswer = '';
  await assert.rejects(sbx.exposePort(6379, { tcp: true }), (err) => err instanceof SandboxError && /stays exposed/.test(err.message));
  // An apid that ignores tcp: false still answers the address.
  fake.tcpAnswer = undefined;
  await sbx.exposePort(5432, { tcp: true });
  fake.keepTcp = true;
  await assert.rejects(sbx.exposePort(5432, { tcp: false }), (err) => err instanceof SandboxError && /did not give up/.test(err.message));
  // A killed session's addresses may go to another session.
  await sbx.kill();
  assert.throws(() => sbx.getTcpAddress(5432), SandboxError);
});

test('unsupported calls name the call and the alternative', async () => {
  const { opts } = setup();
  const sbx = await Sandbox.create(opts);
  await assert.rejects(sbx.betaPause(), (err) => err instanceof UnsupportedError && /freeze on their own/.test(err.message));
  await assert.rejects(sbx.commands.run('cat', { stdin: true }), (err) => err instanceof UnsupportedError && /background: true/.test(err.message));
});

test('a terminal is a background command on a pty, driven through its input', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create(opts);
  const seen: Uint8Array[] = [];
  const term = await sbx.pty.create({ cols: 80, rows: 24, onData: (d) => void seen.push(d) });
  const exec = fake.execs.at(-1)!;
  assert.deepEqual([exec.tty, exec.background, exec.rows, exec.cols, exec.cmd], [true, true, 24, 80, ['/bin/bash', '-i', '-l']]);
  await sbx.pty.sendInput(term.pid, new TextEncoder().encode('ls\n'));
  await sbx.pty.resize(term.pid, { cols: 120, rows: 40 });
  assert.deepEqual(fake.inputs, [
    { handle: 'c1', data: Buffer.from('ls\n').toString('base64') },
    { handle: 'c1', rows: 40, cols: 120 },
  ]);
  for (let i = 0; i < 50 && seen.length === 0; i++) await new Promise((r) => setTimeout(r, 10));
  assert.equal(Buffer.from(seen[0]!).toString(), '$ ');
  assert.equal(await sbx.pty.kill(term.pid), true);
  await assert.rejects(term.wait(), CommandExitError);
});

test('runCode answers results, logs, errors and the value; contexts are managed', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create('code-interpreter', opts);
  assert.deepEqual(fake.created, { preset: 'code-interpreter' });
  const exec = await sbx.runCode('x + 2');
  assert.equal(exec.text, '42');
  assert.equal(exec.executionCount, 2);
  assert.deepEqual(exec.logs, { stdout: ['hi\n'], stderr: [] });
  assert.equal(exec.results[0]!.png, 'iVBORw0KGgo=');
  assert.deepEqual(exec.results[0]!.formats(), ['text', 'png']);
  const seen: string[] = [];
  const failed = await sbx.runCode('1/0', {
    onStdout: (m) => void seen.push(`out:${m.line}`),
    onResult: (r) => void seen.push(`result:${r.text}`),
    onError: (e) => void seen.push(`error:${e.name}`),
  });
  assert.equal(failed.error?.name, 'ZeroDivisionError');
  assert.deepEqual(seen, ['out:hi\n', 'result:<Figure>', 'result:42', 'error:ZeroDivisionError']);
  assert.deepEqual(failed.logs.stdout, ['hi\n']);
  const ctx = await sbx.createCodeContext({ cwd: '/workspace/app' });
  await sbx.runCode('y = 1', { context: ctx, timeoutMs: 5_000 });
  assert.deepEqual(fake.code.at(-1), { code: 'y = 1', context: 'abc123', timeout_ms: 5_000 });
  assert.deepEqual((await sbx.listCodeContexts()).map((c) => c.id), ['default']);
  await sbx.restartCodeContext(ctx);
  await sbx.removeCodeContext('abc123');
  assert.deepEqual(fake.code.slice(-2), [{ POST: '/code/contexts/abc123/restart' }, { DELETE: '/code/contexts/abc123' }]);
  await sbx.runCode('echo $A', { language: 'bash', envs: { A: '1' } });
  assert.deepEqual(fake.code.at(-1), { code: 'echo $A', language: 'bash', envs: { A: '1' } });
  await assert.rejects(sbx.runCode('1', { language: 'bash', context: 'abc123' }), InvalidArgumentError);
});

test('background commands take stdin and its end', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create(opts);
  const cat = await sbx.commands.run('cat', { background: true, stdin: true });
  await sbx.commands.sendStdin(cat.pid, 'hello');
  await cat.sendStdin(' world');
  await sbx.commands.closeStdin(cat.pid);
  assert.deepEqual(fake.inputs, [
    { handle: 'c1', data: Buffer.from('hello').toString('base64') },
    { handle: 'c1', data: Buffer.from(' world').toString('base64') },
    { handle: 'c1', eof: true },
  ]);
  await assert.rejects(sbx.commands.sendStdin(42, 'x'), NotFoundError);
});

// A poll reads whatever the command has written, so it can end inside a character.
test('background output keeps characters that two polls cut, and says when some was dropped', async () => {
  const { opts } = setup();
  const text = Buffer.from('é🎉\n');
  const polls = [text.subarray(0, 1), text.subarray(1, 4), text.subarray(4), Buffer.alloc(0)];
  let offset = 0;
  const cut = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    if ((init.method ?? 'GET') !== 'GET' || !/\/exec\/c1$/.test(new URL(String(input)).pathname)) return opts.fetch(input, init);
    const chunk = polls.shift()!;
    offset += chunk.length;
    const body = { handle: 'c1', running: polls.length > 1, exit_code: 0, stdout: chunk.toString('base64'), stderr: chunk.toString('base64'), stdout_offset: offset, stderr_offset: offset };
    return new Response(JSON.stringify(polls.length === 0 ? { ...body, skipped_output: true } : body), { status: 200 });
  };
  const sbx = await Sandbox.create({ ...opts, fetch: cut });
  const seen: string[] = [];
  const cmd = await sbx.commands.run('worker', { background: true, onStdout: (d) => void seen.push(d) });
  assert.equal(cmd.truncated, false);
  assert.deepEqual(await cmd.wait(), { exitCode: 0, stdout: 'é🎉\n', stderr: 'é🎉\n', truncated: true });
  assert.deepEqual(seen, ['é', '🎉\n']);
  assert.equal(cmd.truncated, true);
});

test('dropped polls are asked again, a refusal is not, and lost stdout is told apart from lost stderr', async () => {
  const { opts } = setup();
  let steps: (Error | number | object)[] = [];
  let asked = 0;
  const flaky = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    if ((init.method ?? 'GET') !== 'GET' || !/\/exec\/c\d+$/.test(new URL(String(input)).pathname)) return opts.fetch(input, init);
    asked++;
    const step = steps.shift() ?? {};
    if (step instanceof Error) throw step;
    if (typeof step === 'number') return new Response(JSON.stringify({ code: 'x', detail: 'no' }), { status: step });
    return new Response(JSON.stringify({ handle: 'c1', running: steps.length > 0, exit_code: 0, stdout_offset: 3, stderr_offset: 0, ...step }), { status: 200 });
  };
  const sbx = await Sandbox.create({ ...opts, fetch: flaky });
  const run = () => sbx.commands.run('worker', { background: true });
  steps = [new TypeError('fetch failed'), { stdout: Buffer.from('abc').toString('base64') }, 502, {}];
  assert.equal((await (await run()).wait()).stdout, 'abc');
  asked = 0;
  steps = [409];
  await assert.rejects((await run()).wait(), /no/);
  assert.equal(asked, 1);
  for (const [stream, want] of [['stdout', true], ['stderr', false]] as const) {
    const lost = { stdout_offset: 0, skipped_output: true, [stream]: 'dGFpbA==', [`${stream}_offset`]: 10 };
    steps = [lost, { ...lost, stdout: null, stderr: null }];
    const cmd = await run();
    await cmd.wait();
    assert.deepEqual([cmd.truncated, cmd.stdoutTruncated], [true, want]);
  }
});

test('a background start whose answer was lost is repeated with its key; a foreground command is not', async () => {
  const { opts } = setup();
  const bodies: { idempotency_key?: string }[] = [];
  const lossy = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const res = await opts.fetch(input, init);
    if (init.method === 'POST' && new URL(String(input)).pathname.endsWith('/exec')) {
      bodies.push(JSON.parse(String(init.body)));
      if (bodies.length !== 2) throw new TypeError('fetch failed');
    }
    return res;
  };
  const sbx = await Sandbox.create({ ...opts, fetch: lossy });
  await sbx.commands.run('worker', { background: true });
  assert.ok(bodies[0]!.idempotency_key);
  assert.deepEqual(bodies[0], bodies[1]);
  await assert.rejects(sbx.commands.run('once'), /fetch failed/);
  assert.equal(bodies.length, 3);
  assert.equal(bodies[2]!.idempotency_key, undefined);
});

test('an image, domain rules and an argument list pass through', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create({ ...opts, image: 'ghcr.io/acme/task:1', allow: ['pypi.org'], deny: ['evil.test'] });
  assert.deepEqual(fake.created, { image: 'ghcr.io/acme/task:1', network: { mode: 'web', allow: ['pypi.org'], deny: ['evil.test'] } });
  await sbx.commands.run(['printenv', 'PATH']);
  assert.deepEqual(fake.execs.at(-1)!.cmd, ['printenv', 'PATH']);
  await assert.rejects(Sandbox.create('mine', { ...opts, image: 'x' }), InvalidArgumentError);
  await assert.rejects(Sandbox.create({ ...opts, network: 'none', allow: ['pypi.org'] }), InvalidArgumentError);
});

// adr: 20261122132055 §3 — a background command may ask for SIGUSR2 in forks.
test('background commands may ask to reseed in forks', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create(opts);
  await sbx.commands.run('worker', { background: true, reseedOnFork: true });
  assert.equal(fake.execs.at(-1)?.reseed_on_fork, true);
  await sbx.commands.run('other', { background: true });
  assert.equal(fake.execs.at(-1)?.reseed_on_fork, undefined);
  const before = fake.execs.length;
  await assert.rejects(sbx.commands.run('worker', { reseedOnFork: true }), UnsupportedError);
  assert.equal(fake.execs.length, before);
});

test('a filesystem pause sends its mode, under E2B\'s old name too', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create({ ...opts, kind: 'persistent' });
  assert.equal(await sbx.pause({ mode: 'filesystem' }), true);
  await Sandbox.connect(ID, opts);
  assert.equal(await Sandbox.pause(ID, { ...opts, keepMemory: false }), true);
  await Sandbox.connect(ID, opts);
  assert.equal(await sbx.betaPause(), true);
  assert.deepEqual(fake.pauseBodies, [{ mode: 'filesystem' }, { mode: 'filesystem' }, {}]);
  await assert.rejects(sbx.pause({ mode: 'full', keepMemory: true }), InvalidArgumentError);
  await assert.rejects(sbx.pause({ mode: 'disk' as 'full' }), InvalidArgumentError);
});

// adr: 20261227171500 — E2B's paused retention, in milliseconds.
test('a paused retention is set at create and changed later', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create({ ...opts, kind: 'persistent', lifecycle: { pausedRetentionMs: 7 * 86_400_000 } });
  assert.equal(fake.created?.paused_retention_s, 604_800);
  await sbx.setPausedRetention(3_600_000);
  assert.deepEqual(fake.patched, { paused_retention_s: 3600 });
  await Sandbox.setPausedRetention(ID, null, opts);
  assert.deepEqual(fake.patched, { paused_retention_s: 3_153_600_000 }, 'null keeps it until it is killed');
  await Sandbox.create({ ...opts, kind: 'persistent', lifecycle: { pausedRetentionMs: null } });
  assert.equal(fake.created?.paused_retention_s, 3_153_600_000, 'at create too');
  for (const bad of [0, 1500, -1000, Number.NaN]) await assert.rejects(sbx.setPausedRetention(bad), InvalidArgumentError);
  await assert.rejects(Sandbox.create({ ...opts, lifecycle: { pausedRetentionMs: 0 } }), InvalidArgumentError);
});

test('a persistent session pauses, resumes on connect and forks', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create({ ...opts, kind: 'persistent', volumeGb: 10, vcpu: 2 });
  assert.equal(fake.created?.kind, 'persistent');
  assert.equal(fake.created?.volume_gb, 10);
  assert.equal(fake.created?.vcpu, 2);
  assert.equal(await sbx.betaPause(), true);
  assert.equal(fake.state, 'paused');
  assert.equal((await sbx.getInfo()).state, 'paused');
  assert.equal(await sbx.isRunning(), false);
  assert.equal(await Sandbox.betaPause(ID, opts), false, 'already paused');
  const page = await Sandbox.list({ ...opts, query: { state: ['paused'] } }).nextItems();
  assert.deepEqual(page.map((i) => [i.sandboxId, i.state]), [[ID, 'paused']]);
  const back = await Sandbox.connect(ID, opts);
  assert.deepEqual(fake.controls, ['/pause', '/resume']);
  assert.equal(fake.state, 'ready');
  assert.equal(await back.isRunning(), true);
  const forks = await back.fork(1, { name: 'idea', metadata: { run: 'a' } });
  assert.deepEqual(fake.forkReq, { count: 1, name: 'idea', labels: { run: 'a' } });
  assert.deepEqual(forks.map((f) => f.sandboxId), [FORK]);
  // One that fails to start closes them all: their names are free for a retry.
  fake.failFork = true;
  await assert.rejects(back.fork(2, { name: 'idea' }), /failed/);
  assert.deepEqual(fake.forksDeleted.sort(), [FORK, FORK2]);
});

// adr: 20261218140941 amendment 20 — the target's data plane makes the
// transfer; the source is named with its own token.
test('transferTo brings a fork\'s changes into its source', async () => {
  const fake = new FakeGregale();
  const bodies: Record<string, unknown>[] = [];
  const fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    if (new URL(String(input)).pathname !== `/v1/sandboxes/${ID}/files:transfer`) return fake.fetch(input, init);
    bodies.push(JSON.parse(String(init.body)));
    const answer =
      bodies.length === 1
        ? { from: FORK, to: ID, applied: true, changes: [{ op: 'put', path: 'a', version: 'f:1' }], written: 1, deleted: 0, bytes: 3, in_sync: 4, left_out: ['b'] }
        : { from: FORK, to: ID, applied: false, changes: [], written: 0, deleted: 0, bytes: 0, held_deletes: { side: 'pull', lost: 60, of: 80, paths: ['x'] } };
    return new Response(JSON.stringify(answer), { status: 200, headers: { 'Content-Type': 'application/json' } });
  };
  const sbx = await Sandbox.create({ ...setup().opts, fetch, kind: 'persistent' });
  const [fork] = await sbx.fork();
  const res = await fork!.transferTo(sbx, { dir: '/workspace/app', only: ['a', { path: 'src', version: 'f:2' }], merge: false });
  assert.deepEqual(bodies[0], {
    from: { sandbox_id: FORK, token: 'sbx-1', path: 'app' },
    path: 'app',
    only: [{ path: 'a' }, { path: 'src', version: 'f:2' }],
    no_merge: true,
  });
  assert.equal(res.applied, true);
  assert.deepEqual([res.changes[0]?.path, res.leftOut, res.conflicts, res.heldDeletes], ['a', ['b'], [], undefined]);
  const held = await fork!.transferTo(sbx, { toDir: '/workspace/other', onConflict: 'from', dryRun: true });
  assert.equal(held.heldDeletes?.lost, 60);
  assert.deepEqual(bodies[1], { from: { sandbox_id: FORK, token: 'sbx-1', path: '.' }, path: 'other', on_conflict: 'from', dry_run: true });
  await assert.rejects(fork!.transferTo(sbx, { dir: '/etc' }));
});

// adr: 20261122132055 §1 — an answer whose call resumed the session carries
// a fresh token, which the next calls use without reading the session; an
// upload refused with a fresh token is sent again with it at once.
test('a fresh token from the data plane is used for the next calls', async () => {
  const fake = new FakeGregale();
  const seen: string[] = [];
  let reads = 0;
  let refuseUpload = true;
  const fresh = { 'X-Gregale-Sandbox-Token': 'sbx-2', 'X-Gregale-Sandbox-Token-Expires-At': new Date(Date.now() + 900_000).toISOString() };
  const inner = fake.fetch;
  const wrapped = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const headers = new Headers(init.headers);
    const auth = headers.get('Authorization') ?? '';
    const path = new URL(String(input)).pathname;
    if (auth === 'Bearer key-1' && (init.method ?? 'GET') === 'GET' && path === `/v1/sandboxes/${ID}`) reads++;
    if (!auth.startsWith('Bearer sbx-')) return await inner(input, init);
    seen.push(auth.slice(7));
    if (path.endsWith('/files') && init.method === 'PUT' && refuseUpload) {
      refuseUpload = false;
      return new Response(JSON.stringify({ status: 503, code: 'sandbox_not_ready' }), { status: 503, headers: { 'Retry-After': '0', ...fresh } });
    }
    headers.set('Authorization', 'Bearer sbx-1');
    const res = await inner(input, { ...init, headers });
    if (auth !== 'Bearer sbx-1') return res;
    // The first call resumed the session onto a new VM.
    const out = new Headers(res.headers);
    for (const [k, v] of Object.entries(fresh)) out.set(k, v);
    return new Response(res.body, { status: res.status, headers: out });
  };
  const sbx = await Sandbox.create('base', { apiKey: 'key-1', apiBase: API, fetch: wrapped as typeof fetch });
  seen.length = 0;
  await sbx.commands.run('echo one');
  await sbx.commands.run('echo two');
  assert.deepEqual(seen, ['sbx-1', 'sbx-2']);
  const before = reads;
  await sbx.files.write('notes/b.txt', 'hi');
  assert.deepEqual(seen.slice(2), ['sbx-2', 'sbx-2']);
  assert.equal(reads, before, 'the retry read the session');
});

// adr: 20261027090013 amendment "file links" — downloadUrl and uploadUrl
// give an absolute link to one /workspace file; other paths are refused.
test('downloadUrl and uploadUrl link one workspace file', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create('base', opts);
  assert.equal(await sbx.downloadUrl('/workspace/out/report.pdf'), `${API}/v1/sandboxes/${ID}/files:download?gregale_file_token=sbxf1.tok`);
  assert.equal(await sbx.uploadUrl('in/data.csv', { useSignatureExpiration: 60 }), `${API}/v1/sandboxes/${ID}/files:upload?gregale_file_token=sbxf1.tok`);
  assert.deepEqual(fake.links, [{ path: 'out/report.pdf', op: 'read' }, { path: 'in/data.csv', op: 'write', expires_in_s: 60 }]);
  await assert.rejects(sbx.downloadUrl('/etc/passwd'), UnsupportedError);
  await assert.rejects(sbx.uploadUrl('/workspace'), UnsupportedError);
});

// adr: 20261214155209 §2
test('getMetrics maps the live stats history and is empty for a session that is not running', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create(opts);
  const all = await sbx.getMetrics();
  assert.equal(all.length, 2);
  assert.deepEqual(all[1], {
    timestamp: new Date('2026-12-14T16:00:05Z'), cpuUsedPct: 50, cpuCount: 2, memUsed: 200, memTotal: 2048 * 1024 * 1024, diskUsed: 1000, diskTotal: 4000,
  });
  const later = await sbx.getMetrics({ start: new Date('2026-12-14T16:00:01Z') });
  assert.equal(later.length, 1);
  for (const refusal of [{ status: 409, code: 'sandbox_not_ready' }, { status: 422, code: 'sandbox_unsupported' }]) {
    fake.statsRefusal = refusal;
    assert.deepEqual(await sbx.getMetrics(), [], refusal.code);
  }
  fake.statsRefusal = { status: 503, code: 'internal' };
  await assert.rejects(sbx.getMetrics());
  fake.statsRefusal = undefined;
  fake.state = 'paused';
  assert.deepEqual(await sbx.getMetrics(), []);
});

// adr: 20261209094558 amendment 1 — a resume refused because a written
// volume's newer copy went with its node throws VolumeVersionBehindError at
// once; acceptOlderVolumeVersions sends the owner's acceptance.
test('connect needs acceptOlderVolumeVersions for an older volume version', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create({ ...opts, kind: 'persistent' });
  await sbx.betaPause();
  fake.refuseResume = true;
  await assert.rejects(Sandbox.connect(ID, opts), (err) => err instanceof VolumeVersionBehindError && /sandbox_volume_version_behind/.test(err.message));
  assert.equal(fake.state, 'paused');
  await assert.rejects(sbx.connect(), VolumeVersionBehindError);
  const back = await Sandbox.connect(ID, { ...opts, acceptOlderVolumeVersions: true });
  assert.deepEqual(fake.resumeBodies, [{}, {}, { accept_older_volume_versions: true }]);
  assert.equal(await back.isRunning(), true);
});

test('runCode hands each result to onResult as it streams, and the rest once the run ends', async () => {
  const { fake, opts } = setup();
  fake.streamOutputs = true;
  const sbx = await Sandbox.create('code-interpreter', opts);
  const seen: string[] = [];
  const exec = await sbx.runCode('1/0', {
    onStdout: (m) => void seen.push(`out:${m.line}`),
    onResult: (r) => void seen.push(`result:${r.text}`),
    onError: (e) => void seen.push(`error:${e.name}`),
  });
  // The figure came before the later output; 42 only in the result.
  assert.deepEqual(seen, ['out:hi\n', 'result:<Figure>', 'out:late\n', 'result:42', 'error:ZeroDivisionError']);
  assert.deepEqual(exec.results.map((r) => r.text), ['<Figure>', '42']);
  assert.deepEqual(exec.logs.stdout, ['hi\n', 'late\n']);

  // onResult alone streams too.
  const only: string[] = [];
  await sbx.runCode('x', { onResult: (r) => void only.push(r.text ?? '') });
  assert.deepEqual(only, ['<Figure>', '42']);
});
