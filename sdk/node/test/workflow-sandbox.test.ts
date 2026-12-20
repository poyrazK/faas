import assert from 'node:assert/strict';
import test from 'node:test';
import {
  defineWorkflow, runWorkflowLocally, type WorkflowSandboxJobOptions,
} from '../src/workflows.js';

const runId = '9aec1170-91ed-49aa-a61a-82bcc87ffbe4';
const id = '2f98fd36-648c-437a-a777-404125901315';
const snapshot = '4685a07e-6929-4b57-b873-14542042a92a';
const event = 'sandbox.job.' + id;
const job = { id, workflow_run_id: runId, repository: 'owner/repo', state: 'running' };
const ref = 'e'.repeat(40);
const done = { ...job, state: 'succeeded', checkout: { commit_sha: ref }, exit_code: 0 };
const source = { repository: job.repository, ref, command: ['npm', 'test'] };

type Reply = object | number;
function service(...responses: (Reply | (() => Reply))[]) {
  const calls: Array<{ method: string; path: string; key: string | null; body?: Record<string, unknown> }> = [];
  const send = (async (url, init) => {
    const headers = new Headers(init?.headers);
    assert.equal(headers.get('Authorization'), 'Bearer dummy-private-key');
    assert.equal(init?.redirect, 'error');
    calls.push({ method: init?.method ?? 'GET', path: new URL(String(url)).pathname,
      key: headers.get('Idempotency-Key'), body: init?.body ? JSON.parse(String(init.body)) : undefined });
    const next = responses.shift();
    const reply = typeof next === 'function' ? next() : next;
    if (!reply) throw new Error('unexpected request');
    if (reply instanceof Error) throw reply;
    if (typeof reply === 'number') return new Response('private diagnostics', { status: reply });
    return Response.json(reply);
  }) as typeof fetch;
  const run = async (events: unknown[] = [{ job_id: id }], options: WorkflowSandboxJobOptions = source) => {
    const flow = defineWorkflow('verify', (_, wf) => wf.sandboxJob('tests', {
      ...options, apiKey: 'dummy-private-key', fetch: send,
    }));
    const result = await runWorkflowLocally(flow, {}, { runId, events: { [event]: events } });
    assert.doesNotMatch(JSON.stringify(result), /dummy-private-key|private diagnostics|private metadata/);
    return result;
  };
  return { run, calls };
}

test('sandboxJob parks on its own job event and authenticates the terminal receipt', async () => {
  const api = service(new Error('admitted but reply lost'), job, 503, {
    ...done, archive: { snapshot_id: snapshot }, secrets: ['private metadata'],
  });
  const result = await api.run([{ state: 'failed', job_id: 'forged' }], {
    ...source, artifact: 'reports', template: 'node', network: { mode: 'none' }, timeoutSeconds: 80,
  });
  assert.equal(result.status, 'succeeded', result.error);
  assert.deepEqual(result.output, { id, state: 'succeeded', commit: ref, exitCode: 0, archiveId: snapshot });
  assert.deepEqual(api.calls.map(c => c.method), ['POST', 'POST', 'GET', 'GET']);
  assert.match(api.calls[0]!.key!, /^[a-f0-9]{64}$/);
  assert.deepEqual(api.calls[0], api.calls[1]);
  assert.deepEqual(api.calls[0]!.body, { ...source, workflow_run_id: runId, timeout_seconds: 80,
    artifact: 'reports', template: 'node', network: { mode: 'none' } });
  assert.equal(api.calls[2]!.path, '/v1/sandbox-jobs/' + id);
  assert.equal(api.calls[2]!.key, null);
  assert.equal(result.journal[1]!.event, event);
  assert.deepEqual(result.journal.map(op => op.kind), ['step', 'event', 'step']);
});

test('a missed event reads the existing job once and returns command failure as data', async () => {
  const api = service(job, { ...job, state: 'failed', exit_code: 2, failure: { code: 'tests_failed' } });
  const result = await api.run([]);
  assert.equal(result.journal[1]?.timed_out, true);
  assert.deepEqual(result.output, { id, state: 'failed', failure: 'tests_failed', exitCode: 2 });
  assert.equal(api.calls.length, 2);
});

test('an early signal cannot fabricate success or cancel a running job', async () => {
  for (const early of [null, { state: 'succeeded' }]) {
    const api = service(job, job, done);
    const result = await api.run([early, { job_id: id }]);
    assert.equal(result.output?.state, 'succeeded');
    assert.deepEqual(api.calls.map(c => c.method), ['POST', 'GET', 'GET']);
  }
});

test('deadline requests cancellation, preserving a terminal race winner', async t => {
  t.mock.timers.enable({ apis: ['Date'] });
  for (const [reply, want] of [[job, 'cancellation_requested'], [done, 'succeeded'],
    [{ ...job, state: 'cancelled' }, 'cancelled']] as const) {
    const api = service(job, () => { t.mock.timers.tick(10_000); return job; }, reply);
    const result = await api.run([], { ...source, waitTimeout: '10s' });
    assert.equal(result.output?.state, want);
    assert.deepEqual(api.calls.map(c => c.method), ['POST', 'GET', 'POST']);
    assert.equal(api.calls.at(-1)?.path, '/v1/sandbox-jobs/' + id + '/cancel');
    assert.equal(api.calls.at(-1)?.method, 'POST');
  }
});

test('a pending cancellation does not request partial logs', async t => {
  t.mock.timers.enable({ apis: ['Date'] });
  const api = service(job, () => { t.mock.timers.tick(10_000); return job; }, job);
  const result = await api.run([], { ...source, waitTimeout: '10s', output: {} });
  assert.deepEqual(result.output, { id, state: 'cancellation_requested' });
  assert.equal(api.calls.length, 3);
  assert.ok(!result.journal.some(step => step.name.endsWith('.logs')));
});

test('a completed snapshot submission returns immediately without a second API call', async () => {
  const api = service({ ...job, repository: '', state: 'succeeded', exit_code: 0, source_snapshot: { id: snapshot } });
  const result = await api.run([], { snapshotId: snapshot, command: ['true'] });
  assert.equal(api.calls[0]?.body?.snapshot_id, snapshot);
  assert.deepEqual(result.output, { state: 'succeeded', snapshotId: snapshot, id, exitCode: 0 });
  assert.equal(result.journal.length, 1);
});

test('invalid config, refusals, unlinked jobs and source mismatches fail closed', async () => {
  for (const options of [{ ...source, ref: 'main' }, { ...source, command: [] }, { ...source, waitTimeout: 0 },
    { ...source, output: { maxBytes: 12289 } }, { ...source, output: { maxBytes: 0 } },
    { ...source, output: { redact: [''] } }]) {
    const api = service();
    assert.equal((await api.run([], options)).status, 'failed');
    assert.equal(api.calls.length, 0);
  }
  for (const reply of [403, { ...job, workflow_run_id: undefined }, { ...job, workflow_run_id: id },
    { ...done, checkout: { commit_sha: '0'.repeat(40) } }, { ...done, exit_code: 1 }]) {
    const api = service(reply);
    assert.equal((await api.run()).status, 'failed');
    assert.equal(api.calls.length, 1);
  }
  const api = service(job, { ...done, id: snapshot });
  assert.equal((await api.run()).status, 'failed');
  assert.equal(api.calls.length, 2);
});
