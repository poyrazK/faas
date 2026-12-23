import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';
import test from 'node:test';
import {
  agentSessions, AgentSessionError, customModel, defineSessionAgent, runWorkflowLocally,
  type SessionEvent, type SessionInput,
} from '../src/workflows.js';

const runId = randomUUID();
const id = randomUUID();
const base = 'https://fixture.invalid/v1/apps/shop/workflows/repair/agent-sessions/' + id + '/runs/' + runId;
const connection = { app: 'shop', agent: 'repair', apiURL: 'https://fixture.invalid', apiKey: 'test-private' };
const approvalId = runId + ':agent.repair.approval.1.0';

function data(seq: number, type: string, payload: unknown = {}, run = runId) {
  return 'id: ' + seq + '\r\nevent: ' + type + '\r\ndata: ' + JSON.stringify({ id: seq, type, runId: run, data: payload }) + '\r\n\r\n';
}

function stream(text: string) {
  return new Response(new ReadableStream<Uint8Array>({
    start(controller) {
      // Force the client to split UTF-8 code points, CRLF and frame boundaries.
      for (const byte of new TextEncoder().encode(text)) controller.enqueue(new Uint8Array([byte]));
      controller.close();
    },
  }), { headers: { 'Content-Type': 'text/event-stream; charset=utf-8' } });
}

async function collect(source: AsyncIterable<SessionEvent>) {
  const events: SessionEvent[] = [];
  for await (const e of source) events.push(e);
  return events;
}

test('resume after a torn record skips duplicates and preserves Unicode and the last complete cursor', async () => {
  const cursors: (string | null)[] = [];
  const client = agentSessions({ ...connection, fetch: async (url, init) => {
    assert.equal(String(url), base + '/events');
    const headers = new Headers(init?.headers);
    assert.equal(headers.get('Authorization'), 'Bearer test-private');
    assert.equal(headers.get('Accept'), 'text/event-stream');
    cursors.push(headers.get('Last-Event-ID'));
    if (cursors.length === 1) return stream(': heartbeat\r\n\r\n' + data(101, 'tool.started') + 'id: 115\r\ndata: {"');
    return stream(data(101, 'tool.started') + data(115, 'message.completed', { text: 'İstanbul ✓' }) +
      data(140, 'run.completed', { status: 'succeeded' }));
  } }).open(id);
  const all = await collect(client.stream(runId, { after: 42 }));
  assert.deepEqual(all.map(e => e.id), [101, 115, 140]);
  assert.deepEqual(cursors, ['42', '101']);
  assert.deepEqual(all[1]!.data, { text: 'İstanbul ✓' });
});

test('wrong-run records, invalid cursors and refused streams fail closed', async () => {
  let calls = 0;
  const session = agentSessions({ ...connection, fetch: async () => {
    calls++;
    if (calls === 1) return stream(data(1, 'run.started', {}, randomUUID()));
    return new Response('secret-error-body', { status: 403 });
  } }).open(id);
  await assert.rejects(collect(session.stream(runId, { after: -1 })), /cursor/);
  await assert.rejects(collect(session.stream(runId, { signal: AbortSignal.abort() })), { name: 'AbortError' });
  await assert.rejects(collect(session.stream(runId)), /Invalid session event/);
  await assert.rejects(collect(session.stream(runId)), (e: unknown) =>
    e instanceof AgentSessionError && e.status === 403 && !e.message.includes('secret'));
  assert.equal(calls, 2);
});

test('heartbeats keep a long review alive and a silent connection releases the reader', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  let source!: ReadableStreamDefaultController<Uint8Array>;
  let signal!: AbortSignal;
  let released = false;
  const client = agentSessions({ ...connection, fetch: async (_url, init) => {
    signal = init!.signal!;
    return new Response(new ReadableStream<Uint8Array>({
      start(controller) { source = controller; },
      cancel() { released = true; },
    }), { headers: { 'Content-Type': 'text/event-stream' } });
  } }).open(id);
  const events = client.stream(runId, { maxReconnects: 0 })[Symbol.asyncIterator]();
  const first = events.next();
  const flush = () => new Promise<void>(resolve => setImmediate(resolve));
  await flush();
  for (let n = 0; n < 9; n++) {
    t.mock.timers.tick(15_000);
    source.enqueue(new TextEncoder().encode(': heartbeat\n\n'));
    await flush();
  }
  assert.equal(signal.aborted, false);
  source.enqueue(new TextEncoder().encode(data(1, 'run.queued')));
  assert.equal((await first).value.id, 1);
  const next = events.next();
  await flush();
  t.mock.timers.tick(60_000);
  await assert.rejects(next, /interrupted after event 1/);
  assert.ok(released);
});

