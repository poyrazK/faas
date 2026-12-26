// Runs each example through its real SDK against a local server that plays
// both the model API and Gregale. No key, network or billed call.
import assert from 'node:assert/strict';
import { once } from 'node:events';
import { createServer } from 'node:http';
import { after, beforeEach, test } from 'node:test';

const source = 'def main(input, context):\n    return sum(range(101))\n';
const call = { runtime: 'python313', source };
const succeeded = { id: 'run-1', status: 'succeeded', result: 5050, stdout: '', stderr: '', output_truncated: false };

let runs, modelRequests, receipt;
beforeEach(() => { runs = []; modelRequests = []; receipt = succeeded; });

const claudeReply = (asked) => ({
  id: 'msg_1', type: 'message', role: 'assistant', model: 'claude-opus-5-6', stop_sequence: null,
  usage: { input_tokens: 1, output_tokens: 1 },
  ...(asked
    ? { stop_reason: 'end_turn', content: [{ type: 'text', text: 'The sum is 5050.' }] }
    : { stop_reason: 'tool_use', content: [{ type: 'tool_use', id: 'toolu_1', name: 'run_code', input: call }] }),
});
const openaiReply = (asked) => ({
  id: 'resp_1', object: 'response', created_at: 1, status: 'completed', model: 'test', parallel_tool_calls: true, tools: [], error: null,
  usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2, input_tokens_details: { cached_tokens: 0 }, output_tokens_details: { reasoning_tokens: 0 } },
  output: asked
    ? [{ id: 'm1', type: 'message', role: 'assistant', status: 'completed', content: [{ type: 'output_text', text: 'The sum is 5050.', annotations: [] }] }]
    : [{ id: 'f1', type: 'function_call', call_id: 'call_1', name: 'run_code', arguments: JSON.stringify(call), status: 'completed' }],
});

const server = createServer(async (req, res) => {
  let text = '';
  for await (const chunk of req) text += chunk;
  const path = new URL(req.url, 'http://local').pathname;
  const json = (value, status = 200) => res.writeHead(status, { 'content-type': 'application/json' }).end(JSON.stringify(value));
  if (path === '/v1/messages' || path === '/v1/responses') {
    const body = JSON.parse(text);
    modelRequests.push(body);
    return json((path === '/v1/messages' ? claudeReply : openaiReply)(modelRequests.length > 1));
  }
  if (path === '/v1/executions' && req.method === 'POST') {
    assert.equal(req.headers.authorization, 'Bearer test-gregale');
    runs.push(JSON.parse(text));
    return json({ id: 'run-1', status: 'queued' }, 202);
  }
  if (path === '/v1/executions/run-1/events') {
    return res.writeHead(200, { 'content-type': 'text/event-stream' })
      .end(`id: 1\nevent: terminal\ndata: ${JSON.stringify({ status: receipt.status })}\n\n`);
  }
  if (path === '/v1/executions/run-1') return json(receipt);
  json({ error: `unexpected ${req.method} ${path}` }, 404);
});
server.listen(0, '127.0.0.1');
await once(server, 'listening');
after(() => { server.close(); server.closeAllConnections(); });

const base = `http://127.0.0.1:${server.address().port}`;
Object.assign(process.env, {
  GREGALE_API_BASE: base, GREGALE_API_KEY: 'test-gregale',
  ANTHROPIC_API_KEY: 'test', OPENAI_API_KEY: 'test', OPENAI_BASE_URL: `${base}/v1`,
  OPENAI_AGENTS_DISABLE_TRACING: '1',
});

// The Anthropic SDK takes the origin; the AI SDK's provider takes the /v1 URL.
const examples = { './claude.mjs': base, './openai.mjs': '', './vercel-ai.mjs': `${base}/v1` };

for (const [file, anthropicBase] of Object.entries(examples)) {
  test(`${file} runs the model's code and answers from its result`, { timeout: 20_000 }, async () => {
    process.env.ANTHROPIC_BASE_URL = anthropicBase;
    const { ask } = await import(file);
    assert.equal(await ask('What is 1 + 2 + ... + 100?'), 'The sum is 5050.');
    assert.equal(runs.length, 1);
    assert.equal(runs[0].source, source);
    assert.equal(runs[0].runtime, 'python313');
    assert.equal(runs[0].limits.timeout_ms, 10_000);
    assert.equal(modelRequests.length, 2);
    const offered = JSON.stringify(modelRequests[0].tools);
    assert.match(offered, /run_code/);
    assert.match(offered, /no network/);
    assert.match(JSON.stringify(modelRequests[1]), /5050/);
    // Unset, the AI SDK asks for the model's longest answer, which an AI
    // gateway budget reserves and refuses.
    if (anthropicBase) assert.deepEqual(modelRequests.map((body) => body.max_tokens), [16_000, 16_000]);
  });
}

test('a failed run reaches the model as text it can act on', async () => {
  receipt = { ...succeeded, status: 'failed', result: undefined, stderr: 'NameError: x', failure: { code: 'guest_error', message: 'the program failed' } };
  const { runCode } = await import('./run-code.mjs');
  assert.deepEqual(JSON.parse(await runCode(call)), { status: 'failed', stdout: '', stderr: 'NameError: x', failure: receipt.failure });
});
