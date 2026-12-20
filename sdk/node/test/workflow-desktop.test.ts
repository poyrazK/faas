// The wf.agent desktop tool (ADR-20261215080439, slice 2).
import test from 'node:test';
import assert from 'node:assert/strict';
import { desktopTool, NonRetryableError, type StepContext } from '../src/workflows.js';

const context: StepContext = { attempt: 1, idempotencyKey: 'workflow/run-1/tool-use_desktop-1' } as StepContext;

interface Seen { method: string; url: string; headers: Record<string, string>; body?: unknown }

function fakeAPI(responses: Array<{ status?: number; body: unknown }>) {
  const seen: Seen[] = [];
  const fetcher = (async (input: URL | string, init?: RequestInit) => {
    seen.push({
      method: init?.method ?? 'GET',
      url: String(input),
      headers: (init?.headers ?? {}) as Record<string, string>,
      ...(init?.body ? { body: JSON.parse(String(init.body)) } : {}),
    });
    const next = responses.shift();
    if (!next) throw new Error('unexpected request');
    return new Response(JSON.stringify(next.body), { status: next.status ?? 200, headers: { 'Content-Type': 'application/json' } });
  }) as typeof fetch;
  return { fetcher, seen };
}

const base = { sandboxId: 'sbx_1', integrationId: 'int_1', model: 'claude-sonnet-5-5', apiKey: 'gk_test', apiURL: 'https://api.test' };

test('desktopTool starts a run keyed to the step and waits for its answer', async () => {
  const { fetcher, seen } = fakeAPI([
    { status: 202, body: { id: 'run_1', state: 'queued' } },
    { body: { id: 'run_1', state: 'running' } },
    { body: { id: 'run_1', state: 'succeeded', answer: 'The invoice total is $42.' } },
  ]);
  const tool = desktopTool({ ...base, maxSteps: 12, attemptSeconds: 60, fetch: fetcher });
  assert.equal(tool.name, 'use_desktop');
  assert.equal(await tool.run({ goal: 'Read the invoice total' }, context), 'The invoice total is $42.');
  assert.equal(seen[0]!.method, 'POST');
  assert.equal(seen[0]!.url, 'https://api.test/v1/sandboxes/sbx_1/runs');
  assert.equal(seen[0]!.headers['Idempotency-Key'], context.idempotencyKey);
  assert.equal(seen[0]!.headers.Authorization, 'Bearer gk_test');
  assert.deepEqual(seen[0]!.body, { goal: 'Read the invoice total', integration_id: 'int_1', model: 'claude-sonnet-5-5', max_steps: 12 });
  assert.equal(seen[1]!.url, 'https://api.test/v1/sandboxes/sbx_1/runs/run_1?wait=25&state=queued');
  assert.equal(seen[2]!.url, 'https://api.test/v1/sandboxes/sbx_1/runs/run_1?wait=25&state=running');
});

test('desktopTool answers JSON text when a schema is set', async () => {
  const schema = { type: 'object', properties: { total: { type: 'number' } } };
  const { fetcher, seen } = fakeAPI([{ body: { id: 'run_2', state: 'succeeded', data: { total: 42 }, existing: true } }]);
  const tool = desktopTool({ ...base, schema, name: 'read_invoice', fetch: fetcher });
  assert.equal(tool.name, 'read_invoice');
  assert.equal(await tool.run({ goal: 'Read the total' }, context), '{"total":42}');
  assert.deepEqual((seen[0]!.body as { schema: unknown }).schema, schema);
});

test('desktopTool fails without retry when the run fails or the API refuses', async () => {
  const failed = fakeAPI([{ body: { id: 'run_3', state: 'failed', error: { code: 'sandbox_desktop_run_help_expired', detail: 'Nobody took the desktop within 30 minutes.' } } }]);
  await assert.rejects(desktopTool({ ...base, fetch: failed.fetcher }).run({ goal: 'Sign in' }, context) as Promise<unknown>,
    (err: Error) => err instanceof NonRetryableError && /help_expired/.test(err.message));
  const refused = fakeAPI([{ status: 409, body: { code: 'sandbox_desktop_run_busy' } }]);
  await assert.rejects(desktopTool({ ...base, fetch: refused.fetcher }).run({ goal: 'Sign in' }, context) as Promise<unknown>,
    (err: Error) => err instanceof NonRetryableError && /409/.test(err.message));
  const unavailable = fakeAPI([{ status: 503, body: {} }]);
  await assert.rejects(desktopTool({ ...base, fetch: unavailable.fetcher }).run({ goal: 'Sign in' }, context) as Promise<unknown>,
    (err: Error) => !(err instanceof NonRetryableError) && /503/.test(err.message));
});

test('desktopTool refuses an empty goal and missing options', async () => {
  await assert.rejects(desktopTool({ ...base, fetch: fakeAPI([]).fetcher }).run({ goal: ' ' }, context) as Promise<unknown>, NonRetryableError);
  assert.throws(() => desktopTool({ ...base, model: '' }), /model/);
});

for (const [attempt, cancels] of [[1, false], [25, true]] as const) {
  test(`an attempt waits at most attemptSeconds (attempt ${attempt})`, async (t) => {
    let now = 0;
    t.mock.method(Date, 'now', () => (now += 1000));
    const seen: string[] = [];
    const fetcher = (async (input: URL | string) => {
      seen.push(String(input));
      return new Response(JSON.stringify({ id: 'run_4', state: seen.length === 1 ? 'queued' : 'running' }), { status: 200 });
    }) as typeof fetch;
    const tool = desktopTool({ ...base, attemptSeconds: 10, fetch: fetcher });
    await assert.rejects(tool.run({ goal: 'Wait' }, { ...context, attempt }) as Promise<unknown>,
      (err: Error) => (err instanceof NonRetryableError) === cancels && (cancels ? /cancelled/ : /still running/).test(err.message));
    assert.ok(seen.slice(1).every((url) => url.endsWith('/cancel') || Number(new URL(url).searchParams.get('wait')) <= 8));
    assert.equal(seen.at(-1)!.endsWith('/runs/run_4/cancel'), cancels);
    assert.deepEqual(tool.retry, { maxAttempts: 25, backoff: 'exponential' });
  });
}

test('a run active on the desktop is retried, not failed', async () => {
  const { fetcher } = fakeAPI([{ status: 409, body: { code: 'sandbox_desktop_run_active', detail: 'run run_9 is active' } }]);
  await assert.rejects(desktopTool({ ...base, fetch: fetcher }).run({ goal: 'x' }, context) as Promise<unknown>,
    (err: Error) => !(err instanceof NonRetryableError) && /409/.test(err.message));
});

test('the last attempt does not retry a start that failed', async () => {
  const { fetcher } = fakeAPI([{ status: 503, body: {} }]);
  await assert.rejects(desktopTool({ ...base, fetch: fetcher }).run({ goal: 'x' }, { ...context, attempt: 25 }) as Promise<unknown>,
    (err: Error) => err instanceof NonRetryableError && /did not start within the tool's 25 attempts/.test(err.message));
});
