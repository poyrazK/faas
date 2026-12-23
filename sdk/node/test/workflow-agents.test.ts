// Durable agent loop (ADR-20261211080000).
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  anthropic, customModel, defineAgent, defineTool, defineWorkflow, NonRetryableError, openai, runAgent,
  runWorkflowLocally, type Agent, type ModelRequest, type ModelTurn, type RunAgentOptions,
} from '../src/workflows.js';

const schema = { type: 'object', properties: { id: { type: 'string' } } };

function scripted(...turns: Partial<ModelTurn>[]) {
  const seen: ModelRequest[] = [];
  const model = customModel((request) => {
    seen.push(request);
    const turn = turns[seen.length - 1];
    return { text: '', toolCalls: [], stopReason: 'end_turn', ...turn } as ModelTurn;
  });
  return { model, seen };
}

const call = (id: string, name: string, input: unknown = {}) => ({ id, name, input });

function flow(agent: Agent, options?: RunAgentOptions) {
  return defineWorkflow('agent_flow', async (input: unknown, wf) => {
    const result = await runAgent(wf, agent, input, options);
    return { text: result.text, stop: result.stopReason, turns: result.turns, usage: [result.usage.inputTokens, result.usage.outputTokens] };
  });
}

const names = (journal: { name: string }[]) => journal.map((entry) => entry.name);
const toolMessages = (request: ModelRequest) => request.messages.filter((m: any) => m?.role === 'tool') as any[];

test('tools run in parallel and results return in the model order', async () => {
  const ran: string[] = [];
  const { model, seen } = scripted(
    { toolCalls: [call('a', 'lookup', { id: '1' }), call('b', 'lookup', { id: '2' })], stopReason: 'tool_use', usage: { inputTokens: 10, outputTokens: 3 } },
    { text: 'Both shipped.', usage: { inputTokens: 20, outputTokens: 4 } },
  );
  const agent = defineAgent({ name: 'support', model, system: 'be brief', tools: [defineTool({ name: 'lookup', description: 'Looks up an order.', inputSchema: schema, run: (input: { id: string }) => { ran.push(input.id); return { order: input.id }; } })] });
  const result = await runWorkflowLocally(flow(agent), 'Where are 1 and 2?');
  assert.equal(result.status, 'succeeded', result.error);
  assert.deepEqual(result.output, { text: 'Both shipped.', stop: 'end_turn', turns: 2, usage: [30, 7] });
  assert.deepEqual(names(result.journal), ['agent.support.turn.1', 'agent.support.tool.1.0', 'agent.support.tool.1.1', 'agent.support.turn.2']);
  assert.deepEqual(ran.sort(), ['1', '2']);
  assert.deepEqual(toolMessages(seen[1]!).map((m) => m.tool_call_id), ['a', 'b']);
  assert.deepEqual(JSON.parse(toolMessages(seen[1]!)[0].content), { order: '1' });
  assert.equal(seen[0]!.system, 'be brief');
  assert.deepEqual(seen[0]!.tools, [{ name: 'lookup', description: 'Looks up an order.', input_schema: schema }]);
  // turn 1, both tools together, turn 2, then the replay that returns.
  assert.equal(result.invocations, 4);
});

test('an approved tool runs after notify and the event', async () => {
  const notified: unknown[] = [];
  const ran: string[] = [];
  const { model } = scripted({ toolCalls: [call('r', 'refund', { id: '9' }), call('l', 'lookup', { id: '9' })], stopReason: 'tool_use' }, { text: 'Refunded.' });
  const agent = defineAgent({
    name: 'support', model,
    tools: [
      defineTool({ name: 'refund', description: '', inputSchema: schema, requiresApproval: true, run: (input: { id: string }) => { ran.push(input.id); return 'refunded'; } }),
      defineTool({ name: 'lookup', description: '', inputSchema: schema, run: () => 'found' }),
    ],
    approval: { timeout: '2h', notify: (request) => { notified.push([request.event, request.tool, request.input, request.runId]); } },
  });
  const result = await runWorkflowLocally(flow(agent), 'refund 9', { events: { 'agent.support.approval.1.0': [{ approved: true }] } });
  assert.equal(result.status, 'succeeded', result.error);
  assert.deepEqual(ran, ['9']);
  assert.deepEqual(notified, [['agent.support.approval.1.0', 'refund', { id: '9' }, 'local-run']]);
  assert.deepEqual(names(result.journal), ['agent.support.turn.1', 'agent.support.notify.1.0', 'agent.support.tool.1.1', 'agent.support.approval.1.0', 'agent.support.tool.1.0', 'agent.support.turn.2']);
});

