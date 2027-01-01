// A fake Gregale API for the provider's tests. With local set, a foreground
// command runs on this machine (the guest helper uses python3) and the file
// API reaches absolute paths here too, as it does in a session
// (ADR-20270101094500), so tests use ones in a temporary directory.

import { execFileSync } from 'node:child_process';
import { mkdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { dirname } from 'node:path';
import { GregaleSandbox, type GregaleSandboxOptions } from '../src/index.js';

export const API = 'https://api.gregale.test';
export const ID = '6c1f0a3e-8a52-4a6f-9d0e-2b7c5e4d1a90';

export type Exec = { cmd: string[]; workdir?: string; env?: Record<string, string>; timeout_ms?: number; background?: boolean };

/** A background command: what it prints, then its exit, over two polls. */
export type Background = { argv: string[]; stdout: string; exitCode: number; signal?: number; polls: number; running: number; killed: boolean; inputs: Record<string, unknown>[] };

const b64 = (s: string) => Buffer.from(s).toString('base64');

export class FakeGregale {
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
  /** Run foreground commands on this machine instead of answering `answer`. */
  local = false;
  /** In local mode, where /workspace is on this machine (file API and commands). */
  workspace?: string;
  /** Local commands whose text matches fail as if python3 were missing. */
  failCommands?: RegExp;
  /** Local command answers are marked output_truncated. */
  truncate = false;
  /** How many polls a background command runs for, and how it ends. */
  backgroundPolls = 1;
  backgroundEnd: { exitCode: number; signal?: number } = { exitCode: 0 };
  background = new Map<string, Background>();
  /** What a background command prints. */
  backgroundOutput = 'ready\n';
  /** gregale-desktop calls, by argv. */
  desktop: string[][] = [];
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
    if (method === 'POST' && sub === '/resume') {
      this.state = 'ready';
      return json(202, view());
    }
    if (method === 'POST' && sub === '/pause') {
      this.paused++;
      this.state = 'paused';
      return json(202, view());
    }
    if (method === 'POST' && sub === '/exec') {
      const req = JSON.parse(String(init.body)) as Exec;
      this.execs.push(req);
      if (req.background) {
        const handle = `h${this.background.size + 1}`;
        this.background.set(handle, { argv: req.cmd, stdout: this.backgroundOutput, ...this.backgroundEnd, polls: 0, running: this.backgroundPolls, killed: false, inputs: [] });
        return json(201, { handle });
      }
      if (req.cmd[0] === '/usr/local/bin/gregale-desktop') {
        const args = req.cmd.slice(1);
        this.desktop.push(args);
        const out = args[0] === 'screenshot' ? b64('PNG fake') : args[0] === 'size' ? '1024x768\n' : args[0] === 'cursor' ? '10 20\n' : '';
        return json(200, { stdout: out, stderr: '', exit_code: 0, wall_time_s: 0.01 });
      }
      if (this.local && !headers.get('Accept')?.includes('event-stream')) {
        const ws = (t: string) => (this.workspace ? t.replaceAll('/workspace/', `${this.workspace}/`) : t);
        const [bin, ...rest] = (req.cmd[0] === '/bin/bash' ? ['/bin/bash', '-c', req.cmd.at(-1)!] : req.cmd).map(ws);
        if (this.failCommands?.test(rest.join(' '))) {
          return json(200, { stdout: '', stderr: 'bash: python3: command not found\n', exit_code: 127, wall_time_s: 0.01 });
        }
        try {
          const stdout = execFileSync(bin!, rest, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
          return json(200, { stdout, stderr: '', exit_code: 0, wall_time_s: 0.01, ...(this.truncate ? { output_truncated: true } : {}) });
        } catch (err) {
          const e = err as { stdout?: string; stderr?: string; status?: number };
          return json(200, { stdout: e.stdout ?? '', stderr: e.stderr ?? '', exit_code: e.status ?? 1, wall_time_s: 0.01 });
        }
      }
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
    const bg = /^\/exec\/(h\d+)(\/input)?$/.exec(sub);
    if (bg) {
      const c = this.background.get(bg[1]!);
      if (!c) return json(404, { code: 'sandbox_entry_not_found', detail: bg[1] });
      if (bg[2] && method === 'POST') {
        c.inputs.push(JSON.parse(String(init.body)));
        return new Response(null, { status: 204 });
      }
      if (method === 'DELETE') {
        c.killed = true;
        c.exitCode = 137;
        c.signal = 9;
        return new Response(null, { status: 204 });
      }
      // The output on the first poll; running for `running` polls, then ended.
      const first = c.polls++ === 0;
      const done = c.killed || c.polls > c.running;
      const off = Number(url.searchParams.get('stdout_offset') ?? 0);
      const out = first ? c.stdout : '';
      return json(200, {
        handle: bg[1], argv: c.argv, running: !done, ...(done ? { exit_code: c.exitCode, ...(c.signal ? { signal: c.signal } : {}) } : {}),
        stdout: out ? b64(out) : null, stderr: null, stdout_offset: off + Buffer.byteLength(out), stderr_offset: 0,
      });
    }
    if (method === 'GET' && sub === '/exec') {
      return json(200, { commands: [...this.background].map(([handle, c]) => ({ handle, argv: c.argv, running: !c.killed && c.polls <= c.running })) });
    }
    const path = url.searchParams.get('path') ?? '';
    const outside = this.local && path.startsWith('/');
    if (sub === '/files:stat' && outside) {
      const st = statSync(path, { throwIfNoEntry: false });
      if (!st) return json(404, { code: 'sandbox_entry_not_found', detail: 'no such file' });
      return json(200, { path, type: st.isDirectory() ? 'dir' : 'file', size: st.size, mode: st.mode & 0o777, mtime_unix_ms: Math.trunc(st.mtimeMs) });
    }
    if (sub === '/files' && (outside || this.workspace)) {
      const file = outside ? path : `${this.workspace}/${path}`;
      if (method === 'PUT') {
        mkdirSync(dirname(file), { recursive: true });
        writeFileSync(file, Buffer.from(await new Response(init.body).arrayBuffer()));
        return new Response(null, { status: 204 });
      }
      try {
        return new Response(readFileSync(file), { status: 200, headers: { 'Content-Type': 'application/octet-stream' } });
      } catch {
        return json(404, { code: 'sandbox_entry_not_found', detail: 'no such file' });
      }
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

export function sandbox(fake: FakeGregale, opts: GregaleSandboxOptions = {}): GregaleSandbox {
  return new GregaleSandbox({ ...opts, sandboxOptions: { apiKey: 'key-1', apiBase: API, fetch: fake.fetch, ...opts.sandboxOptions } });
}

