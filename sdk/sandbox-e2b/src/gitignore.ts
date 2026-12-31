// Which ignore files a sync of a local directory reads, and Git's pattern
// grammar where it differs from path.Match's: a port of pkg/wsync's
// gitignore.go, which says why each rule is what it is.

import { execFile } from 'node:child_process';
import * as fsp from 'node:fs/promises';
import * as os from 'node:os';
import * as path from 'node:path';

/** The repository a directory is in: its top, the Git directory its worktrees share, and the segments from top to it. */
export type LocalRepo = { top: string; gitDir: string; inside: string[] };

/** Walks up from dir, as Git does, without needing Git. */
export async function findRepo(dir: string): Promise<LocalRepo | undefined> {
  const inside: string[] = [];
  for (let at = dir; ; ) {
    const gitDir = await gitDirOf(at);
    if (gitDir) return { top: at, gitDir, inside };
    const up = path.dirname(at);
    if (up === at) return undefined;
    inside.unshift(path.basename(at));
    at = up;
  }
}

const readText = (file: string) => fsp.readFile(file, 'utf8').then((s) => s.trim(), () => undefined);

async function gitDirOf(dir: string): Promise<string | undefined> {
  let gitDir = path.join(dir, '.git');
  const link = await readText(gitDir);
  if (link !== undefined) {
    if (!link.startsWith('gitdir:')) return undefined;
    gitDir = path.resolve(dir, link.slice('gitdir:'.length).trim());
  }
  if (!(await fsp.stat(path.join(gitDir, 'HEAD')).catch(() => undefined))) return undefined;
  const common = await readText(path.join(gitDir, 'commondir'));
  return common === undefined ? gitDir : path.resolve(gitDir, common);
}

/** One Git setting, or undefined when it is not set. */
export function gitConfig(dir: string, kind: string, key: string): Promise<string | undefined> {
  return new Promise((resolve) => {
    execFile('git', ['config', `--type=${kind}`, '--get', key], { cwd: dir, timeout: 10_000 }, (err, stdout) => resolve(err ? undefined : stdout.replace(/\n$/, '')));
  });
}

/** The user's own ignore file. A setting that is empty names none, as in Git. */
export async function gitExcludesFile(dir: string, top: string): Promise<string | undefined> {
  const file = await gitConfig(dir, 'path', 'core.excludesFile');
  if (file !== undefined) return file === '' ? undefined : path.resolve(top, file);
  return path.join(process.env.XDG_CONFIG_HOME || path.join(os.homedir(), '.config'), 'git', 'ignore');
}

/** Drops the blanks a line ends with; a last space written "\ " becomes "[ ]". */
export function trimPattern(line: string): string {
  const cut = line.replace(/[ \t]+$/, '');
  const escapes = cut.length - cut.replace(/\\+$/, '').length;
  if (escapes % 2 === 0 || cut.length === line.length || line[cut.length] !== ' ') return cut;
  return cut.slice(0, -1) + '[ ]';
}

/** A pattern's segment, which may use Git's grammar, in path.Match's. */
export function canonicalSegment(s: string): string {
  let out = '';
  for (let i = 0; i < s.length; i++) {
    if (s[i] === '\\') {
      out += s.slice(i, i + 2);
      i++;
    } else if (s[i] === '[') {
      const end = classEnd(s, i);
      if (end < 0) return s; // not a pattern: the caller refuses it
      out += canonicalClass(s.slice(i + 1, end));
      i = end;
    } else out += s[i];
  }
  return out;
}

function classEnd(s: string, i: number): number {
  i++;
  if (s[i] === '!' || s[i] === '^') i++;
  for (let first = true; i < s.length; i++) {
    if (s[i] === '\\') i++;
    else if (s[i] === ']' && !first) return i;
    first = false;
  }
  return -1;
}

function canonicalClass(inner: string): string {
  let out = '[';
  if (inner[0] === '!' || inner[0] === '^') {
    out = '[^';
    inner = inner.slice(1);
  }
  for (let i = 0; i < inner.length; i++) {
    const c = inner[i]!;
    if (c === '\\' && i + 1 < inner.length) {
      out += inner.slice(i, i + 2);
      i++;
    } else if (c === ']' || (c === '-' && (i === 0 || i === inner.length - 1))) out += '\\' + c;
    else out += c;
  }
  return out + ']';
}

/** Makes a canonical segment match its ASCII letters in either case. */
export function foldSegment(s: string): string {
  let out = '';
  let inClass = false;
  for (let i = 0; i < s.length; ) {
    if (inClass) {
      const [lo, afterLo] = patternChar(s, i);
      let [hi, next] = [lo, afterLo];
      if (s[next] === '-') [hi, next] = patternChar(s, next + 1);
      out += s.slice(i, next);
      const [a, b] = [otherCase(lo), otherCase(hi)];
      if (a && b && lo < 'a' === hi < 'a') out += hi === lo ? a : `${a}-${b}`;
      i = next;
      if (s[i] === ']') {
        out += ']';
        inClass = false;
        i++;
      }
    } else if (s[i] === '[') {
      inClass = true;
      out += s[i++];
      if (s[i] === '^') out += s[i++];
    } else {
      const [c, next] = patternChar(s, i);
      const other = otherCase(c);
      out += other ? `[${c}${other}]` : s.slice(i, next);
      i = next;
    }
  }
  return out;
}

function patternChar(s: string, i: number): [string, number] {
  return s[i] === '\\' && i + 1 < s.length ? [s[i + 1]!, i + 2] : [s[i] ?? '', i + 1];
}

function otherCase(c: string): string {
  if (/^[a-z]$/.test(c)) return c.toUpperCase();
  return /^[A-Z]$/.test(c) ? c.toLowerCase() : '';
}
