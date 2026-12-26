// Agents written in TypeScript, hosted by Gregale (ADR-20261226200000).
import test from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtemp, mkdir, readFile, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import {
  agentDefinition, anthropic, customModel, defineAgent, defineTool, runAgentLocally,
  type ModelRequest, type ModelTurn, type StandardSchema,
} from '../src/hosted-agents.js';
import { runHosted } from '../src/hosted-agent-runner.js';

const schema = { type: 'object', properties: { id: { type: 'string' } } };
const call = (id: string, name: string, input: unknown = {}) => ({ id, name, input });

function scripted(...turns: Partial<ModelTurn>[]) {
  const seen: ModelRequest[] = [];
  const model = customModel((request) => {
    seen.push({ ...request, messages: [...request.messages] });
    return { text: '', toolCalls: [], stopReason: 'end_turn', ...turns[seen.length - 1] } as ModelTurn;
  });
  return { model, seen };
}

// What Zod 4.2 gives: Standard Schema with a JSON Schema.
function idSchema(): StandardSchema<{ id: string }> {
  return { '~standard': {
    version: 1, vendor: 'test', jsonSchema: { input: () => ({ $schema: 'x', ...schema }) },
    validate: (value) => typeof (value as any)?.id === 'string'
      ? { value: { id: (value as any).id.trim() } } : { issues: [{ message: 'expected text', path: ['id'] }] },
  } };
}

const last = (request: ModelRequest) => (request.messages.at(-1) as { content: string }).content;

test('the settings are written with the names of gregale.yaml', () => {
  const agent = defineAgent({
    model: anthropic({ model: 'claude-sonnet-5-5' }), system: 'be brief', timeout: '5m', budgetUsd: '0.50', ramMb: 1024,
    tools: [defineTool({ name: 'lookup', description: 'Looks up.', inputSchema: idSchema(), run: () => 'x' })],
    platformTools: ['sandbox', 'browse'], output: idSchema(),
    triggers: [{ schedule: '0 7 * * 1' }],
    tests: [{ name: 'one', inputs: { q: 1 }, allowTools: ['lookup'], expect: [{ pointer: '/id', equals: '7' }] }],
    rollout: { share: 20, runs: 10, maxSpendIncrease: 50 },
  });
  assert.deepEqual(agentDefinition(agent), {
    version: 1, model: { provider: 'anthropic', model: 'claude-sonnet-5-5' },
    agent_tools: [{ name: 'lookup', description: 'Looks up.' }],
    tools: { gregale_sandbox: 'allow', gregale_browse: 'allow' },
    result_schema: schema, ram_mb: 1024, timeout: '5m', budget_usd: '0.50',
    triggers: [{ schedule: '0 7 * * 1' }],
    tests: [{ name: 'one', inputs: { q: 1 }, allow_tools: ['lookup'], expect: [{ pointer: '/id', equals: '7' }] }],
    rollout: { share: 20, runs: 10, max_spend_increase: 50 },
  });
});

test('mistakes in a definition are refused by name', () => {
  const model = anthropic({ model: 'm' });
  const tool = (name: string, more = {}) => defineTool({ name, description: '', inputSchema: schema, run: () => '', ...more });
  assert.throws(() => defineAgent({ model, name: 'x' } as any), /named in gregale\.yaml/);
  assert.throws(() => defineAgent({ model, sytem: 'x' } as any), /sytem is not a setting/);
  assert.throws(() => defineAgent({} as any), /model is required/);
  assert.throws(() => defineAgent({ model, budgetUsd: 0.5 } as any), /budgetUsd must be text/);
  assert.throws(() => defineAgent({ model, platformTools: ['shell'] } as any), /"shell" is not one of/);
  assert.throws(() => defineAgent({ model, tools: [tool('submit_result')] }), /taken by Gregale/);
  assert.throws(() => defineAgent({ model, tools: [tool('a'), tool('a')] }), /must be unique/);
  assert.throws(() => defineAgent({ model, output: { type: 'string' } }), /output must describe an object/);
  assert.throws(() => agentDefinition(defineAgent({ model: scripted().model })), /runs only locally/);
  assert.throws(() => agentDefinition(defineAgent({ model, tools: [tool('refund', { requiresApproval: true })] })), /refund.*not available/);
});

test('the run ends when the model submits a valid result', async () => {
  const { model, seen } = scripted(
    { toolCalls: [call('1', 'lookup', { id: ' 7 ' })] },
    { toolCalls: [call('2', 'submit_result', { id: 7 })] },
    { toolCalls: [call('3', 'submit_result', { id: '7' })], usage: { inputTokens: 5, outputTokens: 2 } },
  );
  const ran: string[] = [];
  const keys: string[] = [];
  const agent = defineAgent({ model, output: idSchema(), tools: [defineTool({
    name: 'lookup', description: '', inputSchema: idSchema(),
    run: ({ id }, { idempotencyKey }) => { ran.push(id); keys.push(idempotencyKey); return { found: id }; },
  })] });
  const result = await runAgentLocally(agent, { inputs: { question: 'where?' }, runId: 'r1' });
  assert.deepEqual(result.output, { id: '7' });
  assert.deepEqual(ran, ['7'], 'the tool gets what the schema made of the input');
  assert.deepEqual(keys, ['run/r1/agent.agent-0.tool.1.0']);
  assert.equal(seen.length, 3, 'no model call after the result');
  assert.equal(result.turns, 3);
  assert.deepEqual(result.usage, { inputTokens: 5, outputTokens: 2 });
  assert.equal(last(seen[0]!), '{"question":"where?"}');
  assert.match(last(seen[2]!), /invalid input: id: expected text/);
  assert.match((result.messages.at(-1) as any).content, /submitted/);
});

