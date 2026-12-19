import assert from 'node:assert/strict';
import test from 'node:test';
import { randomUUID } from 'node:crypto';
import {
  anthropic, openai, defineSessionAgent, runWorkflowLocally, type ModelStream,
} from '../src/workflows.js';

const context = { attempt: 1, idempotencyKey: 'workflow/run/turn' };
const request = { messages: [], tools: [] };
const headers = { 'content-type': 'text/event-stream; charset=utf-8' };
function listen(chunks: string[]): ModelStream {
  return { signal: new AbortController().signal, onText: text => chunks.push(text) };
}
function fragmented(...events: unknown[]) {
  const sse = events.map(event => ': ping\r\ndata: ' +
    (typeof event === 'string' ? event : JSON.stringify(event)) + '\r\n\r\n').join('');
  return new Response(new ReadableStream({
    start(c) {
      for (const byte of Buffer.from(sse)) c.enqueue(new Uint8Array([byte]));
      c.close();
    },
  }), { headers });
}

test('OpenAI streams Unicode, assembles interleaved tools and accounts for the final usage frame', async () => {
  const chunks: string[] = [];
  const model = openai({ model: 'fixture', apiKey: 'test', fetch: async (_, init) => {
    const body = JSON.parse(String(init!.body));
    assert.equal(body.stream, true);
    assert.equal(body.stream_options.include_usage, true);
    return fragmented(
      { choices: [{ index: 0, delta: { content: 'İstanbul ' } }, { index: 1, delta: { content: 'discarded' } }] },
      { choices: [{ delta: { content: '✓', reasoning_content: 'private', tool_calls: [
        { index: 1, id: 'bravo', function: { name: 'read', arguments: '{"x":' } },
        { index: 0, id: 'alpha', function: { name: 'edit', arguments: '{"a":' } },
      ] } }] },
      { choices: [{ delta: { tool_calls: [
        { index: 0, function: { arguments: '"secret"}' } },
        { index: 1, function: { arguments: '1}' } },
      ] }, finish_reason: 'tool_calls' }] },
      { choices: [], usage: { prompt_tokens: 12, completion_tokens: 7 } }, '[DONE]');
  } });
  const result = await model.call(request, context, listen(chunks));
  assert.deepEqual(chunks, ['İstanbul ', '✓']);
  assert.equal(result.text, chunks.join(''));
  assert.deepEqual(result.toolCalls, [
    { id: 'alpha', name: 'edit', input: { a: 'secret' } },
    { id: 'bravo', name: 'read', input: { x: 1 } },
  ]);
  assert.deepEqual(result.usage, { inputTokens: 12, outputTokens: 7 });
});

test('Anthropic forwards visible text only and merges cumulative usage exactly once', async () => {
  const chunks: string[] = [];
  const model = anthropic({ model: 'fixture', apiKey: 'test', fetch: async (_, init) => {
    assert.equal(JSON.parse(String(init!.body)).stream, true);
    return fragmented(
      { type: 'message_start', message: { usage: { input_tokens: 17, output_tokens: 1 } } },
      { type: 'ping' },
      { type: 'content_block_start', index: 0, content_block: { type: 'thinking', thinking: '' } },
      { type: 'content_block_delta', index: 0, delta: { type: 'thinking_delta', thinking: 'private' } },
      { type: 'content_block_delta', index: 0, delta: { type: 'signature_delta', signature: 'signature' } },
      { type: 'content_block_stop', index: 0 },
      { type: 'content_block_start', index: 1, content_block: { type: 'text', text: 'hello' } },
      { type: 'content_block_delta', index: 1, delta: { type: 'text_delta', text: ' 👋' } },
      { type: 'content_block_stop', index: 1 },
      { type: 'content_block_start', index: 2, content_block: { type: 'tool_use', id: 'a', name: 'edit', input: {} } },
      { type: 'content_block_delta', index: 2, delta: { type: 'input_json_delta', partial_json: '{"value":' } },
      { type: 'content_block_delta', index: 2, delta: { type: 'input_json_delta', partial_json: '"hidden"}' } },
      { type: 'content_block_stop', index: 2 },
      { type: 'message_delta', delta: { stop_reason: 'tool_use' }, usage: { output_tokens: 9 } },
      { type: 'message_stop' });
  } });
  const result = await model.call(request, context, listen(chunks));
  assert.deepEqual(chunks, ['hello', ' 👋']);
  assert.equal(result.text, chunks.join(''));
  assert.deepEqual(result.toolCalls, [{ id: 'a', name: 'edit', input: { value: 'hidden' } }]);
  assert.deepEqual(result.usage, { inputTokens: 17, outputTokens: 9 });
});

