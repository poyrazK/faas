#!/usr/bin/env node
// `gregale sandbox handoff` copies a Claude Code conversation file between
// this computer and a sandbox (ADR-20261227143703). The file's format is not
// a public interface, so this checks what the handoff relies on, between two
// Claude Code versions and in both directions:
//
//   - a conversation resumes in another home and another directory,
//   - the resumed one sends the earlier turns to the model,
//   - a resume only appends to the file,
//   - a copy under another ID resumes, and leaves the first file alone,
//   - `--permission-mode default` wins over a conversation that ran with
//     permissions bypassed.
//
// Usage: claude_handoff_roundtrip.mjs PATH_TO_CLAUDE_A PATH_TO_CLAUDE_B
//
// A local server stands in for the model API: no login, no model, no cost.
import { spawn } from 'node:child_process';
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import path from 'node:path';

const binaries = process.argv.slice(2);
if (binaries.length !== 2) {
  console.error('usage: claude_handoff_roundtrip.mjs PATH_TO_CLAUDE_A PATH_TO_CLAUDE_B');
  process.exit(2);
}
const RUN_TIMEOUT_MS = 60_000;
const conversation = '5f0c1a52-3f0e-4a53-9f0b-0d5a3c1be111';
const copy = '5f0c1a52-3f0e-4a53-9f0b-0d5a3c1be222';
const code = 'plum-4471';
const root = realpathSync(mkdtempSync(path.join(tmpdir(), 'claude-handoff-')));

// Every request's messages, as text; the answer is always one short line.
let requests = [];
const server = createServer((req, res) => {
  let body = '';
  req.on('data', (d) => (body += d));
  req.on('end', () => {
    const json = (v) => { res.setHeader('content-type', 'application/json'); res.end(JSON.stringify(v)); };
    if (!req.url.startsWith('/v1/messages')) return json({});
    if (req.url.includes('count_tokens')) return json({ input_tokens: 10 });
    const ask = JSON.parse(body);
    requests.push(JSON.stringify(ask.messages));
    const message = { id: `msg_${requests.length}`, type: 'message', role: 'assistant', model: ask.model, content: [{ type: 'text', text: 'noted' }],
      stop_reason: 'end_turn', stop_sequence: null, usage: { input_tokens: 10, output_tokens: 1 } };
    if (!ask.stream) return json(message);
    res.setHeader('content-type', 'text/event-stream');
    const send = (type, data) => res.write(`event: ${type}\ndata: ${JSON.stringify({ type, ...data })}\n\n`);
    send('message_start', { message: { ...message, content: [], stop_reason: null } });
    send('content_block_start', { index: 0, content_block: { type: 'text', text: '' } });
    send('content_block_delta', { index: 0, delta: { type: 'text_delta', text: 'noted' } });
    send('content_block_stop', { index: 0 });
    send('message_delta', { delta: { stop_reason: 'end_turn', stop_sequence: null }, usage: { output_tokens: 1 } });
    send('message_stop', {});
    res.end();
  });
});
await new Promise((ok) => server.listen(0, '127.0.0.1', ok));

function claude(binary, home, dir, args) {
  mkdirSync(home, { recursive: true });
  mkdirSync(dir, { recursive: true });
  return new Promise((ok, fail) => {
    const child = spawn(binary, args, { cwd: dir, stdio: ['ignore', 'pipe', 'pipe'], timeout: RUN_TIMEOUT_MS,
      env: { PATH: process.env.PATH, HOME: home, CLAUDE_CONFIG_DIR: path.join(home, '.claude'), TERM: 'dumb', DISABLE_AUTOUPDATER: '1',
        CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1', ANTHROPIC_API_KEY: 'not-a-key', ANTHROPIC_BASE_URL: `http://127.0.0.1:${server.address().port}` } });
    let out = '';
    child.stdout.on('data', (d) => (out += d));
    child.stderr.on('data', (d) => (out += d));
    child.on('error', fail);
    child.on('close', (status, signal) => (status === 0 ? ok(out) : fail(new Error(`${binary} ${args.join(' ')}: ${signal ?? `exit ${status}`}: ${out.slice(-2000)}`))));
  });
}

// The rule of claudeProjectKey in cmd/gregale.
const file = (home, dir, id = conversation) => path.join(home, '.claude', 'projects', dir.replace(/[^A-Za-z0-9]/g, '-'), `${id}.jsonl`);
const check = (ok, what) => { if (!ok) throw new Error(what); };

async function handoff(name, from, to) {
  const here = { home: path.join(root, name, 'here'), dir: path.join(root, name, 'my_app.v2') };
  const there = { home: path.join(root, name, 'there'), dir: path.join(root, name, 'workspace') };
  // resume carries the conversation to a side and goes on with it there.
  const resume = async (binary, source, target, prompt, earlier) => {
    const sent = readFileSync(file(source.home, source.dir));
    mkdirSync(path.dirname(file(target.home, target.dir)), { recursive: true });
    copyFileSync(file(source.home, source.dir), file(target.home, target.dir));
    requests = [];
    await claude(binary, target.home, target.dir, ['-p', prompt, '--resume', conversation]);
    for (const text of earlier) check(requests.some((r) => r.includes(text)), `the resumed conversation did not send "${text}"`);
    const now = readFileSync(file(target.home, target.dir));
    check(now.length > sent.length && now.subarray(0, sent.length).equals(sent), 'a resume changed the earlier part of the file');
  };
  await claude(from, here.home, here.dir, ['-p', `remember ${code}`, '--session-id', conversation]);
  await resume(to, here, there, 'second-turn', [code]);
  await resume(from, there, here, 'third-turn', [code, 'second-turn']);

  // What `handoff pull` does when both sides went on.
  const first = readFileSync(file(here.home, here.dir));
  await claude(to, here.home, here.dir, ['-p', 'fourth-turn', '--resume', conversation, '--permission-mode', 'bypassPermissions']);
  const bypassed = readFileSync(file(here.home, here.dir));
  check(bypassed.length > first.length, 'the bypassed turn was not saved');
  copyFileSync(file(here.home, here.dir), file(here.home, here.dir, copy));
  requests = [];
  const out = await claude(from, here.home, here.dir, ['-p', 'fifth-turn', '--resume', copy, '--permission-mode', 'default', '--output-format', 'stream-json', '--verbose']);
  check(requests.some((r) => r.includes(code) && r.includes('fourth-turn')), 'a copy under another ID did not send the earlier turns');
  check(out.includes('"permissionMode":"default"'), 'a resumed copy did not start in the default permission mode');
  const copied = readFileSync(file(here.home, here.dir, copy));
  check(copied.length > bypassed.length && copied.subarray(0, bypassed.length).equals(bypassed), 'a resume changed the earlier part of the copy');
  check(readFileSync(file(here.home, here.dir)).equals(bypassed), 'resuming the copy changed the first conversation');
}

let failed = false;
try {
  const versions = [];
  for (const binary of binaries) versions.push((await claude(binary, path.join(root, 'version'), root, ['--version'])).trim());
  for (const [from, to] of [[0, 1], [1, 0]]) {
    const label = `${versions[from]} -> ${versions[to]} -> back`;
    try {
      await handoff(`from${from}`, binaries[from], binaries[to]);
      console.log(`ok    ${label}`);
    } catch (err) {
      failed = true;
      console.error(`FAIL  ${label}: ${err.message}`);
    }
  }
} finally {
  server.close();
  server.closeAllConnections();
  rmSync(root, { recursive: true, force: true });
}
process.exit(failed ? 1 : 0);