for (const [label, events, why] of [
  ['timeout', {}, 'timed out'],
  ['denied with reason', { 'agent.support.approval.1.0': [{ approved: false, reason: 'too large' }] }, 'too large'],
  ['not literally true', { 'agent.support.approval.1.0': [{ approved: 'yes' }] }, 'denied'],
] as const) {
  test(`an unapproved tool does not run (${label})`, async () => {
    let ran = 0;
    const { model, seen } = scripted({ toolCalls: [call('r', 'refund')], stopReason: 'tool_use' }, { text: 'Sorry.' });
    const agent = defineAgent({ name: 'support', model, tools: [defineTool({ name: 'refund', description: '', inputSchema: schema, requiresApproval: true, run: () => { ran++; } })] });
    const result = await runWorkflowLocally(flow(agent), 'refund', { events: events as Record<string, unknown[]> });
    assert.equal(result.status, 'succeeded', result.error);
    assert.equal(ran, 0);
    const message = toolMessages(seen[1]!)[0];
    assert.equal(message.is_error, true);
    assert.match(message.content, /not approved/);
    assert.ok(message.content.includes(why));
  });
}

test('large tool results are cut before they are recorded', async () => {
  const { model } = scripted({ toolCalls: [call('a', 'dump')], stopReason: 'tool_use' }, { text: 'ok' });
  const agent = defineAgent({ name: 'p', model, tools: [defineTool({ name: 'dump', description: '', inputSchema: schema, maxResultBytes: 1024, run: () => 'é'.repeat(100_000) })] });
  const result = await runWorkflowLocally(flow(agent), 'go');
  const recorded = (result.journal.find((entry) => entry.name === 'agent.p.tool.1.0')!.output as { content: string }).content;
  assert.ok(Buffer.byteLength(recorded) <= 1024);
  assert.match(recorded, /\[truncated: kept \d+ of 200000 bytes\]$/);
  assert.ok(!recorded.includes('�'));
});

test('a failed or unknown tool becomes an error result and the run goes on', async () => {
  const { model, seen } = scripted({ toolCalls: [call('a', 'stock'), call('b', 'nope')], stopReason: 'tool_use' }, { text: 'Try later.' });
  const agent = defineAgent({ name: 'p', model, tools: [defineTool({ name: 'stock', description: '', inputSchema: schema, run: () => { throw new NonRetryableError('warehouse offline'); } })] });
  const result = await runWorkflowLocally(flow(agent), 'go');
  assert.equal(result.status, 'succeeded', result.error);
  const [failed, unknown] = toolMessages(seen[1]!);
  assert.ok(failed.is_error && failed.content.includes('warehouse offline'));
  assert.ok(unknown.is_error && unknown.content.includes('unknown tool "nope"'));
});

test('retryable tool failures use the tool retry policy', async () => {
  const attempts: number[] = [];
  const { model } = scripted({ toolCalls: [call('a', 'flaky')], stopReason: 'tool_use' }, { text: 'done' });
  const agent = defineAgent({ name: 'p', model, tools: [defineTool({ name: 'flaky', description: '', inputSchema: schema, retry: { maxAttempts: 2 }, run: (_input, context) => { attempts.push(context.attempt); if (context.attempt < 2) throw new Error('blip'); return 'ok'; } })] });
  const result = await runWorkflowLocally(flow(agent), 'go');
  assert.equal(result.status, 'succeeded', result.error);
  assert.deepEqual(attempts, [1, 2]);
});

