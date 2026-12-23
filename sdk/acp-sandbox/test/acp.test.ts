// adr: 20261027090013 §12 — an ACP client drives an agent process in a
// session: the handshake, updates and permission requests, no access to the
// client's machine, and a clear failure when the agent dies or output is lost.

import assert from 'node:assert/strict';
import { once } from 'node:events';
import { fileURLToPath } from 'node:url';
import { test } from 'node:test';
import { client, methods, PROTOCOL_VERSION } from '@agentclientprotocol/sdk';
import { InvalidArgumentError } from '@gregale/sandbox-e2b';
import { ACPAgent, type ACPAgentOpts } from '../src/index.js';
import { FakeGregale } from './fake.js';

const AGENT = `"${process.execPath}" "${fileURLToPath(new URL('./agent.js', import.meta.url))}"`;

async function connect(fake: FakeGregale, opts: ACPAgentOpts = {}) {
  const said: string[] = [];
  const asked: string[] = [];
  const app = client()
    .onNotification(methods.client.session.update, ({ params }) => {
      const u = params.update as { sessionUpdate: string; content?: { text?: string } };
      if (u.sessionUpdate === 'agent_message_chunk') said.push(u.content?.text ?? '');
    })
    .onRequest(methods.client.session.requestPermission, ({ params }) => {
      asked.push(params.toolCall.title ?? '');
      return { outcome: { outcome: 'selected' as const, optionId: params.options[0]!.optionId } };
    });
  const agent = new ACPAgent(await fake.sandbox(), AGENT, app, opts);
  await agent.start();
  const { agent: remote } = agent.connection;
  await remote.request(methods.agent.initialize, {
    protocolVersion: PROTOCOL_VERSION,
    clientCapabilities: { fs: { readTextFile: true, writeTextFile: true }, terminal: true },
  });
  const { sessionId } = await remote.request(methods.agent.session.new, { cwd: '/workspace', mcpServers: [] });
  const prompt = (text: string) => remote.request(methods.agent.session.prompt, { sessionId, prompt: [{ type: 'text', text }] });
  return { agent, said, asked, prompt };
}

test('a client prompts an agent, answers its permission requests and stops it', async () => {
  const fake = new FakeGregale();
  const { agent, said, asked, prompt } = await connect(fake, { envs: { MODEL: 'm1' }, cwd: '/workspace', user: 'root' });
  assert.equal((await prompt('hello')).stopReason, 'end_turn');
  await prompt('permission');
  assert.deepEqual(said, ['echo 5 hello', '{"outcome":"selected","optionId":"yes"}']);
  assert.deepEqual(asked, ['rm']);
  const exec = fake.execs[0]!;
  assert.equal(exec.background, true);
  assert.equal(exec.timeout_ms, 300_000, 'the 60 s default would cut the agent off');
  assert.equal(exec.workdir, '/workspace');
  assert.equal(exec.run_as, 'root');
  assert.equal(exec.env?.MODEL, 'm1');
  assert.deepEqual(await agent.stop(), { exitCode: 0 });
  await agent.connection.closed;
});

test("the agent cannot reach the client's files or terminal", async () => {
  const { agent, said, prompt } = await connect(new FakeGregale());
  await prompt('capabilities');
  assert.deepEqual(JSON.parse(said[0]!), { fs: { readTextFile: false, writeTextFile: false }, terminal: false });
  await prompt('read my disk');
  assert.equal(said[1], 'refused -32601');
  await agent.stop();
});

test('messages survive reads that cut lines and characters, and long ones are written in pieces', async () => {
  const fake = new FakeGregale();
  fake.readMax = 29;
  const { agent, said, prompt } = await connect(fake);
  await prompt('çok güzel 🎉');
  assert.equal(said[0], 'echo 12 çok güzel 🎉');
  fake.readMax = Infinity;
  const long = '€'.repeat(700_000);
  await prompt(long);
  assert.equal(said[1], `echo 700000 ${'€'.repeat(40)}`);
  assert.ok(Math.max(...fake.writes) <= 1 << 20, `largest write ${Math.max(...fake.writes)}`);
  await agent.stop();
});

