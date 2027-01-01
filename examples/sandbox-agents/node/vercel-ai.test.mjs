// Runs the agent through the real AI SDK. A local server plays the model and
// refuses fields Claude Opus 5.6 refuses. The sandbox is a temporary
// directory; with GREGALE_API_KEY set it is a real Gregale session.
import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { once } from 'node:events';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, test } from 'node:test';
import { CommandExitError, Sandbox } from '@gregale/sandbox-e2b';

const source = 'console.log(5050)\n';
const steps = [
  ['write_file', { path: 'sum.mjs', content: source }],
  ['read_file', { path: 'sum.mjs' }],
  ['run_command', { command: 'node sum.mjs && exit 3' }],
];
const requests = [];

const server = createServer(async (req, res) => {
  let text = '';
  for await (const chunk of req) text += chunk;
  const body = JSON.parse(text);
  requests.push(body);
  const refused = ['temperature', 'top_p', 'top_k'].some((f) => body[f] != null) || ['enabled', 'disabled'].includes(body.thinking?.type)
    || ['any', 'tool'].includes(body.tool_choice?.type) || body.model !== 'claude-opus-5-6';
  if (refused) return res.writeHead(400, { 'content-type': 'application/json' }).end('{"type":"error","error":{"type":"invalid_request_error","message":"refused"}}');
  const done = body.messages.flatMap((m) => Array.isArray(m.content) ? m.content : []).filter((b) => b.type === 'tool_result').length;
  const step = steps[done];
  res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({
    id: 'msg_1', type: 'message', role: 'assistant', model: body.model, stop_sequence: null, usage: { input_tokens: 1, output_tokens: 1 },
    stop_reason: step ? 'tool_use' : 'end_turn',
    content: [step ? { type: 'tool_use', id: `toolu_${done}`, name: step[0], input: step[1] } : { type: 'text', text: 'The sum is 5050.' }],
  }));
});
server.listen(0, '127.0.0.1');
await once(server, 'listening');
after(() => { server.close(); server.closeAllConnections(); });
process.env.ANTHROPIC_BASE_URL = `http://127.0.0.1:${server.address().port}/v1`;
process.env.ANTHROPIC_API_KEY = 'test';

async function localSandbox() {
  const dir = await mkdtemp(join(tmpdir(), 'sandbox-agents-'));
  return {
    kill: () => rm(dir, { recursive: true }),
    files: { read: (p) => readFile(join(dir, p), 'utf8'), write: (p, text) => writeFile(join(dir, p), text) },
    commands: {
      run: (command, { cwd }) => new Promise((resolve, reject) => {
        assert.equal(cwd, '/workspace');
        execFile('/bin/sh', ['-c', command], { cwd: dir }, (err, stdout, stderr) => {
          const result = { stdout, stderr, exitCode: err?.code ?? 0 };
          if (err) reject(new CommandExitError(result)); else resolve(result);
        });
      }),
    },
  };
}

test('vercel-ai.mjs works in the sandbox and answers', { timeout: 90_000 }, async () => {
  const { ask } = await import('./vercel-ai.mjs');
  const sandbox = process.env.GREGALE_API_KEY ? await Sandbox.create('base', { network: 'registries' }) : await localSandbox();
  try {
    assert.equal(await ask('What is 1 + 2 + ... + 100?', sandbox), 'The sum is 5050.');
    assert.equal(await sandbox.files.read('sum.mjs'), source);
  } finally {
    await sandbox.kill();
  }
  assert.equal(requests.length, steps.length + 1);
  assert.deepEqual(requests[0].tools.map((t) => t.name).sort(), ['read_file', 'run_command', 'write_file']);
  assert.match(JSON.stringify(requests.at(-1).messages), /exit code 3.*5050/);
});