test('closing a stream releases the reader and never cancels a run', async () => {
  let released = false;
  const client = agentSessions({ ...connection, fetch: async (_url, init) => {
    assert.equal(init?.method, 'GET');
    return new Response(new ReadableStream<Uint8Array>({
      start: c => c.enqueue(new TextEncoder().encode(data(1, 'run.queued'))),
      cancel: () => { released = true; },
    }), { headers: { 'Content-Type': 'text/event-stream' } });
  } }).open(id);
  for await (const e of client.stream(runId)) { assert.equal(e.type, 'run.queued'); break; }
  assert.ok(released);
});

test('review, approval, rejection, cancel, retry and patch use the selected session run', async () => {
  const calls: string[] = [];
  const bodies: unknown[] = [];
  const client = agentSessions({ ...connection, fetch: async (url, init) => {
    assert.ok(String(url).startsWith(base + '/'));
    calls.push(init?.method + ' ' + String(url).slice(base.length));
    if (init?.body) bodies.push(JSON.parse(String(init.body)));
    if (String(url).endsWith('/retry')) assert.equal(new Headers(init?.headers).get('Idempotency-Key'), 'try-again');
    return Response.json({});
  } }).open(id);
  assert.throws(() => client.approve(runId + ':an.arbitrary.event'), /Invalid session approval/);
  await client.approval(approvalId);
  await client.approve(approvalId);
  await client.reject(approvalId, 'use a smaller edit');
  await client.cancel(runId);
  await client.retry(runId, { idempotencyKey: 'try-again' });
  await client.patch(runId);
  assert.deepEqual(calls, ['GET /approvals/agent.repair.approval.1.0', 'POST /approvals/agent.repair.approval.1.0',
    'POST /approvals/agent.repair.approval.1.0', 'POST /cancel', 'POST /retry', 'GET /patch']);
  assert.deepEqual(bodies, [{ approved: true }, { approved: false, reason: 'use a smaller edit' }, {}, {}]);
});

test('dispatch waits for approval, parallel calls share markers and no raw tool output enters progress', async () => {
  for (const approved of [false, true]) {
    const ran: string[] = [];
    const flow = defineSessionAgent('repair', { ...connection, fetch: async () => Response.json({
      id, state: 'running', turns: [{ runId, message: 'check' }],
    }), agent: { name: 'repair', tools: ['a', 'b', 'c'].map(name => ({
      name, description: name, inputSchema: {}, requiresApproval: name === 'c',
      run() { ran.push(name); return 'private-output'; },
    })), model: customModel(req => ({
      stopReason: req.messages.length === 1 ? 'tool_use' : 'end_turn', text: 'done',
      toolCalls: req.messages.length === 1 ? ['a', 'b', 'c'].map(name => ({ name, id: name, input: {} })) : [],
    })) } });
    const input: SessionInput = { sessionId: id, message: 'check', history: [], remaining: {} };
    const result = await runWorkflowLocally(flow, input, { runId, events: { 'agent.repair.approval.1.2': [{ approved }] } });
    assert.equal(result.status, 'succeeded', result.error);
    assert.deepEqual(ran, approved ? ['a', 'b', 'c'] : ['a', 'b']);
    const markers = result.journal.filter(s => /\.(dispatch|decision|result)\./.test(s.name));
    assert.equal(markers.length, approved ? 5 : 3);
    assert.doesNotMatch(JSON.stringify(markers), /private-output/);
    assert.deepEqual(markers[2]?.output, [{ index: 2, tool: 'c', approved }]);
  }
});
