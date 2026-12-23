import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const [sdk, apiURL, dir, action] = process.argv.slice(2);
const { agentSessions, customModel, defineSessionAgent, runWorkflowLocally } = await import(pathToFileURL(sdk).href);
const conn = { agent: 'repair', app: 'shop', apiURL, apiKey: 'local-fixture' };
const sessions = agentSessions(conn);
const data = JSON.parse(readFileSync(0, 'utf8'));

async function run() {
  if (action === 'create') return (await sessions.create({ budget: { maxTokens: 100, maxRuns: 2 } })).id;
  if (action === 'submit') return sessions.open(data.id).submit(data.message);
  if (action === 'close') return sessions.open(data).close();
  if (action === 'events') {
    const session = sessions.open(data.id);
    const all = await Array.fromAsync(session.stream(data.runId));
    const types = all.map(e => e.type);
    assert.equal(types[0], 'run.queued');
    assert.equal(types.at(-1), 'run.completed');
    assert.ok(types.includes('workspace.saved') && types.includes('usage.updated'));
    assert.ok(types.indexOf('tool.started') > 0 && types.indexOf('tool.completed') > types.indexOf('tool.started'));
    assert.equal(types.includes('workspace.changed'), data.edited);
    assert.doesNotMatch(JSON.stringify(all), /session-fixture|local-fixture|tool_calls|private-input/);
    const cursor = all[types.indexOf('tool.completed')].id;
    const resumed = await Array.fromAsync(session.stream(data.runId, { after: cursor }));
    assert.deepEqual(resumed, all.filter(e => e.id > cursor));
    assert.deepEqual(await Array.fromAsync(session.stream(data.runId, { after: all.at(-1).id })), []);
    return true;
  }
  assert.equal(action, 'run');
  const id = randomUUID();
  const file = join(dir, id);
  const previous = data.input.snapshotId;
  let closed = false;
  const transport = async (url, init) => {
    const { pathname } = new URL(url);
    if (pathname === '/v1/sandboxes') {
      const opts = JSON.parse(init.body);
      assert.equal(opts.snapshot_id, previous);
      if (previous) writeFileSync(file, readFileSync(join(dir, previous)));
      return Response.json({ id });
    }
    assert.ok(pathname.startsWith('/v1/sandboxes/' + id));
    if (init.method === 'DELETE') {
      closed = true;
      return new Response(null, { status: 204 });
    }
    if (pathname.endsWith('/files')) {
      if (init.method === 'GET') return new Response(readFileSync(file));
      writeFileSync(file, init.body);
      return new Response(null, { status: 204 });
    }
    if (pathname.endsWith('/workspace:persist')) {
      const snapshot_id = randomUUID();
      writeFileSync(join(dir, snapshot_id), readFileSync(file));
      return Response.json({ snapshot_id });
    }
    return Response.json({ id, token: 'session-fixture', snapshot_id: previous, state: 'ready' });
  };
  const model = customModel(({ messages }) => {
    const done = messages.at(-1).role === 'tool';
    if (previous) {
      assert.deepEqual(messages.slice(0, 2).map(m => m.content), ['change the sum', 'changed']);
      if (done) assert.equal(JSON.parse(messages.at(-1).content).content, 'a+b');
    }
    return { text: previous ? 'verified a+b' : 'changed', stopReason: done ? 'end_turn' : 'tool_use',
      usage: { inputTokens: 7, outputTokens: 3 },
      toolCalls: done ? [] : [{ id: 'step', name: previous ? 'read_file' : 'write_file',
        input: previous ? { path: 'sum.js' } : { path: 'sum.js', content: 'a+b' } }] };
  });
  const flow = defineSessionAgent('repair', { ...conn, workspace: { apiKey: 'local-fixture', fetch: transport },
    agent: ws => ({ name: 'repair', model, tools: [ws.readFile(), ws.writeFile()] }),
  });
  const result = await runWorkflowLocally(flow, data.input, { runId: data.runId });
  assert.equal(result.status, 'succeeded', result.error);
  assert.ok(closed);
  assert.equal(result.output.used.tokens, 20);
  return { output: result.output, journal: result.journal };
}

console.log(JSON.stringify(await run()));
