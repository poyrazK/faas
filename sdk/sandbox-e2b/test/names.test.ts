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
  labels: Record<string, string> = {};
  /** /workspace/.gregale-workspace, when there is one. */
  mark?: string;
  refusePorts = false;
  onRead?: (reads: number) => void;
  private reads = 0;
  constructor(private state: string, private reused: boolean, private next = 'ready') {}

  fetch = async (input: string | URL | Request, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(String(input));
    const method = init.method ?? 'GET';
    this.calls.push(`${method} ${url.pathname}`);
    const answer = (status: number) => new Response(JSON.stringify(this.view()), { status, headers: { 'Content-Type': 'application/json' } });
    if (method === 'GET' && url.pathname === '/v1/sandbox-checkpoints/warm') return Response.json({ id: 'k', name: 'warm', state: 'ready', labels: { team: 'a' } });
    if (url.pathname === `/v1/sandboxes/${ID}/files`) {
      assert.equal(url.searchParams.get('path'), '.gregale-workspace');
      if (method === 'PUT') {
        this.mark = Buffer.from(await new Response(init.body).arrayBuffer()).toString();
        return Response.json({ path: '.gregale-workspace', size: this.mark.length });
      }
      this.onRead?.(++this.reads);
      return this.mark === undefined ? Response.json({ code: 'sandbox_entry_not_found', status: 404 }, { status: 404 }) : new Response(this.mark);
    }
    if (method === 'POST' && url.pathname.endsWith('/ports')) {
      return this.refusePorts
        ? Response.json({ code: 'sandbox_port_limit', status: 409 }, { status: 409 })
        : Response.json({ port: 3000, url: 'https://p3000.preview.test/', visibility: 'private' }, { status: 201 });
    }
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
      network: { mode: 'registries' }, idle_timeout_s: 300, expires_at: '2026-12-25T04:00:00Z', created_at: '2026-12-25T00:00:00Z', labels: this.labels,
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

// adr: 20261224200000 amendment 2 — another caller may hold a session as soon
// as there is nothing left to set up in it.
test('getOrCreate closes only a session it started and was still setting up', async () => {
  for (const [reused, ports, closed] of [[true, [3000], false], [false, [], false], [false, [3000], true]] as const) {
    const fake = new FakeNamed('starting', reused, 'failed');
    await assert.rejects(Sandbox.getOrCreate('triage', { ...opts(fake), ports: [...ports] }));
    assert.equal(fake.calls.includes(`DELETE /v1/sandboxes/${ID}`), closed);
  }
  const refused = new FakeNamed('starting', false);
  refused.refusePorts = true;
  await assert.rejects(Sandbox.getOrCreate('triage', { ...opts(refused), ports: [3000] }));
  assert.ok(refused.calls.includes(`DELETE /v1/sandboxes/${ID}`));
  assert.equal(refused.mark, undefined);
  await assert.rejects(Sandbox.getOrCreate('', opts(new FakeNamed('ready', true))), /needs a name/);
});

test('getOrCreate marks a session it has set up, and waits for one another call is setting up', async () => {
  const made = new FakeNamed('starting', false);
  await Sandbox.getOrCreate('triage', { ...opts(made), ports: [3000], checkpoint: 'warm' });
  const labels = made.created?.labels as Record<string, string>;
  assert.equal(labels.team, 'a', "the checkpoint's labels are kept");
  assert.ok(made.mark && made.mark === labels['gregale-workspace']);

  const busy = new FakeNamed('ready', true);
  busy.labels = { 'gregale-workspace': 'aa' };
  busy.mark = 'old'; // A checkpoint's or snapshot's own.
  let seen = 0;
  busy.onRead = (reads) => {
    seen = reads;
    if (reads === 3) busy.mark = 'aa';
  };
  await Sandbox.getOrCreate('triage', opts(busy));
  assert.equal(seen, 3);

  const stuck = new FakeNamed('ready', true);
  stuck.labels = { 'gregale-workspace': 'aa' };
  await assert.rejects(Sandbox.getOrCreate('triage', { ...opts(stuck), readyTimeoutMs: 300 }), /still being set up/);
  assert.ok(!stuck.calls.includes(`DELETE /v1/sandboxes/${ID}`));
});
