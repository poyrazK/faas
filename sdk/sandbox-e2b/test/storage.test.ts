// adr: 20261209094558 — Gregale-only checkpoint and named-volume management
// in the E2B shim: list, get and delete checkpoints; create, read, version,
// grow and delete volumes. Off for an account (switch or flag), calls throw
// UnsupportedError or NotFoundError, and delete never reads that as "none".

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { NotFoundError, Sandbox, UnsupportedError, Volume } from '../src/index.js';

const API = 'https://api.gregale.test';

type Call = { method: string; path: string; body?: unknown };

function fake(answer: (c: Call) => { status: number; body?: unknown }) {
  const calls: Call[] = [];
  const fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const c: Call = { method: init.method ?? 'GET', path: url.pathname, body: typeof init.body === 'string' ? JSON.parse(init.body) : undefined };
    calls.push(c);
    const a = answer(c);
    return new Response(a.status === 204 ? null : JSON.stringify(a.body ?? {}), { status: a.status, headers: { 'Content-Type': 'application/json' } });
  };
  return { calls, opts: { apiKey: 'key-1', apiBase: API, fetch: fetch as typeof globalThis.fetch } };
}

const vol = { id: 'v-1', name: 'data', size_gb: 10, stored_bytes: 0, created_at: '2026-12-16T00:00:00Z' };

test('Volume creates, reads, lists versions, publishes, grows and deletes', async () => {
  const f = fake((c) => {
    if (c.method === 'POST' && c.path === '/v1/sandbox-volumes') return { status: 201, body: vol };
    if (c.method === 'GET' && c.path === '/v1/sandbox-volumes') return { status: 200, body: { items: [vol] } };
    if (c.method === 'GET' && c.path === '/v1/sandbox-volumes/data') return { status: 200, body: vol };
    if (c.method === 'GET' && c.path === '/v1/sandbox-volumes/data/versions') return { status: 200, body: { items: [{ id: 'vv-1', state: 'stored', size_bytes: 5, created_at: 'x' }] } };
    if (c.method === 'POST' && c.path === '/v1/sandbox-volumes/data/versions') return { status: 202, body: { ...vol, version_requested_at: 'now' } };
    if (c.method === 'PATCH' && c.path === '/v1/sandbox-volumes/data') return { status: 200, body: { ...vol, size_gb: 20 } };
    if (c.method === 'DELETE' && c.path === '/v1/sandbox-volumes/data') return { status: 204 };
    if (c.method === 'DELETE') return { status: 404, body: { code: 'sandbox_volume_not_found' } };
    return { status: 500 };
  });
  assert.equal((await Volume.create('data', { ...f.opts, sizeGb: 10, metadata: { team: 'a' } })).id, 'v-1');
  assert.deepEqual(f.calls[0]?.body, { name: 'data', size_gb: 10, labels: { team: 'a' } });
  assert.equal((await Volume.list(f.opts)).length, 1);
  assert.equal((await Volume.get('data', f.opts)).name, 'data');
  assert.equal((await Volume.listVersions('data', f.opts))[0]?.id, 'vv-1');
  assert.equal((await Volume.publish('data', f.opts)).version_requested_at, 'now');
  assert.equal((await Volume.grow('data', 20, f.opts)).size_gb, 20);
  assert.deepEqual(f.calls.at(-1)?.body, { size_gb: 20 });
  assert.equal(await Volume.delete('data', f.opts), true);
  assert.equal(await Volume.delete('gone', f.opts), false);
});

test('Sandbox lists, reads and deletes checkpoints', async () => {
  const k = { id: 'kp-1', name: 'warm', state: 'ready', disk_only: true, expires_at: '2027-01-26T00:00:00Z' };
  const f = fake((c) => {
    if (c.method === 'GET' && c.path === '/v1/sandbox-checkpoints') return { status: 200, body: { items: [k] } };
    if (c.method === 'GET' && c.path === '/v1/sandbox-checkpoints/warm') return { status: 200, body: k };
    if (c.method === 'DELETE' && c.path === '/v1/sandbox-checkpoints/warm') return { status: 204 };
    return { status: 404, body: { code: 'sandbox_checkpoint_not_found' } };
  });
  assert.equal((await Sandbox.listCheckpoints(f.opts))[0]?.name, 'warm');
  assert.equal((await Sandbox.getCheckpoint('warm', f.opts)).state, 'ready');
  assert.equal((await Sandbox.getCheckpoint('warm', f.opts)).expires_at, '2027-01-26T00:00:00Z');
  assert.equal(await Sandbox.deleteCheckpoint('warm', f.opts), true);
  assert.equal(await Sandbox.deleteCheckpoint('cold', f.opts), false);
  await assert.rejects(Sandbox.getCheckpoint('cold', f.opts), NotFoundError);
});

test('off for the account: unsupported or a hidden route, never "none"', async () => {
  const off = fake(() => ({ status: 422, body: { code: 'sandbox_unsupported', detail: 'named sandbox volumes are not available on this platform yet' } }));
  await assert.rejects(Volume.create('data', off.opts), UnsupportedError);
  await assert.rejects(Volume.delete('data', off.opts), UnsupportedError);
  const hidden = fake(() => ({ status: 404, body: { code: 'not_found', detail: 'no such API route' } }));
  await assert.rejects(Volume.delete('data', hidden.opts), NotFoundError);
  await assert.rejects(Sandbox.deleteCheckpoint('warm', hidden.opts), NotFoundError);
});
