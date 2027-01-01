// What a sync keeps on this machine besides its record (ADR-20261218140941
// amendments 3, 5 and 6), under the same directory and in the same shape as
// the gregale CLI, so the two can take turns: the files a sync replaced
// (undoSync), and the contents both sides last agreed on, which edits of both
// sides are merged against. The file hashes are this SDK's own file.

import { isUtf8 } from 'node:buffer';
import { createHash, randomBytes, randomUUID } from 'node:crypto';
import { type BigIntStats, promises as fsp } from 'node:fs';
import path from 'node:path';
import { CHUNK_THRESHOLD } from './chunks.js';
import {
  type Conflict,
  type Entry,
  type HashCache,
  type Index,
  type Replaced,
  type StreamOp,
  ABSENT,
  applyPull,
  compareBytes,
  fileModes,
  makeLink,
  readLink,
  userCacheDir,
  validPath,
  version,
} from './wsync.js';

const DAY_MS = 24 * 60 * 60 * 1000;
/** How long replaced files are kept, and how much of them. */
const TRASH_KEEP_MS = 7 * DAY_MS;
const TRASH_MAX_BYTES = 2 * 2 ** 30;
/** How long a directory's hashes and agreed contents outlast its last sync. */
const STATE_KEEP_MS = 14 * DAY_MS;
/** The largest file merged; larger ones travel as chunks and are rarely edited by hand. */
export const MERGE_MAX_BYTES = CHUNK_THRESHOLD - 1;
const BASES_MAX_BYTES = 256 * 2 ** 20;
/** How many new files go into one pack rather than a file each. */
const BASES_PACK_MIN = 64;
const BASES_EXT = '.bases';
const PACK_EXT = '.pack';
const INDEX_EXT = '.index';
const HASHES_EXT = '.sdk-hashes';
/** How much older than its scan a file's last change must be for its hash to be saved: a clock can tick slowly. */
const SETTLE_NS = 2_000_000_000n;

export const sha256 = (data: Uint8Array) => createHash('sha256').update(data).digest('hex');
/** The CLI's state directory. */
export const defaultStateDir = () => path.join(userCacheDir(), 'gregale', 'sync');

const at = (root: string, rel: string) => path.join(root, ...rel.split('/'));

/** Removes state entries with this extension not used for STATE_KEEP_MS. */
async function pruneState(stateDir: string, ext: string): Promise<void> {
  for (const name of await fsp.readdir(stateDir).catch(() => [] as string[])) {
    if (!name.endsWith(ext)) continue;
    const full = path.join(stateDir, name);
    const st = await fsp.stat(full).catch(() => undefined);
    if (st && Date.now() - st.mtimeMs > STATE_KEEP_MS) await fsp.rm(full, { recursive: true, force: true }).catch(() => {});
  }
}

async function writeWhole(file: string, data: string | Uint8Array): Promise<void> {
  const tmp = path.join(path.dirname(file), `.tmp-${randomUUID()}`);
  try {
    await fsp.writeFile(tmp, data, { mode: 0o600 });
    await fsp.rename(tmp, file);
  } catch (err) {
    await fsp.rm(tmp, { force: true });
    throw err;
  }
}

// ---- File hashes ---------------------------------------------------------

/**
 * One local directory's file hashes: a scan reads only the files whose size,
 * times or inode changed since the last one. They decide what a sync plans;
 * a pull hashes each file it replaces again.
 */
export class HashFile implements HashCache {
  readonly #file: string;
  readonly #saved: Map<string, [string, string]>;
  /** What this run used or added; files that are gone drop out of what is saved. */
  readonly #live = new Map<string, { key: string; hash: string; fresh: boolean }>();
  #since: bigint;
  #added = false;

  private constructor(file: string, saved: Map<string, [string, string]>) {
    this.#file = file;
    this.#saved = saved;
    this.#since = BigInt(Date.now()) * 1_000_000n;
  }

  static async open(stateDir: string, local: string): Promise<HashFile> {
    const file = path.join(stateDir, createHash('sha256').update(local).digest('hex').slice(0, 32) + HASHES_EXT);
    let saved = new Map<string, [string, string]>();
    try {
      const got = JSON.parse(await fsp.readFile(file, 'utf8')) as { version: number; files: [string, string, string][] };
      if (got.version === 1) saved = new Map(got.files.map(([p, key, hash]) => [p, [key, hash]]));
    } catch {
      // missing or damaged: an empty cache
    }
    return new HashFile(file, saved);
  }

  /** Notes that a scan starts now. */
  begin(): void {
    this.#since = BigInt(Date.now()) * 1_000_000n;
  }

