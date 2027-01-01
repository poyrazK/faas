// adr: 20261027090013 §8 — GregaleSandboxClient creates a session, waits for
// it to run, materializes the manifest, runs commands (polling background
// ones by session ID), reads and edits files, exposes ports with a token
// that is never part of the state, serializes only the session's identity,
// refuses state for another API origin, and closes the session.

import assert from 'node:assert/strict';
import { mkdtemp, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { gunzipSync } from 'node:zlib';
import { test } from 'node:test';
import { run } from '@openai/agents-core';
import { Manifest, SandboxAgent, SandboxError, SandboxUnsupportedFeatureError, shell } from '@openai/agents-core/sandbox';
import { ScriptedModel, assistantMessage, functionCall } from '@openai/agents-core/testing';
import { GregaleSandboxClient, type GregaleBrowserDialog, type GregaleStorageState } from '../src/index.js';
import { splitTcpAddress } from '../src/session.js';
import { triagePullRequest } from '../examples/pr-triage.js';

const API = 'https://api.gregale.test';
const ID = '0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10';

type Command = { cmd: string[]; env?: Record<string, string>; run_as?: string };

/** An in-memory Gregale API: one session, a workspace of files, and commands. */
class FakeGregale {
  state = 'queued';
  kind = 'ephemeral';
  controls: string[] = [];
  reads = 0;
  statsRefusal = '';
  tokens = 0;
  staleTokens = new Set<string>();
  files = new Map<string, Uint8Array>();
  hydrated: Uint8Array[] = [];
  commands: Command[] = [];
  created?: Record<string, unknown>;
  requestRules: Record<string, unknown> = {};
  runStates: string[] = [];
  runRequest?: Record<string, unknown>;
  runPath?: string;
  runQueries: string[] = [];
  runView(state: string) {
    return {
      id: 'run-1', sandbox_id: ID, state, goal: 'export leads', model: 'claude-sonnet-5-5', steps: 2, max_steps: 40,
      usage: { calls: 2, input_tokens: 300, output_tokens: 40, cache_read_tokens: 100 }, created_at: '2026-12-16T00:00:00Z',
      ...(state === 'waiting_for_person' ? { help: { reason: 'sign_in', asked_at: '2026-12-16T00:01:00Z', watch: 'gregale sandbox session watch x' } } : {}),
      ...(state === 'succeeded' ? { data: { rows: 42 }, finished_at: '2026-12-16T00:05:00Z', ...this.runFiles } : {}),
    };
  }
  /** A get_or_create that finds an open session. */
  reused = false;
  labels: Record<string, string> = {};
  /** Runs before each read of the session, as a second client acting meanwhile. */
  onRead?: () => void;
  refuseHydrate = false;
  /** What a succeeded run says about its files (amendment 8). */
  runFiles: Record<string, unknown> = {};
  batch?: Record<string, unknown>;
  refuseBatch = false;
  ports: Record<string, unknown>[] = [];
  portReads: number[] = [];
  portView(port: number) {
    const visibility = this.exposed.get(port);
    const address = this.tcp.get(port);
    return {
      port,
      visibility,
      url: `https://${port}-${ID}.preview.test`,
      created_at: '2026-11-05T00:00:00Z',
      ...(visibility === 'private' ? { preview_token: 'sbxp1.secret', preview_token_expires_at: '2026-11-05T01:00:00Z' } : {}),
      ...(this.allowlists.get(port)?.length ? { allowed_ips: this.allowlists.get(port) } : {}),
      ...(address ? { tcp_public_port: Number(address.slice(address.lastIndexOf(':') + 1)), tcp_address: address } : {}),
    };
  }
  tcp = new Map<number, string>();
  tcpAnswer: string | undefined;
  /** An apid of the previous release: it ignores tcp. */
  ignoreTcp = false;
  exposed = new Map<number, string>();
  allowlists = new Map<number, string[]>();
  /** An apid of the previous release: it ignores allowed_ips. */
  ignoreAllowlist = false;
  fileLinks: Record<string, unknown>[] = [];
  patched?: Record<string, unknown>;
  deleted = 0;
  background = new Map<string, { out: string; polls: number; finishAfter: number }>();
  inputs: { handle: string; data: string }[] = [];
  browserUp = false;
  actions: Record<string, unknown>[] = [];
  actionReads = 0;
  actionResults = new Map<number, Record<string, unknown>>();
  lives: Record<string, unknown>[] = [];
  profileSaves = 0;
  profilesDeleted: string[] = [];
  desktopProfilesDeleted: string[] = [];
  desktopProfileSaves = 0;
  recordingListBefore: string | null = null;
  recordingsDeleted = 0;
  /** ADR-20261209094558: checkpoints, named volumes and the resume refusal. */
  resumeBodies: Record<string, unknown>[] = [];
  pauseBodies: Record<string, unknown>[] = [];
  refuseResume = false;
  outcome?: { code: string; message?: string };
  checkpointReads = 0;
  checkpointBody?: Record<string, unknown>;
  checkpointStart?: Record<string, unknown>;
  checkpointsDeleted: string[] = [];
  volumeBodies: Record<string, unknown>[] = [];
  volumeReads = 0;
  volumesDeleted: string[] = [];
  checkpointView(state: string) {
    return {
      id: 'ckpt-1', name: 'warm', state, source_sandbox_id: ID, labels: { team: 'a' }, stored_bytes: 4096,
      shape: { kind: 'ephemeral', preset: 'codex', ram_mb: 1024, network_mode: 'registries' }, created_at: '2026-12-15T00:00:00Z',
      ...(state === 'ready' ? { ready_at: '2026-12-15T00:01:00Z' } : {}),
    };
  }
  volumeView(requested: boolean) {
    return {
      id: 'vol-1', name: 'data', size_gb: 2, stored_bytes: 0, created_at: '2026-12-15T00:00:00Z',
      ...(requested ? { version_requested_at: '2026-12-15T00:02:00Z', writer_sandbox_id: ID } : {}),
      latest_version: { id: requested ? 'v1' : 'v2', state: 'stored', reason: requested ? 'periodic' : 'requested', size_bytes: 10, created_at: '2026-12-15T00:00:00Z' },
    };
  }

  fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const auth = new Headers(init.headers).get('Authorization') ?? '';
    const method = init.method ?? 'GET';
    const path = url.pathname;
    const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    const control = auth === 'Bearer key-1';
    const data = auth.startsWith('Bearer sbx-') && !this.staleTokens.has(auth.slice(7));
    const body = init.body;
    const text = typeof body === 'string' ? body : '';
    const base = `/v1/sandboxes/${ID}`;

    if (control && method === 'POST' && path === '/v1/sandboxes') {
      this.created = JSON.parse(text);
      if (this.created?.kind) this.kind = String(this.created.kind);
      return json(this.reused ? 200 : 201, { ...this.view(), ...(this.reused ? { reused: true } : {}) });
    }
    if (control && method === 'PATCH' && path === base) {
      this.patched = JSON.parse(text);
      return json(200, this.view());
    }
    if (control && method === 'POST' && path === `${base}/runs`) {
      this.runRequest = JSON.parse(text);
      return json(202, this.runView('queued'));
    }
    if (control && method === 'POST' && (path === '/v1/browser-runs' || path === '/v1/desktop-runs')) {
      this.runPath = path;
      this.runRequest = JSON.parse(text);
      return json(202, this.runView('queued'));
    }
    if (control && method === 'GET' && path === `${base}/runs/run-1`) {
      this.runQueries.push(url.search);
      return json(200, this.runView(this.runStates.shift() ?? 'succeeded'));
    }
    if (control && method === 'GET' && path === `${base}/runs/run-1/files/q4/leads%20%231.csv`) {
      return new Response('name\nAda\n');
    }
    if (control && method === 'POST' && path === `${base}/runs/run-1/cancel`) {
      return json(200, this.runView('cancelled'));
    }
    if (control && method === 'GET' && path === `${base}/usage`) {
      return json(200, {
        sandbox_id: ID, measured_seconds: 9000, running_seconds: 5400, paused_seconds: 3600, frozen_seconds: 2400, gb_hours: 3,
        peak_memory_mb: 2100, final: true, updated_at: '2026-12-14T16:00:00Z',
        charge: { amount_millicents: 2500, rate_millicents_per_gb_hour: 5000, basis: 'overage', billed: false },
        estimate: { amount_millicents: 15000, rate_millicents_per_gb_hour: 5000, basis: 'overage_rate', billed: false },
      });
    }
    if (control && method === 'POST' && path === `${base}/file-links`) {
      const req = JSON.parse(text);
      this.fileLinks.push(req);
      const verb = req.op === 'write' ? 'upload' : 'download';
      return json(201, { path: req.path, op: req.op ?? 'read', url: `${base}/files:${verb}?gregale_file_token=sbxf1.secret`, expires_at: '2026-11-30T00:15:00Z' });
    }
    if (control && method === 'POST' && path === '/v1/sandboxes:batch_create') {
      if (this.refuseBatch) return json(429, { code: 'agent_limit', status: 429, title: 'Agent limit reached', detail: 'AgentRunQueuedPerAccount' });
      this.batch = JSON.parse(text);
      // One fake session stands in for each of the batch's.
      return json(201, { sandboxes: Array.from({ length: Number(this.batch?.count) }, () => this.view()) });
    }
    if (control && method === 'POST' && path === `${base}/checkpoints`) {
      this.checkpointBody = JSON.parse(text);
      this.checkpointReads = 0;
      return json(202, this.checkpointView('saving'));
    }
    if (control && method === 'GET' && path === '/v1/sandbox-checkpoints/ckpt-1') {
      return json(200, this.checkpointView(++this.checkpointReads > 1 ? 'ready' : 'saving'));
    }
    if (control && method === 'GET' && path === '/v1/sandbox-checkpoints') {
      return json(200, { items: [this.checkpointView('ready')] });
    }
    if (control && method === 'POST' && path === '/v1/sandbox-checkpoints/warm/start') {
      this.checkpointStart = JSON.parse(text);
      this.state = 'queued';
      return json(202, { sessions: Array.from({ length: Number(this.checkpointStart?.count) }, () => this.view()) });
    }
    if (control && method === 'DELETE' && path.startsWith('/v1/sandbox-checkpoints/')) {
      this.checkpointsDeleted.push(decodeURIComponent(path.slice('/v1/sandbox-checkpoints/'.length)));
      return new Response(null, { status: 204 });
    }
    if (control && method === 'POST' && path === '/v1/sandbox-volumes') {
      this.volumeBodies.push(JSON.parse(text));
      return json(201, this.volumeView(false));
    }
    if (control && method === 'POST' && path === '/v1/sandbox-volumes/data/versions') {
      this.volumeReads = 0;
      return json(202, this.volumeView(true));
    }
    if (control && method === 'GET' && path === '/v1/sandbox-volumes/data') {
      return json(200, this.volumeView(++this.volumeReads < 2));
    }
    if (control && method === 'GET' && path === '/v1/sandbox-volumes/data/versions') {
      return json(200, { items: [this.volumeView(false).latest_version] });
    }
    if (control && method === 'PATCH' && path === '/v1/sandbox-volumes/data') {
      this.volumeBodies.push(JSON.parse(text));
      return json(200, { ...this.volumeView(false), size_gb: 4 });
    }
    if (control && method === 'GET' && path === '/v1/sandbox-volumes') {
      return json(200, { items: [this.volumeView(false)] });
    }
    if (control && method === 'DELETE' && path.startsWith('/v1/sandbox-volumes/')) {
      this.volumesDeleted.push(decodeURIComponent(path.slice('/v1/sandbox-volumes/'.length)));
      return new Response(null, { status: 204 });
    }
    if (control && method === 'POST' && (path === `${base}/pause` || path === `${base}/resume`)) {
      this.controls.push(path.slice(base.length));
      if (path.endsWith('/resume')) {
        const req = text ? JSON.parse(text) : {};
        this.resumeBodies.push(req);
        if (this.refuseResume && !req.accept_older_volume_versions) {
          // As agentd: the claim is refused and the session goes back to
          // paused, the refusal its outcome.
          this.state = 'paused';
          this.outcome = { code: 'sandbox_volume_version_behind', message: 'accept the older version' };
          return json(202, this.view());
        }
        this.outcome = undefined;
      }
      if (path.endsWith('/pause')) this.pauseBodies.push(text ? JSON.parse(text) : {});
      this.state = path.endsWith('/pause') ? 'pausing' : 'resuming';
      return json(202, this.view());
    }
    if (control && method === 'GET' && path === '/v1/sandbox-checkpoints/warm') return json(200, this.checkpointView('ready'));
    if (control && method === 'GET' && path === base) {
      this.onRead?.();
      this.reads++;
      if (this.state === 'queued') this.state = 'starting';
      else if (this.state === 'starting' || this.state === 'resuming') this.state = 'ready';
      else if (this.state === 'pausing') this.state = 'paused';
      return json(200, this.view());
    }
    if (control && method === 'DELETE' && path === base) {
      this.deleted++;
      this.state = 'closed';
      return json(200, this.view());
    }
    if (control && method === 'POST' && path === `${base}/ports`) {
      const req = JSON.parse(text);
      this.ports.push(req);
      this.exposed.set(req.port, req.visibility);
      if (req.allowed_ips && !this.ignoreAllowlist) this.allowlists.set(req.port, req.allowed_ips);
      if (req.tcp === true && !this.ignoreTcp) this.tcp.set(req.port, this.tcpAnswer ?? `tcp.test:${50000 + req.port}`);
      if (req.tcp === false && !this.ignoreTcp) this.tcp.delete(req.port);
      return json(201, this.portView(req.port));
    }
    const portRead = control && method === 'GET' ? new RegExp(`^${base}/ports/(\\d+)$`).exec(path) : null;
    if (portRead) {
      const port = Number(portRead[1]);
      this.portReads.push(port);
      if (!this.exposed.has(port)) return json(404, { code: 'sandbox_not_found', status: 404 });
      return json(200, this.portView(port));
    }
    if (control && path === `${base}/browser/request-rules`) {
      if (method === 'PUT') this.requestRules = JSON.parse(text);
      return json(200, { ...this.requestRules, revision: 2, applied_revision: 2, hits: [{ id: 'img', hits: 3 }] });
    }
    if (control && method === 'POST' && path === `${base}/actions`) {
      this.actions.push(JSON.parse(text));
      return json(202, { sandbox_id: ID, seq: this.actions.length, kind: 'click', state: 'pending', result_url: `${base}/actions/1` });
    }
    if (control && method === 'GET' && path.startsWith(`${base}/actions/`) && path.endsWith('/pdf')) {
      return new Response(new TextEncoder().encode('%PDF-1.7'), { status: 200, headers: { 'Content-Type': 'application/pdf' } });
    }
    const actionSeq = Number(path.startsWith(`${base}/actions/`) ? path.slice(`${base}/actions/`.length) : NaN);
    if (control && method === 'GET' && this.actionResults.has(actionSeq)) {
      return json(200, { sandbox_id: ID, seq: actionSeq, state: 'done', kind: 'network', ...this.actionResults.get(actionSeq) });
    }
    if (control && method === 'GET' && path === `${base}/actions/1`) {
      // The first read's wait runs out with the action still running.
      this.actionReads++;
      return this.actionReads === 1
        ? json(200, { sandbox_id: ID, seq: 1, kind: 'click', state: 'running' })
        : json(200, { sandbox_id: ID, seq: 1, kind: 'click', state: 'done', exit_code: 0, result: { url: 'https://example.test/' } });
    }
    if (control && method === 'POST' && path === `${base}/live`) {
      this.lives.push(JSON.parse(text));
      return json(201, { url: `https://9223-${ID}.preview.test/?t=sbxp1.live`, mode: JSON.parse(text).control ? 'control' : 'view', expires_at: '2026-11-05T01:00:00Z' });
    }
    if (control && method === 'GET' && path === '/v1/desktop-profiles') {
      return json(200, { items: [{ name: 'home', bytes: 4096, generation: 1, created_at: 'c', updated_at: 'u', last_used_at: 'l', expires_at: 'e' }] });
    }
    if (control && method === 'DELETE' && path.startsWith('/v1/desktop-profiles/')) {
      this.desktopProfilesDeleted.push(decodeURIComponent(path.slice('/v1/desktop-profiles/'.length)));
      return new Response(null, { status: 204 });
    }
    if (control && method === 'GET' && path === '/v1/browser-profiles') {
      return json(200, {
        items: [{ name: 'shop', bytes: 2048, generation: 3, created_at: 'c', updated_at: 'u', last_used_at: 'l', in_use_by: ID }],
      });
    }
    if (control && method === 'GET' && path === `${base}/recording`) {
      return json(200, { sandbox_id: ID, state: 'finished', truncated: false, bytes: 4096, frames: 12, duration_ms: 30000, started_at: 's', ended_at: 'e', expires_at: 'x', player_url: `/v1/sandboxes/${ID}/recording/player`, segments: [{ n: 1, start_ms: 0, end_ms: 10000, frames: 12, bytes: 4096, url: `${base}/recording/segments/1` }] });
    }
    if (control && method === 'GET' && path === `${base}/recording/timeline`) {
      return json(200, { events: [{ t: 5, type: 'action', fields: { action_id: 'a' }, action: { seq: 1, kind: 'click', state: 'done', exit_code: 0, result_url: `${base}/actions/1` } }] });
    }
    if (control && method === 'GET' && path === '/v1/browser-recordings') {
      this.recordingListBefore = url.searchParams.get('before');
      return json(200, { items: [{ sandbox_id: ID, state: 'finished', truncated: false, bytes: 4096, frames: 12, duration_ms: 30000, started_at: 's', ended_at: 'e', expires_at: 'x', player_url: `/v1/sandboxes/${ID}/recording/player` }], next: 'n1' });
    }
    if (control && method === 'DELETE' && path === `${base}/recording`) {
      this.recordingsDeleted++;
      return new Response(null, { status: 204 });
    }
    if (control && method === 'DELETE' && path.startsWith('/v1/browser-profiles/')) {
      this.profilesDeleted.push(decodeURIComponent(path.slice('/v1/browser-profiles/'.length)));
      return new Response(null, { status: 204 });
    }
    if (!path.startsWith(base)) return new Response('404 page not found', { status: 404 });
    if (!data) return new Response('404 page not found', { status: 404 });
    const sub = path.slice(base.length);
    const rel = url.searchParams.get('path') ?? '';
    switch (`${method} ${sub}`) {
      case 'POST /exec': {
        const req = JSON.parse(text) as Command & { background?: boolean };
        this.commands.push(req);
        const script = req.cmd[2] ?? '';
        if (req.background) {
          const handle = `c${this.background.size + 1}`;
          const long = script.includes('server');
          this.background.set(handle, { out: long ? 'listening\n' : `ran ${script}\n`, polls: 0, finishAfter: long ? 4 : 0 });
          return json(202, { handle, exit_code: 0, wall_time_ms: 0 });
        }
        if (script === 'gregale-browser --wait 1') {
          return json(200, { stdout: '', stderr: '', exit_code: this.browserUp ? 0 : 1, wall_time_s: 1 });
        }
        if (script.startsWith('tar ')) {
          const name = /-cf \/workspace\/(\S+)/.exec(script)![1]!;
          this.files.set(name, new TextEncoder().encode('TARBYTES'));
        }
        return json(200, { stdout: `ran\n`, stderr: '', exit_code: 0, wall_time_s: 0.01 });
      }
      case 'GET /files': {
        const f = this.files.get(rel);
        return f ? new Response(f, { status: 200 }) : json(404, { code: 'sandbox_entry_not_found', status: 404 });
      }
      case 'PUT /files':
        this.files.set(rel, new Uint8Array(body as Uint8Array));
        return json(200, { bytes: (body as Uint8Array).length });
      case 'GET /files:stat':
        return this.files.has(rel)
          ? json(200, { path: rel, type: 'file', size: this.files.get(rel)!.length })
          : rel === 'src'
            ? json(200, { path: rel, type: 'dir', size: 0 })
            : json(404, { code: 'sandbox_entry_not_found', status: 404 });
      case 'GET /files:list':
        return json(200, {
          entries: [
            { path: 'src/a.ts', type: 'file', size: 1 },
            { path: 'src/lib', type: 'dir', size: 0 },
            { path: 'src/link', type: 'symlink', size: 0 },
          ],
        });
      case 'POST /files:remove':
        this.files.delete(JSON.parse(text).path);
        return json(200, {});
      case 'POST /browser-profile:save':
        this.profileSaves++;
        return json(200, { bytes: 2048, sha256: 'cd' });
      case 'POST /desktop-profile:save':
        this.desktopProfileSaves++;
        return json(200, { bytes: 4096, sha256: 'ef' });
      case 'GET /stats': {
        if (this.statsRefusal) return json(409, { code: this.statsRefusal, title: 'x', detail: 'y' });
        const sample = { at: '2026-12-14T16:00:05Z', cpu_percent: 50, memory_bytes: 200, rx_bytes: 7, tx_bytes: 9 };
        return json(200, {
          sandbox_id: ID, state: 'running', vcpus: 2, memory_limit_mb: 1024, interval_seconds: 5, current: sample, history: [sample],
          disk: { used_bytes: 1000, total_bytes: 4000, at: '2026-12-14T16:00:05Z' },
        });
      }
      case 'POST /workspace:hydrate':
        if (this.refuseHydrate) return json(507, { code: 'sandbox_disk_full', status: 507 });
        this.hydrated.push(new Uint8Array(body as Uint8Array));
        return json(200, { bytes: 1, entries: 1 });
    }
    const typed = /^\/exec\/(c\d+)\/input$/.exec(sub);
    if (method === 'POST' && typed) {
      this.inputs.push({ handle: typed[1]!, data: Buffer.from(JSON.parse(text).data, 'base64').toString() });
      return json(200, { handle: typed[1], argv: [], running: true });
    }
    const out = /^\/exec\/(c\d+)$/.exec(sub);
    if (method === 'GET' && out) {
      const cmd = this.background.get(out[1]!)!;
      const offset = Number(url.searchParams.get('stdout_offset'));
      cmd.polls++;
      const running = cmd.polls <= cmd.finishAfter;
      const chunk = cmd.out.slice(offset);
      return json(200, {
        handle: out[1],
        running,
        exit_code: running ? 0 : 3,
        stdout: Buffer.from(chunk).toString('base64'),
        stderr: null,
        stdout_offset: cmd.out.length,
        stderr_offset: 0,
      });
    }
    return json(404, { code: 'not_found' });
  };

  view() {
    const placed = this.state === 'ready';
    const token = `sbx-${++this.tokens}`;
    return {
      id: ID,
      state: this.state,
      kind: this.kind,
      preset: 'codex',
      ram_mb: 1024,
      network: { mode: 'registries' },
      expires_at: '2026-11-05T04:00:00Z',
      labels: this.labels,
      ...(this.outcome ? { outcome: this.outcome } : {}),
      // As apid: every live session's read mints a token; a paused one's
      // names no VM, and a call with it resumes the session.
      ...(this.state !== 'closed' ? { token, token_expires_at: new Date(Date.now() + (placed ? 900_000 : 900_000)).toISOString() } : {}),
    };
  }
}

