// adr: 20261224200000 §1 — Sandbox.getOrCreate returns the open session of a
// name, resuming a paused one, and never closes a session it did not start.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { Sandbox } from '../src/index.js';

const ID = '0b0e6a1c-2f6a-4c8e-9d43-000000000001';

class FakeNamed {
  created?: Record<string, unknown>;
  patched?: Record<string, unknown>;
  calls: string[] = [];
  constructor(private state: string, private reused: boolean, private next = 'ready') {}

  fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const method = init.method ?? 'GET';
    this.calls.push(`${method} ${url.pathname}`);
    const answer = (status: number) => new Response(JSON.stringify(this.view()), { status, headers: { 'Content-Type': 'application/json' } });
    if (method === 'POST' && url.pathname === '/v1/sandboxes') {
      this.created = JSON.parse(String(init.body));
      return answer(this.reused ? 200 : 201);
    }
    if (method === 'PATCH') this.patched = JSON.parse(String(init.body));
    if (method === 'POST' && url.pathname.endsWith('/resume')) this.state = 'resuming';
    else if (method === 'GET' && this.state !== 'paused') this.state = this.next;
    if (method === 'GET' && url.pathname.endsWith('/ports')) {
      return Response.json({ items: [{ port: 3000, url: 'https://p3000.preview.test/', visibility: 'private' }] });
    }
    return answer(200);
  };

  view() {
    return {
      id: ID, name: 'triage', reused: this.reused || undefined, state: this.state, kind: 'persistent', preset: 'codex', ram_mb: 1024,
      network: { mode: 'registries' }, idle_timeout_s: 300, expires_at: '2026-12-25T04:00:00Z', created_at: '2026-12-25T00:00:00Z', labels: {},
      ...(this.state === 'ready' ? { token: 'sbx', token_expires_at: new Date(Date.now() + 900_000).toISOString() } : {}),
      ...(this.state === 'failed' ? { outcome_code: 'boot_failed' } : {}),
    };
  }
}

const opts = (fake: FakeNamed) => ({ apiKey: 'key-1', apiBase: 'https://api.gregale.test', fetch: fake.fetch as typeof fetch });

test('getOrCreate sends the name and resumes a paused session it finds', async () => {
  const fake = new FakeNamed('paused', true);
  const sandbox = await Sandbox.getOrCreate('triage', 'base', opts(fake));
  assert.equal(sandbox.sandboxId, ID);
  assert.deepEqual(fake.created, { preset: 'codex', name: 'triage', get_or_create: true });
  assert.ok(fake.calls.includes(`POST /v1/sandboxes/${ID}/resume`));
  assert.equal((await sandbox.getInfo()).name, 'triage');
  // The ports the session already exposes are known.
  assert.equal(sandbox.getHost(3000), 'p3000.preview.test');
  await sandbox.setLifetime(90_000);
  assert.deepEqual(fake.patched, { lifetime_s: 90 });
});

test('getOrCreate closes only a session it started', async () => {
  for (const reused of [true, false]) {
    const fake = new FakeNamed('starting', reused, 'failed');
    await assert.rejects(Sandbox.getOrCreate('triage', opts(fake)));
    assert.equal(fake.calls.includes(`DELETE /v1/sandboxes/${ID}`), !reused);
  }
  await assert.rejects(Sandbox.getOrCreate('', opts(new FakeNamed('ready', true))), /needs a name/);
});
