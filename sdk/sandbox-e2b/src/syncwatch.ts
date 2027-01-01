// sandbox.syncWatch(): sync once, then again whenever either side changes
// (ADR-20261218140941 slice 4). Local changes are found by rescanning, which
// reads only files whose size, times or inode changed; the sandbox's come
// from a passive files:watch, which is not session activity: the session
// still freezes and pauses on its idle timers, and the watch opens again once
// it runs. Each time it opens the directory is synced once, for what changed
// while nothing was listening.

import * as path from 'node:path';
import { Connection, LIVE, PLACED } from './connection.js';
import { NotFoundError, UnsupportedError } from './errors.js';
import { sseEvents } from './filesystem.js';
import { SYNC_MAX_ENTRIES, syncWorkspace, type SyncOpts, type SyncResult, type SyncState } from './sync.js';
import { HashFile, defaultStateDir } from './synckeep.js';
import { treeOf } from './syncdirs.js';
import { Matcher, newIndex, localMatcher, recallExec, scan, workspaceRel } from './wsync.js';

/** How long a burst of changes gets to settle. */
const SETTLE_MS = 300;
/** How long a failed sync, or a sandbox watch that ended or was refused, waits. */
const RETRY_MS = 15_000;

export type SyncWatchOpts = Omit<SyncOpts, 'dryRun'> & {
  /** How often the local directory is checked for changes (default 2,000 ms; a large tree is checked less often). */
  pollMs?: number;
  /**
   * Called after each sync that changed something or stopped on conflicts or
   * held deletes. A stopped one is tried again at the next change.
   */
  onSync?: (result: SyncResult) => void | Promise<void>;
  /** Called when a sync fails; it is tried again after 15 s unless the session has ended. */
  onError?: (err: unknown) => void | Promise<void>;
};

/** A running syncWatch. */
export type SyncWatch = {
  /** The first sync's result. */
  first: SyncResult;
  /** Settles when watching ends: resolved by stop(), rejected when the session has ended or a callback threw. */
  done: Promise<void>;
  /** Ends watching, once a sync under way has finished what it is writing here. */
  stop(): Promise<void>;
};

/** A wait that ends early when woken. */
class Waiter {
  #wake?: () => void;

  wake(): void {
    this.#wake?.();
  }

  async wait(ms: number): Promise<void> {
    await new Promise<void>((resolve) => {
      const timer = setTimeout(resolve, ms);
      this.#wake = () => {
        clearTimeout(timer);
        resolve();
      };
    });
    this.#wake = undefined;
  }
}

