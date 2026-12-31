// adr: 20261228053000 — a named volume's rollback, comparison and files
// without a session: each change waits until the volume has it, or throws with
// the reason it could not be made.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { GregaleSandboxClient, type VolumeFiles } from '../src/index.js';

function fake(answer: (line: string, n: number) => unknown) {
  const calls: { line: string; body: string }[] = [];
  const fetch = (async (input: string | URL | Request, init: RequestInit = {}) => {
    const url = new URL(String(input));
    const line = `${init.method ?? 'GET'} ${url.pathname.replace('/v1/sandbox-volumes/data', '')}${url.search}`;
    calls.push({ line, body: init.body === undefined || init.body === null ? '' : await new Response(init.body).text() });
    const a = answer(line, calls.length);
    return new Response(a instanceof Uint8Array ? a : JSON.stringify(a));
  }) as typeof globalThis.fetch;
  return { calls, client: new GregaleSandboxClient({ apiKey: 'k', apiBase: 'https://api.gregale.test', fetch }) };
}

const pending = { id: 'up-1', operation: 'move', path: '/a', to_path: '/b', state: 'pending' };

test('volume file changes wait until they are applied', async () => {
  for (const [call, line, body] of [
    [(v: VolumeFiles, o: object) => v.write('/a', 'text', { ...o, mode: 0o600 }), 'PUT /files?path=%2Fa&mode=600', 'text'],
    [(v: VolumeFiles, o: object) => v.delete('/a', o), 'DELETE /files?path=%2Fa', ''],
    [(v: VolumeFiles, o: object) => v.delete('/a', { ...o, recursive: true }), 'DELETE /files?path=%2Fa&recursive=true', ''],
    [(v: VolumeFiles, o: object) => v.move('/a', '/b', o), 'POST /files:move', '{"from":"/a","to":"/b"}'],
    [(v: VolumeFiles, o: object) => v.mkdir('/a', o), 'POST /files:mkdir', '{"path":"/a"}'],
  ] as const) {
    const f = fake((l) => (l.startsWith('GET') ? { ...pending, state: 'applied', version: 'v-2' } : pending));
    const done = await call(f.client.volumeFiles('data'), {});
    assert.deepEqual([done.version, done.toPath], ['v-2', '/b']);
    assert.deepEqual(f.calls, [{ line, body }, { line: 'GET /uploads/up-1', body: '' }]);
    const once = fake(() => pending);
    assert.equal((await call(once.client.volumeFiles('data'), { wait: false })).state, 'pending');
    assert.equal(once.calls.length, 1);
  }
  const failed = fake(() => ({ ...pending, state: 'failed', error: 'nothing is at this path' }));
  await assert.rejects(failed.client.volumeFiles('data').delete('/a'), /nothing is at this path/);
  await assert.rejects(fake(() => pending).client.volumeFiles('data').mkdir('/a', { timeoutMs: 1 }), /within 1 ms/);
});

test('a volume rollback waits for the new version', async () => {
  const at = (id: string, copy?: string) => ({ id: 'v', name: 'data', size_gb: 1, stored_bytes: 0, created_at: 'x', copy_from_version: copy, latest_version: { id, state: 'stored', size_bytes: 1, created_at: 'x' } });
  const f = fake((l) => (l.startsWith('POST') ? at('new', 'old') : at('newest')));
  assert.equal((await f.client.rollbackVolume('data', 'old')).latestVersion?.id, 'newest');
  assert.deepEqual(f.calls, [{ line: 'POST /rollback', body: '{"version":"old"}' }, { line: 'GET ', body: '' }]);
  await assert.rejects(fake((l) => (l.startsWith('POST') ? at('new', 'old') : at('new'))).client.rollbackVolume('data', 'old'), /unchanged/);
  const same = fake(() => at('old'));
  await same.client.rollbackVolume('data', 'old');
  assert.equal(same.calls.length, 1, 'it already is that version');
});

test('volume files are listed, read and compared', async () => {
  const f = fake((l, n) => {
    if (l.includes('files:list')) return n === 1 ? { version: 'v-9', items: [{ name: 'a', size_bytes: 3 }], next_cursor: 'YQ' } : { version: 'v-9', items: [{ name: 'b' }] };
    if (l.includes('files:diff')) return { from: 'v-1', to: 'v-9', path: '/m', items: [{ path: '/m/a', change: 'added', to: { name: 'a', size_bytes: 3 } }] };
    return new Uint8Array([1, 2, 255]);
  });
  const files = f.client.volumeFiles('data');
  assert.deepEqual((await files.list('/m')).map((x) => [x.name, x.sizeBytes]), [['a', 3], ['b', undefined]]);
  assert.equal(f.calls[1]?.line, 'GET /files:list?path=%2Fm&version=v-9&cursor=YQ');
  assert.deepEqual([...(await files.read('/m/a', { version: 'v-1' }))], [1, 2, 255]);
  assert.equal(f.calls[2]?.line, 'GET /files?path=%2Fm%2Fa&version=v-1');
  const d = await files.diff('v-1', { path: '/m' });
  assert.deepEqual([d.changes[0]?.to?.sizeBytes, d.truncated], [3, false]);
  assert.equal(f.calls[3]?.line, 'GET /files:diff?from=v-1&path=%2Fm');
});
