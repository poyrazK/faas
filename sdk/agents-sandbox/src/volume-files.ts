// A named volume's files without a session (ADR-20261228053000): listed, read
// and compared in its stored versions, and written, deleted and moved while no
// session writes the volume.

import type { SandboxApi } from './api.js';

/** A file or directory of a volume's stored version. */
export type GregaleVolumeFile = {
  name: string;
  type: 'file' | 'dir' | 'symlink' | 'other';
  /** Permission bits in octal, such as 0644. */
  mode: string;
  sizeBytes: number;
  modifiedAt: string;
  /** Where a symlink points. */
  target?: string;
};

/** One path two versions hold differently. An added or removed directory stands for all that is in it. */
export type GregaleVolumeChange = {
  path: string;
  change: 'added' | 'removed' | 'modified';
  from?: GregaleVolumeFile;
  to?: GregaleVolumeFile;
};

/** What changed from one stored version to another. */
export type GregaleVolumeDiff = {
  from: string;
  to: string;
  path: string;
  changes: GregaleVolumeChange[];
  /** There may be more changes: compare one directory with path. */
  truncated: boolean;
};

/** A change to a volume's files. */
export type GregaleVolumeEdit = {
  id: string;
  operation: 'upload' | 'delete' | 'move' | 'mkdir';
  path: string;
  toPath?: string;
  state: 'pending' | 'applied' | 'failed';
  /** The version that has the change, once applied. */
  version?: string;
  error?: string;
};

/** wait: false resolves before the volume has the change. timeoutMs bounds the wait (5 minutes). */
export type VolumeWaitOptions = { wait?: boolean; timeoutMs?: number };

type FileView = { name: string; type: GregaleVolumeFile['type']; mode: string; size_bytes: number; modified_at: string; target?: string };
type EditView = Omit<GregaleVolumeEdit, 'toPath'> & { to_path?: string };
type DiffView = {
  from: string;
  to: string;
  path: string;
  items: { path: string; change: GregaleVolumeChange['change']; from?: FileView; to?: FileView }[];
  truncated?: boolean;
};

function file(v: FileView): GregaleVolumeFile {
  return { name: v.name, type: v.type, mode: v.mode, sizeBytes: v.size_bytes, modifiedAt: v.modified_at, ...(v.target ? { target: v.target } : {}) };
}

function edit(v: EditView): GregaleVolumeEdit {
  return {
    id: v.id,
    operation: v.operation,
    path: v.path,
    ...(v.to_path ? { toPath: v.to_path } : {}),
    state: v.state,
    ...(v.version ? { version: v.version } : {}),
    ...(v.error ? { error: v.error } : {}),
  };
}

/** A named volume's files; get it from client.volumeFiles(nameOrId). */
export class VolumeFiles {
  readonly #api: SandboxApi;
  readonly #name: string;
  readonly #path: string;

  constructor(api: SandboxApi, nameOrId: string) {
    this.#api = api;
    this.#name = nameOrId;
    this.#path = `/v1/sandbox-volumes/${encodeURIComponent(nameOrId)}`;
  }

  /** One directory of a stored version, the newest unless named. */
  async list(path = '/', options: { version?: string } = {}): Promise<GregaleVolumeFile[]> {
    const out: GregaleVolumeFile[] = [];
    let version = options.version;
    let cursor: string | undefined;
    do {
      const page: { version?: string; items: FileView[]; next_cursor?: string } = await this.#api.control('GET', `${this.#path}/files:list`, { query: { path, version, cursor } });
      out.push(...page.items.map(file));
      // Later pages come from the version the first one did.
      version = page.version;
      cursor = page.next_cursor;
    } while (cursor);
    return out;
  }

  /** A file of a stored version, the newest unless named. */
  async read(path: string, options: { version?: string } = {}): Promise<Uint8Array> {
    return await this.#api.controlBytes('GET', `${this.#path}/files`, { query: { path, version: options.version } });
  }

  /** What changed from one stored version to another, or to the newest. */
  async diff(from: string, options: { to?: string; path?: string } = {}): Promise<GregaleVolumeDiff> {
    const d = await this.#api.control<DiffView>('GET', `${this.#path}/files:diff`, { query: { from, to: options.to, path: options.path } });
    return {
      from: d.from,
      to: d.to,
      path: d.path,
      changes: d.items.map((c) => ({ path: c.path, change: c.change, ...(c.from ? { from: file(c.from) } : {}), ...(c.to ? { to: file(c.to) } : {}) })),
      truncated: d.truncated === true,
    };
  }

  /** Writes a file of up to 64 MiB; missing directories are made. */
  async write(path: string, data: string | Uint8Array, options: VolumeWaitOptions & { mode?: number } = {}): Promise<GregaleVolumeEdit> {
    const body = typeof data === 'string' ? new TextEncoder().encode(data) : data;
    return await this.#change(options, 'PUT', 'files', { query: { path, mode: options.mode?.toString(8) }, body });
  }

  /** Deletes a file, symlink or directory; a directory that holds something needs recursive. */
  async delete(path: string, options: VolumeWaitOptions & { recursive?: boolean } = {}): Promise<GregaleVolumeEdit> {
    return await this.#change(options, 'DELETE', 'files', { query: { path, recursive: options.recursive || undefined } });
  }

  /** Moves a file, or renames a directory within its parent. Nothing may be at to. */
  async move(from: string, to: string, options: VolumeWaitOptions = {}): Promise<GregaleVolumeEdit> {
    return await this.#change(options, 'POST', 'files:move', { json: { from, to } });
  }

  /** Makes a directory and its missing parents. */
  async mkdir(path: string, options: VolumeWaitOptions = {}): Promise<GregaleVolumeEdit> {
    return await this.#change(options, 'POST', 'files:mkdir', { json: { path } });
  }

  async #change(options: VolumeWaitOptions, method: string, route: string, args: Parameters<SandboxApi['control']>[2]): Promise<GregaleVolumeEdit> {
    let e = edit(await this.#api.control<EditView>(method, `${this.#path}/${route}`, args));
    if (options.wait === false) return e;
    const timeout = options.timeoutMs ?? 300_000;
    const deadline = Date.now() + timeout;
    for (let delay = 250; e.state === 'pending'; delay = Math.min(delay * 2, 2_000)) {
      if (Date.now() >= deadline) throw new Error(`volume ${this.#name} did not take the change to ${e.path} within ${timeout} ms`);
      await new Promise((resolve) => setTimeout(resolve, delay));
      e = edit(await this.#api.control<EditView>('GET', `${this.#path}/uploads/${encodeURIComponent(e.id)}`));
    }
    if (e.state === 'failed') throw new Error(`volume ${this.#name}: ${e.path}: ${e.error ?? 'the change failed'}`);
    return e;
  }
}
