// A fake Gregale API whose background commands are real processes on this
// machine: output is kept and read by offset, stdin is written, and a kill
// ends the process group, as in a session.

import { spawn, type ChildProcess } from 'node:child_process';
import { Sandbox } from '@gregale/sandbox-e2b';

const API = 'https://api.gregale.test';
const ID = '6c1f0a3e-8a52-4a6f-9d0e-2b7c5e4d1a90';

type Exec = { cmd: string[]; workdir?: string; env?: Record<string, string>; timeout_ms?: number; background?: boolean; run_as?: string };
type Command = { child: ChildProcess; stdout: Buffer; stderr: Buffer; exit?: number; signal?: number };

export class FakeGregale {
  execs: Exec[] = [];
  /** The size of each stdin write. */
  writes: number[] = [];
  /** The most bytes one read answers, to cut lines and characters. */
  readMax = Infinity;
  /** A stream whose reads each miss their first byte. */
  lose?: 'stdout' | 'stderr';
  /** This many polls fail with this status. */
  failPolls = { count: 0, status: 502 };
  timedOut = false;
  failInput = false;
  readonly commands = new Map<string, Command>();

  sandbox(): Promise<Sandbox> {
    return Sandbox.create('codex', { apiKey: 'key-1', apiUrl: API, fetch: this.fetch } as never);
  }

  fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const method = init.method ?? 'GET';
    const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    const sub = url.pathname.slice(`/v1/sandboxes/${ID}`.length);
    const body = typeof init.body === 'string' ? JSON.parse(init.body) : {};
    if (sub.startsWith('/exec')) return this.#exec(method, sub, body, url.searchParams, json);
    return json(200, {
      id: ID, state: 'ready', preset: 'codex', ram_mb: 1024, network: { mode: 'registries' }, idle_timeout_s: 300, labels: {},
      expires_at: '2099-01-01T00:00:00Z', created_at: '2026-01-01T00:00:00Z', token: 'sbx-1', token_expires_at: '2099-01-01T00:00:00Z',
    });
  };

  #exec(method: string, sub: string, body: Record<string, unknown>, query: URLSearchParams, json: (status: number, body: unknown) => Response): Response {
    if (method === 'POST' && sub === '/exec') return json(202, { handle: this.#spawn(body as unknown as Exec) });
    const [, , handle, input] = sub.split('/');
    const c = this.commands.get(handle ?? '');
    if (!c) return json(404, { code: 'sandbox_entry_not_found', status: 404 });
    if (input === 'input') {
      if (this.failInput) return json(409, { code: 'sandbox_input_stalled', status: 409, title: 'Input stalled', detail: 'the command is not reading' });
      if (body.eof) c.child.stdin!.end();
      else {
        const data = Buffer.from(String(body.data), 'base64');
        this.writes.push(data.length);
        c.child.stdin!.write(data);
      }
      return json(200, { handle, argv: [], running: true });
    }
    if (method === 'DELETE') {
      process.kill(-c.child.pid!, 'SIGKILL');
      return json(200, {});
    }
    if (this.failPolls.count > 0) {
      this.failPolls.count--;
      return json(this.failPolls.status, { code: 'x', detail: 'poll failed' });
    }
    const from = { out: Number(query.get('stdout_offset')), err: Number(query.get('stderr_offset')) };
    const stdout = c.stdout.subarray(from.out, from.out + this.readMax);
    const stderr = c.stderr.subarray(from.err, from.err + this.readMax);
    const ended = c.exit !== undefined;
    return json(200, {
      handle, argv: [], running: !ended, exit_code: c.exit, signal: c.signal,
      stdout: stdout.subarray(this.lose === 'stdout' ? 1 : 0).toString('base64'), stderr: stderr.subarray(this.lose === 'stderr' ? 1 : 0).toString('base64'),
      stdout_offset: from.out + stdout.length, stderr_offset: from.err + stderr.length,
      ...(this.lose ? { skipped_output: true } : {}), timed_out: this.timedOut,
    });
  }

  #spawn(req: Exec): string {
    this.execs.push(req);
    const child = spawn('/bin/sh', ['-c', req.cmd.at(-1)!], { env: { ...process.env, ...req.env }, detached: true });
    const c: Command = { child, stdout: Buffer.alloc(0), stderr: Buffer.alloc(0) };
    child.stdout.on('data', (d: Buffer) => (c.stdout = Buffer.concat([c.stdout, d])));
    child.stderr.on('data', (d: Buffer) => (c.stderr = Buffer.concat([c.stderr, d])));
    child.stdin.on('error', () => undefined);
    child.on('close', (code, signal) => {
      c.signal = signal === 'SIGKILL' ? 9 : undefined;
      c.exit = code ?? 137;
    });
    const handle = `c${this.commands.size + 1}`;
    this.commands.set(handle, c);
    return handle;
  }
}
