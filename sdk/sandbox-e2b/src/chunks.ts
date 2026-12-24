// Chunked transfer for sandbox.sync (ADR-20261218140941 slice 3, amendment
// 8), a port of pkg/wsync's chunks.go. A file of CHUNK_THRESHOLD bytes or
// more travels as content-defined chunks (FastCDC), each named by its
// SHA-256, and only the chunks the other side lacks are sent: the sandbox
// looks in its chunk store and in the version being replaced, this side in
// its old copy of the file. The shared vectors check that both cut alike.

import { createHash } from 'node:crypto';
import { promises as fsp } from 'node:fs';
import path from 'node:path';
import { type Connection } from './connection.js';
import { AuthenticationError, InvalidArgumentError, NotFoundError, RateLimitError, UnsupportedError } from './errors.js';
import { type Op, type StreamOp, readChunkTar, writeChunkTar } from './wsync.js';

export const CHUNK_MIN = 16 << 10;
export const CHUNK_AVG = 64 << 10;
export const CHUNK_MAX = 256 << 10;
/** The smallest file sent as chunks. */
export const CHUNK_THRESHOLD = 256 << 10;

// The guest's limits on one request (pkg/sandboxproto).
const MAX_HASHES = 20_000;
const MAX_SOURCES = 10_000;
const MAX_CHUNKS_PER_CALL = 4096;
const BATCH_BYTES = 32 << 20;
const ATTEMPTS = 4;

export type ChunkRef = { hash: string; size: number };
/** Where a local file holds a chunk. */
type ChunkLoc = { file: string; off: number; size: number };
export type ChunkCounts = { chunks: number; transferred: number; reused: number };

// The rolling hash is 64 bits, kept as two 32-bit halves: BigInt is some 50
// times slower. The masks test its top 18 and 14 bits.
const GEAR_HI = new Int32Array(256);
const GEAR_LO = new Uint32Array(256);
{
  const M = (1n << 64n) - 1n;
  let x = 0x67726567616c65n; // "gregale"
  for (let i = 0; i < 256; i++) {
    x = (x + 0x9e3779b97f4a7c15n) & M;
    let z = x;
    z = ((z ^ (z >> 30n)) * 0xbf58476d1ce4e5b9n) & M;
    z = ((z ^ (z >> 27n)) * 0x94d049bb133111ebn) & M;
    z ^= z >> 31n;
    GEAR_HI[i] = Number(z >> 32n) | 0;
    GEAR_LO[i] = Number(z & 0xffffffffn);
  }
}
const MASK_HARD = 0xffffc000 | 0;
const MASK_EASY = 0xfffc0000 | 0;

/** The length of the next chunk of data at start. */
export function cut(data: Uint8Array, start: number, end: number): number {
  let n = end - start;
  if (n <= CHUNK_MIN) return n;
  n = Math.min(n, CHUNK_MAX);
  const normal = Math.min(CHUNK_AVG, n);
  let hi = 0;
  let lo = 0;
  for (let i = CHUNK_MIN; i < n; i++) {
    const b = data[start + i]!;
    const sum = ((lo << 1) >>> 0) + GEAR_LO[b]!;
    hi = (((hi << 1) | (lo >>> 31)) + GEAR_HI[b]! + (sum > 0xffffffff ? 1 : 0)) | 0;
    lo = sum >>> 0;
    if ((hi & (i < normal ? MASK_HARD : MASK_EASY)) === 0) return i + 1;
  }
  return n;
}

const sha256 = (data: Uint8Array) => createHash('sha256').update(data).digest('hex');

