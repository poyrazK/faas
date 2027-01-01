// sandbox.sync(): keep a local directory and a sandbox workspace directory
// in step (ADR-20261218140941 slice 6), sending only what changed each way
// since the last sync. It plans and applies as `gregale sandbox session
// sync` does and shares its record of the last sync, so the two can be used
// on one directory. Large files travel as chunks (chunks.ts), so an edit
// sends only what is around it. Edits of one text file made on both sides are
// merged when they are apart, and local files a sync replaces are kept for
// undoSync (synckeep.ts); the git fast path is the CLI's.

import * as path from 'node:path';
import { type ChunkCounts, pullChunks, pushChunks } from './chunks.js';
import { type Connection } from './connection.js';
import { Bases, HashFile, Keeper, MERGE_MAX_BYTES, defaultStateDir, isText, keptExec, mergeable, readEntry, sha256, sortedEntries } from './synckeep.js';
import { inheritBase } from './syncinherit.js';
import { mergeText } from './textmerge.js';
import { InvalidArgumentError, NotFoundError, SyncConflictError } from './errors.js';
import { type DirPlan, applyDirs, dirOps, filesAfter, planDirs, syncableRemoteDir, treeOf } from './syncdirs.js';
import {
  type Agreed,
  type BulkDelete,
  type Conflict,
  type ConflictPolicy,
  type Direction,
  type Dirs,
  type Entry,
  type Index,
  type Op,
  type Selected,
  type StreamOp,
  ABSENT,
  Matcher,
  WalkMatcher,
  Unreadable,
  applyPull,
  basePath,
  compareBytes,
  bulkDeletes,
  conflictCopy,
  loadBase,
  narrow,
  newIndex,
  nextBase,
  planSync,
  readStream,
  recallExecFrom,
  holdLinks,
  SKIPPED_LINK,
  localMatcher,
  landed,
  recordName,
  saveBase,
  scan,
  syncableRemoteEntry,
  validPath,
  withSending,
  validPolicy,
  version,
  workspaceRel,
  writeStream,
  type Skipped,
} from './wsync.js';

/** The most files one sync reads, as the CLI (SandboxArchiveEntriesMax). */
export const SYNC_MAX_ENTRIES = 1_000_000;
/**
 * The most bytes of changed files one sync holds in memory: everything it
 * pulls, and the files under 256 KiB it pushes (larger ones go in chunks).
 */
export const SYNC_MAX_TRANSFER_BYTES = 1 << 30;

export type SyncOpts = {
  /** The sandbox directory, inside /workspace (default /workspace). */
  to?: string;
  /** both (default), push (local to sandbox only) or pull. */
  direction?: Direction;
  /** A path changed on both sides: fail (default: nothing changes), local, remote or keep-both. */
  onConflict?: ConflictPolicy;
  /**
   * Make deletes a sync otherwise stops at: more than 50 files on one side,
   * or over a quarter of the synced files.
   */
  allowDeletes?: boolean;
  /**
   * Merge a text file both sides edited when the edits are on different lines
   * (default true), in a two-way sync with onConflict fail or keep-both.
   */
  merge?: boolean;
  /** Report what would change without changing anything. */
  dryRun?: boolean;
  /**
   * Sync only these paths, each a file or a directory with everything under
   * it. Every other change stays on its side for a later sync, listed in
   * leftOut. Give the version a dry run planned to take only what you
   * reviewed: a file the sandbox changed since then throws.
   */
  only?: (string | Selected)[];
  /** Where the record of the last sync is kept; the CLI's directory by default. */
  stateDir?: string;
  signal?: AbortSignal;
};

/** chunks counts the large files' pieces, and how many the other side already had. */
export type SyncSide = { written: number; deleted: number; bytes: number; chunks?: ChunkCounts };
/** mkdir and rmdir are for empty directories. */
export type SyncPlannedOp = {
  side: 'push' | 'pull';
  op: 'put' | 'delete' | 'merge' | 'mkdir' | 'rmdir';
  path: string;
  /** For a pulled file, the sandbox's version, which only takes ('-' for a deleted one). */
  version?: string;
};

