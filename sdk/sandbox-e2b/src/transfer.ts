// sandbox.transferTo(): bring one session's file changes into another, such as
// a fork's work back into its source (ADR-20261218140941 amendment 20). The
// data plane plans and applies it, so nothing passes through this process.

import { type Connection } from './connection.js';
import { workspaceRel, type BulkDelete, type Selected } from './wsync.js';

/** Longer than the data plane takes for one transfer. */
const TRANSFER_TIMEOUT_MS = 90_000;

export type TransferOpts = {
  /** The directory to read in this sandbox, inside /workspace (default /workspace). */
  dir?: string;
  /** The directory to change in the target; dir by default. */
  toDir?: string;
  /** A path changed in both: fail (default: nothing changes), from (take this sandbox's) or to (keep the target's). What merges is merged first, unless merge is false. */
  onConflict?: 'fail' | 'from' | 'to';
  /** Take only these files or directories; with the version a dry run answered, throw if the file changed since. */
  only?: (string | Selected)[];
  /** Make deletes a transfer otherwise stops at: more than 50 files, or over a quarter of the common ones. */
  allowDeletes?: boolean;
  /** Merge a text file edited in both when the edits are on different lines (default true). */
  merge?: boolean;
  /** Report what would change without changing anything. */
  dryRun?: boolean;
  signal?: AbortSignal;
};

/** mkdir and rmdir are for empty directories; version is this sandbox's, '-' for a deleted file. */
export type TransferChange = { op: 'put' | 'delete' | 'merge' | 'mkdir' | 'rmdir'; path: string; version?: string };
/** The versions of a path in both sandboxes, and the one they last had in common. */
export type TransferConflict = { path: string; from: string; to: string; base: string };

export type TransferResult = {
  from: string;
  to: string;
  /** False on a dry run, and when conflicts or heldDeletes stopped it: nothing changed. */
  applied: boolean;
  /** The two have no starting point on record, so every file that differs is a conflict. */
  first: boolean;
  changes: TransferChange[];
  written: number;
  deleted: number;
  bytes: number;
  conflicts: TransferConflict[];
  /** Text files edited in both, whose edits were joined. */
  merged: string[];
  /** Paths changed only in the target, which it keeps. */
  kept: string[];
  /** Changed paths that only did not pick. */
  leftOut: string[];
  heldDeletes?: BulkDelete;
  /** The whole length of each list over 1,000 paths, which are cut; the keys are the API's (left_out). */
  totals?: Record<string, number>;
  /** Why the record of this transfer could not be kept. */
  note?: string;
};

type Answer = Partial<Omit<TransferResult, 'leftOut' | 'heldDeletes'>> & { from: string; to: string; left_out?: string[]; held_deletes?: BulkDelete };

export async function transfer(from: Connection, to: Connection, opts: TransferOpts = {}): Promise<TransferResult> {
  const path = workspaceRel(opts.dir);
  const res = await to.json<Answer>('POST', '/files:transfer', {
    json: {
      from: { sandbox_id: from.sandboxId, token: await from.token(), path },
      path: opts.toDir === undefined ? path : workspaceRel(opts.toDir),
      on_conflict: opts.onConflict,
      only: opts.only?.map((o) => (typeof o === 'string' ? { path: o } : { path: o.path, version: o.version })),
      allow_deletes: opts.allowDeletes,
      no_merge: opts.merge === false ? true : undefined,
      dry_run: opts.dryRun,
    },
    timeoutMs: TRANSFER_TIMEOUT_MS,
    signal: opts.signal,
  });
  const { left_out, held_deletes, ...rest } = res;
  return {
    applied: false,
    first: false,
    changes: [],
    written: 0,
    deleted: 0,
    bytes: 0,
    conflicts: [],
    merged: [],
    kept: [],
    ...rest,
    leftOut: left_out ?? [],
    heldDeletes: held_deletes,
  };
}
