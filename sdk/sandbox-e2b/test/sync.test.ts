// adr: 20261218140941 — sandbox workspace sync in the SDK: the TypeScript
// port of pkg/wsync replays the Go vectors (ignore grammar, versions, plans,
// scans, apply streams), its push stream is read by Go, and Sandbox.sync
// runs a two-way sync against a fake data plane, stopping on conflicts.

import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, promises as fsp, readFileSync, statSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { gunzipSync, gzipSync } from 'node:zlib';
import { clockOffset } from '../src/api.js';
import { Sandbox, SyncConflictError, type SyncOpts, keptSyncs, undoSync } from '../src/index.js';
import { CHUNK_MAX, CHUNK_THRESHOLD, chunkFile } from '../src/chunks.js';
import { Bases, HashFile } from '../src/synckeep.js';
import { mergeText } from '../src/textmerge.js';
import { type DirSide, applyDirs, planDirs } from '../src/syncdirs.js';
import * as w from '../src/wsync.js';

const FIXTURES = path.join(process.cwd(), 'test', 'fixtures');
const V = JSON.parse(readFileSync(path.join(FIXTURES, 'wsync-vectors.json'), 'utf8'));

type VOp = { kind: string; path: string; base: string; version?: string };
type VStreamOp = { kind: string; path: string; type?: string; mode?: number; hash?: string; target?: string; content?: string; base?: string; force?: boolean };

const opJSON = (op: w.Op): VOp => ({ kind: op.kind, path: op.path, base: op.base, ...(op.kind === 'put' ? { version: w.version(op.entry) } : {}) });
const entriesOf = (idx: w.Index) => [...idx.values()].sort((a, b) => w.compareBytes(a.path, b.path));
const clean = (e: w.Entry) => ({ path: e.path, type: e.type, ...(e.mode ? { mode: e.mode } : {}), ...(e.size ? { size: e.size } : {}), hash: e.hash });

function streamOpJSON(op: w.StreamOp): VStreamOp {
  const o: VStreamOp = { kind: op.kind, path: op.path };
  if (op.type) o.type = op.type;
  if (op.mode) o.mode = op.mode;
  if (op.hash) o.hash = op.hash;
  if (op.target) o.target = op.target;
  if (op.data && op.data.length > 0) o.content = op.data.toString('utf8');
  if (op.base) o.base = op.base;
  if (op.force) o.force = true;
  return o;
}

async function tmpdir(): Promise<string> {
  return await fsp.mkdtemp(path.join(os.tmpdir(), 'wsync-'));
}

test('the defaults and staging prefix match pkg/wsync', () => {
  assert.deepEqual(w.DEFAULT_IGNORE, V.default_ignore);
  assert.equal(w.STAGING_PREFIX, V.staging_prefix);
});

test('ignore patterns match the way pkg/wsync matches them', () => {
  for (const set of V.ignore) {
    const m = new w.Matcher(set.patterns);
    for (const c of set.cases) assert.equal(m.ignored(c.path, c.dir), c.ignored, `${JSON.stringify(set.patterns)} ${c.path} dir=${c.dir}`);
  }
});

test('nested ignore files rebase as pkg/wsync rebases them', () => {
  for (const f of V.ignore_files) assert.deepEqual(w.parseIgnoreFile(f.dir, f.data, { below: f.below, fold: f.fold }), f.lines, `${f.dir}: ${JSON.stringify(f.data)}`);
});

test('versions match pkg/wsync', () => {
  for (const v of V.versions) assert.equal(w.version(v.entry), v.version);
  assert.equal(w.version(undefined), w.ABSENT);
});

test('every plan and next base matches pkg/wsync', () => {
  for (const [i, p] of (V.plans as any[]).entries()) {
    const base = w.newIndex(p.base);
    const local = w.newIndex(p.local);
    const remote = w.newIndex(p.remote);
    const plan = w.planSync(base, local, remote, p.direction, p.policy);
    const got = {
      push: plan.push.map(opJSON),
      pull: plan.pull.map(opJSON),
      keep_both: plan.keepBoth,
      conflicts: plan.conflicts,
      left_local: plan.leftLocal,
      left_remote: plan.leftRemote,
      in_sync: plan.inSync,
    };
    assert.deepEqual(got, p.plan, `plan ${i} (${p.direction}/${p.policy})`);
    assert.deepEqual(entriesOf(w.nextBase(plan, base, local, remote)).map(clean), p.next_base.map(clean), `next base ${i}`);
    assert.deepEqual(w.bulkDeletes(plan, base), p.bulk_deletes ?? [], `bulk deletes ${i}`);
  }
});

test('a scan sees the tree pkg/wsync saw', async () => {
  const dir = await tmpdir();
  try {
    for (const f of V.scan.files) {
      const full = path.join(dir, f.path);
      await fsp.mkdir(path.dirname(full), { recursive: true });
      await fsp.writeFile(full, f.content);
      await fsp.chmod(full, f.exec ? 0o755 : 0o644);
    }
    for (const l of V.scan.links) await fsp.symlink(l.target, path.join(dir, l.path));
    const m = await w.localMatcher(dir);
    const res = await w.scan(dir, m);
    const seen = (e: w.Entry) => clean(w.fileModes.keepsExec ? e : { ...e, mode: 0 });
    assert.deepEqual(res.entries.map(seen), V.scan.entries.map(seen));
    assert.deepEqual(m.patterns, V.scan.patterns);
  } finally {
    await fsp.rm(dir, { recursive: true, force: true });
  }
});

test('a directory in a Git repository skips what Git skips there', async () => {
  const saved = { ...process.env };
  const home = await tmpdir();
  Object.assign(process.env, { GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_SYSTEM: '/dev/null', XDG_CONFIG_HOME: home });
  try {
    for (const [i, c] of (V.local as any[]).entries()) {
      const top = path.join(home, `repo${i}`);
      await fsp.mkdir(top);
      const git = (...args: string[]) => execFileSync('git', args, { cwd: top });
      git('init', '-q');
      for (const [k, v] of Object.entries({ 'core.ignorecase': 'false', ...c.config })) git('config', k, v as string);
      for (const [name, data] of Object.entries(c.files)) {
        await fsp.mkdir(path.dirname(path.join(top, name)), { recursive: true });
        await fsp.writeFile(path.join(top, name), data as string);
      }
      const dir = path.join(top, c.dir);
      const res = await w.scan(dir, await w.localMatcher(dir));
      assert.deepEqual(res.entries.map((e) => e.path), c.synced, c.name);
    }
  } finally {
    process.env = saved;
    await fsp.rm(home, { recursive: true, force: true });
  }
});

test('a rename that changes only letter case or an accent applies', async () => {
  for (const [from, to] of [['Foo.txt', 'foo.txt'], ['Src/a', 'src/a'], ['caf\u00e9', 'cafe\u0301']]) {
    const dir = await tmpdir();
    try {
      await fsp.mkdir(path.dirname(path.join(dir, from!)), { recursive: true });
      await fsp.writeFile(path.join(dir, from!), 'one');
      const [was] = (await w.scan(dir, new w.Matcher([]))).entries;
      const data = Buffer.from('two');
      const op: w.StreamOp = { kind: 'put', path: to!, type: 'file', mode: 0o644, size: 3, force: false, hash: createHash('sha256').update(data).digest('hex'), data };
      const want = new Map([[to!, `f:${op.hash}`]]);
      const pull = (deletes: w.Op[]) => w.applyPull(dir, [op], { want, expect: new Map([[to!, w.ABSENT]]), rename: new Map(), deletes });
      if (existsSync(path.join(dir, to!))) await assert.rejects(pull([]), /cannot hold apart/);
      const res = await pull([{ kind: 'delete', path: from!, base: w.version(was) }]);
      assert.equal(res.applied, true, JSON.stringify(res));
      assert.deepEqual((await w.scan(dir, new w.Matcher([]))).entries.map((e) => [e.path, e.hash]), [[to, op.hash]]);
    } finally {
      await fsp.rm(dir, { recursive: true, force: true });
    }
  }
});

test('a renamed directory that also holds an ignored file takes its new name', async () => {
  const dir = await tmpdir();
  try {
    await fsp.mkdir(path.join(dir, 'Docs', 'Sub'), { recursive: true });
    await fsp.writeFile(path.join(dir, 'Docs', 'Sub', 'a'), 'one');
    await fsp.writeFile(path.join(dir, 'Docs', 'Sub', '.DS_Store'), '');
    const skip = new w.Matcher(['.DS_Store']);
    const [was] = (await w.scan(dir, skip)).entries;
    const data = Buffer.from('two');
    const op: w.StreamOp = { kind: 'put', path: 'docs/sub/b', type: 'file', mode: 0o644, size: 3, force: false, hash: createHash('sha256').update(data).digest('hex'), data };
    await w.applyPull(dir, [op], { want: new Map([[op.path, `f:${op.hash}`]]), expect: new Map(), rename: new Map(), deletes: [{ kind: 'delete', path: 'Docs/Sub/a', base: w.version(was) }] });
    assert.deepEqual((await w.scan(dir, skip)).entries.map((e) => e.path), ['docs/sub/b']);
  } finally {
    await fsp.rm(dir, { recursive: true, force: true });
  }
});

test('a rename to another letter case works beside a hard link', async () => {
  for (const other of ['a', 'b', 'zed.txt', '1']) {
    const dir = await tmpdir();
    try {
      await fsp.writeFile(path.join(dir, 'Foo.txt'), 'one');
      await fsp.link(path.join(dir, 'Foo.txt'), path.join(dir, other));
      const was = (await w.scan(dir, new w.Matcher([]))).entries.find((e) => e.path === 'Foo.txt');
      const data = Buffer.from('two');
      const op: w.StreamOp = { kind: 'put', path: 'foo.txt', type: 'file', mode: 0o644, size: 3, force: false, hash: createHash('sha256').update(data).digest('hex'), data };
      const res = await w.applyPull(dir, [op], { want: new Map([[op.path, `f:${op.hash}`]]), expect: new Map(), rename: new Map(), deletes: [{ kind: 'delete', path: 'Foo.txt', base: w.version(was) }] });
      assert.equal(res.applied, true);
    } finally {
      await fsp.rm(dir, { recursive: true, force: true });
    }
  }
});