test('maxTurns stops the loop', async () => {
  const { model } = scripted(...[0, 1, 2].map((n) => ({ text: `step ${n}`, toolCalls: [call(String(n), 't')], stopReason: 'tool_use' })));
  const agent = defineAgent({ name: 'p', model, maxTurns: 3, tools: [defineTool({ name: 't', description: '', inputSchema: schema, run: () => 'x' })] });
  const result = await runWorkflowLocally(flow(agent), 'go');
  assert.deepEqual(result.output, { text: 'step 2', stop: 'max_turns', turns: 3, usage: [0, 0] });
});

test('the journal budget stops the loop before the platform limit', async () => {
  const { model } = scripted(...Array.from({ length: 10 }, (_, n) => ({ toolCalls: [call(String(n), 't')], stopReason: 'tool_use' })));
  const agent = defineAgent({ name: 'p', model, journalBudgetBytes: 5000, tools: [defineTool({ name: 't', description: '', inputSchema: schema, run: () => 'y'.repeat(2000) })] });
  const result = await runWorkflowLocally(flow(agent), 'go');
  const output = result.output as { stop: string; turns: number };
  assert.equal(output.stop, 'journal_limit');
  assert.ok(output.turns >= 1 && output.turns < 10);
});

test('a turn runs only the calls that fit the operation budget, then stops', async () => {
  let ran = 0;
  const { model, seen } = scripted({ toolCalls: Array.from({ length: 8 }, (_, n) => call(String(n), 't')), stopReason: 'tool_use' }, { text: 'never asked' });
  const agent = defineAgent({ name: 'p', model, operationBudget: 6, tools: [defineTool({ name: 't', description: '', inputSchema: schema, run: () => { ran++; return 'ok'; } })] });
  const result = await runWorkflowLocally(flow(agent), 'go');
  assert.equal(result.status, 'succeeded', result.error);
  // 6 operations: the model step and five calls.
  assert.equal(ran, 5);
  assert.deepEqual((result.output as { stop: string; turns: number }).stop, 'journal_limit');
  assert.equal(seen.length, 1);
  assert.equal(result.journal.length, 6);
});

test('a turn runs only the calls whose results fit the journal budget', async () => {
  const { model } = scripted({ toolCalls: Array.from({ length: 4 }, (_, n) => call(String(n), 't')), stopReason: 'tool_use' });
  const agent = defineAgent({ name: 'p', model, journalBudgetBytes: 2500, tools: [defineTool({ name: 't', description: '', inputSchema: schema, maxResultBytes: 1000, run: () => 'ok' })] });
  const result = await runWorkflowLocally(flow(agent), 'go');
  assert.deepEqual(names(result.journal), ['agent.p.turn.1', 'agent.p.tool.1.0', 'agent.p.tool.1.1']);
  assert.equal((result.output as { stop: string }).stop, 'journal_limit');
});

test('a notify that keeps failing denies its call and the run goes on', async () => {
  let ran = 0;
  const { model, seen } = scripted({ toolCalls: [call('r', 'refund'), call('l', 'lookup')], stopReason: 'tool_use' }, { text: 'Could not ask.' });
  const agent = defineAgent({
    name: 'support', model,
    tools: [
      defineTool({ name: 'refund', description: '', inputSchema: schema, requiresApproval: true, run: () => { ran++; } }),
      defineTool({ name: 'lookup', description: '', inputSchema: schema, run: () => 'found' }),
    ],
    approval: { notify: () => { throw new NonRetryableError('slack is down'); } },
  });
  const result = await runWorkflowLocally(flow(agent), 'refund');
  assert.equal(result.status, 'succeeded', result.error);
  assert.equal(ran, 0);
  const [denied, found] = toolMessages(seen[1]!);
  assert.ok(denied.is_error && /could not be sent.*slack is down/.test(denied.content), denied.content);
  assert.equal(found.content, 'found');
  assert.ok(!names(result.journal).includes('agent.support.approval.1.0'));
});