  static #key(st: BigIntStats): string {
    return `${st.dev}:${st.ino}:${st.size}:${st.mtimeNs}:${st.ctimeNs}`;
  }

  get(rel: string, st: BigIntStats): string | undefined {
    const key = HashFile.#key(st);
    const live = this.#live.get(rel);
    if (live) return live.key === key ? live.hash : undefined;
    const saved = this.#saved.get(rel);
    if (saved?.[0] !== key) return undefined;
    this.#live.set(rel, { key, hash: saved[1], fresh: false });
    return saved[1];
  }

  put(rel: string, st: BigIntStats, hash: string): void {
    const changed = st.mtimeNs > st.ctimeNs ? st.mtimeNs : st.ctimeNs;
    this.#live.set(rel, { key: HashFile.#key(st), hash, fresh: changed > this.#since - SETTLE_NS });
    this.#added = true;
  }

  /** Best effort: without the file the next sync reads every file again. */
  async save(): Promise<void> {
    try {
      if (!this.#added && this.#live.size === this.#saved.size) {
        await fsp.utimes(this.#file, new Date(), new Date()).catch(() => {});
        return;
      }
      const files = [...this.#live].filter(([, e]) => !e.fresh).map(([p, e]) => [p, e.key, e.hash]);
      await fsp.mkdir(path.dirname(this.#file), { recursive: true, mode: 0o700 });
      await writeWhole(this.#file, JSON.stringify({ version: 1, files }));
      await pruneState(path.dirname(this.#file), HASHES_EXT);
    } catch {
      // best effort
    }
  }
}

// ---- The contents both sides agreed on ------------------------------------

export const mergeable = (e: Entry | undefined): e is Entry => e?.type === 'file' && (e.size ?? 0) <= MERGE_MAX_BYTES;
export const isText = (data: Uint8Array) => isUtf8(data) && !data.includes(0);

/** A small local file, if it is still what e says. */
export async function readEntry(root: string, e: Entry): Promise<Buffer | undefined> {
  try {
    const full = at(root, e.path);
    if ((await fsp.lstat(full)).size > MERGE_MAX_BYTES) return undefined;
    const data = await fsp.readFile(full);
    return sha256(data) === e.hash ? data : undefined;
  } catch {
    return undefined;
  }
}

type Packed = { pack: string; off: number; size: number };

/** The contents of one directory pair's record: a file per SHA-256, or many in a pack (pkg/wsync's bases.go). */
export class Bases {
  readonly #dir: string;
  /** Another pair's store, read for what this one does not hold. */
  readonly #from?: Bases;
  /** Where the packs hold each content. */
  #packed?: Map<string, Packed>;

  constructor(stateFile: string, from?: Bases) {
    this.#from = from;
    this.#dir = stateFile.replace(/\.json$/, '') + BASES_EXT;
  }

  async #load(): Promise<Map<string, Packed>> {
    if (this.#packed) return this.#packed;
    const packed = new Map<string, Packed>();
    for (const name of await fsp.readdir(this.#dir).catch(() => [] as string[])) {
      if (!name.endsWith(INDEX_EXT)) continue;
      const pack = name.slice(0, -INDEX_EXT.length);
      try {
        const idx = JSON.parse(await fsp.readFile(path.join(this.#dir, name), 'utf8')) as { version: number; size: number; files: Record<string, [number, number]> };
        // A pack that is cut short, or without an index, is as good as missing.
        if (idx.version !== 1 || (await fsp.stat(path.join(this.#dir, pack + PACK_EXT))).size !== idx.size) continue;
        for (const [hash, [off, size]] of Object.entries(idx.files)) packed.set(hash, { pack, off, size });
      } catch {
        // damaged
      }
    }
    return (this.#packed = packed);
  }

  async #unpack(hash: string): Promise<Buffer | undefined> {
    const at = (await this.#load()).get(hash);
    if (!at || !(at.size >= 0 && at.size <= MERGE_MAX_BYTES)) return undefined;
    try {
      const f = await fsp.open(path.join(this.#dir, at.pack + PACK_EXT), 'r');
      try {
        const data = Buffer.alloc(at.size);
        await f.read(data, 0, at.size, at.off);
        return sha256(data) === hash ? data : undefined;
      } finally {
        await f.close();
      }
    } catch {
      return undefined;
    }
  }

  async get(hash: string): Promise<Buffer | undefined> {
    const data = await fsp.readFile(path.join(this.#dir, hash)).catch(() => undefined);
    if (data && sha256(data) === hash) return data;
    return (await this.#unpack(hash)) ?? this.#from?.get(hash);
  }

  async put(hash: string, data: Uint8Array): Promise<void> {
    await fsp.mkdir(this.#dir, { recursive: true, mode: 0o700 });
    await writeWhole(path.join(this.#dir, hash), data);
  }

  /**
   * Makes the store hold the text files of base, read from the local tree,
   * and nothing else. Best effort: a file missing from it is a conflict when
   * both sides edit it.
   */
  async keep(root: string, base: Entry[]): Promise<void> {
    await this.#keep(root, base).catch(() => {});
    this.#packed = undefined;
  }

  async #keep(root: string, base: Entry[]): Promise<void> {
    await fsp.mkdir(this.#dir, { recursive: true, mode: 0o700 });
    this.#packed = undefined;
    const packed = await this.#load();
    const have = new Set(await fsp.readdir(this.#dir));
    const want = new Set<string>();
    const missing: Entry[] = [];
    let total = 0;
    for (const e of base) {
      if (!mergeable(e) || want.has(e.hash)) continue;
      total += e.size ?? 0;
      if (total > BASES_MAX_BYTES) break;
      want.add(e.hash);
      if (!packed.has(e.hash) && !have.has(e.hash)) missing.push(e);
    }
    // A pack mostly gone is replaced: what it still holds moves on.
    const held = new Map<string, number>();
    const live = new Map<string, number>();
    for (const [hash, { pack, size }] of packed) {
      held.set(pack, (held.get(pack) ?? 0) + size);
      if (want.has(hash)) live.set(pack, (live.get(pack) ?? 0) + size);
    }
    const packs = new Set([...held].filter(([pack, size]) => (live.get(pack) ?? 0) > 0 && live.get(pack)! * 2 >= size).map(([pack]) => pack));
    const moved = [...packed].filter(([hash, at]) => want.has(hash) && !packs.has(at.pack) && !have.has(hash)).map(([hash]) => hash).sort();
    const contents = async (store: (hash: string, data: Uint8Array) => Promise<void>) => {
      for (const e of missing) {
        const data = await readEntry(root, e);
        // One edited since is left out: the next sync has a new version of it. A file
        // that is not text is recorded empty, so the next sync does not read it again.
        if (data) await store(e.hash, isText(data) ? data : new Uint8Array());
      }
      for (const hash of moved) {
        const data = await this.#unpack(hash);
        if (data) await store(hash, data);
      }
    };
    if (missing.length + moved.length < BASES_PACK_MIN) await contents((hash, data) => this.put(hash, data));
    else packs.add(await this.#pack(contents));
    for (const name of have) {
      if (!want.has(name) && !packs.has(name.replace(/\.(pack|index)$/, ''))) await fsp.rm(path.join(this.#dir, name), { force: true });
    }
    await fsp.utimes(this.#dir, new Date(), new Date());
    await pruneState(path.dirname(this.#dir), BASES_EXT);
  }

  async #pack(contents: (store: (hash: string, data: Uint8Array) => Promise<void>) => Promise<void>): Promise<string> {
    const pack = randomBytes(8).toString('hex');
    const files: Record<string, [number, number]> = {};
    let size = 0;
    let parts: Uint8Array[] = [];
    let waiting = 0;
    const tmp = path.join(this.#dir, `.tmp-${randomUUID()}`);
    const f = await fsp.open(tmp, 'wx', 0o600);
    const flush = async () => {
      await f.writeFile(Buffer.concat(parts));
      parts = [];
      waiting = 0;
    };
    try {
      await contents(async (hash, data) => {
        files[hash] = [size, data.length];
        size += data.length;
        waiting += data.length;
        parts.push(data);
        if (waiting >= 1 << 20) await flush();
      });
      await flush();
    } finally {
      await f.close();
    }
    await fsp.rename(tmp, path.join(this.#dir, pack + PACK_EXT));
    // Written after its pack: a pack without one was cut short.
    await writeWhole(path.join(this.#dir, pack + INDEX_EXT), JSON.stringify({ version: 1, size, files }));
    return pack;
  }
}

// ---- The files a sync replaced --------------------------------------------

type KeptFile = Entry & { now: string };
type KeptRun = { version: 1; id: string; at: string; sandbox_id?: string; local: string; files: KeptFile[] };

const runBytes = (r: KeptRun) => r.files.reduce((n, f) => n + (f.size ?? 0), 0);
const trashOf = (stateDir: string) => path.join(stateDir, 'trash');

async function readRun(trash: string, id: string): Promise<KeptRun | undefined> {
  try {
    const run = JSON.parse(await fsp.readFile(path.join(trash, id, 'manifest.json'), 'utf8')) as KeptRun;
    return run.version === 1 && run.id === id && Array.isArray(run.files) ? run : undefined;
  } catch {
    return undefined;
  }
}

/** Every kept run, newest first. */
async function readRuns(trash: string): Promise<KeptRun[]> {
  const runs = await Promise.all((await fsp.readdir(trash).catch(() => [] as string[])).map((id) => readRun(trash, id)));
  return runs.filter((r): r is KeptRun => r !== undefined).sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
}

/** Keeps the local files one sync replaces; every keep() of it adds to one run. */
export class Keeper {
  readonly #trash: string;
  readonly #local: string;
  readonly #sandboxId?: string;
  #run?: KeptRun;

  constructor(stateDir: string, local: string, sandboxId?: string) {
    this.#trash = trashOf(stateDir);
    this.#local = local;
    this.#sandboxId = sandboxId;
  }

  /** The run's ID once it kept something. */
  get id(): string | undefined {
    return this.#run?.id;
  }

  /** applyPull's preserve: it stops the sync, with nothing changed, when the files cannot be kept. */
  readonly keep = async (files: Replaced[]): Promise<void> => {
    if (files.length === 0) return;
    const now = new Date();
    const stamp = now.toISOString().replace(/[-:]/g, '').replace('T', '-').slice(0, 15);
    const run: KeptRun = this.#run ?? {
      version: 1,
      id: `${stamp}-${randomUUID().slice(0, 8)}`,
      at: now.toISOString(),
      ...(this.#sandboxId ? { sandbox_id: this.#sandboxId } : {}),
      local: this.#local,
      files: [],
    };
    const dir = path.join(this.#trash, run.id);
    try {
      for (const f of files) await this.#keepFile(dir, f);
      run.files.push(...files);
      // Written last: a run without it was cut short and is not listed.
      await writeWhole(path.join(dir, 'manifest.json'), JSON.stringify(run));
    } catch (err) {
      if (!this.#run) await fsp.rm(dir, { recursive: true, force: true });
      throw new Error(`could not keep the files this sync replaces: ${(err as Error).message}`, { cause: err });
    }
    this.#run = run;
    await this.#prune(run.id).catch(() => {});
  };

  async #keepFile(dir: string, f: Replaced): Promise<void> {
    const from = at(this.#local, f.path);
    const to = at(path.join(dir, 'files'), f.path);
    await fsp.mkdir(path.dirname(to), { recursive: true, mode: 0o700 });
    if (f.type === 'symlink') {
      const target = await readLink(from);
      const directory = await fsp.stat(from).then((st) => st.isDirectory(), () => false);
      // An account that may not make links gets its target in a file, as Git does.
      return makeLink(target, to, directory).catch(() => writeWhole(to, target));
    }
    // A sync replaces a file by rename and deletes it by unlink, so a hard link keeps the contents.
    try {
      await fsp.link(from, to);
    } catch {
      await fsp.copyFile(from, to);
      await fsp.chmod(to, 0o600);
    }
  }

  /** Removes runs past the keep time, then the oldest until the rest fits. */
  async #prune(keep: string): Promise<void> {
    const runs = await readRuns(this.#trash);
    let total = 0;
    for (const r of runs) {
      total += runBytes(r);
      if (r.id !== keep && (Date.now() - Date.parse(r.at) > TRASH_KEEP_MS || total > TRASH_MAX_BYTES)) {
        total -= runBytes(r);
        await fsp.rm(path.join(this.#trash, r.id), { recursive: true, force: true });
      }
    }
    // A run without a manifest was cut short; another sync may be writing one now, so only old ones go.
    const known = new Set(runs.map((r) => r.id));
    for (const name of await fsp.readdir(this.#trash)) {
      const st = known.has(name) ? undefined : await fsp.stat(path.join(this.#trash, name)).catch(() => undefined);
      if (st && Date.now() - st.mtimeMs > DAY_MS) await fsp.rm(path.join(this.#trash, name), { recursive: true, force: true });
    }
  }
}

/** One sync's (or undo's) replaced local files. */
export type KeptSync = {
  id: string;
  at: Date;
  sandboxId?: string;
  replaced: number;
  deleted: number;
  bytes: number;
  paths: string[];
};

export type UndoSyncOpts = {
  /** The sync to undo: a SyncResult's keptAs or a KeptSync's id. Default: the latest. */
  from?: string;
  /** Restore only this file or directory. */
  path?: string;
  /** Restore files that changed since that sync too; what they replace is kept as well. */
  force?: boolean;
  /** Where syncs keep their record; the CLI's directory by default. */
  stateDir?: string;
};

export type UndoSyncResult = {
  /** False when files changed since that sync: nothing was restored, and conflicts lists them. */
  applied: boolean;
  /** The sync undone. */
  from: string;
  restored: number;
  conflicts: Conflict[];
  /** What this undo replaced: undoSync({ from: keptAs }) brings it back. */
  keptAs?: string;
};

async function runsOf(localDir: string, stateDir: string): Promise<KeptRun[]> {
  const local = path.resolve(localDir);
  return (await readRuns(trashOf(stateDir))).filter((r) => r.local === local && Date.now() - Date.parse(r.at) <= TRASH_KEEP_MS);
}

const keptLink = async (full: string) => ((await fsp.lstat(full)).isSymbolicLink() ? readLink(full) : fsp.readFile(full, 'utf8'));

/**
 * Which files the kept syncs of localDir replaced were executable, by path
 * and hash, for a system that cannot say so itself (wsync.ts's recallExecFrom).
 */
export async function keptExec(stateDir: string, localDir: string): Promise<Map<string, boolean>> {
  if (fileModes.keepsExec) return new Map();
  const runs = (await runsOf(localDir, stateDir)).reverse(); // the newest decides
  return new Map(runs.flatMap((r) => r.files.map((f) => [`${f.path}\0${f.hash}`, version(f).endsWith(':x')] as const)));
}

/** The syncs of localDir in the last 7 days that replaced or deleted local files, newest first. */
export async function keptSyncs(localDir: string, opts: { stateDir?: string } = {}): Promise<KeptSync[]> {
  return (await runsOf(localDir, opts.stateDir ?? defaultStateDir())).map((r) => {
    const deleted = r.files.filter((f) => f.now === ABSENT).length;
    return {
      id: r.id,
      at: new Date(r.at),
      ...(r.sandbox_id ? { sandboxId: r.sandbox_id } : {}),
      replaced: r.files.length - deleted,
      deleted,
      bytes: runBytes(r),
      paths: r.files.map((f) => f.path),
    };
  });
}

/**
 * Brings back the local files a sync replaced or deleted, all or nothing. It
 * needs no sandbox; the next sync sends the restored files to it.
 */
export async function undoSync(localDir: string, opts: UndoSyncOpts = {}): Promise<UndoSyncResult> {
  const stateDir = opts.stateDir ?? defaultStateDir();
  const local = path.resolve(localDir);
  const runs = await runsOf(local, stateDir);
  const run = !opts.from || opts.from === 'latest' ? runs[0] : runs.find((r) => r.id === opts.from);
  if (!run) throw new Error(`no sync of ${local}${opts.from ? ` with ID ${opts.from}` : ''} is kept`);
  const only = opts.path === undefined ? '' : path.posix.normalize(opts.path.split(path.sep).join('/')).replace(/^\/+|\/+$/g, '');
  const files = run.files.filter((f) => validPath(f.path) && (only === '' || only === '.' || f.path === only || f.path.startsWith(`${only}/`)));
  if (files.length === 0) throw new Error(`sync ${run.id} kept nothing at ${only}`);
  const kept = path.join(trashOf(stateDir), run.id, 'files');
  const ops = await Promise.all(
    files.map(async (f): Promise<StreamOp> => {
      const op = { kind: 'put' as const, path: f.path, type: f.type, mode: f.mode ?? 0, size: f.size ?? 0, force: !!opts.force };
      return f.type === 'symlink' ? { ...op, target: await keptLink(at(kept, f.path)) } : { ...op, hash: f.hash, source: at(kept, f.path) };
    }),
  );
  const keeper = new Keeper(stateDir, local, run.sandbox_id);
  const res = await applyPull(local, ops, {
    want: new Map(files.map((f) => [f.path, version(f)])),
    expect: new Map(files.map((f) => [f.path, f.now])),
    rename: new Map(),
    force: opts.force,
    ownLinks: true,
    preserve: keeper.keep,
  });
  if (res.applied) {
    // A sync carries only the executable bit; a file kept here gets its own mode back.
    for (const f of files) if (f.type === 'file' && f.mode) await fsp.chmod(at(local, f.path), f.mode & 0o777);
  }
  return { applied: res.applied, from: run.id, restored: res.written, conflicts: res.conflicts, ...(keeper.id ? { keptAs: keeper.id } : {}) };
}

export const sortedEntries = (idx: Index) => [...idx.values()].sort((a, b) => compareBytes(a.path, b.path));
