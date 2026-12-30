'use strict';
// Runs the automatic issue capture hook (ADR-20261223211542) against real
// framework releases. Install them first: npm ci --prefix tests/issuecapture
const assert = require('node:assert/strict');
const { spawn, spawnSync } = require('node:child_process');
const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');
const { test } = require('node:test');

const HOOK = path.resolve(__dirname, '../../guest/init/issuecapture/node-issues.cjs');
const MODULES = process.env.ISSUE_CAPTURE_NODE_MODULES || path.join(__dirname, 'node_modules');
const NODE = process.env.ISSUE_CAPTURE_NODE || process.execPath;
const TRACE = '4bf92f3577b34da6a3ce929d0e0e4736';
const listen = (server) => `${server}.listen(0, '127.0.0.1', function () { process.stderr.write('PORT ' + this.address().port + '\\n'); });`;

function express(name) {
  return `
const express = require('${name}');
const app = express();
const EXPRESS4 = ${name === 'express4'};
app.get('/items/:id', (req, res) => { throw new TypeError('boom ' + 1); });
app.get('/next/:id', (req, res, next) => next(new Error('via next')));
app.get('/deliberate', (req, res, next) => next(Object.assign(new Error('try later'), { status: 503 })));
app.get('/client', (req, res, next) => next(Object.assign(new Error('bad input'), { status: 400 })));
app.get('/ok', (req, res) => res.send('ok'));
const users = express.Router({ mergeParams: true });
users.get('/orders/:order', () => { throw new Error('nested'); });
app.use('/users/:user', users);
app.use('/files-:name/v1', users);
app.use(/^\\/people\\/[^/]+/, users);
app.use(EXPRESS4 ? '/tree/*/v1' : '/tree/*path/v1', users);
const outer = express.Router();
outer.use('/team/:team', users);
app.use('/', outer);
app.use('/org/:org', outer);
app.use('/mw/:x', (req, res, next) => next());
app.get('/mw/:x/end', () => { throw new Error('beside a mount'); });
app.get('/recovered', (req, res, next) => next(new Error('handled')), );
app.get('/cause', () => { throw new Error('outer', { cause: new RangeError('inner') }); });
app.get('/crumbs', async (req, res, next) => {
  try {
    await fetch('http://127.0.0.1:' + process.env.UPSTREAM + '/secret-path?token=hunter2');
    await new Promise((done) => require('http').get('http://127.0.0.1:' + process.env.UPSTREAM + '/other', (r) => { r.resume(); r.on('end', done); }));
    throw new Error('after calls');
  } catch (e) { next(e); }
});
app.use((err, req, res, next) => err.message === 'handled' ? res.status(200).send('fine') : next(err));
${listen('app')}`;
}

const fastify = (name) => `
const app = require('${name}')();
app.get('/items/:id', async () => { throw new TypeError('boom 1'); });
app.get('/deliberate', async () => { throw Object.assign(new Error('try later'), { statusCode: 503 }); });
app.get('/client', async () => { throw Object.assign(new Error('bad input'), { statusCode: 400 }); });
app.get('/ok', async () => 'ok');
app.listen({ port: 0, host: '127.0.0.1' }).then(() => process.stderr.write('PORT ' + app.server.address().port + '\\n'));`;

const hono = `
import { Hono } from 'hono';
import { HTTPException } from 'hono/http-exception';
import { serve } from '@hono/node-server';
const app = new Hono();
app.use('*', async (c, next) => { await next(); });
app.get('/items/:id', () => { throw new TypeError('boom 1'); });
app.get('/deliberate', () => { throw new HTTPException(503, { message: 'try later' }); });
app.get('/client', () => { throw new HTTPException(400, { message: 'bad input' }); });
app.get('/ok', (c) => c.text('ok'));
serve({ fetch: app.fetch, port: 0, hostname: '127.0.0.1' }, (info) => process.stderr.write('PORT ' + info.port + '\\n'));`;

const honoSingle = `
import { Hono } from 'hono';
import { serve } from '@hono/node-server';
const app = new Hono();
app.get('/items/:id', () => { throw new TypeError('boom 1'); });
serve({ fetch: app.fetch, port: 0, hostname: '127.0.0.1' }, (info) => process.stderr.write('PORT ' + info.port + '\\n'));`;