test('broken provider streams fail before any partial tool can run', async () => {
  for (const data of [
    [{ choices: [{ delta: { content: 'incomplete' } }] }],
    [{ choices: [{ delta: { tool_calls: [{ index: 0, id: 'a', function: { name: 'edit', arguments: '{"path":' } }] },
      finish_reason: 'tool_calls' }] }, '[DONE]'],
    [{ error: { message: 'private detail' } }],
    ['[DONE]'],
  ]) {
    const model = openai({ model: 'fixture', apiKey: 'test', fetch: async () => fragmented(...data) });
    await assert.rejects(model.call(request, context, listen([])), /^Error: Incomplete or invalid model stream$/);
  }
  const model = anthropic({ model: 'fixture', apiKey: 'test', fetch: async () => fragmented(
    { type: 'message_start', message: {} },
    { type: 'content_block_start', index: 0, content_block: { type: 'tool_use', id: 'a', name: 'test' } },
    { type: 'message_stop' }) });
  await assert.rejects(model.call(request, context, listen([])), /invalid model stream/);
});

test('session streaming is opt-in and restoring a completed model step never repeats the request', async () => {
  const sessionId = randomUUID();
  const runId = randomUUID();
  let calls = 0;
  const agent = defineSessionAgent('review', {
    app: 'shop', apiKey: 'test', fetch: async (_, init) => {
      assert.equal(init?.method, 'GET');
      return Response.json({ id: sessionId, state: 'running', turns: [{ runId, message: 'check' }] });
    },
    agent: { name: 'review', model: openai({ model: 'fixture', apiKey: 'provider', fetch: async (_, init) => {
      assert.equal(JSON.parse(String(init!.body)).stream, undefined);
      calls++;
      return Response.json({ choices: [{ message: { content: 'all good' }, finish_reason: 'stop' }] });
    } }) },
  });
  const result = await runWorkflowLocally(agent, { sessionId, message: 'check', remaining: {}, history: [] }, { runId });
  assert.equal(result.status, 'succeeded', result.error);
  assert.equal(calls, 1);
  assert.equal(result.journal[0]!.output, 2);
});

test('refused uploads do not call a provider', async () => {
  const sessionId = randomUUID();
  const runId = randomUUID();
  let calls = 0;
  const agent = defineSessionAgent('review', {
    app: 'shop', apiKey: 'test', streamText: true, fetch: async (url, init) => {
      if (init?.method === 'GET') return Response.json({ id: sessionId, state: 'running', turns: [{ runId, message: 'check' }] });
      assert.ok(String(url).endsWith('/runs/' + runId + '/model-stream'));
      return new Response('', { status: 409 });
    },
    agent: { name: 'review', model: openai({ model: 'fixture', apiKey: 'provider', fetch: async () => {
      calls++;
      throw Error('unexpected');
    } }) },
  });
  const result = await runWorkflowLocally(agent, { sessionId, message: 'check', remaining: {}, history: [] }, { runId });
  assert.equal(result.status, 'failed');
  assert.equal(calls, 0);
  assert.match(result.error!, /409/);
});

function sessionAgent(stream: (url: string) => Response, provider: () => Response, extra: object = {}) {
  const sessionId = randomUUID();
  const runId = randomUUID();
  const agent = defineSessionAgent('review', {
    app: 'shop', apiKey: 'test', streamText: true, fetch: async (url, init) => {
      if (init?.method === 'GET') return Response.json({ id: sessionId, state: 'running', turns: [{ runId, message: 'check' }] });
      assert.ok(String(url).endsWith('/runs/' + runId + '/model-stream'));
      return stream(String(url));
    },
    agent: { name: 'review', model: openai({ model: 'fixture', apiKey: 'provider', fetch: async () => provider() }), ...extra },
  });
  return { agent, input: { sessionId, message: 'check', remaining: {}, history: [] }, runId };
}
const reply = () => fragmented({ choices: [{ delta: { content: 'all good' }, finish_reason: 'stop' }] },
  { choices: [], usage: { prompt_tokens: 3, completion_tokens: 2 } }, '[DONE]');

test('a rate-limited or unavailable preview still runs the model, without live text', async () => {
  for (const status of [429, 503]) {
    let calls = 0;
    const { agent, input, runId } = sessionAgent(() => new Response('', { status }), () => { calls++; return reply(); });
    const result = await runWorkflowLocally(agent, input, { runId });
    assert.equal(result.status, 'succeeded', result.error);
    assert.equal(calls, 1);
    assert.equal((result.output as { text: string }).text, 'all good');
  }
});

