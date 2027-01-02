// sandbox.files: the session's files, anywhere in the sandbox. A relative path
// is relative to /workspace. Outside it the call has the permissions of opts.user:
// the session's user, or root. A session started before the files API
// reached outside /workspace (ADR-20270101094500) is served by commands there,
// without list and getInfo and up to OUTSIDE_MAX_BYTES a file.

import { posix } from 'node:path';
import { problemCode } from './api.js';
import { type Connection } from './connection.js';
import { InvalidArgumentError, NotFoundError, SandboxError, UnsupportedError } from './errors.js';

export const WORKSPACE = '/workspace';

/** The largest file outside /workspace that a session from before ADR-20270101094500 reads or writes. */
export const OUTSIDE_MAX_BYTES = 256 << 10;

export enum FileType {
  FILE = 'file',
  DIR = 'dir',
  SYMLINK = 'symlink',
}

export type WriteInfo = { name: string; type?: FileType; path: string };

export type EntryInfo = WriteInfo & {
  size: number;
  mode: number;
  permissions: string;
  owner: string;
  group: string;
  modifiedTime?: Date;
  symlinkTarget?: string;
};

export type FilesystemRequestOpts = { requestTimeoutMs?: number; signal?: AbortSignal; user?: string };
export type FilesystemListOpts = FilesystemRequestOpts & { depth?: number };
export type WriteData = string | ArrayBuffer | Uint8Array | Blob | ReadableStream<Uint8Array>;
export type WriteEntry = { path: string; data: WriteData };

type FileInfo = { path: string; type: string; size: number; mode: number; mtime_unix_ms: number; link_target?: string; owner?: string; group?: string };

/** A change files.watchDir reports, as E2B names them. */
export enum FilesystemEventType {
  CHMOD = 'chmod',
  CREATE = 'create',
  REMOVE = 'remove',
  RENAME = 'rename',
  WRITE = 'write',
}

/** One change; name is relative to the watched directory. */
export type FilesystemEvent = { name: string; type: FilesystemEventType };

export type WatchOpts = {
  recursive?: boolean;
  timeoutMs?: number;
  signal?: AbortSignal;
  user?: string;
  onExit?: (err?: Error) => void | Promise<void>;
};

/** A running watch. */
export type WatchHandle = { stop(): Promise<void> };

type SSEEvent = { event: string; data: unknown };

/** The server-sent events in a response body. */
export async function* sseEvents(body: AsyncIterable<Uint8Array>): AsyncGenerator<SSEEvent> {
  const decoder = new TextDecoder();
  let buffer = '';
  for await (const chunk of body) {
    buffer += decoder.decode(chunk, { stream: true });
    let end: number;
    while ((end = buffer.indexOf('\n\n')) >= 0) {
      const frame = buffer.slice(0, end);
      buffer = buffer.slice(end + 2);
      const event = /^event: (.*)$/m.exec(frame)?.[1];
      const data = /^data: (.*)$/m.exec(frame)?.[1];
      if (event && data !== undefined) yield { event, data: JSON.parse(data) };
    }
  }
}

function watchError(e: SSEEvent): string {
  return (e.data as { detail?: string } | undefined)?.detail ?? `the watch failed (${e.event})`;
}

/** The workspace-relative form of p, or undefined when p is outside it. */
export function workspaceRelative(p: string): string | undefined {
  let rel = p;
  if (p.startsWith('/')) {
    if (p === WORKSPACE) return '.';
    if (!p.startsWith(`${WORKSPACE}/`)) return undefined;
    rel = p.slice(WORKSPACE.length + 1);
  }
  const parts: string[] = [];
  for (const part of rel.split('/')) {
    if (part === '' || part === '.') continue;
    if (part === '..') {
      if (parts.length === 0) return undefined;
      parts.pop();
    } else parts.push(part);
  }
  return parts.length === 0 ? '.' : parts.join('/');
}

