// adr: 20270102090000 §2, §3 — createSnapshot keeps the whole sandbox, and
// Result.chart is a figure's data.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { Result, Sandbox, UnsupportedError } from '../src/index.js';

const ID = '0b0e6a1c-2f6a-4c8e-9d43-000000000001';
const OLD = '0b0e6a1c-2f6a-4c8e-9d43-00000000aaaa';
const OTHER = `snapshot-${'a'.repeat(24)}`;

function setup(mode: 'on' | 'off' | 'fails' = 'on') {
  const fake = {
    created: {} as Record<string, unknown>,
    checkpoints: [
      { id: 'k0', name: 'warm-env', state: 'ready', source_sandbox_id: ID },
      { id: 'k1', name: OTHER, state: 'ready', source_sandbox_id: 'other' },
      { id: 'k2', name: `snapshot-${'b'.repeat(24)}`, state: 'saving', source_sandbox_id: ID },
    ],
  };
  const answer = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const { pathname: path } = new URL(String(input));
    const method = init.method ?? 'GET';
    if (path === `/v1/sandboxes/${ID}/checkpoints`) {
      if (mode === 'off') return Response.json({ code: 'sandbox_unsupported', status: 422, detail: 'sandbox checkpoints are not available to this account yet' }, { status: 422 });
      const k = { id: 'k9', name: JSON.parse(String(init.body)).name as string, state: mode === 'fails' ? 'failed' : 'ready', source_sandbox_id: ID };
      fake.checkpoints.unshift(k);
      return Response.json(k, { status: 202 });
    }
    if (path === '/v1/sandbox-checkpoints') return Response.json({ items: fake.checkpoints });
    if (path.startsWith('/v1/sandbox-checkpoints/')) {
      const at = fake.checkpoints.findIndex((k) => k.name === path.split('/').pop());
      if (at < 0) return Response.json({ code: 'sandbox_checkpoint_not_found', status: 404 }, { status: 404 });
      if (method !== 'DELETE') return Response.json(fake.checkpoints[at]);
      fake.checkpoints.splice(at, 1);
      return new Response(null, { status: 204 });
    }
    if (path.endsWith('/workspace:persist')) return Response.json({ snapshot_id: OLD });
    if (method === 'POST' && path === '/v1/sandboxes') fake.created = JSON.parse(String(init.body));
    const soon = new Date(Date.now() + 900_000).toISOString();
    return Response.json({
      id: ID, state: 'ready', kind: 'ephemeral', preset: 'codex', ram_mb: 1024, network: { mode: 'registries' },
      expires_at: soon, created_at: '2027-01-02T00:00:00Z', token: 'sbx', token_expires_at: soon,
    });
  };
  return { fake, opts: { apiKey: 'k', apiBase: 'https://api.test', fetch: answer as typeof fetch } };
}

test('createSnapshot keeps the whole sandbox, and create starts from it as E2B does', async () => {
  const { fake, opts } = setup();
  const sbx = await Sandbox.create(opts);
  const { snapshotId } = await sbx.createSnapshot();
  assert.match(snapshotId, /^snapshot-[0-9a-f]{24}$/);
  await Sandbox.create(snapshotId, { ...opts, metadata: { a: 'b' } });
  assert.deepEqual(fake.created, { checkpoint: snapshotId, labels: { a: 'b' } });
  await Sandbox.create({ ...opts, snapshotId });
  assert.deepEqual(fake.created, { checkpoint: snapshotId });
  await Sandbox.create({ ...opts, snapshotId: OLD });
  assert.deepEqual(fake.created, { preset: 'codex', snapshot_id: OLD });
  const page = sbx.listSnapshots();
  assert.deepEqual(await page.nextItems(), [{ snapshotId }]);
  assert.equal(page.hasNext, false);
  assert.deepEqual(await Sandbox.listSnapshots(opts).nextItems(), [{ snapshotId }, { snapshotId: OTHER }]);
  assert.deepEqual(await Sandbox.listSnapshots({ ...opts, sandboxId: 'other' }).nextItems(), [{ snapshotId: OTHER }]);
  assert.equal(await Sandbox.deleteSnapshot(snapshotId, opts), true);
  assert.equal(await Sandbox.deleteSnapshot(snapshotId, opts), false);
  // A checkpoint someone named is not a snapshot to delete here.
  await assert.rejects(Sandbox.deleteSnapshot('warm-env', opts), /not a createSnapshot id/);
  assert.deepEqual(await sbx.createSnapshot({ workspaceOnly: true }), { snapshotId: OLD });
});

test('createSnapshot never saves less in silence, nor leaves a failed one behind', async () => {
  const off = setup('off');
  await assert.rejects((await Sandbox.create(off.opts)).createSnapshot(), (err: Error) => {
    assert.ok(err instanceof UnsupportedError);
    assert.match(err.message, /^createSnapshot is not supported on Gregale: sandbox checkpoints are not available to this account yet\. createSnapshot\(\{ workspaceOnly: true \}\)/);
    return true;
  });
  const sbx = await Sandbox.create(off.opts);
  await assert.rejects(sbx.createSnapshot({ mode: 'filesystem' } as never), UnsupportedError);
  const fails = setup('fails');
  await assert.rejects((await Sandbox.create(fails.opts)).createSnapshot(), /failed/);
  assert.equal(fails.fake.checkpoints.length, 3);
});

test('a figure comes with its chart', () => {
  const chart = {
    type: 'bar', title: 'Sales', x_label: 'Year', y_label: 'Units', x_unit: null, y_unit: null,
    elements: [{ label: '2025', group: 'A', value: 3 }],
  };
  const result = new Result({ 'image/png': 'x', 'application/vnd.gregale.chart+json': chart }, false);
  assert.deepEqual(result.formats(), ['png', 'chart']);
  assert.ok(result.chart?.type === 'bar');
  assert.equal(result.chart.elements[0]!.value, 3);
  assert.equal(new Result({ 'image/png': 'x' }, false).chart, undefined);
});