test('a preview channel that closes mid-generation keeps the paid call and its result', async () => {
  let calls = 0;
  let release!: () => void;
  const closed = new Promise<void>(resolve => { release = resolve; });
  const { agent, input, runId } = sessionAgent(() => new Response(new ReadableStream({
    start(c) {
      c.enqueue(Buffer.from('data: ready\n\n'));
      // The server's stream ends (timeout, deploy) before the model finishes.
      c.close();
      setTimeout(release, 20);
    },
  }), { headers }), () => {
    calls++;
    const sse = reply();
    return new Response(new ReadableStream({
      async start(c) {
        await closed;
        const reader = sse.body!.getReader();
        for (;;) {
          const { done, value } = await reader.read();
          if (done) break;
          c.enqueue(value);
        }
        c.close();
      },
    }), { headers });
  });
  const result = await runWorkflowLocally(agent, input, { runId });
  assert.equal(result.status, 'succeeded', result.error);
  assert.equal(calls, 1);
  assert.equal((result.output as { text: string }).text, 'all good');
});

test('an explicit cancellation still stops the model call', async () => {
  const { agent, input, runId } = sessionAgent(() => new Response('data: ready\n\ndata: cancelled\n\n', { headers }),
    () => new Response(new ReadableStream({ start() { /* never answers */ } }), { headers }));
  const result = await runWorkflowLocally(agent, input, { runId });
  assert.equal(result.status, 'failed');
  assert.match(result.error!, /cancelled the model call/);
});

test('a session cost limit on an agent without pricing fails once, before any model call', async () => {
  let calls = 0;
  const { agent, input, runId } = sessionAgent(() => { throw Error('unexpected'); }, () => { calls++; return reply(); });
  const result = await runWorkflowLocally(agent, { ...input, remaining: { maxCostUSD: 5 } }, { runId });
  assert.equal(result.status, 'failed');
  assert.equal(calls, 0);
  assert.match(result.error!, /no budget.pricing/);
  assert.equal(result.journal.filter(op => op.status === 'retrying').length, 0);
});

test('streamed tool calls match the JSON adapters: any finish reason, server tool blocks, newer events', async () => {
  const oa = openai({ model: 'fixture', apiKey: 'test', fetch: async () => fragmented(
    { choices: [{ delta: { tool_calls: [{ index: 0, id: 'a', function: { name: 'edit', arguments: '{"x":1}' } }] } }] },
    { choices: [{ delta: {}, finish_reason: 'stop' }] }, '[DONE]') });
  const forced = await oa.call(request, context, listen([]));
  assert.deepEqual(forced.toolCalls, [{ id: 'a', name: 'edit', input: { x: 1 } }]);
  assert.equal(forced.stopReason, 'stop');

  const chunks: string[] = [];
  const an = anthropic({ model: 'fixture', apiKey: 'test', fetch: async () => fragmented(
    { type: 'message_start', message: { usage: { input_tokens: 4 } } },
    { type: 'content_block_start', index: 0, content_block: { type: 'server_tool_use', id: 's', name: 'web_search', input: {} } },
    { type: 'content_block_delta', index: 0, delta: { type: 'input_json_delta', partial_json: '{"query":' } },
    { type: 'content_block_delta', index: 0, delta: { type: 'input_json_delta', partial_json: '"gregale"}' } },
    { type: 'content_block_stop', index: 0 },
    { type: 'some_future_event', detail: true },
    { type: 'content_block_start', index: 1, content_block: { type: 'text', text: '' } },
    { type: 'content_block_delta', index: 1, delta: { type: 'future_delta', value: 1 } },
    { type: 'content_block_delta', index: 1, delta: { type: 'text_delta', text: 'found it' } },
    { type: 'content_block_stop', index: 1 },
    { type: 'message_delta', delta: { stop_reason: 'end_turn' }, usage: { output_tokens: 3 } },
    { type: 'message_stop' }) });
  const searched = await an.call(request, context, listen(chunks));
  assert.equal(searched.text, 'found it');
  assert.deepEqual(chunks, ['found it']);
  assert.deepEqual((searched.message as { content: unknown[] }).content[0],
    { type: 'server_tool_use', id: 's', name: 'web_search', input: { query: 'gregale' } });
  assert.deepEqual(searched.toolCalls, []);

  for (const bad of [
    { type: 'error', error: { type: 'overloaded_error' } },
    { type: 'message_start', message: {} },
    { type: 'content_block_delta', index: 0, delta: { type: 'text_delta', text: 'x' } },
  ]) {
    const model = anthropic({ model: 'fixture', apiKey: 'test', fetch: async () => fragmented(
      { type: 'message_start', message: {} }, bad, { type: 'message_delta', delta: { stop_reason: 'end_turn' } }, { type: 'message_stop' }) });
    await assert.rejects(model.call(request, context, listen([])), /invalid model stream/);
  }
});
