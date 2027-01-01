// The record a session never synced with a directory starts from: that of the
// session it was started from (ADR-20261218140941 amendment 13), as pkg/wsync's
// inherit.go. A fork holds its source's files, so an edit made in it is an
// edit of what the source's last sync agreed on, not a conflict.

import { type Connection, type SandboxView } from './connection.js';
import { type Agreed, type Dirs, type Index, basePath, loadBase, version } from './wsync.js';

/** How far up a tree of forks a sync looks. */
const MAX_DEPTH = 16;

type Source = { id: string; at: number };

/** The session one was started from, and when its workspace was taken, on this computer's clock. */
async function sourceOf(conn: Connection, id: string, signal?: AbortSignal): Promise<Source | undefined> {
  const { value: view, clockOffsetMs } = await conn.api.controlAt<SandboxView>('GET', `/v1/sandboxes/${encodeURIComponent(id)}`, { signal });
  if (view.forked_from) return { id: view.forked_from, at: Date.parse(view.created_at) - clockOffsetMs };
  if (!view.checkpoint_id) return undefined;
  const cp = await conn.api.control<{ source_sandbox_id: string; created_at: string }>('GET', `/v1/sandbox-checkpoints/${encodeURIComponent(view.checkpoint_id)}`, { signal });
  return { id: cp.source_sandbox_id, at: Date.parse(cp.created_at) - clockOffsetMs };
}

/** The nearest record above the session, cut to what the session may take from it. */
export async function inheritBase(
  conn: Connection,
  stateDir: string,
  local: string,
  rel: string,
  remote: Index,
  remoteDirs: Dirs | undefined,
  signal?: AbortSignal,
): Promise<{ agreed: Agreed; from: string } | undefined> {
  let id = conn.sandboxId;
  for (let i = 0; i < MAX_DEPTH; i++) {
    let source: Source | undefined;
    try {
      source = await sourceOf(conn, id, signal);
    } catch {
      signal?.throwIfAborted();
      return undefined; // a session or checkpoint already gone
    }
    if (!source?.id) return undefined;
    const agreed = await loadBase(basePath(stateDir, source.id, local, rel), source.id, local, rel);
    if (agreed) {
      // Saved before the workspace was taken: the session holds all it says,
      // or edits of it.
      if (agreed.syncedAt && agreed.syncedAt <= source.at) return { agreed, from: source.id };
      // Saved later, it may name versions the session never had, and a plan
      // on it would bring the older ones back here: take only what matches.
      const base: Index = new Map([...agreed.base].filter(([p, e]) => remote.has(p) && version(remote.get(p)) === version(e)));
      return { agreed: { base, dirs: agreed.dirs.filter((d) => remoteDirs?.has(d)), sending: agreed.sending }, from: source.id };
    }
    id = source.id;
  }
  return undefined;
}
