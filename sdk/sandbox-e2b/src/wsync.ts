// Workspace sync's core, ported from Gregale's pkg/wsync (ADR-20261218140941
// slice 6): the ignore rules that pick a tree's files, the manifest that
// hashes them, the three-way plan, the apply stream (a PAX-annotated gzip
// tar) and the local side of a pull. It must select, hash and plan exactly
// as the Go package does; test/fixtures/wsync-vectors.json, which that
// package writes, checks it.

import { createHash, randomUUID } from 'node:crypto';
import type { BigIntStats } from 'node:fs';
import * as fsp from 'node:fs/promises';
import * as os from 'node:os';
import * as path from 'node:path';
import { gunzipSync, gzipSync, constants as zlibConstants } from 'node:zlib';

import { canonicalSegment, findRepo, foldSegment, gitConfig, gitExcludesFile, trimPattern } from './gitignore.js';

export const STAGING_PREFIX = '.gregale-sync-';
export const DEFAULT_IGNORE = ['node_modules/', '.venv/', '__pycache__/', '.pytest_cache/', '.mypy_cache/', '.DS_Store', '.gregale-workspace'];
export const MAX_PATTERNS = 4096;
export const MAX_PATTERN_BYTES = 1024;
/** A rebased line: a pattern under its directory's (escaped) path and a globstar. */
export const MAX_LINE_BYTES = MAX_PATTERN_BYTES + 2 * 4096 + 8;
/** The whole list, sent with each manifest request. */
export const MAX_PATTERN_LIST_BYTES = 448 << 10;
export const ABSENT = '-';
export const CONFLICT_COPY_SUFFIX = '.remote-conflict';
const IGNORE_FILES = ['.gitignore', '.gregaleignore'];

export type EntryType = 'file' | 'symlink';
/** One file or link of a tree, as pkg/wsync's Entry. */
export type Entry = { path: string; type: EntryType; mode?: number; size?: number; hash: string };
export type Direction = 'both' | 'push' | 'pull';
export type ConflictPolicy = 'fail' | 'local' | 'remote' | 'keep-both';
export type Index = Map<string, Entry>;
export type Conflict = { path: string; local: string; remote: string; base: string };
/** chunks, when set, sends a put file as its chunk list (chunks.ts). */
export type Op = { kind: 'put' | 'delete'; path: string; entry?: Entry; base: string; chunks?: { hash: string; size: number }[] };
/** An empty directory to make or remove (syncdirs.ts); it follows a stream's other ops. */
export type DirOp = { kind: 'mkdir' | 'rmdir'; path: string };
/** A side's directories that hold nothing synced: true for one that holds what the sync skips. */
export type Dirs = Map<string, boolean>;
export type SyncPlan = {
  push: Op[];
  pull: Op[];
  keepBoth: string[];
  conflicts: Conflict[];
  leftLocal: string[];
  leftRemote: string[];
  inSync: number;
};

export const conflictCopy = (p: string) => p + CONFLICT_COPY_SUFFIX;
export const newIndex = (entries: Entry[]): Index => new Map(entries.map((e) => [e.path, e]));

/** Byte-order comparison, as Go sorts strings. */
export function compareBytes(a: string, b: string): number {
  return Buffer.compare(Buffer.from(a), Buffer.from(b));
}

/**
 * Windows has no executable bit. What the sandbox's file has is remembered
 * there, as Git does with core.fileMode=false, so a pulled script does not
 * look changed and lose its bit in the next push. An object, for tests.
 */
export const fileModes = { keepsExec: process.platform !== 'win32' };

/** Gives a local file's entry the executable bit this system cannot hold. */
export function recallExec(e: Entry, executable: boolean): void {
  if (!fileModes.keepsExec && e.type === 'file') e.mode = executable ? 0o755 : 0o644;
}

/**
 * recallExec for a scan. kept says which files a sync replaced here were
 * executable, by path and hash (synckeep.ts's keptExec): an undo brings them
 * back. Otherwise it is the bit both sides last agreed on; for a file never
 * synced, that of the sandbox's file at the path; and for one the sandbox does
 * not have, that of a file with these contents that is gone from here: it was
 * renamed.
 */
export function recallExecFrom(local: Index, base: Index, remote: Index, kept: Map<string, boolean>): void {
  if (fileModes.keepsExec) return;
  const executable = (e: Entry | undefined) => version(e).endsWith(':x');
  const moved = new Set([...base].filter(([p, e]) => !local.has(p) && executable(e)).map(([, e]) => e.hash));
  for (const [p, e] of local) {
    const b = base.get(p);
    const known = b?.hash === e.hash ? undefined : kept.get(`${p}\0${e.hash}`);
    const there = b ?? remote.get(p);
    recallExec(e, known ?? (there ? executable(there) : moved.has(e.hash)));
  }
}

/** What a sync compares: type, contents and the executable bit. */
export function version(e: Entry | undefined): string {
  if (!e) return ABSENT;
  let v = `${e.type[0]}:${e.hash}`;
  if (e.type === 'file' && ((e.mode ?? 0) & 0o111) !== 0) v += ':x';
  return v;
}

export function validHash(h: string): boolean {
  return /^[0-9a-f]{64}$/.test(h);
}

export function validVersion(v: string): boolean {
  if (v === ABSENT) return true;
  const m = /^([fs]):([0-9a-f]{64})(?::(x))?$/.exec(v);
  return !!m && (m[3] === undefined || m[1] === 'f');
}

/**
 * A clean, slash-separated, relative path inside the sync root (Go's fs.ValidPath and more). Line
 * breaks are refused: a fetch names its paths one per line. So is U+FFFD, which is how a name that
 * is not UTF-8 reads once decoded: the two sides would name different paths.
 */
export function validPath(p: string): boolean {
  if (p === '' || p === '.' || /[\\\0\n\r\ufffd]/.test(p)) return false;
  return p.split('/').every((s) => s !== '' && s !== '.' && s !== '..');
}

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

/** A name a sync makes for its own use (a staging directory, a git bundle on its way in), skipped at any depth. */
function isStagingName(name: string): boolean {
  if (!name.startsWith(STAGING_PREFIX)) return false;
  let rest = name.slice(STAGING_PREFIX.length);
  if (rest.startsWith('bundle-')) rest = rest.slice('bundle-'.length);
  return UUID_RE.test(rest);
}

export const hashLink = (target: string) => createHash('sha256').update(target).digest('hex');

// ---- Go's path.Match, exactly -------------------------------------------

class BadPattern extends Error {}

function scanChunk(p: string[]): { star: boolean; chunk: string[]; rest: string[] } {
  let star = false;
  while (p.length > 0 && p[0] === '*') {
    p = p.slice(1);
    star = true;
  }
  let inrange = false;
  for (let i = 0; i < p.length; i++) {
    switch (p[i]) {
      case '\\':
        if (i + 1 < p.length) i++;
        break;
      case '[':
        inrange = true;
        break;
      case ']':
        inrange = false;
        break;
      case '*':
        if (!inrange) return { star, chunk: p.slice(0, i), rest: p.slice(i) };
    }
  }
  return { star, chunk: p, rest: [] };
}

function getEsc(chunk: string[]): { r: number; rest: string[] } {
  if (chunk.length === 0 || chunk[0] === '-' || chunk[0] === ']') throw new BadPattern();
  if (chunk[0] === '\\') {
    chunk = chunk.slice(1);
    if (chunk.length === 0) throw new BadPattern();
  }
  const r = chunk[0]!.codePointAt(0)!;
  const rest = chunk.slice(1);
  if (rest.length === 0) throw new BadPattern();
  return { r, rest };
}

function matchChunk(chunk: string[], s: string[]): string[] | null {
  let failed = false;
  while (chunk.length > 0) {
    failed = failed || s.length === 0;
    switch (chunk[0]) {
      case '[': {
        let r = 0;
        if (!failed) {
          r = s[0]!.codePointAt(0)!;
          s = s.slice(1);
        }
        chunk = chunk.slice(1);
        let negated = false;
        if (chunk.length > 0 && chunk[0] === '^') {
          negated = true;
          chunk = chunk.slice(1);
        }
        let match = false;
        let nrange = 0;
        for (;;) {
          if (chunk.length > 0 && chunk[0] === ']' && nrange > 0) {
            chunk = chunk.slice(1);
            break;
          }
          const lo = getEsc(chunk);
          chunk = lo.rest;
          let hi = lo.r;
          if (chunk[0] === '-') {
            const h = getEsc(chunk.slice(1));
            hi = h.r;
            chunk = h.rest;
          }
          match = match || (lo.r <= r && r <= hi);
          nrange++;
        }
        failed = failed || match === negated;
        break;
      }
      case '?':
        if (!failed) {
          failed = s[0] === '/';
          s = s.slice(1);
        }
        chunk = chunk.slice(1);
        break;
      case '\\':
        chunk = chunk.slice(1);
        if (chunk.length === 0) throw new BadPattern();
      // falls through
      default:
        if (!failed) {
          failed = chunk[0] !== s[0];
          s = s.slice(1);
        }
        chunk = chunk.slice(1);
    }
  }
  return failed ? null : s;
}

