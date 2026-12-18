import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test, { type TestContext } from 'node:test';
import {
  customModel, defineAgent, defineSessionAgent, defineWorkflow, runAgent, runWorkflowLocally, withWorkspace,
  type AgentBudget, type ModelRequest, type ToolCall, type WorkspaceOptions,
} from '../src/workflows.js';

const id = '2f98fd36-648c-437a-a777-404125901315';
const ref = 'c'.repeat(40);
const base = '/v1/sandboxes';
const root = '/workspace/checkout-abcd/acme-shop-' + ref.slice(0, 7);
const call = (name: string, input: unknown = {}): ToolCall => ({ name, id: name, input });
const read = call('read_file', { path: 'sum.js' });
const write = call('write_file', { path: 'sum.js', content: 'module.exports = (a,b) => a+b;\n' });
const check = call('exec', { command: 'test' });

function fixture(t: TestContext, config: { wrongCommit?: boolean; lostCreate?: boolean; closeRetry?: boolean;
  queued?: boolean; failExec?: boolean; badSession?: boolean } = {}) {
  const dir = mkdtempSync(join(tmpdir(), 'gregale-workspace-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  writeFileSync(join(dir, 'sum.js'), 'module.exports = (a,b) => a-b;\n');
  writeFileSync(join(dir, 'check.js'), "require('node:assert/strict').equal(require('./sum')(2,1),3)");
  const requests: string[] = [];
  const keys: string[] = [];
  const commands: string[][] = [];
  const auth: string[] = [];
  let closes = 0;
  let refresh = 0;
  let created: Record<string, unknown> = {};
  const send: typeof fetch = async (url, init) => {
    const u = new URL(String(url));
    const path = u.pathname;
    const headers = new Headers(init?.headers);
    const method = init?.method ?? 'GET';
    assert.equal(init?.redirect, 'error');
    requests.push(method + ' ' + path);
    const data = path.includes('/files') || path.endsWith('/exec');
    auth.push(headers.get('Authorization') ?? '');
    assert.equal(auth.at(-1), data ? 'Bearer session-private-' + refresh : 'Bearer account-private');
    if (path === base && method === 'POST') {
      created = JSON.parse(String(init?.body));
      keys.push(headers.get('Idempotency-Key')!);
      if (keys.length === 1 && config.lostCreate) throw new Error('lost account-private');
      return Response.json({ id, state: 'queued', token: 'session-private' });
    }
    if (path === base + '/' + id && method === 'DELETE') {
      if (++closes === 1 && config.closeRetry) return new Response('private diagnostics', { status: 503 });
      return Response.json({ state: 'closed', token: 'session-private' });
    }
    if (path === base + '/' + id && method === 'GET') {
      ++refresh;
      if (config.queued && refresh === 1) return Response.json({ id, state: 'starting' });
      return Response.json({ id: config.badSession ? ref : id, state: 'ready',
        token: 'session-private-' + refresh, snapshot_id: created.snapshot_id });
    }
    if (path === base + '/' + id + '/checkout') {
      keys.push(headers.get('Idempotency-Key')!);
      assert.deepEqual(JSON.parse(String(init?.body)), { repository: 'acme/shop', ref });
      return Response.json({ sandbox_id: id, workdir: root, repository: 'acme/shop', commit_sha: config.wrongCommit ? 'd'.repeat(40) : ref });
    }
    if (path.endsWith('/files')) {
      assert.equal(u.searchParams.get('path'), root + '/sum.js');
      if (method === 'GET') return new Response(readFileSync(join(dir, 'sum.js')));
      assert.equal(method, 'PUT');
      assert.equal(init?.body, write.input && (write.input as { content: string }).content);
      writeFileSync(join(dir, 'sum.js'), String(init?.body));
      return new Response(null, { status: 204 });
    }
    if (path.endsWith('/files:list')) {
      assert.equal(u.searchParams.get('path'), root);
      return Response.json({ entries: readdirSync(dir).map(name => ({ path: root.slice('/workspace/'.length) + '/' + name })) });
    }
    if (path.endsWith('/exec')) {
      const body = JSON.parse(String(init?.body));
      assert.equal(body.workdir, root);
      assert.equal(body.timeout_ms, 15000);
      const argv: string[] = body.cmd;
      commands.push(argv);
      if (config.failExec) throw new Error('lost response with session-private');
      // Execute only fixed fixture commands. Keep the test index in the test directory.
      assert.ok(['node', 'grep', 'git'].includes(argv[0]!));
      if (argv[0] === 'node') assert.deepEqual(argv, ['node', 'check.js']);
      const args = argv.slice(1).map(arg => arg.replace('/tmp/gregale-' + id, join(dir, '.git')));
      const result = spawnSync(argv[0]!, args, { cwd: dir, encoding: 'utf8', timeout: 5000,
        env: { PATH: process.env.PATH, GIT_CONFIG_NOSYSTEM: '1', HOME: dir } });
      assert.equal(result.error, undefined);
      return Response.json({ exit_code: result.status, stdout: result.stdout, stderr: result.stderr });
    }
    throw new Error('unexpected fixture request');
  };
  const options: WorkspaceOptions = { repository: 'acme/shop', ref, apiKey: 'account-private', fetch: send,
    commands: { test: ['node', 'check.js'] } };
  async function run(batches: ToolCall[][], config: { budget?: AgentBudget; approval?: boolean; approved?: boolean;
    trackChanges?: boolean; failModel?: boolean } = {}) {
    const seen: ModelRequest[] = [];
    const flow = defineWorkflow('repair', (_, wf) => withWorkspace(wf, 'repo',
      { ...options, trackChanges: config.trackChanges }, async workspace => {
        const model = customModel(request => {
          if (config.failModel) throw new Error('model unavailable');
          const toolCalls = batches[seen.length] ?? [];
          seen.push(request);
          return { text: 'ok', stopReason: toolCalls.length ? 'tool_use' : 'end_turn', toolCalls };
        });
        const agent = defineAgent({ name: 'repair', model, budget: config.budget,
          tools: [workspace.readFile(), workspace.listFiles(), workspace.search(), workspace.exec(),
            workspace.writeFile({ requiresApproval: config.approval }), ...(config.trackChanges ? [workspace.diff()] : [])] });
        return runAgent(wf, agent, 'check the addition');
      }));
    const result = await runWorkflowLocally(flow, {}, { events: {
      'agent.repair.approval.1.0': [{ approved: config.approved === true }],
    } });
    assert.doesNotMatch(JSON.stringify([seen, result]), /account-private|session-private|private diagnostics/);
    const outputs = result.output?.messages.filter((m: any) => m.role === 'tool') as { content: string; is_error: boolean }[];
    return { ...result, outputs, requests, keys, commands, closes, created, seen };
  }
  return { run, options, requests };
}

test('a workspace reuses one checkout, edits and retests real files, and captures the resulting Git patch', async t => {
  const result = await fixture(t, { queued: true, lostCreate: true, closeRetry: true }).run([
    [call('list_files', { path: '.' }), call('search', { query: 'a-b' }), check],
    [read, write, check, call('diff')],
  ], { trackChanges: true, budget: { maxSandboxJobs: 2, maxToolCalls: 7 } });
  assert.equal(result.status, 'succeeded', result.error);
  assert.equal(result.output?.stopReason, 'end_turn');
  assert.equal(result.keys.length, 3);
  assert.match(result.keys[0]!, /^[a-f0-9]{64}$/);
  assert.equal(result.keys[0], result.keys[1]);
  assert.notEqual(result.keys[1], result.keys[2]);
  assert.equal(result.closes, 2);
  assert.equal(result.created.lifetime_s, 900);
  assert.deepEqual(result.created.network, { mode: 'none' });
  const values = result.outputs.map(m => JSON.parse(m.content));
  assert.ok(values[0].files.split('\n').includes('sum.js'));
  assert.match(values[1].stdout, /a-b/);
  assert.equal(result.outputs[2]?.is_error, true);
  assert.match(values[2].stderr, /AssertionError/);
  assert.match(values[3].content, /a-b/);
  assert.equal(values[4].bytes, Buffer.byteLength('module.exports = (a,b) => a+b;\n'));
  assert.equal(values[5].exitCode, 0);
  assert.match(values[6].stdout, /\+module.exports = .*a\+b/);
  assert.equal(result.output?.budget?.used.sandboxJobs, 2);
  assert.deepEqual(result.commands.filter(cmd => cmd[0] === 'node').length, 2);
  assert.equal(result.journal.at(-1)?.name, 'workspace.repo.close');
});

test('a tiny output limit clips the patch without corrupting the internal tree ID', async t => {
  const fixtureRun = fixture(t);
  fixtureRun.options.output = { maxBytes: 8 };
  const result = await fixtureRun.run([[write, call('diff')]], { trackChanges: true });
  assert.equal(result.status, 'succeeded', result.error);
  const patch = JSON.parse(result.outputs[1]!.content);
  assert.equal(patch.stdout, 'diff --g');
  assert.equal(patch.truncated, true);
});

test('workspace calls serialize behind approvals, including a later read in the same turn', async t => {
  for (const approved of [false, true]) {
    const result = await fixture(t).run([[write, read]], { approval: true, approved });
    assert.equal(result.status, 'succeeded', result.error);
    assert.equal(result.outputs[0]?.is_error, !approved);
    assert.match(JSON.parse(result.outputs[1]!.content).content, approved ? /a\+b/ : /a-b/);
    assert.equal(result.closes, 1);
  }
});

test('untrusted arguments and exhausted command slots cannot dispatch', async t => {
  const invalid = [call('read_file', { path: '../key' }), call('read_file', { path: '/etc/file' }),
    call('write_file', { path: 'file', content: 'x', ref: 'main' }), call('exec', { command: 'toString' }),
    call('exec', { command: 'test', argv: ['extra'] }), call('search', { query: 'a\nb' })];
  const result = await fixture(t).run([[...invalid, check]], { budget: { maxSandboxJobs: 0 } });
  assert.equal(result.output?.stopReason, 'max_sandbox_jobs');
  assert.equal(result.commands.length, 0);
  assert.ok(result.outputs.every(m => m.is_error));
  assert.ok(!result.requests.some(path => path.includes('/files')));
  assert.equal(result.closes, 1);
});

test('cleanup survives checkout mismatches, failed readiness and model failures', async t => {
  for (const config of [{ wrongCommit: true }, { badSession: true }, { failModel: true }]) {
    const result = await fixture(t, config).run([[check]], { failModel: 'failModel' in config });
    assert.equal(result.status, 'failed');
    assert.equal(result.closes, 1);
    assert.equal(result.commands.length, 0);
  }
});

test('ambiguous command errors do not trigger automatic retries or leak transport details', async t => {
  const result = await fixture(t, { failExec: true }).run([[check]]);
  assert.equal(result.status, 'succeeded', result.error);
  assert.equal(result.commands.length, 1);
  assert.ok(result.outputs[0]!.is_error);
  assert.equal(result.closes, 1);
});

test('a snapshot needs no checkout and its receipt can be used without model tools', async t => {
  const { options, requests } = fixture(t);
  const flow = defineWorkflow('snapshot', (_, wf) => withWorkspace(wf, 'repo', {
    snapshotId: id, apiKey: options.apiKey, fetch: options.fetch,
  }, async workspace => ({ folder: workspace.workdir })));
  const result = await runWorkflowLocally(flow, {});
  assert.equal(result.status, 'succeeded', result.error);
  assert.deepEqual(result.output, { folder: '/workspace' });
  assert.equal(requests.length, 3);
});

test('an approved edit, test and saved patch are replayable without repeating a tool', async t => {
  const f = fixture(t);
  const runId = 'e23ac21c-52ef-4a0c-923e-539d02356588';
  let calls = 0;
  const flow = defineSessionAgent('repair', {
    app: 'shop', apiKey: 'account-private', savePatch: true, fetch: async () => Response.json({
      id, state: 'running', turns: [{ runId, message: 'fix' }],
    }),
    workspace: { ...f.options, fetch: async (target, init) => String(target).endsWith('/workspace:persist')
      ? Response.json({ snapshot_id: id }) : f.options.fetch!(target, init) },
    agent: ws => ({ name: 'repair', tools: [ws.writeFile({ requiresApproval: true }), ws.exec()],
      model: customModel(() => ++calls === 1
        ? { text: '', stopReason: 'tool_use', toolCalls: [write, check] }
        : { text: 'fixed', stopReason: 'end_turn', toolCalls: [] }),
    }),
  });
  const result = await runWorkflowLocally(flow, { sessionId: id, message: 'fix', history: [], remaining: {} },
    { runId, events: { 'agent.repair.approval.1.0': [{ approved: true }] } });
  assert.equal(result.status, 'succeeded', result.error);
  const names = result.journal.map(op => op.name);
  assert.ok(names.indexOf('agent.repair.decision.1.0') < names.indexOf('agent.repair.dispatch.1.0'));
  assert.ok(names.indexOf('session.patch') < names.indexOf('workspace.session.persist'));
  const patch = result.journal.find(s => s.name === 'session.patch')?.output as { patch: string; truncated: boolean };
  assert.match(patch.patch, /\+module.exports = .*a\+b/);
  assert.equal(patch.truncated, false);
  assert.deepEqual(result.journal.find(s => s.name === 'agent.repair.result.1.0')?.output,
    [{ index: 0, tool: 'write_file', ok: true, path: 'sum.js' }]);
  assert.deepEqual(result.journal.find(s => s.name === 'agent.repair.result.1.1')?.output,
    [{ index: 1, tool: 'exec', ok: true, exitCode: 0 }]);
  assert.equal(f.requests.filter(path => path.startsWith('PUT ')).length, 1);
  assert.equal(calls, 2);
  // Only workspace commands are marked as sandbox work for session accounting.
  assert.equal((result.journal.find(s => s.name === 'agent.repair.tool.1.1')?.output as { sandbox?: boolean }).sandbox, true);
  assert.equal((result.journal.find(s => s.name === 'agent.repair.tool.1.0')?.output as { sandbox?: boolean }).sandbox, undefined);
  // Approval waits cannot outlive the 15-minute workspace: the loop ends with
  // time left to save the patch and persist.
  const limits = (result.journal.find(s => s.name === 'agent.repair.budget.start')?.output as
    { limits: { maxDurationMs: number } }).limits;
  assert.ok(limits.maxDurationMs > 0 && limits.maxDurationMs <= 900_000 - 120_000, String(limits.maxDurationMs));
  assert.ok(names.includes('agent.repair.budget.approval.1'));
});