test("a record keeps the CLI's local_id", async () => {
  const dir = await tmpdir();
  try {
    const file = path.join(dir, 'r.json');
    const record = { sandbox_id: 's', local: '/l', remote: '.', entries: [] };
    await w.saveBase(file, record);
    assert.equal('local_id' in JSON.parse(await fsp.readFile(file, 'utf8')), false);
    await fsp.writeFile(file, JSON.stringify({ version: 1, ...record, local_id: 'd1' }));
    await w.saveBase(file, record);
    assert.equal(JSON.parse(await fsp.readFile(file, 'utf8')).local_id, 'd1');
  } finally {
    await fsp.rm(dir, { recursive: true, force: true });
  }
});

test('an empty core.excludesFile names no file', async () => {
  const saved = { ...process.env };
  const home = await tmpdir();
  Object.assign(process.env, { GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_SYSTEM: '/dev/null', XDG_CONFIG_HOME: home });
  try {
    const top = path.join(home, 'repo');
    await fsp.mkdir(path.join(home, 'git'));
    await fsp.writeFile(path.join(home, 'git', 'ignore'), '*.foo\n');
    await fsp.mkdir(top);
    execFileSync('git', ['init', '-q'], { cwd: top });
    assert.equal((await w.localMatcher(top)).ignored('a.foo', false), true);
    execFileSync('git', ['config', 'core.excludesFile', ''], { cwd: top });
    assert.equal((await w.localMatcher(top)).ignored('a.foo', false), false);
  } finally {
    process.env = saved;
    await fsp.rm(home, { recursive: true, force: true });
  }
});

test('a fetch stream pkg/wsync wrote reads as its ops', () => {
  const ops = w.readStream(Buffer.from(V.fetch.stream, 'base64'));
  assert.deepEqual(ops.map(streamOpJSON), V.fetch.ops);
});

test('files are cut into the chunks pkg/wsync cuts', async () => {
  const v = V.chunks as { seeds: number; zeros: number; sha256: string; chunks: { Hash: string; Size: number }[] };
  const dir = await tmpdir();
  try {
    const parts = Array.from({ length: v.seeds }, (_, i) => createHash('sha256').update(String(i)).digest());
    await fsp.writeFile(path.join(dir, 'f'), Buffer.concat([...parts, Buffer.alloc(v.zeros)]));
    const { refs, hash } = await chunkFile(path.join(dir, 'f'));
    assert.equal(hash, v.sha256);
    assert.deepEqual(refs, v.chunks.map((c) => ({ hash: c.Hash, size: c.Size })));
  } finally {
    await fsp.rm(dir, { recursive: true, force: true });
  }
});

test('the push stream this SDK writes reads back as its ops, and Go reads the fixture', async () => {
  const dir = await tmpdir();
  try {
    const long = `${'d'.repeat(60)}/${'e'.repeat(60)}/long.txt`;
    const files: Record<string, [string, number]> = { 'a.txt': ['alpha', 0o644], 'run.sh': ['#!/bin/sh\n', 0o755], [long]: ['long', 0o644], empty: ['', 0o644] };
    for (const [p, [c, mode]] of Object.entries(files)) {
      await fsp.mkdir(path.dirname(path.join(dir, p)), { recursive: true });
      await fsp.writeFile(path.join(dir, p), c);
      await fsp.chmod(path.join(dir, p), mode);
    }
    await fsp.symlink('a.txt', path.join(dir, 'link'));
    const scanned = w.newIndex((await w.scan(dir, new w.Matcher())).entries);
    for (const [p, [, mode]] of Object.entries(files)) scanned.get(p)!.mode = mode; // Windows has none
    const old = 'f:' + '1'.repeat(64);
    const ops: w.Op[] = [
      { kind: 'put', path: 'a.txt', entry: scanned.get('a.txt'), base: old },
      { kind: 'put', path: 'empty', entry: scanned.get('empty'), base: w.ABSENT },
      { kind: 'put', path: 'link', entry: scanned.get('link'), base: w.ABSENT },
      { kind: 'put', path: long, entry: scanned.get(long), base: w.ABSENT },
      { kind: 'put', path: 'run.sh', entry: scanned.get('run.sh'), base: w.ABSENT },
      { kind: 'delete', path: 'gone.txt', base: old },
    ];
    const stream = await w.writeStream(dir, ops);
    const want: VStreamOp[] = [
      { kind: 'put', path: 'a.txt', type: 'file', mode: 0o644, hash: sha('alpha'), content: 'alpha', base: old },
      { kind: 'put', path: 'empty', type: 'file', mode: 0o644, hash: sha(''), base: w.ABSENT },
      { kind: 'put', path: 'link', type: 'symlink', target: 'a.txt', base: w.ABSENT },
      { kind: 'put', path: long, type: 'file', mode: 0o644, hash: sha('long'), content: 'long', base: w.ABSENT },
      { kind: 'put', path: 'run.sh', type: 'file', mode: 0o755, hash: sha('#!/bin/sh\n'), content: '#!/bin/sh\n', base: w.ABSENT },
      { kind: 'delete', path: 'gone.txt', base: old },
    ];
    assert.deepEqual(w.readStream(stream).map(streamOpJSON), want);
    const dirOps: w.DirOp[] = [
      { kind: 'rmdir', path: 'old' },
      { kind: 'mkdir', path: long.slice(0, 121) },
    ];
    const dirs = { stream: (await w.writeStream(dir, dirOps)).toString('base64'), ops: dirOps };
    const fixture = path.join(FIXTURES, 'wsync-push-stream.json');
    if (process.env.UPDATE_WSYNC_FIXTURES === '1') writeFileSync(fixture, JSON.stringify({ stream: stream.toString('base64'), ops: want, dirs }) + '\n');
    const saved = JSON.parse(readFileSync(fixture, 'utf8'));
    assert.deepEqual(saved.dirs.ops, dirOps);
    assert.deepEqual(gunzipSync(Buffer.from(saved.dirs.stream, 'base64')), gunzipSync(Buffer.from(dirs.stream, 'base64')));
    assert.deepEqual(saved.ops, want, 'wsync-push-stream.json is stale: rerun with UPDATE_WSYNC_FIXTURES=1');
    assert.deepEqual(w.readStream(Buffer.from(saved.stream, 'base64')).map(streamOpJSON), want);
  } finally {
    await fsp.rm(dir, { recursive: true, force: true });
  }
});

test('a stream path that leaves the directory is refused', async () => {
  assert.equal(w.validPath('../x'), false);
  assert.equal(w.validPath('a//b'), false);
  assert.equal(w.validPath('.gregale-sync-x/y'), true);
  assert.equal(w.validPath('a/b'), true);
});

const sha = (s: string) => createHash('sha256').update(s).digest('hex');

// ---- Sandbox.sync against a fake data plane ---------------------------------

const API = 'https://api.gregale.test';
const ID = '0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10';

/** A session whose /workspace is a real directory, applying pushes the way guest-init does. */
/** Takes the directory entries out of a push stream; readStream, which pulls read with, refuses them. */
function takeDirs(gz: Uint8Array): { rest: Buffer; remove: string[]; make: string[] } {
  const tar = gunzipSync(gz);
  const out = { rest: Buffer.alloc(0), remove: [] as string[], make: [] as string[] };
  const keep: Buffer[] = [];
  let pax: Buffer | undefined;
  for (let off = 0; off + 512 <= tar.length; ) {
    const h = tar.subarray(off, off + 512);
    const size = parseInt(h.subarray(124, 136).toString('ascii'), 8) || 0;
    const end = off + 512 + Math.ceil(size / 512) * 512;
    const block = tar.subarray(off, end);
    off = end;
    if (h[156] === 0x78) {
      pax = block;
      continue;
    }
    if (h[156] === 0x35) {
      const records = pax!.subarray(512).toString('utf8');
      assert.ok(!records.includes('GREGALE.sync.base'));
      (records.includes('GREGALE.sync.op=rmdir') ? out.remove : out.make).push(h.subarray(0, h.indexOf(0)).toString('utf8'));
    } else {
      keep.push(...(pax ? [pax] : []), block);
    }
    pax = undefined;
  }
  out.rest = gzipSync(Buffer.concat(keep));
  return out;
}

