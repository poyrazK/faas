// sandbox.sync(): keep a local directory and a sandbox workspace directory
// in step (ADR-20261218140941 slice 6), sending only what changed each way
// since the last sync. It plans and applies as `gregale sandbox session
// sync` does and shares its record of the last sync, so the two can be used
// on one directory. Large files travel as chunks (chunks.ts), so an edit
// sends only what is around it; the git fast path and watching are the CLI's.

import * as path from 'node:path';
import { type ChunkCounts, pullChunks, pushChunks } from './chunks.js';
import { type Connection } from './connection.js';
import { NotFoundError, SyncConflictError } from './errors.js';
import {
  type BulkDelete,
  type Conflict,
  type ConflictPolicy,
  type Direction,
  type Entry,
  type Op,
  type StreamOp,
  ABSENT,
  Matcher,
  applyPull,
  basePath,
  compareBytes,
  bulkDeletes,
  conflictCopy,
  loadBase,
  newIndex,
  nextBase,
  planSync,
  readStream,
  rootIgnore,
  saveBase,
  scan,
  syncableRemoteEntry,
  userCacheDir,
  validPolicy,
  version,
  workspaceRel,
  writeStream,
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
  /** Report what would change without changing anything. */
  dryRun?: boolean;
  /** Where the record of the last sync is kept; the CLI's directory by default. */
  stateDir?: string;
  signal?: AbortSignal;
};

/** chunks counts the large files' pieces, and how many the other side already had. */
export type SyncSide = { written: number; deleted: number; bytes: number; chunks?: ChunkCounts };
export type SyncPlannedOp = { side: 'push' | 'pull'; op: 'put' | 'delete'; path: string };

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
  conflicts: Conflict[];
  leftLocal: string[];
  leftRemote: string[];
  /** Deletes over the limit: without allowDeletes they stop the sync before it changes anything. */
  heldDeletes: BulkDelete[];
};

type ManifestLine = Partial<Entry> & { end?: { entries: number; bytes: number } };

async function remoteManifest(conn: Connection, rel: string, matcher: Matcher, signal?: AbortSignal): Promise<Entry[]> {
  let text: string;
  try {
    const res = await conn.call('POST', '/files:manifest', { json: { path: rel, ignore: matcher.patterns }, accept: 'application/x-ndjson', signal });
    text = await res.text();
  } catch (err) {
    if (err instanceof NotFoundError && String(err.message).includes('sandbox_entry_not_found')) return [];
    throw err;
  }
  const entries: Entry[] = [];
  let ended = false;
  for (const line of text.split('\n')) {
    if (line.trim() === '') continue;
    const l = JSON.parse(line) as ManifestLine;
    if (l.end) {
      ended = true;
      continue;
    }
    const e: Entry = { path: l.path!, type: l.type!, mode: l.mode, size: l.size, hash: l.hash! };
    if (syncableRemoteEntry(e, matcher)) entries.push(e);
  }
  if (!ended) throw new Error('the sandbox manifest was cut short; sync again');
  return entries;
}

const emptySide = (): SyncSide => ({ written: 0, deleted: 0, bytes: 0 });

