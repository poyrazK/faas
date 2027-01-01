// pkg/textmerge in TypeScript: merges two edited versions of a text by
// lines, against the version both started from (ADR-20261218140941 amendment
// 5). The shared vectors check that both merge alike.

/** The most lines inserted and deleted between two versions: the diff's time and memory grow with its square. */
const MAX_EDITS = 2000;

/** Lines a0 to a1 of the base become lines b0 to b1 of the edited version; ends are exclusive. */
type Hunk = { a0: number; a1: number; b0: number; b1: number };

/** Cuts text after each newline, which stays with its line. */
function splitLines(text: string): string[] {
  const lines: string[] = [];
  for (let at = 0; at < text.length; ) {
    const nl = text.indexOf('\n', at);
    const end = nl < 0 ? text.length : nl + 1;
    lines.push(text.slice(at, end));
    at = end;
  }
  return lines;
}

/** The furthest x on diagonal k after d edits, from the diagonals -d to d after d-1. */
function nextX(prev: Int32Array, d: number, k: number): number {
  if (d === 0) return 0;
  return insert(prev, d, k) ? prev[k + 1 + d]! : prev[k - 1 + d]! + 1;
}

function insert(prev: Int32Array, d: number, k: number): boolean {
  return k === -d || (k !== d && prev[k - 1 + d]! < prev[k + 1 + d]!);
}

/** The line pairs a shortest edit script (Myers) keeps, in order. */
function matches(a: string[], b: string[]): [number, number][] | undefined {
  const n = a.length;
  const m = b.length;
  const limit = Math.min(n + m, MAX_EDITS);
  const v = new Int32Array(2 * limit + 3);
  const trace: Int32Array[] = [];
  for (let d = 0; d <= limit; d++) {
    const prev = v.slice(limit + 1 - d, limit + 2 + d);
    trace.push(prev);
    for (let k = -d; k <= d; k += 2) {
      let x = nextX(prev, d, k);
      while (x < n && x - k < m && x - k >= 0 && a[x] === b[x - k]) x++;
      v[k + limit + 1] = x;
      if (x >= n && x - k >= m) return walkBack(trace, n, m);
    }
  }
  return undefined;
}

function walkBack(trace: Int32Array[], x: number, y: number): [number, number][] {
  const kept: [number, number][] = [];
  for (let d = trace.length - 1; d >= 0; d--) {
    const prev = trace[d]!;
    const k = x - y;
    const from = nextX(prev, d, k);
    while (x > from) kept.push([--x, --y]);
    if (d > 0 && insert(prev, d, k)) y--;
    else if (d > 0) x--;
  }
  return kept.reverse();
}

/** The changes from a to b, in order, with an unchanged line between any two; undefined past MAX_EDITS. */
function diff(a: string[], b: string[]): Hunk[] | undefined {
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let endA = a.length;
  let endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--;
    endB--;
  }
  const pairs = matches(a.slice(start, endA), b.slice(start, endB));
  if (!pairs) return undefined;
  const hunks: Hunk[] = [];
  let x = start;
  let y = start;
  const add = (toX: number, toY: number) => {
    if (x < toX || y < toY) hunks.push({ a0: x, a1: toX, b0: y, b1: toY });
  };
  for (const [p, q] of pairs) {
    add(start + p, start + q);
    x = start + p + 1;
    y = start + q + 1;
  }
  add(endA, endB);
  return hunks;
}

/**
 * Applies the changes local and remote each made to base. Undefined when both
 * changed the same lines or lines next to each other. The same change made on
 * both sides is made once.
 */
export function mergeText(base: string, local: string, remote: string): string | undefined {
  const b = splitLines(base);
  const l = splitLines(local);
  const r = splitLines(remote);
  const lh = diff(b, l);
  const rh = diff(b, r);
  if (!lh || !rh) return undefined;
  const out: string[] = [];
  let at = 0; // the first base line not written or replaced yet
  const apply = (h: Hunk, from: string[]) => {
    out.push(b.slice(at, h.a0).join(''), from.slice(h.b0, h.b1).join(''));
    at = h.a1;
  };
  let i = 0;
  let j = 0;
  while (i < lh.length || j < rh.length) {
    const x = lh[i];
    const y = rh[j];
    if (x && (!y || x.a1 < y.a0)) {
      apply(x, l);
      i++;
    } else if (y && (!x || y.a1 < x.a0)) {
      apply(y, r);
      j++;
    } else if (x && y && x.a0 === y.a0 && x.a1 === y.a1 && l.slice(x.b0, x.b1).join('') === r.slice(y.b0, y.b1).join('')) {
      apply(x, l);
      i++;
      j++;
    } else {
      return undefined;
    }
  }
  out.push(b.slice(at).join(''));
  return out.join('');
}