/** dirs is how the session takes empty directories: 'refused' by a gateway from before them, 'unknown' to its guest. */
function fakeSandbox(workspace: string, dirs: 'synced' | 'refused' | 'unknown' = 'synced') {
  const calls: string[] = [];
  /** The chunk store guest-init keeps, and what it has been sent. */
  const store = new Map<string, Buffer>();
  const sent = { chunks: 0, bytes: 0 };
  /** The session's state, and its open files:watch streams. */
  const session = { state: 'ready' };
  /** The executable files, where the system running the tests has no such bit. */
  const execs = new Set<string>();
  const relOf = (dir: string, p: string) => path.relative(workspace, path.join(dir, p)).split(path.sep).join('/');
  const scan = async (dir: string, m: w.Matcher) => {
    const res = await w.scan(dir, m);
    for (const e of res.entries) w.recallExec(e, execs.has(relOf(dir, e.path)));
    return res;
  };
  const watches = new Set<ReadableStreamDefaultController<Uint8Array>>();
  const emit = (event: string, data: unknown) => {
    for (const c of watches) c.enqueue(new TextEncoder().encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
  };
  const index = async (file: string) => {
    if (!existsSync(file) || !statSync(file).isFile()) return;
    const data = readFileSync(file);
    let off = 0;
    for (const r of (await chunkFile(file)).refs) {
      store.set(r.hash, Buffer.from(data.subarray(off, off + r.size)));
      off += r.size;
    }
  };
  const fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const method = init.method ?? 'GET';
    const p = url.pathname;
    const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    if (method === 'GET' && p === `/v1/sandboxes/${ID}`) {
      return json(200, { id: ID, state: session.state, kind: 'ephemeral', token: 'tok', token_expires_at: new Date(Date.now() + 3_600_000).toISOString() });
    }
    if (p === `/v1/sandboxes/${ID}/ports`) return json(200, { items: [] });
    const sub = p.slice(`/v1/sandboxes/${ID}`.length);
    calls.push(`${method} ${sub}`);
    const body = init.body as Uint8Array | string | undefined;
    if (sub === '/files:watch') {
      calls.push(url.search);
      const stream = new ReadableStream<Uint8Array>({
        start(c) {
          watches.add(c);
          init.signal?.addEventListener('abort', () => {
            if (watches.delete(c)) c.error(new Error('aborted'));
          });
          c.enqueue(new TextEncoder().encode('event: ready\ndata: {}\n\n'));
        },
      });
      return new Response(stream, { status: 200 });
    }
    if (session.state === 'closed') return json(404, { title: 'Not Found', status: 404, code: 'sandbox_not_found', detail: 'closed' });
    if (sub === '/files:manifest') {
      const req = JSON.parse(String(body));
      const m = new w.Matcher(req.ignore);
      if (req.dirs && dirs === 'refused') return json(400, { title: 'Bad Request', status: 400, code: 'validation_failed', detail: 'unknown field "dirs"' });
      if (!existsSync(path.join(workspace, req.path))) return json(404, { title: 'Not Found', status: 404, code: 'sandbox_entry_not_found', detail: 'no such directory' });
      const res = await scan(path.join(workspace, req.path), m);
      const lines = res.entries.map((e) => JSON.stringify(e));
      const listed = req.dirs && dirs === 'synced';
      if (listed) for (const [d, skips] of res.dirs) lines.push(JSON.stringify({ path: d, type: 'dir', hash: '', ...(skips ? { size: 1 } : {}) }));
      lines.push(JSON.stringify({ end: { entries: res.entries.length, bytes: res.bytes, ...(listed ? { dirs: true } : {}) } }));
      return new Response(lines.join('\n') + '\n', { status: 200 });
    }
    const dir = path.join(workspace, url.searchParams.get('path') ?? '.');
    if (sub === '/files:fetch') {
      const want = new TextDecoder().decode(body as Uint8Array).split('\n').filter(Boolean);
      const idx = w.newIndex((await scan(dir, new w.Matcher())).entries);
      const ops = want.map((x): w.Op => ({ kind: 'put', path: x, entry: idx.get(x), base: w.ABSENT }));
      for (const op of ops) {
        if (url.searchParams.get('chunked') === 'true' && (op.entry?.size ?? 0) >= CHUNK_THRESHOLD) op.chunks = (await chunkFile(path.join(dir, op.path))).refs;
      }
      return new Response(await w.writeStream(dir, ops), { status: 200 });
    }
    if (sub === '/files:chunks-missing') {
      const req = JSON.parse(String(body)) as { hashes: string[]; sources: string[] };
      for (const p of req.sources) await index(path.join(dir, p));
      return json(200, { missing: req.hashes.filter((h) => !store.has(h)) });
    }
    if (sub === '/files:chunks-put') {
      for (const [h, data] of w.readChunkTar(body as Uint8Array, 4096)) {
        assert.equal(createHash('sha256').update(data).digest('hex'), h);
        store.set(h, data);
        sent.chunks++;
        sent.bytes += data.length;
      }
      return json(200, {});
    }
    if (sub === '/files:chunks-get') {
      for (const e of (await w.scan(dir, new w.Matcher())).entries) await index(path.join(dir, e.path));
      const want = new TextDecoder().decode(body as Uint8Array).split('\n').filter(Boolean);
      return new Response(w.writeChunkTar(want.map((h) => [h, store.get(h)!])), { status: 200 });
    }
    if (sub === '/files:sync') {
      const taken = takeDirs(body as Uint8Array);
      assert.ok(dirs === 'synced' || taken.remove.length + taken.make.length === 0);
      await fsp.mkdir(dir, { recursive: true });
      const ops = w.readStream(taken.rest);
      for (const op of ops) {
        if (!op.chunks) continue;
        const got = op.chunks.map((c) => store.get(c.hash));
        if (got.includes(undefined)) return json(409, { title: 'Conflict', status: 409, code: 'sandbox_sync_missing_chunks', detail: 'send the chunks again' });
        op.data = Buffer.concat(got as Buffer[]);
      }
      const puts = ops.filter((o) => o.kind === 'put');
      const want = new Map(puts.map((o) => [o.path, w.streamOpVersion(o)]));
      const expect = new Map(puts.map((o) => [o.path, o.base!]));
      const applied = await w.applyPull(dir, puts, { want, expect, rename: new Map() });
      if (!applied.applied) {
        return json(409, { type: 'about:blank', title: 'Conflict', status: 409, code: 'sandbox_sync_conflict', detail: 'changed', sync_conflicts: applied.conflicts });
      }
      const dels = ops.filter((o) => o.kind === 'delete').map((o): w.Op => ({ kind: 'delete', path: o.path, base: o.base! }));
      const deleted = await w.applyDeletes(dir, dels);
      await applyDirs(dir, taken.remove, taken.make);
      for (const op of ops) execs.delete(relOf(dir, op.path));
      for (const op of puts) if (op.type === 'file' && op.mode & 0o111) execs.add(relOf(dir, op.path));
      return json(200, { written: applied.written, deleted: deleted.deleted, bytes: applied.bytes });
    }
    return json(404, { code: 'not_found' });
  };
  return { calls, store, sent, session, execs, watches, emit, opts: { apiKey: 'key-1', apiBase: API, fetch: fetch as typeof globalThis.fetch } };
}

async function put(root: string, rel: string, content: string) {
  await fsp.mkdir(path.dirname(path.join(root, rel)), { recursive: true });
  await fsp.writeFile(path.join(root, rel), content);
}

const read = (root: string, rel: string) => fsp.readFile(path.join(root, rel), 'utf8');