test('a model that forgets the result is reminded, then the run fails', async () => {
  const reminded = scripted({ text: 'done' }, { toolCalls: [call('1', 'submit_result', { id: '7' })] });
  assert.deepEqual((await runAgentLocally(defineAgent({ model: reminded.model, output: idSchema() }))).output, { id: '7' });
  assert.match(last(reminded.seen[1]!), /Call submit_result/);
  await assert.rejects(runAgentLocally(defineAgent({ model: scripted({ text: 'a' }, { text: 'b' }, { text: 'c' }).model, output: idSchema() })), /no result/);
});

test('a run without an end fails instead of passing half an answer', async () => {
  const loop = Array.from({ length: 5 }, (_, i) => ({ toolCalls: [call(String(i), 'noop')] }));
  const noop = defineTool({ name: 'noop', description: '', inputSchema: schema, run: () => '' });
  await assert.rejects(runAgentLocally(defineAgent({ model: scripted(...loop).model, tools: [noop], maxTurns: 3 })), /within 3 model calls/);
  await assert.rejects(runAgentLocally(defineAgent({ model: scripted({ text: 'hal', stopReason: 'max_tokens' }).model })), /cut off/);
});

test('a tool that needs approval runs only when a person agrees', async () => {
  let ran = 0;
  const refund = defineTool({ name: 'refund', description: '', inputSchema: schema, requiresApproval: true, run: () => { ran++; return 'ok'; } });
  const script = () => scripted({ toolCalls: [call('1', 'refund')] }, { text: 'end' });
  for (const [approve, times, answer] of [[undefined, 0, /not approved/], [() => false, 0, /not approved/], [() => true, 1, /ok/]] as const) {
    ran = 0;
    const { model, seen } = script();
    await runAgentLocally(defineAgent({ model, tools: [refund] }), approve ? { approve } : {});
    assert.equal(ran, times);
    assert.match(last(seen[1]!), answer);
  }
});

async function guest(prompt: string, event: unknown) {
  const root = await mkdtemp(path.join(tmpdir(), 'agent-'));
  const paths = { input: path.join(root, 'input'), work: path.join(root, 'work') };
  await mkdir(paths.input);
  await writeFile(path.join(paths.input, 'prompt.txt'), prompt);
  await writeFile(path.join(paths.input, 'event.json'), JSON.stringify(event));
  return { paths, result: async () => JSON.parse(await readFile(path.join(paths.work, 'output', 'result.json'), 'utf8')) };
}

test('a continued run goes on from the saved conversation', async () => {
  const { paths, result } = await guest('Hello', {});
  await runHosted(defineAgent({ model: scripted({ text: 'Hi.' }).model }), paths, {});
  assert.deepEqual(await result(), { reply: 'Hi.' });
  await writeFile(path.join(paths.input, 'prompt.txt'), 'And now?');
  const { model, seen } = scripted({ text: 'Bye.' });
  await runHosted(defineAgent({ model }), paths, { GREGALE_CONTINUED_FROM: 'run-1' });
  assert.deepEqual(seen[0]!.messages.map((m: any) => m.content), ['Hello', 'Hi.', 'And now?']);
  const fresh = scripted({ text: 'New.' });
  await runHosted(defineAgent({ model: fresh.model }), paths, {});
  assert.equal(fresh.seen[0]!.messages.length, 1, 'a run that continues none starts anew');
});

test('platform tools are called through the gateway', async () => {
  const calls: any[] = [];
  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    const { id, method, params } = JSON.parse(body);
    calls.push({ method, params });
    const result = method === 'tools/list'
      ? { tools: [{ name: 'gregale_sandbox', description: 'Runs commands.', inputSchema: { type: 'object' } }] }
      : { isError: params.arguments.argv[0] === 'false', content: [{ type: 'text', text: 'exit' }, { type: 'image', data: '' }] };
    res.setHeader('content-type', 'application/json');
    res.end(JSON.stringify({ jsonrpc: '2.0', id, result }));
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  try {
    const { paths } = await guest('', { a: 1 });
    const { model, seen } = scripted({ toolCalls: [call('1', 'gregale_sandbox', { argv: ['true'] }), call('2', 'gregale_sandbox', { argv: ['false'] })] }, { text: 'end' });
    await runHosted(defineAgent({ model, platformTools: ['sandbox'] }), paths, { GREGALE_CAPABILITY_MCP_URL: `http://127.0.0.1:${(server.address() as AddressInfo).port}/mcp` });
    assert.equal(last(seen[0]!), '{"a":1}');
    assert.deepEqual(seen[0]!.tools.map((t) => t.name), ['gregale_sandbox']);
    const answers = seen[1]!.messages.slice(-2) as any[];
    assert.deepEqual(answers.map((m) => [m.is_error, m.content]), [[false, 'exit\n[image left out]'], [true, 'tool failed after 1 attempt(s): exit\n[image left out]']]);
    assert.equal(calls.filter((c) => c.method === 'tools/call').length, 2, 'a failed call is not repeated');
  } finally {
    server.close();
  }
});