/** Syncs localDir with a directory of the session's workspace. */
export async function syncWorkspace(conn: Connection, localDir: string, opts: SyncOpts = {}): Promise<SyncResult> {
  const direction = opts.direction ?? 'both';
  const policy = opts.onConflict ?? 'fail';
  validPolicy(direction, policy);
  const rel = workspaceRel(opts.to);
  const local = path.resolve(localDir);
  const matcher = new Matcher(await rootIgnore(local));
  const scanned = await scan(local, matcher, { maxEntries: SYNC_MAX_ENTRIES });
  const remoteEntries = await remoteManifest(conn, rel, matcher, opts.signal);
  const stateFile = basePath(opts.stateDir ?? path.join(userCacheDir(), 'gregale', 'sync'), conn.sandboxId, local, rel);
  const { base, gitHead } = await loadBase(stateFile, conn.sandboxId, local, rel);
  const localIdx = newIndex(scanned.entries);
  const remoteIdx = newIndex(remoteEntries);
  const plan = planSync(base, localIdx, remoteIdx, direction, policy);
  const result: SyncResult = {
    sandboxId: conn.sandboxId,
    local,
    remote: rel === '.' ? '/workspace' : `/workspace/${rel}`,
    direction,
    dryRun: !!opts.dryRun,
    applied: false,
    pushed: emptySide(),
    pulled: emptySide(),
    inSync: plan.inSync,
    planned: [
      ...plan.pull.map((op) => ({ side: 'pull' as const, op: op.kind, path: op.path })),
      ...plan.keepBoth.map((p) => ({ side: 'pull' as const, op: 'put' as const, path: conflictCopy(p) })),
      ...plan.push.map((op) => ({ side: 'push' as const, op: op.kind, path: op.path })),
    ],
    keptBoth: plan.keepBoth,
    conflicts: plan.conflicts,
    leftLocal: plan.leftLocal,
    leftRemote: plan.leftRemote,
    heldDeletes: opts.allowDeletes ? [] : bulkDeletes(plan, base),
  };
  if (plan.conflicts.length > 0 || result.heldDeletes.length > 0 || opts.dryRun) return result;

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
      const res = await conn.call('POST', '/files:fetch', {
        query: { path: rel, chunked: 'true' },
        body: new TextEncoder().encode(fetch.join('\n') + '\n'),
        contentType: 'text/plain',
        accept: 'application/gzip',
        signal: opts.signal,
      });
      ops = readStream(new Uint8Array(await res.arrayBuffer()), SYNC_MAX_TRANSFER_BYTES);
      chunks = await pullChunks(conn, rel, local, ops, (p) => localIdx.get(p)?.type === 'file', opts.signal);
    }
    // Puts and deletes apply together, so a directory the sandbox replaced
    // with a file (or a file with a directory) converges.
    const applied = await applyPull(local, ops, { want, expect, rename, deletes });
    if (!applied.applied) return { ...result, conflicts: applied.conflicts };
    result.pulled = { written: applied.written, deleted: applied.deleted, bytes: applied.bytes, ...(chunks?.chunks ? { chunks } : {}) };
  }

  if (plan.push.length > 0) {
    const replaces = (p: string) => remoteIdx.get(p)?.type === 'file';
    const send = async () => {
      const chunks = await pushChunks(conn, rel, local, plan.push, replaces, opts.signal);
      const whole = plan.push.reduce((n, op) => n + (op.chunks ? 0 : (op.entry?.size ?? 0)), 0);
      if (whole > SYNC_MAX_TRANSFER_BYTES) {
        throw new Error(`the changed files are over ${SYNC_MAX_TRANSFER_BYTES} bytes; sync a smaller directory or use the gregale CLI, which streams them`);
      }
      const res = await conn.json<{ written: number; deleted: number; bytes: number }>('POST', '/files:sync', {
        query: { path: rel },
        body: await writeStream(local, plan.push),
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
      if (result.pulled.written + result.pulled.deleted > 0) {
        // The pull already changed the local tree: keep a base that records
        // it, so the next sync does not see those paths as changed on both sides.
        const pulledOnly = { ...plan, push: [] };
        const next = [...nextBase(pulledOnly, base, localIdx, remoteIdx).values()].sort((a, b) => compareBytes(a.path, b.path));
        await saveBase(stateFile, { sandbox_id: conn.sandboxId, local, remote: rel, entries: next, git_head: gitHead });
      }
      return { ...result, conflicts: err.conflicts };
    }
  }
  result.applied = true;
  const next = [...nextBase(plan, base, localIdx, remoteIdx).values()].sort((a, b) => compareBytes(a.path, b.path));
  await saveBase(stateFile, { sandbox_id: conn.sandboxId, local, remote: rel, entries: next, git_head: gitHead });
  return result;
}
