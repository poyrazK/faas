// adr: 20261226090000, 20261226110000 — recipes, batches and schedules of
// browser runs: what the client sends and how it reads the answers.

import assert from 'node:assert/strict';
import { test } from 'node:test';

import { BrowserRuns } from '../src/index.js';
import type { SandboxApi } from '../src/api.js';

type Call = { method: string; path: string; json?: unknown; query?: unknown };

function runsAnswering(...answers: unknown[]): { runs: BrowserRuns; calls: Call[] } {
  const calls: Call[] = [];
  const api = {
    control: async (method: string, path: string, args: { json?: unknown; query?: unknown } = {}) => {
      // As fetch sends it: undefined members are left out.
      calls.push(JSON.parse(JSON.stringify({ method, path, ...args })) as Call);
      return answers.shift();
    },
  } as unknown as SandboxApi;
  return { runs: new BrowserRuns(api), calls };
}

const recipe = {
  name: 'price', revision: 2, goal: 'Price of {{sku}}', start_url: 'https://shop.example.com', integration_id: 'int-1', model: 'm',
  inputs: ['sku'], step_count: 5, created_at: '2026-12-26T00:00:00Z', updated_at: '2026-12-26T00:00:00Z',
};
const batch = {
  id: 'b-1', state: 'finished', runs: { waiting: 0, active: 0, succeeded: 2, failed: 0, cancelled: 0 }, run: {}, created_at: '2026-12-26T00:00:00Z',
};

test('a run is saved as a recipe and repeated with other inputs', async () => {
  const run = {
    id: 'run-1', sandbox_id: 'sbx-1', state: 'queued', goal: 'g', model: 'm', steps: 0, max_steps: 40, created_at: '2026-12-26T00:00:00Z',
    usage: { calls: 0, input_tokens: 0, output_tokens: 0, cache_read_tokens: 0 },
    recipe: { name: 'price', revision: 2, steps: 5, state: 'model_took_over', stopped_at_step: 3, reason: 'why' },
  };
  const { runs, calls } = runsAnswering(recipe, run);
  const saved = await runs.recipes.save('price', { id: 'run-1', sandboxId: 'sbx-1' }, { inputs: { sku: '41' } });
  assert.equal(saved.stepCount, 5);
  assert.deepEqual(saved.credentials, []);
  const repeat = await runs.start({ recipe: 'price', inputs: { sku: '77' }, skipAnswer: true, signedRequests: true });
  assert.deepEqual(repeat.recipe, { name: 'price', revision: 2, steps: 5, state: 'model_took_over', stoppedAtStep: 3, reason: 'why' });
  assert.deepEqual(calls, [
    { method: 'POST', path: '/v1/browser-recipes', json: { name: 'price', sandbox_id: 'sbx-1', run_id: 'run-1', inputs: { sku: '41' } } },
    { method: 'POST', path: '/v1/browser-runs', json: { recipe: 'price', inputs: { sku: '77' }, skip_answer: true, signed_requests: true } },
  ]);
});

test('a batch starts a run for each input and is read to its last page', async () => {
  const item = (n: number, sku: string) => ({ n, inputs: { sku }, state: 'succeeded', run_id: `run-${n}`, answer: `$${n}` });
  const { runs, calls } = runsAnswering(batch, { ...batch, items: [item(1, '41')], next_after: 1 }, 
    { ...batch, runs: { ...batch.runs, goal_not_reached: 1 }, items: [{ ...item(2, '77'), goal_reached: false, goal_problem: 'out of stock' }] });
  const created = await runs.batches.create({ recipe: 'price' }, [{ sku: '41' }, { sku: '77' }]);
  const read = await runs.batches.get('b-1');
  assert.deepEqual(read.items.map((i) => [i.n, i.runId, i.answer]), [[1, 'run-1', '$1'], [2, 'run-2', '$2']]);
  assert.equal(created.runs.goalNotReached, 0);
  assert.deepEqual(read.items.map((i) => [i.goalReached, i.goalProblem]), [[undefined, undefined], [false, 'out of stock']]);
  assert.deepEqual(calls[0]?.json, { run: { recipe: 'price' }, inputs: [{ sku: '41' }, { sku: '77' }] });
  assert.deepEqual(calls[2]?.query, { after: 1 });
});

test('a schedule is set by name and says when it runs next', async () => {
  const { runs, calls } = runsAnswering({
    name: 'morning', cron: '0 9 * * 1-5', timezone: 'Europe/Istanbul', paused: false, next_run_at: '2026-12-28T06:00:00Z', last_error: 'missed',
  });
  const schedule = await runs.schedules.set('morning', { cron: '0 9 * * 1-5', timezone: 'Europe/Istanbul', run: { recipe: 'price' } });
  assert.equal(schedule.nextRunAt, '2026-12-28T06:00:00Z');
  assert.equal(schedule.lastError, 'missed');
  assert.deepEqual(calls, [{
    method: 'PUT', path: '/v1/browser-run-schedules/morning', json: { cron: '0 9 * * 1-5', timezone: 'Europe/Istanbul', run: { recipe: 'price' } },
  }]);
});
