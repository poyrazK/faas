// Empty directories in a sync (ADR-20261218140941 amendment 12), as
// pkg/wsync's dirs.go plans and applies them. A directory is no entry: it has
// no version to compare and none to conflict over. Each side lists the
// directories that hold nothing synced, and planDirs decides, once the files'
// plan is known, which to make and which to remove.

import { promises as fsp } from 'node:fs';
import * as path from 'node:path';
import { type Dirs, type DirOp, type Direction, type Index, type Matcher, type SyncPlan, compareBytes, conflictCopy, refuseLinkedParents, validPath, version } from './wsync.js';

/** One side: its directories, its files, and its files once the files' plan is applied. */
export type DirSide = { dirs: Dirs; files: Index; after: Index };

/** What a sync does to directories, after its files; base are the empty ones both sides then have. */
export type DirPlan = { pushMake: string[]; pushRemove: string[]; pullMake: string[]; pullRemove: string[]; base: string[] };

/** Whether a directory the sandbox lists may be planned on, as syncableRemoteEntry. */
export const syncableRemoteDir = (p: unknown, matcher: Matcher): p is string => typeof p === 'string' && validPath(p) && !matcher.ignored(p, true);

/** A plan's changes on one side, in the order they are made. */
export const dirOps = (remove: string[], make: string[]): DirOp[] => [
  ...remove.map((p): DirOp => ({ kind: 'rmdir', path: p })),
  ...make.map((p): DirOp => ({ kind: 'mkdir', path: p })),
];

/** Each side's files once the plan is applied. */
export function filesAfter(plan: SyncPlan, local: Index, remote: Index): { local: Index; remote: Index } {
  const apply = (idx: Index, ops: SyncPlan['pull']): Index => {
    const out = new Map(idx);
    for (const op of ops) {
      if (op.entry) out.set(op.path, op.entry);
      else out.delete(op.path);
    }
    return out;
  };
  const after = { local: apply(local, plan.pull), remote: apply(remote, plan.push) };
  for (const p of plan.keepBoth) after.local.set(conflictCopy(p), remote.get(p)!);
  return after;
}

const parent = (p: string) => p.slice(0, Math.max(p.lastIndexOf('/'), 0));

/** Every directory a side has: its files' parents, and dirs with theirs. */
function above(files: Index, dirs: Iterable<string> = []): Set<string> {
  const out = new Set<string>();
  const add = (p: string) => {
    for (; p !== '' && !out.has(p); p = parent(p)) out.add(p);
  };
  for (const p of files.keys()) add(parent(p));
  for (const d of dirs) add(d);
  return out;
}

/** Whether a file or link is at d or above it. */
function beneathFile(files: Index, d: string): boolean {
  for (; d !== ''; d = parent(d)) if (files.has(d)) return true;
  return false;
}

/**
 * pkg/wsync's PlanDirs: a directory made on one side is made on the other,
 * one gone from one side is removed from the other, and one that a delete of
 * its last file would remove stays where the other side still has it.
 */
export function planDirs(base: string[], baseFiles: Index, local: DirSide, remote: DirSide, direction: Direction): DirPlan {
  const [canPush, canPull] = [direction !== 'pull', direction !== 'push'];
  const inBase = above(baseFiles, base);
  const [onLocal, onRemote] = [above(local.files, local.dirs.keys()), above(remote.files, remote.dirs.keys())];
  const [filesLocal, filesRemote] = [above(local.after), above(remote.after)];
  const all = [...new Set([...base, ...local.dirs.keys(), ...remote.dirs.keys()])].sort(compareBytes);
  const plan: DirPlan = { pushMake: [], pushRemove: [], pullMake: [], pullRemove: [], base: [] };
  const [keepLocal, keepRemote] = [new Map(local.dirs), new Map(remote.dirs)];
  for (const d of all) {
    if (!inBase.has(d) || onLocal.has(d) === onRemote.has(d)) continue;
    // One that holds what the sync skips stays.
    if (canPull && local.dirs.has(d) && !filesLocal.has(d)) {
      if (!local.dirs.get(d)) plan.pullRemove.push(d);
      keepLocal.delete(d);
    } else if (canPush && remote.dirs.has(d) && !filesRemote.has(d)) {
      if (!remote.dirs.get(d)) plan.pushRemove.push(d);
      keepRemote.delete(d);
    }
  }
  // What each side has once its files are synced and its removes are made.
  const [hasLocal, hasRemote] = [above(local.after, keepLocal.keys()), above(remote.after, keepRemote.keys())];
  const agreed = new Set(base);
  for (const d of all) {
    if (canPush && keepLocal.get(d) === false && !hasRemote.has(d) && !beneathFile(remote.after, d)) {
      plan.pushMake.push(d);
      hasRemote.add(d);
    }
    if (canPull && keepRemote.get(d) === false && !hasLocal.has(d) && !beneathFile(local.after, d)) {
      plan.pullMake.push(d);
      hasLocal.add(d);
    }
    if ((hasLocal.has(d) && hasRemote.has(d)) || (agreed.has(d) && (hasLocal.has(d) || hasRemote.has(d)))) plan.base.push(d);
  }
  return plan;
}

const taken = (err: unknown) => ['EEXIST', 'ENOTDIR'].includes((err as NodeJS.ErrnoException).code ?? '');

/**
 * Removes, then makes, directories under root, passing through no link. One
 * to remove that is not empty stays, and one to make whose place is taken is
 * skipped: a later sync compares what is there then.
 */
export async function applyDirs(root: string, remove: string[], make: string[]): Promise<void> {
  const inside = async (d: string) => {
    if (!validPath(d)) throw new Error(`${JSON.stringify(d)} is not a directory inside the synced directory`);
    try {
      await refuseLinkedParents(root, d);
      return true;
    } catch {
      return false;
    }
  };
  for (const d of [...remove].reverse()) {
    if (!(await inside(d))) continue;
    try {
      // The directories it leaves empty go too, as after a deleted file.
      for (let p = d; p !== ''; p = parent(p)) await fsp.rmdir(path.join(root, ...p.split('/')));
    } catch {
      // not empty, or gone
    }
  }
  for (const d of make) {
    if (!(await inside(d))) continue;
    try {
      await fsp.mkdir(path.join(root, ...d.split('/')), { recursive: true });
    } catch (err) {
      if (!taken(err)) throw err;
    }
  }
}

/** A scan as a watch compares it: its files, and each empty directory as `path/`. */
export function treeOf(files: Index, dirs: Dirs): Map<string, string> {
  const tree = new Map([...files].map(([p, e]) => [p, version(e)]));
  for (const [d, skips] of dirs) if (!skips) tree.set(`${d}/`, 'dir');
  return tree;
}