function setup() {
  const fake = new FakeGregale();
  const client = new GregaleSandboxClient({ apiKey: 'key-1', apiBase: API, fetch: fake.fetch as typeof fetch, readyTimeoutMs: 10_000 });
  return { fake, client };
}

test('create waits for the VM and materializes the manifest', async () => {
  const { fake, client } = setup();
  const dir = await mkdtemp(join(tmpdir(), 'gregale-sbx-'));
  await writeFile(join(dir, 'notes.txt'), 'local notes');
  const manifest = new Manifest({
    entries: {
      'README.md': { type: 'file', content: 'hello' },
      docs: { type: 'local_dir', src: dir },
      repo: { type: 'git_repo', repo: 'openai/openai-agents-js', ref: 'main' },
    },
    environment: { CI: '1' },
  });
  const session = await client.create({ manifest, options: { network: 'web', labels: { team: 'triage' } } });
  assert.equal(fake.state, 'ready');
  assert.deepEqual(fake.created, { preset: 'codex', network: { mode: 'web' }, labels: { team: 'triage' } });
  // adr: 20261202083459 §1 — an egress proxy implies web.
  await client.create({ manifest: new Manifest({ entries: {} }), options: { egressProxy: 'office' } });
  assert.deepEqual(fake.created, { preset: 'codex', network: { mode: 'web', egress_proxy: 'office' } });
  await assert.rejects(client.create({ manifest: new Manifest({ entries: {} }), options: { network: 'none', egressProxy: 'office' } }), TypeError);
  // adr: 20261230143000 §2 — a named network policy implies web.
  await client.create({ manifest: new Manifest({ entries: {} }), options: { networkPolicy: 'ci' } });
  assert.deepEqual(fake.created, { preset: 'codex', network: { mode: 'web', policy: 'ci' } });
  await assert.rejects(client.create({ manifest: new Manifest({ entries: {} }), options: { network: 'none', networkPolicy: 'ci' } }), TypeError);
  // adr: 20270101090000 §1 — an upload limit implies web and is whole MiB.
  await client.create({ manifest: new Manifest({ entries: {} }), options: { uploadLimitMb: 500 } });
  assert.deepEqual(fake.created, { preset: 'codex', network: { mode: 'web', upload_limit_mb: 500 } });
  await assert.rejects(client.create({ manifest: new Manifest({ entries: {} }), options: { uploadLimitMb: 0.5 } }), TypeError);
  await assert.rejects(client.create({ manifest: new Manifest({ entries: {} }), options: { network: 'none', uploadLimitMb: 5 } }), TypeError);
  // §2 — an empty policy, such as an unset variable, never clears the session's rules.
  await assert.rejects(session.updateNetwork({ policy: '' }), /policy is empty/);
  // adr: 20261220090000 §1 — static egress implies web and excludes a proxy.
  await client.create({ manifest: new Manifest({ entries: {} }), options: { staticEgress: 'shared' } });
  assert.deepEqual(fake.created, { preset: 'codex', network: { mode: 'web', static_egress: 'shared' } });
  await assert.rejects(client.create({ manifest: new Manifest({ entries: {} }), options: { staticEgress: 'shared', egressProxy: 'office' } }), TypeError);
  await assert.rejects(client.create({ manifest: new Manifest({ entries: {} }), options: { network: 'none', staticEgress: 'shared' } }), TypeError);
  // adr: 20261203195815 §2, §4 — an organization's profile and an action cap.
  await client.create({
    manifest: new Manifest({ entries: {} }),
    options: {
      network: 'web', browser: true, browserProfile: { name: 'crm', org: 'acme' }, maxActions: 40,
      // adr: 20261204171327 §1 — the session's locale, timezone and location.
      locale: 'de-DE', timezone: 'Europe/Berlin', geolocation: { latitude: 52.52, longitude: 13.405, accuracy: 50 },
      // adr: 20261205144118 §1 — the device the browser renders as.
      device: 'iphone-15', userAgent: 'UA/{chrome}',
    },
  });
  assert.deepEqual(fake.created, {
    preset: 'codex',
    network: { mode: 'web' },
    browser: true,
    browser_profile: { name: 'crm', org: 'acme' },
    max_actions: 40,
    locale: 'de-DE',
    timezone: 'Europe/Berlin',
    geolocation: { latitude: 52.52, longitude: 13.405, accuracy: 50 },
    device: 'iphone-15',
    user_agent: 'UA/{chrome}',
  });
  assert.equal(fake.hydrated.length, 1);
  const archive = new TextDecoder('latin1').decode(gunzipSync(fake.hydrated[0]!));
  for (const name of ['README.md', 'hello', 'docs/', 'docs/notes.txt', 'local notes']) assert.ok(archive.includes(name), name);
  const clone = fake.commands.find((c) => c.cmd[2]?.includes('git fetch'));
  assert.ok(clone?.cmd[2]?.includes("'https://github.com/openai/openai-agents-js.git'"));
  assert.ok(clone?.cmd[2]?.includes("origin 'main'"));
  assert.deepEqual(clone?.env, { CI: '1' });
  assert.equal(session.state.workspaceReady, true);
});