const quote = (s: string) => `'${s.replaceAll("'", `'\\''`)}'`;

function permissions(mode: number, type: string): string {
  const bits = 'rwxrwxrwx';
  let out = type === 'dir' ? 'd' : type === 'symlink' ? 'l' : '-';
  for (let i = 0; i < 9; i++) out += mode & (1 << (8 - i)) ? bits[i] : '-';
  return out;
}

/** The session's user is "app" in the guest, and "user" here as in E2B. */
const ownerName = (name: string | undefined) => (name === undefined || name === 'app' ? 'user' : name);

/** Whether a refusal means the session cannot reach files outside /workspace. */
function insideOnly(err: unknown): boolean {
  const code = problemCode(err);
  return code === 'sandbox_path_outside_workspace' || (code === 'sandbox_unsupported' && String(err).includes('files outside /workspace'));
}

/** Where a files call acts: its path for the API, and its user outside /workspace. */
type Target = { path: string; outside: boolean; runAs?: 'root' };

async function bytesOf(data: WriteData): Promise<Uint8Array> {
  if (typeof data === 'string') return new TextEncoder().encode(data);
  if (data instanceof Uint8Array) return data;
  if (data instanceof ArrayBuffer) return new Uint8Array(data);
  if (typeof Blob !== 'undefined' && data instanceof Blob) return new Uint8Array(await data.arrayBuffer());
  return new Uint8Array(await new Response(data as ReadableStream<Uint8Array>).arrayBuffer());
}

export class Filesystem {
  readonly #conn: Connection;
  /** Set once the session has refused a path outside /workspace. */
  #insideOnly = false;

  constructor(conn: Connection) {
    this.#conn = conn;
  }

  #entry(info: FileInfo): EntryInfo {
    const path = info.path === '.' ? WORKSPACE : posix.resolve(WORKSPACE, info.path);
    const type = info.type === 'dir' ? FileType.DIR : info.type === 'symlink' ? FileType.SYMLINK : FileType.FILE;
    return {
      name: posix.basename(path) || '/',
      path,
      type,
      size: info.size,
      mode: info.mode,
      permissions: permissions(info.mode, info.type),
      owner: ownerName(info.owner),
      group: ownerName(info.group),
      modifiedTime: new Date(info.mtime_unix_ms),
      ...(info.link_target ? { symlinkTarget: info.link_target } : {}),
    };
  }

  #target(path: string, opts: FilesystemRequestOpts, call: string): Target {
    const rel = workspaceRelative(path);
    if (rel !== undefined) return { path: rel, outside: false };
    if (opts.user !== undefined && opts.user !== 'root' && opts.user !== 'user') {
      throw new UnsupportedError(`${call} as "${opts.user}"`, 'Gregale sandboxes act as "user" or "root"');
    }
    return { path: posix.resolve(WORKSPACE, path), outside: true, ...(opts.user === 'root' ? { runAs: 'root' as const } : {}) };
  }

  /** Calls the files API, or the command that stands in for it in a session that cannot reach outside /workspace. */
  async #reach<T>(outside: boolean, api: () => Promise<T>, command: () => Promise<T>): Promise<T> {
    if (!outside) return api();
    if (this.#insideOnly) return command();
    try {
      return await api();
    } catch (err) {
      if (!insideOnly(err)) throw err;
      this.#insideOnly = true;
      return command();
    }
  }

  /** Runs a shell command for a path outside /workspace and answers its stdout. */
  async #shell(script: string, t: Target, opts: FilesystemRequestOpts, call: string): Promise<string> {
    const res = await this.#conn.json<{ stdout: string; stderr: string; exit_code: number }>('POST', '/exec', {
      json: { cmd: ['/bin/sh', '-c', script], run_as: t.runAs },
      signal: opts.signal,
    });
    if (res.exit_code === 2) throw new NotFoundError(`${call}: ${res.stderr.trim() || 'no such file or directory'}`);
    if (res.exit_code !== 0) throw new SandboxError(`${call}: ${res.stderr.trim()}`);
    return res.stdout;
  }

  /** Reads a file as text (the default), bytes, a Blob or a stream. */
  read(path: string, opts?: FilesystemRequestOpts & { format?: 'text' }): Promise<string>;
  read(path: string, opts: FilesystemRequestOpts & { format: 'bytes' }): Promise<Uint8Array>;
  read(path: string, opts: FilesystemRequestOpts & { format: 'blob' }): Promise<Blob>;
  read(path: string, opts: FilesystemRequestOpts & { format: 'stream' }): Promise<ReadableStream<Uint8Array>>;
  async read(
    path: string,
    opts: FilesystemRequestOpts & { format?: 'text' | 'bytes' | 'blob' | 'stream' } = {},
  ): Promise<string | Uint8Array | Blob | ReadableStream<Uint8Array>> {
    const call = `files.read(${path})`;
    const t = this.#target(path, opts, call);
    const res = await this.#reach(
      t.outside,
      () => this.#conn.call('GET', '/files', { query: { path: t.path, run_as: t.runAs }, accept: 'application/octet-stream', signal: opts.signal }),
      async () => {
        const b64 = await this.#shell(
          `[ -e ${quote(t.path)} ] || { echo "no such file: ${t.path.replaceAll('"', '')}" >&2; exit 2; }; ` +
            `[ "$(wc -c < ${quote(t.path)})" -le ${OUTSIDE_MAX_BYTES} ] || { echo "larger than ${OUTSIDE_MAX_BYTES} bytes outside ${WORKSPACE}" >&2; exit 1; }; ` +
            `base64 < ${quote(t.path)}`,
          t,
          opts,
          call,
        );
        return new Response(Buffer.from(b64.replace(/\s+/g, ''), 'base64'));
      },
    );
    switch (opts.format ?? 'text') {
      case 'bytes':
        return new Uint8Array(await res.arrayBuffer());
      case 'blob':
        return await res.blob();
      case 'stream':
        return res.body ?? new Response(new Uint8Array()).body!;
      default:
        return await res.text();
    }
  }

  /** Writes one file, or several; parent directories are created. */
  write(path: string, data: WriteData, opts?: FilesystemRequestOpts): Promise<WriteInfo>;
  write(files: WriteEntry[], opts?: FilesystemRequestOpts): Promise<WriteInfo[]>;
  async write(pathOrFiles: string | WriteEntry[], dataOrOpts?: WriteData | FilesystemRequestOpts, maybeOpts?: FilesystemRequestOpts) {
    if (Array.isArray(pathOrFiles)) {
      const opts = (dataOrOpts ?? {}) as FilesystemRequestOpts;
      const out: WriteInfo[] = [];
      for (const f of pathOrFiles) out.push(await this.#writeOne(f.path, f.data, opts));
      return out;
    }
    return await this.#writeOne(pathOrFiles, dataOrOpts as WriteData, maybeOpts ?? {});
  }

  async writeFiles(files: WriteEntry[], opts: FilesystemRequestOpts = {}): Promise<WriteInfo[]> {
    return await this.write(files, opts);
  }

  async #writeOne(path: string, data: WriteData, opts: FilesystemRequestOpts): Promise<WriteInfo> {
    const bytes = await bytesOf(data);
    const call = `files.write(${path})`;
    const t = this.#target(path, opts, call);
    if (t.path === '.') throw new InvalidArgumentError(`${path} is a directory`);
    await this.#reach<unknown>(
      t.outside,
      () => this.#conn.call('PUT', '/files', { query: { path: t.path, parents: true, run_as: t.runAs }, body: bytes, signal: opts.signal }),
      () => {
        if (bytes.length > OUTSIDE_MAX_BYTES) {
          throw new UnsupportedError(`${call} of ${bytes.length} bytes`, `this session writes files over ${OUTSIDE_MAX_BYTES} bytes inside ${WORKSPACE} only; start a new one`);
        }
        return this.#shell(
          `mkdir -p ${quote(posix.dirname(t.path))} && printf %s ${quote(Buffer.from(bytes).toString('base64'))} | base64 -d > ${quote(t.path)}`,
          t,
          opts,
          call,
        );
      },
    );
    const abs = posix.resolve(WORKSPACE, t.path);
    return { name: posix.basename(abs), path: abs, type: FileType.FILE };
  }

  async list(path: string, opts: FilesystemListOpts = {}): Promise<EntryInfo[]> {
    const t = this.#target(path, opts, `files.list(${path})`);
    const res = await this.#conn.json<{ entries: FileInfo[] }>('GET', '/files:list', { query: { path: t.path, depth: opts.depth ?? 1, run_as: t.runAs }, signal: opts.signal });
    return res.entries.filter((e) => e.path !== t.path).map((e) => this.#entry(e));
  }

  async exists(path: string, opts: FilesystemRequestOpts = {}): Promise<boolean> {
    const call = `files.exists(${path})`;
    const t = this.#target(path, opts, call);
    return this.#reach(
      t.outside,
      async () => {
        try {
          await this.getInfo(path, opts);
          return true;
        } catch (err) {
          // As a shell's test: what the user may not see is not there.
          if (err instanceof NotFoundError || ['sandbox_permission_denied', 'sandbox_not_a_directory'].includes(problemCode(err) ?? '')) return false;
          throw err;
        }
      },
      async () => (await this.#shell(`[ -e ${quote(t.path)} ] && echo yes || true`, t, opts, call)).trim() === 'yes',
    );
  }

  async getInfo(path: string, opts: FilesystemRequestOpts = {}): Promise<EntryInfo> {
    const t = this.#target(path, opts, `files.getInfo(${path})`);
    return this.#entry(await this.#conn.json<FileInfo>('GET', '/files:stat', { query: { path: t.path, run_as: t.runAs }, signal: opts.signal }));
  }

  /** Creates a directory and its parents; false when it already existed. */
  async makeDir(path: string, opts: FilesystemRequestOpts = {}): Promise<boolean> {
    const existed = await this.exists(path, opts);
    const call = `files.makeDir(${path})`;
    const t = this.#target(path, opts, call);
    await this.#reach<unknown>(
      t.outside,
      () => this.#conn.call('POST', '/files:mkdir', { json: { path: t.path, parents: true, run_as: t.runAs }, signal: opts.signal }),
      () => this.#shell(`mkdir -p ${quote(t.path)}`, t, opts, call),
    );
    // Asked for an existing path too: one that is a file is refused.
    return !existed;
  }

  /** Moves a file or directory; one that changes filesystem is copied, as mv does. */
  async rename(oldPath: string, newPath: string, opts: FilesystemRequestOpts = {}): Promise<EntryInfo> {
    const call = `files.rename(${oldPath}, ${newPath})`;
    const from = this.#target(oldPath, opts, call);
    const to = this.#target(newPath, opts, call);
    const t: Target = { path: '', outside: from.outside || to.outside, runAs: from.runAs ?? to.runAs };
    await this.#reach<unknown>(
      t.outside,
      async () => {
        try {
          await this.#conn.call('POST', '/files:rename', { json: { from: from.path, to: to.path, run_as: t.runAs }, signal: opts.signal });
        } catch (err) {
          if (!t.outside || problemCode(err) !== 'sandbox_unsupported' || !String(err).includes('different filesystems')) throw err;
          // As mv: a copy, then the removal.
          await this.#shell(`mv -T -- ${quote(posix.resolve(WORKSPACE, from.path))} ${quote(posix.resolve(WORKSPACE, to.path))}`, t, opts, call);
        }
      },
      async () => {
        throw new UnsupportedError(call, `this session renames inside ${WORKSPACE} only; start a new one, or use a command`);
      },
    );
    return await this.getInfo(newPath, opts);
  }

  async remove(path: string, opts: FilesystemRequestOpts = {}): Promise<void> {
    const call = `files.remove(${path})`;
    const t = this.#target(path, opts, call);
    try {
      await this.#reach<unknown>(
        t.outside,
        () => this.#conn.call('POST', '/files:remove', { json: { path: t.path, recursive: true, run_as: t.runAs }, signal: opts.signal }),
        () => this.#shell(`rm -rf -- ${quote(t.path)}`, t, opts, call),
      );
    } catch (err) {
      if (!(err instanceof NotFoundError)) throw err;
    }
  }

  /**
   * Watches a directory inside /workspace. It resolves once the watch is in
   * place, so a change made after it is seen; onEvent gets each change, and
   * onExit is called once when the watch ends, with the error if it failed.
   * timeoutMs defaults to 60 s; 0 watches as long as the plan lets one
   * command run.
   */
  async watchDir(path: string, onEvent: (event: FilesystemEvent) => void | Promise<void>, opts: WatchOpts = {}): Promise<WatchHandle> {
    const rel = workspaceRelative(path);
    if (rel === undefined) throw new UnsupportedError(`files.watchDir(${path})`, `a watch works inside ${WORKSPACE}`);
    const abort = new AbortController();
    opts.signal?.addEventListener('abort', () => abort.abort(opts.signal?.reason), { once: true });
    const query: Record<string, string | number> = { path: rel, recursive: String(opts.recursive ?? false) };
    if (opts.timeoutMs !== undefined) query.timeout_ms = opts.timeoutMs;
    const res = await this.#conn.call('GET', '/files:watch', { query, signal: abort.signal, accept: 'text/event-stream' });
    const events = sseEvents(res.body as unknown as AsyncIterable<Uint8Array>);
    const first = await events.next();
    if (first.done || first.value.event !== 'ready') {
      abort.abort();
      throw new SandboxError(first.done ? 'the watch ended before it was ready' : watchError(first.value));
    }
    const done = (async () => {
      let failure: Error | undefined;
      try {
        for await (const { event, data } of events) {
          if (event === 'change') {
            const change = data as { name: string; type: FilesystemEventType };
            await onEvent({ name: change.name, type: change.type });
          } else if (event === 'error') {
            failure = new SandboxError(watchError({ event, data }));
          } else if (event === 'end') {
            break;
          }
        }
      } catch (err) {
        if (!abort.signal.aborted) failure = err instanceof Error ? err : new SandboxError(String(err));
      }
      await opts.onExit?.(failure);
    })();
    return {
      stop: async () => {
        abort.abort();
        await done;
      },
    };
  }
}
