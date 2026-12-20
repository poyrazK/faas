import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';
import test from 'node:test';
import {
  agentSessions, AgentSessionError, customModel, defineAgent, defineSessionAgent, runWorkflowLocally,
  type SessionInput, type SessionTurn, type ModelRequest,
} from '../src/workflows.js';

const sessionId = randomUUID();
const url = 'https://fixture.invalid';
const connection = { apiURL: url, app: 'shop', apiKey: 'account-secret' };
const route = '/v1/apps/shop/workflows/repair/agent-sessions';
const headers = (init?: RequestInit) => new Headers(init?.headers);

test('client can reconnect, wait for a specific turn, retry with the same key and close', async () => {
  const runId = randomUUID();
  const calls: string[] = [];
  let reads = 0;
  const sessions = agentSessions({ ...connection, agent: 'repair', fetch: async (target, init) => {
    const path = String(target).slice(url.length);
    const method = init?.method;
    assert.equal(headers(init).get('Authorization'), 'Bearer account-secret');
    assert.equal(init?.redirect, 'error');
    calls.push(method + ' ' + path);
    if (path === route) {
      assert.equal(headers(init).get('Idempotency-Key'), 'create-1');
      assert.deepEqual(JSON.parse(String(init?.body)), { budget: { maxRuns: 3 } });
      return Response.json({ id: sessionId });
    }
    if (path.endsWith('/messages')) {
      assert.equal(headers(init).get('Idempotency-Key'), 'turn-1');
      assert.equal(JSON.parse(String(init?.body)).message, 'fix it');
      return Response.json({ runId, message: 'fix it', status: 'pending' });
    }
    assert.equal(path, route + '/' + sessionId);
    if (method === 'DELETE') return Response.json({ id: sessionId, state: 'closed' });
    return Response.json({ id: sessionId, turns: [{ runId, status: ++reads === 1 ? 'running' : 'succeeded', text: 'done' }] });
  } });
  const created = await sessions.create({ budget: { maxRuns: 3 } }, { idempotencyKey: 'create-1' });
  const turn = await created.send('fix it', { idempotencyKey: 'turn-1' });
  assert.equal(turn.text, 'done');
  const reopened = sessions.open(created.id);
  assert.equal((await reopened.submit('fix it', { idempotencyKey: 'turn-1' })).runId, runId);
  assert.equal((await reopened.wait(runId)).status, 'succeeded');
  assert.equal((await reopened.close()).state, 'closed');
  assert.equal(calls.length, 7);
});

test('waiting can be aborted without cancelling work, and server errors never leak bodies', async () => {
  let requests = 0;
  const session = agentSessions({ ...connection, agent: 'repair', fetch: async () => {
    requests++;
    return new Response('private-data', { status: 409 });
  } }).open(sessionId);
  await assert.rejects(session.wait(randomUUID(), AbortSignal.abort()), { name: 'AbortError' });
  assert.equal(requests, 0);
  await assert.rejects(session.send('fix'), (e: unknown) =>
    e instanceof AgentSessionError && e.status === 409 && !e.message.includes('private-data'));
});