// adr: 20261027090013 item 16 — createMany sends one batch request and
// builds every session's workspace; a refused batch starts none.
test('createMany creates a batch in one request', async () => {
  const { fake, client } = setup();
  const manifest = new Manifest({ entries: { 'README.md': { type: 'file', content: 'hello' } } });
  const sessions = await client.createMany(2, { manifest, options: { labels: { eval: 'run-7' } } });
  assert.equal(sessions.length, 2);
  assert.deepEqual(fake.batch, { preset: 'codex', labels: { eval: 'run-7' }, count: 2 });
  assert.equal(fake.hydrated.length, 2);
  assert.ok(sessions.every((s) => s.state.workspaceReady));
  await assert.rejects(client.createMany(0), /count must be/);
  fake.refuseBatch = true;
  await assert.rejects(client.createMany(3), /AgentRunQueuedPerAccount|limit/i);
  assert.equal(fake.deleted, 0);
});

// adr: 20261224200000 amendment 2 — getOrCreate builds a new session's
// workspace, returns an open one as it is, and deletes only one it started.
test('getOrCreate', async () => {
  const manifest = new Manifest({ entries: { 'README.md': { type: 'file', content: 'hello' } }, environment: { MODE: 'ci' } });
  const made = setup();
  const first = await made.client.getOrCreate('triage', { manifest, options: { kind: 'persistent' } });
  assert.equal(made.fake.created?.name, 'triage');
  assert.equal(made.fake.created?.get_or_create, true);
  assert.equal(made.fake.hydrated.length, 1);
  assert.equal(first.state.workspaceReady, true);
  const setup1 = (made.fake.created?.labels as Record<string, string>)['gregale-workspace']!;
  assert.equal(new TextDecoder().decode(made.fake.files.get('.gregale-workspace')), setup1);

  const found = setup();
  found.fake.reused = true;
  found.fake.state = 'paused';
  const again = await found.client.getOrCreate('triage', { manifest });
  assert.deepEqual(found.fake.controls, ['/resume']);
  assert.equal(found.fake.hydrated.length, 0, 'an open session keeps its files');
  assert.equal(again.state.workspaceReady, true);
  assert.deepEqual(again.state.environment, { MODE: 'ci' });

  // A failed start deletes only a session no other call can be using: one
  // this call started and has not finished filling.
  for (const [reused, args, deleted] of [[true, { manifest }, 0], [false, undefined, 0], [false, { manifest }, 1]] as const) {
    const broken = setup();
    broken.fake.reused = reused;
    broken.fake.state = 'failed';
    await assert.rejects(broken.client.getOrCreate('triage', args));
    assert.equal(broken.fake.deleted, deleted);
  }
  const unfilled = setup();
  unfilled.fake.refuseHydrate = true;
  await assert.rejects(unfilled.client.getOrCreate('triage', { manifest }));
  assert.equal(unfilled.fake.deleted, 1);
  assert.equal(unfilled.fake.files.has('.gregale-workspace'), false);
  const labelled = setup();
  await labelled.client.getOrCreate('triage', { manifest, options: { checkpoint: 'warm' } });
  assert.equal((labelled.fake.created?.labels as Record<string, string>).team, 'a', "the checkpoint's labels are kept");
  const warm = setup();
  await warm.client.getOrCreate('triage', { options: { checkpoint: 'warm' } });
  assert.deepEqual(warm.fake.created, { checkpoint: 'warm', name: 'triage', get_or_create: true });
  await assert.rejects(made.client.getOrCreate(''), /needs a name/);
});