test('a system without an executable bit keeps the one files have in the sandbox', async () => {
  const [local, remote, state] = await Promise.all([tmpdir(), tmpdir(), tmpdir()]);
  const was = w.fileModes.keepsExec;
  w.fileModes.keepsExec = false;
  try {
    const f = fakeSandbox(remote);
    const sb = await Sandbox.connect(ID, f.opts);
    for (const [p, c] of [['run.sh', 'one'], ['same.sh', 'same'], ['mine.sh', 'theirs']] as const) {
      await put(remote, p, c);
      f.execs.add(p);
    }
    await put(local, 'same.sh', 'same');
    await put(local, 'mine.sh', 'mine');
    const step = async (planned: string[], execs = 'mine.sh run.sh same.sh', opts: SyncOpts = {}) => {
      const r = await sb.sync(local, { stateDir: state, ...opts });
      assert.deepEqual([r.applied, r.conflicts, r.planned.map((o) => `${o.side} ${o.op} ${o.path}`)], [true, [], planned]);
      assert.equal([...f.execs].sort().join(' '), execs);
      return r;
    };
    // mine.sh differs on the first sync, and the sandbox's is replaced.
    await step(['pull put run.sh', 'push put mine.sh'], undefined, { onConflict: 'local' });
    await step([]);
    await put(local, 'run.sh', 'two');
    await step(['push put run.sh']);
    await put(remote, 'run.sh', 'three');
    await step(['pull put run.sh']);
    // Renamed here.
    await fsp.rename(path.join(local, 'run.sh'), path.join(local, 'tool.sh'));
    await step(['push delete run.sh', 'push put tool.sh'], 'mine.sh same.sh tool.sh');
    // Deleted there, and brought back here.
    await fsp.rm(path.join(remote, 'tool.sh'));
    f.execs.delete('tool.sh');
    const r = await step(['pull delete tool.sh'], 'mine.sh same.sh');
    assert.equal((await undoSync(local, { stateDir: state, from: r.keptAs })).applied, true);
    await step(['push put tool.sh'], 'mine.sh same.sh tool.sh');
    await step([], 'mine.sh same.sh tool.sh');
  } finally {
    w.fileModes.keepsExec = was;
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});

test('Sandbox.sync pulls links to directories, and undo brings back the one it replaced', async () => {
  await pair({}, async ({ local, remote, state, sb }) => {
    await put(remote, 'v1/f', 'one');
    await w.makeLink('v1', path.join(remote, 'now'), true);
    await w.makeLink('now', path.join(remote, 'also'), true);
    assert.equal((await sb.sync(local, { stateDir: state })).applied, true);
    assert.deepEqual([await read(local, 'now/f'), await read(local, 'also/f')], ['one', 'one']);
    await put(remote, 'deep/v2/f', 'two');
    await fsp.rm(path.join(remote, 'now'));
    await w.makeLink('deep/v2', path.join(remote, 'now'), true);
    const r = await sb.sync(local, { stateDir: state });
    assert.deepEqual([r.applied, r.planned.map((o) => o.path)], [true, ['deep/v2/f', 'now']]);
    assert.equal(await read(local, 'also/f'), 'two');
    assert.equal((await undoSync(local, { stateDir: state, from: r.keptAs })).applied, true);
    assert.equal(await read(local, 'now/f'), 'one');
    assert.deepEqual((await sb.sync(local, { stateDir: state })).planned.map((o) => o.path), ['now']);
    assert.equal(await read(remote, 'also/f'), 'one');
  });
});

test('an account that may not make links gets the files, and the links are named', async () => {
  await pair({ was: 'file' }, async ({ local, remote, state, sb }) => {
    await fsp.rm(path.join(remote, 'was'));
    await put(remote, 'f', 'one');
    for (const p of ['was', 'link']) await w.makeLink('f', path.join(remote, p), false);
    const left = ['link', 'was'].map((p) => ({ path: p, reason: w.SKIPPED_LINK }));
    const { granted } = w.linkRights;
    w.linkRights.granted = async () => false;
    try {
      let r = await sb.sync(local, { stateDir: state });
      assert.deepEqual([r.applied, r.skipped, r.planned.map((o) => `${o.side} ${o.op} ${o.path}`)], [true, left, ['pull put f']]);
      r = await sb.sync(local, { stateDir: state });
      assert.deepEqual([r.applied, r.skipped, r.planned, r.inSync], [true, left, [], 1]);
    } finally {
      w.linkRights.granted = granted;
    }
    assert.deepEqual([await read(local, 'was'), existsSync(path.join(local, 'link'))], ['file', false]);
    const r = await sb.sync(local, { stateDir: state });
    assert.deepEqual([r.applied, r.skipped, r.planned.map((o) => o.path)], [true, [], ['link', 'was']]);
    assert.deepEqual([await read(local, 'link'), await read(local, 'was')], ['one', 'one']);
  });
});

test('Sandbox.sync leaves out what it cannot read, on both sides, and names it', async (t) => {
  const [local, remote, state] = await Promise.all([tmpdir(), tmpdir(), tmpdir()]);
  const locked = ['locked [1] ', 'shut'];
  const modes = (file: number, dir: number) => Promise.all([fsp.chmod(path.join(local, locked[0]!), file), fsp.chmod(path.join(local, locked[1]!), dir)]);
  try {
    if (process.platform === 'win32') return t.skip('no permission bits here');
    for (const p of [locked[0]!, 'shut/a', 'b']) await put(local, p, 'one');
    const sb = await Sandbox.connect(ID, fakeSandbox(remote).opts);
    assert.deepEqual((await sb.sync(local, { stateDir: state })).skipped, []);

    await modes(0, 0);
    if (await fsp.readdir(path.join(local, 'shut')).then(() => true, () => false)) return t.skip('this user reads every file');
    await put(local, 'b', 'two');
    let r = await sb.sync(local, { stateDir: state });
    assert.equal(r.applied, true);
    assert.deepEqual(r.skipped, locked.map((p) => ({ path: p, reason: w.SKIPPED_UNREADABLE })));
    assert.deepEqual(r.planned.map((o) => `${o.side} ${o.op} ${o.path}`), ['push put b']);
    assert.deepEqual([await read(remote, locked[0]!), await read(remote, 'shut/a'), await read(remote, 'b')], ['one', 'one', 'two']);

    // What the sandbox changed meanwhile comes here once they can be read.
    await put(remote, locked[0]!, 'theirs');
    await fsp.rm(path.join(remote, 'shut/a'));
    r = await sb.sync(local, { stateDir: state });
    assert.deepEqual([r.applied, r.planned, r.inSync], [true, [], 1]);
    await assert.rejects(sb.sync(local, { stateDir: state, only: [{ path: 'shut/a', version: 'x' }] }), /shut\/a cannot be read here/);
    await modes(0o644, 0o755);
    r = await sb.sync(local, { stateDir: state });
    assert.deepEqual([r.applied, r.skipped, r.conflicts], [true, [], []]);
    assert.deepEqual(r.planned.map((o) => `${o.side} ${o.op} ${o.path}`), ['pull put locked [1] ', 'pull delete shut/a', 'pull mkdir shut']);
    assert.equal(await read(local, locked[0]!), 'theirs');

    // An ignore file that cannot be read may name a secret: nothing is sent.
    await put(local, 'svc/.gitignore', '.env\n');
    await put(local, 'svc/.env', 'secret');
    await fsp.chmod(path.join(local, 'svc/.gitignore'), 0);
    await assert.rejects(sb.sync(local, { stateDir: state }), /svc\/\.gitignore cannot be read/);
    await assert.rejects(fsp.stat(path.join(remote, 'svc')));
  } finally {
    await modes(0o644, 0o755).catch(() => {});
    await Promise.all([local, remote, state].map((d) => fsp.rm(d, { recursive: true, force: true })));
  }
});

test('too many unreadable paths are named in the error', () => {
  const skipped = Array.from({ length: w.MAX_PATTERNS + 1 }, (_, i) => ({ path: `m/${i}`, reason: w.SKIPPED_UNREADABLE }));
  assert.throws(() => new w.Unreadable(skipped).exclude(new w.Matcher()), /4097 files or directories cannot be read, such as m\/0, /);
});

test('Sandbox.sync pushes, pulls both ways, stops on a conflict and resolves it', async () => {
  const local = await tmpdir();
  const remote = await tmpdir();
  const state = await tmpdir();
  try {
    await put(local, 'src/a.ts', 'a1');
    await put(local, 'node_modules/x/i.js', 'skip');
    await put(local, '.gitignore', 'out/\n');
    await put(local, 'out/b.js', 'skip');
    await put(local, 'del.txt', 'd');
    const f = fakeSandbox(remote);
    const sb = await Sandbox.connect(ID, f.opts);

    // First sync: everything not ignored goes up.
    let r = await sb.sync(local, { stateDir: state });
    assert.equal(r.applied, true);
    assert.deepEqual(r.pushed, { written: 3, deleted: 0, bytes: 8 });
    assert.equal(await read(remote, 'src/a.ts'), 'a1');
    await assert.rejects(read(remote, 'node_modules/x/i.js'));
    await assert.rejects(read(remote, 'out/b.js'));

    // Nothing changed: no transfer.
    f.calls.length = 0;
    r = await sb.sync(local, { stateDir: state });
    assert.equal(r.inSync, 3);
    assert.deepEqual(f.calls, ['POST /files:manifest']);

    // A change on each side moves the other way; a remote delete arrives.
    await put(local, 'src/a.ts', 'a2');
    await put(remote, 'src/new.ts', 'n');
    await fsp.rm(path.join(remote, 'del.txt'));
    r = await sb.sync(local, { stateDir: state });
    assert.equal(r.applied, true);
    assert.equal(await read(remote, 'src/a.ts'), 'a2');
    assert.equal(await read(local, 'src/new.ts'), 'n');
    await assert.rejects(read(local, 'del.txt'));
    assert.deepEqual(r.pulled, { written: 1, deleted: 1, bytes: 1 });

    // Both sides change one file: fail and report, change nothing.
    await put(local, 'src/a.ts', 'local');
    await put(remote, 'src/a.ts', 'remote');
    r = await sb.sync(local, { stateDir: state });
    assert.equal(r.applied, false);
    assert.equal(r.conflicts[0]?.path, 'src/a.ts');
    assert.equal(await read(remote, 'src/a.ts'), 'remote');

    // A dry run plans only.
    r = await sb.sync(local, { stateDir: state, onConflict: 'keep-both', dryRun: true });
    // The remote copy lands here and goes back up, so both sides keep it.
    assert.deepEqual(r.planned, [
      { side: 'pull', op: 'put', path: 'src/a.ts.remote-conflict', version: 'f:b71199ebd070b36beab7317920c2c2f1d777df8d05e5527d8458fda57cb17a7a' },
      { side: 'push', op: 'put', path: 'src/a.ts' },
      { side: 'push', op: 'put', path: 'src/a.ts.remote-conflict' },
    ]);
    await assert.rejects(read(local, 'src/a.ts.remote-conflict'));

    // keep-both keeps the remote copy beside the local one, which wins.
    r = await sb.sync(local, { stateDir: state, onConflict: 'keep-both' });
    assert.equal(r.applied, true);
    assert.equal(await read(local, 'src/a.ts.remote-conflict'), 'remote');
    assert.equal(await read(remote, 'src/a.ts'), 'local');
    assert.equal(await read(remote, 'src/a.ts.remote-conflict'), 'remote');
    assert.equal((await sb.sync(local, { stateDir: state })).planned.length, 0);

    // The base file is the CLI's: same place, same shape.
    const files = (await fsp.readdir(state)).filter((f) => f.endsWith('.json'));
    assert.equal(files.length, 1);
    const saved = JSON.parse(await fsp.readFile(path.join(state, files[0]!), 'utf8'));
    assert.equal(saved.version, 1);
    assert.equal(saved.sandbox_id, ID);
    assert.equal(saved.remote, '.');
    assert.equal(files[0], path.basename(w.basePath(state, ID, local, '.')));
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});

/** 2 MiB that no chunk repeats in. */
const bigData = () => Buffer.concat(Array.from({ length: 65536 }, (_, i) => createHash('sha256').update(String(i)).digest()));

test('Sandbox.sync sends only the changed chunks of a large file, each way', async () => {
  const local = await tmpdir();
  const remote = await tmpdir();
  const state = await tmpdir();
  try {
    const data = bigData();
    await fsp.writeFile(path.join(local, 'big.bin'), data);
    await put(local, 'small.txt', 's');
    const f = fakeSandbox(remote);
    const sb = await Sandbox.connect(ID, f.opts);
    let r = await sb.sync(local, { stateDir: state });
    assert.equal(r.applied, true);
    const n = r.pushed.chunks!.chunks;
    assert.ok(n > 10);
    assert.deepEqual(r.pushed.chunks, { chunks: n, transferred: n, reused: 0 });
    assert.ok(readFileSync(path.join(remote, 'big.bin')).equals(data));

    // An insert near the middle: the chunks around it go, the rest are cut
    // from the sandbox's old copy.
    f.store.clear();
    f.sent.bytes = 0;
    const edited = Buffer.concat([data.subarray(0, 1 << 20), Buffer.from('an edit'), data.subarray(1 << 20)]);
    await fsp.writeFile(path.join(local, 'big.bin'), edited);
    r = await sb.sync(local, { stateDir: state });
    assert.equal(r.applied, true);
    assert.ok(r.pushed.chunks!.transferred <= 3 && r.pushed.chunks!.reused > 5, JSON.stringify(r.pushed));
    assert.ok(f.sent.bytes <= 3 * CHUNK_MAX, String(f.sent.bytes));
    assert.ok(readFileSync(path.join(remote, 'big.bin')).equals(edited));

    // The same the other way.
    await fsp.writeFile(path.join(remote, 'big.bin'), data);
    r = await sb.sync(local, { stateDir: state });
    assert.equal(r.applied, true);
    assert.ok(r.pulled.chunks!.transferred <= 3 && r.pulled.chunks!.reused > 5, JSON.stringify(r.pulled));
    assert.ok(readFileSync(path.join(local, 'big.bin')).equals(data));

    // Nothing to send: no chunk call.
    f.calls.length = 0;
    assert.equal((await sb.sync(local, { stateDir: state })).planned.length, 0);
    assert.deepEqual(f.calls, ['POST /files:manifest']);
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});

test('Sandbox.sync sends chunks again after a failed call or when the sandbox dropped some', async () => {
  const local = await tmpdir();
  const remote = await tmpdir();
  const state = await tmpdir();
  try {
    await fsp.writeFile(path.join(local, 'big.bin'), bigData());
    const f = fakeSandbox(remote);
    const inner = f.opts.fetch;
    let puts = 0;
    let syncs = 0;
    f.opts.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      const url = String(input);
      if (url.includes('/files:chunks-put') && ++puts === 1) return new Response('{}', { status: 503 });
      if (url.includes('/files:sync') && ++syncs === 1) f.store.delete((await chunkFile(path.join(local, 'big.bin'))).refs[0]!.hash);
      return await inner(input, init);
    }) as typeof globalThis.fetch;
    const sb = await Sandbox.connect(ID, f.opts);
    const r = await sb.sync(local, { stateDir: state });
    assert.equal(r.applied, true);
    assert.deepEqual([puts, syncs], [3, 2]);
    assert.ok(readFileSync(path.join(remote, 'big.bin')).equals(bigData()));
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});

test('Sandbox.sync sends whole files to a sandbox from before chunks', async () => {
  const local = await tmpdir();
  const remote = await tmpdir();
  const state = await tmpdir();
  try {
    await fsp.writeFile(path.join(local, 'big.bin'), bigData());
    const f = fakeSandbox(remote);
    const inner = f.opts.fetch;
    let asked = 0;
    f.opts.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      if (!String(input).includes('/files:chunks-')) return await inner(input, init);
      asked++;
      return new Response(JSON.stringify({ status: 501, code: 'sandbox_unsupported', detail: 'not here' }), { status: 501 });
    }) as typeof globalThis.fetch;
    const r = await (await Sandbox.connect(ID, f.opts)).sync(local, { stateDir: state });
    assert.deepEqual([r.applied, r.pushed.chunks, asked], [true, undefined, 1]);
    assert.ok(readFileSync(path.join(remote, 'big.bin')).equals(bigData()));
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});

test('Sandbox.sync writes nothing when a pulled chunk is not what its name says', async () => {
  const local = await tmpdir();
  const remote = await tmpdir();
  const state = await tmpdir();
  try {
    await fsp.writeFile(path.join(remote, 'big.bin'), bigData());
    const f = fakeSandbox(remote);
    const inner = f.opts.fetch;
    f.opts.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      if (!String(input).includes('/files:chunks-get')) return await inner(input, init);
      const want = new TextDecoder().decode(init!.body as Uint8Array).split('\n').filter(Boolean);
      return new Response(w.writeChunkTar(want.map((h) => [h, Buffer.from('evil')])), { status: 200 });
    }) as typeof globalThis.fetch;
    const sb = await Sandbox.connect(ID, f.opts);
    await assert.rejects(sb.sync(local, { stateDir: state }), /did not arrive as sent/);
    assert.deepEqual(await fsp.readdir(local), []);
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});

