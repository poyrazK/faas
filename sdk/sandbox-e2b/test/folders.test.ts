// adr: 20261225190000: a folder saved from one session and mounted in others.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { Sandbox } from '../src/index.js';

const ID = '11111111-2222-4333-8444-555555555555';
const SNAP = '193cacae-17d5-41b7-a351-47e4a9d077cc';

function fake(mountStatus = 201) {
  const calls: { method: string; path: string; body?: unknown }[] = [];
  const fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const path = new URL(String(input)).pathname;
    const body = typeof init.body === 'string' && init.body ? JSON.parse(init.body) : undefined;
    const method = init.method ?? 'GET';
    calls.push({ method, path, body });
    const json = (status: number, value: unknown) => new Response(status === 204 ? null : JSON.stringify(value), { status, headers: { 'Content-Type': 'application/json' } });
    if (path.endsWith('/workspace:persist')) return json(201, { snapshot_id: SNAP });
    if (path.endsWith('/folders')) return json(mountStatus, mountStatus === 201 ? { path: '/workspace/deps' } : { code: 'sandbox_directory_not_empty', status: mountStatus });
    if (method === 'DELETE') return json(204, null);
    return json(200, { id: ID, state: 'ready', token: 'tok', token_expires_at: '2099-01-01T00:00:00Z', preset: 'codex' });
  };
  return { calls, opts: { apiKey: 'key-1', apiBase: 'https://api.gregale.test', fetch: fetch as typeof globalThis.fetch } };
}

test('snapshotFolder saves one folder; create mounts it before it returns', async () => {
  const f = fake();
  const sbx = await Sandbox.create({ ...f.opts, folders: [{ snapshotId: SNAP, path: '/workspace/deps' }] });
  const mounts = f.calls.filter((c) => c.path === `/v1/sandboxes/${ID}/folders`);
  assert.deepEqual(mounts.map((c) => c.body), [{ snapshot_id: SNAP, path: '/workspace/deps' }]);
  assert.ok(!('folders' in (f.calls[0]?.body as object)));

  assert.deepEqual(await sbx.snapshotFolder('/workspace/deps'), { snapshotId: SNAP });
  assert.deepEqual(f.calls.at(-1)?.body, { path: '/workspace/deps' });
  assert.deepEqual(await sbx.mountFolder(SNAP, 'deps'), { path: '/workspace/deps' });
});

test('a session whose folder does not mount is closed', async () => {
  const f = fake(409);
  await assert.rejects(Sandbox.create({ ...f.opts, folders: [{ snapshotId: SNAP, path: 'deps' }] }));
  assert.equal(f.calls.at(-1)?.method, 'DELETE');
});