export type SyncResult = {
  sandboxId: string;
  local: string;
  remote: string;
  direction: Direction;
  dryRun: boolean;
  /**
   * False when conflicts or held deletes stopped the sync. Nothing changed, except that a
   * conflict met by the push comes after the pull: `pulled` counts what it
   * changed locally, and those changes are kept.
   */
  applied: boolean;
  pushed: SyncSide;
  pulled: SyncSide;
  inSync: number;
  planned: SyncPlannedOp[];
  keptBoth: string[];
  /** Files both sides edited that were merged, here and in the sandbox. */
  merged: string[];
  /** The local files this sync replaced or deleted: undoSync(localDir, { from: keptAs }) brings them back. */
  keptAs?: string;
  conflicts: Conflict[];
  leftLocal: string[];
  leftRemote: string[];
  /** Paths only did not pick that differ. */
  leftOut: string[];
  /** Local paths no rule skips that a sync cannot carry: ones this user may not read, or with a line break in the name. They stay as they are on both sides. */
  skipped: Skipped[];
  /** The session whose record this first sync of a fork compared with. */
  inheritedFrom?: string;
  /** Deletes over the limit: without allowDeletes they stop the sync before it changes anything. */
  heldDeletes: BulkDelete[];
};

type ManifestLine = Partial<Omit<Entry, 'type'>> & { type?: Entry['type'] | 'dir'; end?: { entries: number; bytes: number; dirs?: boolean } };
/** dirs is unset when the session cannot sync empty directories. */
type RemoteTree = { entries: Entry[]; dirs?: Dirs };

/**
 * The sandbox directory's manifest; one that does not exist yet is empty,
 * and whether its session syncs empty directories is then asked only when
 * wantDirs.
 */
async function remoteManifest(conn: Connection, rel: string, matcher: Matcher, wantDirs: boolean, signal?: AbortSignal): Promise<RemoteTree> {
  try {
    try {
      return await readManifest(conn, { path: rel, ignore: matcher.patterns, dirs: true }, matcher, signal);
    } catch (err) {
      // A gateway from before directory lists refuses the field.
      if (!(err instanceof InvalidArgumentError) || !err.message.includes('validation_failed')) throw err;
      return await readManifest(conn, { path: rel, ignore: matcher.patterns }, matcher, signal);
    }
  } catch (err) {
    if (!(err instanceof NotFoundError) || !err.message.includes('sandbox_entry_not_found')) throw err;
  }
  if (!wantDirs) return { entries: [] };
  const probe = await readManifest(conn, { path: '.', ignore: ['*'], dirs: true }, matcher, signal).catch(() => undefined);
  signal?.throwIfAborted();
  return { entries: [], dirs: probe?.dirs && new Map() };
}

async function readManifest(conn: Connection, ask: { path: string; ignore: string[]; dirs?: true }, matcher: Matcher, signal?: AbortSignal): Promise<RemoteTree> {
  const res = await conn.call('POST', '/files:manifest', { json: ask, accept: 'application/x-ndjson', signal });
  const text = await res.text();
  const entries: Entry[] = [];
  const dirs: Dirs = new Map();
  const kept = new WalkMatcher(matcher);
  let end: ManifestLine['end'];
  for (const line of text.split('\n')) {
    if (line.trim() === '') continue;
    const l = JSON.parse(line) as ManifestLine;
    if (l.end) {
      end = l.end;
    } else if (l.type === 'dir') {
      if (syncableRemoteDir(l.path, kept)) dirs.set(l.path, (l.size ?? 0) > 0);
    } else {
      const e: Entry = { path: l.path!, type: l.type!, mode: l.mode, size: l.size, hash: l.hash! };
      if (syncableRemoteEntry(e, kept)) entries.push(e);
    }
  }
  if (!end) throw new Error('the sandbox manifest was cut short; sync again');
  return end.dirs ? { entries, dirs } : { entries };
}