test('Sandbox.sync stops before deleting many files unless allowed', async () => {
  const local = await tmpdir();
  const remote = await tmpdir();
  const state = await tmpdir();
  try {
    for (let i = 0; i < 20; i++) await put(local, `src/f${i}`, String(i));
    const sb = await Sandbox.connect(ID, fakeSandbox(remote).opts);
    assert.equal((await sb.sync(local, { stateDir: state })).applied, true);
    await fsp.rm(path.join(remote, 'src'), { recursive: true });
    let r = await sb.sync(local, { stateDir: state });
    assert.equal(r.applied, false);
    assert.deepEqual([r.heldDeletes.length, r.heldDeletes[0]!.side, r.heldDeletes[0]!.lost], [1, 'pull', 20]);
    assert.equal(await read(local, 'src/f0'), '0');
    r = await sb.sync(local, { stateDir: state, allowDeletes: true });
    assert.deepEqual([r.applied, r.pulled.deleted, r.heldDeletes], [true, 20, []]);
    await assert.rejects(read(local, 'src/f0'));
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});

test('Sandbox.sync reports a conflict the sandbox found while applying', async () => {
  const local = await tmpdir();
  const remote = await tmpdir();
  const state = await tmpdir();
  try {
    await put(local, 'a.txt', 'one');
    const f = fakeSandbox(remote);
    // Another writer adds a.txt between the manifest and the push.
    const inner = f.opts.fetch;
    f.opts.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      if (String(input).includes('/files:sync')) await put(remote, 'a.txt', 'racing');
      return await inner(input, init);
    }) as typeof globalThis.fetch;
    const sb = await Sandbox.connect(ID, f.opts);
    const r = await sb.sync(local, { stateDir: state, direction: 'push' });
    assert.equal(r.applied, false);
    assert.equal(r.conflicts[0]?.path, 'a.txt');
    assert.equal(await read(remote, 'a.txt'), 'racing');
    const record = await w.loadBase(w.basePath(state, ID, local, '.'), ID, local, '.');
    assert.equal(record?.base.size, 0, 'nothing is agreed on after a conflict');
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});

test('Sandbox.sync knows a push whose answer was lost for its own', async () => {
  const local = await tmpdir();
  const remote = await tmpdir();
  const state = await tmpdir();
  try {
    for (const name of ['a.txt', 'b.txt', 'c.txt']) await put(local, name, 'v1');
    const f = fakeSandbox(remote);
    const inner = f.opts.fetch;
    let lose = false;
    f.opts.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      const res = await inner(input, init);
      if (!lose || !String(input).includes('/files:sync')) return res;
      lose = false;
      throw new TypeError('the connection dropped');
    }) as typeof globalThis.fetch;
    const sb = await Sandbox.connect(ID, f.opts);
    assert.equal((await sb.sync(local, { stateDir: state })).applied, true);
    await put(local, 'a.txt', 'v2');
    await put(local, 'b.txt', 'v2');
    await fsp.rm(path.join(local, 'c.txt'));
    lose = true;
    await assert.rejects(sb.sync(local, { stateDir: state }));
    assert.equal(await read(remote, 'a.txt'), 'v2');
    const want = { 'a.txt': 'v3', 'b.txt': 'v1', 'c.txt': 'back' };
    for (const [name, body] of Object.entries(want)) await put(local, name, body);
    const r = await sb.sync(local, { stateDir: state });
    assert.deepEqual([r.applied, r.conflicts], [true, []]);
    for (const [name, body] of Object.entries(want)) assert.deepEqual([await read(local, name), await read(remote, name)], [body, body]);
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});

test('Sandbox.sync knows a push that lands late, and the directories of a lost one', async () => {
  const [local, remote, state] = await Promise.all([tmpdir(), tmpdir(), tmpdir()]);
  try {
    await put(local, 'a.txt', 'v1');
    await fsp.mkdir(path.join(local, 'again'));
    const f = fakeSandbox(remote);
    const inner = f.opts.fetch;
    let onPush: ((send: () => Promise<Response>) => Promise<Response>) | undefined;
    f.opts.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      const send = () => inner(input, init);
      return onPush && String(input).includes('/files:sync') ? onPush(send) : send();
    }) as typeof globalThis.fetch;
    const sb = await Sandbox.connect(ID, f.opts);
    assert.equal((await sb.sync(local, { stateDir: state })).applied, true);
    await put(local, 'a.txt', 'v2');
    await fsp.rmdir(path.join(local, 'again'));
    onPush = async (send) => {
      await send();
      throw new TypeError('the connection dropped');
    };
    await assert.rejects(sb.sync(local, { stateDir: state }));
    await put(remote, 'a.txt', 'v1'); // as if it had not landed yet
    await put(local, 'a.txt', 'v3');
    await fsp.mkdir(path.join(local, 'again'));
    onPush = async (send) => {
      await put(remote, 'a.txt', 'v2');
      return send();
    };
    assert.deepEqual((await sb.sync(local, { stateDir: state })).conflicts.map((c) => c.path), ['a.txt']);
    onPush = undefined;
    assert.equal((await sb.sync(local, { stateDir: state })).applied, true);
    assert.equal(await read(remote, 'a.txt'), 'v3');
    assert.ok(existsSync(path.join(local, 'again')) && existsSync(path.join(remote, 'again')));
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});

