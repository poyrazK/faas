import test from 'node:test';
import assert from 'node:assert/strict';

import {
  AGENT_CONTEXT_HEADER,
  AGENT_CONTEXT_RUN_HEADER,
  AIGatewayError,
  AgentContextError,
  addedAgentContext,
  agentContext,
  aiGatewayHeaders,
} from '../src/preview.js';

function recorder(answers: Record<string, unknown>) {
  const calls: { key: string; headers: Headers; body: unknown }[] = [];
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const key = `${init?.method} ${new URL(String(input)).pathname}`;
    calls.push({ key, headers: new Headers(init?.headers), body: init?.body ? JSON.parse(String(init.body)) : undefined });
    const answer = answers[key];
    if (answer === undefined) return Response.json({ code: 'agent_context_not_found' }, { status: 404 });
    return typeof answer === 'string' ? new Response(answer) : Response.json(answer);
  }) as typeof fetch;
  return { calls, options: { apiKey: 'k', apiURL: 'https://api.test', fetch: fetchImpl } };
}

const files = '/v1/agent-context-packages/shop/versions/3';

test('agentContext names the package and run on gateway calls', () => {
  assert.deepEqual(agentContext('shop', { run: 'task-1' }).headers(), { [AGENT_CONTEXT_HEADER]: 'shop@live', [AGENT_CONTEXT_RUN_HEADER]: 'task-1' });
  assert.deepEqual(agentContext('shop@3').headers(), { [AGENT_CONTEXT_HEADER]: 'shop@3' });
  assert.deepEqual(aiGatewayHeaders({ context: 'shop@3', contextRun: 'task-1' }), { [AGENT_CONTEXT_HEADER]: 'shop@3', [AGENT_CONTEXT_RUN_HEADER]: 'task-1' });
  for (const bad of ['', 'Shop', 'shop@0', 'shop@latest', 'shop@3\nx']) {
    assert.throws(() => agentContext(bad), AgentContextError);
    assert.throws(() => aiGatewayHeaders({ context: bad }), AIGatewayError);
  }
  for (const bad of ['', 'a b', 'a/b', 'x'.repeat(129)]) {
    assert.throws(() => agentContext('shop', { run: bad }), AgentContextError);
    assert.throws(() => aiGatewayHeaders({ contextRun: bad }), AIGatewayError);
  }
});

test('addedAgentContext reads what the gateway added', () => {
  const response = new Response('', { headers: { [AGENT_CONTEXT_HEADER]: 'shop@3;res=ctxres_1' } });
  assert.deepEqual(addedAgentContext(response), { name: 'shop', version: 3, resolutionId: 'ctxres_1' });
  assert.equal(addedAgentContext(new Response('')), undefined);
});

test('context tools read, search and record needs under the run', async () => {
  const hits = [{ path: 'k.md', line: 4, text: 'Refunds take 5 days.' }];
  const { calls, options } = recorder({
    [`GET ${files}/index`]: { markdown: '# shop' },
    [`GET ${files}/files/knowledge/a%20b.md`]: 'Hello',
    [`POST ${files}/search`]: { hits },
    'POST /v1/agent-context-runs/task-1/needs': { status: 'open' },
    'POST /v1/agent-context-runs/task-1/outcome': {},
  });
  const context = agentContext('shop@3', { run: 'task-1', ...options });
  const tools = new Map(context.tools().map((tool) => [tool.name, tool]));
  assert.equal(await tools.get('context_index')!.run({}), '# shop');
  assert.equal(await tools.get('context_read')!.run({ path: 'knowledge/a b.md' }), 'Hello');
  assert.equal(await tools.get('context_search')!.run({ query: 'refunds' }), 'k.md:4: Refunds take 5 days.');
  assert.match(await tools.get('context_need')!.run({ topic: 'tax', question: 'Which rate?' }), /recorded for the owner/);
  await context.outcome('success', { score: 0.9 });
  assert.deepEqual(calls.at(-1)?.body, { result: 'success', score: 0.9 });
  assert.ok(calls.every((call) => call.headers.get(AGENT_CONTEXT_RUN_HEADER) === 'task-1' && call.headers.get('authorization') === 'Bearer k'));
});

test('a context without a run has no need tool and refuses an outcome', async () => {
  const { options } = recorder({});
  const context = agentContext('shop@3', options);
  assert.deepEqual(context.tools().map((tool) => tool.name), ['context_index', 'context_read', 'context_search']);
  await assert.rejects(context.outcome('success'), /needs the run option/);
  await assert.rejects(context.read('../secret'), AgentContextError);
  await assert.rejects(context.tools()[1]!.run({}), /path must be text/);
  await assert.rejects(context.index(), (error: AgentContextError) => error.status === 404 && error.code === 'agent_context_not_found');
});