async function fetchFiles(conn: Connection, rel: string, paths: string[], signal?: AbortSignal): Promise<StreamOp[]> {
  const res = await conn.call('POST', '/files:fetch', {
    query: { path: rel, chunked: 'true' },
    body: new TextEncoder().encode(paths.join('\n') + '\n'),
    contentType: 'text/plain',
    accept: 'application/gzip',
    signal,
  });
  return readStream(new Uint8Array(await res.arrayBuffer()), SYNC_MAX_TRANSFER_BYTES);
}

/** A file both sides edited, merged; theirs is the sandbox's version it took in. */
type Merged = { entry: Entry; data: Buffer; theirs: Buffer };

/** A merge that left a .json file no longer JSON although every version it came from was. */
function brokeJSON(p: string, merged: string, from: string[]): boolean {
  const valid = (text: string) => {
    try {
      JSON.parse(text);
      return true;
    } catch {
      return false;
    }
  };
  return p.toLowerCase().endsWith('.json') && !valid(merged) && from.every(valid);
}

/** Merges what it can of the conflicts, changing nothing on either side. */
async function mergeConflicts(
  conn: Connection,
  rel: string,
  root: string,
  bases: Bases,
  conflicts: Conflict[],
  idx: { base: Index; local: Index; remote: Index },
  signal?: AbortSignal,
): Promise<Map<string, Merged>> {
  const out = new Map<string, Merged>();
  const have = new Map<string, { base: Buffer; ours: Buffer }>();
  for (const { path: p } of conflicts) {
    const [b, l, r] = [idx.base.get(p), idx.local.get(p), idx.remote.get(p)];
    if (!mergeable(b) || !mergeable(l) || !mergeable(r)) continue;
    const base = await bases.get(b.hash);
    const ours = base && (await readEntry(root, l));
    if (ours && isText(ours)) have.set(p, { base, ours });
  }
  if (have.size === 0) return out;
  for (const op of await fetchFiles(conn, rel, [...have.keys()], signal)) {
    const h = have.get(op.path);
    const [b, l, r] = [idx.base.get(op.path), idx.local.get(op.path), idx.remote.get(op.path)];
    const theirs = op.data;
    // Not what the plan saw, or not text: it stays a conflict.
    if (!h || !b || !l || !r || !theirs || sha256(theirs) !== r.hash || !isText(theirs)) continue;
    const from = [h.base, h.ours, theirs].map((d) => d.toString('utf8')) as [string, string, string];
    const text = mergeText(...from);
    if (text === undefined || brokeJSON(op.path, text, from)) continue;
    const data = Buffer.from(text, 'utf8');
    if (data.length > MERGE_MAX_BYTES) continue;
    // The executable bit is merged too: the side that changed it wins.
    const exec = (e: Entry) => ((e.mode ?? 0) & 0o111) !== 0;
    const entry: Entry = { path: op.path, type: 'file', mode: exec(l) === exec(b) ? r.mode : l.mode, hash: sha256(data) };
    if (data.length > 0) entry.size = data.length;
    out.set(op.path, { entry, data, theirs });
  }
  return out;
}