test('Sandbox.sync syncs into a workspace subdirectory and refuses bad options', async () => {
  const local = await tmpdir();
  const remote = await tmpdir();
  const state = await tmpdir();
  try {
    await put(local, 'x.txt', 'x');
    const sb = await Sandbox.connect(ID, fakeSandbox(remote).opts);
    await fsp.mkdir(path.join(remote, 'app'));
    const r = await sb.sync(local, { stateDir: state, to: '/workspace/app', direction: 'push' });
    assert.equal(r.remote, '/workspace/app');
    assert.equal(await read(remote, 'app/x.txt'), 'x');
    await assert.rejects(sb.sync(local, { stateDir: state, to: '/etc' }), /workspace/);
    await assert.rejects(sb.sync(local, { stateDir: state, direction: 'push', onConflict: 'keep-both' }), /keep-both/);
    assert.ok(SyncConflictError);
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});

test('a name with a line break is not a sync path and no scan lists it', async () => {
  for (const p of ['a\nb', 'a\rb', 'dir/x\n']) assert.equal(w.validPath(p), false, JSON.stringify(p));
  if (process.platform === 'win32') return; // no such names there
  const dir = await tmpdir();
  await fsp.writeFile(path.join(dir, 'ok'), '1');
  await fsp.writeFile(path.join(dir, 'a\nb'), '2');
  await fsp.mkdir(path.join(dir, 'd\nir'));
  await fsp.writeFile(path.join(dir, 'd\nir', 'c'), '3');
  const { entries } = await w.scan(dir, new w.Matcher([]));
  assert.deepEqual(entries.map((e) => e.path), ['ok']);
});

test('a pattern of one name matches what pathMatch does', () => {
  const names = ['a', 'ab', 'aba', 'a.log', '.log', 'log', '*', 'a*', '\u00e9a', '[a]', 'a?'];
  for (const p of ['a', 'a*', '*a', '*', 'a*a', '*.log', 'a**', '*a*', '?', 'a?', '[ab]*', '\\*', 'a\\*', '\u00e9*']) {
    const m = new w.Matcher([p]);
    for (const name of names) assert.equal(m.ignored(name, false), w.pathMatch(p, name), `${p} ${name}`);
  }
});

test('WalkMatcher answers what Matcher does, in any order of paths', () => {
  const names = ['a', 'b', 'build', 'keep', 'x.log', '.git', 'src', 'a.go'];
  const lines = ['build/', '*.log', '!keep/*.log', '/a/b', 'src/**/x.log', '!/a/build/', '/b/*', '!/b/keep', 'a.go/'];
  let seed = 1;
  const rnd = (n: number) => (seed = (seed * 48271) % 2147483647) % n;
  for (let i = 0; i < 100; i++) {
    const picked = lines.filter(() => rnd(2) === 0);
    const m = new w.Matcher(picked);
    const walk = new w.WalkMatcher(m);
    for (let j = 0; j < 200; j++) {
      const p = Array.from({ length: 1 + rnd(5) }, () => names[rnd(names.length)]).join('/');
      const dir = rnd(2) === 0;
      assert.equal(walk.ignored(p, dir), m.ignored(p, dir), `${JSON.stringify(picked)} ${p} ${dir}`);
    }
  }
});

test('a manifest entry the local side would skip is dropped before planning', () => {
  const hash = 'a'.repeat(64);
  const m = new w.Matcher(['*.secret']);
  const cases: [w.Entry, boolean][] = [
    [{ path: 'src/main.ts', type: 'file', hash }, true],
    [{ path: 'ln', type: 'symlink', hash }, true],
    [{ path: '.git/hooks/post-checkout', type: 'file', mode: 0o755, hash }, false],
    [{ path: `${w.STAGING_PREFIX}chunks/x`, type: 'file', hash }, false],
    [{ path: 'k.secret', type: 'file', hash }, false],
    [{ path: '../escape', type: 'file', hash }, false],
    [{ path: 'a\nb', type: 'file', hash }, false],
    [{ path: 'f', type: 'file', hash: 'nope' }, false],
  ];
  for (const [e, want] of cases) assert.equal(w.syncableRemoteEntry(e, m), want, e.path);
});

const fileOp = (p: string, body: string): w.StreamOp => {
  const data = Buffer.from(body);
  return { kind: 'put', path: p, type: 'file', mode: 0o644, size: data.length, hash: createHash('sha256').update(data).digest('hex'), force: false, data };
};
const linkOp = (p: string, target: string): w.StreamOp => ({ kind: 'put', path: p, type: 'symlink', mode: 0, size: 0, target, force: false });
const fileVersion = (body: string) => w.version({ path: '', type: 'file', mode: 0o644, hash: createHash('sha256').update(body).digest('hex') });

test('a pull applies its puts and deletes together, so a directory and a file trade names', async () => {
  const dir = await tmpdir();
  await fsp.mkdir(path.join(dir, 'a'));
  await fsp.writeFile(path.join(dir, 'a', 'b'), 'b', { mode: 0o644 });
  const put = fileOp('a', 'now a file');
  let res = await w.applyPull(dir, [put], {
    want: new Map([['a', w.streamOpVersion(put)]]),
    expect: new Map([['a', w.ABSENT]]),
    rename: new Map(),
    deletes: [{ kind: 'delete', path: 'a/b', base: fileVersion('b') }],
  });
  assert.equal(res.applied, true, JSON.stringify(res));
  assert.equal(readFileSync(path.join(dir, 'a'), 'utf8'), 'now a file');

  const back = fileOp('a/e', 'e');
  res = await w.applyPull(dir, [back], {
    want: new Map([['a/e', w.streamOpVersion(back)]]),
    expect: new Map([['a/e', w.ABSENT]]),
    rename: new Map(),
    deletes: [{ kind: 'delete', path: 'a', base: fileVersion('now a file') }],
  });
  assert.equal(res.applied, true, JSON.stringify(res));
  assert.equal(readFileSync(path.join(dir, 'a', 'e'), 'utf8'), 'e');
});

test('a pulled link may not climb out through another link', async () => {
  const pull = async (ops: w.StreamOp[]) => {
    const dir = await tmpdir();
    return w.applyPull(dir, ops, {
      want: new Map(ops.map((o) => [o.path, w.streamOpVersion(o)])),
      expect: new Map(ops.map((o) => [o.path, w.ABSENT])),
      rename: new Map(),
    });
  };
  await assert.rejects(pull([linkOp('a/b/l1', '../..'), linkOp('l2', 'a/b/l1/../..')]), /climbs out of another link/);
  await assert.rejects(pull([linkOp('a/b/l1', '../..'), linkOp('l2', 'a/b/l1/c/../../..')]), /climbs out of another link/);
  assert.equal((await pull([linkOp('a/b/l1', '../..'), linkOp('l3', 'a/b/l1/x')])).applied, true);
  assert.equal((await pull([linkOp('a/b/up', '../c')])).applied, true);
});

test('a pull may not write a path beneath a link the same pull writes', async () => {
  const dir = await tmpdir();
  await fsp.mkdir(path.join(dir, 'keep'));
  const ops = [linkOp('l', 'keep'), fileOp('l/x', 'evil')];
  await assert.rejects(
    w.applyPull(dir, ops, {
      want: new Map(ops.map((o) => [o.path, w.streamOpVersion(o)])),
      expect: new Map(ops.map((o) => [o.path, w.ABSENT])),
      rename: new Map(),
    }),
    /is beneath l, which the same sync writes/,
  );
  assert.equal(existsSync(path.join(dir, 'keep', 'x')), false);
  assert.equal(existsSync(path.join(dir, 'l')), false);
});

test('a pull refuses two paths differing only in case where the filesystem cannot hold them apart', async () => {
  const dir = await tmpdir();
  writeFileSync(path.join(dir, 'probe'), '');
  const insensitive = existsSync(path.join(dir, 'PROBE'));
  await fsp.rm(path.join(dir, 'probe'));
  const ops = [fileOp('README', 'upper'), fileOp('readme', 'lower')];
  const pull = w.applyPull(dir, ops, {
    want: new Map(ops.map((o) => [o.path, w.streamOpVersion(o)])),
    expect: new Map(ops.map((o) => [o.path, w.ABSENT])),
    rename: new Map(),
  });
  if (insensitive) {
    await assert.rejects(pull, /differ only in letter case/);
  } else {
    assert.equal((await pull).written, 2);
  }
});

test('a pulled file takes only the executable bit of the mode the sandbox sent', async () => {
  const dir = await tmpdir();
  const ops = [
    { ...fileOp('open.txt', 'o'), mode: 0o666 },
    { ...fileOp('run.sh', 'r'), mode: 0o777 },
    { ...fileOp('locked.txt', 'l'), mode: 0 },
  ];
  const res = await w.applyPull(dir, ops, {
    want: new Map(ops.map((o) => [o.path, w.streamOpVersion(o)])),
    expect: new Map(ops.map((o) => [o.path, w.ABSENT])),
    rename: new Map(),
  });
  assert.equal(res.applied, true, JSON.stringify(res));
  const mode = (p: string) => statSync(path.join(dir, p)).mode & 0o777;
  if (w.fileModes.keepsExec) assert.deepEqual([mode('open.txt'), mode('run.sh'), mode('locked.txt')], [0o644, 0o755, 0o644]);
});

test('.git in any letter case, nested staging names and names that are not UTF-8 are never synced', () => {
  const m = new w.Matcher([]);
  const id = '0f8fad5b-d9cb-469f-a165-70867728950e';
  const hash = 'a'.repeat(64);
  const entry = (p: string): w.Entry => ({ path: p, type: 'file', mode: 0o644, hash });
  for (const p of ['.GIT/hooks/pre-commit', 'sub/.Git/config', `app/${w.STAGING_PREFIX}${id}/0`, `app/${w.STAGING_PREFIX}bundle-${id}`, 'dir/caf\ufffd.txt']) {
    assert.equal(w.syncableRemoteEntry(entry(p), m), false, p);
  }
  for (const p of ['.github/ci.yml', `app/${w.STAGING_PREFIX}notes/n`, 'dir/café.txt']) {
    assert.equal(w.syncableRemoteEntry(entry(p), m), true, p);
  }
});

test('a nested ignore file in a directory named with glob characters applies to it', () => {
  const cases: [string, string, string, boolean, boolean][] = [
    ['app/[slug]', 'generated/\n', 'app/[slug]/generated', true, true],
    ['app/[slug]', 'generated/\n', 'app/s/generated', true, false],
    ['notes[', 'tmp\n', 'notes[/deep/tmp', false, true],
    ['a*b?\\c', 'out\n', 'a*b?\\c/out', false, true],
    ['a*b?\\c', 'out\n', 'aXbY\\c/out', false, false],
  ];
  for (const [dir, data, p, isDir, want] of cases) {
    const m = new w.Matcher(w.parseIgnoreFile(dir, data));
    assert.equal(m.ignored(p, isDir), want, `${dir} ${p}`);
  }
});

test('texts merge the way pkg/textmerge merges them', () => {
  for (const v of V.merges as { base: string; local: string; remote: string; ok: boolean; merged?: string }[]) {
    assert.equal(mergeText(v.base, v.local, v.remote), v.ok ? (v.merged ?? '') : undefined, JSON.stringify(v));
  }
});

/** A synced pair of directories, removed when fn ends. */
async function pair(files: Record<string, string>, fn: (e: { local: string; remote: string; state: string; sb: Sandbox; f: ReturnType<typeof fakeSandbox> }) => Promise<void>) {
  const [local, remote, state] = [await tmpdir(), await tmpdir(), await tmpdir()];
  try {
    for (const [p, c] of Object.entries(files)) await put(local, p, c);
    const f = fakeSandbox(remote);
    const sb = await Sandbox.connect(ID, f.opts);
    assert.equal((await sb.sync(local, { stateDir: state })).applied, true);
    await fn({ local, remote, state, sb, f });
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
}

test('Sandbox.sync merges edits on different lines and undo brings the local version back', async () => {
  await pair({ 'a.txt': 'a\nb\nc\nd\n', 'x.txt': 'x' }, async ({ local, remote, state, sb }) => {
    await put(local, 'a.txt', 'LOCAL\nb\nc\nd\n');
    await put(remote, 'a.txt', 'a\nb\nc\nREMOTE\n');
    assert.deepEqual((await sb.sync(local, { stateDir: state, merge: false })).conflicts.map((c) => c.path), ['a.txt']);
    const plan = await sb.sync(local, { stateDir: state, dryRun: true });
    assert.deepEqual([plan.merged, plan.conflicts], [['a.txt'], []]);
    assert.equal(await read(local, 'a.txt'), 'LOCAL\nb\nc\nd\n');

    const r = await sb.sync(local, { stateDir: state });
    assert.deepEqual([r.applied, r.merged, r.conflicts], [true, ['a.txt'], []]);
    for (const side of [local, remote]) assert.equal(await read(side, 'a.txt'), 'LOCAL\nb\nc\nREMOTE\n');
    assert.equal((await sb.sync(local, { stateDir: state })).planned.length, 0);

    assert.deepEqual((await keptSyncs(local, { stateDir: state })).map((k) => [k.id, k.sandboxId, k.replaced, k.deleted, k.paths]), [[r.keptAs, ID, 1, 0, ['a.txt']]]);
    const u = await undoSync(local, { stateDir: state, from: r.keptAs });
    assert.deepEqual([u.applied, u.restored, u.from], [true, 1, r.keptAs]);
    assert.equal(await read(local, 'a.txt'), 'LOCAL\nb\nc\nd\n');
    // An undo can itself be undone.
    await undoSync(local, { stateDir: state, from: u.keptAs });
    assert.equal(await read(local, 'a.txt'), 'LOCAL\nb\nc\nREMOTE\n');
  });
});

test('Sandbox.sync leaves edits of one line a conflict, and a JSON file a merge would break', async () => {
  const base = '{\n"a": 1,\n"b": 2\n}\n';
  await pair({ 'a.txt': 'a\nb\n', 'p.json': base }, async ({ local, remote, state, sb }) => {
    await put(local, 'a.txt', 'L\nb\n');
    await put(remote, 'a.txt', 'R\nb\n');
    // One side drops the last member's line, the other the first's: joined, a comma is left over.
    await put(local, 'p.json', '{\n"b": 2\n}\n');
    await put(remote, 'p.json', '{\n"a": 1,\n"b": 2,\n"c": 3\n}\n');
    const r = await sb.sync(local, { stateDir: state });
    assert.equal(r.applied, false);
    assert.ok(r.conflicts.some((c) => c.path === 'a.txt'));
    assert.equal(await read(local, 'a.txt'), 'L\nb\n');
    assert.equal(r.keptAs, undefined);
  });
});

test('undo restores deleted files with their mode, and refuses files edited since', async () => {
  await pair({ 'keep.txt': 'k', 'dir/a.txt': 'one', 'dir/b.txt': 'two' }, async ({ local, remote, state, sb }) => {
    await fsp.chmod(path.join(local, 'dir/a.txt'), 0o600);
    await fsp.rm(path.join(remote, 'dir/a.txt'));
    await put(remote, 'dir/b.txt', 'new two');
    const r = await sb.sync(local, { stateDir: state });
    assert.equal(r.applied, true);
    assert.equal(existsSync(path.join(local, 'dir/a.txt')), false);

    await put(local, 'dir/b.txt', 'edited since');
    let u = await undoSync(local, { stateDir: state });
    assert.deepEqual([u.applied, u.restored, u.conflicts.map((c) => c.path)], [false, 0, ['dir/b.txt']]);
    assert.equal(existsSync(path.join(local, 'dir/a.txt')), false);

    u = await undoSync(local, { stateDir: state, path: 'dir/a.txt' });
    assert.deepEqual([u.applied, u.restored], [true, 1]);
    if (w.fileModes.keepsExec) assert.equal(statSync(path.join(local, 'dir/a.txt')).mode & 0o777, 0o600);
    assert.equal(await read(local, 'dir/b.txt'), 'edited since');

    u = await undoSync(local, { stateDir: state, from: r.keptAs, force: true });
    assert.equal(await read(local, 'dir/b.txt'), 'two');
    await assert.rejects(undoSync(local, { stateDir: state, from: 'nope' }), /no sync/);
    await assert.rejects(undoSync(local, { stateDir: state, from: r.keptAs, path: 'other' }), /kept nothing/);
  });
});

test('a scan reads again only the files that changed', async () => {
  await pair({ 'a.txt': 'a', 'b.txt': 'b' }, async ({ local, state }) => {
    const old = new Date(Date.now() - 60_000);
    let hashed: string[] = [];
    const run = async () => {
      hashed = [];
      const file = await HashFile.open(state, local);
      const { entries } = await w.scan(local, new w.Matcher(), {
        cache: { get: (p, st) => file.get(p, st), put: (p, st, h) => (hashed.push(p), file.put(p, st, h)) },
      });
      await file.save();
      return entries;
    };
    // Files changed just now are not saved: a slow clock could hide a write.
    await run();
    await run();
    assert.deepEqual(hashed.sort(), ['a.txt', 'b.txt']);
    await new Promise((r) => setTimeout(r, 2100));
    await run();
    const first = await run();
    assert.deepEqual(hashed, []);
    // Same size and mtime, but the inode's change time tells.
    await put(local, 'a.txt', 'A');
    await fsp.utimes(path.join(local, 'a.txt'), old, old);
    const second = await run();
    assert.deepEqual(hashed, ['a.txt']);
    assert.notEqual(first[0]!.hash, second[0]!.hash);
  });
});

test('many files are kept for merging in one pack, replaced once mostly out of date', async () => {
  await pair(Object.fromEntries(Array.from({ length: 100 }, (_, i) => [`f${i}`, `${i}\n`])), async ({ local, state, sb }) => {
    const file = w.basePath(state, ID, local, '.');
    const names = async () => (await fsp.readdir(file.replace('.json', '.bases'))).map((n) => path.extname(n)).sort();
    const holds = (texts: string[]) => {
      const store = new Bases(file);
      return Promise.all(texts.map(async (t) => (await store.get(sha(t)))?.toString()));
    };
    assert.deepEqual(await names(), ['.index', '.pack']);
    for (const i of [3, 4]) await put(local, `f${i}`, `edit ${i}\n`);
    await sb.sync(local, { stateDir: state });
    assert.deepEqual(await names(), ['', '', '.index', '.pack']);
    assert.deepEqual(await holds(['edit 3\n', '50\n']), ['edit 3\n', '50\n']);
    for (let i = 0; i < 80; i++) await put(local, `f${i}`, `again ${i}\n`);
    await sb.sync(local, { stateDir: state });
    assert.deepEqual(await names(), ['.index', '.pack']);
    assert.deepEqual(await holds(['again 3\n', '90\n', '50\n']), ['again 3\n', '90\n', undefined]);
  });
});

/** Waits up to 10 s for cond. */
async function until(what: string, cond: () => boolean | Promise<boolean>): Promise<void> {
  for (const end = Date.now() + 10_000; Date.now() < end; ) {
    if (await cond()) return;
    await new Promise((r) => setTimeout(r, 10));
  }
  assert.fail(`timed out waiting for ${what}`);
}

const holds = (root: string, rel: string, want: string) => async () => existsSync(path.join(root, rel)) && (await read(root, rel)) === want;

test('Sandbox.syncWatch follows changes on both sides until stopped', async () => {
  await pair({ 'a.txt': 'a1', '.gitignore': 'out/\n' }, async ({ local, remote, state, sb, f }) => {
    await put(local, 'a.txt', 'a2');
    const seen: string[][] = [];
    const watch = await sb.syncWatch(local, { stateDir: state, pollMs: 20, onSync: (r) => void seen.push(r.planned.map((p) => `${p.side} ${p.op} ${p.path}`)) });
    assert.equal(watch.first.pushed.written, 1);
    await until('the sandbox watch', () => f.watches.size === 1);
    assert.ok(f.calls.includes('?path=.&recursive=true&passive=true&timeout_ms=0'), f.calls.join(' '));

    await put(local, 'src/b.txt', 'b');
    await until('a local file there', holds(remote, 'src/b.txt', 'b'));
    await put(remote, 'c.txt', 'c');
    f.emit('change', { name: 'c.txt', type: 'create' });
    await until("the sandbox's file here", holds(local, 'c.txt', 'c'));
    await fsp.rm(path.join(local, 'a.txt'));
    await until('a delete there', () => !existsSync(path.join(remote, 'a.txt')));

    // Its own writes, and changes the sync ignores, start no sync.
    await until('the last sync', () => seen.length === 4);
    f.calls.length = 0;
    f.emit('change', { name: 'out/x', type: 'write' });
    await new Promise((r) => setTimeout(r, 500));
    assert.deepEqual(f.calls, []);
    assert.deepEqual(seen, [['push put a.txt'], ['push put src/b.txt'], ['pull put c.txt'], ['push delete a.txt']]);

    await watch.stop();
    await watch.done;
    assert.equal(f.watches.size, 0);
  });
});

test('Sandbox.syncWatch reports a conflict, goes on, and ends with the session', async () => {
  await pair({ 'a.txt': 'a' }, async ({ local, remote, state, sb, f }) => {
    const conflicts: string[][] = [];
    const errors: unknown[] = [];
    const watch = await sb.syncWatch(local, { stateDir: state, pollMs: 20, merge: false, onSync: (r) => void conflicts.push(r.conflicts.map((c) => c.path)), onError: (e) => void errors.push(e) });
    await until('the sandbox watch', () => f.watches.size === 1);
    await put(remote, 'a.txt', 'theirs');
    await put(local, 'a.txt', 'ours');
    await until('the conflict', () => conflicts.length > 0);
    assert.deepEqual(conflicts[0], ['a.txt']);
    await put(local, 'a.txt', 'theirs');
    await put(local, 'b.txt', 'b');
    await until('the next change', holds(remote, 'b.txt', 'b'));

    f.session.state = 'closed';
    await fsp.rm(remote, { recursive: true });
    await put(local, 'c.txt', 'c');
    await assert.rejects(watch.done);
    assert.equal(errors.length, 1);
    await watch.stop();
    await fsp.mkdir(remote);
  });
});

test('only syncs the picked paths, at the reviewed version', async () => {
  const [local, remote, state] = await Promise.all([tmpdir(), tmpdir(), tmpdir()]);
  try {
    for (const p of ['src/a', 'src/b', 'c', 'd']) await put(local, p, 'one');
    const sb = await Sandbox.connect(ID, fakeSandbox(remote).opts);
    await sb.sync(local, { stateDir: state });
    for (const p of ['src/a', 'src/b', 'c']) await put(remote, p, 'theirs');
    await put(local, 'd', 'mine');
    const plan = await sb.sync(local, { stateDir: state, dryRun: true });
    const version = plan.planned.find((o) => o.path === 'c')?.version;
    assert.ok(version);

    let r = await sb.sync(local, { stateDir: state, only: ['./src/'] });
    assert.equal(r.applied, true);
    assert.deepEqual([r.leftOut, r.inSync], [['c', 'd'], 0]);
    assert.deepEqual([await read(local, 'src/a'), await read(local, 'src/b'), await read(local, 'c'), await read(remote, 'd')], ['theirs', 'theirs', 'one', 'one']);

    await put(remote, 'c', 'changed since');
    await assert.rejects(sb.sync(local, { stateDir: state, only: [{ path: 'c', version }] }), /changed c since/);
    await assert.rejects(sb.sync(local, { stateDir: state, only: ['../x'] }), /not a path/);
    assert.equal(await read(local, 'c'), 'one');

    r = await sb.sync(local, { stateDir: state });
    assert.deepEqual([r.applied, r.leftOut, await read(local, 'c'), await read(remote, 'd')], [true, [], 'changed since', 'mine']);
  } finally {
    await Promise.all([local, remote, state].map((d) => fsp.rm(d, { recursive: true, force: true })));
  }
});

test('directories are planned the way pkg/wsync plans them', () => {
  const files = (paths: string[] | null): w.Index => w.newIndex((paths ?? []).map((p) => ({ path: p, type: 'file', hash: w.hashLink(p) })));
  const side = (s: { dirs: Record<string, boolean>; files: string[] | null; after: string[] | null }): DirSide => ({ dirs: new Map(Object.entries(s.dirs)), files: files(s.files), after: files(s.after) });
  assert.ok(V.dirs.length > 0);
  for (const c of V.dirs) {
    const p = planDirs(c.base ?? [], files(c.base_files), side(c.local), side(c.remote), c.direction);
    const want = c.plan;
    assert.deepEqual([p.pushMake, p.pushRemove, p.pullMake, p.pullRemove, p.base], [want.push_make ?? [], want.push_remove ?? [], want.pull_make ?? [], want.pull_remove ?? [], want.base ?? []], c.name);
  }
});

test('Sandbox.sync makes and removes empty directories on both sides', async () => {
  await pair({}, async ({ local, remote, state, sb }) => {
    const mk = (root: string, d: string) => fsp.mkdir(path.join(root, d), { recursive: true });
    const has = (root: string, d: string) => existsSync(path.join(root, d));
    await mk(local, 'here/deep');
    await mk(remote, 'there');
    await put(local, '.gitignore', '*.log\n');
    await put(local, 'logs/x.log', 'x');
    let r = await sb.sync(local, { stateDir: state });
    assert.deepEqual(r.planned, [
      { side: 'push', op: 'put', path: '.gitignore' },
      { side: 'pull', op: 'mkdir', path: 'there' },
      { side: 'push', op: 'mkdir', path: 'here/deep' },
    ]);
    assert.ok(has(remote, 'here/deep') && has(local, 'there') && !has(remote, 'logs'));
    assert.equal((await sb.sync(local, { stateDir: state })).planned.length, 0);

    // Removed on one side, removed on the other.
    await fsp.rm(path.join(local, 'here'), { recursive: true });
    await fsp.rm(path.join(remote, 'there'), { recursive: true });
    r = await sb.sync(local, { stateDir: state });
    assert.deepEqual(r.planned.map((o) => `${o.side} ${o.op} ${o.path}`), ['pull rmdir there', 'push rmdir here/deep']);
    assert.ok(!has(remote, 'here') && !has(local, 'there') && has(local, 'logs/x.log'));
    assert.equal((await sb.sync(local, { stateDir: state })).planned.length, 0);

    // A directory whose last file is deleted stays where it was left.
    await put(local, 'kept/f', 'f');
    await sb.sync(local, { stateDir: state });
    await fsp.rm(path.join(local, 'kept/f'));
    await sb.sync(local, { stateDir: state });
    assert.ok(has(remote, 'kept') && !has(remote, 'kept/f') && has(local, 'kept'));

    // The sandbox directory does not exist yet.
    const only = path.join(local, 'here-only');
    await mk(local, 'here-only/empty');
    r = await sb.sync(only, { stateDir: state, to: 'fresh' });
    assert.ok(r.applied && has(remote, 'fresh/empty'));
  });
});

test('Sandbox.sync leaves empty directories alone with a session from before them', async () => {
  for (const old of ['refused', 'unknown'] as const) {
    const [local, remote, state] = [await tmpdir(), await tmpdir(), await tmpdir()];
    try {
      const f = fakeSandbox(remote, old);
      const sb = await Sandbox.connect(ID, f.opts);
      await fsp.mkdir(path.join(local, 'empty'));
      await put(local, 'a.txt', 'a');
      const r = await sb.sync(local, { stateDir: state });
      assert.ok(r.applied);
      assert.deepEqual(r.planned, [{ side: 'push', op: 'put', path: 'a.txt' }], old);
      assert.ok(!existsSync(path.join(remote, 'empty')));
      const fresh = await sb.sync(local, { stateDir: state, to: 'fresh' });
      assert.deepEqual(fresh.planned, [{ side: 'push', op: 'put', path: 'a.txt' }], old);
    } finally {
      for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
    }
  }
});

test('making and removing directories passes through no link', async () => {
  const [root, outside] = [await tmpdir(), await tmpdir()];
  try {
    await fsp.mkdir(path.join(outside, 'd'));
    await fsp.symlink(outside, path.join(root, 'link'));
    await put(root, 'file', 'x');
    await put(root, 'full/f', 'x');
    await applyDirs(root, ['full', 'link', 'link/d'], ['link/new', 'file', 'file/under']);
    assert.deepEqual(await fsp.readdir(outside), ['d']);
    assert.ok(existsSync(path.join(root, 'full/f')) && existsSync(path.join(root, 'link')));
    await assert.rejects(applyDirs(root, ['../x'], []), /not a directory inside/);
  } finally {
    for (const d of [root, outside]) await fsp.rm(d, { recursive: true, force: true });
  }
});

for (const via of ['fork', 'checkpoint'] as const) {
  test(`the first sync of a session started from a ${via} compares with its source's last sync`, async () => {
    const [local, source, forked, stale, failed, state] = await Promise.all([tmpdir(), tmpdir(), tmpdir(), tmpdir(), tmpdir(), tmpdir()]);
    let failPush = false;
    try {
      for (const [p, text] of Object.entries({ 'a.txt': 'one\ntwo\nthree\n', 'b.txt': 'b', 'c.txt': 'c', 'gone.txt': 'g' })) await put(local, p, text);
      const from = fakeSandbox(source);
      const src = await Sandbox.connect(ID, from.opts);
      assert.equal((await src.sync(local, { stateDir: state })).inheritedFrom, undefined);
      const taken = new Date(Date.now() + 1).toISOString();
      const start = async (id: string, dir: string) => {
        await fsp.cp(source, dir, { recursive: true });
        const f = fakeSandbox(dir);
        const fetch = async (input: string | URL | Request, init?: RequestInit): Promise<Response> => {
          const url = String(input);
          if (failPush && url.includes('/files:sync')) throw new TypeError('the connection dropped');
          if (url.endsWith('/v1/sandbox-checkpoints/cp-1')) return Response.json({ source_sandbox_id: ID, created_at: taken });
          const res = await f.opts.fetch(url.replace(id, ID), init);
          if (!url.endsWith(`/v1/sandboxes/${id}`)) return res;
          const link = via === 'fork' ? { forked_from: ID } : { checkpoint_id: 'cp-1' };
          return Response.json({ ...((await res.json()) as object), id, created_at: taken, ...link });
        };
        return Sandbox.connect(id, { ...f.opts, fetch });
      };
      const fork = await start('1b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10', forked);
      const old = await start('2b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10', stale);
      // After a push that failed, the source's contents still merge the edits of both sides.
      failPush = true;
      const again = await start('3b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10', failed);
      await put(local, 'c.txt', 'mine');
      await assert.rejects(again.sync(local, { stateDir: state }));
      failPush = false;
      await put(local, 'a.txt', 'ONE\ntwo\nthree\n');
      await put(failed, 'a.txt', 'one\ntwo\nTHREE\n');
      assert.deepEqual((await again.sync(local, { stateDir: state })).merged, ['a.txt']);

      await put(local, 'a.txt', 'ONE\ntwo\nthree\n');
      await put(local, 'c.txt', 'mine');
      await put(forked, 'a.txt', 'one\ntwo\nTHREE\n');
      await put(forked, 'b.txt', 'fork');
      await fsp.rm(path.join(forked, 'gone.txt'));
      const r = await fork.sync(local, { stateDir: state });
      assert.equal(r.applied, true, JSON.stringify(r.conflicts));
      assert.equal(r.inheritedFrom, ID);
      for (const dir of [local, forked]) {
        assert.deepEqual([await read(dir, 'a.txt'), await read(dir, 'b.txt'), await read(dir, 'c.txt'), existsSync(path.join(dir, 'gone.txt'))], ['ONE\ntwo\nTHREE\n', 'fork', 'mine', false]);
      }

      // Synced again since the fork was taken: its older files are not edits.
      await new Promise((resolve) => setTimeout(resolve, 5));
      assert.equal((await src.sync(local, { stateDir: state, onConflict: 'local' })).applied, true);
      const later = await old.sync(local, { stateDir: state });
      assert.equal(later.applied, false);
      assert.deepEqual(later.conflicts.map((c) => c.path), ['a.txt', 'b.txt', 'c.txt']);
      assert.equal(await read(local, 'b.txt'), 'fork');
    } finally {
      for (const d of [local, source, forked, stale, failed, state]) await fsp.rm(d, { recursive: true, force: true });
    }
  });
}

test('clockOffset trusts this clock within the Date header\'s second', () => {
  const at = Date.UTC(2026, 11, 25, 10);
  const date = new Date(at).toUTCString();
  assert.equal(clockOffset(at + 500, at + 700, date), 0);
  assert.equal(clockOffset(at - 60_000, at - 59_000, date), 59_000);
  assert.equal(clockOffset(at + 60_000, at + 61_000, date), -59_000);
  assert.equal(clockOffset(at, at, null), 0);
});

test('Sandbox.runSynced sends the edits, runs the command and brings its files back', async () => {
  const [local, remote, state] = await Promise.all([tmpdir(), tmpdir(), tmpdir()]);
  try {
    await put(local, 'a.txt', 'mine');
    const f = fakeSandbox(remote);
    const runs: { cmd: string[]; workdir: string }[] = [];
    const fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
      const url = new URL(String(input));
      if (init.method === 'POST' && url.pathname.endsWith('/exec')) {
        assert.equal(await read(remote, 'a.txt'), 'mine');
        runs.push(JSON.parse(String(init.body)));
        await put(remote, 'report.txt', 'r');
        return Response.json({ handle: 'c1' });
      }
      if (url.pathname.endsWith('/exec/c1')) {
        const first = url.searchParams.get('stdout_offset') === '0';
        return Response.json({ handle: 'c1', running: false, exit_code: 2, stdout: first ? Buffer.from('out\n').toString('base64') : '', stderr: '', stdout_offset: 4, stderr_offset: 0 });
      }
      return f.opts.fetch(input, init);
    };
    const sb = await Sandbox.connect(ID, { ...f.opts, fetch });
    let r = await sb.runSynced(local, ['npm', 'test'], { stateDir: state, to: '/workspace' });
    assert.deepEqual([r.command?.exitCode, r.command?.stdout, r.after?.applied], [2, 'out\n', true]);
    assert.deepEqual([runs[0]?.cmd, runs[0]?.workdir], [['npm', 'test'], '/workspace']);
    assert.equal(await read(local, 'report.txt'), 'r');

    await put(local, 'a.txt', 'here');
    await put(remote, 'a.txt', 'there');
    r = await sb.runSynced(local, 'npm test', { stateDir: state });
    assert.equal(r.before.applied, false);
    assert.equal(r.command, undefined);
    assert.equal(runs.length, 1);
  } finally {
    for (const d of [local, remote, state]) await fsp.rm(d, { recursive: true, force: true });
  }
});