test('an agent that dies fails the prompt with its code and stderr', async () => {
  const logs: string[] = [];
  const { agent, prompt } = await connect(new FakeGregale(), { onStderr: (d) => void logs.push(d) });
  await assert.rejects(prompt('crash'));
  const result = await agent.wait();
  assert.equal(result.exitCode, 3);
  assert.match(result.error!, /exited with code 3: no API key set/);
  assert.deepEqual(logs, ['no API key set\n']);
});

test('lost output, an oversized message and a stalled input each end the agent', async () => {
  for (const [name, opts, breakIt, want] of [
    ['lost output', {}, (f: FakeGregale) => (f.lose = 'stdout'), /messages were lost/],
    ['oversized', { maxMessageBytes: 150 }, () => undefined, /over maxMessageBytes \(150\)/],
    ['stalled input', {}, (f: FakeGregale) => (f.failInput = true), /could not write to the agent/],
  ] as const) {
    const fake = new FakeGregale();
    const { agent, prompt } = await connect(fake, opts);
    breakIt(fake);
    await assert.rejects(prompt('x'.repeat(40)), Error, name);
    assert.match((await agent.wait()).error ?? '', want, name);
  }
});

test('a dropped poll, lost logs and a failing onStderr do not end the agent; output lost for good kills it', async (t) => {
  const reported = t.mock.method(console, 'error', () => undefined);
  const fake = new FakeGregale();
  const { agent, said, prompt } = await connect(fake, { onStderr: () => { throw new Error('closed file'); } });
  fake.failPolls.count = 1;
  fake.lose = 'stderr';
  await prompt('log');
  await prompt('hi');
  assert.deepEqual(said, ['echo 3 log', 'echo 2 hi']);
  assert.equal(reported.mock.callCount(), 1);
  fake.failPolls = { count: 1, status: 409 };
  await assert.rejects(prompt('hang'));
  assert.match((await agent.wait()).error!, /lost the agent: .*poll failed/);
  const { child } = fake.commands.get('c1')!;
  if (child.exitCode === null && child.signalCode === null) await once(child, 'exit');
  assert.equal(child.signalCode, 'SIGKILL');
});

test('an agent stopped at its timeout says so even with exit code 0', async () => {
  const fake = new FakeGregale();
  const { agent } = await connect(fake, { timeoutMs: 12_000 });
  fake.timedOut = true;
  assert.deepEqual(await agent.stop(), { exitCode: 0, error: 'the agent was stopped at its timeoutMs of 12000' });
});

test('stop kills an agent that ignores the end of its input; closing the connection stops it too', async () => {
  const { agent } = await connect(new FakeGregale(), { envs: { IGNORE_EOF: '1' } });
  const result = await agent.stop({ timeoutMs: 300 });
  assert.equal(result.exitCode, 137);
  const second = await connect(new FakeGregale());
  second.agent.connection.close();
  assert.equal((await second.agent.wait()).exitCode, 0);
});

test('text that is not a message goes to onStderr', async () => {
  const logs: string[] = [];
  const { agent, prompt, said } = await connect(new FakeGregale(), { envs: { NOISE: '1' }, onStderr: (d) => void logs.push(d) });
  await prompt('hi');
  assert.deepEqual([logs, said], [['welcome to the shell\n'], ['echo 2 hi']]);
  await agent.kill();
});

test('misuse is refused before a process starts', async () => {
  const fake = new FakeGregale();
  const sandbox = await fake.sandbox();
  await assert.rejects(new ACPAgent(sandbox, AGENT, client(), { maxMessageBytes: 0 }).start(), InvalidArgumentError);
  await assert.rejects(new ACPAgent(sandbox, AGENT, client(), { timeoutMs: 1.5 }).start(), InvalidArgumentError);
  assert.throws(() => new ACPAgent(sandbox, AGENT, client()).connection, /call start\(\) first/);
  assert.equal(fake.execs.length, 0);
});
