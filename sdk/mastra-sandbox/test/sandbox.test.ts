// adr: 20261027090013 §12 — a Gregale session is a Mastra workspace sandbox:
// start creates a session or reconnects to one, a command's arguments, cwd,
// env overlay and timeout reach POST …/exec, a failing or timed-out command is
// a result rather than an exception, files go through the file API, a port's
// preview URL carries its token, an ephemeral session is not paused, and
// Mastra's own execute-command tool runs through the provider.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { WORKSPACE_TOOLS, Workspace, createWorkspaceTools } from '@mastra/core/workspace';
import { shellQuote } from '../src/index.js';
import { FakeGregale, ID, sandbox } from './fake.js';

test('start creates a session once, then reconnects to it', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake, { sandboxOptions: { network: 'web' } });
  assert.deepEqual(await sbx.start(), { outcome: 'created' });
  assert.equal(sbx.status, 'running');
  assert.equal(sbx.sandboxId, ID);
  assert.equal(fake.creates.length, 1);
  assert.equal(fake.creates[0]!.preset ?? fake.creates[0]!.template, 'ubuntu');
  // An ephemeral session cannot pause; stop leaves it to freeze when idle.
  await sbx._stop();
  assert.equal(sbx.status, 'stopped');
  assert.equal(fake.paused, 0);
  assert.deepEqual(await sbx.start(), { outcome: 'connected' });
  assert.equal(fake.creates.length, 1);
  await sbx._destroy();
  assert.equal(fake.deleted, 1);
  assert.equal(sbx.status, 'destroyed');
});

test('a persistent session pauses on stop and a sandboxId reattaches', async () => {
  const fake = new FakeGregale();
  fake.kind = 'persistent';
  const sbx = sandbox(fake, { sandboxId: ID });
  assert.deepEqual(await sbx.start(), { outcome: 'connected' });
  assert.equal(fake.creates.length, 0);
  await sbx._stop();
  assert.equal(fake.paused, 1);
});

test('a session this sandbox made that has ended is replaced; a named one fails', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  await sbx.start();
  await sbx._stop();
  fake.gone = true; // idle expiry or its lifetime ended it; the next create brings one back
  assert.deepEqual(await sbx.start(), { outcome: 'created' });
  assert.equal(fake.creates.length, 2);
  assert.equal(sbx.status, 'running');

  const gone = new FakeGregale();
  gone.gone = true;
  await assert.rejects(sandbox(gone, { sandboxId: ID }).start(), /ended/);
  assert.equal(gone.creates.length, 0);
});

test('a failed destroy can be retried', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  await sbx.start();
  fake.failDeletes = 1;
  await assert.rejects(sbx._destroy());
  await sbx._destroy();
  assert.equal(fake.deleted, 1);
});

test('output cut at the plan cap is marked truncated', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  fake.answer = { stdout: 'x', stderr: '', exit_code: 0, output_truncated: true, wall_time_s: 0.01 };
  const res = await sbx.executeCommand('yes');
  assert.equal(res.stdoutTruncated, true);
  assert.match(res.stderr, /output truncated/);
  fake.answer = { stdout: 'x', stderr: '', exit_code: 0, wall_time_s: 0.01 };
  assert.equal((await sbx.executeCommand('echo x')).stdoutTruncated, undefined);
});

test('executeCommand sends quoted args, cwd, the env overlay and the timeout', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake, { env: { A: '1', DROP: undefined }, workingDirectory: '/workspace/app' });
  sbx.setEnv((env) => ({ ...env, B: '2' }));
  fake.answer = { stdout: 'ok\n', stderr: '', exit_code: 0, wall_time_s: 0.01 };
  const res = await sbx.executeCommand('grep', ['-n', "it's here", 'a b.txt'], { timeout: 5_000, env: { C: '3' } });
  assert.equal(res.success, true);
  assert.equal(res.stdout, 'ok\n');
  assert.equal(res.command, `grep -n 'it'\\''s here' 'a b.txt'`);
  const exec = fake.execs.at(-1)!;
  assert.deepEqual(exec.cmd, ['/bin/bash', '-l', '-c', `grep -n 'it'\\''s here' 'a b.txt'`]);
  assert.equal(exec.workdir, '/workspace/app');
  assert.deepEqual(exec.env, { A: '1', B: '2', C: '3' });
  assert.equal(exec.timeout_ms, 5_000);
});

test('a failing command and a timed-out one are results, not exceptions', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  fake.answer = { stdout: '', stderr: 'nope\n', exit_code: 2, wall_time_s: 0.01 };
  const failed = await sbx.executeCommand('false');
  assert.deepEqual([failed.success, failed.exitCode, failed.stderr], [false, 2, 'nope\n']);
  fake.answer = { stdout: 'tick\n', stderr: '', exit_code: -1, timed_out: true, wall_time_s: 2 };
  const slow = await sbx.executeCommand('sleep 99', [], { timeout: 2_000 });
  assert.deepEqual([slow.success, slow.exitCode, slow.timedOut, slow.stdout], [false, 124, true, 'tick\n']);
  assert.match(slow.stderr, /timed out after 2000ms/);
});

test('writeFiles goes through the file API and sets a mode with chmod', async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  await sbx.writeFiles([
    { path: '/workspace/a.txt', content: 'alpha' },
    { path: '/workspace/bin/run.sh', content: Buffer.from('#!/bin/sh\n'), mode: 0o755 },
  ]);
  assert.equal(fake.files.get('a.txt'), 'alpha');
  assert.equal(fake.files.get('bin/run.sh'), '#!/bin/sh\n');
  assert.deepEqual(fake.execs.at(-1)!.cmd.at(-1), 'chmod 755 /workspace/bin/run.sh');
});

test('a port URL carries a private port preview token', async () => {
  const fake = new FakeGregale();
  const priv = sandbox(fake);
  assert.equal(await priv.networking.getPortUrl(3000), `https://3000-${ID}.preview.test/?gregale_preview_token=tok-3000`);
  const pub = sandbox(fake, { sandboxOptions: { portVisibility: 'public' } });
  assert.equal(await pub.networking.getPortUrl(8080), `https://8080-${ID}.preview.test/`);
});

test("Mastra's execute-command tool runs through the provider", async () => {
  const fake = new FakeGregale();
  const sbx = sandbox(fake);
  const workspace = new Workspace({ sandbox: sbx });
  await workspace.init();
  const tools = (await createWorkspaceTools(workspace)) as Record<string, { execute?: (input: unknown, ctx?: unknown) => Promise<unknown> }>;
  const tool = tools[WORKSPACE_TOOLS.SANDBOX.EXECUTE_COMMAND];
  assert.ok(tool?.execute, `tools: ${Object.keys(tools).join(', ')}`);
  fake.answer = { stdout: 'hello from gregale\n', stderr: '', exit_code: 0, wall_time_s: 0.01 };
  const out = await tool.execute({ command: 'echo hello from gregale' }, { workspace });
  assert.match(String(out), /hello from gregale/);
  assert.match(fake.execs.at(-1)!.cmd.at(-1)!, /echo hello from gregale/);
  await workspace.destroy();
  assert.equal(fake.deleted, 1);
});

test('shellQuote leaves plain words and quotes the rest', () => {
  assert.equal(shellQuote('a-b_c/d.e=f:g@h%i+j,k'), 'a-b_c/d.e=f:g@h%i+j,k');
  assert.equal(shellQuote(''), "''");
  assert.equal(shellQuote('$(x)'), "'$(x)'");
});