// adr: 20261224200000 amendment 2 — a second getOrCreate waits for the first
// to fill the workspace, and never returns a half-filled one.
test('getOrCreate waits for the workspace another call fills', async () => {
  const text = (s: string) => new TextEncoder().encode(s);
  const { fake, client } = setup();
  fake.reused = true;
  fake.labels = { 'gregale-workspace': 'aa' };
  // A checkpoint's or snapshot's own file is another setup's.
  fake.files.set('.gregale-workspace', text('old'));
  fake.onRead = () => {
    if (fake.reads === 5) fake.files.set('.gregale-workspace', text('aa'));
  };
  await client.getOrCreate('triage');
  assert.ok(fake.reads >= 5, `returned after ${fake.reads} reads`);

  const gone = setup();
  gone.fake.reused = true;
  gone.fake.labels = { 'gregale-workspace': 'aa' };
  gone.fake.onRead = () => {
    if (gone.fake.reads === 4) gone.fake.state = 'closed';
  };
  await assert.rejects(gone.client.getOrCreate('triage'), /is closed/);

  const stuck = setup();
  stuck.fake.reused = true;
  stuck.fake.labels = { 'gregale-workspace': 'aa' };
  await assert.rejects(stuck.client.getOrCreate('triage', { options: { readyTimeoutMs: 600 } }), /still being filled/);
  assert.equal(stuck.fake.deleted, 0);
});

test('unsupported manifests fail before a session is created', async () => {
  const { fake, client } = setup();
  const manifest = new Manifest({ entries: { data: { type: 's3_mount', bucket: 'b' } as never } });
  await assert.rejects(client.create({ manifest }), (err) => err instanceof SandboxUnsupportedFeatureError && /"data"/.test(err.message));
  await assert.rejects(client.create({ manifest: new Manifest({ root: '/app' }) }), SandboxUnsupportedFeatureError);
  assert.equal(fake.created, undefined);
});

test('commands run to completion or yield a session ID that write_stdin polls', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  const quick = await session.execCommand({ cmd: 'ls', yieldTimeMs: 2_000 });
  assert.match(quick, /Process exited with code 3/);
  assert.match(quick, /ran ls/);
  const server = await session.execCommand({ cmd: 'npm run server', yieldTimeMs: 0, tty: true });
  assert.match(server, /Process running with session ID 1/);
  assert.match(server, /listening/);
  assert.equal((fake.commands.at(-1) as { tty?: boolean }).tty, true);
  const done = await session.writeStdin({ sessionId: 1, chars: 'q', yieldTimeMs: 5_000 });
  assert.deepEqual(fake.inputs, [{ handle: 'c2', data: 'q' }]);
  assert.match(done, /Process exited with code 3/);
  await assert.rejects(session.writeStdin({ sessionId: 1 }), /no running command/);
  assert.equal(session.supportsPty(), true);
  assert.deepEqual(fake.commands.at(-1)?.cmd, ['/bin/sh', '-c', 'npm run server']);
  await assert.rejects(session.exec({ cmd: 'id', runAs: 'nobody' }), SandboxUnsupportedFeatureError);
  const root = await session.exec({ cmd: 'id', runAs: 'root' });
  assert.equal(root.exitCode, 0);
  assert.equal(fake.commands.at(-1)?.run_as, 'root');
});

test('files: read, list, stat and the editor', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  fake.files.set('src/a.ts', new TextEncoder().encode('const a = 1;\n'));
  assert.equal(new TextDecoder().decode(await session.readFile({ path: '/workspace/src/a.ts' })), 'const a = 1;\n');
  assert.equal(await session.pathExists('src/a.ts'), true);
  assert.equal(await session.pathExists('/workspace/missing'), false);
  assert.equal(await session.directoryExists('src'), true);
  assert.deepEqual(await session.listDir({ path: '/workspace/src' }), [
    { name: 'a.ts', path: '/workspace/src/a.ts', type: 'file' },
    { name: 'lib', path: '/workspace/src/lib', type: 'dir' },
    { name: 'link', path: '/workspace/src/link', type: 'other' },
  ]);
  await assert.rejects(session.readFile({ path: '/workspace/missing' }), /no such file/);
  await assert.rejects(session.readFile({ path: 'src/a.ts', maxBytes: 4 }), /over maxBytes/);
  const editor = session.createEditor();
  await editor.updateFile({ type: 'update_file', path: 'src/a.ts', diff: '@@\n-const a = 1;\n+const a = 2;\n' });
  assert.equal(new TextDecoder().decode(fake.files.get('src/a.ts')), 'const a = 2;\n');
  await editor.createFile({ type: 'create_file', path: 'src/b.ts', diff: '+export {};\n' });
  assert.equal(new TextDecoder().decode(fake.files.get('src/b.ts')), 'export {};');
  await editor.deleteFile({ type: 'delete_file', path: 'src/b.ts' });
  assert.equal(fake.files.has('src/b.ts'), false);
  await assert.rejects(session.writeFile('/etc/passwd', 'x'), /outside/);
});

test('a stale token is re-minted once', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  for (let i = 1; i <= fake.tokens; i++) fake.staleTokens.add(`sbx-${i}`);
  const reads = fake.reads;
  const res = await session.exec({ cmd: 'true' });
  assert.equal(res.exitCode, 0);
  assert.equal(fake.reads, reads + 1);
});

// adr: 20261122132055 — a paused session whose token went stale is not
// waited on until it is placed, which it never would be: the SDK takes the
// paused session's fresh token, and the call itself resumes the session.
test('a paused session is reached with a fresh token, not waited on', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  fake.state = 'paused';
  for (let i = 1; i <= fake.tokens; i++) fake.staleTokens.add(`sbx-${i}`);
  const commands = fake.commands.length;
  const res = await session.exec({ cmd: 'true' });
  assert.equal(res.exitCode, 0);
  assert.equal(fake.commands.length, commands + 1);
  assert.deepEqual(fake.controls, [], 'the SDK asked for the resume itself');
});

