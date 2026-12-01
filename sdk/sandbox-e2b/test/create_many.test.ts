// adr: 20261027090013 item 16 — Sandbox.createMany starts count sessions in
// one batch request and waits for them all; a refused batch starts none, and
// a session that fails to start closes the whole batch.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { Sandbox } from '../src/index.js';

const API = 'https://api.gregale.test';

class FakeBatch {
  batch?: Record<string, unknown>;
  state = new Map<string, string>();
  deleted: string[] = [];
  refuse = false;
  failId = '';

  fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const method = init.method ?? 'GET';
    const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
    if (method === 'POST' && url.pathname === '/v1/sandboxes:batch_create') {
      if (this.refuse) {
        return json(429, { code: 'agent_limit', status: 429, title: 'Agent limit reached', detail: 'The pro plan allows AgentRunQueuedPerAccount of 100' });
      }
      this.batch = JSON.parse(String(init.body));
      const n = Number(this.batch?.count);
      const views = Array.from({ length: n }, (_, i) => {
        const id = `0b0e6a1c-2f6a-4c8e-9d43-${String(i + 1).padStart(12, '0')}`;
        this.state.set(id, 'queued');
        return this.view(id);
      });
      return json(201, { sandboxes: views });
    }
    const m = /^\/v1\/sandboxes\/([0-9a-f-]{36})$/.exec(url.pathname);
    if (m && this.state.has(m[1]!)) {
      const id = m[1]!;
      if (method === 'DELETE') {
        this.deleted.push(id);
        this.state.set(id, 'closed');
        return json(200, this.view(id));
      }
      if (this.state.get(id) === 'queued') this.state.set(id, id === this.failId ? 'failed' : 'ready');
      return json(200, this.view(id));
    }
    return new Response('404 page not found', { status: 404 });
  };

  view(id: string) {
    const state = this.state.get(id);
    return {
      id,
      state,
      kind: 'ephemeral',
      preset: 'codex',
      ram_mb: 1024,
      network: { mode: 'registries' },
      idle_timeout_s: 300,
      expires_at: '2026-11-05T04:00:00Z',
      created_at: '2026-11-05T00:00:00Z',
      labels: {},
      ...(state === 'ready' ? { token: `sbx-${id}`, token_expires_at: new Date(Date.now() + 900_000).toISOString() } : {}),
      ...(state === 'failed' ? { outcome_code: 'boot_failed' } : {}),
    };
  }
}

test('createMany sends one batch and waits for every session', async () => {
  const fake = new FakeBatch();
  const opts = { apiKey: 'key-1', apiBase: API, fetch: fake.fetch as typeof fetch };
  const sandboxes = await Sandbox.createMany(3, 'base', { ...opts, metadata: { eval: 'run-7' } });
  assert.equal(sandboxes.length, 3);
  assert.equal(new Set(sandboxes.map((s) => s.sandboxId)).size, 3);
  assert.deepEqual(fake.batch, { preset: 'codex', labels: { eval: 'run-7' }, count: 3 });
  assert.deepEqual(fake.deleted, []);
});

test('a refused batch starts nothing; a failed start closes the batch', async () => {
  const fake = new FakeBatch();
  const opts = { apiKey: 'key-1', apiBase: API, fetch: fake.fetch as typeof fetch };
  await assert.rejects(Sandbox.createMany(0, opts), /count must be/);
  fake.refuse = true;
  await assert.rejects(Sandbox.createMany(5, opts), /AgentRunQueuedPerAccount|limit/i);
  assert.equal(fake.state.size, 0);
  fake.refuse = false;
  fake.failId = '0b0e6a1c-2f6a-4c8e-9d43-000000000002';
  await assert.rejects(Sandbox.createMany(3, opts));
  assert.equal(fake.deleted.length, 3);
});