test('the same agent cannot run twice in a workflow without distinct names', async () => {
  const { model } = scripted({ text: 'a' }, { text: 'b' }, { text: 'c' });
  const agent = defineAgent({ name: 'support', model });
  const twice = defineWorkflow('twice', async (input: { named: boolean }, wf) => {
    await runAgent(wf, agent, 'one', input.named ? { name: 'first' } : {});
    return (await runAgent(wf, agent, 'two', input.named ? { name: 'second' } : {})).text;
  });
  const refused = await runWorkflowLocally(twice, { named: false });
  assert.equal(refused.status, 'failed');
  assert.match(refused.error ?? '', /already ran in this workflow/);
  assert.equal((await runWorkflowLocally(twice, { named: true })).status, 'succeeded');
});

test('a model call that outlives its timeout fails with a clear message', async () => {
  const fetcher = ((_url: string, init: RequestInit) => new Promise((_resolve, reject) => {
    init.signal!.addEventListener('abort', () => reject(init.signal!.reason));
  })) as unknown as typeof fetch;
  const adapter = anthropic({ model: 'm', apiKey: 'k', timeoutMs: 20, fetch: fetcher });
  await assert.rejects(adapter.call({ messages: [], tools: [] }, { attempt: 1, idempotencyKey: 'k' }), (error: unknown) => !(error instanceof NonRetryableError) && /within 20 ms.*code\.timeout/.test((error as Error).message));
});

test('a run name overrides the agent name and a message list is used as is', async () => {
  const { model, seen } = scripted({ text: 'hi' });
  const result = await runWorkflowLocally(flow(defineAgent({ name: 'p', model }), { name: 'second' }), [{ role: 'user', content: 'hello' }]);
  assert.deepEqual(names(result.journal), ['agent.second.turn.1']);
  assert.deepEqual(seen[0]!.messages, [{ role: 'user', content: 'hello' }]);
});

test('names are validated', () => {
  const { model } = scripted();
  assert.throws(() => defineAgent({ name: 'bad name', model }));
  assert.throws(() => defineTool({ name: 'bad.name', description: '', inputSchema: schema, run: () => null }));
  const tool = defineTool({ name: 't', description: '', inputSchema: schema, run: () => null });
  assert.throws(() => defineAgent({ name: 'p', model, tools: [tool, tool] }));
});

// ---------------------------------------------------------------- adapters

function fakeFetch(handler: (url: string, init: RequestInit) => Response) {
  const calls: { url: string; headers: Record<string, string>; body: any }[] = [];
  const fetcher = (async (url: string, init: RequestInit) => {
    calls.push({ url, headers: init.headers as Record<string, string>, body: JSON.parse(String(init.body)) });
    return handler(url, init);
  }) as unknown as typeof fetch;
  return { fetcher, calls };
}

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } });

test('the anthropic adapter uses the gateway variables and maps tool use', async () => {
  process.env.ANTHROPIC_BASE_URL = 'https://gw.example/i/int_1/anthropic/';
  process.env.ANTHROPIC_API_KEY = 'placeholder';
  try {
    let n = 0;
    const { fetcher, calls } = fakeFetch(() => (n++ === 0
      ? json(200, { content: [{ type: 'text', text: 'Checking.' }, { type: 'tool_use', id: 'toolu_1', name: 'lookup', input: { id: '7' } }], stop_reason: 'tool_use', usage: { input_tokens: 12, output_tokens: 5 } })
      : json(200, { content: [{ type: 'text', text: 'Shipped.' }], stop_reason: 'end_turn', usage: { input_tokens: 30, output_tokens: 2 } })));
    const agent = defineAgent({ name: 'a', model: anthropic({ model: 'claude-sonnet-5-5', maxTokens: 512, fetch: fetcher }), system: 'sys', tools: [defineTool({ name: 'lookup', description: 'Looks up.', inputSchema: schema, run: () => 'shipped' })] });
    const result = await runWorkflowLocally(flow(agent), 'where is 7?');
    assert.equal(result.status, 'succeeded', result.error);
    assert.equal((result.output as { text: string }).text, 'Shipped.');
    assert.equal(calls[0]!.url, 'https://gw.example/i/int_1/anthropic/v1/messages');
    assert.equal(calls[0]!.headers['x-api-key'], 'placeholder');
    assert.equal(calls[0]!.headers['anthropic-version'], '2023-06-01');
    assert.equal(calls[0]!.body.max_tokens, 512);
    assert.equal(calls[0]!.body.system, 'sys');
    assert.deepEqual(calls[1]!.body.messages.at(-1), { role: 'user', content: [{ type: 'tool_result', tool_use_id: 'toolu_1', content: 'shipped' }] });
    assert.equal(calls[1]!.body.messages[1].content[1].type, 'tool_use');
  } finally {
    delete process.env.ANTHROPIC_BASE_URL;
    delete process.env.ANTHROPIC_API_KEY;
  }
});