// adr: 20261122132055 §1 — an answer whose call resumed the session carries
// a fresh token, which the next calls use without reading the session; a
// refusal that carries one is retried with it at once.
test('a fresh token from the data plane is used for the next calls', async () => {
  const fake = new FakeGregale();
  const seen: string[] = [];
  let answer: 'fresh' | 'refuse' | 'plain' = 'plain';
  const expires = new Date(Date.now() + 900_000).toISOString();
  const wrapped = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const headers = new Headers(init.headers);
    const auth = headers.get('Authorization') ?? '';
    if (!auth.startsWith('Bearer sbx-')) return await fake.fetch(input, init);
    seen.push(auth.slice(7));
    const mode = answer;
    answer = 'plain';
    if (mode === 'refuse') {
      return new Response(JSON.stringify({ status: 503, code: 'sandbox_not_ready' }), { status: 503,
        headers: { 'Retry-After': '0', 'X-Gregale-Sandbox-Token': 'sbx-fresh-2', 'X-Gregale-Sandbox-Token-Expires-At': expires } });
    }
    if (auth.startsWith('Bearer sbx-fresh')) headers.set('Authorization', `Bearer sbx-${fake.tokens}`);
    const res = await fake.fetch(input, { ...init, headers });
    if (mode !== 'fresh') return res;
    const out = new Headers(res.headers);
    out.set('X-Gregale-Sandbox-Token', 'sbx-fresh-1');
    out.set('X-Gregale-Sandbox-Token-Expires-At', expires);
    return new Response(res.body, { status: res.status, headers: out });
  };
  const client = new GregaleSandboxClient({ apiKey: 'key-1', apiBase: API, fetch: wrapped as typeof fetch, readyTimeoutMs: 10_000 });
  const session = await client.create();
  const reads = fake.reads;
  seen.length = 0;
  answer = 'fresh';
  await session.exec({ cmd: 'true' });
  await session.exec({ cmd: 'true' });
  assert.equal(seen[1], 'sbx-fresh-1');
  answer = 'refuse';
  await session.exec({ cmd: 'true' });
  assert.deepEqual(seen.slice(2), ['sbx-fresh-1', 'sbx-fresh-2']);
  assert.equal(fake.reads, reads, 'a call read the session');
});

test('ports carry their token outside the session state', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  const endpoint = await session.resolveExposedPort(3000);
  assert.deepEqual(fake.ports, [{ port: 3000, visibility: 'private' }]);
  assert.equal(endpoint.host, `3000-${ID}.preview.test`);
  assert.equal(endpoint.port, 443);
  assert.equal(endpoint.tls, true);
  assert.equal(endpoint.query, 'gregale_preview_token=sbxp1.secret');
  assert.equal(session.state.exposedPorts, undefined);
  const serialized = JSON.stringify(await client.serializeSessionState(session.state));
  assert.ok(!serialized.includes('secret') && !serialized.includes('sbx-'));
});

// adr: 20261027090013 item 17 — a public TCP port is asked for on the
// ports route and answered as host and port; giving it up sends tcp: false.
test('public TCP ports', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  const tcp = await session.exposeTcpPort(5432);
  assert.deepEqual(tcp, { port: 5432, host: 'tcp.test', publicPort: 55432, address: 'tcp.test:55432' });
  // Exposing the preview again leaves the TCP port alone: no tcp field.
  await session.resolveExposedPort(5432);
  await session.releaseTcpPort(5432);
  assert.deepEqual(fake.ports, [
    { port: 5432, visibility: 'private', tcp: true },
    { port: 5432, visibility: 'private' },
    { port: 5432, visibility: 'private', tcp: false },
  ]);
  assert.deepEqual(fake.portReads, [5432]);
  fake.tcpAnswer = '[2001:db8::1]:50001';
  assert.deepEqual(await session.exposeTcpPort(6379), { port: 6379, host: '2001:db8::1', publicPort: 50001, address: '[2001:db8::1]:50001' });
});

// adr: 20261224140700 — portAllowedIps goes with every port the session
// exposes; giving a TCP port up sends none, so the port keeps its list.
test('portAllowedIps restricts the ports it exposes', async () => {
  const { fake, client } = setup();
  const portAllowedIps = ['203.0.113.0/24'];
  const session = await client.create({ manifest: new Manifest({ entries: {} }), options: { portAllowedIps } });
  await session.resolveExposedPort(3000);
  await session.exposeTcpPort(5432);
  await session.releaseTcpPort(5432);
  assert.deepEqual(fake.ports, [
    { port: 3000, visibility: 'private', allowed_ips: portAllowedIps },
    { port: 5432, visibility: 'private', tcp: true, allowed_ips: portAllowedIps },
    { port: 5432, visibility: 'private', tcp: false },
  ]);
  fake.ignoreAllowlist = true;
  await assert.rejects(session.resolveExposedPort(8080), /did not restrict/);
});

test('releasing a TCP port exposes nothing and keeps the visibility', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  // A port never exposed: one read, no expose.
  await session.releaseTcpPort(6379);
  // A port exposed without a TCP port: nothing to give up.
  await session.resolveExposedPort(3000);
  await session.releaseTcpPort(3000);
  // A public port keeps its visibility when its TCP port goes.
  fake.exposed.set(5432, 'public');
  fake.tcp.set(5432, 'tcp.test:55432');
  await session.releaseTcpPort(5432);
  assert.deepEqual(fake.portReads, [6379, 3000, 5432]);
  assert.deepEqual(fake.ports, [{ port: 3000, visibility: 'private' }, { port: 5432, visibility: 'public', tcp: false }]);
  assert.equal(fake.tcp.has(5432), false);
});

test('a Gregale that ignores tcp is an error both ways', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  fake.tcpAnswer = '';
  await assert.rejects(session.exposeTcpPort(5432), (err: unknown) => err instanceof SandboxError && err.code === 'exposed_port_unavailable' && /stays exposed/.test(err.message));
  fake.tcpAnswer = undefined;
  await session.exposeTcpPort(5432);
  fake.ignoreTcp = true;
  await assert.rejects(session.releaseTcpPort(5432), (err: unknown) => err instanceof SandboxError && /did not give up/.test(err.message));
});

test('TCP addresses are host:port', () => {
  assert.deepEqual(splitTcpAddress('tcp.test:50000'), { host: 'tcp.test', port: 50000 });
  assert.deepEqual(splitTcpAddress('[2001:db8::1]:50000'), { host: '2001:db8::1', port: 50000 });
  for (const bad of ['tcp.test', ':50000', 'tcp.test:0', 'tcp.test:70000', 'tcp.test:x', '2001:db8::1']) {
    assert.throws(() => splitTcpAddress(bad), SandboxError, bad);
  }
});

// adr: 20261027090013 item 15 — a file link is minted on the control plane
// for one workspace file and is never kept in the session state.
test('file links reach one workspace file', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  const read = await session.fileLink('/workspace/out/report.csv', { expiresInS: 600 });
  assert.equal(read.url, `${API}/v1/sandboxes/${ID}/files:download?gregale_file_token=sbxf1.secret`);
  assert.equal(read.op, 'read');
  assert.equal(read.path, 'out/report.csv');
  const write = await session.fileLink('in/data.bin', { op: 'write' });
  assert.ok(write.url.includes('/files:upload?'));
  assert.deepEqual(fake.fileLinks, [{ path: 'out/report.csv', expires_in_s: 600 }, { path: 'in/data.bin', op: 'write' }]);
  await assert.rejects(session.fileLink('/etc/passwd'), /inside \/workspace/);
  await assert.rejects(session.fileLink('/workspace'), /inside \/workspace/);
  assert.equal(fake.fileLinks.length, 2);
  assert.ok(!JSON.stringify(await client.serializeSessionState(session.state)).includes('sbxf1'));
});

test('the browser starts once and is reached over a private CDP port', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  const browser = await session.startBrowser();
  const scripts = fake.commands.map((c) => `${c.cmd[2]}${(c as { background?: boolean }).background ? ' &' : ''}`);
  assert.deepEqual(scripts, ['gregale-browser --wait 1', 'gregale-browser &', 'gregale-browser --wait 30']);
  assert.deepEqual(fake.ports, [{ port: 9222, visibility: 'private' }]);
  assert.equal(browser.cdpUrl, `https://9222-${ID}.preview.test`);
  assert.deepEqual(browser.headers, { Authorization: 'Bearer sbxp1.secret' });
  assert.equal(JSON.stringify(session.state).includes('secret'), false);

  const browserSession = await client.create({ options: { browser: true, ramMb: 1024 } });
  assert.equal(fake.created?.browser, true);
  assert.equal(fake.created?.ram_mb, 1024);
  await browserSession.close();

  fake.browserUp = true;
  fake.commands.length = 0;
  await session.startBrowser();
  assert.deepEqual(fake.commands.map((c) => c.cmd[2]), ['gregale-browser --wait 1'], 'a running browser is not started again');
});

test('docker sends the flag only when asked', async () => {
  const { fake, client } = setup();
  await client.create();
  assert.equal(fake.created?.docker, undefined);
  await client.create({ options: { docker: true } });
  assert.equal(fake.created?.docker, true);
});

test('browser actions, the live view and profiles', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { browser: true, ramMb: 1024, browserProfile: { name: 'shop' } } });
  assert.deepEqual(fake.created?.browser_profile, { name: 'shop' });

  const res = await session.browserAction({ kind: 'click', ref: 4, waitFor: 'load' });
  assert.deepEqual(fake.actions, [{ kind: 'click', ref: 4, wait_for: 'load' }]);
  assert.equal(fake.actionReads, 2, 'the action is read again until it ends');
  assert.deepEqual(res, { seq: 1, kind: 'click', exitCode: 0, result: { url: 'https://example.test/' } });

  const live = await session.openLiveView({ control: true });
  assert.deepEqual(fake.lives, [{ control: true }]);
  assert.equal(live.mode, 'control');
  assert.equal(JSON.stringify(session.state).includes('sbxp1.live'), false, 'the live link is not session state');

  assert.deepEqual(await session.saveBrowserProfile(), { bytes: 2048, sha256: 'cd' });
  assert.equal(fake.profileSaves, 1);
  const profiles = await client.listBrowserProfiles();
  assert.deepEqual(profiles, [{ name: 'shop', bytes: 2048, generation: 3, createdAt: 'c', updatedAt: 'u', lastUsedAt: 'l', inUseBy: ID }]);
  await client.deleteBrowserProfile('shop/x');
  assert.deepEqual(fake.profilesDeleted, ['shop/x']);
});

