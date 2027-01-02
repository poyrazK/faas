// Agents written in TypeScript, hosted by Gregale (ADR-20261226200000).
import test from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtemp, mkdir, readFile, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import {
  agentDefinition, anthropic, customModel, defineAgent, defineTool, NonRetryableError, openai, runAgentLocally,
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
    tools: [defineTool({ name: 'lookup', description: 'Looks up.', inputSchema: idSchema(), readOnly: true, run: () => 'x' }),
      defineTool({ name: 'refund', description: 'Pays back.', inputSchema: schema, requiresApproval: true, untrusted: true, run: () => 'x' })],
    taintMode: 'deny', network: { allow: ['docs.example.com', { host: 'db.example.com', port: 5432 }] },
    secrets: { STRIPE_KEY: { from: 'payments/STRIPE_KEY', testFrom: 'payments/STRIPE_KEY_TEST', hosts: ['api.stripe.com'] },
      DATABASE_URL: { from: 'payments/DATABASE_URL', exposed: true } },
    platformTools: ['sandbox', 'browse'], output: idSchema(),
    triggers: [{ schedule: '0 7 * * 1' }],
    tests: [{ name: 'one', inputs: { q: 1 }, allowTools: ['lookup'], expect: [{ pointer: '/id', equals: '7' }] }],
    rollout: { share: 20, runs: 10, maxSpendIncrease: 50 },
  });
  assert.deepEqual(agentDefinition(agent), {
    version: 1, model: { provider: 'anthropic', model: 'claude-sonnet-5-5' },
    agent_tools: [{ name: 'lookup', description: 'Looks up.', read_only: true },
      { name: 'refund', description: 'Pays back.', untrusted: true, requires_approval: true }],
    taint_mode: 'deny', network: { allow: ['docs.example.com', 'db.example.com:5432'] },
    secrets: { STRIPE_KEY: { from: 'payments/STRIPE_KEY', test_from: 'payments/STRIPE_KEY_TEST', hosts: ['api.stripe.com'] },
      DATABASE_URL: { from: 'payments/DATABASE_URL', exposed: true } },
    tools: { gregale_sandbox: 'allow', gregale_browse: 'allow' },
    result_schema: schema, ram_mb: 1024, timeout: '5m', budget_usd: '0.50',
    triggers: [{ schedule: '0 7 * * 1' }],
    tests: [{ name: 'one', inputs: { q: 1 }, allow_tools: ['lookup'], expect: [{ pointer: '/id', equals: '7' }] }],
    rollout: { share: 20, runs: 10, max_spend_increase: 50 },
  });
});

// pkg/apid/agents reads the same file and compares it with a gregale.yaml.
test('every setting has the name that the server reads', async () => {
  const agent = defineAgent({
    model: openai({ model: 'gpt-5' }), integration: 'main',
    tools: [defineTool({ name: 'refund', description: 'Pays back.', inputSchema: schema, run: () => 'x' })],
    platformTools: ['browse'], sensitive: ['browse'], recordContent: true, loopLimit: 5, pauseDuringModelCalls: false,
    webSearch: { provider: 'tavily', integration: 'search-tavily', mode: 'approve', maxResults: 3, allowDomains: ['example.com'] },
    connections: [{ name: 'billing', integration: 'billing-mcp', path: '/mcp', trusted: true, tools: ['lookup', { name: 'save', readOnly: true, mode: 'approve' }] }],
    callerTools: [{ name: 'notify', description: 'Tells the user.', inputSchema: { type: 'object', properties: { userName: { type: 'string' } } }, mode: 'allow', timeout: '30s' }],
    privateAccess: { apps: [{ app: 'orders', readOnly: true }], connectors: [{ connector: 'office', services: ['orders-db'], readOnly: true }] },
    toolRules: [{ tool: 'refund', when: [{ argument: 'amount', op: 'more_than', value: 100 }], mode: 'approve', reason: 'over 100' },
      { tool: 'browse', when: [{ argument: 'url', op: 'in', value: ['https://a.example'] }], mode: 'deny' }],
    toolLimits: [{ tool: 'refund', calls: 5, sum: { argument: 'amount', max: 200.5 }, over: 'approve' }],
    memory: { model: 'gpt-5-mini' },
    scoring: { model: 'gpt-5-mini', sample: 20, monthlyBudgetUsd: '5.00', criteria: [{ name: 'helpful', rubric: 'It answers.' }] },
    outcomeChecks: [{ name: 'paid', within: '90s', sql: { database: 'main', query: 'select 1', expect: { value: '1' } } },
      { name: 'report', advisory: true, object: { bucket: 'reports', key: 'r.json', minBytes: 1, anyAge: true } },
      { name: 'page', http: { path: '/orders', expect: { status: 200, bodyContains: ['ok'], headers: { 'X-Total': '1' }, json: { '/orderId': 7 } } } }],
    fanout: { count: 2, checks: [{ pointer: '/reply', exists: true }], pick: 'escalate', retry: 'feedback', budgetUsd: '1.00' },
  });
  assert.deepEqual(agentDefinition(agent), JSON.parse(await readFile('test/fixtures/agent-definition.json', 'utf8')));
});

