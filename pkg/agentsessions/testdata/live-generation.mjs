import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import { pathToFileURL } from 'node:url';

const [sdk, apiURL, id, runId, action] = process.argv.slice(2);
const { agentSessions, openai, defineSessionAgent, runWorkflowLocally } = await import(pathToFileURL(sdk).href);
const connection = { app: 'shop', apiURL, apiKey: 'local-fixture' };
const session = agentSessions({ ...connection, agent: 'repair' }).open(id);
const ready = Promise.withResolvers();
const disconnected = Promise.withResolvers();
let output;
let calls = 0;
function send(data) {
  output.write('data: ' + (typeof data === 'string' ? data : JSON.stringify(data)) + '\n\n');
}
const provider = createServer(async (req, res) => {
  calls++;
  assert.equal(req.url, '/chat/completions');
  assert.equal(req.headers.authorization, 'Bearer model-fixture');
  let body = '';
  for await (const chunk of req) body += chunk;
  const request = JSON.parse(body);
  assert.equal(request.stream, true);
  assert.equal(request.stream_options.include_usage, true);
  res.once('close', () => disconnected.resolve());
  res.setHeader('Content-Type', 'text/event-stream');
  output = res;
  ready.resolve();
});
provider.listen(0, '127.0.0.1');
await once(provider, 'listening');
const model = openai({ model: 'fixture', apiKey: 'model-fixture',
  baseUrl: 'http://127.0.0.1:' + provider.address().port });
const flow = defineSessionAgent('repair', { ...connection, streamText: true, agent: {
  name: 'repair', model, budget: { pricing: { inputUSDPerMillionTokens: 1, outputUSDPerMillionTokens: 5 } },
} });
try {
  const task = runWorkflowLocally(flow, { sessionId: id, message: 'fix', history: [], remaining: {} }, { runId });
  await Promise.race([ready.promise, task.then(result => { if (!output) throw Error(JSON.stringify(result)); })]);
  if (action === 'cancel') {
    assert.ok(!output.destroyed);
    assert.equal((await session.cancel(runId)).status, 'cancelled');
    assert.equal((await task).status, 'failed');
    await disconnected.promise;
    assert.ok(output.destroyed);
  } else {
    send({ choices: [{ index: 0, delta: { content: 'hello' } }] });
    let cursor;
    for await (const e of session.stream(runId)) {
      if (e.type === 'message.delta') {
        assert.equal(e.data.text, 'hello');
        cursor = e.id;
        break;
      }
    }
    assert.ok(cursor);
    const limit = action === 'limit';
    // Leave one byte in the 16 KiB preview. The next code point takes four.
    const suffix = limit ? 'x'.repeat(16383 - Buffer.byteLength('hello')) : ' ✓';
    const content = limit ? suffix + '🌍' : suffix;
    send({ choices: [{ index: 0, delta: { content }, finish_reason: 'stop' }] });
    send({ choices: [], usage: { prompt_tokens: 10, completion_tokens: 3 } });
    send('[DONE]');
    output.end();
    const result = await task;
    assert.equal(result.status, 'succeeded', result.error);
    if (limit) {
      assert.match(result.output.text, /… \[truncated\]$/);
      assert.ok(Buffer.byteLength(result.output.text) <= 16384);
    } else {
      assert.equal(result.output.text, 'hello ✓');
    }
    assert.equal(result.output.used.tokens, 13);
    assert.equal(result.output.used.estimatedCostUSD, 0.000025);
    for await (const e of session.stream(runId, { after: cursor })) {
      assert.equal(e.type, 'message.delta');
      assert.equal(e.data.text, suffix);
      assert.ok(e.id > cursor);
      break;
    }
  }
  assert.equal(calls, 1);
} finally {
  provider.close();
  provider.closeAllConnections();
}
