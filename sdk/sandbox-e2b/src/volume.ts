// Gregale only: named sandbox volumes and checkpoint management
// (ADR-20261209094558). A named volume is storage sessions share: one
// writer at a time, any number of readers of a stored version, kept until
// deleted. Attach one with Sandbox.create({ volumes: [...] }).
//
// Both are behind per-account flags and apid switches: while they are off
// for an account, calls throw UnsupportedError (or NotFoundError for a
// route the account cannot see).

import { Api, ApiError, toSandboxError, type RequestArgs } from './api.js';
import { SandboxError, TimeoutError } from './errors.js';
import type { ConnectionOpts } from './sandbox.js';

/** A stored version of a named volume. */
export type VolumeVersionInfo = {
  id: string;
  state: string;
  reason?: string;
  sandbox_id?: string;
  size_bytes: number;
  created_at: string;
  stored_at?: string;
};

/** A named volume as GET /v1/sandbox-volumes/{name} answers it. */
export type VolumeInfo = {
  id: string;
  name: string;
  size_gb: number;
  /** The session holding the writer lease, if any. */
  writer_sandbox_id?: string;
  /** Set while a requested version is being taken. */
  version_requested_at?: string;
  /** Set while the volume is still being copied from another's version. */
  copy_from_version?: string;
  /** File changes not yet in a version; no session writes the volume until they are. */
  pending_uploads?: number;
  latest_version?: VolumeVersionInfo;
  stored_bytes: number;
  labels?: Record<string, string>;
  created_at: string;
};

/** A file or directory of a volume's stored version. */
export type VolumeFileInfo = {
  name: string;
  type: 'file' | 'dir' | 'symlink' | 'other';
  /** Permission bits in octal, such as 0644. */
  mode: string;
  size_bytes: number;
  modified_at: string;
  target?: string;
};

/** A change to a volume's files: an upload, delete, move or mkdir. */
export type VolumeFileChange = {
  id: string;
  volume_id: string;
  operation: 'upload' | 'delete' | 'move' | 'mkdir';
  path: string;
  to_path?: string;
  recursive?: boolean;
  size_bytes: number;
  sha256?: string;
  state: 'pending' | 'applied' | 'failed';
  /** The version that has the change, once applied. */
  version?: string;
  error?: string;
  created_at: string;
};

/** What changed from one stored version of a volume to another. */
export type VolumeDiff = {
  from: string;
  to: string;
  path: string;
  /** An added or removed directory stands for all that is in it. */
  items: { path: string; change: 'added' | 'removed' | 'modified'; from?: VolumeFileInfo; to?: VolumeFileInfo }[];
  /** There may be more changes: compare one directory with path. */
  truncated?: boolean;
};

/** wait: false resolves before the volume has the change. waitMs bounds the wait (5 minutes). */
export type VolumeChangeOpts = ConnectionOpts & { wait?: boolean; waitMs?: number };

export type VolumeCreateOpts = ConnectionOpts & {
  /** Size in GB within the plan's SandboxNamedVolumeMaxGB. */
  sizeGb?: number;
  metadata?: Record<string, string>;
  /** Copy a stored version of another volume. */
  fromVersion?: string;
};

const path = (name: string) => `/v1/sandbox-volumes/${encodeURIComponent(name)}`;

export async function controlCall<T>(opts: ConnectionOpts, what: string, method: string, p: string, json?: unknown, args: RequestArgs = {}): Promise<T> {
  try {
    return await new Api(opts).control<T>(method, p, { json, signal: opts.signal, timeoutMs: opts.requestTimeoutMs, ...args });
  } catch (err) {
    throw toSandboxError(err, what);
  }
}

