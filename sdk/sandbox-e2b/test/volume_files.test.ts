// adr: 20261228053000 — a named volume's rollback, comparison and files
// without a session: each change waits until the volume has it, or throws
// with the reason it could not be made.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { SandboxError, TimeoutError, Volume } from '../src/index.js';

type Call = { line: string; body: string };

function fake(answer: (line: string, n: number) => unknown) {
  const calls: Call[] = [];
  const fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const line = `${init.method ?? 'GET'} ${url.pathname.replace('/v1/sandbox-volumes/data', '')}${url.search}`;
    calls.push({ line, body: init.body === undefined || init.body === null ? '' : await new Response(init.body).text() });
    const a = answer(line, calls.length);
    return new Response(a instanceof Uint8Array ? a : JSON.stringify(a));
  };
  return { calls, opts: { apiKey: 'k', apiBase: 'https://api.gregale.test', fetch: fetch as typeof globalThis.fetch } };
}

const pending = { id: 'up-1', path: '/a', state: 'pending' };

test('file changes wait until they are applied', async () => {
  for (const [call, line, body] of [
    [(o: object) => Volume.writeFile('data', '/a', 'text', { ...o, mode: 0o600 }), 'PUT /files?path=%2Fa&mode=600', 'text'],
    [(o: object) => Volume.writeFile('data', '/a', new Uint8Array(), o), 'PUT /files?path=%2Fa', ''],
    [(o: object) => Volume.deleteFile('data', '/a', o), 'DELETE /files?path=%2Fa', ''],
    [(o: object) => Volume.deleteFile('data', '/a', { ...o, recursive: true }), 'DELETE /files?path=%2Fa&recursive=true', ''],
    [(o: object) => Volume.moveFile('data', '/a', '/b', o), 'POST /files:move', '{"from":"/a","to":"/b"}'],
    [(o: object) => Volume.makeDir('data', '/a', o), 'POST /files:mkdir', '{"path":"/a"}'],
  ] as const) {
    const f = fake((l) => (l.startsWith('GET') ? { ...pending, state: 'applied', version: 'v-2' } : pending));
    assert.equal((await call(f.opts)).version, 'v-2');
    assert.deepEqual(f.calls, [{ line, body }, { line: 'GET /uploads/up-1', body: '' }]);
    const once = fake(() => pending);
    assert.equal((await call({ ...once.opts, wait: false })).state, 'pending');
    assert.equal(once.calls.length, 1);
  }
  const failed = fake(() => ({ ...pending, state: 'failed', error: 'nothing is at this path' }));
  await assert.rejects(Volume.deleteFile('data', '/a', failed.opts), (e) => e instanceof SandboxError && /nothing is at this path/.test(e.message));
  await assert.rejects(Volume.makeDir('data', '/a', { ...fake(() => pending).opts, waitMs: 1 }), TimeoutError);
});

test('rollback waits for the new version', async () => {
  const at = (id: string, copy?: string) => ({ id: 'v', name: 'data', copy_from_version: copy, latest_version: { id } });
  const f = fake((l) => (l.startsWith('POST') ? at('new', 'old') : at('newest')));
  assert.equal((await Volume.rollback('data', 'old', f.opts)).latest_version?.id, 'newest');
  assert.deepEqual(f.calls.map((c) => c.line), ['POST /rollback', 'GET ']);
  assert.equal(f.calls[0]?.body, '{"version":"old"}');
  await assert.rejects(Volume.rollback('data', 'old', fake((l) => (l.startsWith('POST') ? at('new', 'old') : at('new'))).opts), /unchanged/);
  const same = fake(() => at('old'));
  await Volume.rollback('data', 'old', same.opts);
  assert.equal(same.calls.length, 1, 'it already is that version');
});

test('files are listed, read and compared', async () => {
  const f = fake((l, n) => {
    if (l.includes('files:list')) return n === 1 ? { version: 'v-9', items: [{ name: 'a' }], next_cursor: 'YQ' } : { version: 'v-9', items: [{ name: 'b' }] };
    if (l.includes('files:diff')) return { from: 'v-1', to: 'v-9', path: '/m', items: [{ path: '/m/a', change: 'added' }] };
    return new Uint8Array([1, 2, 255]);
  });
  assert.deepEqual((await Volume.listFiles('data', '/m', f.opts)).map((x) => x.name), ['a', 'b']);
  assert.equal(f.calls[1]?.line, 'GET /files:list?path=%2Fm&version=v-9&cursor=YQ');
  assert.deepEqual([...(await Volume.readFile('data', '/m/a', { ...f.opts, version: 'v-1' }))], [1, 2, 255]);
  assert.equal(f.calls[2]?.line, 'GET /files?path=%2Fm%2Fa&version=v-1');
  assert.equal((await Volume.diff('data', 'v-1', { ...f.opts, path: '/m' })).items[0]?.change, 'added');
  assert.equal(f.calls[3]?.line, 'GET /files:diff?from=v-1&path=%2Fm');
});