/** Go's path.Match: '*' and '?' never cross '/'; throws BadPattern on a malformed pattern. */
export function pathMatch(pattern: string, name: string): boolean {
  let p = Array.from(pattern);
  let n = Array.from(name);
  outer: while (p.length > 0) {
    const { star, chunk, rest } = scanChunk(p);
    p = rest;
    if (star && chunk.length === 0) return !n.includes('/');
    let err: unknown;
    let t: string[] | null = null;
    try {
      t = matchChunk(chunk, n);
    } catch (e) {
      err = e;
    }
    if (t !== null && (t.length === 0 || p.length > 0)) {
      n = t;
      continue;
    }
    if (err) throw err;
    if (star) {
      for (let i = 0; i < n.length && n[i] !== '/'; i++) {
        const u = matchChunk(chunk, n.slice(i + 1));
        if (u !== null) {
          if (p.length === 0 && u.length > 0) continue;
          n = u;
          continue outer;
        }
      }
    }
    while (p.length > 0) {
      const next = scanChunk(p);
      p = next.rest;
      matchChunk(next.chunk, []);
    }
    return false;
  }
  return n.length === 0;
}

const segmentTests = new Map<string, (name: string) => boolean>();

/**
 * pathMatch for one valid pattern and many names without a '/'. Nearly every ignore pattern is a plain name or has one
 * '*', which string methods match many times faster.
 */