/** A path of only, checked. */
function selected(o: string | Selected): Selected {
  const { path: p, version: v } = typeof o === 'string' ? { path: o, version: undefined } : o;
  const clean = p.replace(/^\.\//, '').replace(/\/$/, '');
  if (clean !== '.' && !validPath(clean)) throw new Error(`${JSON.stringify(p)} is not a path in the synced directory`);
  return v === undefined ? { path: clean } : { path: clean, version: v };
}

const emptySide = (): SyncSide => ({ written: 0, deleted: 0, bytes: 0 });

/** What a watch (syncwatch.ts) keeps between its syncs. */
export type SyncState = {
  hashes: HashFile;
  /** The local tree (treeOf) as the last sync left it: what it read, with what it wrote. An edit saved meanwhile is not in it. */
  tree: Map<string, string>;
  /** The last scan's, with the nested .gitignore patterns. */
  matcher: Matcher;
};

/** Syncs localDir with a directory of the session's workspace. */
export async function syncWorkspace(conn: Connection, localDir: string, opts: SyncOpts = {}, state?: SyncState): Promise<SyncResult> {
  const direction = opts.direction ?? 'both';
  const policy = opts.onConflict ?? 'fail';
  validPolicy(direction, policy);
  const rel = workspaceRel(opts.to);
  const only = opts.only?.map((o) => selected(o));
  const local = path.resolve(localDir);
  const matcher = await localMatcher(local);
  const stateDir = opts.stateDir ?? defaultStateDir();
  const hashes = state?.hashes ?? (await HashFile.open(stateDir, local));
  hashes.begin();
  const scanned = await scan(local, matcher, { maxEntries: SYNC_MAX_ENTRIES, cache: hashes });
  await hashes.save();
  const remote = await remoteManifest(conn, rel, matcher, scanned.dirs.size > 0, opts.signal);
  const stateFile = basePath(stateDir, conn.sandboxId, local, rel);
  const allLocal = newIndex(scanned.entries);
  const allRemote = newIndex(remote.entries);
  const own = await loadBase(stateFile, conn.sandboxId, local, rel);
  const inherited = !own && allRemote.size > 0 ? await inheritBase(conn, stateDir, local, rel, allRemote, remote.dirs, opts.signal) : undefined;
  const record: Agreed = own ?? inherited?.agreed ?? { base: new Map(), dirs: [] };
  const { base: agreed, gitHead } = record;
  let { sending } = record;
  const agreedDirs = landed(sending, agreed, record.dirs, allRemote, remote.dirs);
  const basesFrom = inherited ? recordName(basePath(stateDir, inherited.from, local, rel)) : own?.basesFrom;
  recallExecFrom(allLocal, agreed, allRemote, await keptExec(stateDir, local));
  const tree = treeOf(allLocal, scanned.dirs);
  if (state) Object.assign(state, { tree, matcher });
  const bases = new Bases(stateFile, basesFrom ? new Bases(path.join(stateDir, `${basesFrom}.json`)) : undefined);
  const unreadable = new Unreadable(scanned.skipped);
  const heldFiles = unreadable.hold(agreed, allLocal, allRemote);
  const closed = (only ?? []).find((o) => o.version !== undefined && unreadable.has(o.path));
  if (closed) throw new Error(`${closed.path} cannot be read here, so its reviewed version cannot be synced`);
  const changed = (only ?? []).filter((o) => o.version !== undefined && version(allRemote.get(o.path)) !== o.version).map((o) => o.path);
  if (changed.length > 0) throw new Error(`the sandbox changed ${changed.join(', ')} since the reviewed version; nothing was changed here`);
  const { local: before, remote: remoteIdx, leftOut } = narrow(only, agreed, allLocal, allRemote);
  const merges = opts.merge !== false && direction === 'both' && (policy === 'fail' || policy === 'keep-both');
  const merged = merges
    ? await mergeConflicts(conn, rel, local, bases, planSync(agreed, before, remoteIdx, direction, 'fail').conflicts, { base: agreed, local: before, remote: remoteIdx }, opts.signal)
    : new Map<string, Merged>();
  // Plan as if the merges were written here: the sandbox's version is then
  // the one last agreed on, and the merged file a local edit of it to push.
  const base = new Map(agreed);
  const localIdx = new Map(before);
  for (const [p, m] of merged) {
    base.set(p, remoteIdx.get(p)!);
    localIdx.set(p, m.entry);
  }
  let plan = planSync(base, localIdx, remoteIdx, direction, policy);
  const heldLinks = await holdLinks(plan, base, localIdx, remoteIdx);
  if (heldLinks.length > 0) plan = planSync(base, localIdx, remoteIdx, direction, policy);
  let dirs: DirPlan = { pushMake: [], pushRemove: [], pullMake: [], pullRemove: [], base: agreedDirs };
  if (remote.dirs && !only) {
    const after = filesAfter(plan, localIdx, remoteIdx);
    dirs = planDirs(agreedDirs, base, { dirs: scanned.dirs, files: localIdx, after: after.local }, { dirs: remote.dirs, files: remoteIdx, after: after.remote }, direction);
    dirs.base = [...new Set([...dirs.base, ...agreedDirs.filter((d) => unreadable.has(d))])].sort(compareBytes);
  }
  const pushDirs = dirOps(dirs.pushRemove, dirs.pushMake);
  const result: SyncResult = {
    sandboxId: conn.sandboxId,
    local,
    remote: rel === '.' ? '/workspace' : `/workspace/${rel}`,
    direction,
    dryRun: !!opts.dryRun,
    applied: false,
    pushed: emptySide(),
    pulled: emptySide(),
    inSync: plan.inSync - leftOut.filter((p) => agreed.has(p)).length - heldFiles - heldLinks.filter((p) => base.has(p)).length,
    planned: [
      ...plan.pull.map((op) => ({ side: 'pull' as const, op: op.kind, path: op.path, version: version(remoteIdx.get(op.path)) })),
      ...plan.keepBoth.map((p) => ({ side: 'pull' as const, op: 'put' as const, path: conflictCopy(p), version: version(remoteIdx.get(p)) })),
      ...[...merged.keys()].map((p) => ({ side: 'pull' as const, op: 'merge' as const, path: p, version: version(remoteIdx.get(p)) })),
      ...plan.push.map((op) => ({ side: 'push' as const, op: op.kind, path: op.path })),
      ...dirOps(dirs.pullRemove, dirs.pullMake).map((op) => ({ side: 'pull' as const, op: op.kind, path: op.path })),
      ...pushDirs.map((op) => ({ side: 'push' as const, op: op.kind, path: op.path })),
    ],
    keptBoth: plan.keepBoth,
    merged: [...merged.keys()],
    conflicts: plan.conflicts,
    leftLocal: plan.leftLocal,
    leftRemote: plan.leftRemote,
    leftOut,
    skipped: [...scanned.skipped, ...heldLinks.map((p) => ({ path: p, reason: SKIPPED_LINK }))].sort((a, b) => compareBytes(a.path, b.path)),
    ...(inherited ? { inheritedFrom: inherited.from } : {}),
    heldDeletes: opts.allowDeletes ? [] : bulkDeletes(plan, base),
  };
  if (plan.conflicts.length > 0 || result.heldDeletes.length > 0 || opts.dryRun) return result;

  const keeper = new Keeper(stateDir, local, conn.sandboxId);
  // A sync that stops after it changed the local tree keeps a base that
  // records it, so the next one does not see those paths as changed on both sides.
  const savePulled = async (b: Index, l: Index) => {
    if (result.pulled.written + result.pulled.deleted === 0) return;
    const entries = sortedEntries(nextBase({ ...plan, push: [] }, b, l, remoteIdx));
    await saveBase(stateFile, { sandbox_id: conn.sandboxId, local, remote: rel, entries, dirs: agreedDirs, git_head: gitHead, sending, bases_from: basesFrom });
  };

  if (plan.pull.length > 0 || plan.keepBoth.length > 0) {
    const puts = plan.pull.filter((op) => op.kind === 'put');
    const deletes = plan.pull.filter((op) => op.kind === 'delete');
    const want = new Map<string, string>();
    const expect = new Map<string, string>();
    const rename = new Map<string, string>();
    for (const op of puts) {
      want.set(op.path, version(op.entry));
      expect.set(op.path, op.base);
    }
    for (const p of plan.keepBoth) {
      want.set(p, version(remoteIdx.get(p)));
      rename.set(p, conflictCopy(p));
      expect.set(conflictCopy(p), ABSENT);
    }
    const fetch = [...want.keys()].sort(compareBytes);
    let ops: StreamOp[] = [];
    let chunks: ChunkCounts | undefined;
    if (fetch.length > 0) {
      ops = await fetchFiles(conn, rel, fetch, opts.signal);
      chunks = await pullChunks(conn, rel, local, ops, (p) => localIdx.get(p)?.type === 'file', opts.signal);
    }
    // Puts and deletes apply together, so a directory the sandbox replaced
    // with a file (or a file with a directory) converges.
    const applied = await applyPull(local, ops, { want, expect, rename, deletes, preserve: keeper.keep, makeDirs: dirs.pullMake });
    result.keptAs = keeper.id;
    if (!applied.applied) return { ...result, conflicts: applied.conflicts };
    result.pulled = { written: applied.written, deleted: applied.deleted, bytes: applied.bytes, ...(chunks?.chunks ? { chunks } : {}) };
    for (const op of plan.pull) {
      if (op.entry) tree.set(op.path, version(op.entry));
      else tree.delete(op.path);
    }
    for (const p of plan.keepBoth) tree.set(conflictCopy(p), version(remoteIdx.get(p)));
  }

  if (merged.size > 0) {
    const ops = [...merged.values()].map(({ entry: e, data }): StreamOp => ({ kind: 'put', path: e.path, type: 'file', mode: e.mode ?? 0, size: data.length, hash: e.hash, force: false, data }));
    let applied: Awaited<ReturnType<typeof applyPull>>;
    try {
      applied = await applyPull(local, ops, {
        want: new Map(ops.map((op) => [op.path, version(merged.get(op.path)!.entry)])),
        expect: new Map(ops.map((op) => [op.path, version(before.get(op.path))])),
        rename: new Map(),
        preserve: keeper.keep,
      });
    } catch (err) {
      await savePulled(agreed, before);
      throw err;
    }
    if (!applied.applied) {
      await savePulled(agreed, before);
      return { ...result, merged: [], conflicts: applied.conflicts };
    }
    result.keptAs = keeper.id;
    result.pulled.written += applied.written;
    for (const [p, m] of merged) tree.set(p, version(m.entry));
    // Should the push fail, the next sync merges from these.
    for (const m of merged.values()) await bases.put(sha256(m.theirs), m.theirs).catch(() => {});
  }

  try {
    await applyDirs(local, dirs.pullRemove, dirs.pullMake);
  } catch (err) {
    await savePulled(base, localIdx);
    throw err;
  }
  for (const d of dirs.pullRemove) tree.delete(`${d}/`);
  for (const d of dirs.pullMake) tree.set(`${d}/`, 'dir');

  if (plan.push.length + pushDirs.length > 0) {
    // Saved before the push, so that one whose answer is lost is known for this sync's own.
    sending = withSending(sending, plan, pushDirs.map((op) => op.path));
    const sent = sortedEntries(nextBase({ ...plan, push: [] }, base, localIdx, remoteIdx));
    await saveBase(stateFile, { sandbox_id: conn.sandboxId, local, remote: rel, entries: sent, dirs: agreedDirs, git_head: gitHead, sending, bases_from: basesFrom });
    const replaces = (p: string) => remoteIdx.get(p)?.type === 'file';
    const send = async () => {
      const chunks = await pushChunks(conn, rel, local, plan.push, replaces, opts.signal);
      const whole = plan.push.reduce((n, op) => n + (op.chunks ? 0 : (op.entry?.size ?? 0)), 0);
      if (whole > SYNC_MAX_TRANSFER_BYTES) {
        throw new Error(`the changed files are over ${SYNC_MAX_TRANSFER_BYTES} bytes; sync a smaller directory or use the gregale CLI, which streams them`);
      }
      const res = await conn.json<{ written: number; deleted: number; bytes: number }>('POST', '/files:sync', {
        query: { path: rel },
        body: await writeStream(local, [...plan.push, ...pushDirs]),
        contentType: 'application/gzip',
        signal: opts.signal,
      });
      result.pushed = { written: res.written, deleted: res.deleted, bytes: res.bytes, ...(chunks.chunks ? { chunks } : {}) };
    };
    try {
      try {
        await send();
      } catch (err) {
        // The sandbox dropped a chunk it had (an edit there, a full store): send again once.
        if (!String((err as Error)?.message).includes('sandbox_sync_missing_chunks')) throw err;
        await send();
      }
    } catch (err) {
      if (!(err instanceof SyncConflictError)) throw err;
      await savePulled(base, localIdx);
      return { ...result, conflicts: err.conflicts };
    }
  }
  result.applied = true;
  const next = sortedEntries(nextBase(plan, base, localIdx, remoteIdx));
  await saveBase(stateFile, { sandbox_id: conn.sandboxId, local, remote: rel, entries: next, dirs: dirs.base, git_head: gitHead, bases_from: merges ? undefined : basesFrom });
  if (merges) await bases.keep(local, next);
  return result;
}