/** Cuts a file into chunks, reading it in parts, and hashes the whole of it. */
export async function chunkFile(full: string): Promise<{ refs: ChunkRef[]; hash: string }> {
  const refs: ChunkRef[] = [];
  const whole = createHash('sha256');
  const buf = Buffer.allocUnsafe(16 * CHUNK_MAX);
  const f = await fsp.open(full, 'r');
  try {
    let start = 0;
    let end = 0;
    for (let eof = false; ; ) {
      if (!eof && end - start < CHUNK_MAX) {
        buf.copyWithin(0, start, end);
        end -= start;
        start = 0;
        while (end < buf.length) {
          const { bytesRead } = await f.read(buf, end, buf.length - end);
          if (bytesRead === 0) {
            eof = true;
            break;
          }
          end += bytesRead;
        }
      }
      if (start === end) return { refs, hash: whole.digest('hex') };
      const n = cut(buf, start, end);
      const data = buf.subarray(start, start + n);
      whole.update(data);
      refs.push({ hash: sha256(data), size: n });
      start += n;
    }
  } finally {
    await f.close();
  }
}

/** Finds chunks in local files. */
class ChunkIndex {
  readonly #locs = new Map<string, ChunkLoc>();

  add(file: string, refs: ChunkRef[]): void {
    let off = 0;
    for (const r of refs) {
      if (!this.#locs.has(r.hash)) this.#locs.set(r.hash, { file, off, size: r.size });
      off += r.size;
    }
  }

  /** A chunk's bytes, or undefined when it is unknown or its file changed. */
  async read(hash: string): Promise<Buffer | undefined> {
    const loc = this.#locs.get(hash);
    if (!loc) return undefined;
    const data = Buffer.alloc(loc.size);
    try {
      const f = await fsp.open(loc.file, 'r');
      try {
        await f.read(data, 0, loc.size, loc.off);
      } finally {
        await f.close();
      }
    } catch {
      return undefined;
    }
    return sha256(data) === hash ? data : undefined;
  }
}

/** Refusals say no again; anything else (a dropped connection, a 5xx) may pass. */
function refusal(err: unknown): boolean {
  if (err instanceof RateLimitError) return false;
  return (
    err instanceof AuthenticationError ||
    err instanceof InvalidArgumentError ||
    err instanceof NotFoundError ||
    err instanceof UnsupportedError ||
    (err instanceof Error && (err.name === 'AbortError' || err.name === 'ChangedError'))
  );
}

class ChangedError extends Error {
  constructor(what: string) {
    super(`${what} changed while syncing; run the sync again`);
    this.name = 'ChangedError';
  }
}

async function withRetries(signal: AbortSignal | undefined, fn: () => Promise<void>): Promise<void> {
  for (let attempt = 1; ; attempt++) {
    try {
      return await fn();
    } catch (err) {
      if (attempt === ATTEMPTS || signal?.aborted || refusal(err)) throw err;
      await new Promise((resolve) => setTimeout(resolve, attempt * 500));
    }
  }
}

/**
 * Cuts the push's large files, setting each op's chunks, and sends the
 * chunks the sandbox lacks, so the apply stream carries only their lists.
 * What a stopped push sent stays in the sandbox's store for the next one. A
 * sandbox from before chunks gets whole files.
 */
export async function pushChunks(conn: Connection, rel: string, root: string, ops: Op[], replaces: (p: string) => boolean, signal?: AbortSignal): Promise<ChunkCounts> {
  const index = new ChunkIndex();
  const sizes = new Map<string, number>();
  const sources: string[] = [];
  for (const op of ops) {
    if (op.kind !== 'put' || op.entry?.type !== 'file' || (op.entry.size ?? 0) < CHUNK_THRESHOLD) continue;
    const full = path.join(root, ...op.path.split('/'));
    const { refs, hash } = await chunkFile(full);
    if (hash !== op.entry.hash) throw new ChangedError(op.path);
    op.chunks = refs;
    index.add(full, refs);
    for (const r of refs) sizes.set(r.hash, r.size);
    if (replaces(op.path) && sources.length < MAX_SOURCES) sources.push(op.path);
  }
  const hashes = [...sizes.keys()];
  if (hashes.length === 0) return { chunks: 0, transferred: 0, reused: 0 };
  const sent = new Set<string>();
  const send = async () => {
    const need: string[] = [];
    for (let i = 0; i < hashes.length; i += MAX_HASHES) {
      const res = await conn.json<{ missing?: string[] | null }>('POST', '/files:chunks-missing', {
        query: { path: rel },
        // The sandbox keeps what it indexed: name the sources once.
        json: { hashes: hashes.slice(i, i + MAX_HASHES), sources: i === 0 ? sources : [] },
        signal,
      });
      need.push(...(res.missing ?? []));
    }
    for (let i = 0; i < need.length; ) {
      const batch: [string, Buffer][] = [];
      for (let bytes = 0; i < need.length && batch.length < MAX_CHUNKS_PER_CALL; i++) {
        const size = sizes.get(need[i]!) ?? 0;
        if (batch.length > 0 && bytes + size > BATCH_BYTES) break;
        const data = await index.read(need[i]!);
        if (!data) throw new ChangedError('a file');
        batch.push([need[i]!, data]);
        bytes += size;
      }
      const res = await conn.call('POST', '/files:chunks-put', { query: { path: rel }, body: writeChunkTar(batch), contentType: 'application/gzip', signal });
      await res.arrayBuffer();
      for (const [h] of batch) sent.add(h);
    }
  };
  try {
    await withRetries(signal, send);
  } catch (err) {
    if (!(err instanceof UnsupportedError)) throw err;
    for (const op of ops) op.chunks = undefined;
    return { chunks: 0, transferred: 0, reused: 0 };
  }
  return { chunks: hashes.length, transferred: sent.size, reused: hashes.length - sent.size };
}

/**
 * Fills the contents of the files a chunked fetch sent as chunk lists: from
 * the local copies they replace, and from the sandbox for the rest.
 */
export async function pullChunks(conn: Connection, rel: string, root: string, ops: StreamOp[], replaces: (p: string) => boolean, signal?: AbortSignal): Promise<ChunkCounts> {
  const index = new ChunkIndex();
  const uses = new Set<string>();
  for (const op of ops) {
    if (!op.chunks) continue;
    for (const r of op.chunks) uses.add(r.hash);
    if (!replaces(op.path)) continue;
    const full = path.join(root, ...op.path.split('/'));
    try {
      if ((await fsp.lstat(full)).isFile()) index.add(full, (await chunkFile(full)).refs);
    } catch {
      // gone or unreadable: its chunks come from the sandbox
    }
  }
  if (uses.size === 0) return { chunks: 0, transferred: 0, reused: 0 };
  const have = new Map<string, Buffer>();
  for (const h of uses) {
    const data = await index.read(h);
    if (data) have.set(h, data);
  }
  const reused = have.size;
  await withRetries(signal, async () => {
    for (;;) {
      const batch = [...uses].filter((h) => !have.has(h)).slice(0, MAX_CHUNKS_PER_CALL);
      if (batch.length === 0) return;
      const res = await conn.call('POST', '/files:chunks-get', {
        query: { path: rel },
        body: new TextEncoder().encode(batch.join('\n') + '\n'),
        contentType: 'text/plain',
        accept: 'application/gzip',
        signal,
      });
      const before = have.size;
      for (const [h, data] of readChunkTar(new Uint8Array(await res.arrayBuffer()), batch.length)) {
        if (!uses.has(h)) throw new Error(`the sandbox sent chunk ${h}, which was not asked for`);
        if (sha256(data) !== h) throw new Error(`chunk ${h} did not arrive as sent`);
        have.set(h, data);
      }
      if (have.size === before) throw new Error('the sandbox sent none of the chunks asked for');
    }
  });
  for (const op of ops) {
    if (op.chunks) op.data = Buffer.concat(op.chunks.map((r) => have.get(r.hash)!));
  }
  return { chunks: uses.size, transferred: uses.size - reused, reused };
}