test('browser network and console capture', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { browser: true, captureBodies: true, allowPaymentFrames: true } });
  assert.equal(fake.created?.capture_bodies, true);
  assert.equal(fake.created?.allow_payment_frames, true);
  const entry = { seq: 7, state: 'failed', method: 'GET', url: 'https://api.test/x', error: 'net::ERR_FAILED', started_at: 't' };
  fake.actionResults.set(1, { exit_code: 0, result: { entries: [entry], next_after: 7, dropped: 2, pending: 1 } });
  fake.actionResults.set(2, { exit_code: 0, result: { entries: [], next_after: 0, dropped: 0 } });
  fake.actionResults.set(3, { exit_code: 0, result: { entry: 7, encoding: 'text', body: '{}' } });
  fake.actionResults.set(4, { exit_code: 0, result: { path: '/workspace/a.har', entries: 3, bytes: 99 } });
  fake.actionResults.set(5, { exit_code: 1, output: 'this session does not keep bodies' });

  assert.deepEqual(await session.browserNetwork({ errorsOnly: true, after: 3, urlContains: 'api' }), {
    entries: [entry], nextAfter: 7, dropped: 2, pending: 1,
  });
  assert.deepEqual(await session.browserConsole({ level: 'error' }), { entries: [], nextAfter: 0, dropped: 0 });
  assert.deepEqual(await session.browserNetworkBody(7), { entry: 7, mimeType: '', encoding: 'text', body: '{}', truncated: false });
  assert.deepEqual(await session.browserHar('/workspace/a.har'), { path: '/workspace/a.har', entries: 3, bytes: 99 });
  await assert.rejects(session.browserNetworkBody(8), /does not keep bodies/);
  assert.deepEqual(fake.actions, [
    { kind: 'network', errors_only: true, after: 3, url_contains: 'api' },
    { kind: 'console', level: 'error' },
    { kind: 'network_body', entry: 7 },
    { kind: 'har', path: '/workspace/a.har' },
    { kind: 'network_body', entry: 8 },
  ]);
});

test('desktop profiles', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { preset: 'desktop', desktopProfile: { name: 'home', mode: 'read_only' } } });
  assert.deepEqual(fake.created?.desktop_profile, { name: 'home', mode: 'read_only' });
  assert.equal(fake.created?.browser_profile, undefined);
  assert.deepEqual(await session.saveDesktopProfile(), { bytes: 4096, sha256: 'ef' });
  assert.equal(fake.desktopProfileSaves, 1);
  assert.deepEqual(await client.listDesktopProfiles(), [{ name: 'home', bytes: 4096, generation: 1, createdAt: 'c', updatedAt: 'u', lastUsedAt: 'l', expiresAt: 'e' }]);
  await client.deleteDesktopProfile('home');
  assert.deepEqual(fake.desktopProfilesDeleted, ['home']);
});

test('browser recordings', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { browser: true, ramMb: 1024, record: true } });
  assert.equal(fake.created?.record, true);
  const rec = await session.recording();
  assert.equal(rec.durationMs, 30000);
  assert.equal(rec.playerUrl, `/v1/sandboxes/${ID}/recording/player`);
  assert.deepEqual(rec.segments, [{ n: 1, startMs: 0, endMs: 10000, frames: 12, bytes: 4096, url: `/v1/sandboxes/${ID}/recording/segments/1` }]);
  const timeline = await session.recordingTimeline();
  assert.equal(timeline.events[0]?.action?.seq, 1);
  const list = await client.listBrowserRecordings('n0');
  assert.equal(fake.recordingListBefore, 'n0');
  assert.equal(list.next, 'n1');
  assert.deepEqual(list.items[0]?.segments, []);
  await client.deleteBrowserRecording(ID);
  assert.equal(fake.recordingsDeleted, 1);
});

test('state serializes to its identity and resumes only on this API', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  const saved = await client.serializeSessionState(session.state);
  assert.deepEqual(saved, { sandboxId: ID, apiBase: API });
  const state = await client.deserializeSessionState({ ...saved, manifest: { root: '/workspace' } });
  const resumed = await client.resume(state);
  assert.equal(resumed.sandboxId, ID);
  await assert.rejects(client.deserializeSessionState({ sandboxId: ID, apiBase: 'https://evil.test' }), /not this client's/);
  await assert.rejects(client.deserializeSessionState({ sandboxId: '../../v1/keys', apiBase: API }), /names no Gregale sandbox/);
  await resumed.close();
  await resumed.close();
  assert.equal(fake.deleted, 1);
  assert.equal(await resumed.running(), false);
  await assert.rejects(client.resume(state), /is closed/);
});

test('a filesystem pause sends its mode', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { kind: 'persistent' } });
  assert.equal(await session.pause({ mode: 'filesystem' }), true);
  assert.deepEqual(fake.pauseBodies, [{ mode: 'filesystem' }]);
});

// adr: 20261227171500 — a session's own paused retention.
test('a paused retention is set at create and changed later', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { kind: 'persistent', pausedRetentionS: 86_400 } });
  assert.equal(fake.created?.paused_retention_s, 86_400);
  await session.setPausedRetention(0);
  assert.deepEqual(fake.patched, { paused_retention_s: 0 }, "0 is the plan's");
});

test('a persistent session pauses on stop and resume resumes it', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { kind: 'persistent', volumeGb: 10, vcpu: 2 } });
  assert.deepEqual([fake.created?.kind, fake.created?.volume_gb, fake.created?.vcpu], ['persistent', 10, 2]);
  await session.stop();
  assert.equal(fake.state, 'paused');
  assert.equal(fake.deleted, 0, 'stop keeps a persistent session');
  assert.equal(await session.running(), false);
  assert.equal(await session.pause(), false, 'already paused');
  const state = await client.deserializeSessionState({ ...(await client.serializeSessionState(session.state)), manifest: { root: '/workspace' } });
  const resumed = await client.resume(state);
  assert.deepEqual(fake.controls, ['/pause', '/resume']);
  assert.equal(fake.state, 'ready');
  assert.equal(await resumed.running(), true);
  await resumed.close();
  assert.equal(fake.deleted, 1);
});

test('an ephemeral session does not pause; stop closes it', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  await assert.rejects(session.pause(), /freezes on its own/);
  await session.stop();
  assert.equal(fake.deleted, 1);
});

test('the workspace round-trips as an archive', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  const archive = await session.persistWorkspace();
  assert.equal(new TextDecoder().decode(archive), 'TARBYTES');
  assert.equal([...fake.files.keys()].filter((k) => k.startsWith('.gregale-persist-')).length, 0);
  await session.hydrateWorkspace(archive);
  assert.equal(gunzipSync(fake.hydrated.at(-1)!).toString(), 'TARBYTES');
});

test('the client needs an API key', () => {
  const saved = process.env.GREGALE_API_KEY;
  delete process.env.GREGALE_API_KEY;
  try {
    assert.throws(() => new GregaleSandboxClient({ apiBase: API }), /API key/);
  } finally {
    if (saved !== undefined) process.env.GREGALE_API_KEY = saved;
  }
});

// The SDK's own runner drives the client: it creates the session, the
// shell tool runs in it, and the run's owned session is closed at the end.
test('a SandboxAgent run executes its shell tool in a Gregale session', async () => {
  const { fake, client } = setup();
  const model = new ScriptedModel([
    [functionCall('exec_command', { cmd: 'ls' }, { callId: 'call-1' })],
    [assistantMessage('triaged')],
  ]);
  const agent = new SandboxAgent({ name: 'triage', instructions: 'Triage the PR.', model, capabilities: [shell()] });
  const result = await run(agent, 'go', { sandbox: { client, manifest: new Manifest({ entries: { 'PR.md': { type: 'file', content: '# PR' } } }) } });
  assert.equal(result.finalOutput, 'triaged');
  assert.ok(fake.commands.some((c) => c.cmd[2] === 'ls'), 'the shell tool ran in the session');
  assert.equal(fake.hydrated.length, 1);
  const toolOutput = JSON.stringify(model.calls.at(-1));
  assert.match(toolOutput, /Process exited with code 3/);
  assert.equal(fake.deleted, 1, 'the owned session was closed');
});

// The acceptance example, with a scripted model: the PR head is checked out
// in the session, the agent inspects it there, and the report comes back.
test('the PR triage example checks out the PR and reports', async () => {
  const { fake, client } = setup();
  const model = new ScriptedModel([
    [functionCall('exec_command', { cmd: 'git -C /workspace/repo log -1 --stat' }, { callId: 'call-1' })],
    [assistantMessage('Risk: low. Labels: docs.')],
  ]);
  const report = await triagePullRequest({ repo: 'openai/openai-agents-js', pr: 42, client, model });
  assert.equal(report, 'Risk: low. Labels: docs.');
  const clone = fake.commands.find((c) => c.cmd[2]?.includes('git fetch'));
  assert.ok(clone?.cmd[2]?.includes("origin 'refs/pull/42/head'"));
  assert.ok(fake.commands.some((c) => c.cmd[2] === 'git -C /workspace/repo log -1 --stat'));
  assert.equal(fake.deleted, 1);
});

test('browser dialogs: session policy and an action answer', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { browser: true, dialogs: 'leave' } });
  assert.equal(fake.created?.dialogs, 'leave');
  const open = { type: 'confirm', message: 'Delete?', answer: 'open', tab: 1 };
  fake.actionResults.set(1, { exit_code: 0, result: { url: 'https://e.test/', elements: [], dialog_open: open } });
  const res = await session.browserAction({ kind: 'snapshot', dialog: { accept: true, text: 'Ada' } });
  assert.deepEqual(fake.actions, [{ kind: 'snapshot', dialog: { accept: true, text: 'Ada' } }]);
  assert.deepEqual((res.result as { dialog_open: GregaleBrowserDialog }).dialog_open, open);
  await client.create({ options: { browser: true } });
  assert.equal(fake.created?.dialogs, undefined);
});