function get(port, target) {
  return new Promise((resolve, reject) => {
    http.get({ host: '127.0.0.1', port, path: target, agent: false, headers: {
      'X-Faas-Request-Id': 'req-' + target, traceparent: `00-${TRACE}-00f067aa0ba902b7-01`,
    } }, (res) => {
      let body = '';
      res.on('data', (d) => { body += d; });
      res.on('end', () => resolve({ status: res.statusCode, body }));
    }).on('error', reject);
  });
}

async function withApp(t, source, options, run) {
  const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'issue-capture-')));
  const spool = path.join(dir, 'spool');
  fs.mkdirSync(spool);
  fs.symlinkSync(MODULES, path.join(dir, 'node_modules'));
  const file = path.join(dir, options.esm ? 'app.mjs' : 'app.cjs');
  fs.writeFileSync(file, source);
  const child = spawn(NODE, [file], { cwd: dir, stdio: ['ignore', 'pipe', 'pipe'], env: {
    PATH: process.env.PATH, NODE_OPTIONS: `--require=${HOOK}`, GREGALE_ISSUE_CAPTURE: '1', GREGALE_ISSUE_SPOOL: spool, ...options.env,
  } });
  let stdout = '', stderr = '';
  child.stdout.on('data', (d) => { stdout += d; });
  t.after(() => { child.kill('SIGKILL'); fs.rmSync(dir, { recursive: true, force: true }); });
  const port = await new Promise((resolve, reject) => {
    child.stderr.on('data', (d) => {
      stderr += d;
      const match = /PORT (\d+)/.exec(stderr);
      if (match) resolve(Number(match[1]));
    });
    child.on('exit', (code) => reject(new Error(`app exited ${code}: ${stderr}`)));
  });
  const events = () => fs.readdirSync(spool).filter((f) => f.endsWith('.json')).sort((a, b) => Number(a.split('-')[1]) - Number(b.split('-')[1]))
    .map((f) => JSON.parse(fs.readFileSync(path.join(spool, f), 'utf8')));
  const settle = async (want) => {
    for (let i = 0; i < 50 && events().length < want; i++) await new Promise((r) => setTimeout(r, 20));
    await new Promise((r) => setTimeout(r, 60));
    return events();
  };
  await run({ port, get: (p) => get(port, p), settle, spool, child });
  assert.equal(stdout, '', 'the hook must never write to stdout');
}

function checkCommon(event, target, route, status) {
  assert.equal(event.route, route);
  assert.equal(event.http_status, status);
  assert.equal(event.request_id, 'req-' + target);
  assert.equal(event.trace_id, TRACE);
  assert.equal(event.grouping_strategy, 'cause-chain-v1');
  assert.equal(event.frame_order, 'newest-first');
  assert.ok(event.frames.length > 0);
  assert.ok(event.frames.every((f) => !f.file.includes('node-issues.cjs')), 'hook frames must be dropped');
  assert.ok(event.frames.some((f) => f.in_app && f.file.includes('/app.')), 'an app frame is present');
}

const apps = [
  ['express 4', express('express4'), {}],
  ['express 5', express('express'), {}],
  ['express 5 from an ES module', `import { createRequire } from 'node:module'; import express from 'express';\nconst require = createRequire(import.meta.url);\n${express('express').replace("const express = require('express');", '')}`, { esm: true }],
  ['fastify 4', fastify('fastify4'), {}],
  ['fastify 5', fastify('fastify'), {}],
  ['fastify 5 from an ES module', fastify('fastify').replace("const app = require('fastify')();", "import fastify from 'fastify';\nconst app = fastify();"), { esm: true }],
  ['hono', hono, { esm: true, hono: true }],
];
const [major, minor] = spawnSync(NODE, ['-p', 'process.versions.node']).stdout.toString().split('.').map(Number);
const moduleHooks = major > 23 || (major === 23 && minor >= 5) || (major === 22 && minor >= 15);