/** Reads until done answers true, a little less often each time. */
async function poll<T>(opts: VolumeChangeOpts, what: string, first: T, done: (v: T) => boolean, read: () => Promise<T>): Promise<T> {
  let v = first;
  if (opts.wait === false) return v;
  const deadline = Date.now() + (opts.waitMs ?? 300_000);
  for (let delay = 250; !done(v); delay = Math.min(delay * 2, 2_000)) {
    if (Date.now() >= deadline) throw new TimeoutError(`${what} has not taken the change yet; read it again later`);
    await new Promise((resolve) => setTimeout(resolve, delay));
    opts.signal?.throwIfAborted();
    v = await read();
  }
  return v;
}

/** Named sandbox volumes. Every method takes the volume's name or ID. */
export class Volume {
  static async create(name: string, opts: VolumeCreateOpts = {}): Promise<VolumeInfo> {
    return await controlCall<VolumeInfo>(opts, `volume ${name}`, 'POST', '/v1/sandbox-volumes', {
      name,
      size_gb: opts.sizeGb,
      labels: opts.metadata,
      from_version: opts.fromVersion || undefined,
    });
  }

  static async get(name: string, opts: ConnectionOpts = {}): Promise<VolumeInfo> {
    return await controlCall<VolumeInfo>(opts, `volume ${name}`, 'GET', path(name));
  }

  static async list(opts: ConnectionOpts = {}): Promise<VolumeInfo[]> {
    return (await controlCall<{ items: VolumeInfo[] }>(opts, 'volumes', 'GET', '/v1/sandbox-volumes')).items;
  }

  /** The volume's stored versions, newest first. */
  static async listVersions(name: string, opts: ConnectionOpts = {}): Promise<VolumeVersionInfo[]> {
    return (await controlCall<{ items: VolumeVersionInfo[] }>(opts, `volume ${name}`, 'GET', `${path(name)}/versions`)).items;
  }

  /**
   * Has the writer session store a version now, so readers can start on it.
   * While version_requested_at is set the version is being taken.
   */
  static async publish(name: string, opts: ConnectionOpts = {}): Promise<VolumeInfo> {
    return await controlCall<VolumeInfo>(opts, `volume ${name}`, 'POST', `${path(name)}/versions`, {});
  }

  /** Grows the volume to sizeGb; it never shrinks. */
  static async grow(name: string, sizeGb: number, opts: ConnectionOpts = {}): Promise<VolumeInfo> {
    return await controlCall<VolumeInfo>(opts, `volume ${name}`, 'PATCH', path(name), { size_gb: sizeGb });
  }

  /**
   * Makes a volume no session writes one of its stored versions again, and
   * waits until it is. The state before stays a stored version for a day, so
   * rolling back to that undoes it.
   */
  static async rollback(name: string, version: string, opts: VolumeChangeOpts = {}): Promise<VolumeInfo> {
    const first = await controlCall<VolumeInfo>(opts, `volume ${name}`, 'POST', `${path(name)}/rollback`, { version });
    if (!first.copy_from_version || opts.wait === false) return first;
    const v = await poll(opts, `volume ${name}`, first, (x) => !x.copy_from_version, () => Volume.get(name, opts));
    if (v.latest_version?.id === first.latest_version?.id) {
      throw new SandboxError(`volume ${name}: version ${version} could not be read; the volume is unchanged`);
    }
    return v;
  }

  /** What changed from one stored version to another, or to the newest; at and beneath opts.path. */
  static async diff(name: string, from: string, opts: ConnectionOpts & { to?: string; path?: string } = {}): Promise<VolumeDiff> {
    return await controlCall<VolumeDiff>(opts, `volume ${name}`, 'GET', `${path(name)}/files:diff`, undefined, { query: { from, to: opts.to, path: opts.path } });
  }

