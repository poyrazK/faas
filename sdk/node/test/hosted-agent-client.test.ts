// The typed client of hosted agents (ADR-20261226200000 §7).
import test from 'node:test';
import assert from 'node:assert/strict';
import { agentClient, AgentRunError, anthropic, defineAgent, type AgentInputs, type AgentOutput, type StandardSchema } from '../src/hosted-agents.js';

const answer: StandardSchema<{ answer: string }> = { '~standard': {
  version: 1, vendor: 'test', jsonSchema: { input: () => ({ type: 'object' }), output: () => ({ type: 'object' }) },
  validate: (value) => ({ value: value as { answer: string } }),
} };
const support = defineAgent({
  model: anthropic({ model: 'claude-sonnet-5-6' }), output: answer, prompt: (inputs: { question: string }) => inputs.question,
});

interface Seen { method: string; path: string; body?: any; key: string | null }

// Answers each call with the next reply, and the last one again after that.
function server(...replies: (Response | Error | (() => Response))[]) {
  const seen: Seen[] = [];
  const fake = (async (url: string, init: RequestInit) => {
    const reply = replies[Math.min(seen.length, replies.length - 1)]!;
    seen.push({ method: init.method!, path: new URL(url).pathname, key: new Headers(init.headers).get('authorization'),
      ...(init.body ? { body: JSON.parse(init.body as string) } : {}) });
    if (reply instanceof Error) throw reply;
    return typeof reply === 'function' ? reply() : reply;
  }) as typeof fetch;
  return { seen, options: { apiKey: 'k1', apiURL: 'https://api.test', fetch: fake } };
}
const json = (body: unknown, status = 200, headers = {}) => new Response(JSON.stringify(body), { status, headers });
const done = { id: 'r1', state: 'succeeded', finished_at: '2027-01-02T00:00:00Z' };

test('run starts the agent, waits and returns its typed result', async () => {
  const { seen, options } = server(json({ id: 'r1', state: 'queued' }, 202), json({ id: 'r1', state: 'running' }), json(done),
    json({ result: { answer: 'blue' }, files: [] }));
  const { output, runId } = await agentClient<typeof support>('support', options).run({ question: 'Which?' }, { untrusted: true });
  const text: string = output.answer; // typed by the agent's schema
  assert.deepEqual([runId, text], ['r1', 'blue']);
  assert.deepEqual(seen.map(({ method, path }) => `${method} ${path}`),
    ['POST /v1/agents/support/runs', 'GET /v1/agent-runs/r1', 'GET /v1/agent-runs/r1', 'GET /v1/agent-runs/r1/outputs']);
  const { dedupe_key: key, ...body } = seen[0]!.body;
  assert.deepEqual(body, { inputs: { question: 'Which?' }, input_untrusted: true });
  assert.match(key, /^[0-9a-f-]{36}$/);
  assert.equal(seen[0]!.key, 'Bearer k1');
});

test('the inputs and the result have the types of the agent', () => {
  const inputs: AgentInputs<typeof support> = { question: 'x' };
  // @ts-expect-error the agent takes a question
  const wrong: AgentInputs<typeof support> = { query: 'x' };
  const output: AgentOutput<typeof support> = { answer: 'x' };
  assert.ok(inputs && wrong && output);
});

test('a start that got no answer is repeated with the same key', async () => {
  const { seen, options } = server(new Error('socket hang up'), json({ code: 'unavailable' }, 503), json({ id: 'r1', state: 'queued' }, 202));
  assert.deepEqual(await agentClient('support', options).start({ a: 1 }), { runId: 'r1' });
  assert.equal(seen.length, 3);
  assert.equal(new Set(seen.map(({ body }) => body.dedupe_key)).size, 1);
});

test('a refused call is not repeated and says why', async () => {
  const { seen, options } = server(json({ code: 'agent_not_found', detail: 'no agent is named support' }, 404));
  await assert.rejects(agentClient('support', options).run(), (error: AgentRunError) => {
    assert.match(error.message, /404: no agent is named support/);
    assert.deepEqual(error.details, { status: 404, code: 'agent_not_found' });
    return true;
  });
  assert.equal(seen.length, 1);
});

test('a run that fails throws with its ID and reason', async () => {
  const { options } = server(json({ ...done, state: 'failed', outcome: { code: 'timeout', message: 'the run took too long' } }));
  await assert.rejects(agentClient('support', options).result('r1'), (error: AgentRunError) => {
    assert.match(error.message, /run r1 failed: the run took too long/);
    assert.deepEqual([error.runId, error.code, error.details.state], ['r1', 'timeout', 'failed']);
    return true;
  });
});

test('a signal stops the wait and leaves the run', async () => {
  const { seen, options } = server(() => json({ id: 'r1', state: 'running' }));
  await assert.rejects(agentClient('support', options).result('r1', { signal: AbortSignal.timeout(50) }), { name: 'AbortError' });
  assert.deepEqual(seen.map(({ method }) => method), ['GET']);
});

test('cancel and the key from the environment', async () => {
  const { seen, options } = server(() => new Response(null, { status: 204 }));
  await agentClient('support', options).cancel('r1');
  assert.deepEqual([seen[0]!.method, seen[0]!.path], ['DELETE', '/v1/agent-runs/r1']);
  delete process.env.GREGALE_API_KEY;
  await assert.rejects(agentClient('support', { ...options, apiKey: undefined }).cancel('r1'), /GREGALE_API_KEY/);
});