test('separate workflow runs restore one committed checkout and retain only conversation text', async () => {
  const snapshots = new Map<string, string>();
  const workspaces = new Map<string, { text: string; snapshot_id?: string }>();
  const writes: string[] = [];
  const queries: ModelRequest[] = [];
  const turns: SessionTurn[] = [];
  let saved: string | undefined;
  let creates = 0;
  let checkouts = 0;
  let failSave = false;
  const ref = 'c'.repeat(40);
  const fetch: typeof globalThis.fetch = async (target, init) => {
    const u = new URL(String(target));
    const method = init?.method;
    const path = u.pathname;
    const token = headers(init).get('Authorization');
    if (path === route + '/' + sessionId) {
      assert.equal(token, 'Bearer account-secret');
      return Response.json({ id: sessionId, state: 'running', turns, snapshotId: saved });
    }
    if (path === '/v1/sandboxes') {
      const body = JSON.parse(String(init?.body));
      const id = randomUUID();
      assert.equal(body.snapshot_id, saved);
      workspaces.set(id, { text: snapshots.get(body.snapshot_id) ?? 'a-b', snapshot_id: body.snapshot_id });
      creates++;
      return Response.json({ id });
    }
    const [, , , id, op] = path.split('/');
    const ws = workspaces.get(id!)!;
    assert.ok(ws);
    if (!op) {
      if (method === 'DELETE') {
        workspaces.delete(id!);
        return new Response(null, { status: 204 });
      }
      return Response.json({ state: 'ready', id, token: 'session-secret', snapshot_id: ws.snapshot_id });
    }
    if (op === 'checkout') {
      checkouts++;
      return Response.json({ sandbox_id: id, repository: 'acme/shop', commit_sha: ref, workdir: '/workspace/checkout/shop' });
    }
    assert.equal(token, 'Bearer session-secret');
    if (op === 'workspace:persist') {
      assert.equal(JSON.parse(String(init?.body)).path, saved ? '' : 'checkout/shop');
      assert.match(headers(init).get('X-Gregale-Sandbox-Archive-Attempt')!, /^[0-9a-f-]{36}$/);
      if (failSave) return new Response('session-secret', { status: 403 });
      const snapshot_id = randomUUID();
      snapshots.set(snapshot_id, ws.text);
      return Response.json({ snapshot_id });
    }
    assert.equal(op, 'files');
    assert.equal(u.searchParams.get('path'), (saved ? '/workspace' : '/workspace/checkout/shop') + '/sum.js');
    if (method === 'PUT') {
      ws.text = String(init?.body);
      writes.push(ws.text);
      return new Response(null, { status: 204 });
    }
    return new Response(ws.text);
  };
  const flow = defineSessionAgent('repair', { ...connection, fetch,
    workspace: { repository: 'acme/shop', ref },
    agent: ws => defineAgent({
      name: 'repair', tools: [ws.readFile(), ws.writeFile()],
      budget: { maxToolCalls: 6, pricing: { inputUSDPerMillionTokens: 2, outputUSDPerMillionTokens: 5 } },
      model: customModel(request => {
        queries.push(request);
        const last = request.messages.at(-1) as { role: string; content: string };
        const first = last.content === 'fix addition';
        return { text: first ? '' : 'fixed', stopReason: last.role === 'tool' ? 'end_turn' : 'tool_use',
          usage: { inputTokens: 10, outputTokens: 5 },
          toolCalls: last.role === 'tool' ? [] : [{ id: 'call', name: first ? 'write_file' : 'read_file',
            input: first ? { path: 'sum.js', content: 'a+b' } : { path: 'sum.js' } }] };
      }),
    }),
  });
  async function send(message: string) {
    const runId = randomUUID();
    const input: SessionInput = { sessionId, message, remaining: { maxRuns: 4, maxTokens: 200, maxToolCalls: 3, maxCostUSD: 1 },
      snapshotId: saved, history: turns.filter(t => t.status === 'succeeded') };
    const turn: SessionTurn = { runId, message, status: 'running' };
    turns.push(turn);
    const result = await runWorkflowLocally(flow, input, { runId });
    assert.equal(workspaces.size, 0);
    assert.doesNotMatch(JSON.stringify(result), /session-secret|account-secret/);
    if (result.output) {
      saved = result.output.snapshotId;
      turn.text = result.output.text;
      turn.status = 'succeeded';
      assert.equal(result.output.used.tokens, 30);
      assert.equal(result.output.used.toolCalls, 1);
      assert.equal(result.journal.at(-1)?.name, 'workspace.session.close');
    }
    return result;
  }
  const first = await send('fix addition');
  assert.equal(first.status, 'succeeded', first.error);
  const initial = saved;
  assert.equal(snapshots.get(saved!), 'a+b');
  const second = await send('check previous fix');
  assert.equal(second.status, 'succeeded', second.error);
  assert.notEqual(saved, initial);
  assert.equal(creates, 2);
  assert.equal(checkouts, 1);
  assert.deepEqual(writes, ['a+b']);
  assert.deepEqual(queries[2]!.messages, [
    { role: 'user', content: 'fix addition' }, { role: 'assistant', content: 'fixed' },
    { role: 'user', content: 'check previous fix' },
  ]);
  assert.match(JSON.stringify(queries[3]!.messages.at(-1)), /a\+b/);
  const committed = saved;
  failSave = true;
  assert.equal((await send('again')).status, 'failed');
  assert.equal(saved, committed);
});

test('a direct invocation cannot borrow a different active session run', async () => {
  let calls = 0;
  const flow = defineSessionAgent('repair', { ...connection, fetch: async () => Response.json({
    id: sessionId, state: 'running', turns: [{ runId: randomUUID(), message: 'test' }],
  }), agent: { name: 'repair', model: customModel(() => { calls++; return { text: '', toolCalls: [], stopReason: 'end_turn' }; }) } });
  const result = await runWorkflowLocally(flow, { sessionId, message: 'test', history: [], remaining: {} });
  assert.equal(result.status, 'failed');
  assert.equal(calls, 0);
});