for (const [name, source, options] of apps) {
  test(`${name}: unhandled and deliberate 5xx become events, 4xx do not`, { skip: options.hono && !moduleHooks }, (t) =>
    withApp(t, source, options, async (app) => {
      assert.equal((await app.get('/items/42?token=hunter2')).status, 500);
      assert.equal((await app.get('/deliberate')).status, 503);
      assert.equal((await app.get('/client')).status, 400);
      assert.equal((await app.get('/ok')).body, 'ok');
      assert.equal((await app.get('/missing')).status, 404);
      const events = await app.settle(2);
      assert.equal(events.length, 2, JSON.stringify(events.map((e) => e.message)));
      checkCommon(events[0], '/items/42?token=hunter2', '/items/:id', 500);
      assert.equal(events[0].exception_type, 'TypeError');
      assert.equal(events[0].message, 'boom 1');
      checkCommon(events[1], '/deliberate', '/deliberate', 503);
      delete events[0].request_id;
      assert.ok(!JSON.stringify(events[0]).includes('hunter2'));
    }));
}

test('hono with a single handler reports through the uncomposed path', { skip: !moduleHooks }, (t) =>
  withApp(t, honoSingle, { esm: true }, async (app) => {
    assert.equal((await app.get('/items/42')).status, 500);
    const [event] = await app.settle(1);
    checkCommon(event, '/items/42', '/items/:id', 500);
  }));

for (const name of ['express4', 'express']) {
  test(`${name}: nested routers report the pattern, recovery and causes`, (t) =>
    withApp(t, express(name), {}, async (app) => {
      assert.equal((await app.get('/users/42/orders/77')).status, 500);
      assert.equal((await app.get('/files-secret/v1/orders/7')).status, 500);
      assert.equal((await app.get('/recovered')).status, 200);
      assert.equal((await app.get('/next/9')).status, 500);
      assert.equal((await app.get('/cause')).status, 500);
      const events = await app.settle(4);
      assert.deepEqual(events.map((e) => e.route), ['/users/:user/orders/:order', '/files-:name/v1/orders/:order', '/next/:id', '/cause']);
      assert.equal(events[3].causes[0].exception_type, 'RangeError');
      assert.equal(events[3].causes[0].message, 'inner');
    }));
}

for (const name of ['express4', 'express']) {
  test(`${name}: mounted routers never report matched text`, (t) =>
    withApp(t, express(name), {}, async (app) => {
      for (const target of ['/people/alice/orders/1', '/tree/alice/secret/v1/orders/1', '/team/alice/orders/1', '/org/acme/team/alice/orders/1', '/mw/alice/end']) {
        assert.equal((await app.get(target)).status, 500, target);
      }
      const events = await app.settle(5);
      assert.deepEqual(events.map((e) => e.route), [
        '/^\\/people\\/[^/]+//orders/:order', name === 'express4' ? '/tree/*/v1/orders/:order' : '/tree/*path/v1/orders/:order',
        '/team/:team/orders/:order', '/org/:org/team/:team/orders/:order', '/mw/:x/end']);
      for (const event of events) assert.ok(!/alice|secret|acme/.test(event.route), event.route);
    }));
}

test('breadcrumbs carry host and status only', async (t) => {
  const upstream = http.createServer((req, res) => { res.statusCode = req.url === '/other' ? 502 : 200; res.end('x'); });
  await new Promise((r) => upstream.listen(0, '127.0.0.1', r));
  t.after(() => upstream.close());
  const port = upstream.address().port;
  await withApp(t, express('express'), { env: { UPSTREAM: String(port) } }, async (app) => {
    assert.equal((await app.get('/crumbs')).status, 500);
    const [event] = await app.settle(1);
    assert.deepEqual(event.breadcrumbs.map((b) => [b.message, b.level, b.category]),
      [[`127.0.0.1:${port} 200`, 'info', 'http'], [`127.0.0.1:${port} 502`, 'error', 'http']]);
    assert.ok(!JSON.stringify(event).includes('secret-path') && !JSON.stringify(event).includes('hunter2'));
  });
});

function runScript(source, env = {}) {
  const dir = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'issue-capture-')));
  const spool = path.join(dir, 'spool');
  fs.mkdirSync(spool);
  fs.writeFileSync(path.join(dir, 'app.cjs'), source);
  const result = spawnSync(NODE, [path.join(dir, 'app.cjs')], { cwd: dir, encoding: 'utf8', timeout: 10000,
    env: { PATH: process.env.PATH, NODE_OPTIONS: `--require=${HOOK}`, GREGALE_ISSUE_CAPTURE: '1', GREGALE_ISSUE_SPOOL: spool, ...env } });
  const events = fs.readdirSync(spool).map((f) => JSON.parse(fs.readFileSync(path.join(spool, f), 'utf8')));
  fs.rmSync(dir, { recursive: true, force: true });
  return { ...result, events };
}