test('what Gregale tells a run is added to its first message', async () => {
  const { paths } = await guest('', { a: 1 });
  await writeFile(path.join(paths.input, 'notes.txt'), 'Notes from earlier runs.');
  const { model, seen } = scripted({ text: 'ok' });
  await runHosted(defineAgent({ model }), paths, {});
  assert.equal(last(seen[0]!), '{"a":1}\n\nNotes from earlier runs.');
});

test('mistakes in a definition are refused by name', () => {
  const model = anthropic({ model: 'm' });
  const tool = (name: string, more = {}) => defineTool({ name, description: '', inputSchema: schema, run: () => '', ...more });
  assert.throws(() => defineAgent({ model, name: 'x' } as any), /named in gregale\.yaml/);
  assert.throws(() => defineAgent({ model, sytem: 'x' } as any), /sytem is not a setting/);
  assert.throws(() => defineAgent({} as any), /model is required/);
  assert.throws(() => defineAgent({ model, budgetUsd: 0.5 } as any), /budgetUsd must be text/);
  assert.throws(() => defineAgent({ model, fanout: { count: 2, budgetUsd: 1 } } as any), /fanout\.budgetUsd must be text/);
  assert.throws(() => defineAgent({ model, memory: { model: 'm' } }), /memory needs recordContent/);
  assert.throws(() => defineAgent({ model, platformTools: ['shell'] } as any), /"shell" is not one of/);
  assert.throws(() => defineAgent({ model, tools: [tool('submit_result')] }), /taken by Gregale/);
  assert.throws(() => defineAgent({ model, tools: [tool('a'), tool('a')] }), /must be unique/);
  assert.throws(() => defineAgent({ model, output: { type: 'string' } }), /output must describe an object/);
  assert.throws(() => agentDefinition(defineAgent({ model: scripted().model })), /runs only locally/);
  assert.throws(() => defineAgent({ model, tools: [tool('gregale_admit')] }), /taken by Gregale/);
  assert.throws(() => defineAgent({ model, taintMode: 'allow' } as any), /taintMode must be/);
  assert.throws(() => defineAgent({ model, network: ['a.com'] } as any), /network must be/);
  assert.throws(() => defineAgent({ model, network: { allow: [{ host: 'a.com' }] } } as any), /network\.allow takes/);
  assert.throws(() => defineAgent({ model, secrets: { K: 'sk_live' } } as any), /secrets\.K needs from/);
  assert.throws(() => defineAgent({ model, secrets: { K: { from: 'p/K' } } } as any), /secrets\.K needs from/);
  assert.throws(() => defineAgent({ model, secrets: { K: { from: 'p/K', exposed: true, hosts: ['a.com'] } } } as any), /secrets\.K is exposed/);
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

/** A gateway that answers gregale_admit and gregale_report with `answer`. */
async function withGateway(answer: (name: string, args: any) => { isError?: boolean; text: string } | undefined,
  use: (env: NodeJS.ProcessEnv, calls: { name: string; args: any }[]) => Promise<void>) {
  const calls: { name: string; args: any }[] = [];
  const server = createServer(async (req, res) => {
    let body = '';
    for await (const chunk of req) body += chunk;
    const { id, method, params } = JSON.parse(body);
    if (method === 'tools/list') { res.end(JSON.stringify({ jsonrpc: '2.0', id, result: { tools: [] } })); return; }
    calls.push({ name: params.name, args: params.arguments });
    const said = answer(params.name, params.arguments);
    if (!said) { res.statusCode = 503; res.end('down'); return; }
    res.end(JSON.stringify({ jsonrpc: '2.0', id, result: { isError: said.isError ?? false, content: [{ type: 'text', text: said.text }] } }));
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  try {
    await use({ GREGALE_RUN_ID: 'r1', GREGALE_CAPABILITY_MCP_URL: `http://127.0.0.1:${(server.address() as AddressInfo).port}/mcp` }, calls);
  } finally {
    server.close();
  }
}

function refundAgent(run: (key: string) => unknown, more = {}) {
  const { model, seen } = scripted({ toolCalls: [call('1', 'refund', { id: '7' })] }, { text: 'end' });
  const agent = defineAgent({ model, tools: [defineTool({ name: 'refund', description: '', inputSchema: idSchema(), requiresApproval: true,
    retry: { maxAttempts: 2 }, run: (_, { idempotencyKey }) => run(idempotencyKey) })], ...more });
  return { agent, answer: () => seen[1]!.messages.at(-1) as { content: string; is_error: boolean } };
}

test('Gregale admits a tool call before the tool runs, and learns how it ended', async () => {
  for (const recordContent of [false, true]) {
    await withGateway(() => ({ text: '{"call_id":"c1"}' }), async (env, calls) => {
      const keys: string[] = [];
      // The first try fails: a retry is the same call, with the same key.
      const { agent, answer } = refundAgent((key) => { keys.push(key); if (keys.length === 1) throw new Error('busy'); return { ok: true }; }, { recordContent });
      await runHosted(agent, (await guest('', {})).paths, env);
      assert.deepEqual(keys, Array(2).fill('run/r1/agent.agent-0.tool.1.0'));
      assert.equal(answer().content, '{"ok":true}');
      assert.deepEqual(calls.map((c) => c.name), ['gregale_admit', 'gregale_report']);
      assert.deepEqual(calls[0]!.args, { tool: 'refund', input: { id: '7' } });
      const { duration_ms, ...report } = calls[1]!.args;
      assert.equal(typeof duration_ms, 'number');
      assert.deepEqual(report, { tool: 'refund', call_id: 'c1', status: 'ok', ...(recordContent ? { result: '{"ok":true}' } : {}) });
    });
  }
});

test('a tool does not run without the answer of the gateway', async () => {
  const refused = (name: string) => name === 'gregale_admit' ? { isError: true, text: 'the seller denied this refund call' } : { text: '' };
  for (const [answerWith, want] of [[refused, /seller denied/], [() => undefined, /503/], [() => ({ text: 'ok' }), /JSON/]] as const) {
    await withGateway(answerWith, async (env, calls) => {
      const { agent, answer } = refundAgent(() => assert.fail('the tool ran'));
      await runHosted(agent, (await guest('', {})).paths, env);
      assert.match(answer().content, want);
      assert.match(answer().content, /the tool did not run/);
      assert.equal(answer().is_error, true);
      assert.equal(calls.length, 1, 'asked once');
    });
  }
  const { agent, answer } = refundAgent(() => assert.fail('the tool ran'));
  await runHosted(agent, (await guest('', {})).paths, {});
  assert.match(answer().content, /refund is not allowed in this run/);
});

test('a failed tool is reported, and a lost report keeps the result', async () => {
  await withGateway((name) => name === 'gregale_admit' ? { text: '{"call_id":"c1"}' } : { text: '' }, async (env, calls) => {
    const { agent, answer } = refundAgent(() => { throw new NonRetryableError('card expired'); });
    await runHosted(agent, (await guest('', {})).paths, env);
    assert.match(answer().content, /card expired/);
    assert.equal(calls[1]!.args.status, 'error');
  });
  await withGateway((name) => name === 'gregale_admit' ? { text: '{"call_id":"c1"}' } : undefined, async (env) => {
    const { agent, answer } = refundAgent(() => 'paid');
    await runHosted(agent, (await guest('', {})).paths, env);
    assert.equal(answer().content, 'paid');
  });
});

test('the value of an exposed secret stays in the tool', async () => {
  const url = 'postgres://app:"pw"@db/x', key = 'line one\nline two';
  const secrets = { DATABASE_URL: { from: 'p/DB', exposed: true }, KEY: { from: 'p/KEY', exposed: true }, SHORT: { from: 'p/SHORT', exposed: true } } as const;
  const results: [unknown, string][] = [
    [`at ${url} and x`, 'at *** and x'],
    [{ url, list: [key, 7], when: new Date(0) }, '{"url":"***","list":["***",7],"when":"1970-01-01T00:00:00.000Z"}'],
    [JSON.stringify({ key }), '{"key":"***"}'],
  ];
  for (const [value, want] of results) {
    await withGateway(() => ({ text: '{"call_id":"c1"}' }), async (env, calls) => {
      const { paths } = await guest('', {});
      const { agent, answer } = refundAgent(() => value, { secrets, recordContent: true });
      await runHosted(agent, paths, { ...env, DATABASE_URL: url, KEY: key, SHORT: 'x' });
      assert.equal(answer().content, want);
      assert.equal(calls[1]!.args.result, want);
      assert.ok(!(await readFile(path.join(paths.work, '.gregale', 'messages.json'), 'utf8')).includes('pw'));
    });
  }
  await withGateway(() => ({ text: '{"call_id":"c1"}' }), async (env, calls) => {
    let tries = 0;
    const { agent, answer } = refundAgent(() => { tries++; throw new NonRetryableError(`cannot reach ${url}`); }, { secrets, recordContent: true });
    await runHosted(agent, (await guest('', {})).paths, { ...env, DATABASE_URL: url });
    assert.match(answer().content, /cannot reach \*\*\*/);
    assert.equal(tries, 1, 'the kind of the error is kept');
    assert.ok(!JSON.stringify(calls).includes('pw'));
  });
});

test('input the tool would refuse asks nobody', async () => {
  await withGateway(() => ({ text: '{"call_id":"c1"}' }), async (env, calls) => {
    const { model, seen } = scripted({ toolCalls: [call('1', 'lookup', { id: 7 })] }, { text: 'end' });
    const lookup = defineTool({ name: 'lookup', description: '', inputSchema: idSchema(), run: () => assert.fail('the tool ran') });
    await runHosted(defineAgent({ model, tools: [lookup] }), (await guest('', {})).paths, env);
    assert.match(last(seen[1]!), /invalid input: id: expected text/);
    assert.equal(calls.length, 0);
  });
  await withGateway(() => ({ text: '{"call_id":"c1"}' }), async (env, calls) => {
    const { model, seen } = scripted({ toolCalls: [call('1', 'lookup', { id: 7 })] }, { text: 'end' });
    const lookup = defineTool({ name: 'lookup', description: '', inputSchema: idSchema(), run: () => assert.fail('the tool ran') });
    const agent = defineAgent({ model, tools: [lookup], secrets: { KEY: { from: 'p/KEY', exposed: true } } });
    await runHosted(agent, (await guest('', {})).paths, { ...env, KEY: 'long enough' });
    assert.match(last(seen[1]!), /invalid input: id: expected text/);
    assert.equal(calls.length, 0, 'also with an exposed secret');
  });
});

test('the result schema describes what the output schema returns', () => {
  const object = (type: string) => ({ type: 'object', properties: { total: { type } } });
  const output = (jsonSchema: object) => ({ '~standard': { version: 1, vendor: 'test', jsonSchema, validate: (value: unknown) => ({ value }) } }) as StandardSchema;
  const model = anthropic({ model: 'claude-sonnet-5-5' });
  const both = defineAgent({ model, output: output({ input: () => object('string'), output: () => ({ $schema: 'x', ...object('number') }) }) });
  assert.deepEqual(agentDefinition(both).result_schema, object('number'));
  const one = defineAgent({ model, output: output({ input: () => object('string') }) });
  assert.deepEqual(agentDefinition(one).result_schema, object('string'));
  const unknown = output({ input: () => object('string'), output: () => { throw new Error('Transforms cannot be represented'); } });
  assert.throws(() => defineAgent({ model, output: unknown }), /output: .*Transforms cannot.*\.pipe\(/);
});