/** Syncs localDir with the workspace and keeps the two in step. */
export async function watchWorkspace(from: Connection, localDir: string, opts: SyncWatchOpts = {}): Promise<SyncWatch> {
  const { pollMs = 2_000, onSync, onError, signal, ...syncOpts } = opts;
  const abort = new AbortController();
  const local = path.resolve(localDir);
  const rel = workspaceRel(opts.to);
  // Its own connection: the caller's may be used meanwhile.
  const conn = new Connection({ api: from.api, sandboxId: from.sandboxId, envs: from.envs, readyTimeoutMs: from.readyTimeoutMs });
  const state: SyncState = { hashes: await HashFile.open(opts.stateDir ?? defaultStateDir(), local), tree: new Map(), matcher: new Matcher() };
  const once = () => syncWorkspace(conn, local, { ...syncOpts, signal: abort.signal }, state);
  const loop = new Waiter();
  const remote = new Waiter();
  const end = () => {
    abort.abort(signal?.reason);
    loop.wake();
    remote.wake();
  };
  if (signal?.aborted) end();
  signal?.addEventListener('abort', end, { once: true });

  let inCallback = false;
  const callback = async (run: () => void | Promise<void> | undefined) => {
    inCallback = true;
    try {
      await run();
    } finally {
      inCallback = false;
    }
  };
  const report = async (r: SyncResult) => {
    if (r.planned.length > 0 || r.conflicts.length > 0 || r.heldDeletes.length > 0) await callback(() => onSync?.(r));
  };
  let first: SyncResult;
  try {
    first = await once();
    await report(first);
  } catch (err) {
    signal?.removeEventListener('abort', end);
    throw err;
  }

  let remoteDue = false;
  const remoteChanged = () => {
    remoteDue = true;
    loop.wake();
  };
  let scanMs = 0;
  /** Whether the local tree differs from what the last sync left. */
  const localChanged = async (): Promise<boolean> => {
    const started = Date.now();
    try {
      const matcher = await localMatcher(local);
      state.hashes.begin();
      const { entries, dirs } = await scan(local, matcher, { maxEntries: SYNC_MAX_ENTRIES, cache: state.hashes });
      for (const e of entries) recallExec(e, state.tree.get(e.path)?.endsWith(':x') ?? false);
      const now = treeOf(newIndex(entries), dirs);
      return now.size !== state.tree.size || [...now].some(([p, v]) => state.tree.get(p) !== v);
    } catch {
      return true; // let the sync report it
    } finally {
      scanMs = Date.now() - started;
    }
  };

  const follow = async () => {
    let retryAt = 0;
    while (!abort.signal.aborted) {
      if (retryAt > 0) await loop.wait(retryAt - Date.now());
      else if (!remoteDue) await loop.wait(Math.max(pollMs, 5 * scanMs));
      if (abort.signal.aborted) return;
      if (retryAt > Date.now()) continue; // woken early: the failure has not had time to pass
      if (retryAt === 0 && !remoteDue && !(await localChanged())) continue;
      await loop.wait(SETTLE_MS);
      if (abort.signal.aborted) return;
      // Only a local change reopens the sandbox watch early: were a sync the
      // watch's own opening asked for to do it, one that keeps ending would spin.
      const reopen = retryAt === 0 && !remoteDue;
      retryAt = 0;
      remoteDue = false;
      let result: SyncResult;
      try {
        result = await once();
      } catch (err) {
        if (abort.signal.aborted) return;
        await callback(() => onError?.(err));
        if (await sessionEnded(conn)) throw err;
        retryAt = Date.now() + RETRY_MS;
        continue;
      }
      if (reopen) remote.wake(); // the sync may have resumed the session
      await report(result);
    }
  };
  const listening = watchRemote(conn, rel, state, remote, remoteChanged, abort.signal);
  const done = follow().finally(async () => {
    signal?.removeEventListener('abort', end);
    end();
    await listening;
  });
  done.catch(() => {}); // a caller that never looks at done is told by onError
  return {
    first,
    done,
    stop: async () => {
      end();
      // done waits for a callback, so one that calls stop() must not wait for it.
      if (!inCallback) await done.catch(() => {});
    },
  };
}

async function sessionEnded(conn: Connection): Promise<boolean> {
  try {
    const view = await conn.read();
    return !LIVE.has(view.state) || !!view.close_requested_at;
  } catch (err) {
    return err instanceof NotFoundError;
  }
}

/** Keeps a passive watch on the sandbox directory open while the session runs. */
async function watchRemote(from: Connection, rel: string, state: SyncState, waiter: Waiter, changed: () => void, signal: AbortSignal): Promise<void> {
  const conn = new Connection({ api: from.api, sandboxId: from.sandboxId, readyTimeoutMs: from.readyTimeoutMs });
  while (!signal.aborted) {
    try {
      const view = await conn.read({ signal });
      if (PLACED.has(view.state)) {
        const query = { path: rel, recursive: 'true', passive: 'true', timeout_ms: 0 };
        const res = await conn.call('GET', '/files:watch', { query, signal, accept: 'text/event-stream' });
        for await (const { event, data } of sseEvents(res.body as unknown as AsyncIterable<Uint8Array>)) {
          if (event === 'end' || event === 'error') break;
          const ev = data as { name?: string; is_dir?: boolean };
          const name = path.posix.normalize(ev.name ?? '.');
          // ready: nothing heard the sandbox before; dropped: any path may have changed.
          if (event !== 'change' || name === '.' || !state.matcher.ignored(name, !!ev.is_dir)) changed();
        }
      }
    } catch (err) {
      // A node or image that has no passive watch: the sandbox's changes come with each local one's sync.
      if (err instanceof UnsupportedError) return;
    }
    if (!signal.aborted) await waiter.wait(RETRY_MS);
  }
}