test('browser storage state: load on create, load, export', async () => {
  const { fake, client } = setup();
  const state: GregaleStorageState = {
    cookies: [{ name: 'sid', value: 's3cret', domain: 'e.test', path: '/', expires: -1, httpOnly: true, secure: true, sameSite: 'Lax' }],
    origins: [{ origin: 'https://e.test', localStorage: [{ name: 'k', value: 'v' }] }],
  };
  fake.actionResults.set(1, { exit_code: 0, result: { cookies: 1, origins: 1, skipped: 0 } });
  const session = await client.create({ options: { browser: true, storageState: state } });
  assert.equal(fake.created?.storage_state, undefined, 'the logins are not sent with the create');
  const before = fake.created;
  await assert.rejects(client.create({ options: { storageState: state } }), /needs browser: true/);
  assert.equal(fake.created, before, 'no session is created without a browser');
  const sent = fake.actions[0] as { kind: string; storage_state: { path: string; remove: boolean } };
  assert.equal(sent.kind, 'storage_state_import');
  assert.match(sent.storage_state.path, /^\/workspace\/\.gregale-storage-state-[0-9a-f]{16}\.json$/);
  assert.equal(sent.storage_state.remove, true);
  const rel = sent.storage_state.path.slice('/workspace/'.length);
  assert.deepEqual(JSON.parse(new TextDecoder().decode(fake.files.get(rel))), state);

  // A failed import deletes the file it wrote.
  fake.actionResults.set(2, { exit_code: 1, output: 'storage state: cookies is not a list' });
  await assert.rejects(session.loadStorageState('{"cookies":{}}'), /not a list/);
  const failed = (fake.actions[1] as { storage_state: { path: string } }).storage_state.path.slice('/workspace/'.length);
  assert.equal(fake.files.has(failed), false);

  // The export is read back and its file deleted.
  fake.actionResults.set(3, { exit_code: 0, result: { path: 'x', cookies: 1, origins: 1, bytes: 10 } });
  const get = fake.files.get.bind(fake.files);
  let exported = '';
  fake.files.get = (k: string) =>
    k.startsWith('.gregale-storage-state-') ? ((exported = k), new TextEncoder().encode(JSON.stringify(state))) : get(k);
  assert.deepEqual(await session.storageState(), state);
  const exp = fake.actions[2] as { kind: string; storage_state: { path: string; remove?: boolean } };
  assert.equal(exp.kind, 'storage_state_export');
  assert.equal(exp.storage_state.remove, undefined);
  assert.equal(`/workspace/${exported}`, exp.storage_state.path);
});

test('a name, request rules and credential uses go in the create request', async () => {
  const { fake, client } = setup();
  const credentials = [
    { env: 'GITHUB_TOKEN', hosts: ['api.github.com'], secret: { group: 'ci', key: 'GH' }, allow: [{ methods: ['GET'], paths: ['/repos/acme/**'] }] },
    { use: 'npm' as const, secret: { group: 'ci', key: 'NPM' } },
  ];
  await client.create({ options: { name: 'reviewer', credentials } });
  assert.equal(fake.created?.name, 'reviewer');
  assert.deepEqual(fake.created?.credentials, credentials);
});

test('brokered credentials go in the create request and imply web', async () => {
  const { fake, client } = setup();
  const credentials = [{ env: 'OPENAI_API_KEY', hosts: ['api.openai.com'], secret: { group: 'ai', key: 'OPENAI' } }];
  await client.create({ options: { credentials } });
  assert.deepEqual(fake.created?.credentials, credentials);
  assert.deepEqual(fake.created?.network, { mode: 'web' });
  await assert.rejects(client.create({ options: { network: 'none', credentials } }), /credentials need network/);
});

test('browser pdf and full-page screenshots', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { browser: true } });
  fake.actionResults.set(1, { kind: 'pdf', exit_code: 0, result: { path: '/workspace/a.pdf', bytes: 8 },
    pdf_url: `/v1/sandboxes/${session.sandboxId}/actions/1/pdf` });
  const pdf = await session.pdf({ path: '/workspace/a.pdf', format: 'A4', printBackground: true, margin: { top: '1cm' }, preferCSSPageSize: true });
  assert.deepEqual(fake.actions[0], { kind: 'pdf', pdf: { path: '/workspace/a.pdf', format: 'A4', print_background: true,
    margin: { top: '1cm' }, prefer_css_page_size: true } });
  assert.equal(pdf.path, '/workspace/a.pdf');
  assert.equal(pdf.bytes, 8);
  assert.equal(new TextDecoder().decode(pdf.data), '%PDF-1.7');

  // A PDF that could not be kept is an error that names the workspace file.
  fake.actionResults.set(2, { kind: 'pdf', exit_code: 0, result: { path: '/workspace/page.pdf', bytes: 8 } });
  await assert.rejects(session.pdf(), /\/workspace\/page\.pdf/);

  fake.actionResults.set(3, { kind: 'snapshot', exit_code: 0, result: { url: 'https://e.test/' }, screenshot_url: 'x' });
  await session.browserAction({ kind: 'snapshot', screenshot: true, fullPage: true });
  assert.deepEqual(fake.actions[2], { kind: 'snapshot', screenshot: true, full_page: true });
});

test('browser form and page actions', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { browser: true } });
  for (let seq = 1; seq <= 6; seq++) {
    fake.actionResults.set(seq, { kind: 'click', exit_code: 0, result: { url: 'https://e.test/' } });
  }
  await session.browserAction({ kind: 'click', selector: '#row', button: 'right', clickCount: 2 });
  await session.browserAction({ kind: 'drag', ref: 3, toSelector: '#done' });
  await session.browserAction({ kind: 'check', selector: '#terms', checked: false });
  await session.browserAction({ kind: 'wait', waitFor: 'network_idle' });
  await session.browserAction({ kind: 'request_help', reason: 'payment' });
  await session.browserAction({ kind: 'type_secret', ref: 4, name: 'crm-password', submit: true });
  assert.deepEqual(fake.actions, [
    { kind: 'click', selector: '#row', button: 'right', click_count: 2 },
    { kind: 'drag', ref: 3, to_selector: '#done' },
    { kind: 'check', selector: '#terms', checked: false },
    { kind: 'wait', wait_for: 'network_idle' },
    { kind: 'request_help', reason: 'payment' },
    { kind: 'type_secret', ref: 4, name: 'crm-password', submit: true },
  ]);
});

test('browser extract', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { browser: true } });
  const integrationId = '4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11';
  fake.actionResults.set(1, { kind: 'extract', exit_code: 0, result: { data: { price: 5 }, url: 'https://e.test/', page_truncated: true,
    integration_id: integrationId, model: 'gpt-4o-mini', ai_request_id: 'air_1', usage: { input_tokens: 9, output_tokens: 2, calls: 1 } } });
  const schema = { type: 'object', properties: { price: { type: 'number' } } };
  const out = await session.extract<{ price: number }>({ integrationId, model: 'gpt-4o-mini', schema, selector: 'main' });
  assert.deepEqual(fake.actions[0], { kind: 'extract', extract: { integration_id: integrationId, model: 'gpt-4o-mini', schema, selector: 'main' } });
  assert.equal(out.data.price, 5);
  assert.equal(out.pageTruncated, true);
  assert.deepEqual(out.usage, { inputTokens: 9, outputTokens: 2, calls: 1 });

  // A failed extraction throws its own words.
  fake.actionResults.set(2, { kind: 'extract', exit_code: 1,
    output: '{"code":"sandbox_extract_invalid_output","detail":"the model\'s answer does not match the schema"}' });
  await assert.rejects(session.extract({ integrationId, model: 'm', schema }), /does not match the schema/);
});

test('browser request rules: on create, set and read', async () => {
  const { fake, client } = setup();
  const session = await client.create({
    options: { browser: true, blockResourceTypes: ['image'], requestRules: [{ id: 'api', url: '*://api.test/**', action: 'mock', status: 201, body: '[]' }] },
  });
  assert.deepEqual(fake.created?.request_rules, [{ id: 'api', url: '*://api.test/**', action: 'mock', status: 201, body: '[]' }]);
  assert.deepEqual(fake.created?.block_resource_types, ['image']);
  const set = await session.setBrowserRequestRules({
    rules: [{ id: 'h', url: '**', methods: ['GET'], action: 'modify', setHeaders: { 'X-Tenant': 'acme' }, removeHeaders: ['x-old'] }],
  });
  assert.deepEqual(fake.requestRules, { request_rules: [{ id: 'h', action: 'modify', url: '**', methods: ['GET'], set_headers: { 'X-Tenant': 'acme' }, remove_headers: ['x-old'] }] });
  assert.deepEqual(set.rules, [{ id: 'h', url: '**', methods: ['GET'], action: 'modify', setHeaders: { 'X-Tenant': 'acme' }, removeHeaders: ['x-old'] }]);
  assert.equal(set.appliedRevision, 2);
  const read = await session.browserRequestRules();
  assert.deepEqual(read.hits, [{ id: 'img', hits: 3 }]);
  await session.setBrowserRequestRules({});
  assert.deepEqual(fake.requestRules, {}, 'an empty set clears');
  await client.create({ options: { browser: true } });
  assert.equal(fake.created?.request_rules, undefined);
});