  /** One directory of a stored version, the newest unless named, without a session. */
  static async listFiles(name: string, dir = '/', opts: ConnectionOpts & { version?: string } = {}): Promise<VolumeFileInfo[]> {
    const out: VolumeFileInfo[] = [];
    let version = opts.version;
    let cursor: string | undefined;
    do {
      const page: { version?: string; items: VolumeFileInfo[]; next_cursor?: string } = await controlCall(opts, `volume ${name}`, 'GET', `${path(name)}/files:list`, undefined, {
        query: { path: dir, version, cursor },
      });
      out.push(...page.items);
      // Later pages come from the version the first one did.
      version = page.version;
      cursor = page.next_cursor;
    } while (cursor);
    return out;
  }

  /** A file of a stored version, the newest unless named, without a session. */
  static async readFile(name: string, file: string, opts: ConnectionOpts & { version?: string } = {}): Promise<Uint8Array> {
    try {
      return await new Api(opts).controlBytes('GET', `${path(name)}/files`, {
        query: { path: file, version: opts.version },
        signal: opts.signal,
        timeoutMs: opts.requestTimeoutMs,
      });
    } catch (err) {
      throw toSandboxError(err, `volume ${name}: ${file}`);
    }
  }

  /**
   * Writes a file of up to 64 MiB into a volume no session writes, and waits
   * until the volume has it. Missing directories are made.
   */
  static async writeFile(name: string, file: string, data: string | Uint8Array, opts: VolumeChangeOpts & { mode?: number } = {}): Promise<VolumeFileChange> {
    return await change(name, opts, 'PUT', 'files', {
      query: { path: file, mode: opts.mode?.toString(8) },
      body: typeof data === 'string' ? new TextEncoder().encode(data) : data,
    });
  }

  /** Deletes a file, symlink or directory; a directory that holds something needs recursive. */
  static async deleteFile(name: string, file: string, opts: VolumeChangeOpts & { recursive?: boolean } = {}): Promise<VolumeFileChange> {
    return await change(name, opts, 'DELETE', 'files', { query: { path: file, recursive: opts.recursive || undefined } });
  }

  /** Moves a file, or renames a directory within its parent. Nothing may be at to. */
  static async moveFile(name: string, from: string, to: string, opts: VolumeChangeOpts = {}): Promise<VolumeFileChange> {
    return await change(name, opts, 'POST', 'files:move', { json: { from, to } });
  }

  /** Makes a directory and its missing parents. */
  static async makeDir(name: string, dir: string, opts: VolumeChangeOpts = {}): Promise<VolumeFileChange> {
    return await change(name, opts, 'POST', 'files:mkdir', { json: { path: dir } });
  }

  /** Deletes the volume and every stored version; false when there is none. */
  static async delete(name: string, opts: ConnectionOpts = {}): Promise<boolean> {
    return await deleted(opts, path(name), `volume ${name}`);
  }
}

/** Asks for a change to a volume's files and waits until it is made. */
async function change(name: string, opts: VolumeChangeOpts, method: string, route: string, args: RequestArgs): Promise<VolumeFileChange> {
  const what = `volume ${name}`;
  const first = await controlCall<VolumeFileChange>(opts, what, method, `${path(name)}/${route}`, args.json, args);
  const done = await poll(opts, what, first, (c) => c.state !== 'pending', () =>
    controlCall<VolumeFileChange>(opts, what, 'GET', `${path(name)}/uploads/${encodeURIComponent(first.id)}`),
  );
  if (done.state === 'failed') throw new SandboxError(`${what}: ${done.path}: ${done.error ?? 'the change failed'}`);
  return done;
}

/** Deletes a resource; false on 404. */
export async function deleted(opts: ConnectionOpts, p: string, what: string): Promise<boolean> {
  try {
    await new Api(opts).control<void>('DELETE', p, { signal: opts.signal, timeoutMs: opts.requestTimeoutMs });
    return true;
  } catch (err) {
    // A route hidden by the account's flag is also a 404, with another code.
    if (err instanceof ApiError && (err.code === 'sandbox_checkpoint_not_found' || err.code === 'sandbox_volume_not_found')) return false;
    throw toSandboxError(err, what);
  }
}