function segmentTest(pattern: string): (name: string) => boolean {
  let test = segmentTests.get(pattern);
  if (!test) {
    const [before, after, more] = pattern.split('*');
    if (/[?[\\]/.test(pattern) || more !== undefined) test = (name) => pathMatch(pattern, name);
    else if (after === undefined) test = (name) => name === pattern;
    else test = (name) => name.length >= before!.length + after.length && name.startsWith(before!) && name.endsWith(after);
    if (segmentTests.size >= 2 * MAX_PATTERNS) segmentTests.clear();
    segmentTests.set(pattern, test);
  }
  return test;
}

function validGlob(segment: string): boolean {
  try {
    pathMatch(segment, '');
    return true;
  } catch {
    return false;
  }
}

// ---- Ignore rules --------------------------------------------------------

type Pattern = { segments: string[]; anchored: boolean; dirOnly: boolean; negate: boolean };

function parsePattern(line: string): Pattern | null {
  line = trimPattern(line);
  if (line === '' || line.startsWith('#')) return null;
  const p: Pattern = { segments: [], anchored: false, dirOnly: false, negate: false };
  if (line.startsWith('!')) {
    p.negate = true;
    line = line.slice(1);
  } else if (line.startsWith('\\') && line.length > 1 && (line[1] === '!' || line[1] === '#')) {
    line = line.slice(1);
  }
  if (line.endsWith('/')) {
    p.dirOnly = true;
    line = line.replace(/\/+$/, '');
  }
  if (line.startsWith('/')) {
    p.anchored = true;
    line = line.replace(/^\/+/, '');
  }
  if (line === '') return null;
  if (line.includes('/')) p.anchored = true;
  p.segments = line.split('/').map(canonicalSegment);
  for (const s of p.segments) {
    if (s === '') throw new Error(`ignore pattern ${JSON.stringify(line)} has an empty path segment`);
    if (!validGlob(s)) throw new Error(`ignore pattern ${JSON.stringify(line)}: syntax error in pattern`);
  }
  return p;
}

function globSegments(parts: string[], pat: string[]): boolean {
  if (pat.length === 0) return parts.length === 0;
  if (pat[0] === '**') {
    const rest = pat.slice(1);
    if (rest.length === 0) return parts.length > 0;
    for (let skip = 0; skip <= parts.length; skip++) {
      if (globSegments(parts.slice(skip), rest)) return true;
    }
    return false;
  }
  if (parts.length === 0 || !segmentTest(pat[0]!)(parts[0]!)) return false;
  return globSegments(parts.slice(1), pat.slice(1));
}

/** Decides which paths a sync skips, with .gitignore grammar; the last matching pattern decides. */
export class Matcher {
  #patterns: Pattern[] = [];
  #raw: string[] = [];
  /** Ignore files the scan finds match in any letter case, as Git's core.ignorecase makes them. */
  fold = false;

  constructor(lines: string[] = []) {
    this.add(lines);
  }

  add(lines: string[]): void {
    if (this.#raw.length + lines.length > MAX_PATTERNS) throw new Error(`at most ${MAX_PATTERNS} ignore patterns`);
    let total = this.#raw.reduce((n, l) => n + Buffer.byteLength(l), 0);
    for (const line of lines) {
      if (Buffer.byteLength(line) > MAX_LINE_BYTES || /[\0\n\r]/.test(line)) {
        throw new Error(`an ignore pattern is at most ${MAX_LINE_BYTES} bytes on one line`);
      }
      total += Buffer.byteLength(line);
      if (total > MAX_PATTERN_LIST_BYTES) throw new Error(`the ignore patterns total more than ${MAX_PATTERN_LIST_BYTES} bytes`);
      const p = parsePattern(line);
      if (p) {
        this.#patterns.push(p);
        this.#raw.push(line);
      }
    }
  }

  /** The lines the sandbox is sent, so both sides skip the same paths. */
  get patterns(): string[] {
    return [...this.#raw];
  }

  ignored(rel: string, isDir: boolean): boolean {
    const parts = rel.split('/');
    for (let i = 0; i < parts.length; i++) {
      if (this.#ignoredOne(parts.slice(0, i + 1), i < parts.length - 1 || isDir)) return true;
    }
    return false;
  }

  ignoredEntry(rel: string, isDir: boolean): boolean {
    return this.#ignoredOne(rel.split('/'), isDir);
  }

  #ignoredOne(parts: string[], isDir: boolean): boolean {
    const name = parts[parts.length - 1]!;
    // .git in any letter case: a case-insensitive filesystem opens .GIT as .git.
    if (name.toLowerCase() === '.git' || isStagingName(name) || (parts.length === 1 && name.startsWith(STAGING_PREFIX))) return true;
    let ignored = false;
    for (const p of this.#patterns) {
      if (p.dirOnly && !isDir) continue;
      const hit = p.anchored ? globSegments(parts, p.segments) : segmentTest(p.segments[0]!)(name);
      if (hit) ignored = !p.negate;
    }
    return ignored;
  }
}

/** Tells whether a path is skipped: a Matcher, or a WalkMatcher. */
export type Ignorer = Pick<Matcher, 'ignored'>;

/**
 * Answers Matcher.ignored for many paths that come in a tree's order, as a manifest lists them: a directory's own name is
 * tested once and not again for each path beneath it. Any order gives the right answers. The matcher must not change meanwhile.
 */
export class WalkMatcher {
  /** The last path's directories tested so far, from the top; skipped says the last of them is ignored. */
  #dirs: string[] = [];
  #skipped = false;

  constructor(readonly matcher: Matcher) {}

  ignored(rel: string, isDir: boolean): boolean {
    const parents = rel.split('/').slice(0, -1);
    let same = 0;
    while (same < this.#dirs.length && same < parents.length && this.#dirs[same] === parents[same]) same++;
    if (this.#skipped && same === this.#dirs.length) return true;
    this.#skipped = false;
    while (same < parents.length) {
      this.#dirs = parents.slice(0, ++same);
      if (this.matcher.ignoredEntry(this.#dirs.join('/'), true)) return (this.#skipped = true);
    }
    this.#dirs = parents;
    return this.matcher.ignoredEntry(rel, isDir);
  }
}

/** Escapes a literal path's glob characters (app/[slug], notes[), so a rebased pattern matches it as named. */
function escapeGlob(p: string): string {
  return p.replace(/[\\*?[]/g, (c) => '\\' + c);
}

/** pkg/wsync's escapeLine: escapeGlob for the end of a line, whose blanks are trimmed. */
function escapeLine(p: string): string {
  return escapeGlob(p).replace(/[ \t]$/, (c) => `[${c}]`);
}

function rebase(dir: string, p: Pattern): string {
  dir = escapeGlob(dir);
  let body = p.segments.join('/');
  if (dir === '.' && p.anchored) body = '/' + body;
  else if (dir !== '.' && p.anchored) body = `/${dir}/${body}`;
  else if (dir !== '.') body = `/${dir}/**/${body}`;
  if (p.dirOnly) body += '/';
  if (p.negate) body = '!' + body;
  else if (body.startsWith('!') || body.startsWith('#')) body = '\\' + body;
  return body;
}

/** A pattern of a file that stands above the sync root by the segments of below. */
type FoundPattern = { pattern: Pattern; below: string[] };

/**
 * Drops the patterns that ignore the sync root, or a directory between it and
 * the repository's top, depth segments up: the user named that directory to be
 * synced. One that a later negated pattern overrules there ignores no such
 * directory and stays: with "*" and "!*\/", "*" still holds for the files in it.
 */
function keepNamed(found: FoundPattern[], depth: number): FoundPattern[] {
  const drop = new Set<number>();
  for (let up = 0; up < depth; up++) {
    for (let i = found.length - 1; i >= 0; i--) {
      const { pattern: p, below } = found[i]!;
      if (up >= below.length) continue;
      const parts = below.slice(0, below.length - up);
      if (!(p.anchored ? globSegments(parts, p.segments) : pathMatch(p.segments[0]!, parts[parts.length - 1]!))) continue;
      if (p.negate) break;
      drop.add(i);
    }
  }
  return found.filter((_, i) => !drop.has(i));
}

/** The patterns that do in the directory below what p does in the one above it. */
function beneath(p: Pattern, below: string[]): Pattern[] {
  if (below.length === 0 || !p.anchored) return [p];
  return restBeneath(p.segments, below).map((segments) => ({ ...p, segments }));
}

function restBeneath(pat: string[], dir: string[]): string[][] {
  if (pat.length === 0) return [];
  if (dir.length === 0) return [pat];
  if (pat[0] === '**') return [...restBeneath(pat, dir.slice(1)), ...restBeneath(pat.slice(1), dir)];
  return pathMatch(pat[0]!, dir[0]!) ? restBeneath(pat.slice(1), dir.slice(1)) : [];
}

/** What the found patterns do beneath the sync root, depth segments below the repository's top, as lines. */
function linesBeneath(found: FoundPattern[], depth: number): string[] {
  return keepNamed(found, depth).flatMap(({ pattern, below }) => beneath(pattern, below).map((q) => rebase('.', q)));
}

/**
 * An ignore file found in dir (root-relative, "." for the root), as
 * root-relative lines; or one above the root by the segments of below.
 */
export function parseIgnoreFile(dir: string, data: string, opts: { below?: string[]; fold?: boolean } = {}): string[] {
  const patterns = readPatterns(dir, data, opts.fold);
  const { below } = opts;
  return below ? linesBeneath(patterns.map((pattern) => ({ pattern, below })), below.length) : patterns.map((p) => rebase(dir, p));
}

function readPatterns(dir: string, data: string, fold = false): Pattern[] {
  const out: Pattern[] = [];
  const lines = data.replace(/^\ufeff/, '').split('\n');
  if (lines[lines.length - 1] === '') lines.pop();
  for (let line of lines) {
    line = line.replace(/\r+$/, '');
    if (Buffer.byteLength(line) > MAX_PATTERN_BYTES) {
      throw new Error(`${path.posix.join(dir, '.gitignore')}: an ignore line is over ${MAX_PATTERN_BYTES} bytes`);
    }
    let p: Pattern | null;
    try {
      p = parsePattern(line);
    } catch {
      continue; // git skips a line it cannot read; so does sync
    }
    if (!p) continue;
    if (fold) p.segments = p.segments.map(foldSegment);
    out.push(p);
  }
  return out;
}

/** A missing file, or one that is no regular file, adds none; one that cannot be read is an error, for it may name a secret. */
async function ignoreFilePatterns(file: string | undefined, below: string[], fold: boolean): Promise<FoundPattern[]> {
  if (file === undefined) return [];
  try {
    if (!(await fsp.stat(file)).isFile()) return [];
    return readPatterns('.', await fsp.readFile(file, 'utf8'), fold).map((pattern) => ({ pattern, below }));
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') return [];
    throw err;
  }
}

/**
 * What a sync of the local directory root skips before the scan adds the
 * nested ignore files. In a Git repository that is what Git skips there too:
 * the user's and the repository's own exclude lists and the ignore files of
 * every directory above root, up to the repository's top.
 */
export async function localMatcher(root: string): Promise<Matcher> {
  root = await fsp.realpath(root);
  const found: FoundPattern[] = [];
  const repo = await findRepo(root);
  let fold = false;
  if (repo) {
    fold = (await gitConfig(root, 'bool', 'core.ignorecase')) === 'true';
    for (const file of [await gitExcludesFile(root, repo.top), path.join(repo.gitDir, 'info', 'exclude')]) {
      found.push(...(await ignoreFilePatterns(file, repo.inside, fold)));
    }
    for (let i = 0; i < repo.inside.length; i++) {
      for (const name of IGNORE_FILES) {
        found.push(...(await ignoreFilePatterns(path.join(repo.top, ...repo.inside.slice(0, i), name), repo.inside.slice(i), fold)));
      }
    }
  }
  for (const name of IGNORE_FILES) found.push(...(await ignoreFilePatterns(path.join(root, name), [], fold)));
  const m = new Matcher([...DEFAULT_IGNORE, ...linesBeneath(found, repo?.inside.length ?? 0)]);
  m.fold = fold;
  return m;
}

// ---- Manifests -----------------------------------------------------------

/** Hashes of files whose stat has not changed, so a rescan reads only what did. */
export interface HashCache {
  get(rel: string, st: BigIntStats): string | undefined;
  put(rel: string, st: BigIntStats, hash: string): void;
}

export type ScanLimits = { maxEntries?: number; maxBytes?: number; cache?: HashCache };

/** A path a sync leaves out although no rule skips it, and why. */
export type Skipped = { path: string; reason: string };
export const SKIPPED_NAME = 'its name holds a line break or is not UTF-8';
export const SKIPPED_LINK = 'it is a link, which this Windows account may not make; turn on Developer Mode';
export const SKIPPED_UNREADABLE = 'it cannot be read';

const notPermitted = (err: unknown) => ['EACCES', 'EPERM'].includes((err as NodeJS.ErrnoException).code ?? '');

/** pkg/wsync's Unreadable: the paths a scan could not read; a directory stands for everything beneath it. */
export class Unreadable {
  readonly #paths: Set<string>;

  constructor(skipped: Skipped[]) {
    this.#paths = new Set(skipped.filter((s) => s.reason === SKIPPED_UNREADABLE).map((s) => s.path));
  }

  /** Whether p, or a directory it is in, could not be read. */
  has(p: string): boolean {
    if (this.#paths.size === 0) return false;
    for (let i = p.indexOf('/'); i >= 0; i = p.indexOf('/', i + 1)) if (this.#paths.has(p.slice(0, i))) return true;
    return this.#paths.has(p);
  }

  /**
   * Plans these paths as they were after the last sync, on both sides:
   * nothing happens to them, and the next record still has them, so that once
   * they can be read again a sync knows which side changed them. It answers
   * how many files that are.
   */
  hold(base: Index, local: Index, remote: Index): number {
    let n = 0;
    for (const [p, e] of base) {
      if (!this.has(p)) continue;
      local.set(p, e);
      remote.set(p, e);
      n++;
    }
    return n;
  }

  /** The matcher skips these paths from now on. */
  exclude(matcher: Matcher): void {
    const paths = [...this.#paths].sort(compareBytes);
    try {
      matcher.add(paths.map((p) => `/${escapeLine(p)}`));
    } catch (err) {
      throw new Error(
        `${paths.length} files or directories cannot be read, such as ${paths.slice(0, 3).join(', ')}; make them readable, or name them or their directory in .gregaleignore: ${(err as Error).message}`,
      );
    }
  }
}

const CLOSED_DIR = Symbol('a directory in which nothing can be read');

/**
 * An ignore file below the root. One that is missing or a directory is
 * skipped, as Git does. One that cannot be read is an error, as for the
 * root's: it may name a secret, which would then be sent.
 */
async function readNestedIgnore(full: string, rel: string): Promise<string | undefined | typeof CLOSED_DIR> {
  try {
    return await fsp.readFile(full, 'utf8');
  } catch (err) {
    if (!notPermitted(err)) return undefined;
    try {
      await fsp.lstat(full);
    } catch (statErr) {
      return notPermitted(statErr) ? CLOSED_DIR : undefined;
    }
    if (await fsp.stat(full).then((st) => st.isDirectory(), () => false)) return undefined;
    throw new Error(`${rel} cannot be read, and a file it names could be sent by mistake; make it readable`, { cause: err });
  }
}

/** Files hashed at once. */
const HASH_WORKERS = 8;

async function hashFile(file: string): Promise<string> {
  const h = createHash('sha256');
  const fh = await fsp.open(file, 'r');
  try {
    for await (const chunk of fh.createReadStream()) h.update(chunk as Buffer);
  } finally {
    await fh.close().catch(() => {});
  }
  return h.digest('hex');
}

/**
 * The manifest of root: every file and link the matcher keeps, links not
 * followed, sorted by path. Each directory's ignore files join the matcher
 * as the walk reaches it (the root's own come from localMatcher). dirs are the
 * directories that hold nothing synced; they count toward maxEntries. A file
 * or directory this user may not read is left out, and the matcher skips it
 * from then on: a side that only did not list it would look like it deleted it.
 */
export async function scan(root: string, matcher: Matcher, limits: ScanLimits = {}): Promise<{ entries: Entry[]; bytes: number; dirs: Dirs; skipped: Skipped[] }> {
  const skipped: Skipped[] = [];
  const entries: Entry[] = [];
  const dirs: Dirs = new Map();
  let bytes = 0;
  const pending: { e: Entry; full: string; st: BigIntStats }[] = [];
  const unreadable = (r: string, parent: string) => {
    skipped.push({ path: r, reason: SKIPPED_UNREADABLE });
    dirs.delete(r);
    if (dirs.has(parent)) dirs.set(parent, true);
  };
  const walk = async (rel: string): Promise<void> => {
    const dir = rel === '' ? root : path.join(root, ...rel.split('/'));
    let names: import('node:fs').Dirent[];
    try {
      names = await fsp.readdir(dir, { withFileTypes: true });
    } catch (err) {
      if (rel !== '' && (err as NodeJS.ErrnoException).code === 'ENOENT') return;
      if (rel === '' || !notPermitted(err)) throw err;
      unreadable(rel, path.posix.dirname(rel));
      return;
    }
    names.sort((a, b) => compareBytes(a.name, b.name));
    for (const d of names) {
      const r = rel === '' ? d.name : `${rel}/${d.name}`;
      const isDir = d.isDirectory();
      // A name with a line break could never be fetched, and one that is not UTF-8 (read here as
      // U+FFFD) names a different path on the other side: both sides skip them.
      const ignored = matcher.ignoredEntry(r, isDir);
      if (ignored || /[\n\r\ufffd]/.test(d.name)) {
        if (!ignored) skipped.push({ path: r, reason: SKIPPED_NAME });
        if (dirs.has(rel)) dirs.set(rel, true);
        continue;
      }
      if (limits.maxEntries && entries.length + pending.length + dirs.size >= limits.maxEntries) throw new Error(`the tree is over the sync limits: more than ${limits.maxEntries} files`);
      const full = path.join(dir, d.name);
      if (isDir) {
        dirs.delete(rel);
        dirs.set(r, false);
        let closed = false;
        for (const name of IGNORE_FILES) {
          const data = await readNestedIgnore(path.join(full, name), `${r}/${name}`);
          closed = data === CLOSED_DIR;
          if (closed) break;
          if (typeof data === 'string') matcher.add(parseIgnoreFile(r, data, { fold: matcher.fold }));
        }
        if (closed) unreadable(r, rel);
        else await walk(r);
        continue;
      }
      if (d.isSymbolicLink()) {
        let target: string;
        try {
          target = await readLink(full);
        } catch (err) {
          if (!notPermitted(err)) throw err;
          unreadable(r, rel);
          continue;
        }
        dirs.delete(rel);
        entries.push({ path: r, type: 'symlink', hash: hashLink(target) });
      } else if (d.isFile()) {
        let st;
        try {
          st = await fsp.lstat(full, { bigint: true });
        } catch (err) {
          if ((err as NodeJS.ErrnoException).code === 'ENOENT') continue; // removed while walking
          if (!notPermitted(err)) throw err;
          unreadable(r, rel);
          continue;
        }
        dirs.delete(rel);
        const size = Number(st.size);
        bytes += size;
        if (limits.maxBytes && bytes > limits.maxBytes) throw new Error(`the tree is over the sync limits: more than ${limits.maxBytes} bytes`);
        const e: Entry = { path: r, type: 'file', mode: Number(st.mode) & 0o777, hash: '' };
        if (size > 0) e.size = size;
        pending.push({ e, full, st });
      } else if (dirs.has(rel)) {
        dirs.set(rel, true); // a special file, which is skipped
      }
    }
  };
  await walk('');
  let next = 0;
  const worker = async () => {
    for (let f = pending[next++]; f; f = pending[next++]) {
      const known = limits.cache?.get(f.e.path, f.st);
      if (known) {
        f.e.hash = known;
        continue;
      }
      try {
        f.e.hash = await hashFile(f.full);
      } catch (err) {
        if ((err as NodeJS.ErrnoException).code === 'ENOENT') continue; // removed since the walk
        if (!notPermitted(err)) throw err;
        unreadable(f.e.path, path.posix.dirname(f.e.path));
        continue;
      }
      limits.cache?.put(f.e.path, f.st, f.e.hash);
    }
  };
  await Promise.all(Array.from({ length: HASH_WORKERS }, worker));
  for (const f of pending) if (f.e.hash) entries.push(f.e);
  entries.sort((a, b) => compareBytes(a.path, b.path));
  skipped.sort((a, b) => compareBytes(a.path, b.path));
  new Unreadable(skipped).exclude(matcher);
  return { entries, bytes, dirs, skipped };
}

/**
 * Whether an entry the sandbox's manifest lists may be planned on: a valid path the matcher keeps
 * (never .git or a staging name), naming a file or link with a valid hash. The sandbox is not
 * trusted to have applied the patterns, so a pull never writes a path a local scan would skip.
 */
export function syncableRemoteEntry(e: Entry, matcher: Ignorer): boolean {
  if (typeof e.path !== 'string' || typeof e.hash !== 'string') return false;
  if (!validPath(e.path) || !validHash(e.hash) || (e.type !== 'file' && e.type !== 'symlink')) return false;
  return !matcher.ignored(e.path, false);
}

// ---- The plan ------------------------------------------------------------

export function validPolicy(direction: string, policy: string): void {
  if (!['push', 'pull', 'both'].includes(direction)) throw new Error('direction must be push, pull or both');
  if (policy === 'keep-both') {
    if (direction !== 'both') throw new Error('onConflict keep-both needs direction both');
  } else if (!['fail', 'local', 'remote'].includes(policy)) {
    throw new Error('onConflict must be fail, local, remote or keep-both');
  }
}

function unionPaths(...indexes: Index[]): string[] {
  const seen = new Set<string>();
  for (const idx of indexes) for (const p of idx.keys()) seen.add(p);
  return [...seen].sort(compareBytes);
}

/** pkg/wsync's PlanSync: three-way against base, the last agreed manifest. */
export function planSync(base: Index, local: Index, remote: Index, direction: Direction, policy: ConflictPolicy): SyncPlan {
  const plan: SyncPlan = { push: [], pull: [], keepBoth: [], conflicts: [], leftLocal: [], leftRemote: [], inSync: 0 };
  const canPush = direction !== 'pull';
  const canPull = direction !== 'push';
  const push = (p: string, l: Entry | undefined, rv: string) =>
    plan.push.push(l ? { kind: 'put', path: p, entry: l, base: rv } : { kind: 'delete', path: p, base: rv });
  const pull = (p: string, r: Entry | undefined, lv: string) =>
    plan.pull.push(r ? { kind: 'put', path: p, entry: r, base: lv } : { kind: 'delete', path: p, base: lv });
  for (const p of unionPaths(base, local, remote)) {
    const l = local.get(p);
    const r = remote.get(p);
    const b = base.get(p);
    const lv = version(l);
    const rv = version(r);
    const bv = version(b);
    if (lv === rv) {
      if (l) plan.inSync++;
      continue;
    }
    const localChanged = lv !== bv;
    const remoteChanged = rv !== bv;
    if (!localChanged && canPull) pull(p, r, lv);
    else if (!localChanged) plan.leftRemote.push(p);
    else if (!remoteChanged && canPush) push(p, l, rv);
    else if (!remoteChanged) plan.leftLocal.push(p);
    else if (policy === 'local' && canPush) push(p, l, rv);
    else if (policy === 'local') plan.leftLocal.push(p);
    else if (policy === 'remote' && canPull) pull(p, r, lv);
    else if (policy === 'remote') plan.leftRemote.push(p);
    else if (policy === 'keep-both' && !l) pull(p, r, lv);
    else if (policy === 'keep-both' && !r) push(p, l, rv);
    else if (policy === 'keep-both' && !local.has(conflictCopy(p)) && !remote.has(conflictCopy(p))) {
      push(p, l, rv);
      plan.keepBoth.push(p);
      const copy = { ...r!, path: conflictCopy(p) };
      plan.push.push({ kind: 'put', path: copy.path, entry: copy, base: ABSENT });
    } else if (policy === 'keep-both' && !remote.has(conflictCopy(p)) && version(local.get(conflictCopy(p))) === rv) {
      // An earlier keep-both pulled the copy here and stopped before its
      // push: the copy pushes as a local addition; only the path is left.
      push(p, l, rv);
    } else plan.conflicts.push({ path: p, local: lv, remote: rv, base: bv });
  }
  return plan;
}

/** One path a sync may change: a file, or a directory with everything under it. version is the sandbox's version of the file that was reviewed. */
export type Selected = { path: string; version?: string };

/** pkg/wsync's Selection.Has. */
function picks(only: Selected[], p: string): boolean {
  const under = (q: string) => only.some((o) => o.path === '.' || q === o.path || q.startsWith(`${o.path}/`));
  return under(p) || (p.endsWith(CONFLICT_COPY_SUFFIX) && under(p.slice(0, -CONFLICT_COPY_SUFFIX.length)));
}

/** pkg/wsync's Selection.Narrow: every path not picked is as it was after the last sync, on both sides. */
export function narrow(only: Selected[] | undefined, base: Index, local: Index, remote: Index): { local: Index; remote: Index; leftOut: string[] } {
  if (!only) return { local, remote, leftOut: [] };
  const l: Index = new Map();
  const r: Index = new Map();
  const leftOut: string[] = [];
  for (const p of unionPaths(base, local, remote)) {
    const picked = picks(only, p);
    const [here, there] = picked ? [local.get(p), remote.get(p)] : [base.get(p), base.get(p)];
    if (here) l.set(p, here);
    if (there) r.set(p, there);
    if (!picked && version(local.get(p)) !== version(remote.get(p))) leftOut.push(p);
  }
  return { local: l, remote: r, leftOut };
}

/** The most files a sync loses on one side unasked (pkg/wsync's BulkDeleteMax). */
export const BULK_DELETE_MAX = 50;
/** The most of the agreed tree it loses unasked, once it loses BULK_DELETE_MIN files. */
export const BULK_DELETE_PERCENT = 25;
export const BULK_DELETE_MIN = 10;

/** One side's deletes, over the limit. */
export type BulkDelete = {
  /** push: files in the sandbox; pull: local ones. */
  side: 'push' | 'pull';
  /** Deletes whose contents the sync writes nowhere else on that side. */
  lost: number;
  /** Files both sides last agreed on. */
  of: number;
  /** Every delete planned on that side, moved files included. */
  paths: string[];
};

/** pkg/wsync's BulkDeletes: the sides whose deletes are over the limit. */
export function bulkDeletes(plan: SyncPlan, base: Index): BulkDelete[] {
  const out: BulkDelete[] = [];
  for (const side of ['pull', 'push'] as const) {
    const written = new Set(plan[side].filter((op) => op.kind === 'put').map((op) => version(op.entry)));
    const deletes = plan[side].filter((op) => op.kind === 'delete');
    const lost = deletes.filter((op) => !written.has(op.base)).length;
    if (lost > BULK_DELETE_MAX || (lost >= BULK_DELETE_MIN && lost * 100 > base.size * BULK_DELETE_PERCENT)) {
      out.push({ side, lost, of: base.size, paths: deletes.map((op) => op.path) });
    }
  }
  return out;
}

/** pkg/wsync's NextBase: what both sides agree on once the plan applied. */
export function nextBase(plan: SyncPlan, base: Index, local: Index, remote: Index): Index {
  const pushed = new Set(plan.push.map((op) => op.path));
  const pulled = new Set(plan.pull.map((op) => op.path));
  const next: Index = new Map();
  for (const p of unionPaths(base, local, remote)) {
    const l = local.get(p);
    const r = remote.get(p);
    let now: Entry | undefined;
    if (pushed.has(p) || version(l) === version(r)) now = l;
    else if (pulled.has(p)) now = r;
    else now = base.get(p);
    if (now) next.set(p, now);
  }
  for (const op of plan.push) if (op.kind === 'put' && op.entry) next.set(op.path, op.entry);
  return next;
}

// ---- The apply stream ----------------------------------------------------

const PAX_OP = 'GREGALE.sync.op';
const PAX_BASE = 'GREGALE.sync.base';
const PAX_HASH = 'GREGALE.sync.hash';
const PAX_CHUNKED = 'GREGALE.sync.chunked';
const PAX_SIZE = 'GREGALE.sync.size';
const BLOCK = 512;

function octal(buf: Buffer, off: number, len: number, value: number): void {
  buf.write(value.toString(8).padStart(len - 1, '0') + '\0', off, len, 'ascii');
}

function paxRecords(records: [string, string][]): Buffer {
  const parts: Buffer[] = [];
  for (const [k, v] of records) {
    const body = ` ${k}=${v}\n`;
    let n = Buffer.byteLength(body) + 1;
    while (String(n).length + Buffer.byteLength(body) !== n) n = String(n).length + Buffer.byteLength(body);
    parts.push(Buffer.from(String(n) + body));
  }
  return Buffer.concat(parts);
}

function header(name: string, type: string, mode: number, size: number, linkname = ''): Buffer {
  const h = Buffer.alloc(BLOCK);
  h.write(name, 0, 100, 'utf8');
  octal(h, 100, 8, mode);
  octal(h, 108, 8, 0);
  octal(h, 116, 8, 0);
  octal(h, 124, 12, size);
  octal(h, 136, 12, 0);
  h.write('        ', 148, 8, 'ascii');
  h.write(type, 156, 1, 'ascii');
  h.write(linkname, 157, 100, 'utf8');
  h.write('ustar\x0000', 257, 8, 'binary');
  let sum = 0;
  for (const b of h) sum += b;
  h.write(sum.toString(8).padStart(6, '0') + '\0 ', 148, 8, 'ascii');
  return h;
}

const pad = (n: number) => Buffer.alloc((BLOCK - (n % BLOCK)) % BLOCK);

/** Fits a name in a ustar field: its first bytes, cut on a character boundary. */
function fit(s: string, max: number): string {
  let out = '';
  for (const c of s) {
    if (Buffer.byteLength(out + c) > max) break;
    out += c;
  }
  return out;
}

/** One tar entry with its PAX records. */
function tarEntry(name: string, type: '0' | '2' | '5', mode: number, data: Buffer, records: [string, string][], linkname = ''): Buffer[] {
  const recs: [string, string][] = [...records];
  if (Buffer.byteLength(name) > 100) recs.push(['path', name]);
  if (Buffer.byteLength(linkname) > 100) recs.push(['linkpath', linkname]);
  recs.sort((a, b) => compareBytes(a[0], b[0]));
  const pax = paxRecords(recs);
  return [
    header('PaxHeaders/' + fit(path.posix.basename(name), 80), 'x', 0o644, pax.length),
    pax,
    pad(pax.length),
    header(fit(name, 100), type, mode, data.length, fit(linkname, 100)),
    data,
    pad(data.length),
  ];
}

/**
 * The push's ops as an apply stream, reading put files and links under root.
 * Each op carries its base, so the sandbox refuses a change over a newer one.
 */
export async function writeStream(root: string, ops: (Op | DirOp)[]): Promise<Buffer> {
  const parts: Buffer[] = [];
  for (const op of ops) {
    if (!('base' in op)) {
      parts.push(...tarEntry(op.path, '5', 0o755, Buffer.alloc(0), [[PAX_OP, op.kind]]));
      continue;
    }
    const records: [string, string][] = [
      [PAX_OP, op.kind],
      [PAX_BASE, op.base],
    ];
    if (op.kind === 'delete') {
      parts.push(...tarEntry(op.path, '0', 0o644, Buffer.alloc(0), records));
      continue;
    }
    const e = op.entry!;
    const full = path.join(root, ...op.path.split('/'));
    if (e.type === 'symlink') {
      const target = await readLink(full);
      if (hashLink(target) !== e.hash) throw new Error(`${op.path} changed while syncing; run the sync again`);
      parts.push(...tarEntry(op.path, '2', 0o777, Buffer.alloc(0), records, target));
      continue;
    }
    if (op.chunks) {
      const list = Buffer.from(op.chunks.map((c) => `${c.hash} ${c.size}\n`).join(''));
      records.push([PAX_HASH, e.hash], [PAX_CHUNKED, '1'], [PAX_SIZE, String(e.size ?? 0)]);
      parts.push(...tarEntry(op.path, '0', (e.mode ?? 0o644) & 0o777, list, records));
      continue;
    }
    const data = await fsp.readFile(full);
    if (data.length !== (e.size ?? 0) || createHash('sha256').update(data).digest('hex') !== e.hash) {
      throw new Error(`${op.path} changed while syncing; run the sync again`);
    }
    records.push([PAX_HASH, e.hash]);
    parts.push(...tarEntry(op.path, '0', (e.mode ?? 0o644) & 0o777, data, records));
  }
  parts.push(Buffer.alloc(BLOCK * 2));
  return gzipSync(Buffer.concat(parts), { level: zlibConstants.Z_BEST_SPEED });
}

/** One op of an apply stream. */
export type StreamOp = {
  kind: 'put' | 'delete';
  path: string;
  type?: EntryType;
  mode: number;
  size: number;
  hash?: string;
  target?: string;
  base?: string;
  force: boolean;
  data?: Buffer;
  /** A local file holding the contents, in place of data. */
  source?: string;
  /** A file sent as its chunk list; data is empty until its chunks are here. */
  chunks?: { hash: string; size: number }[];
};

/** The version an op leaves at its path. */
export function streamOpVersion(op: StreamOp): string {
  if (op.kind === 'delete') return ABSENT;
  return version({ path: op.path, type: op.type!, mode: op.mode, hash: op.type === 'symlink' ? hashLink(op.target!) : op.hash! });
}

function parseOctal(b: Buffer): number {
  const s = b.toString('ascii').replace(/\0.*$/s, '').trim();
  return s === '' ? 0 : parseInt(s, 8);
}

function cstr(b: Buffer): string {
  const i = b.indexOf(0);
  return b.subarray(0, i < 0 ? b.length : i).toString('utf8');
}

function parsePax(data: Buffer): Map<string, string> {
  const out = new Map<string, string>();
  let off = 0;
  while (off < data.length) {
    const sp = data.indexOf(0x20, off);
    if (sp < 0) throw new Error('not a valid sync stream: bad PAX record');
    const n = parseInt(data.subarray(off, sp).toString('ascii'), 10);
    if (!(n > 0) || off + n > data.length) throw new Error('not a valid sync stream: bad PAX record');
    const rec = data.subarray(sp + 1, off + n - 1).toString('utf8');
    const eq = rec.indexOf('=');
    if (eq < 0) throw new Error('not a valid sync stream: bad PAX record');
    out.set(rec.slice(0, eq), rec.slice(eq + 1));
    off += n;
  }
  return out;
}

/** Reads an apply stream (gzip tar) as pkg/wsync's StreamReader does. */
export function readStream(gz: Uint8Array, maxBytes = Number.MAX_SAFE_INTEGER): StreamOp[] {
  let tar: Buffer;
  try {
    tar = gunzipSync(gz, { maxOutputLength: Math.min(maxBytes + (64 << 20), 0x7fffffff) });
  } catch {
    throw new Error('not a valid sync stream: not gzip');
  }
  const ops: StreamOp[] = [];
  let pax = new Map<string, string>();
  let off = 0;
  let total = 0;
  const bad = (msg: string) => new Error(`not a valid sync stream: ${msg}`);
  while (off + BLOCK <= tar.length) {
    const h = tar.subarray(off, off + BLOCK);
    if (h.every((b) => b === 0)) break;
    const type = String.fromCharCode(h[156] || 0x30);
    const prefix = cstr(h.subarray(345, 500));
    const size = pax.has('size') ? Number(pax.get('size')) : parseOctal(h.subarray(124, 136));
    const data = tar.subarray(off + BLOCK, off + BLOCK + size);
    if (data.length !== size) throw bad('cut short');
    off += BLOCK + size + ((BLOCK - (size % BLOCK)) % BLOCK);
    if (type === 'x') {
      pax = parsePax(Buffer.from(data));
      continue;
    }
    if (type === 'g') continue;
    const records = pax;
    pax = new Map();
    let name = records.get('path') ?? (prefix ? `${prefix}/${cstr(h.subarray(0, 100))}` : cstr(h.subarray(0, 100)));
    if (name.startsWith('./')) name = name.slice(2);
    if (!validPath(name)) throw bad(`entry ${JSON.stringify(name)} leaves the sync root`);
    const kind = records.get(PAX_OP);
    const base = records.get(PAX_BASE);
    if (base !== undefined && !validVersion(base)) throw bad(`${name}: base ${JSON.stringify(base)} is not a version`);
    const op: StreamOp = { kind: kind as StreamOp['kind'], path: name, mode: 0, size: 0, base, force: base === undefined };
    if (kind === 'delete') {
      if (type !== '0' || size !== 0) throw bad(`${name}: a delete carries no contents`);
    } else if (kind === 'put') {
      if (type === '0') {
        op.type = 'file';
        op.size = size;
        op.mode = parseOctal(h.subarray(100, 108)) & 0o777;
        op.hash = records.get(PAX_HASH) ?? '';
        if (!validHash(op.hash)) throw bad(`${name}: a file needs its content hash`);
        if (records.get(PAX_CHUNKED) === '1') {
          op.size = Number(records.get(PAX_SIZE));
          op.chunks = parseChunkList(data);
          if (!op.chunks || op.chunks.reduce((n, c) => n + c.size, 0) !== op.size) throw bad(`${name}: a bad chunk list`);
        } else {
          op.data = Buffer.from(data);
        }
        total += op.size;
        if (total > maxBytes) throw new Error(`the changed files are over ${maxBytes} bytes; sync a smaller directory or use the gregale CLI, which streams them`);
      } else if (type === '2') {
        op.type = 'symlink';
        op.target = records.get('linkpath') ?? cstr(h.subarray(157, 257));
        if (op.target === '' || op.target.includes('\0') || Buffer.byteLength(op.target) > 4096) throw bad(`${name}: a link needs a target`);
      } else {
        throw bad(`${name}: only files and links are synced`);
      }
    } else {
      throw bad(`${name}: unknown op ${JSON.stringify(kind)}`);
    }
    ops.push(op);
  }
  return ops;
}

/** A chunked file's body: "hash size" per line. */
function parseChunkList(data: Buffer): { hash: string; size: number }[] | undefined {
  const out: { hash: string; size: number }[] = [];
  for (const line of data.toString('ascii').split('\n')) {
    if (line === '') continue;
    const m = /^([0-9a-f]{64}) ([1-9][0-9]{0,6})$/.exec(line);
    if (!m || Number(m[2]) > 256 << 10) return undefined;
    out.push({ hash: m[1]!, size: Number(m[2]) });
  }
  return out;
}

/** Chunks as a gzip tar, each entry named by its hash (pkg/wsync WriteChunks). */
export function writeChunkTar(chunks: [string, Buffer][]): Buffer {
  const parts: Buffer[] = [];
  for (const [hash, data] of chunks) parts.push(header(hash, '0', 0o600, data.length), data, pad(data.length));
  parts.push(Buffer.alloc(BLOCK * 2));
  return gzipSync(Buffer.concat(parts), { level: zlibConstants.Z_BEST_SPEED });
}

/** Reads a chunk tar; the caller checks each chunk against its hash. */
export function readChunkTar(gz: Uint8Array, maxChunks: number): [string, Buffer][] {
  const bad = () => new Error('the sandbox sent chunks that cannot be read');
  let tar: Buffer;
  try {
    tar = gunzipSync(gz, { maxOutputLength: Math.min(maxChunks * ((256 << 10) + 4 * BLOCK) + 2 * BLOCK + (1 << 20), 0x7fffffff) });
  } catch {
    throw bad();
  }
  const out: [string, Buffer][] = [];
  for (let off = 0; off + BLOCK <= tar.length; ) {
    const h = tar.subarray(off, off + BLOCK);
    if (h.every((b) => b === 0)) break;
    const name = cstr(h.subarray(0, 100));
    const size = parseOctal(h.subarray(124, 136));
    const data = tar.subarray(off + BLOCK, off + BLOCK + size);
    if (String.fromCharCode(h[156] || 0x30) !== '0' || !validHash(name) || size > 256 << 10 || data.length !== size || out.length >= maxChunks) throw bad();
    out.push([name, data]);
    off += BLOCK + size + ((BLOCK - (size % BLOCK)) % BLOCK);
  }
  return out;
}

// ---- The local side of a pull --------------------------------------------

/** A link's target with the slashes the sandbox uses: Windows stores backslashes. */
export async function readLink(full: string): Promise<string> {
  const target = await fsp.readlink(full);
  return process.platform === 'win32' ? target.replaceAll('\\', '/') : target;
}

/**
 * Makes a link to target. Windows keeps targets with backslashes, which
 * fs.symlink writes itself, and whether each is a directory.
 */
export async function makeLink(target: string, full: string, directory: boolean): Promise<void> {
  try {
    await fsp.symlink(target, full, directory ? 'dir' : 'file');
  } catch (err) {
    if (process.platform !== 'win32' || (err as NodeJS.ErrnoException).code !== 'EPERM') throw err;
    throw new Error(`${target}: this Windows account may not make links; turn on Developer Mode`, { cause: err });
  }
}

/** Whether this account may make links: on Windows it takes Developer Mode or an administrator. An object, for tests. */
export const linkRights = {
  async granted(): Promise<boolean> {
    if (process.platform !== 'win32') return true;
    const dir = await fsp.mkdtemp(path.join(os.tmpdir(), 'gregale-link-'));
    try {
      await makeLink('target', path.join(dir, 'link'), false);
      return true;
    } catch {
      return false;
    } finally {
      await fsp.rm(dir, { recursive: true, force: true });
    }
  },
};

/**
 * The links plan would make here, planned instead as they were after the last
 * sync, on both sides: for an account that may not make them.
 */
export async function holdLinks(plan: SyncPlan, base: Index, local: Index, remote: Index): Promise<string[]> {
  const pulls = plan.pull.filter((op) => op.entry?.type === 'symlink').map((op) => op.path);
  const held = [...pulls, ...plan.keepBoth.filter((p) => remote.get(p)?.type === 'symlink')].sort(compareBytes);
  if (held.length === 0 || (await linkRights.granted())) return [];
  for (const p of held) {
    const b = base.get(p);
    for (const side of [local, remote]) {
      if (b) side.set(p, b);
      else side.delete(p);
    }
  }
  return held;
}

/** Every directory above paths. */
function parentsOf(paths: Iterable<string>): Set<string> {
  const out = new Set<string>();
  for (const p of paths) for (let i = p.lastIndexOf('/'); i > 0; i = p.lastIndexOf('/', i - 1)) out.add(p.slice(0, i));
  return out;
}

/**
 * Whether the link the pull makes at dest leads to a directory, counting what
 * else the pull writes: links by target, files, and the dirs above them.
 */
async function linksToDir(root: string, dest: string, targets: Map<string, string>, files: Set<string>, dirs: Set<string>): Promise<boolean> {
  const seen = new Set<string>();
  for (let at = dest; !seen.has(at); ) {
    seen.add(at);
    const target = targets.get(at)!;
    const next = path.posix.normalize(path.posix.join(path.posix.dirname(at), target)).replace(/\/$/, '');
    if (dirs.has(next)) return true;
    if (files.has(next)) return false;
    if (!targets.has(next)) return fsp.stat(path.resolve(root, path.posix.dirname(at), target)).then((st) => st.isDirectory(), () => false);
    at = next;
  }
  return false;
}

/** What a path holds now: nothing, a directory (or special file), or a file or link. */
async function currentEntry(full: string, rel: string): Promise<Entry | 'dir' | undefined> {
  let st;
  try {
    st = await fsp.lstat(full);
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT' || (err as NodeJS.ErrnoException).code === 'ENOTDIR') return undefined;
    throw err;
  }
  if (st.isSymbolicLink()) return { path: rel, type: 'symlink', hash: hashLink(await readLink(full)) };
  if (st.isFile()) return { path: rel, type: 'file', mode: st.mode & 0o777, ...(st.size > 0 ? { size: st.size } : {}), hash: await hashFile(full) };
  return 'dir';
}

/**
 * Refuses a path whose parent directories include a link: a write must not
 * leave root. A link or file the pull deletes ends the check, as a missing
 * component does: it is gone before any put commits.
 */
export async function refuseLinkedParents(root: string, rel: string, deleted: Set<string> = new Set()): Promise<void> {
  const parts = rel.split('/').slice(0, -1);
  let at = root;
  for (const [i, part] of parts.entries()) {
    at = path.join(at, part);
    let st;
    try {
      st = await fsp.lstat(at);
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === 'ENOENT') return;
      throw err;
    }
    if (!st.isDirectory() && deleted.has(parts.slice(0, i + 1).join('/'))) return;
    if (st.isSymbolicLink()) throw new Error(`${rel} is outside the synced directory: ${part} is a link`);
  }
}

/** Removes a directory holding only (empty) directories, deepest first. */
async function removeEmptyTree(dir: string): Promise<void> {
  let entries;
  try {
    entries = await fsp.readdir(dir, { withFileTypes: true });
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === 'ENOENT') return; // pruned with the deletes
    throw err;
  }
  for (const d of entries) {
    if (!d.isDirectory()) throw new Error(`${dir} gained a file during the sync; run the sync again`);
    await removeEmptyTree(path.join(dir, d.name));
  }
  await fsp.rmdir(dir);
}

/** Every file and link under dir (root-relative, slash-separated). */
async function filesUnder(root: string, dir: string): Promise<string[]> {
  const out: string[] = [];
  for (const d of await fsp.readdir(path.join(root, ...dir.split('/')), { withFileTypes: true })) {
    const rel = `${dir}/${d.name}`;
    if (d.isDirectory()) out.push(...(await filesUnder(root, rel)));
    else out.push(rel);
  }
  return out;
}

function linkStaysInside(rel: string, target: string): boolean {
  if (target.startsWith('/') || path.win32.isAbsolute(target)) return false;
  const joined = path.posix.normalize(path.posix.join(path.posix.dirname(rel), target));
  return joined !== '..' && !joined.startsWith('../');
}

/**
 * Reports whether a link at rel reaches target through another link and
 * then climbs with "..". linkStaysInside checks the target as text, but the
 * kernel resolves ".." from where a link it passed through points, so
 * a/l1 -> ../.. and l2 -> a/l1/../.. each look inside while l2 leaves the
 * tree. Links the pull writes are themselves confined; links the tree
 * already holds count too, unless the pull deletes them.
 */
async function linkClimbsThroughLink(root: string, rel: string, target: string, links: Set<string>, deleted: Set<string>): Promise<boolean> {
  let at = path.posix.dirname(rel);
  let passed = false;
  for (const c of target.split('/')) {
    if (c === '' || c === '.') continue;
    if (c === '..') {
      if (passed) return true;
      at = path.posix.dirname(at);
      continue;
    }
    at = at === '.' ? c : `${at}/${c}`;
    if (links.has(at)) passed = true;
    else if (!deleted.has(at)) {
      try {
        if ((await fsp.lstat(path.join(root, ...at.split('/')))).isSymbolicLink()) passed = true;
      } catch {
        // missing: nothing to pass through
      }
    }
  }
  return false;
}

/**
 * The name the filesystem holds the existing rel under, which is another one
 * where letter case or the way an accent is written does not tell names apart
 * (macOS and Windows by default).
 */
async function heldName(root: string, rel: string): Promise<string> {
  let held = '';
  for (const part of rel.split('/')) {
    const name = await heldPart(path.join(root, held), part);
    held = held ? `${held}/${name}` : name;
  }
  return held;
}

const alike = (name: string) => name.normalize('NFC').toLowerCase();

/** heldName for the entry part of dir. Two entries can be one file (hard links), so the name must be alike too. */
async function heldPart(dir: string, part: string): Promise<string> {
  const names = await fsp.readdir(dir);
  if (names.includes(part)) return part;
  const want = await fsp.lstat(path.join(dir, part));
  for (const other of names) {
    if (alike(other) !== alike(part)) continue;
    const st = await fsp.lstat(path.join(dir, other)).catch(() => undefined);
    if (st && st.ino === want.ino && st.dev === want.dev) return other;
  }
  return part;
}

/**
 * Gives a directory whose files the pull moves to the same name in another
 * letter case that name. The deletes leave it when it also holds files a sync
 * skips, and the files would land in it under its old name, which the next
 * sync would take for a rename back.
 */
async function renameHeldDirs(root: string, staging: string, dests: string[], deleted: Set<string>): Promise<void> {
  const left = new Set<string>();
  for (const p of deleted) for (let i = p.lastIndexOf('/'); i > 0; i = p.lastIndexOf('/', i - 1)) left.add(p.slice(0, i));
  if (left.size === 0 || !(await caseInsensitive(staging))) return;
  const was = new Map<string, string>([['', '']]); // the name each directory seen had
  for (const dest of dests) {
    let at = '';
    for (const part of dest.split('/').slice(0, -1)) {
      const next = at ? `${at}/${part}` : part;
      if (!was.has(next)) {
        const full = path.join(root, next);
        if (!(await fsp.lstat(full).catch(() => undefined))?.isDirectory()) break;
        const held = await heldPart(path.join(root, at), part);
        const old = was.get(at) ? `${was.get(at)}/${held}` : held;
        if (held !== part && left.has(old)) await fsp.rename(path.join(root, at, held), full);
        was.set(next, old);
      }
      at = next;
    }
  }
}

/** Whether the filesystem holding dir opens a name in another letter case as the same file. */
async function caseInsensitive(dir: string): Promise<boolean> {
  const probe = path.join(dir, 'case-probe');
  await fsp.writeFile(probe, '');
  try {
    await fsp.lstat(path.join(dir, 'CASE-PROBE'));
    return true;
  } catch {
    return false;
  } finally {
    await fsp.rm(probe, { force: true });
  }
}

/** A local file or link a pull replaces or deletes, and the version it leaves there. */
export type Replaced = Entry & { now: string };

export type ApplyResult = { applied: boolean; written: number; deleted: number; bytes: number; conflicts: Conflict[] };

/**
 * Applies a fetched stream and the plan's pulled deletes to root together,
 * the way the sandbox applies a push: everything staged first, every
 * destination checked against the version the plan saw (expect, or a
 * delete's base), then the deletes, then one rename per file. Doing both at
 * once lets a file replace a directory the deletes empty, and a directory
 * replace a file they remove. want are the versions the plan expects from
 * the sandbox; anything else means it changed. preserve sees every file about
 * to be replaced or deleted once nothing else can stop the pull. An undo puts
 * back this machine's own files: force skips the destination checks, and
 * ownLinks allows links that leave the directory. makeDirs are the empty
 * directories to be made after the pull, which a link may lead to.
 */
export async function applyPull(
  root: string,
  ops: StreamOp[],
  args: {
    want: Map<string, string>;
    expect: Map<string, string>;
    rename: Map<string, string>;
    deletes?: Op[];
    preserve?: (files: Replaced[]) => Promise<void>;
    force?: boolean;
    ownLinks?: boolean;
    makeDirs?: string[];
  },
): Promise<ApplyResult> {
  const destOf = (op: StreamOp) => args.rename.get(op.path) ?? op.path;
  const targets = new Map(ops.filter((op) => op.type === 'symlink').map((op) => [destOf(op), op.target!]));
  const files = new Set(ops.filter((op) => op.type !== 'symlink').map(destOf));
  const above = parentsOf([...targets.keys(), ...files, ...(args.makeDirs ?? []).map((d) => `${d}/.`)]);
  const want = new Map(args.want);
  const deletes = args.deletes ?? [];
  const deleted = new Set(deletes.map((op) => op.path));
  const staging = path.join(root, STAGING_PREFIX + randomUUID());
  const staged: { dest: string; tmp: string; op: StreamOp }[] = [];
  const res: ApplyResult = { applied: false, written: 0, deleted: 0, bytes: 0, conflicts: [] };
  await fsp.mkdir(staging, { mode: 0o700 });
  try {
    for (const [i, op] of ops.entries()) {
      const v = want.get(op.path);
      if (v === undefined) throw new Error(`the sandbox sent ${op.path}, which was not asked for`);
      if (streamOpVersion(op) !== v) throw new Error(`${op.path}: the sandbox changed while syncing; run the sync again`);
      want.delete(op.path);
      const dest = destOf(op);
      const tmp = path.join(staging, String(i));
      if (op.type === 'symlink') {
        if (!args.ownLinks && !linkStaysInside(dest, op.target!)) throw new Error(`${dest}: the link points outside the synced directory`);
        await makeLink(op.target!, tmp, await linksToDir(root, dest, targets, files, above));
      } else {
        if (!op.data && !op.source) throw new Error(`${op.path}: its chunks did not arrive`);
        if ((op.source ? await hashFile(op.source) : createHash('sha256').update(op.data!).digest('hex')) !== op.hash) throw new Error(`${op.path} did not arrive as sent; run the sync again`);
        // Only the executable bit is synced; the rest of the sandbox's mode stays there.
        const mode = ((op.mode ?? 0) & 0o111) !== 0 ? 0o755 : 0o644;
        if (op.source) await fsp.copyFile(op.source, tmp);
        else await fsp.writeFile(tmp, op.data!, { mode });
        await fsp.chmod(tmp, mode);
        res.bytes += op.data?.length ?? op.size;
      }
      staged.push({ dest, tmp, op });
    }
    if (want.size > 0) throw new Error('the sandbox did not send every file asked for: the sandbox changed while syncing; run the sync again');
    // A path beneath another the same pull writes would be written through it, were it a link.
    const dests = new Set(staged.map((s) => s.dest));
    for (const s of staged) {
      for (let i = s.dest.lastIndexOf('/'); i > 0; i = s.dest.lastIndexOf('/', i - 1)) {
        const parent = s.dest.slice(0, i);
        if (dests.has(parent)) throw new Error(`${s.dest} is beneath ${parent}, which the same sync writes as a file or link`);
      }
    }
    // Two paths differing only in letter case land on one file where the filesystem cannot hold
    // them apart (macOS, Windows), and the next sync would push it over the sandbox's other one.
    const folded = new Map<string, string>();
    for (const s of staged) {
      for (let p = s.dest; p !== ''; p = p.includes('/') ? p.slice(0, p.lastIndexOf('/')) : '') {
        const other = folded.get(p.toLowerCase());
        if (other !== undefined && other !== p && (await caseInsensitive(staging))) {
          throw new Error(`${other} and ${p} differ only in letter case, which this filesystem cannot hold apart; rename one`);
        }
        folded.set(p.toLowerCase(), p);
      }
    }
    const links = new Set(staged.filter((s) => s.op.type === 'symlink').map((s) => s.dest));
    for (const s of staged) {
      if (!args.ownLinks && s.op.type === 'symlink' && (await linkClimbsThroughLink(root, s.dest, s.op.target!, links, deleted))) {
        throw new Error(`${s.dest}: the link climbs out of another link, which a sync does not take`);
      }
    }
    const replaced: Replaced[] = [];
    for (const op of deletes) {
      await refuseLinkedParents(root, op.path, deleted);
      const held = await currentEntry(path.join(root, ...op.path.split('/')), op.path);
      if (held && held !== 'dir') recallExec(held, op.base.endsWith(':x'));
      const cur = held === 'dir' ? held : version(held);
      if (held && held !== 'dir') replaced.push({ ...held, now: ABSENT });
      if (cur !== op.base) res.conflicts.push({ path: op.path, local: cur === 'dir' ? 'directory' : cur, remote: ABSENT, base: op.base });
    }
    const emptied: string[] = [];
    for (const s of staged) {
      await refuseLinkedParents(root, s.dest, deleted);
      let held = await currentEntry(path.join(root, ...s.dest.split('/')), s.dest);
      if (held && held !== 'dir') recallExec(held, (args.expect.get(s.dest) ?? ABSENT).endsWith(':x'));
      if (held && held !== 'dir' && !args.force && (args.expect.get(s.dest) ?? ABSENT) === ABSENT) {
        const name = await heldName(root, s.dest);
        if (name !== s.dest && !deleted.has(name)) {
          throw new Error(`${name} and ${s.dest} have names this filesystem cannot hold apart (letter case or accents); rename one`);
        }
        // A rename to another letter case: the file found here is the one
        // this pull deletes under its old name.
        if (name !== s.dest) held = undefined;
      }
      let cur = held === 'dir' ? held : version(held);
      const now = streamOpVersion(s.op);
      if (held && held !== 'dir' && cur !== now) replaced.push({ ...held, now });
      if (cur === 'dir') {
        // A directory replaced by a file: it counts as absent when the pull
        // deletes everything in it, which leaves it empty and pruned.
        if ((await filesUnder(root, s.dest)).some((f) => !deleted.has(f))) {
          throw new Error(`${s.dest} is a directory holding files the sync does not track; move them to sync the file ${s.dest}`);
        }
        emptied.push(s.dest);
        cur = ABSENT;
      }
      const exp = args.expect.get(s.dest) ?? ABSENT;
      if (!args.force && cur !== exp) res.conflicts.push({ path: s.dest, local: cur, remote: now, base: exp });
    }
    if (res.conflicts.length > 0) return res;
    await args.preserve?.(replaced);
    for (const op of deletes) {
      const full = path.join(root, ...op.path.split('/'));
      await fsp.rm(full, { force: true });
      res.deleted++;
      // Prune the directories the delete emptied, as git leaves none.
      for (let dir = path.dirname(full); dir.length > root.length && dir.startsWith(root); dir = path.dirname(dir)) {
        try {
          await fsp.rmdir(dir);
        } catch {
          break;
        }
      }
    }
    // What is left of a directory a file replaces is empty directories.
    for (const d of emptied) await removeEmptyTree(path.join(root, ...d.split('/')));
    await renameHeldDirs(root, staging, staged.map((s) => s.dest), deleted);
    for (const s of staged) {
      const full = path.join(root, ...s.dest.split('/'));
      await fsp.mkdir(path.dirname(full), { recursive: true });
      if (process.platform === 'win32') {
        // A rename there replaces no link to a directory.
        const st = await fsp.lstat(full).catch(() => undefined);
        if (st && (st.isSymbolicLink() || s.op.type === 'symlink')) await fsp.rm(full, { force: true });
      }
      await fsp.rename(s.tmp, full);
      res.written++;
    }
    res.applied = true;
    return res;
  } finally {
    await fsp.rm(staging, { recursive: true, force: true });
  }
}

/** Deletes the plan's pulled deletes, each only if the path still holds the version the plan saw. */
export async function applyDeletes(root: string, ops: Op[]): Promise<ApplyResult> {
  return applyPull(root, [], { want: new Map(), expect: new Map(), rename: new Map(), deletes: ops });
}

// ---- The base both sides agreed on --------------------------------------

/** Go's os.UserCacheDir. */
export function userCacheDir(): string {
  switch (process.platform) {
    case 'darwin':
      return path.join(os.homedir(), 'Library', 'Caches');
    case 'win32':
      if (!process.env.LocalAppData) throw new Error('%LocalAppData% is not set');
      return process.env.LocalAppData;
    default: {
      const xdg = process.env.XDG_CACHE_HOME;
      return xdg && path.isAbsolute(xdg) ? xdg : path.join(os.homedir(), '.cache');
    }
  }
}

/**
 * What syncs pushed since the last one known to have ended well, kept in the record from before each push starts. A push
 * whose answer is lost may still have been applied, or be applied later; without this the next sync would take its own
 * files for changes made in the sandbox. puts may name a path more than once, with each version sent; dirs are the empty
 * directories made or removed.
 */
export type Sending = { puts?: Entry[]; deletes?: string[]; dirs?: string[] };

/** s and what a sync is about to push. */
export function withSending(s: Sending | undefined, plan: SyncPlan, dirs: string[]): Sending {
  const key = (e: Entry) => `${e.path}\0${version(e)}`;
  const puts = new Map((s?.puts ?? []).map((e) => [key(e), e]));
  for (const { kind, entry } of plan.push) if (kind === 'put' && entry && !puts.has(key(entry))) puts.set(key(entry), entry);
  const deletes = plan.push.filter((op) => op.kind === 'delete').map((op) => op.path);
  return {
    puts: [...puts.values()],
    deletes: [...new Set([...(s?.deletes ?? []), ...deletes])],
    dirs: [...new Set([...(s?.dirs ?? []), ...dirs])],
  };
}

/**
 * Puts into base what the sandbox holds of s; what did not arrive, or changed there afterwards, keeps its old base. It
 * answers baseDirs with the directories of s as the sandbox has them now; remoteDirs is undefined when it lists none.
 */
export function landed(s: Sending | undefined, base: Index, baseDirs: string[], remote: Index, remoteDirs: Dirs | undefined): string[] {
  for (const e of s?.puts ?? []) if (remote.has(e.path) && version(remote.get(e.path)) === version(e)) base.set(e.path, e);
  for (const p of s?.deletes ?? []) if (!remote.has(p)) base.delete(p);
  if (!remoteDirs || !s?.dirs?.length) return baseDirs;
  const dirs = new Set(baseDirs);
  for (const d of s.dirs) {
    if (remoteDirs.has(d)) dirs.add(d);
    else dirs.delete(d);
  }
  return [...dirs].sort(compareBytes);
}

type BaseFile = { version: 1; sandbox_id: string; local: string; remote: string; entries: Entry[]; dirs?: string[]; git_head?: string; local_id?: string; synced_at_ms?: number; sending?: Sending; bases_from?: string };

/** The base file of one local directory and one sandbox directory, shared with the gregale CLI. */
export function basePath(stateDir: string, sandboxId: string, local: string, rel: string): string {
  const sum = createHash('sha256').update(`${sandboxId}\0${local}\0${rel}`).digest('hex');
  return path.join(stateDir, sum.slice(0, 32) + '.json');
}

/**
 * The record of a sync; syncedAt is when it was saved, in Unix milliseconds. basesFrom names the record whose kept contents
 * (Bases) this one's entries still need: the session's source, until a sync ended well and kept its own.
 */
export type Agreed = { base: Index; dirs: string[]; gitHead?: string; syncedAt?: number; sending?: Sending; basesFrom?: string };

/** The name of the record at file, for another to say it needs the contents beside it; undefined for none. */
export function recordName(file: string | undefined): string | undefined {
  return file ? path.basename(file, '.json') : undefined;
}

/** The pair's record, or undefined when it was never synced here. */
export async function loadBase(file: string, sandboxId: string, local: string, rel: string): Promise<Agreed | undefined> {
  try {
    const b = JSON.parse(await fsp.readFile(file, 'utf8')) as BaseFile;
    if (b.version !== 1 || b.sandbox_id !== sandboxId || b.local !== local || b.remote !== rel) return undefined;
    return { base: newIndex(b.entries ?? []), dirs: b.dirs ?? [], gitHead: b.git_head, syncedAt: b.synced_at_ms, sending: b.sending, basesFrom: recordName(b.bases_from) };
  } catch {
    return undefined;
  }
}

/** Saves the pair's record. local_id, by which the CLI knows a directory that was moved, is kept from the one before. */
export async function saveBase(file: string, b: Omit<BaseFile, 'version' | 'local_id' | 'synced_at_ms'>): Promise<void> {
  await fsp.mkdir(path.dirname(file), { recursive: true, mode: 0o700 });
  const tmp = path.join(path.dirname(file), `.sync-${randomUUID()}`);
  const localId = await fsp.readFile(file, 'utf8').then((s) => (JSON.parse(s) as BaseFile).local_id, () => undefined).catch(() => undefined);
  const body: BaseFile = { version: 1, ...b, ...(typeof localId === 'string' ? { local_id: localId } : {}), synced_at_ms: Date.now() };
  if (!body.git_head) delete body.git_head;
  if (!body.dirs?.length) delete body.dirs;
  if (!body.bases_from) delete body.bases_from;
  await fsp.writeFile(tmp, JSON.stringify(body), { mode: 0o600 });
  await fsp.rename(tmp, file);
}

/** A sandbox path as a /workspace-relative directory, as the CLI's --to reads it. */
export function workspaceRel(to: string | undefined): string {
  if (!to) return '.';
  let p = to;
  if (p.startsWith('/')) {
    const clean = path.posix.normalize(p).replace(/\/+$/, '') || '/';
    if (clean !== '/workspace' && !clean.startsWith('/workspace/')) throw new Error('choose a directory inside /workspace');
    p = clean.slice('/workspace'.length).replace(/^\//, '');
    if (p === '') return '.';
  }
  const clean = path.posix.normalize(p).replace(/\/+$/, '');
  if (clean === '..' || clean.startsWith('../')) throw new Error('choose a directory inside /workspace');
  return clean === '' ? '.' : clean;
}
