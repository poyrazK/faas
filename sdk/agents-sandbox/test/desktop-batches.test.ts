// adr: 20261215080439 amendments 9 and 10 — files, batches and schedules of
// desktop runs: what the client sends and how it reads the answers.

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { test } from 'node:test';
import { gunzipSync } from 'node:zlib';

import { DesktopOneCallRuns, GregaleApiError } from '../src/index.js';
import type { SandboxApi } from '../src/api.js';

type Call = { method: string; path: string; json?: any; query?: any; body?: Uint8Array; headers?: Record<string, string> };

function runsAnswering(...answers: unknown[]): { runs: DesktopOneCallRuns; calls: Call[] } {
  const calls: Call[] = [];
  const api = {
    control: async (method: string, path: string, args: Omit<Call, 'method' | 'path'> = {}) => {
      calls.push({ method, path, ...args, ...(args.json ? { json: JSON.parse(JSON.stringify(args.json)) } : {}) });
      const answer = answers.shift();
      if (answer instanceof Error) throw answer;
      return answer;
    },
  } as unknown as SandboxApi;
  return { runs: new DesktopOneCallRuns(api), calls };
}

const goal = { goal: 'Enter invoices/{{file}}', integrationId: 'int-1', model: 'm' };
const run = {
  id: 'run-1', sandbox_id: 'sbx-1', state: 'queued', goal: 'g', model: 'm', steps: 0, max_steps: 40, created_at: '2026-12-29T00:00:00Z',
  usage: { calls: 0, input_tokens: 0, output_tokens: 0, cache_read_tokens: 0 },
};
const batch = {
  id: 'b-1', state: 'active', runs: { waiting: 1, active: 1, succeeded: 0, failed: 0, cancelled: 0 }, run: {}, created_at: '2026-12-29T00:00:00Z',
};

test('files are uploaded once and named to the run', async () => {
  const files = { 'orders.csv': 'id\n1\n', 'a.bin': new Uint8Array([1, 2]) };
  const { runs, calls } = runsAnswering(new GregaleApiError(404, {}), { id: 'snap-1' }, run, { id: 'snap-1' }, run);
  await runs.start({ ...goal, files });
  assert.deepEqual(calls.map((c) => `${c.method} ${c.path}`), [
    'GET /v1/sandbox-snapshots/source/lookup', 'POST /v1/sandbox-snapshots/source', 'POST /v1/desktop-runs',
  ]);
  const body = calls[1]!.body!;
  const sha256 = createHash('sha256').update(body).digest('hex');
  assert.deepEqual(calls[0]!.query, { bytes: body.length, sha256 });
  assert.equal(calls[1]!.headers?.['X-Content-SHA256'], sha256);
  assert.equal(gunzipSync(body).subarray(0, 5).toString(), 'a.bin');
  assert.equal(calls[2]!.json.snapshot_id, 'snap-1');
  assert.deepEqual(calls[2]!.json.files, ['orders.csv', 'a.bin']);

  // The same files again: found, so not sent.
  await runs.start({ ...goal, files });
  assert.deepEqual(calls.slice(3).map((c) => c.path), ['/v1/sandbox-snapshots/source/lookup', '/v1/desktop-runs']);
  assert.equal(calls[3]!.query.sha256, sha256);
});

test('another upload of the same files is waited for', async () => {
  const missing = () => new GregaleApiError(404, {});
  const { runs, calls } = runsAnswering(missing(), new GregaleApiError(409, { code: 'sandbox_not_ready' }), { id: 'snap-1' }, run);
  await runs.start({ ...goal, files: { a: 'x' } });
  assert.deepEqual(calls.map((c) => c.method), ['GET', 'POST', 'GET', 'POST']);
  assert.equal(calls[3]!.json.snapshot_id, 'snap-1');

  const refused = runsAnswering(missing(), new GregaleApiError(409, { code: 'other' }));
  await assert.rejects(refused.runs.start({ ...goal, files: { a: 'x' } }), GregaleApiError);
  assert.equal(refused.calls.length, 2);
});

test('a refused lookup is not taken for a missing snapshot', async () => {
  const { runs, calls } = runsAnswering(new GregaleApiError(403, {}));
  await assert.rejects(runs.start({ ...goal, files: { a: 'x' } }), GregaleApiError);
  assert.equal(calls.length, 1);
  await assert.rejects(runs.start({ ...goal, files: { a: 'x' }, snapshot: { id: 's' } }), /not both/);
});

test('a batch and a schedule carry the run and its snapshot', async () => {
  const { runs, calls } = runsAnswering(batch, batch, {
    name: 'morning', cron: '0 9 * * *', timezone: 'UTC', paused: false,
  }, undefined);
  const snapshot = { id: 'snap-1', files: ['invoices'] };
  const created = await runs.batches.create({ ...goal, snapshot }, [{ file: 'a.pdf' }, { file: 'b.pdf' }]);
  assert.equal(created.runs.waiting, 1);
  await runs.batches.cancel('b-1');
  await runs.schedules.set('morning', { cron: '0 9 * * *', run: { ...goal, snapshot } });
  await runs.schedules.delete('morning');
  const wire = { goal: goal.goal, integration_id: 'int-1', model: 'm', snapshot_id: 'snap-1', files: ['invoices'] };
  assert.deepEqual(calls.map(({ method, path, json }) => ({ method, path, json })), [
    { method: 'POST', path: '/v1/desktop-run-batches', json: { run: wire, inputs: [{ file: 'a.pdf' }, { file: 'b.pdf' }] } },
    { method: 'POST', path: '/v1/desktop-run-batches/b-1/cancel', json: undefined },
    { method: 'PUT', path: '/v1/desktop-run-schedules/morning', json: { cron: '0 9 * * *', run: wire } },
    { method: 'DELETE', path: '/v1/desktop-run-schedules/morning', json: undefined },
  ]);
});