for (const [status, retryable] of [[401, false], [400, false], [529, true]] as const) {
  test(`anthropic ${status} is ${retryable ? '' : 'not '}retried`, async () => {
    const { fetcher } = fakeFetch(() => new Response('nope', { status }));
    const adapter = anthropic({ model: 'm', apiKey: 'k', fetch: fetcher });
    await assert.rejects(adapter.call({ messages: [], tools: [] }, { attempt: 1, idempotencyKey: 'k' }), (error: unknown) => (error instanceof NonRetryableError) === !retryable);
  });
}

test('a missing key is not retried', async () => {
  delete process.env.ANTHROPIC_API_KEY;
  delete process.env.OPENAI_API_KEY;
  for (const adapter of [anthropic({ model: 'm' }), openai({ model: 'm' })]) {
    await assert.rejects(adapter.call({ messages: [], tools: [] }, { attempt: 1, idempotencyKey: 'k' }), (error: unknown) => error instanceof NonRetryableError && /gregale add ai/.test((error as Error).message));
  }
});

test('the openai adapter maps tool calls and invalid arguments', async () => {
  process.env.OPENAI_BASE_URL = 'https://gw.example/v1';
  process.env.OPENAI_API_KEY = 'placeholder';
  try {
    let n = 0;
    const { fetcher, calls } = fakeFetch(() => (n++ === 0
      ? json(200, { choices: [{ finish_reason: 'tool_calls', message: { role: 'assistant', content: null, tool_calls: [
        { id: 'call_1', type: 'function', function: { name: 'lookup', arguments: '{"id": "3"}' } },
        { id: 'call_2', type: 'function', function: { name: 'lookup', arguments: '{not json' } },
      ] } }], usage: { prompt_tokens: 9, completion_tokens: 4 } })
      : json(200, { choices: [{ finish_reason: 'stop', message: { role: 'assistant', content: 'Done.' } }], usage: { prompt_tokens: 20, completion_tokens: 1 } })));
    const agent = defineAgent({ name: 'o', model: openai({ model: 'gpt-5', maxTokens: 300, fetch: fetcher }), system: 'sys', tools: [defineTool({ name: 'lookup', description: 'Looks up.', inputSchema: schema, run: (input: { id: string }) => `order ${input.id}` })] });
    const result = await runWorkflowLocally(flow(agent), 'go');
    assert.equal(result.status, 'succeeded', result.error);
    assert.deepEqual(result.output, { text: 'Done.', stop: 'stop', turns: 2, usage: [29, 5] });
    assert.equal(calls[0]!.url, 'https://gw.example/v1/chat/completions');
    assert.equal(calls[0]!.headers.authorization, 'Bearer placeholder');
    assert.deepEqual(calls[0]!.body.messages[0], { role: 'system', content: 'sys' });
    assert.equal(calls[0]!.body.max_completion_tokens, 300);
    assert.deepEqual(calls[0]!.body.tools[0], { type: 'function', function: { name: 'lookup', description: 'Looks up.', parameters: schema } });
    const tools = calls[1]!.body.messages.filter((m: any) => m.role === 'tool');
    assert.deepEqual(tools[0], { role: 'tool', tool_call_id: 'call_1', content: 'order 3' });
    assert.match(tools[1].content, /invalid tool arguments/);
  } finally {
    delete process.env.OPENAI_BASE_URL;
    delete process.env.OPENAI_API_KEY;
  }
});