test('an uncaught error is kept and the process still dies the same way', () => {
  for (const source of ["setTimeout(() => { throw new RangeError('fatal'); }, 5)", "Promise.reject(new RangeError('fatal'))"]) {
    const result = runScript(source);
    assert.equal(result.status, 1);
    assert.match(result.stderr, /RangeError: fatal/);
    assert.equal(result.events.length, 1);
    assert.equal(result.events[0].exception_type, 'RangeError');
    assert.equal(result.events[0].http_status, undefined);
  }
});

test('thrown values that are not errors keep their contents private', () => {
  assert.equal(runScript("throw { password: 'hunter2' }").events[0].message, 'Non-error object thrown');
  assert.equal(runScript("throw 'plain'").events[0].message, 'plain');
});

test('anonymous async frames keep a clean file name and Node internals stay out of the app', () => {
  const stack = 'Error: boom\\n    at async file:///app/report.mjs:9:3\\n    at async run (file:///app/run.mjs:4:1)\\n    at async node:internal/modules/esm/loader:650:26';
  const { events } = runScript(`const e = new Error('boom'); e.stack = '${stack}'; throw e;`);
  assert.deepEqual(events[0].frames, [
    { file: 'file:///app/report.mjs', function: '<anonymous>', line: 9, in_app: true },
    { file: 'file:///app/run.mjs', function: 'async run', line: 4, in_app: true },
    { file: 'node:internal/modules/esm/loader', function: '<anonymous>', line: 650, in_app: false },
  ]);
});

test('an error the SDK claims is left to the SDK', () => {
  const claim = "const e = new Error('mine'); globalThis[Symbol.for('gregale.issueCapture')].claim(e); ";
  assert.equal(runScript(claim + 'throw e;').events.length, 0);
  assert.equal(runScript(claim + "throw new Error('other');").events.length, 1);
});

test('a crash hands its event ID to the SDK, and none when nothing was stored', () => {
  const crash = "process.on('uncaughtExceptionMonitor', (e) => console.log(globalThis[Symbol.for('gregale.issueCapture')].fatalEventID(e))); throw new Error('fatal');";
  const kept = runScript(crash);
  assert.equal(kept.events.length, 1);
  assert.equal(kept.stdout.trim(), kept.events[0].event_id);
  assert.equal(runScript(crash, { GREGALE_ISSUE_SPOOL: '/nonexistent/spool' }).stdout.trim(), 'undefined');
});

test('hostile errors, a missing spool and an off switch leave the app alone', () => {
  const hostile = "const e = new Error('x'); Object.defineProperty(e, 'stack', { get() { throw new Error('gotcha'); } }); process.on('uncaughtException', () => { console.log('app handled'); }); setTimeout(() => { throw e; }, 1);";
  assert.equal(runScript(hostile).stdout, 'app handled\n');
  assert.equal(runScript("console.log('fine')", { GREGALE_ISSUE_SPOOL: '/nonexistent/spool' }).stdout, 'fine\n');
  assert.equal(runScript("throw new Error('x')", { GREGALE_ISSUE_SPOOL: '/nonexistent/spool' }).status, 1);
  assert.equal(runScript("throw new Error('x')", { GREGALE_ISSUE_CAPTURE: '0' }).events.length, 0);
});

test('one process writes a bounded burst and bounded events', () => {
  const flood = runScript("process.on('uncaughtException', () => {}); for (let i = 0; i < 200; i++) setImmediate(() => { throw new Error('n' + i); });");
  assert.equal(flood.events.length, 30);
  const big = runScript("let e = new Error('x'.repeat(1e6)); for (let i = 0; i < 12; i++) e = new Error('é'.repeat(5e4), { cause: e }); throw e;");
  assert.equal(big.events.length, 1);
  assert.ok(Buffer.byteLength(JSON.stringify(big.events[0])) <= 65536);
  assert.equal(big.events[0].causes_incomplete, true);
});