// adr: 20261214155209 §1, §2
test('usage and stats read the session without resuming it', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  const usage = await session.usage();
  assert.equal(usage.runningSeconds, 5400);
  assert.equal(usage.gbHours, 3);
  assert.deepEqual(usage.estimate, { amountMillicents: 15000, rateMillicentsPerGbHour: 5000, basis: 'overage_rate', billed: false });
  assert.deepEqual(usage.charge, { amountMillicents: 2500, rateMillicentsPerGbHour: 5000, basis: 'overage', billed: false });
  const stats = await session.stats();
  assert.deepEqual(stats?.current, { at: '2026-12-14T16:00:05Z', cpuPercent: 50, memoryBytes: 200, rxBytes: 7, txBytes: 9 });
  assert.deepEqual(stats?.disk, { usedBytes: 1000, totalBytes: 4000, at: '2026-12-14T16:00:05Z' });
  assert.equal(stats?.history.length, 1);
  fake.statsRefusal = 'sandbox_not_ready';
  assert.equal(await session.stats(), undefined);
  fake.statsRefusal = '';
  fake.state = 'paused';
  assert.equal(await session.stats(), undefined);
  assert.equal(fake.controls.filter((c) => c.endsWith('/resume')).length, 0);
});

// adr: 20261209094558 §1 — a running session saves a checkpoint, waited
// until ready; sessions start from it one by one (create's checkpoint, no
// preset of their own) or many at once; checkpoints list and delete.
test('checkpoints save a session and start sessions from it', async () => {
  const { fake, client } = setup();
  const session = await client.create();
  const k = await session.checkpoint('warm', { labels: { team: 'a' } });
  assert.deepEqual(fake.checkpointBody, { name: 'warm', labels: { team: 'a' } });
  assert.equal(k.state, 'ready');
  assert.equal(k.shape.ramMb, 1024);
  assert.equal(k.readyAt, '2026-12-15T00:01:00Z');
  const saving = await session.checkpoint('warm', { wait: false });
  assert.equal(saving.state, 'saving');

  await client.create({ options: { checkpoint: 'warm', labels: { eval: 'run-0' } } });
  assert.deepEqual(fake.created, { checkpoint: 'warm', labels: { eval: 'run-0' } }, 'a checkpoint fixes the shape');
  const created = fake.created;
  await assert.rejects(client.create({ options: { checkpoint: 'warm', ramMb: 2048, volumes: [] } }), /drop ramMb, volumes/);
  assert.equal(fake.created, created, 'refused before the request');
  await client.create({ options: { volumes: [{ volume: 'data', mountPath: '/data', mode: 'ro', version: 'v2' }] } });
  assert.deepEqual((fake.created as Record<string, unknown> | undefined)?.volumes, [{ volume: 'data', mount_path: '/data', mode: 'ro', version: 'v2' }]);

  const started = await client.startCheckpoint('warm', { count: 2, name: 'run', labels: { eval: 'run-1' } });
  assert.equal(started.length, 2);
  assert.deepEqual(fake.checkpointStart, { count: 2, name: 'run', labels: { eval: 'run-1' } });
  assert.ok(started.every((s) => s.state.workspaceReady));
  await assert.rejects(client.startCheckpoint('warm', { count: 0 }), /count must be/);

  assert.deepEqual((await client.listCheckpoints()).map((c) => c.name), ['warm']);
  await client.deleteCheckpoint('warm');
  assert.deepEqual(fake.checkpointsDeleted, ['warm']);
});

// adr: 20261209094558 §2 — named volumes are created empty or from a
// version, publishing a version waits until it is the newest, and they
// list, grow and delete.
test('named volumes', async () => {
  const { fake, client } = setup();
  await assert.rejects(client.createVolume('data'), /sizeGb or fromVersion/);
  const v = await client.createVolume('data', { sizeGb: 2, labels: { team: 'a' } });
  await client.createVolume('copy', { fromVersion: 'v2' });
  assert.deepEqual(fake.volumeBodies, [{ name: 'data', size_gb: 2, labels: { team: 'a' } }, { name: 'copy', from_version: 'v2' }]);
  assert.equal(v.latestVersion?.id, 'v2');
  const published = await client.publishVolumeVersion('data');
  assert.equal(published.versionRequestedAt, undefined);
  assert.equal(published.latestVersion?.id, 'v2');
  assert.equal(fake.volumeReads, 2, 'polled until the version was stored');
  assert.ok((await client.publishVolumeVersion('data', { wait: false })).versionRequestedAt);
  assert.deepEqual((await client.listVolumeVersions('data')).map((x) => x.reason), ['requested']);
  assert.deepEqual((await client.listVolumes()).map((x) => x.name), ['data']);
  assert.equal((await client.resizeVolume('data', 4)).sizeGb, 4);
  await client.deleteVolume('data');
  assert.deepEqual(fake.volumesDeleted, ['data']);
});

// adr: 20261209094558 amendment 1 — a resume refused because a written
// volume's newer copy went with its node throws at once with the code;
// acceptOlderVolumeVersions sends the owner's acceptance.
test('a resume from an older volume version needs acceptOlderVolumeVersions', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { kind: 'persistent' } });
  await session.stop();
  const state = await client.deserializeSessionState({ ...(await client.serializeSessionState(session.state)), manifest: { root: '/workspace' } });
  fake.refuseResume = true;
  await assert.rejects(client.resume(state), /sandbox_volume_version_behind/);
  assert.equal(fake.state, 'paused');
  const resumed = await client.resume(state, { clientOptions: { acceptOlderVolumeVersions: true } });
  assert.deepEqual(fake.resumeBodies, [{}, { accept_older_volume_versions: true }]);
  assert.equal(await resumed.running(), true);
});

// adr: 20261223230500 §6
test('browserRuns.run opens a run on a page and long-polls it on its session', async () => {
  const { fake, client } = setup();
  fake.runStates = ['thinking', 'succeeded'];
  const run = await client.browserRuns.run({
    startUrl: 'https://shop.example.com', goal: 'price', integrationId: 'int-1', model: 'claude-sonnet-5-5',
    credentials: [{ name: 'shop', hosts: ['shop.example.com'], secret: { group: 'shop', key: 'PASSWORD' } }],
  });
  assert.deepEqual(fake.runRequest, {
    start_url: 'https://shop.example.com', goal: 'price', integration_id: 'int-1', model: 'claude-sonnet-5-5',
    credentials: [{ use: 'type', name: 'shop', hosts: ['shop.example.com'], secret: { group: 'shop', key: 'PASSWORD' } }],
  });
  assert.equal(run.state, 'succeeded');
  assert.equal(fake.runQueries.length, 2);
});

// adr: 20261215080439 amendment 7
test('client.desktopRuns.run opens a desktop for the run and long-polls it', async () => {
  const { fake, client } = setup();
  fake.runStates = ['thinking', 'succeeded'];
  const run = await client.desktopRuns.run({
    goal: 'export leads', integrationId: 'int-1', model: 'claude-sonnet-5-5', resolution: '1280x800', network: 'none',
    credentials: [{ name: 'crm', hosts: ['crm.example.com'], secret: { group: 'crm', key: 'PASSWORD' } }],
  });
  assert.equal(fake.runPath, '/v1/desktop-runs');
  assert.deepEqual(fake.runRequest, {
    goal: 'export leads', integration_id: 'int-1', model: 'claude-sonnet-5-5', resolution: '1280x800', network: { mode: 'none' },
    credentials: [{ use: 'type', name: 'crm', hosts: ['crm.example.com'], secret: { group: 'crm', key: 'PASSWORD' } }],
  });
  assert.equal(run.state, 'succeeded');
  assert.equal(fake.runQueries.length, 2);
});

// adr: 20261215080439 amendment 8
test('client.desktopRuns.readFile reads a file the run left', async () => {
  const { fake, client } = setup();
  fake.runStates = ['succeeded'];
  fake.runFiles = {
    files: [{ name: 'q4/leads #1.csv', size: 9, sha256: 'sha256:aa', url: '/v1/x' }],
    files_left_out: 1,
    files_expire_at: '2026-12-23T00:05:00Z',
  };
  const run = await client.desktopRuns.run({ goal: 'export leads', integrationId: 'int-1', model: 'claude-sonnet-5-5' });
  assert.deepEqual(run.files, [{ name: 'q4/leads #1.csv', size: 9, sha256: 'sha256:aa' }]);
  assert.equal(run.filesLeftOut, 1);
  assert.equal(run.filesExpireAt, '2026-12-23T00:05:00Z');
  const body = await client.desktopRuns.readFile(run, 'q4/leads #1.csv');
  assert.equal(new TextDecoder().decode(body), 'name\nAda\n');
});

// adr: 20261215080439 §1, §5, §8
test('desktopRuns.run starts a run and long-polls it to its answer', async () => {
  const { fake, client } = setup();
  const session = await client.create({ options: { preset: 'desktop' } });
  fake.runStates = ['thinking', 'waiting_for_person', 'acting', 'succeeded'];
  const waits: string[] = [];
  const run = await session.desktopRuns.run({
    goal: 'export leads', integrationId: 'int-1', model: 'claude-sonnet-5-5', schema: { type: 'object' },
    onWaiting: (r) => waits.push(r.help?.reason ?? ''),
  });
  assert.deepEqual(fake.runRequest, { goal: 'export leads', integration_id: 'int-1', model: 'claude-sonnet-5-5', schema: { type: 'object' } });
  assert.equal(run.state, 'succeeded');
  assert.deepEqual(run.data, { rows: 42 });
  assert.equal(run.usage.cacheReadTokens, 100);
  assert.deepEqual(waits, ['sign_in'], 'onWaiting fires once per wait');
  assert.equal(fake.runQueries[0], '?wait=25&state=queued');
  const cancelled = await session.desktopRuns.cancel('run-1');
  assert.equal(cancelled.state, 'cancelled');
});

