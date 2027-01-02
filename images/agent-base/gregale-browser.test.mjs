// Tests gregale-browser's relay against a fake Chromium DevTools endpoint.
// Run with: node --test images/agent-base/gregale-browser.test.mjs
import assert from 'node:assert/strict';
import http from 'node:http';
import net from 'node:net';
import { test } from 'node:test';
import { spawn } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

process.env.GREGALE_BROWSER_PORT = '19222';
process.env.GREGALE_BROWSER_MCP_PORT = '18931';
process.env.GREGALE_BROWSER_STATE = mkdtempSync(join(tmpdir(), 'gb-state-'));
const { MCP_TOOLS, mcpAct, mcpImage, mcpInlineSnapshot, mcpMessages, mcpResult, mcpServerArgs } = await import('./gregale-browser.mjs');
const { CARD_FIELD, CROSS_FRAMES_MAX, redactPaymentSnapshot, captureServer, crossRoot, frameIndex, frameSnapshot, mcpPaymentProblem, paymentFrame, paymentFramesSetting,
  sessionPaymentFrames } = await import('./gregale-browser.mjs');
const { ACT_KEYS, PROFILE_SKIP, TABS_MAX, actArgs, copyProfile, fetchArgs, heldControl, liveMode, mayTakeControl, isLocal, liveArgs, liveInput, pageResult, reconcileTabs, refScript, relay, pointScript, refQuery,
  rewriteBody, snapshotScript, tabsView, upgradeHead, uploadPath, wsAccept, wsFrame, wsReader } = await import('./gregale-browser.mjs');

const masked = (opcode, text, fin = true) => {
  const body = Buffer.from(text);
  const mask = Buffer.from([1, 2, 3, 4]);
  const head = body.length < 126 ? Buffer.from([(fin ? 0x80 : 0) | opcode, 0x80 | body.length])
    : Buffer.from([(fin ? 0x80 : 0) | opcode, 0x80 | 126, body.length >> 8, body.length & 0xff]);
  return Buffer.concat([head, mask, Buffer.from(body.map((b, i) => b ^ mask[i & 3]))]);
};

test('the live view speaks RFC 6455 framing', () => {
  assert.equal(wsAccept('dGhlIHNhbXBsZSBub25jZQ=='), 's3pPLMBiTxaQ9kYGzzhZRbK+xOo=');
  assert.deepEqual([...wsFrame(1, 'hi')], [0x81, 2, 0x68, 0x69]);
  assert.equal(wsFrame(1, 'x'.repeat(300)).readUInt16BE(2), 300);
  assert.equal(Number(wsFrame(2, Buffer.alloc(70_000)).readBigUInt64BE(2)), 70_000);
  const got = [];
  const read = wsReader((op, p) => got.push([op, p.toString()]), 1024);
  const two = Buffer.concat([masked(1, '{"type":"take"}'), masked(1, 'y'.repeat(200))]);
  read(two.subarray(0, 5));
  read(two.subarray(5));
  assert.deepEqual(got, [[1, '{"type":"take"}'], [1, 'y'.repeat(200)]]);
  assert.throws(() => wsReader(() => {}, 1024)(Buffer.from([0x81, 2, 0x68, 0x69])), /masked/, 'an unmasked client frame');
  assert.throws(() => wsReader(() => {}, 1024)(masked(1, 'a', false)), /whole/, 'a fragment');
  assert.throws(() => wsReader(() => {}, 100)(masked(1, 'z'.repeat(200))), /too large/);
});

test('live input becomes only the CDP input it names, inside the viewport', () => {
  assert.deepEqual(liveInput({ type: 'mouse', event: 'down', x: 5000, y: -3, button: 'right', clicks: 2 }),
    [['Input.dispatchMouseEvent', { type: 'mousePressed', x: 1280, y: 0, modifiers: 0, button: 'right', clickCount: 2 }]]);
  assert.equal(liveInput({ type: 'mouse', event: 'move', x: 1, y: 1 })[0][1].button, 'none');
  assert.deepEqual(liveInput({ type: 'key', event: 'down', key: 'a', code: 'KeyA', text: 'a' })[0][1].text, 'a');
  assert.equal(liveInput({ type: 'key', event: 'down', key: 'Enter', code: 'Enter' })[0][1].text, '\r');
  assert.equal(liveInput({ type: 'key', event: 'down', key: 'Backspace', code: 'Backspace' })[0][1].type, 'rawKeyDown');
  assert.deepEqual(liveInput({ type: 'paste', text: 'secret' }), [['Input.insertText', { text: 'secret' }]]);
  for (const bad of [{ type: 'eval', expression: '1' }, { type: 'mouse', event: 'drag' }, { type: 'key', event: 'down', key: 'F12' },
    { type: 'key', event: 'press', key: 'a', text: 'a' }, { type: 'paste', text: '' }, { type: 'Runtime.evaluate' }]) {
    assert.equal(liveInput(bad), null, JSON.stringify(bad));
  }
});

// adr: 20261223230500 §4
test('a run waits for a hand-back only while its request is open', async () => {
  const { HELP_HOLD_MS, armHelp, helpHandedBack, helpStatus } = await import('./gregale-browser.mjs');
  const dir = join(mkdtempSync(join(tmpdir(), 'gb-help-')), 'state');
  helpHandedBack(dir);
  assert.deepEqual(helpStatus(dir), { pending: false, controlled: false, ended: 'expired' }, 'nothing was asked');
  armHelp(dir, 1000);
  assert.deepEqual(helpStatus(dir, 2000, true), { pending: true, controlled: true });
  assert.equal(helpStatus(dir, 1001 + HELP_HOLD_MS).ended, 'expired');
  helpHandedBack(dir);
  assert.deepEqual(helpStatus(dir, 2000), { pending: false, controlled: false, ended: 'handed_back' });
  armHelp(dir, 3000);
  assert.deepEqual(helpStatus(dir, 3000), { pending: true, controlled: false }, 'a new request forgets the last end');
});

test('control is held only by a live server, and only inside its grace', async () => {
  const { mkdtempSync, writeFileSync } = await import('node:fs');
  const { tmpdir } = await import('node:os');
  const dir = mkdtempSync(`${tmpdir()}/gb-control-`);
  assert.equal(heldControl(dir), false, 'no file');
  writeFileSync(`${dir}/control.json`, JSON.stringify({ holder: 1, since: 1, pid: process.pid }));
  assert.equal(heldControl(dir), true);
  assert.equal(heldControl(dir, Date.now(), () => false), false, 'a dead live server holds nothing');
  writeFileSync(`${dir}/control.json`, JSON.stringify({ holder: 1, since: 1, until: 1000, pid: process.pid }));
  assert.equal(heldControl(dir, 999), true, 'inside the grace');
  assert.equal(heldControl(dir, 1000), false, 'past the grace');
  assert.deepEqual(liveArgs(['--live-viewers', '2', '--live-fps', '5']), { viewers: 2, fps: 5 });
  assert.deepEqual(liveArgs([]), { viewers: 5, fps: 10 });
  assert.throws(() => liveArgs(['--live-viewers', 'x']), /integer/);
  assert.throws(() => liveArgs(['--remote-debugging-port', '1']), /unknown flag|integer/);
});

test('act reads the kinds ADR-20261128180713 adds', () => {
  assert.deepEqual(actArgs(['select', '--ref', '2', '--', 'Red', '--blue']).values, ['Red', '--blue']);
  assert.equal(actArgs(['hover', '--ref', '4']).ref, 4);
  assert.equal(actArgs(['wait', '--for', 'text', '--', 'Signed in']).value, 'Signed in');
  assert.equal(actArgs(['wait', '--for', 'ref_gone', '--ref', '3']).waitFor, 'ref_gone');
  assert.equal(actArgs(['wait', '--for', 'ms', '--ms', '1500']).ms, 1500);
  assert.equal(actArgs(['wait', '--for', 'load']).waitFor, 'load');
  assert.deepEqual(actArgs(['upload', '--ref', '5', '--', '/workspace/a.pdf', '/workspace/b c.png']).values,
    ['/workspace/a.pdf', '/workspace/b c.png']);
  assert.equal(actArgs(['tab_open', '--', 'https://example.com/']).value, 'https://example.com/');
  assert.equal(actArgs(['tab_switch', '--tab', '2']).tab, 2);
  for (const bad of [['select', '--ref', '2'], ['select', '--', 'x'], ['hover'], ['wait'], ['wait', '--for', 'script'],
    ['wait', '--for', 'text'], ['wait', '--for', 'ms', '--ms', '31000'], ['wait', '--for', 'ref_gone'],
    ['upload', '--ref', '1', '--', '/etc/passwd'], ['upload', '--ref', '1', '--', '/workspace/../etc/passwd'], ['upload', '--ref', '1'],
    ['tab_open', '--', 'javascript:alert(1)'], ['tab_switch'], ['tab_close', '--tab', '0']]) {
    assert.throws(() => actArgs(bad), /gregale-browser act/, bad.join(' '));
  }
});

test('act reads the form and page actions ADR-20261211201414 adds', () => {
  const b64 = (v) => Buffer.from(v).toString('base64');
  assert.equal(actArgs(['click', '--selector-b64', b64('#buy -- now')]).selector, '#buy -- now');
  const dbl = actArgs(['click', '--ref', '2', '--button', 'right', '--clicks', '2']);
  assert.equal(dbl.button, 'right');
  assert.equal(dbl.clicks, 2);
  const drag = actArgs(['drag', '--selector-b64', b64('.card'), '--to-selector-b64', b64('#done')]);
  assert.deepEqual([drag.selector, drag.toSelector], ['.card', '#done']);
  assert.equal(actArgs(['drag', '--ref', '1', '--to-ref', '4']).toRef, 4);
  assert.equal(actArgs(['check', '--ref', '3', '--checked', 'false']).checked, false);
  assert.equal(actArgs(['check', '--selector-b64', b64('#terms'), '--checked', 'true']).checked, true);
  assert.equal(actArgs(['type', '--selector-b64', b64('input[name=q]'), '--', 'shoes']).value, 'shoes');
  assert.equal(actArgs(['wait', '--for', 'selector', '--selector-b64', b64('.results li')]).selector, '.results li');
  assert.equal(actArgs(['wait', '--for', 'network_idle']).waitFor, 'network_idle');
  for (const bad of [
    ['click', '--ref', '2', '--selector-b64', b64('#buy')],
    ['click', '--ref', '2', '--clicks', '4'],
    ['click', '--ref', '2', '--button', 'back'],
    ['hover', '--ref', '2', '--button', 'right'],
    ['drag', '--ref', '1'],
    ['drag', '--ref', '1', '--to-ref', '2', '--to-selector-b64', b64('#done')],
    ['click', '--ref', '1', '--to-ref', '2'],
    ['check', '--ref', '1'],
    ['check', '--ref', '1', '--checked', 'yes'],
    ['click', '--ref', '1', '--checked', 'true'],
    ['wait', '--for', 'selector'],
    ['wait', '--for', 'text', '--selector-b64', b64('a'), '--', 'x'],
    ['navigate', '--selector-b64', b64('a'), '--', 'https://example.com/'],
    ['click', '--selector-b64', b64('a\nb')],
    ['click', '--selector-b64', b64('a'.repeat(501))],
    ['click', '--selector-b64', '!!notbase64'],
  ]) {
    assert.throws(() => actArgs(bad), /gregale-browser act/, bad.join(' '));
  }
});

test('pointScript and refQuery keep caller text out of page script', () => {
  assert.equal(refQuery('3"]; alert(1); //'), '[data-gregale-ref="NaN"]');
  assert.match(pointScript('[data-gregale-target]'), /find\('\[data-gregale-target\]'\)/);
  assert.doesNotThrow(() => new Function(`return ${pointScript('[data-gregale-target]')}`));
  assert.doesNotThrow(() => new Function(pointScript(refQuery(2))));
});

test('upload takes only clean paths under /workspace', () => {
  for (const ok of ['/workspace/a.pdf', '/workspace/dir/b c.png']) {
    assert.ok(uploadPath(ok), ok);
  }
  for (const bad of ['/workspace', '/workspace/', '/workspace/../x', '/workspace/./x', '/workspace//x', '/tmp/x', 'workspace/x', '/workspace/a\nb']) {
    assert.ok(!uploadPath(bad), bad);
  }
});

test('tabs keep their order, and a popup becomes the active tab', () => {
  // Chromium lists pages newest first.
  let s = reconcileTabs({ order: [], active: '' }, [{ id: 'a' }]);
  assert.deepEqual(s, { order: ['a'], active: 'a', close: [] });
  s = reconcileTabs(s, [{ id: 'c' }, { id: 'b' }, { id: 'a' }]);
  assert.deepEqual(s, { order: ['a', 'b', 'c'], active: 'c', close: [] });
  s = reconcileTabs({ order: s.order, active: 'a' }, [{ id: 'c' }, { id: 'a' }]);
  assert.deepEqual(s, { order: ['a', 'c'], active: 'a', close: [] }, 'a closed tab leaves; the active one stays');
  s = reconcileTabs({ order: ['a', 'c'], active: 'gone' }, [{ id: 'c' }, { id: 'a' }]);
  assert.equal(s.active, 'c', 'a lost active tab falls back to the newest');
  const full = Array.from({ length: TABS_MAX }, (_, i) => `t${i}`);
  s = reconcileTabs({ order: full, active: 't0' }, [{ id: 'extra' }, ...full.map((id) => ({ id })).reverse()]);
  assert.deepEqual(s.close, ['extra'], 'a popup past the cap is closed');
  assert.equal(s.active, 't0');
  assert.deepEqual(tabsView({ order: ['a', 'c'], active: 'c' }, [{ id: 'c', url: 'https://c/', title: 'C' }, { id: 'a', url: 'https://a/', title: 'A' }]),
    [{ tab: 1, url: 'https://a/', title: 'A', active: false }, { tab: 2, url: 'https://c/', title: 'C', active: true }]);
  // A tab a click just opened has no URL in the target list yet: the active
  // tab's snapshot fills it; a listed URL wins, and other tabs are untouched.
  const fresh = [{ id: 'a', url: 'https://a/', title: 'A' }, { id: 'c', url: '', title: '' }];
  assert.deepEqual(tabsView({ order: ['a', 'c'], active: 'c' }, fresh, { url: 'https://c/new', title: 'New' }),
    [{ tab: 1, url: 'https://a/', title: 'A', active: false }, { tab: 2, url: 'https://c/new', title: 'New', active: true }]);
  assert.deepEqual(tabsView({ order: ['a', 'c'], active: 'a' }, fresh, { url: 'https://x/', title: 'X' }),
    [{ tab: 1, url: 'https://a/', title: 'A', active: true }, { tab: 2, url: '', title: '', active: false }]);
});

test('answers point WebSocket URLs at the caller', () => {
  const body = '{"webSocketDebuggerUrl":"ws://127.0.0.1:19221/devtools/browser/b","devtoolsFrontendUrl":"/x?ws=127.0.0.1:19221/devtools/page/p"}';
  const remote = rewriteBody(body, '9222-sbx.preview.example');
  assert.match(remote, /"wss:\/\/9222-sbx\.preview\.example\/devtools\/browser\/b"/);
  assert.match(remote, /wss=9222-sbx\.preview\.example\/devtools\/page\/p/);
  assert.match(rewriteBody(body, '127.0.0.1:19222'), /"ws:\/\/127\.0\.0\.1:19222\/devtools\/browser\/b"/);
  assert.ok(isLocal('localhost:9222') && isLocal('[::1]:9222') && !isLocal('9222-sbx.preview.example'));
});

test('upgrades reach Chromium with its own Host and no Origin', () => {
  const head = upgradeHead({ method: 'GET', url: '/devtools/browser/b', rawHeaders: ['Host', 'preview.example', 'Origin', 'https://evil', 'Upgrade', 'websocket'] });
  assert.ok(head.startsWith('GET /devtools/browser/b HTTP/1.1\r\nHost: 127.0.0.1:19221\r\n'));
  assert.ok(!/origin/i.test(head) && head.includes('Upgrade: websocket') && head.endsWith('\r\n\r\n'));
});

test('the relay forwards /json and WebSocket upgrades', async (t) => {
  const seen = [];
  const cdp = http.createServer((req, res) => {
    seen.push(req.headers.host);
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end('{"webSocketDebuggerUrl":"ws://127.0.0.1:19221/devtools/browser/b"}');
  });
  cdp.on('upgrade', (req, socket) => {
    seen.push(req.headers.host);
    socket.end('HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\nhello');
  });
  await new Promise((r) => cdp.listen(19221, '127.0.0.1', r));
  const server = relay();
  await new Promise((r) => server.once('listening', r));
  t.after(() => {
    server.close();
    cdp.close();
  });

  const body = await new Promise((resolve, reject) => {
    http.get({ host: '127.0.0.1', port: 19222, path: '/json/version', headers: { host: '9222-sbx.preview.example' } }, (res) => {
      let data = '';
      res.on('data', (c) => (data += c));
      res.on('end', () => resolve(data));
    }).on('error', reject);
  });
  assert.equal(JSON.parse(body).webSocketDebuggerUrl, 'wss://9222-sbx.preview.example/devtools/browser/b');

  const reply = await new Promise((resolve, reject) => {
    const s = net.connect(19222, '127.0.0.1', () => {
      s.write('GET /devtools/browser/b HTTP/1.1\r\nHost: 9222-sbx.preview.example\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: x\r\nSec-WebSocket-Version: 13\r\n\r\n');
    });
    let data = '';
    s.on('data', (c) => (data += c));
    s.on('end', () => resolve(data));
    s.on('error', reject);
  });
  assert.match(reply, /^HTTP\/1\.1 101/);
  assert.ok(reply.endsWith('hello'));
  assert.deepEqual(seen, ['127.0.0.1:19221', '127.0.0.1:19221']);
});

test('fetch reads its flags and takes the URL only after --', () => {
  assert.deepEqual(fetchArgs(['--max-chars', '500', '--timeout', '30', '--', 'https://example.com/a']),
    { maxChars: 500, timeout: 30, url: 'https://example.com/a' });
  assert.deepEqual(fetchArgs(['--', 'http://example.com']), { maxChars: 20000, timeout: 60, url: 'http://example.com' });
  for (const argv of [['https://example.com'], ['--', 'file:///etc/passwd'], ['--max-chars', '0', '--', 'https://e.com'],
    ['--bogus', '1', '--', 'https://e.com'], ['--', '--max-chars']]) {
    assert.throws(() => fetchArgs(argv), /gregale-browser fetch/, argv.join(' '));
  }
});

test('a page result keeps at most max_chars characters, whole', () => {
  const page = pageResult('https://e.com', 'https://e.com/', 200, 'Title', 'héllo 😀 world', 7);
  assert.equal(page.text, 'héllo 😀');
  assert.ok(page.truncated);
  const whole = pageResult('https://e.com', '', 0, undefined, 'short', 100);
  assert.deepEqual(whole, { url: 'https://e.com', final_url: 'https://e.com', status: 0, title: '', text: 'short', truncated: false });
});

test('act reads its kind, flags and value, and refuses what the kind lacks', () => {
  assert.deepEqual(actArgs(['navigate', '--max-chars', '500', '--', 'https://example.com/']),
    { kind: 'navigate', maxChars: 500, timeout: 30, value: 'https://example.com/', submit: false });
  assert.deepEqual(actArgs(['type', '--ref', '3', '--submit', '--', '--not-a-flag']),
    { kind: 'type', maxChars: 4000, timeout: 30, value: '--not-a-flag', submit: true, ref: 3 });
  assert.equal(actArgs(['type', '--ref', '3', '--', '']).value, '');
  assert.equal(actArgs(['press', '--key', 'Enter']).key, 'Enter');
  assert.equal(actArgs(['scroll', '--direction', 'up']).direction, 'up');
  assert.equal(actArgs(['snapshot']).kind, 'snapshot');
  for (const bad of [['open'], ['navigate', '--', 'file:///etc/passwd'], ['click'], ['click', '--ref', '0'],
    ['type', '--ref', '2'], ['press', '--key', 'F12'], ['press', '--key', 'constructor'], ['scroll', '--direction', 'left'],
    ['back', '--ref', '1x'], ['snapshot', '--bogus', '1']]) {
    assert.throws(() => actArgs(bad), /gregale-browser act/, bad.join(' '));
  }
  assert.ok(Object.keys(ACT_KEYS).includes('PageDown'));
});

test('page scripts embed only the numbers act validated', () => {
  assert.match(refScript(12), /data-gregale-ref="12"/);
  assert.match(refScript('12"]; alert(1); //'), /data-gregale-ref="NaN"/);
  assert.match(snapshotScript(4000), /maxChars = 4000, limit = 150/);
  assert.doesNotThrow(() => new Function(snapshotScript(10)));
  assert.doesNotThrow(() => new Function(refScript(1)));
});

test('act takes a screenshot path only where vmmd puts it', () => {
  const path = '/workspace/.gregale-screenshot-0b6f8c1e-4d2a-4c3b-9f00-1234567890ab.jpg';
  assert.equal(actArgs(['snapshot', '--screenshot', path]).screenshot, path);
  for (const bad of ['/etc/passwd', '/workspace/.gregale-screenshot-x.jpg', '/tmp/../etc/gregale-screenshot-0b6f8c1e-4d2a-4c3b-9f00-1234567890ab.jpg', '']) {
    assert.throws(() => actArgs(['snapshot', '--screenshot', bad]), /--screenshot must be/, bad);
  }
});

test('a saved profile leaves out caches, locks and links', () => {
  const dir = mkdtempSync(join(tmpdir(), 'gb-profile-'));
  const from = join(dir, 'from');
  mkdirSync(join(from, 'Default', 'Cache'), { recursive: true });
  mkdirSync(join(from, 'Default', 'Local Storage'), { recursive: true });
  writeFileSync(join(from, 'Default', 'Cookies'), 'cookies');
  writeFileSync(join(from, 'Default', 'Cache', 'data_0'), 'x'.repeat(100));
  writeFileSync(join(from, 'Default', 'Local Storage', 'leveldb'), 'ls');
  writeFileSync(join(from, 'Local State'), '{}');
  symlinkSync('/etc/passwd', join(from, 'SingletonLock'));
  symlinkSync('/etc/passwd', join(from, 'Default', 'evil'));
  const got = copyProfile(from, join(dir, 'to'));
  assert.deepEqual(got, { bytes: 'cookies'.length + 'ls'.length + 2, files: 3, entries: 5 });
  assert.deepEqual(readdirSync(join(dir, 'to', 'Default')).sort(), ['Cookies', 'Local Storage']);
  assert.deepEqual(readdirSync(join(dir, 'to')).sort(), ['Default', 'Local State']);
  assert.ok(PROFILE_SKIP.has('Code Cache'));
});

test('a control viewer takes control back once its holder left', () => {
  assert.equal(mayTakeControl(null, 2), true);
  assert.equal(mayTakeControl({ holder: 2, since: 1 }, 2), true);
  assert.equal(mayTakeControl({ holder: 1, since: 1 }, 2), false);
  // The holder reloaded: its old socket left, the grace keeps the agent out.
  assert.equal(mayTakeControl({ holder: 1, since: 1, until: Date.now() + 60_000 }, 2), true);
});

test('the live view takes only gateway connections', () => {
  assert.equal(liveMode({}), null);
  assert.equal(liveMode({ 'gregale-preview-mode': '' }), null);
  assert.equal(liveMode({ 'gregale-preview-mode': 'view' }), 'view');
  assert.equal(liveMode({ 'gregale-preview-mode': 'control' }), 'control');
  assert.equal(liveMode({ 'gregale-preview-mode': 'CONTROL' }), 'view');
});

// Session recording (ADR-20261201081510).
const rec = await import('./gregale-browser.mjs');
const { readFileSync: readRec, existsSync: existsRec } = await import('node:fs');
const jpeg = (s) => Buffer.from(s).toString('base64');

test('record-on flags are bounded', () => {
  assert.deepEqual(rec.recordArgs(['--max-mb', '250', '--fps', '2', '--segment-sec', '10']), { maxMB: 250, fps: 2, segmentSec: 10,
    firstSegment: 1, offsetMs: 0 });
  assert.equal(rec.recordArgs(['--max-bytes', '0']).maxBytes, 0);
  assert.throws(() => rec.recordArgs(['--first-segment', '0']), /--first-segment/);
  assert.throws(() => rec.recordArgs(['--fps', '0']), /--fps needs an integer 1-10/);
  assert.throws(() => rec.recordArgs(['--max-mb', '1.5']), /--max-mb/);
  assert.throws(() => rec.recordArgs(['--loud', '1']), /unknown flag/);
});

test('record-on writes its config once and needs the area', () => {
  const area = mkdtempSync(join(tmpdir(), 'rec-'));
  const first = rec.recordOn({ maxMB: 1, fps: 2, segmentSec: 10 }, area, 1000);
  const again = rec.recordOn({ maxMB: 9, fps: 5, segmentSec: 30 }, area, 5000);
  assert.deepEqual(again, first);
  assert.equal(first.started_at, 1000);
  assert.throws(() => rec.recordOn({ maxMB: 1, fps: 2, segmentSec: 10 }, join(area, 'missing')), /no browser recording area/);
});

test('record-on continues a recording a new VM boots into', () => {
  const area = mkdtempSync(join(tmpdir(), 'rec-'));
  let now = 100_000;
  rec.recordOn({ maxBytes: 0, fps: 2, segmentSec: 10, firstSegment: 7, offsetMs: 60_000 }, area, now);
  const r = new rec.Recorder(area, { now: () => now, humanControl: () => false });
  assert.equal(r.t(), 60_000, 'the clock continues');
  assert.equal(r.frame(jpeg('a')), false, 'no bytes left: the action log only');
  assert.equal(r.truncated, true);
  rec.recordEvent('navigate', { url: 'https://example.com/' }, area, now);
  now += 10_000;
  r.tick();
  assert.deepEqual(rec.closedSegments(area).map((s) => [s.n, s.start_ms, s.frames, s.truncated]), [[7, 60_000, 0, true]]);
});

test('the recorder keeps distinct frames at its rate, pauses for a person and truncates at its size', () => {
  const area = mkdtempSync(join(tmpdir(), 'rec-'));
  let now = 0;
  let human = false;
  rec.recordOn({ maxMB: 1, fps: 2, segmentSec: 10 }, area, 0);
  const r = new rec.Recorder(area, { now: () => now, humanControl: () => human });
  assert.equal(r.frame(jpeg('a')), true);
  now = 100;
  assert.equal(r.frame(jpeg('b')), false, 'sooner than 1/fps');
  assert.equal(r.wait(), 400, 'until 1/fps after the last frame');
  now = 600;
  assert.equal(r.frame(jpeg('a')), false, 'same as the last frame');
  assert.equal(r.frame(jpeg('c')), true);
  human = true;
  now = 1200;
  assert.equal(r.frame(jpeg('d')), false, 'a person holds control');
  human = false;
  now = 1800;
  assert.equal(r.frame(jpeg('e')), true);
  r.cfg.max_bytes = r.bytes + 1;
  now = 2400;
  assert.equal(r.frame(jpeg('ff')), false, 'past the size');
  assert.equal(r.truncated, true);
  const types = readRec(join(area, 'events.jsonl'), 'utf8').trim().split('\n').map((l) => JSON.parse(l).type);
  assert.deepEqual(types, ['paused', 'resumed', 'truncated']);
  assert.equal(readdirSync(join(area, 'current')).length, 3);
});

test('segments close on age, carry the events, and are taken and acknowledged', () => {
  const area = mkdtempSync(join(tmpdir(), 'rec-'));
  let now = 0;
  rec.recordOn({ maxMB: 1, fps: 2, segmentSec: 10 }, area, 0);
  const r = new rec.Recorder(area, { now: () => now, humanControl: () => false });
  r.frame(jpeg('a'));
  rec.recordEvent('navigate', { url: 'https://example.com/' }, area, 500);
  now = 5000;
  r.tick();
  assert.deepEqual(rec.closedSegments(area), [], 'not old enough');
  now = 10_000;
  r.tick();
  const [seg] = rec.closedSegments(area);
  assert.equal(seg.n, 1);
  assert.equal(seg.frames, 1);
  assert.equal(seg.end_ms, 10_000);
  assert.match(readRec(join(area, 'segments', '000001', 'events.jsonl'), 'utf8'), /"t":500,"type":"navigate"/);
  now = 25_000;
  r.tick();
  assert.equal(rec.closedSegments(area).length, 1, 'an empty segment is not closed');
  writeFileSync(join(area, 'flush'), '');
  r.frame(jpeg('b'));
  r.tick();
  assert.equal(existsRec(join(area, 'flush')), false);
  assert.deepEqual(rec.closedSegments(area).map((s) => s.n), [1, 2]);
  const restarted = new rec.Recorder(area, { now: () => now, humanControl: () => false });
  assert.equal(restarted.next, 3, 'a restored recorder keeps numbering');
  rec.recordingAck(['1'], area);
  assert.deepEqual(rec.closedSegments(area).map((s) => s.n), [2]);
  assert.throws(() => rec.recordingAck(['x1'], area), /segment numbers/);
});

test('an action carries its ID to the timeline', () => {
  const id = '6f1c1c0e-1111-4222-8333-944444444444';
  assert.equal(rec.actArgs(['snapshot', '--action-id', id]).actionId, id);
  assert.throws(() => rec.actArgs(['snapshot', '--action-id', '7']), /must be a UUID/);
  const area = mkdtempSync(join(tmpdir(), 'rec-'));
  rec.recordEvent('action', { action_id: id }, area, 0);
  assert.equal(existsRec(join(area, 'events.jsonl')), false, 'recording is off');
});

test('download names are plain files that never clash', () => {
  assert.equal(rec.downloadName('../../etc/passwd'), 'passwd');
  assert.equal(rec.downloadName('C:\\Users\\a\\report.pdf'), 'report.pdf');
  assert.equal(rec.downloadName('.hidden\u0007'), 'hidden');
  assert.equal(rec.downloadName(''), 'download');
  const long = rec.downloadName('x'.repeat(300) + '.csv');
  assert.ok(Buffer.byteLength(long) <= 200 && long.endsWith('.csv'));
  const taken = new Set(['/d/a.pdf', '/d/a (1).pdf']);
  assert.equal(rec.uniqueName('/d', 'a.pdf', (p) => taken.has(p)), 'a (2).pdf');
  assert.equal(rec.uniqueName('/d', 'b.pdf', (p) => taken.has(p)), 'b.pdf');
  assert.equal(rec.workspacePath('/workspace/downloads/a.pdf'), 'downloads/a.pdf');
});

test('the download cap comes from the environment', () => {
  assert.equal(rec.downloadMaxBytes({}), rec.DOWNLOAD_DEFAULT_MB << 20);
  assert.equal(rec.downloadMaxBytes({ GREGALE_BROWSER_DOWNLOAD_MAX_MB: '0' }), 0);
  assert.equal(rec.downloadMaxBytes({ GREGALE_BROWSER_DOWNLOAD_MAX_MB: '1024' }), 1024 << 20);
  assert.equal(rec.downloadMaxBytes({ GREGALE_BROWSER_DOWNLOAD_MAX_MB: 'lots' }), rec.DOWNLOAD_DEFAULT_MB << 20);
});

test('downloads finish under their name, stop at the cap and are reported once', async () => {
  const state = mkdtempSync(join(tmpdir(), 'dl-state-'));
  const dir = mkdtempSync(join(tmpdir(), 'dl-'));
  const log = { read: () => rec.readDownloads(state), write: (l) => writeFileSync(join(state, 'downloads.json'), JSON.stringify(l)) };
  let free = 1 << 30;
  const t = rec.downloadTracker({ dir, maxBytes: 1000, free: () => free, now: () => 5, log });
  t.begin({ guid: 'g1', suggestedFilename: 'invoice.pdf' });
  t.begin({ guid: 'g2', suggestedFilename: 'big.zip' });
  t.begin({ guid: 'g3', suggestedFilename: 'slow.bin' });
  assert.deepEqual(t.progress({ guid: 'g1', receivedBytes: 400, totalBytes: 400, state: 'inProgress' }), {});
  assert.deepEqual(t.progress({ guid: 'g2', receivedBytes: 10, totalBytes: 5000, state: 'inProgress' }), { cancel: 'too_large' });
  assert.deepEqual(t.progress({ guid: 'g2', receivedBytes: 20, totalBytes: 5000, state: 'inProgress' }), {}, 'a canceled download stays canceled');
  writeFileSync(join(dir, 'invoice.pdf'), 'older');
  assert.deepEqual(t.progress({ guid: 'g1', receivedBytes: 400, totalBytes: 400, state: 'completed' }), { done: { name: 'invoice (1).pdf' } });
  let got = await rec.actionDownloads(0, state);
  assert.deepEqual(got, [
    { state: 'completed', bytes: 400, path: join(dir, 'invoice (1).pdf') },
    { state: 'canceled', bytes: 10, name: 'big.zip', reason: 'too_large' },
    { state: 'in_progress', bytes: 0, name: 'slow.bin' },
  ]);
  free = 1 << 20;
  assert.deepEqual(t.progress({ guid: 'g3', receivedBytes: 10, totalBytes: 900, state: 'inProgress' }), { cancel: 'workspace_full' });
  got = await rec.actionDownloads(0, state);
  assert.deepEqual(got, [{ state: 'canceled', bytes: 10, name: 'slow.bin', reason: 'workspace_full' }], 'only what was not reported final');
  assert.deepEqual(await rec.actionDownloads(0, state), []);
});

test('an action waits for a download it started', async () => {
  const state = mkdtempSync(join(tmpdir(), 'dl-wait-'));
  writeFileSync(join(state, 'downloads.json'), JSON.stringify([{ guid: 'g', name: 'a.txt', state: 'in_progress', bytes: 0 }]));
  let clock = 0;
  const sleep = async () => {
    clock += 200;
    if (clock === 400) {
      writeFileSync(join(state, 'downloads.json'), JSON.stringify([{ guid: 'g', name: 'a.txt', path: 'downloads/a.txt', state: 'completed', bytes: 3 }]));
    }
  };
  assert.deepEqual(await rec.actionDownloads(10_000, state, () => clock, sleep), [{ state: 'completed', bytes: 3, path: 'downloads/a.txt' }]);
});

// adr: 20261202083459 §2 — the browser says desktop Chrome, not HeadlessChrome,
// and drops navigator.webdriver; nothing else changes.
test('the browser presents an ordinary desktop Chrome', async () => {
  const { desktopUserAgent, browserIdentityArgs } = await import('./gregale-browser.mjs');
  const ua = desktopUserAgent('Chromium 131.0.6778.85 Alpine Linux\n');
  assert.equal(ua, 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36');
  assert.ok(!ua.includes('Headless'));
  assert.equal(desktopUserAgent('no version here'), '');
  assert.deepEqual(browserIdentityArgs(ua), [`--user-agent=${ua}`, '--disable-blink-features=AutomationControlled']);
  assert.deepEqual(browserIdentityArgs(''), ['--disable-blink-features=AutomationControlled']);
});

// adr: 20261202083459 §3 — challenge pages are recognized from markers only;
// an invisible score-based CAPTCHA on an ordinary page is not one.
test('challenge pages are recognized from their markers', async () => {
  const { classifyChallenge } = await import('./gregale-browser.mjs');
  const cases = [
    [{ title: 'Just a moment...', frames: [], marks: [] }, 'cloudflare'],
    [{ title: 'Log in', frames: ['https://challenges.cloudflare.com/cdn-cgi/challenge-platform/h/b/turnstile/if/ov2/av0/rcv/x'], marks: [] }, 'cloudflare'],
    [{ title: 'Sign up', frames: ['https://www.google.com/recaptcha/api2/anchor?ar=1&k=abc&size=normal'], marks: [] }, 'recaptcha'],
    [{ title: 'Sign up', frames: ['https://newassets.hcaptcha.com/captcha/v1/abc/static/hcaptcha.html#frame=checkbox'], marks: [] }, 'hcaptcha'],
    [{ title: 'Shop', frames: ['https://client-api.arkoselabs.com/fc/gc/?token=x'], marks: [] }, 'arkose'],
    [{ title: 'Blocked', frames: ['https://geo.captcha-delivery.com/captcha/?initialCid=x'], marks: [] }, 'datadome'],
    [{ title: 'Access', frames: [], marks: ['perimeterx'] }, 'perimeterx'],
  ];
  for (const [signals, provider] of cases) {
    assert.deepEqual(classifyChallenge(signals), { kind: 'captcha', provider }, JSON.stringify(signals));
  }
  for (const signals of [
    { title: 'Home', frames: ['https://www.google.com/recaptcha/api2/anchor?ar=1&k=abc&size=invisible'], marks: [] },
    { title: 'News', frames: ['https://www.youtube.com/embed/x'], marks: [] },
    { title: 'Just a moment, loading your cart', frames: [], marks: [] },
    undefined,
  ]) {
    assert.equal(classifyChallenge(signals), undefined, JSON.stringify(signals));
  }
});

// adr: 20261202083459 §3 — a check that fails (the page navigated while it
// read the markers) is no challenge; the action it follows still succeeds.
test('a failed challenge check counts as no challenge', async () => {
  const { detectChallenge } = await import('./gregale-browser.mjs');
  assert.equal(await detectChallenge(async () => { throw new Error('Execution context was destroyed'); }), undefined);
  assert.deepEqual(await detectChallenge(async () => ({ title: 'Just a moment...', frames: [], marks: [] })),
    { kind: 'captcha', provider: 'cloudflare' });
});

test('act mcp takes a tool from the closed set and one JSON object', () => {
  const a = actArgs(['mcp', '--tool', 'browser_click', '--max-chars', '20000', '--', '{"target":"e12","element":"Sign in"}']);
  assert.equal(a.tool, 'browser_click');
  assert.deepEqual(a.arguments, { target: 'e12', element: 'Sign in' });
  assert.deepEqual(actArgs(['mcp', '--tool', 'browser_snapshot']).arguments, {});
  assert.throws(() => actArgs(['mcp', '--tool', 'browser_evaluate', '--', '{}']), /--tool must be one of/);
  assert.throws(() => actArgs(['mcp', '--tool', 'browser_run_code_unsafe', '--', '{}']), /--tool must be one of/);
  assert.throws(() => actArgs(['mcp', '--', '{}']), /missing its argument/);
  assert.throws(() => actArgs(['mcp', '--tool', 'browser_click', '--', '[1]']), /missing its argument/);
  assert.throws(() => actArgs(['mcp', '--tool', 'browser_click', '--', 'not json']), /missing its argument/);
  assert.ok(MCP_TOOLS.includes('browser_take_screenshot'));
  assert.deepEqual(mcpServerArgs(9221, 8931, '/run/gregale-browser'), ['--cdp-endpoint', 'http://127.0.0.1:9221', '--host', '127.0.0.1',
    '--port', '8931', '--allowed-hosts', '127.0.0.1:8931', '--image-responses', 'allow', '--output-dir', '/run/gregale-browser/mcp-output']);
});

test('MCP answers are read as JSON or as server-sent events', () => {
  assert.deepEqual(mcpMessages('application/json', '{"id":1,"result":{}}'), [{ id: 1, result: {} }]);
  assert.deepEqual(mcpMessages('text/event-stream', 'event: message\ndata: {"id":2,"result":{"a":1}}\n\n: ping\n\n'),
    [{ id: 2, result: { a: 1 } }]);
  assert.deepEqual(mcpMessages('application/json', ''), []);
});

test('a tool result keeps its text, cut to max chars, and leaves images out', () => {
  const result = { content: [{ type: 'text', text: 'héllo' }, { type: 'image', data: Buffer.from('jpg').toString('base64'), mimeType: 'image/jpeg' },
    { type: 'text', text: 'world' }], isError: false };
  assert.deepEqual(mcpResult('browser_snapshot', result, 4), { tool: 'browser_snapshot', is_error: false, text: 'héll', truncated: true,
    images_omitted: 1 });
  assert.deepEqual(mcpResult('browser_click', { content: [{ type: 'text', text: 'x' }], isError: true }, 10),
    { tool: 'browser_click', is_error: true, text: 'x', truncated: false });
  assert.equal(mcpImage(result).toString(), 'jpg');
  assert.equal(mcpImage({ content: [] }), null);
});

test('act mcp reuses one Playwright MCP session and opens a new one when it is gone', async () => {
  const sessions = new Set();
  const calls = [];
  let opened = 0;
  const server = http.createServer((req, res) => {
    let body = '';
    req.on('data', (c) => (body += c));
    req.on('end', () => {
      const msg = JSON.parse(body);
      const sid = req.headers['mcp-session-id'];
      if (msg.method === 'initialize') {
        const id = `s${++opened}`;
        sessions.add(id);
        res.writeHead(200, { 'content-type': 'text/event-stream', 'mcp-session-id': id });
        res.end(`event: message\ndata: ${JSON.stringify({ jsonrpc: '2.0', id: msg.id, result: { protocolVersion: '2025-06-18' } })}\n\n`);
        return;
      }
      if (!sessions.has(sid)) {
        res.writeHead(404).end('Session not found');
        return;
      }
      if (msg.method === 'notifications/initialized') {
        res.writeHead(202).end();
        return;
      }
      calls.push({ sid, name: msg.params.name, args: msg.params.arguments });
      const content = msg.params.name === 'browser_take_screenshot'
        ? [{ type: 'text', text: 'shot' }, { type: 'image', data: Buffer.from('JPEGDATA').toString('base64'), mimeType: 'image/jpeg' }]
        : [{ type: 'text', text: `did ${msg.params.name}` }];
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ jsonrpc: '2.0', id: msg.id, result: { content } }));
    });
  });
  await new Promise((r) => server.listen(18931, '127.0.0.1', r));
  // The browser's CDP endpoint lists no pages, so no challenge is read.
  const cdp = http.createServer((req, res) => res.writeHead(200, { 'content-type': 'application/json' }).end('[]'));
  await new Promise((r) => cdp.listen(19231, '127.0.0.1', r));
  try {
    const deadline = Date.now() + 10_000;
    const a = await mcpAct(19231, actArgs(['mcp', '--tool', 'browser_navigate', '--', '{"url":"https://example.com/"}']), deadline);
    assert.deepEqual(a, { tool: 'browser_navigate', is_error: false, text: 'did browser_navigate', truncated: false });
    await mcpAct(19231, actArgs(['mcp', '--tool', 'browser_snapshot']), deadline);
    assert.equal(opened, 1);
    sessions.clear();
    await mcpAct(19231, actArgs(['mcp', '--tool', 'browser_click', '--', '{"target":"e3"}']), deadline);
    assert.equal(opened, 2);
    assert.deepEqual(calls.map((c) => [c.sid, c.name]), [['s1', 'browser_navigate'], ['s1', 'browser_snapshot'], ['s2', 'browser_click']]);
    const shotPath = join(process.env.GREGALE_BROWSER_STATE, 'shot.jpg');
    const shot = await mcpAct(19231, { ...actArgs(['mcp', '--tool', 'browser_take_screenshot']), screenshot: shotPath }, deadline);
    assert.deepEqual(calls.at(-1).args, { type: 'jpeg' });
    assert.equal(shot.screenshot_bytes, 8);
    assert.equal(shot.images_omitted, undefined);
    assert.equal(readFileSync(shotPath, 'utf8'), 'JPEGDATA');
  } finally {
    server.close();
    cdp.close();
  }
});

test("an action's snapshot file is put into its answer", () => {
  const dir = mkdtempSync(join(tmpdir(), 'gb-inline-'));
  const text = '### Page\n- Page URL: https://example.com/\n### Snapshot\n- [Snapshot](../../tmp/x/mcp-output/page-2026.yml)\n';
  assert.equal(mcpInlineSnapshot(text, dir), text);
  mkdirSync(join(dir, 'mcp-output'));
  writeFileSync(join(dir, 'mcp-output', 'page-2026-12-03T08-00-00-000Z.yml'), '- button "Sign in" [ref=e12]\n');
  writeFileSync(join(dir, 'mcp-output', 'console-2026.log'), 'noise');
  assert.equal(mcpInlineSnapshot(text, dir),
    '### Page\n- Page URL: https://example.com/\n### Snapshot\n```yaml\n- button "Sign in" [ref=e12]\n```\n');
  assert.equal(mcpInlineSnapshot('no snapshot here', dir), 'no snapshot here');
  assert.equal(mcpInlineSnapshot(text, dir, 4), text.replace(/- \[Snapshot\]\([^)]*\)/, '```yaml\n\n```'));
});

// adr: 20261204171327 §3 — the start command's locale, timezone and
// location become Chromium's language flags and each page's DevTools
// overrides; values that do not match their patterns are left out.
test('locale settings become flags and default-context overrides', async () => {
  // adr: 20261204171327 §3 — the zone is TZ; the locale and location are
  // overrides on the default context's pages only, so a context a customer
  // creates keeps its own.
  const { localeArgs, localeEnv, localeOwnsPage, localePageCommands, localeSettings } = await import('./gregale-browser.mjs');
  const s = localeSettings({ GREGALE_BROWSER_LOCALE: 'de-DE', GREGALE_BROWSER_TIMEZONE: 'Europe/Berlin', GREGALE_BROWSER_GEO: '52.52,13.405,50' });
  assert.deepEqual(s, { locale: 'de-DE', timezone: 'Europe/Berlin', geo: { latitude: 52.52, longitude: 13.405, accuracy: 50 } });
  assert.deepEqual(localeArgs(s), ['--lang=de-DE', '--accept-lang=de-DE,de']);
  assert.deepEqual(localeArgs({ locale: 'fr' }), ['--lang=fr', '--accept-lang=fr']);
  assert.deepEqual(localeEnv(s), { TZ: 'Europe/Berlin' });
  assert.deepEqual(localeEnv({ locale: 'zh-Hant-TW' }), {});
  assert.deepEqual(localeEnv({}), {});
  assert.deepEqual(localePageCommands(s), [
    ['Emulation.setLocaleOverride', { locale: 'de-DE' }],
    ['Emulation.setGeolocationOverride', { latitude: 52.52, longitude: 13.405, accuracy: 50 }],
  ]);
  assert.deepEqual(localePageCommands({ timezone: 'Europe/Berlin' }), []);
  // A context a client created keeps its own locale and location.
  assert.equal(localeOwnsPage({ type: 'page', browserContextId: 'D' }, ['C1']), true);
  assert.equal(localeOwnsPage({ type: 'page', browserContextId: 'C1' }, ['C1']), false);
  assert.equal(localeOwnsPage({ type: 'service_worker', browserContextId: 'D' }, []), false);
  assert.deepEqual(localeSettings({}), {});
  assert.deepEqual(localePageCommands({}), []);
  assert.deepEqual(localeArgs({}), []);
  assert.deepEqual(localeSettings({ GREGALE_BROWSER_LOCALE: 'de-DE;rm -rf', GREGALE_BROWSER_TIMEZONE: '../etc', GREGALE_BROWSER_GEO: '91,0,10' }), {});
  assert.deepEqual(localeSettings({ GREGALE_BROWSER_GEO: '1,2' }), {});
});

// A browser session's device becomes Chromium's window and each
// default-context page's DevTools overrides; values out of bounds are left
// out.
test('device settings become the window and default-context overrides', async () => {
  // adr: 20261205144118 §3 — viewport, touch for a mobile device, and the
  // user agent with {chrome} replaced by Chromium's own version.
  const { deviceSettings, deviceUserAgent, localePageCommands, localeSettings, sessionViewport, userAgentPlatform, windowSizeArg } =
    await import('./gregale-browser.mjs');
  const uaB64 = Buffer.from('Mozilla/5.0 (Linux; Android 14; Pixel 8) Chrome/{chrome} Mobile').toString('base64');
  const s = deviceSettings({ GREGALE_BROWSER_VIEWPORT: '412x915@2.625', GREGALE_BROWSER_MOBILE: '1', GREGALE_BROWSER_USER_AGENT_B64: uaB64 });
  assert.deepEqual(s, { viewport: { width: 412, height: 915, scale: 2.625, mobile: true },
    userAgent: 'Mozilla/5.0 (Linux; Android 14; Pixel 8) Chrome/{chrome} Mobile' });
  assert.equal(windowSizeArg(s), '--window-size=412,915');
  assert.equal(windowSizeArg({}), '--window-size=1280,800');
  assert.deepEqual(sessionViewport(s), { width: 412, height: 915 });
  assert.deepEqual(sessionViewport({}), { width: 1280, height: 800 });
  const ua = deviceUserAgent(s.userAgent, 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36');
  assert.equal(ua, 'Mozilla/5.0 (Linux; Android 14; Pixel 8) Chrome/131.0.0.0 Mobile');
  assert.deepEqual(localePageCommands({ ...s, userAgent: ua, locale: 'de-DE' }), [
    ['Emulation.setLocaleOverride', { locale: 'de-DE' }],
    ['Emulation.setDeviceMetricsOverride', { width: 412, height: 915, deviceScaleFactor: 2.625, mobile: true, screenWidth: 412, screenHeight: 915 }],
    ['Emulation.setTouchEmulationEnabled', { enabled: true, maxTouchPoints: 5 }],
    ['Emulation.setUserAgentOverride', { userAgent: ua, platform: 'Linux armv8l', acceptLanguage: 'de-DE,de' }],
  ]);
  // A desktop viewport has no touch and keeps Chromium's user agent.
  assert.deepEqual(localePageCommands(deviceSettings({ GREGALE_BROWSER_VIEWPORT: '1920x1080@1' })), [
    ['Emulation.setDeviceMetricsOverride', { width: 1920, height: 1080, deviceScaleFactor: 1, mobile: false, screenWidth: 1920, screenHeight: 1080 }],
  ]);
  assert.equal(userAgentPlatform('Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X)'), 'iPhone');
  assert.equal(userAgentPlatform('Mozilla/5.0 (iPad; CPU OS 17_5 like Mac OS X)'), 'iPad');
  assert.equal(userAgentPlatform('Custom/1.0'), '');
  // localeSettings carries the device too.
  assert.deepEqual(localeSettings({ GREGALE_BROWSER_VIEWPORT: '800x600@1' }), { viewport: { width: 800, height: 600, scale: 1, mobile: false } });
  for (const bad of ['100x600@1', '800x6000@1', '800x600@5', '800x600@0.5', '800x600', '800x600@1;rm', '']) {
    assert.deepEqual(deviceSettings({ GREGALE_BROWSER_VIEWPORT: bad }), {}, bad);
  }
  assert.deepEqual(deviceSettings({ GREGALE_BROWSER_USER_AGENT_B64: Buffer.from('a\nb').toString('base64') }), {});
  assert.deepEqual(deviceSettings({ GREGALE_BROWSER_USER_AGENT_B64: Buffer.from('a'.repeat(513)).toString('base64') }), {});
});

// A device user agent comes with matching client hints, never with a hole
// where the version goes; a viewport screenshot is captured with no clip.
test('device user agents, client hints and screenshots', async () => {
  const { deviceUserAgent, localePageCommands, VIEWPORT_SCREENSHOT, userAgentMetadata } = await import('./gregale-browser.mjs');
  const desktop = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.6778.85 Safari/537.36';
  // An unknown version leaves the override out rather than send "Chrome/ ".
  assert.equal(deviceUserAgent('Agent Chrome/{chrome} Mobile', ''), '');
  assert.equal(deviceUserAgent('Plain/1.0', ''), 'Plain/1.0');
  const android = 'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.6778.85 Mobile Safari/537.36';
  const meta = userAgentMetadata(android, desktop);
  assert.deepEqual(meta, {
    brands: [{ brand: 'Chromium', version: '131' }, { brand: 'Not_A Brand', version: '24' }],
    fullVersionList: [{ brand: 'Chromium', version: '131.0.6778.85' }, { brand: 'Not_A Brand', version: '24.0.0.0' }],
    platform: 'Android', platformVersion: '14', architecture: '', model: 'Pixel 8', mobile: true,
  });
  // Chrome on iOS sends no client hints, and neither does a custom agent.
  assert.equal(userAgentMetadata('Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) CriOS/131.0.0.0 Mobile', desktop), null);
  assert.equal(userAgentMetadata('Custom/1.0', desktop), null);
  assert.equal(userAgentMetadata(android, ''), null);
  assert.deepEqual(localePageCommands({ userAgent: android, userAgentMetadata: meta }), [
    ['Emulation.setUserAgentOverride', { userAgent: android, platform: 'Linux armv8l', userAgentMetadata: meta }],
  ]);
  // No clip, whatever the device: a clip from the action's DevTools session
  // drops the page's device metrics.
  assert.deepEqual(VIEWPORT_SCREENSHOT, { format: 'jpeg', quality: 70 });
});

// --- Network and console capture (ADR-20261206083500) ----------------------

const capture = await import('./gregale-browser.mjs');

const sent = (store, key, url, extra = {}) => store.request(key, 'T1', {
  requestId: key, timestamp: 10, wallTime: 1_700_000_000, type: 'Fetch', initiator: { type: 'script' },
  request: { method: 'GET', url, headers: { Accept: '*/*', Authorization: 'Bearer s3cret', 'X-Session-Id': 'abc' } }, ...extra,
});

test('capture keeps a request through response, redirect, finish and failure', () => {
  const store = capture.captureStore();
  sent(store, 'a', 'https://example.com/old');
  store.request('a', 'T1', { requestId: 'a', timestamp: 10.5, wallTime: 1_700_000_000.5, type: 'Document',
    redirectResponse: { status: 301, statusText: 'Moved', headers: { Location: 'https://example.com/new' } },
    request: { method: 'GET', url: 'https://example.com/new', headers: {} } });
  store.response('a', { type: 'Document', response: { status: 200, statusText: 'OK', mimeType: 'text/html', headers: { 'Set-Cookie': 'sid=1' } } });
  store.finished('a', { encodedDataLength: 1234, timestamp: 11 });
  sent(store, 'b', 'https://api.example.com/x?q=1');
  store.failed('b', { errorText: 'net::ERR_NAME_NOT_RESOLVED', timestamp: 10.25, type: 'Fetch' });
  sent(store, 'c', 'https://example.com/slow');

  const page = store.networkPage();
  assert.equal(page.entries.length, 4);
  assert.equal(page.pending, 1);
  // Versions: a 1, a's redirect 2, the new a 3 and its finish 4, b 5 and
  // its failure 6, c 7.
  assert.equal(page.next_after, 7);
  const [old, now, failed, pending] = page.entries;
  assert.deepEqual([old.state, old.status, old.duration_ms], ['done', 301, 500]);
  assert.equal(old.request_headers.Authorization, '[redacted]');
  assert.equal(old.request_headers['X-Session-Id'], '[redacted]');
  assert.equal(old.request_headers.Accept, '*/*');
  assert.deepEqual([now.state, now.status, now.mime_type, now.encoded_bytes, now.duration_ms], ['done', 200, 'text/html', 1234, 500]);
  assert.equal(now.response_headers['Set-Cookie'], '[redacted]');
  assert.deepEqual([failed.state, failed.error, failed.duration_ms], ['failed', 'net::ERR_NAME_NOT_RESOLVED', 250]);
  assert.equal(pending.state, 'pending');
  assert.ok(!JSON.stringify(page).includes('s3cret'));

  assert.deepEqual(store.networkPage({ errorsOnly: true }).entries.map((e) => e.seq), [3]);
  assert.deepEqual(store.networkPage({ urlContains: 'api.' }).entries.map((e) => e.seq), [3]);
  assert.deepEqual(store.networkPage({ after: 4, limit: 1 }).entries.map((e) => e.seq), [3]);
  assert.equal(store.networkPage({ after: 4, limit: 1 }).next_after, 6);
  assert.deepEqual(store.networkPage({ after: 7 }), { entries: [], next_after: 7, dropped: 0, pending: 1 });
});

test('a request read while pending is read again once it ends', () => {
  const store = capture.captureStore();
  sent(store, 'a', 'https://e.com/a');
  sent(store, 'b', 'https://e.com/b');
  const first = store.networkPage();
  assert.deepEqual(first.entries.map((e) => [e.seq, e.state]), [[1, 'pending'], [2, 'pending']]);
  const errors = store.networkPage({ errorsOnly: true });
  assert.deepEqual(errors.entries, []);
  assert.equal(errors.next_after, 2, 'a cursor past entries that do not match yet');

  store.response('b', { response: { status: 500, headers: {} } });
  store.finished('b', { encodedDataLength: 1, timestamp: 11 });
  const next = store.networkPage({ after: first.next_after });
  assert.deepEqual(next.entries.map((e) => [e.seq, e.state, e.status]), [[2, 'done', 500]]);
  assert.deepEqual(store.networkPage({ errorsOnly: true, after: errors.next_after }).entries.map((e) => e.seq), [2],
    'an error that ended after a read still reaches an --errors reader');
  store.failed('a', { errorText: 'net::ERR_FAILED', timestamp: 12 });
  assert.deepEqual(store.networkPage({ after: next.next_after }).entries.map((e) => [e.seq, e.state]), [[1, 'failed']]);
  assert.deepEqual(store.networkPage().entries.map((e) => e.seq), [2, 1], 'a read lists requests in the order they last changed');
});

test('capture rolls the oldest requests and console entries off', () => {
  const store = capture.captureStore({ requestsMax: 3, consoleMax: 2 });
  for (const k of ['a', 'b', 'c', 'd', 'e']) {
    sent(store, k, `https://example.com/${k}`);
  }
  const page = store.networkPage();
  assert.deepEqual(page.entries.map((e) => e.seq), [3, 4, 5]);
  assert.equal(page.dropped, 2);
  assert.equal(page.pending, 3, 'a dropped request leaves the in-flight set');
  store.finished('a', { encodedDataLength: 1, timestamp: 11 });
  assert.equal(store.networkPage().entries.length, 3);

  for (const level of ['info', 'warning', 'error']) {
    store.console('T1', { time: 1_700_000_000_000, level, source: 'console', text: level });
  }
  const logs = store.consolePage();
  assert.deepEqual(logs.entries.map((e) => e.level), ['warning', 'error']);
  assert.equal(logs.dropped, 1);
  assert.deepEqual(store.consolePage({ level: 'error' }).entries.map((e) => e.text), ['error']);
  assert.deepEqual(store.consolePage({ level: 'warning' }).entries.map((e) => e.text), ['warning', 'error']);
});

test('a read stops at its byte budget and pages on with next_after', () => {
  const store = capture.captureStore();
  for (let i = 0; i < 50; i++) {
    sent(store, `r${i}`, `https://example.com/${'x'.repeat(1000)}/${i}`);
  }
  const first = store.networkPage({ limit: 500 }, 10_000);
  assert.ok(first.entries.length > 0 && first.entries.length < 50);
  assert.ok(Buffer.byteLength(JSON.stringify(first)) <= 10_000);
  assert.equal(first.next_after, first.entries.at(-1).seq);
  const second = store.networkPage({ limit: 500, after: first.next_after }, 10_000);
  assert.equal(second.entries[0].seq, first.next_after + 1);

  // One request too big on its own still reads, without its headers.
  const big = capture.captureStore();
  const headers = Object.fromEntries(Array.from({ length: 40 }, (_, i) => [`X-H${i}`, 'v'.repeat(2000)]));
  big.request('z', 'T1', { requestId: 'z', timestamp: 1, wallTime: 1, request: { method: 'GET', url: 'https://e.com/', headers } });
  const one = big.networkPage({}, 8_000);
  assert.equal(one.entries.length, 1);
  assert.equal(one.entries[0].headers_omitted, true);
  assert.equal(one.next_after, 1);
});

test('headers and texts are cut, secret headers redacted', () => {
  assert.ok(capture.secretHeader('Cookie'));
  assert.ok(capture.secretHeader('x-github-token'));
  assert.ok(capture.secretHeader('X-Client-Secret'));
  for (const name of ['apikey', 'X-Access-Key', 'X-Auth', 'X-Amz-Signature', 'X-Credential']) {
    assert.ok(capture.secretHeader(name), name);
  }
  assert.ok(!capture.secretHeader('Content-Type'));
  assert.equal(capture.redactURL('https://e.com/cb?code=abc&state=1&access_token=t&X-Amz-Signature=s#id_token=j&x=1'),
    'https://e.com/cb?code=[redacted]&state=1&access_token=[redacted]&X-Amz-Signature=[redacted]#id_token=[redacted]&x=1');
  assert.equal(capture.redactURL('https://e.com/a?q=1'), 'https://e.com/a?q=1');
  assert.equal(capture.redactURL('data:text/plain,a?token=1'), 'data:text/plain,a?token=1');
  assert.equal(capture.redactHeaders({ Location: 'https://e.com/next?sig=x&p=1' }).Location, 'https://e.com/next?sig=[redacted]&p=1');
  const redacted = capture.captureStore();
  sent(redacted, 'u', 'https://api.e.com/v1?apikey=SECRET&q=1');
  redacted.console('T1', { level: 'info', source: 'console', text: 'x', url: 'https://e.com/app.js?token=SECRET' });
  assert.ok(!JSON.stringify([redacted.networkPage(), redacted.consolePage(), redacted.har()]).includes('SECRET'));
  assert.equal(redacted.har().log.entries.length, 0);
  redacted.finished('u', { encodedDataLength: 1, timestamp: 11 });
  assert.deepEqual(redacted.har().log.entries[0].request.queryString, [{ name: 'apikey', value: '[redacted]' }, { name: 'q', value: '1' }]);
  const h = capture.redactHeaders({ 'Content-Type': 'text/html', 'Proxy-Authorization': 'Basic x', 'X-Long': 'y'.repeat(2000) });
  assert.deepEqual(Object.keys(h), ['Content-Type', 'Proxy-Authorization', 'X-Long']);
  assert.equal(h['Proxy-Authorization'], '[redacted]');
  assert.ok(h['X-Long'].endsWith(' [truncated]') && h['X-Long'].length === 1024 + ' [truncated]'.length);
  const store = capture.captureStore();
  store.console('T1', { level: 'info', source: 'console', text: '😀'.repeat(5000) });
  const e = store.consolePage().entries[0];
  assert.equal(Array.from(e.text).length, 4096);
  assert.equal(e.text_truncated, true);
});

test('console, exception and log events become entries', () => {
  assert.deepEqual(capture.consoleFromAPI({ type: 'error', timestamp: 5, args: [{ type: 'string', value: 'boom' }, { type: 'number', value: 2 },
    { type: 'object', description: 'Object' }], stackTrace: { callFrames: [{ url: 'https://e.com/app.js', lineNumber: 9 }] } }),
  { time: 5, level: 'error', source: 'console', text: 'boom 2 Object', url: 'https://e.com/app.js', line: 10 });
  assert.equal(capture.consoleFromAPI({ type: 'log', args: [] }).level, 'info');
  assert.deepEqual(capture.consoleFromException({ timestamp: 6, exceptionDetails: { text: 'Uncaught', exception: { description: 'TypeError: x is undefined' },
    url: 'https://e.com/a.js', lineNumber: 0 } }), { time: 6, level: 'error', source: 'exception', text: 'TypeError: x is undefined', url: 'https://e.com/a.js', line: 1 });
  assert.deepEqual(capture.consoleFromLog({ entry: { timestamp: 7, level: 'warning', text: 'Mixed content', url: 'https://e.com/' } }),
    { time: 7, level: 'warning', source: 'log', text: 'Mixed content', url: 'https://e.com/', line: 0 });
});

test('bodies are kept only when asked, within the budget, oldest dropped first', () => {
  const off = capture.captureStore();
  const e0 = sent(off, 'a', 'https://e.com/a');
  off.finished('a', { encodedDataLength: 2, timestamp: 11 });
  assert.equal(off.setBody(e0, '{}', false), false);
  assert.throws(() => off.body(1), /capture_bodies/);

  const on = capture.captureStore({ bodies: true, bodiesMax: 10 });
  const a = sent(on, 'a', 'https://e.com/a');
  on.response('a', { response: { status: 200, mimeType: 'application/json', headers: {} } });
  on.finished('a', { encodedDataLength: 6, timestamp: 11 });
  assert.equal(on.setBody(a, '{"a":1}', false), true);
  assert.deepEqual(on.body(1), { entry: 1, mime_type: 'application/json', encoding: 'text', body: '{"a":1}', truncated: false });
  assert.equal(on.networkPage().entries[0].has_body, true);
  const b = sent(on, 'b', 'https://e.com/b');
  on.finished('b', { encodedDataLength: 4, timestamp: 11 });
  assert.equal(on.setBody(b, Buffer.from('abcd').toString('base64'), true), true);
  assert.throws(() => on.body(1), /no kept body/, 'the older body went for the newer');
  assert.deepEqual(on.body(2), { entry: 2, mime_type: '', encoding: 'base64', body: Buffer.from('abcd').toString('base64'), truncated: false });
  assert.throws(() => on.body(9), /not in the capture/);

  const big = capture.captureStore({ bodies: true, bodiesMax: 4 << 20 });
  const c = sent(big, 'c', 'https://e.com/c');
  big.finished('c', { encodedDataLength: 1, timestamp: 11 });
  assert.equal(big.setBody(c, 'z'.repeat(capture.CAPTURE_BODY_MAX + 1), false), false, 'a body over 1 MiB is not kept');
  big.setBody(c, 'z'.repeat(capture.CAPTURE_BODY_MAX), false);
  const read = big.body(1);
  assert.equal(read.truncated, true);
  assert.equal(read.body.length, capture.CAPTURE_BODY_READ_MAX);

  // Any body's answer fits vmmd's output cap: base64, and text JSON escapes.
  const bin = capture.captureStore({ bodies: true, bodiesMax: 4 << 20 });
  for (const [k, data, base64] of [['b', Buffer.alloc(capture.CAPTURE_BODY_MAX, 7).toString('base64'), true],
    ['t', '\u0001'.repeat(capture.CAPTURE_BODY_MAX), false]]) {
    const e = sent(bin, k, `https://e.com/${k}`);
    bin.finished(k, { encodedDataLength: 1, timestamp: 11 });
    assert.equal(bin.setBody(e, data, base64), true);
    const out = bin.body(e.seq);
    assert.ok(Buffer.byteLength(JSON.stringify(out)) <= capture.CAPTURE_OUTPUT_MAX, k);
    assert.equal(out.truncated, true);
    assert.ok(out.body.length > 0);
  }

  // A body leaves the budget's list when its request rolls off.
  const rolling = capture.captureStore({ bodies: true, bodiesMax: 1 << 20, requestsMax: 3 });
  for (let i = 0; i < 50; i++) {
    const e = sent(rolling, `r${i}`, `https://e.com/${i}`);
    rolling.finished(`r${i}`, { encodedDataLength: 2, timestamp: 11 });
    rolling.setBody(e, '{}', false);
  }
  assert.deepEqual(rolling.held(), { bodies: 3, bytes: 6 });

  const posted = capture.captureStore({ bodies: true });
  posted.request('p', 'T1', { requestId: 'p', timestamp: 1, wallTime: 1, request: { method: 'POST', url: 'https://e.com/p', postData: 'a=1',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' } } });
  posted.finished('p', { encodedDataLength: 0, timestamp: 2 });
  const har = posted.har().log.entries[0];
  assert.deepEqual(har.request.postData, { mimeType: 'application/x-www-form-urlencoded', text: 'a=1' });
  assert.equal(har.request.bodySize, 3);
});

test('har is HAR 1.2 of finished and failed requests', () => {
  const store = capture.captureStore({ bodies: true });
  const a = sent(store, 'a', 'https://e.com/x?q=1&r=2');
  store.response('a', { type: 'XHR', response: { status: 302, statusText: 'Found', mimeType: 'text/plain', headers: { location: '/y' } } });
  store.finished('a', { encodedDataLength: 5, timestamp: 10.2 });
  store.setBody(a, 'hello', false);
  sent(store, 'b', 'https://e.com/b');
  store.failed('b', { canceled: true, timestamp: 11 });
  sent(store, 'c', 'https://e.com/c');
  const har = store.har();
  assert.equal(har.log.version, '1.2');
  assert.equal(har.log.entries.length, 2, 'a pending request is left out');
  const [x, b] = har.log.entries;
  assert.deepEqual(x.request.queryString, [{ name: 'q', value: '1' }, { name: 'r', value: '2' }]);
  assert.ok(x.request.headers.some((h) => h.name === 'Authorization' && h.value === '[redacted]'));
  assert.deepEqual([x.response.status, x.response.redirectURL, x.response.content.text, x.response.content.size, x.time], [302, '/y', 'hello', 5, 200]);
  assert.equal(x._resourceType, 'xhr');
  assert.deepEqual([b.response.status, b._error], [0, 'canceled']);
});

test('capture reads parse their flags', () => {
  assert.deepEqual(capture.captureArgs(['network', '--max-chars', '4000', '--timeout', '30', '--limit', '20', '--after', '0', '--errors', '--', 'api/']),
    { kind: 'network', timeout: 30, after: 0, urlContains: 'api/', errorsOnly: true, level: 'all', limit: 20 });
  assert.equal(capture.captureArgs(['console', '--level', 'error']).level, 'error');
  assert.equal(capture.captureArgs(['network_body', '--entry', '7']).entry, 7);
  assert.equal(capture.captureArgs(['har', '--path', '/workspace/out/a.har']).path, '/workspace/out/a.har');
  assert.equal(capture.captureArgs(['network', '--limit', '9999']).limit, 500);
  assert.throws(() => capture.captureArgs(['network_body']), /--entry/);
  assert.throws(() => capture.captureArgs(['har', '--path', '/etc/a.har']), /--path/);
  assert.throws(() => capture.captureArgs(['har', '--path', '/workspace/../a.har']), /--path/);
  assert.throws(() => capture.captureArgs(['console', '--level', 'loud']), /--level/);
  assert.throws(() => capture.captureArgs(['network', '--after', '-1']), /non-negative/);
  assert.throws(() => capture.captureArgs(['snapshot']), /kind must be/);
  assert.equal(capture.captureArgs(['network', '--action-id', '00000000-0000-4000-8000-000000000000']).actionId, '00000000-0000-4000-8000-000000000000');
});

test('capture settings and page commands', () => {
  assert.deepEqual(capture.captureSettings({}), { bodies: false, bodiesMax: 16 << 20 });
  assert.deepEqual(capture.captureSettings({ GREGALE_BROWSER_CAPTURE_BODIES: '1', GREGALE_BROWSER_CAPTURE_BODIES_MB: '32' }), { bodies: true, bodiesMax: 32 << 20 });
  assert.equal(capture.captureSettings({ GREGALE_BROWSER_CAPTURE_BODIES_MB: '9999' }).bodiesMax, 64 << 20);
  assert.deepEqual(capture.capturePageCommands('page', false).map(([m]) => m), ['Network.enable', 'Runtime.enable', 'Log.enable', 'Target.setAutoAttach']);
  assert.deepEqual(capture.capturePageCommands('worker', true).map(([m]) => m), ['Network.enable', 'Runtime.enable']);
  assert.equal(capture.capturePageCommands('page', true)[0][1].maxResourceBufferSize, capture.CAPTURE_BODY_MAX);
  // Chromium buffers bodies within the session's budget.
  assert.deepEqual(capture.capturePageCommands('page', true, 16 << 20)[0][1], { maxTotalBufferSize: 16 << 20, maxResourceBufferSize: 1 << 20 });
  assert.deepEqual(capture.capturePageCommands('iframe', true, 16 << 20)[0][1], { maxTotalBufferSize: 4 << 20, maxResourceBufferSize: 1 << 20 });
  assert.deepEqual(capture.capturePageCommands('worker', true, 2 << 20)[0][1], { maxTotalBufferSize: 1 << 20, maxResourceBufferSize: 1 << 20 });
  assert.deepEqual(capture.capturePageCommands('page', false, 16 << 20)[0][1], {});
});

test('a capture socket that cannot be served leaves start running', async () => {
  const logged = [];
  const server = capture.captureServer(capture.captureStore(), join(tmpdir(), 'gb-no-such-dir', 'x', 'capture.sock'), (m) => logged.push(m));
  await new Promise((r) => setTimeout(r, 50));
  assert.equal(server.listening, false);
  assert.match(logged.join(''), /network capture reads are off/);
});

test('watchCapture feeds flattened page events, keyed by session, and fetches bodies', async () => {
  const listeners = new Map();
  const sends = [];
  const cdp = {
    on: (m, fn) => listeners.set(m, fn),
    send: async (method, params, sessionId) => {
      sends.push([method, params, sessionId]);
      return { body: 'ok', base64Encoded: false };
    },
  };
  const store = capture.captureStore({ bodies: true });
  capture.watchCapture(cdp, new Map([['S1', 'PAGE1']]), store);
  const req = { method: 'GET', url: 'https://e.com/', headers: {} };
  listeners.get('Network.requestWillBeSent')({ requestId: '1', timestamp: 1, wallTime: 1, request: req }, 'S1');
  listeners.get('Network.requestWillBeSent')({ requestId: '1', timestamp: 1, wallTime: 1, request: req }, 'S2');
  listeners.get('Network.loadingFinished')({ requestId: '1', encodedDataLength: 2, timestamp: 2 }, 'S1');
  listeners.get('Runtime.consoleAPICalled')({ type: 'warning', args: [{ type: 'string', value: 'w' }] }, 'S1');
  await new Promise((r) => setImmediate(r));
  const page = store.networkPage();
  assert.deepEqual(page.entries.map((e) => [e.tab, e.state]), [['', 'pending'], ['PAGE1', 'done']]);
  assert.deepEqual(sends, [['Network.getResponseBody', { requestId: '1' }, 'S1']]);
  assert.equal(store.body(1).body, 'ok');
  assert.equal(store.consolePage().entries[0].tab, 'PAGE1');
});

test('capture reads go over the unix socket, with tab numbers, and har writes a file', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'gb-cap-'));
  const socket = join(dir, 'capture.sock');
  const store = capture.captureStore({ bodies: true });
  const a = sent(store, 'a', 'https://e.com/a');
  store.finished('a', { encodedDataLength: 2, timestamp: 11 });
  store.setBody(a, 'hi', false);
  store.request('b', 'POPUP', { requestId: 'b', timestamp: 1, wallTime: 1, request: { method: 'GET', url: 'https://e.com/b', headers: {} } });
  store.console('T1', { level: 'error', source: 'exception', text: 'x' });
  const server = capture.captureServer(store, socket);
  await new Promise((r) => server.once('listening', r));
  try {
    const tabs = () => ({ order: ['T0', 'T1'], active: 'T1' });
    const net = await capture.captureAct({ kind: 'network', after: 0, limit: 10 }, { socket, tabs });
    assert.deepEqual(net.entries.map((e) => e.tab), [2, undefined]);
    const con = await capture.captureAct({ kind: 'console', after: 0, level: 'error' }, { socket, tabs });
    assert.equal(con.entries[0].tab, 2);
    assert.equal((await capture.captureAct({ kind: 'network_body', entry: 1 }, { socket, tabs })).body, 'hi');
    await assert.rejects(capture.captureAct({ kind: 'network_body', entry: 2 }, { socket, tabs }), /no kept body/);
    const out = join(dir, 'ws', 'sub', 'x.har');
    const har = await capture.captureAct({ kind: 'har', path: out }, { socket, tabs, free: () => 1 << 30 });
    assert.deepEqual([har.path, har.entries], [out, 1]);
    assert.equal(JSON.parse(readFileSync(out, 'utf8')).log.entries[0].response.content.text, 'hi');
    assert.equal(har.bytes, readFileSync(out).length);
    await assert.rejects(capture.captureAct({ kind: 'har', path: join(dir, 'y.har') }, { socket, tabs, free: () => 1 << 20 }), /16 MiB free/);
    assert.deepEqual(readdirSync(dir).filter((f) => f.startsWith('y.har')), [], 'a refused HAR leaves no file');
  } finally {
    server.close();
  }
  await assert.rejects(capture.captureRead('/network', join(dir, 'gone.sock')), /predates network capture/);
});

// ---- JavaScript dialogs (ADR-20261206152828) ----

const fakeTimers = () => {
  const pending = new Map();
  let id = 0;
  return {
    set: (fn, ms) => {
      pending.set(++id, { fn, ms });
      return id;
    },
    clear: (t) => pending.delete(t),
    fire: () => {
      for (const [k, { fn }] of [...pending]) {
        pending.delete(k);
        fn();
      }
    },
    pending,
  };
};

const dialogHarness = (opts = {}) => {
  const answers = [];
  const logged = [];
  let human = false;
  const timers = fakeTimers();
  const store = capture.dialogStore({ humanControl: () => human, log: (e) => logged.push(capture.dialogText(e)), timers, ...opts });
  const send = (tab) => (accept, text) => {
    answers.push([tab, accept, text]);
    return Promise.resolve();
  };
  const tick = () => new Promise((r) => setImmediate(r));
  return { store, answers, logged, timers, send, tick, setHuman: (h) => (human = h) };
};

test('dialog policies answer by type', () => {
  const table = (policy) => ['alert', 'confirm', 'prompt', 'beforeunload'].map((t) => capture.dialogAnswer(policy, t, 'def'));
  assert.deepEqual(table('auto'), [{ accept: true }, { accept: false }, { accept: false }, { accept: true }]);
  assert.deepEqual(table('accept'), [{ accept: true }, { accept: true }, { accept: true, promptText: 'def' }, { accept: true }]);
  assert.deepEqual(table('dismiss'), [{ accept: false }, { accept: false }, { accept: false }, { accept: false }]);
  assert.deepEqual(table('leave'), [null, null, null, null]);
  assert.deepEqual(capture.dialogSettings({}), { policy: 'auto' });
  assert.deepEqual(capture.dialogSettings({ GREGALE_BROWSER_DIALOGS: 'leave' }), { policy: 'leave' });
  assert.deepEqual(capture.dialogSettings({ GREGALE_BROWSER_DIALOGS: 'bogus' }), { policy: 'auto' });
});

test('auto answers at once, logs, and lists what it answered', async () => {
  const h = dialogHarness();
  const e = h.store.opened('T1', { type: 'confirm', message: 'Delete?', url: 'https://e.com/?token=abc' }, h.send('T1'));
  await h.tick();
  assert.deepEqual([e.answer, e.by], ['dismissed', 'policy']);
  assert.deepEqual(h.answers, [['T1', false, undefined]]);
  assert.deepEqual(h.logged, ['confirm "Delete?" → dismissed (policy)']);
  assert.equal(h.store.openOn('T1'), null);
  const list = h.store.list(0);
  assert.equal(list.last, 2, 'opening and answering each move the counter');
  assert.deepEqual(list.entries, [{ type: 'confirm', message: 'Delete?', url: 'https://e.com/?token=[redacted]', answer: 'dismissed', by: 'policy', tab: 'T1' }]);
  assert.deepEqual(h.store.list(2).entries, []);
});

test('leave keeps a dialog open until an action answers it', async () => {
  const h = dialogHarness({ policy: 'leave' });
  h.store.opened('T1', { type: 'prompt', message: 'Name?', defaultPrompt: 'x' }, h.send('T1'));
  await h.tick();
  assert.deepEqual(h.answers, []);
  assert.equal(h.store.openOn('T1').default_prompt, 'x');
  const r = h.store.arm('T1', true, 'Ada');
  await h.tick();
  assert.deepEqual([r.answered.answer, r.answered.by], ['accepted', 'action']);
  assert.deepEqual(h.answers, [['T1', true, 'Ada']]);
  assert.deepEqual(h.logged, ['prompt "Name?" → open', 'prompt "Name?" → accepted (action)']);
  h.store.released();
  assert.equal(h.answers.length, 1, 'leave never answers on release');
});

test('an armed answer takes the tab\'s next dialog only', async () => {
  const h = dialogHarness();
  assert.deepEqual(h.store.arm('T1', true), { answered: null });
  h.store.opened('T2', { type: 'confirm', message: 'other tab' }, h.send('T2'));
  h.store.opened('T1', { type: 'confirm', message: 'a' }, h.send('T1'));
  h.store.opened('T1', { type: 'confirm', message: 'b' }, h.send('T1'));
  await h.tick();
  assert.deepEqual(h.answers, [['T2', false, undefined], ['T1', true, undefined], ['T1', false, undefined]]);
  h.store.arm('T1', true);
  h.store.disarm('T1');
  h.store.opened('T1', { type: 'confirm', message: 'c' }, h.send('T1'));
  await h.tick();
  assert.deepEqual(h.answers.at(-1), ['T1', false, undefined]);
});

test('a person in control answers; the policy resumes on release', async () => {
  const h = dialogHarness();
  const changes = [];
  h.store.subscribe(() => changes.push(h.store.openOn('T1')?.message ?? null));
  h.setHuman(true);
  h.store.opened('T1', { type: 'confirm', message: 'one' }, h.send('T1'));
  await h.tick();
  assert.deepEqual(h.answers, []);
  assert.equal(h.store.answer('T1', true, undefined, 'person').by, 'person');
  h.store.opened('T1', { type: 'alert', message: 'two' }, h.send('T1'));
  h.setHuman(false);
  h.store.released();
  await h.tick();
  assert.deepEqual(h.answers, [['T1', true, undefined], ['T1', true, undefined]]);
  assert.equal(h.logged.at(-1), 'alert "two" → accepted (policy)');
  assert.deepEqual(changes, ['one', null, 'two', null]);
});

test('a client context gets a grace to answer its own dialogs', async () => {
  const h = dialogHarness();
  h.store.opened('C1', { type: 'confirm', message: 'theirs' }, h.send('C1'), { client: true });
  assert.deepEqual(h.answers, []);
  h.store.closed('C1', { result: true });
  assert.equal(h.timers.pending.size, 0);
  assert.equal(h.logged.at(-1), 'confirm "theirs" → accepted (client)');
  h.store.opened('C1', { type: 'confirm', message: 'ignored' }, h.send('C1'), { client: true });
  h.timers.fire();
  await h.tick();
  assert.deepEqual(h.answers, [['C1', false, undefined]]);
});

test('the dialog log keeps the last ones; gone and reset forget open dialogs', () => {
  const h = dialogHarness({ policy: 'leave', max: 2 });
  for (const m of ['a', 'b', 'c']) {
    h.store.opened('T1', { type: 'alert', message: m }, h.send('T1'));
  }
  assert.deepEqual(h.store.list(0).entries.map((e) => e.message), ['b', 'c']);
  assert.equal(h.store.list(0).last, 3);
  h.store.gone('T1');
  assert.equal(h.store.openOn('T1'), null);
  h.store.opened('T2', { type: 'alert', message: 'd' }, h.send('T2'));
  h.store.reset();
  assert.equal(h.store.openOn('T2'), null);
  const long = 'x'.repeat(10_000);
  h.store.opened('T3', { type: 'alert', message: long }, h.send('T3'));
  assert.ok(h.store.openOn('T3').message.length < long.length);
});

test('watchDialogs answers through the dialog\'s own CDP session', async () => {
  const listeners = new Map();
  const sends = [];
  const cdp = { on: (m, fn) => listeners.set(m, fn), send: async (...a) => sends.push(a) };
  const store = capture.dialogStore({ policy: 'accept' });
  capture.watchDialogs(cdp, new Map([['S1', 'T1'], ['S2', 'C1']]), store, (s) => s === 'S2');
  listeners.get('Page.javascriptDialogOpening')({ type: 'prompt', message: 'q', defaultPrompt: 'd' }, 'S1');
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(sends, [['Page.handleJavaScriptDialog', { accept: true, promptText: 'd' }, 'S1']]);
  listeners.get('Page.javascriptDialogOpening')({ type: 'alert', message: 'x' }, 'S2');
  assert.equal(store.openOn('C1').message, 'x', 'a client context waits out its grace');
  listeners.get('Page.javascriptDialogClosed')({ result: false }, 'S2');
  assert.equal(store.openOn('C1'), null);
  store.reset();
});

test('a dialog answered after it opened is listed again', () => {
  const store = capture.dialogStore({ policy: 'leave' });
  store.opened('T1', { type: 'prompt', message: 'Name?' }, () => {});
  const since = store.list().last;
  assert.deepEqual(store.list(since).entries, []);
  store.arm('T1', true, 'Ada');
  const seen = store.list(since).entries;
  assert.equal(seen.length, 1);
  assert.equal(seen[0].answer, 'accepted');
  assert.equal(seen[0].by, 'action');
});

test('a tab keeps each of its open dialogs until each is answered', () => {
  const sent = [];
  const store = capture.dialogStore({ policy: 'leave' });
  store.opened('T1', { type: 'alert', message: 'page' }, (a) => sent.push(['page', a]), { key: 'S1' });
  store.opened('T1', { type: 'confirm', message: 'frame' }, (a) => sent.push(['frame', a]), { key: 'S2' });
  assert.equal(store.openOn('T1').message, 'page', 'the oldest is answered first');
  store.closed('T1', { result: true }, 'S2');
  assert.equal(store.openOn('T1').message, 'page', "the frame's close leaves the page's dialog open");
  store.arm('T1', true);
  assert.equal(store.openOn('T1'), null);
  store.opened('T2', { type: 'alert', message: 'a' }, () => {}, { key: 'S3' });
  store.opened('T2', { type: 'alert', message: 'b' }, () => {}, { key: 'S3' });
  assert.equal(store.openOn('T2').message, 'b', "a session's new dialog replaces one whose close went unheard");
  store.released();
});

test('disarm says whether an answer was still armed', () => {
  const store = capture.dialogStore({ policy: 'leave' });
  store.arm('T1', true);
  assert.equal(store.disarm('T1'), true);
  assert.equal(store.disarm('T1'), false);
});

test('the dialog that stopped an action is reported once', () => {
  const open = { type: 'prompt', message: 'Name?', answer: 'open', tab: 1 };
  const seen = [{ type: 'alert', message: 'hi', answer: 'accepted', by: 'policy', tab: 1 }, { ...open }];
  assert.deepEqual(capture.reportedDialogs(seen, open), [seen[0]]);
  assert.deepEqual(capture.reportedDialogs(seen, undefined), seen);
});

test('dialog routes go over the capture socket', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'gb-dlg-'));
  const socket = join(dir, 'capture.sock');
  const answers = [];
  const dialogs = capture.dialogStore({ policy: 'leave' });
  const server = capture.captureServer(capture.captureStore(), socket, undefined, dialogs);
  await new Promise((r) => server.once('listening', r));
  try {
    const c = capture.dialogClient(socket);
    assert.equal(await c.last(), 0);
    dialogs.opened('T1', { type: 'prompt', message: 'Name?' }, async (a, t) => answers.push([a, t]));
    assert.equal((await c.open('T1')).message, 'Name?');
    assert.equal(await c.open('T2'), null);
    const answered = await c.arm('T1', true, 'Ada & Bob');
    assert.deepEqual([answered.answer, answered.by], ['accepted', 'action']);
    await new Promise((r) => setImmediate(r));
    assert.deepEqual(answers, [[true, 'Ada & Bob']]);
    assert.equal(await c.arm('T1', false), null);
    await c.disarm('T1');
    assert.deepEqual((await c.since(0)).map((e) => e.answer), ['accepted']);
    await assert.rejects(c.arm('T1', true, 'x'.repeat(1001)), /at most 1000/);
    // The capture reads still work beside the dialog routes.
    assert.deepEqual((await capture.captureRead('/console?after=0', socket)).entries, []);
  } finally {
    server.close();
  }
});

test('act takes --dialog and its text', () => {
  const b64 = Buffer.from('Ada -- Lovelace').toString('base64');
  assert.deepEqual(actArgs(['click', '--ref', '3', '--dialog', 'accept', '--dialog-text-b64', b64]).dialog, { accept: true, text: 'Ada -- Lovelace' });
  assert.deepEqual(actArgs(['snapshot', '--dialog', 'dismiss']).dialog, { accept: false });
  assert.equal(actArgs(['snapshot']).dialog, undefined);
  assert.throws(() => actArgs(['snapshot', '--dialog', 'maybe']), /accept or dismiss/);
  assert.throws(() => actArgs(['snapshot', '--dialog', 'dismiss', '--dialog-text-b64', b64]), /goes with --dialog accept/);
  assert.throws(() => actArgs(['snapshot', '--dialog-text-b64', '!!']), /base64/);
  assert.throws(() => actArgs(['snapshot', '--dialog', 'accept', '--dialog-text-b64', Buffer.from('x'.repeat(1001)).toString('base64')]), /at most 1000/);
  assert.throws(() => actArgs(['mcp', '--tool', 'browser_snapshot', '--dialog', 'accept', '--', '{}']), /takes no --dialog/);
});

test('a blocked tab\'s dialog names its tab number', () => {
  const state = { order: ['T0', 'T1'], active: 'T1' };
  assert.equal(capture.dialogOnTab({ type: 'alert', tab: 'T1' }, state).tab, 2);
  assert.equal(capture.dialogOnTab({ type: 'alert', tab: 'X' }, state).tab, undefined);
});

test('the live page\'s script parses', async () => {
  const { LIVE_PAGE } = capture;
  const script = LIVE_PAGE.slice(LIVE_PAGE.indexOf('<script>') + 8, LIVE_PAGE.indexOf('</script>'));
  const vm = await import('node:vm');
  assert.doesNotThrow(() => new vm.Script(script));
  assert.match(LIVE_PAGE, /id="dialog"/);
});

// ---- Storage state (ADR-20261206194509) ------------------------------------

test('storage_state act flags', () => {
  assert.deepEqual(capture.storageStateArgs(['storage_state_import', '--path', '/workspace/s.json', '--remove']),
    { kind: 'storage_state_import', timeout: 30, remove: true, path: '/workspace/s.json' });
  assert.deepEqual(capture.storageStateArgs(['storage_state_export']), { kind: 'storage_state_export', timeout: 30, remove: false });
  assert.throws(() => capture.storageStateArgs(['storage_state_import']), /missing --path/);
  assert.throws(() => capture.storageStateArgs(['storage_state_export', '--remove']), /goes with storage_state_import/);
  assert.throws(() => capture.storageStateArgs(['storage_state_export', '--path', '/etc/passwd']), /under \/workspace/);
  assert.throws(() => capture.storageStateArgs(['storage_state_export', '--path', '/workspace/../x']), /under \/workspace/);
});

test('a storageState file reads into CDP cookies and localStorage per origin', () => {
  const now = Date.UTC(2026, 11, 6);
  const later = now / 1000 + 3600;
  const state = capture.parseStorageState(JSON.stringify({
    cookies: [
      { name: 'sid', value: 'v', domain: '.e.com', path: '/', expires: later, httpOnly: true, secure: true, sameSite: 'Lax' },
      { name: 'session', value: 's', domain: 'app.e.com', path: '/', expires: -1, httpOnly: false, secure: false, sameSite: 'None' },
      { name: 'old', value: 'x', domain: 'e.com', path: '/', expires: now / 1000 - 1 },
      { name: 'bad', value: 'x' },
    ],
    origins: [{ origin: 'https://app.e.com', localStorage: [{ name: 'token', value: 't' }] },
      { origin: 'https://app.e.com/', localStorage: [{ name: 'more', value: 'm' }] }],
    indexedDB: [],
  }), now);
  assert.deepEqual(state.cookies, [
    { name: 'sid', value: 'v', domain: '.e.com', path: '/', secure: true, httpOnly: true, sameSite: 'Lax', expires: later },
    { name: 'session', value: 's', domain: 'app.e.com', path: '/', secure: false, httpOnly: false, sameSite: 'None' }]);
  assert.equal(state.skipped, 2, 'expired and malformed cookies are skipped');
  assert.deepEqual(state.origins, [{ origin: 'https://app.e.com', items: [['token', 't'], ['more', 'm']] }]);
  assert.throws(() => capture.parseStorageState('nope'), /not JSON/);
  assert.throws(() => capture.parseStorageState('[]'), /storageState object/);
  assert.throws(() => capture.parseStorageState(JSON.stringify({ origins: [{ origin: 'file:///x', localStorage: [] }] })), /http\(s\) origin/);
  assert.throws(() => capture.parseStorageState(JSON.stringify({ cookies: new Array(capture.STORAGE_STATE_COOKIES_MAX + 1).fill({}) })), /at most 3000/);
  assert.throws(() => capture.parseStorageState('x'.repeat(capture.STORAGE_STATE_MAX_BYTES + 1)), /over 4 MiB/);
  // A default port is the same origin; a path is not an origin.
  assert.deepEqual(capture.parseStorageState(JSON.stringify({ origins: [{ origin: 'https://e.com:443', localStorage: [] }] })).origins,
    [{ origin: 'https://e.com', items: [] }]);
  assert.throws(() => capture.parseStorageState(JSON.stringify({ origins: [{ origin: 'https://e.com/app', localStorage: [] }] })), /http\(s\) origin/);
});

test('a storage state action stops its per-origin work before its timeout', () => {
  assert.equal(capture.storageStateDeadline(30, 1000), 1000 + 30_000 - capture.STORAGE_STATE_MARGIN_MS);
  assert.equal(capture.storageStateDeadline(2, 1000), 2000, 'a short timeout still gets a second');
});

test('an export writes cookies as Playwright does and reads the origins it saw', () => {
  assert.deepEqual(capture.storageStateCookie({ name: 'a', value: 'b', domain: '.e.com', path: '/', expires: -1, session: true,
    httpOnly: true, secure: true, sameSite: 'Strict', size: 2, priority: 'Medium' }),
  { name: 'a', value: 'b', domain: '.e.com', path: '/', expires: -1, httpOnly: true, secure: true, sameSite: 'Strict' });
  assert.equal(capture.storageStateCookie({ name: 'a', value: 'b', domain: 'e.com', expires: 99, session: false }).sameSite, 'Lax');
  assert.deepEqual(capture.exportOrigins(['https://app.e.com', 'about:blank', 'http://x.test:8080'], [{ domain: '.e.com' }, { domain: 'app.e.com' }]),
    ['https://app.e.com', 'http://x.test:8080', 'https://e.com']);
  assert.equal(capture.exportOrigins(['https://a.com', 'https://b.com'], [], 1).length, 1);
});

test('the capture remembers visited origins and leaves the storage state tab out', async () => {
  const store = capture.captureStore();
  store.visit('https://a.com/x');
  store.visit('https://b.com/');
  store.visit('https://a.com/y');
  store.visit('chrome://newtab/');
  store.visit('https://c.com' + capture.STORAGE_STATE_PAGE);
  assert.deepEqual(store.origins(), ['https://a.com', 'https://b.com']);
  store.request('k', 'T1', { requestId: 'k', timestamp: 1, wallTime: 1,
    request: { method: 'GET', url: 'https://c.com' + capture.STORAGE_STATE_PAGE, headers: {} } });
  assert.equal(store.networkPage().entries.length, 0);
  const dir = mkdtempSync(join(tmpdir(), 'gb-ss-'));
  const socket = join(dir, 'capture.sock');
  const server = capture.captureServer(store, socket);
  await new Promise((r) => server.once('listening', r));
  try {
    assert.deepEqual(await capture.captureRead('/origins', socket), { origins: ['https://a.com', 'https://b.com'] });
  } finally {
    server.close();
  }
});

// ADR-20261208174206 §5: the browser trusts the session's broker CA by its
// key hash when egress_trust wrote one, and adds nothing otherwise.
test('egressTrustArgs trusts the broker CA only when its hash is there', async () => {
  const { egressTrustArgs } = await import('./gregale-browser.mjs');
  const dir = mkdtempSync(join(tmpdir(), 'egress-'));
  const hash = 'n4bQgYhMfWWaL+qgxVrQFaO/TxsrC4Is0V1sFbDwCgg=';
  writeFileSync(join(dir, 'ok.spki'), hash + '\n');
  writeFileSync(join(dir, 'bad.spki'), 'x --evil-flag\n');
  assert.deepEqual(egressTrustArgs(join(dir, 'ok.spki')), [`--ignore-certificate-errors-spki-list=${hash}`]);
  assert.deepEqual(egressTrustArgs(join(dir, 'bad.spki')), []);
  assert.deepEqual(egressTrustArgs(join(dir, 'missing.spki')), []);
});

// ADR-20261208072512 §1: a full-page screenshot.
test('act takes --full-page with a screenshot, not on mcp', () => {
  const shot = '/workspace/.gregale-screenshot-11111111-2222-3333-4444-555555555555.jpg';
  assert.equal(actArgs(['snapshot', '--screenshot', shot, '--full-page']).fullPage, true);
  assert.throws(() => actArgs(['snapshot', '--full-page']), /goes with --screenshot/);
  assert.throws(() => actArgs(['mcp', '--tool', 'browser_take_screenshot', '--screenshot', shot, '--full-page', '--', '{}']),
    /goes with --screenshot/);
});

test('a full-page screenshot captures the content size, one pixel per CSS pixel, within the cap', () => {
  const p = capture.fullPageParams({ width: 1280, height: 5000.4 }, 2, 55);
  assert.deepEqual(p.params, { format: 'jpeg', quality: 55, captureBeyondViewport: true,
    clip: { x: 0, y: 0, width: 1280, height: 5001, scale: 0.5 } });
  assert.equal(p.clipped, false);
  const tall = capture.fullPageParams({ width: 1280, height: 40_000 }, 1, 70);
  assert.equal(tall.params.clip.height, capture.FULL_PAGE_MAX_PX);
  assert.equal(tall.params.clip.scale, 1);
  assert.equal(tall.clipped, true);
  // Chromium renders at device pixels: at dpr 3 a side is at most a third
  // of the cap in CSS pixels.
  const phone = capture.fullPageParams({ width: 390, height: 10_000 }, 3, 70);
  assert.equal(phone.params.clip.height, Math.floor(capture.FULL_PAGE_MAX_PX / 3));
  assert.equal(phone.params.clip.width, 390);
  assert.equal(phone.clipped, true);
  assert.equal(capture.fullPageParams({ width: 390, height: 5000 }, 3, 70).clipped, false);
  assert.deepEqual(capture.FULL_PAGE_QUALITIES, [70, 55, 40]);
});

// watchLocale and act against a real Chromium, each on its own DevTools
// session as in a sandbox: on a single one captures have another scale.
// Skipped where there is no Chromium.
const CHROME = [process.env.GREGALE_BROWSER_CHROMIUM, '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'].find((p) => p && existsSync(p));

function jpegSize(b) {
  for (let i = 2; i < b.length; i += 2 + b.readUInt16BE(i + 2)) {
    if (b[i + 1] >= 0xc0 && b[i + 1] <= 0xc3) {
      return `${b.readUInt16BE(i + 7)}x${b.readUInt16BE(i + 5)}`;
    }
  }
  return 'no frame';
}

for (const scale of [3, 1]) {
  test(`phone screenshots at scale ${scale} are one pixel per CSS pixel and keep the device`, { skip: !CHROME && 'no Chromium here', timeout: 60_000 },
    (t) => phoneScreenshots(t, scale));
}

async function phoneScreenshots(t, scale) {
  const profile = mkdtempSync(join(tmpdir(), 'gb-shot-'));
  const meta = '<meta name=viewport content="width=device-width,initial-scale=1">';
  const web = http.createServer((req, res) => {
    res.setHeader('content-type', 'text/html');
    res.end(`<!doctype html><title>t</title>${req.url === '/phone' ? meta : ''}<body style="margin:0"><div style="height:3000px">x</div>`);
  });
  await new Promise((r) => web.listen(0, '127.0.0.1', r));
  const children = [];
  const run = (cmd, args, opts) => {
    const child = spawn(cmd, args, opts);
    children.push({ child, exited: new Promise((r) => child.once('exit', r)) });
  };
  t.after(async () => {
    for (const { child, exited } of children) {
      child.kill('SIGKILL');
      await exited;
    }
    web.close();
    rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  });
  const until = async (f) => {
    for (;;) {
      const v = await f();
      if (v) {
        return v;
      }
      await new Promise((r) => setTimeout(r, 100));
    }
  };
  run(CHROME, ['--headless=new', '--no-sandbox', '--no-first-run', '--disable-gpu', '--remote-debugging-port=0', `--user-data-dir=${profile}`, 'about:blank'],
    { stdio: 'ignore' });
  const portFile = join(profile, 'DevToolsActivePort');
  const port = await until(() => existsSync(portFile) && Number(readFileSync(portFile, 'utf8').split('\n')[0]));
  // start's side, in its own process: the watcher never ends.
  run(process.execPath, ['--input-type=module', '-e', `
    const gb = await import(${JSON.stringify(new URL('./gregale-browser.mjs', import.meta.url).href)});
    const shots = gb.deviceShots();
    gb.captureServer(gb.captureStore(), gb.captureSocket(), undefined, null, null, undefined, shots);
    await gb.watchLocale(${port}, { viewport: { width: 393, height: 852, scale: ${scale}, mobile: true } }, undefined, undefined, undefined, shots);`],
  { stdio: ['ignore', 'ignore', 'inherit'] });
  const target = await until(async () => (await (await fetch(`http://127.0.0.1:${port}/json/list`)).json()).find((x) => x.type === 'page'));
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  t.after(() => ws.close());
  const cdp = capture.cdpSession(ws);
  const page = async () => (await cdp.send('Runtime.evaluate', { expression: '`${innerWidth}@${devicePixelRatio}`', returnByValue: true })).result.value;
  const file = join(profile, 'shot.jpg');
  const shot = async (...flags) => {
    const args = actArgs(['snapshot', '--screenshot', '/workspace/.gregale-screenshot-11111111-2222-3333-4444-555555555555.jpg', ...flags]);
    rmSync(file, { force: true });
    await capture.actOn(port, { ...args, screenshot: file });
    return jpegSize(readFileSync(file));
  };
  for (const [path, width, full] of [['/phone', 393, '393x3000'], ['/wide', 980, '980x3000']]) {
    await cdp.send('Page.navigate', { url: `http://127.0.0.1:${web.address().port}${path}` });
    await until(async () => (await page()) === `${width}@${scale}`);
    // Twice: a capture that dropped the device's metrics gives another size
    // the second time.
    for (const round of [1, 2]) {
      assert.equal(await shot(), '393x852', `${path} viewport ${round}`);
      assert.equal(await shot('--full-page'), full, `${path} full page ${round}`);
      assert.equal(await page(), `${width}@${scale}`, `${path} device after ${round}`);
    }
  }
  // With start gone an action still answers, with a screenshot.
  const watcher = children[1];
  watcher.child.kill('SIGKILL');
  await watcher.exited;
  assert.match(await shot('--full-page'), /^\d+x3000$/, 'full page without start');
}

// ADR-20261128180713 §4, card details in pictures: values are drawn as solid
// red blocks, so a covered one leaves only the dots' few red pixels; what
// must stay visible is green.
test('a recording keeps the last of two quick changes', { skip: !CHROME && 'no Chromium here', timeout: 60_000 }, async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'gb-last-'));
  const chrome = spawn(CHROME, ['--headless=new', '--no-sandbox', '--no-first-run', '--disable-gpu', '--remote-debugging-port=0', '--window-size=800,600',
    `--user-data-dir=${join(dir, 'profile')}`, 'about:blank'], { stdio: 'ignore' });
  const exited = new Promise((r) => chrome.once('exit', r));
  t.after(async () => {
    chrome.kill('SIGKILL');
    await exited;
    rmSync(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  });
  const until = async (f, what) => {
    for (const end = Date.now() + 20_000; Date.now() < end;) {
      const v = await f();
      if (v) {
        return v;
      }
      await new Promise((r) => setTimeout(r, 50));
    }
    throw new Error(`timed out: ${what}`);
  };
  const portFile = join(dir, 'profile', 'DevToolsActivePort');
  const port = await until(() => existsSync(portFile) && Number(readFileSync(portFile, 'utf8').split('\n')[0]), 'the port');
  const target = await until(async () => (await (await fetch(`http://127.0.0.1:${port}/json/list`)).json()).find((x) => x.type === 'page'), 'the page');
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  t.after(() => ws.close());
  const cdp = capture.cdpSession(ws);
  const evaluate = async (expression) => (await cdp.send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true })).result.value;
  const area = join(dir, 'rec');
  mkdirSync(area);
  writeFileSync(join(area, 'config.json'), JSON.stringify({ started_at: Date.now(), max_bytes: 50 << 20, fps: 1, segment_ms: 600_000 }));
  const current = join(area, 'current');
  const frames = () => (existsSync(current) ? readdirSync(current).sort() : []);
  capture.recordLoop(area, port);
  await until(() => frames().length > 0, 'a first frame');
  // The second change comes sooner than fps allows after the first, and
  // nothing changes after it.
  await evaluate(`new Promise((done) => { const s = document.documentElement.style; s.background = '#c00';
    setTimeout(() => { s.background = '#00c'; done(); }, 150); })`);
  await until(() => evaluate(`(async () => {
    const b = await createImageBitmap(new Blob([Uint8Array.from(atob('${readFileSync(join(current, frames().at(-1))).toString('base64')}'), (c) => c.charCodeAt(0))]));
    const c = new OffscreenCanvas(9, 9).getContext('2d'); c.drawImage(b, 0, 0);
    const [red, , blue] = c.getImageData(5, 5, 1, 1).data; return red < 60 && blue > 150; })()`), 'the last change in the recording');

  // So does one that stops while the last change is held: the closing
  // segment has it.
  await new Promise((r) => setTimeout(r, 1200));
  await evaluate(`new Promise((done) => { const s = document.documentElement.style; s.background = '#c00';
    setTimeout(() => { s.background = '#0a0'; done(); }, 150); })`);
  await new Promise((r) => setTimeout(r, 100));
  writeFileSync(join(area, 'flush'), '');
  await until(() => !existsSync(join(area, 'flush')), 'the segment closes');
  const segment = join(area, 'segments', readdirSync(join(area, 'segments')).sort().at(-1));
  const last = readdirSync(segment).filter((f) => f.endsWith('.jpg')).sort().at(-1);
  assert.equal(await evaluate(`(async () => {
    const b = await createImageBitmap(new Blob([Uint8Array.from(atob('${readFileSync(join(segment, last)).toString('base64')}'), (c) => c.charCodeAt(0))]));
    const c = new OffscreenCanvas(9, 9).getContext('2d'); c.drawImage(b, 0, 0);
    const [red, green] = c.getImageData(5, 5, 1, 1).data; return red < 60 && green > 120; })()`), true, 'the last change before the stop');
});

test('card details are covered in screenshots, PDFs and recordings', { skip: !CHROME && 'no Chromium here', timeout: 120_000 }, async (t) => {
  const { PAYMENT_FRAME_SITES } = capture;
  PAYMENT_FRAME_SITES.push('*.pay.test');
  const dir = mkdtempSync(join(tmpdir(), 'gb-cards-'));
  const css = '<style>body{margin:0;font:40px monospace}input,select,textarea,div{display:block;font:40px monospace;color:#f00;border:0;width:380px}' +
    '::placeholder{color:#0a0}.ok{color:#0a0}</style>';
  const pages = {
    '/frame': `${css}<input id=n placeholder="████████"><input id=e name=postal><div id=h></div><div id=k></div><script>
      const field = '<input style="font:40px monospace;color:red;border:0">';
      h.attachShadow({ mode: 'open' }).innerHTML = field;
      const closed = k.attachShadow({ mode: 'closed' }); closed.innerHTML = field;
      window.fill = () => { for (const f of [n, e, h.shadowRoot.firstChild, closed.firstChild]) f.value = '████████'; };</script>`,
    '/shop': `${css}<p class=ok>██████</p><iframe src="http://js.pay.test:PORT/frame" style="border:0;width:400px;height:300px"></iframe>`,
    '/hidden': `${css}<p class=ok>██████</p><iframe id=f src="http://js.pay.test:PORT/frame" style="border:0;width:400px;height:300px"></iframe>`,
    '/below': `${css}<div style="height:2500px"></div><iframe src="http://js.pay.test:PORT/frame" style="border:0;width:400px;height:300px"></iframe>`,
    '/checkout': `${css}<input autocomplete=cc-number id=n><select name=expiryMonth id=m><option>██████</select><input id=mail class=ok value="██████">
      <script>const again = () => { const v = n.value; n.outerHTML = '<input autocomplete=cc-number id=n>'; n.value = v; };
      addEventListener('resize', again);
      addEventListener('beforeprint', () => { again(); window.printed = getComputedStyle(n).webkitTextSecurity; });</script>`,
    '/stuck': `${css}<input autocomplete=cc-number id=n value="████████" style="-webkit-text-security:none!important">`,
    '/still': `${css}<input autocomplete=cc-number id=n value="████████">`,
    '/own': `${css}<input autocomplete=cc-number id=n value="████████">`,
  };
  const web = http.createServer((req, res) => {
    res.setHeader('content-type', 'text/html; charset=utf-8');
    res.end(`<!doctype html><title>t</title>${(pages[req.url] || '').replaceAll('PORT', web.address().port)}`);
  });
  await new Promise((r) => web.listen(0, '127.0.0.1', r));
  const chrome = spawn(CHROME, ['--headless=new', '--no-sandbox', '--no-first-run', '--disable-gpu', '--remote-debugging-port=0', '--window-size=800,600',
    '--host-resolver-rules=MAP *.test 127.0.0.1', '--site-per-process', `--user-data-dir=${join(dir, 'profile')}`, 'about:blank'], { stdio: 'ignore' });
  const exited = new Promise((r) => chrome.once('exit', r));
  const control = join(process.env.GREGALE_BROWSER_STATE, 'control.json');
  t.after(async () => {
    PAYMENT_FRAME_SITES.pop();
    rmSync(control, { force: true });
    chrome.kill('SIGKILL');
    await exited;
    web.close();
    rmSync(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  });
  const until = async (f, what, ms = 15_000) => {
    for (const end = Date.now() + ms; Date.now() < end;) {
      const v = await f();
      if (v) {
        return v;
      }
      await new Promise((r) => setTimeout(r, 50));
    }
    throw new Error(`timed out: ${what}`);
  };
  const portFile = join(dir, 'profile', 'DevToolsActivePort');
  const port = await until(() => existsSync(portFile) && Number(readFileSync(portFile, 'utf8').split('\n')[0]), 'the port');
  const list = async () => (await (await fetch(`http://127.0.0.1:${port}/json/list`)).json());
  const target = await until(async () => (await list()).find((x) => x.type === 'page'), 'the page');
  const open = async (url) => {
    const ws = new WebSocket(url);
    await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
    t.after(() => ws.close());
    return capture.cdpSession(ws);
  };
  const cdp = await open(target.webSocketDebuggerUrl);
  // counts is an image's red and green pixels, decoded in a frame-less
  // evaluation of the page itself.
  const counts = async (jpeg) => (await cdp.send('Runtime.evaluate', { awaitPromise: true, returnByValue: true, expression: `(async () => {
    const b = await createImageBitmap(new Blob([Uint8Array.from(atob('${jpeg.toString('base64')}'), (c) => c.charCodeAt(0))]));
    const c = new OffscreenCanvas(b.width, b.height).getContext('2d'); c.drawImage(b, 0, 0);
    const d = c.getImageData(0, 0, b.width, b.height).data; let red = 0, green = 0;
    for (let i = 0; i < d.length; i += 4) { if (d[i] > 180 && d[i + 1] < 90 && d[i + 2] < 90) red++; if (d[i + 1] > 120 && d[i] < 90 && d[i + 2] < 90) green++; }
    return { red, green }; })()` })).result.value;
  const raw = async () => counts(Buffer.from((await cdp.send('Page.captureScreenshot', { format: 'jpeg', quality: 70 })).data, 'base64'));
  const file = join(dir, 'shot.jpg');
  const act = async (...flags) => {
    const args = actArgs(['snapshot', '--screenshot', '/workspace/.gregale-screenshot-11111111-2222-3333-4444-555555555555.jpg', ...flags]);
    rmSync(file, { force: true });
    return capture.actOn(port, { ...args, screenshot: file });
  };
  const goto = async (host, path) => {
    const url = `http://${host}:${web.address().port}${path}`;
    await cdp.send('Page.navigate', { url });
    await until(async () => (await cdp.send('Runtime.evaluate', { returnByValue: true,
      expression: `location.href === '${url}' && document.readyState === 'complete'` })).result.value, url);
  };
  // fill types card details where a person would: in the payment frame, or
  // with frame false in the page.
  const fill = async (frame = true) => {
    const f = frame ? await until(async () => (await list()).find((x) => x.type === 'iframe' && x.url.endsWith('/frame')), 'the frame') : null;
    const in_ = f ? await open(f.webSocketDebuggerUrl) : cdp;
    await in_.send('Runtime.evaluate', { expression: frame ? 'fill()' : "n.value = '████████'" });
    return in_;
  };
  const big = 10_000; // red pixels of uncovered values; dots leave under small
  const small = 6_000;
  const covered = (c, what) => assert.ok(c.red < small, `${what}: ${c.red} red pixels`);

  // An embedded payment frame: every field is covered, the rest stays.
  await goto('shop.test', '/shop');
  await fill();
  assert.ok((await raw()).red > big, 'the values show before');
  await act();
  let c = await counts(readFileSync(file));
  covered(c, 'payment frame');
  assert.ok(c.green > 3_000, `the page around it stays: ${c.green}`);
  assert.ok((await raw()).red > big, 'the values show again after');
  c = await counts(Buffer.from(await capture.mcpCoveredCall(port, async () => (await cdp.send('Page.captureScreenshot', { format: 'jpeg' })).data), 'base64'));
  covered(c, 'Playwright MCP');
  // A tab an alert blocks is in no picture, and stops none.
  const other = await (await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: 'PUT' })).json();
  const blocked = await open(other.webSocketDebuggerUrl);
  await blocked.send('Page.enable');
  blocked.send('Runtime.evaluate', { expression: "alert('hi')" }).catch(() => {});
  await cdp.send('Page.bringToFront');
  c = await counts(Buffer.from(await capture.mcpCoveredCall(port, async () => (await cdp.send('Page.captureScreenshot', { format: 'jpeg' })).data), 'base64'));
  covered(c, 'with a blocked tab');
  await blocked.send('Page.handleJavaScriptDialog', { accept: true });
  await fetch(`http://127.0.0.1:${port}/json/close/${other.id}`);

  // One below the fold, in a full-page capture.
  await goto('shop.test', '/below');
  await fill();
  await act('--full-page');
  covered(await counts(readFileSync(file)), 'below the fold');
  // Typed into while in view, then scrolled away.
  await cdp.send('Runtime.evaluate', { expression: 'scrollTo(0, 9999)' });
  await until(async () => (await raw()).red > big, 'it is in view');
  await cdp.send('Runtime.evaluate', { expression: 'scrollTo(0, 0)' });
  await act('--full-page');
  covered(await counts(readFileSync(file)), 'scrolled away');
  assert.equal((await cdp.send('Runtime.evaluate', { expression: 'scrollY', returnByValue: true })).result.value, 0, 'the page is where it was');

  // A hosted checkout: only card fields are.
  await goto('checkout.pay.test', '/checkout');
  await fill(false);
  const before = await raw();
  await act();
  c = await counts(readFileSync(file));
  covered(c, 'hosted checkout');
  assert.equal(c.green, before.green, 'the email stays');
  await act('--full-page');
  covered(await counts(readFileSync(file)), 'hosted checkout, full page');
  mkdirSync(join(dir, 'out'));
  await capture.printPDF(port, { path: join(dir, 'out', 'p.pdf'), params: { transferMode: 'ReturnAsStream' } }, null);
  assert.equal((await cdp.send('Runtime.evaluate', { expression: 'printed', returnByValue: true })).result.value, 'disc', 'printed with dots');
  assert.equal((await cdp.send('Runtime.evaluate', { expression: 'document.querySelectorAll("[data-gregale-plain]").length + document.adoptedStyleSheets.length', returnByValue: true })).result.value, 0,
    'nothing is left on the page');

  // No picture when they cannot be covered.
  await goto('checkout.pay.test', '/stuck');
  const stuck = await act();
  assert.equal(stuck.screenshot_withheld, true);
  assert.equal(existsSync(file), false);
  assert.ok(stuck.elements.length > 0, 'the snapshot is still answered');
  await assert.rejects(capture.printPDF(port, { path: join(dir, 'out', 'q.pdf'), params: { transferMode: 'ReturnAsStream' } }, null), /could not be covered/);
  assert.equal(await capture.mcpCoveredCall(port, async () => 'ran'), null);

  // A shop's own fields are not touched.
  await goto('shop.test', '/own');
  await act();
  assert.ok((await counts(readFileSync(file))).red > small, "the shop's own field shows");

  // A recording: the person typing sees their input, no frame does.
  await goto('shop.test', '/shop');
  const area = join(dir, 'rec');
  mkdirSync(area);
  writeFileSync(join(area, 'config.json'), JSON.stringify({ started_at: Date.now(), max_bytes: 50 << 20, fps: 2, segment_ms: 600_000 }));
  const frames = () => (existsSync(join(area, 'current')) ? readdirSync(join(area, 'current')) : []);
  capture.recordLoop(area, port);
  await until(() => frames().length > 0, 'a first frame');
  writeFileSync(control, JSON.stringify({ holder: 'person', pid: process.pid }));
  await fill();
  await until(async () => (await raw()).red > big, 'the person sees their input');
  const n = frames().length;
  rmSync(control);
  await until(() => frames().length > n, 'a frame after the hand-back');
  // A change sooner than fps allows after the last frame is not kept.
  await new Promise((r) => setTimeout(r, 1000));
  const m = frames().length;
  await cdp.send('Runtime.evaluate', { expression: "document.body.append('more')" });
  await until(() => frames().length > m, 'another frame');
  const allCovered = async (what) => {
    for (const f of frames()) {
      covered(await counts(readFileSync(join(area, 'current', f))), `${what}, frame ${f}`);
    }
  };
  await allCovered('hand-back');
  // An agent's screenshot leaves the recording's dots on.
  await act();
  covered(await raw(), 'after a screenshot while recording');
  writeFileSync(control, JSON.stringify({ holder: 'person', pid: process.pid }));
  await until(async () => (await raw()).red > big, 'the next person sees it');

  // A frame hidden at the hand-back and shown later.
  await goto('shop.test', '/hidden');
  const inner = await fill();
  const show = (v) => cdp.send('Runtime.evaluate', { expression: `f.style.display = '${v}'` });
  await show('none');
  rmSync(control);
  await new Promise((r) => setTimeout(r, 1500));
  let k = frames().length;
  await show('block');
  await until(() => frames().length > k, 'a frame with it shown');
  await new Promise((r) => setTimeout(r, 1000));
  // Chromium shows a frame's last drawing first. The recorder covers the
  // hidden frame, waits a second for it to draw and starts the screencast
  // again: show it around then, in a renderer as slow as a busy sandbox's.
  await inner.send('Emulation.setCPUThrottlingRate', { rate: 20 });
  for (let i = 0; i < 4; i++) {
    writeFileSync(control, JSON.stringify({ holder: 'person', pid: process.pid }));
    await until(async () => (await raw()).red > big, 'the person sees it again');
    await show('none');
    rmSync(control);
    await until(async () => (await inner.send('Runtime.evaluate', { expression: 'document.adoptedStyleSheets.length', returnByValue: true })).result.value > 0,
      'the hidden frame is covered');
    await new Promise((r) => setTimeout(r, 940 + i * 20));
    await show('block');
    await new Promise((r) => setTimeout(r, 2500));
  }
  await allCovered('shown later');

  // A checkout that loads filled in and then never changes is recorded.
  k = frames().length;
  await goto('checkout.pay.test', '/still');
  await until(() => frames().length > k, 'a frame of the still page');
  await new Promise((r) => setTimeout(r, 1000));
  await allCovered('loads filled in');
  const last = await counts(readFileSync(join(area, 'current', frames().sort().at(-1))));
  assert.ok(last.red > 0 && last.green === 0, 'the last frame is the still page');
});

// The first frame after the dots went on may be the only one a still page
// sends, however soon it comes.
test('a recorder keeps a fresh frame sooner than fps allows', () => {
  const area = mkdtempSync(join(tmpdir(), 'gb-fresh-'));
  writeFileSync(join(area, 'config.json'), JSON.stringify({ started_at: 1000, max_bytes: 1 << 20, fps: 2, segment_ms: 60_000 }));
  let now = 2000;
  const rec = new capture.Recorder(area, { now: () => now, humanControl: () => false });
  const frame = (text, opts) => rec.frame(Buffer.from(text).toString('base64'), opts);
  assert.equal(frame('a'), true);
  now += 100;
  assert.equal(frame('b'), false);
  assert.equal(frame('c', { fresh: true }), true);
});

// ADR-20261128180713 §4: a screenshot's dots are its own, so an earlier
// one's timer never takes off a later one's; late covers are undone.
test('card masks have owners and stop when they are done', async () => {
  const calls = [];
  let hold = null;
  const fake = { send: async (method, params) => {
    if (method === 'DOM.resolveNode') {
      return { object: { objectId: 'o' + params.backendNodeId } };
    }
    calls.push([params.arguments[0].value, params.arguments[1].value, params.arguments.length]);
    if (params.arguments[0].value === 'cover' && hold) {
      await hold;
    }
    return { result: { value: true } };
  } };
  const frames = { payments: async () => [{ contextId: 1, all: true, closed: [7] }] };
  const a = capture.cardMask(fake, frames);
  const b = capture.cardMask(fake, frames);
  assert.equal(await a.cover(), true);
  assert.equal(await b.cover(), true);
  assert.notEqual(calls[0][1], calls[1][1]);
  assert.equal(calls[0][2], 4, 'closed shadow roots go to the script');
  await a.uncover();
  assert.deepEqual(calls.at(-1).slice(0, 2), ['uncover', calls[0][1]]);
  // Out of time: the picture is withheld, and what ran is taken off.
  hold = new Promise(() => {});
  assert.equal(await b.cover(20), null);
  assert.equal(await capture.captureCovered([b], async () => 'picture', Date.now() + 60), null);
  assert.equal(calls.at(-1)[0], 'uncover');
  // Uncovered during the capture: withheld after the last try.
  let tries = 0;
  const bad = { cover: async () => true, check: async () => false, uncover: async () => {} };
  assert.equal(await capture.captureCovered([bad], async () => ++tries, Date.now() + 10_000), null);
  assert.equal(tries, 3);
  // A frame that cannot be read is no reason to cover nothing.
  const broken = capture.cardMask(fake, { payments: async () => { throw new Error('gone'); } });
  assert.equal(await broken.cover(1_000), false);
  assert.equal(await broken.uncoverAll(), false);
});

// ADR-20261128180713 §4: a picture is kept only when the dots had time to
// reach the screen, or the frame without them is shown to be out of it.
test('a picture is kept only with its dots drawn or the frame out of it', async () => {
  let state;
  let inView;
  const asked = [];
  const order = [];
  const fake = { send: async () => {
    order.push('frame');
    return { result: { value: state } };
  } };
  const mask = capture.cardMask(fake, { payments: async () => [{ frameId: 'F', contextId: 1, all: true, closed: [] }],
    inView: async (id, page) => {
      asked.push([id, page]);
      order.push('page');
      if (inView === 'fails') {
        throw new Error('gone');
      }
      return inView;
    } });
  const check = (s, seen, options) => {
    state = { cards: true, covered: true, hidden: false, drawn: 0, ...s };
    inView = seen;
    return mask.check(10_000, 1_000, options);
  };
  assert.equal(await check({}, false), true, 'out of view');
  for (const seen of [true, null, 'fails']) {
    assert.equal(await check({}, seen), false, `not drawn, in view: ${seen}`);
  }
  assert.equal(order[0], 'page', 'a slow frame does not delay the question');
  assert.equal(await check({ drawn: 9_850 }, true), true);
  assert.equal(await check({ drawn: 9_851 }, true), false, 'drawn too late for a screenshot');
  assert.equal(await check({ drawn: 9_001 }, true, { settle: 1_000 }), false, 'drawn too late for a recording');
  assert.equal(await check({ covered: false }, false), false);
  assert.equal(await check({ cards: false }, true), true);
  assert.equal(await check({ hidden: true }, true), true);
  asked.length = 0;
  assert.equal(await check({}, true, { picture: 'print' }), true, 'a print is drawn anew');
  assert.deepEqual(asked, []);
  await check({}, false, { picture: 'page' });
  assert.deepEqual(asked, [['F', true]]);
});

// ADR-20261208072512 §2: page ranges Chromium refuses are refused first.
test('pdf page ranges start at page 1 and never run backwards', () => {
  for (const ok of ['1', '1-3, 5', '7-', ' 2 - 4 ,9']) {
    assert.equal(capture.pdfPageRanges(ok), true, ok);
  }
  for (const bad of ['0', '0-2', '5-3', '1,4-2', '1;2', '', 3]) {
    assert.equal(capture.pdfPageRanges(bad), false, String(bad));
  }
});

// ADR-20261208072512 §2: act pdf.
test('act pdf reads its path and Playwright options into printToPDF params', () => {
  const a = capture.pdfArgs(['pdf', '--path', '/workspace/out/a.pdf', '--timeout', '20', '--', JSON.stringify({
    format: 'A4', landscape: true, print_background: true, scale: 1.5, page_ranges: '1-3, 5',
    margin: { top: '1in', right: '2.54cm', bottom: '25.4mm', left: '96px' }, display_header_footer: true,
    header_template: '<span class=title></span>', footer_template: '<span class=pageNumber></span>', prefer_css_page_size: true,
    outline: true, tagged: true })]);
  assert.equal(a.path, '/workspace/out/a.pdf');
  assert.equal(a.timeout, 20);
  const near = (x, y) => Math.abs(x - y) < 1e-9;
  assert.ok(near(a.params.marginRight, 1) && near(a.params.marginBottom, 1) && a.params.marginTop === 1 && a.params.marginLeft === 1);
  assert.deepEqual({ ...a.params, marginRight: 1, marginBottom: 1 }, { landscape: true, displayHeaderFooter: true, printBackground: true,
    scale: 1.5, paperWidth: 8.27, paperHeight: 11.7, marginTop: 1, marginRight: 1, marginBottom: 1, marginLeft: 1, pageRanges: '1-3,5',
    headerTemplate: '<span class=title></span>', footerTemplate: '<span class=pageNumber></span>', preferCSSPageSize: true,
    generateTaggedPDF: true, generateDocumentOutline: true, transferMode: 'ReturnAsStream' });
  const d = capture.pdfArgs(['pdf']);
  assert.equal(d.path, capture.PDF_DEFAULT_PATH);
  assert.equal(d.params.paperWidth, 8.5);
  assert.equal(d.params.paperHeight, 11);
  assert.equal(capture.pdfArgs(['pdf', '--', '{"width":"816","height":"1056px"}']).params.paperWidth, 8.5);
  assert.throws(() => capture.pdfArgs(['pdf', '--path', '/etc/a.pdf']), /under \/workspace/);
  assert.throws(() => capture.pdfArgs(['pdf', '--path', '/workspace/.gregale-x.pdf']), /under \/workspace/);
  assert.throws(() => capture.pdfArgs(['pdf', '--', '{"format":"B5"}']), /format must be one of/);
  assert.throws(() => capture.pdfArgs(['pdf', '--', '{"width":"8in"}']), /go together/);
  assert.throws(() => capture.pdfArgs(['pdf', '--', '{"scale":3}']), /0.1 to 2/);
  assert.throws(() => capture.pdfArgs(['pdf', '--', '{"page_ranges":"1;2"}']), /page_ranges/);
  assert.throws(() => capture.pdfArgs(['pdf', '--', '{"margin":{"top":"1pt"}}']), /is not a length/);
  assert.throws(() => capture.pdfArgs(['pdf', '--', '[1]']), /JSON object/);
  assert.throws(() => capture.pdfArgs(['pdf', '--', JSON.stringify({ footer_template: 'x'.repeat(capture.PDF_TEMPLATE_MAX_CHARS + 1) })]),
    /at most/);
});

test('a PDF stream is read to its end, refused past the cap, and closed either way', async () => {
  const fake = (chunks) => {
    const sent = [];
    return { sent, send: async (method) => {
      sent.push(method);
      if (method === 'IO.read') {
        const c = chunks.shift();
        return { base64Encoded: true, data: Buffer.from(c).toString('base64'), eof: chunks.length === 0 };
      }
      return {};
    } };
  };
  const ok = fake(['%PDF-', '1.7']);
  assert.equal((await capture.readPDFStream(ok, 's1')).toString(), '%PDF-1.7');
  assert.deepEqual(ok.sent, ['IO.read', 'IO.read', 'IO.close']);
  const big = fake(['12345', '67890']);
  await assert.rejects(capture.readPDFStream(big, 's2', 8), /over/);
  assert.equal(big.sent.at(-1), 'IO.close');
  const dir = mkdtempSync(join(tmpdir(), 'gb-pdf-'));
  capture.writePDF(join(dir, 'sub', 'a.pdf'), Buffer.from('%PDF'));
  assert.equal(readFileSync(join(dir, 'sub', 'a.pdf'), 'utf8'), '%PDF');
  assert.deepEqual(readdirSync(join(dir, 'sub')), ['a.pdf']);
});

// ADR-20261210083758 §2: act extract.
test('act extract reads its selector as base64 and refuses bad flags', () => {
  const sel = Buffer.from('main .price').toString('base64');
  const a = capture.extractArgs(['extract', '--selector-b64', sel, '--timeout', '20', '--max-chars', '4000']);
  assert.deepEqual({ kind: a.kind, selector: a.selector, timeout: a.timeout }, { kind: 'extract', selector: 'main .price', timeout: 20 });
  assert.equal(capture.extractArgs(['extract']).selector, '');
  assert.throws(() => capture.extractArgs(['extract', '--selector-b64', Buffer.from('a\nb').toString('base64')]), /printable/);
  assert.throws(() => capture.extractArgs(['extract', '--selector-b64', Buffer.from('a'.repeat(501)).toString('base64')]), /1 to 500/);
  assert.throws(() => capture.extractArgs(['extract', '--bogus', 'x']), /unknown flag/);
});

// fakeDOM is just enough of a DOM for extractScript.
function fakeDOM(body, { title = 'Shop', href = 'https://shop.example/p/1' } = {}) {
  const all = [];
  const wire = (node, parent) => {
    node.parentElement = parent;
    all.push(node);
    node.children = node.childNodes.filter((c) => c.nodeType === 1);
    for (const c of node.children) wire(c, node);
  };
  wire(body, null);
  const matches = (node, sel) => sel.split(/\s+/).at(-1).split('.').every((part, i) =>
    i === 0 ? part === '' || node.tagName === part.toUpperCase() : (node.attrs.class || '').split(' ').includes(part));
  const document = {
    body, title, baseURI: href,
    querySelector(sel) {
      if (sel.startsWith('label[for=')) {
        const id = /"(.*)"/.exec(sel)[1];
        return all.find((e) => e.tagName === 'LABEL' && e.attrs.for === id) || null;
      }
      if (sel.includes('!')) {
        throw new SyntaxError(`'${sel}' is not a valid selector`);
      }
      return all.find((e) => matches(e, sel)) || null;
    },
    querySelectorAll(sel) {
      if (sel.includes('!')) {
        throw new SyntaxError(`'${sel}' is not a valid selector`);
      }
      return all.filter((e) => matches(e, sel));
    },
  };
  return { document, location: { href }, getComputedStyle: () => ({ display: 'block', visibility: 'visible' }), CSS: { escape: (s) => s }, URL };
}

function el(tag, attrs = {}, ...kids) {
  const e = {
    nodeType: 1, tagName: tag.toUpperCase(), attrs, hidden: attrs.hidden === true, id: attrs.id || '', name: attrs.name || '',
    value: attrs.value, checked: attrs.checked === true,
    childNodes: kids.map((k) => (typeof k === 'string' ? { nodeType: 3, nodeValue: k } : k)),
    getAttribute(n) { return n in attrs ? String(attrs[n]) : null; },
    contains(other) {
      for (let p = other; p; p = p.parentElement) {
        if (p === this) return true;
      }
      return false;
    },
    checkVisibility() { return attrs.style !== 'display:none'; },
    closest(t) {
      for (let p = this; p; p = p.parentElement) {
        if (p.tagName === t.toUpperCase()) return p;
      }
      return null;
    },
    get innerText() { return this.childNodes.map((c) => (c.nodeType === 3 ? c.nodeValue : c.innerText)).join(''); },
    get textContent() { return this.innerText; },
  };
  if (attrs.options) {
    e.selectedOptions = attrs.options.map((o) => ({ textContent: o }));
  }
  return e;
}

const runExtract = (dom, selector, max) => new Function('document', 'location', 'getComputedStyle', 'CSS', 'URL',
  `return ${capture.extractScript(selector, max)};`)(dom.document, dom.location, dom.getComputedStyle, dom.CSS, dom.URL);

test('act extract reads the page as compact Markdown', () => {
  const page = el('body', {},
    el('nav', {}, el('a', { href: '/' }, 'Home')),
    el('main', {},
      el('h1', {}, 'Blue kettle'),
      el('p', {}, 'Price: ', el('strong', {}, '19.99 EUR'), el('br'), 'In stock'),
      el('img', { alt: 'A blue kettle' }),
      el('ul', {}, el('li', {}, '1.7 l'), el('li', {}, 'Steel')),
      el('table', {}, el('tr', {}, el('th', {}, 'Size'), el('th', {}, 'Price')), el('tr', {}, el('td', {}, 'S|M'), el('td', {}, '19.99'))),
      el('label', { for: 'qty' }, 'Quantity'), el('input', { id: 'qty', value: '2' }),
      el('input', { type: 'password', value: 'secret' }),
      el('select', { name: 'color', options: ['Blue'] }),
      el('div', { style: 'display:none' }, 'hidden text'),
      el('script', {}, 'alert(1)'),
      el('a', { href: 'javascript:void(0)' }, 'Buy'),
      el('a', { href: '/reviews' }, 'Reviews')));
  const out = runExtract(fakeDOM(page), '', 100_000);
  assert.equal(out.url, 'https://shop.example/p/1');
  assert.equal(out.title, 'Shop');
  assert.equal(out.truncated, false);
  for (const want of ['[Home](https://shop.example/)', '# Blue kettle', 'Price: 19.99 EUR', 'In stock', '![A blue kettle]', '- 1.7 l',
    '- Steel', '| Size | Price |', '| S/M | 19.99 |', '[Quantity: 2]', '[color: Blue]', '[Reviews](https://shop.example/reviews)']) {
    assert.ok(out.text.includes(want), `missing ${want} in:\n${out.text}`);
  }
  for (const gone of ['hidden text', 'alert(1)', 'secret', 'javascript:']) {
    assert.ok(!out.text.includes(gone), `${gone} leaked into:\n${out.text}`);
  }
  assert.ok(!/\n{3,}/.test(out.text));
});

test('act extract narrows to a selector, says when nothing matches, and cuts long pages', () => {
  const page = el('body', {}, el('p', {}, 'outside'), el('main', {}, el('p', { class: 'price' }, 'inside ', 'x'.repeat(50))));
  const narrowed = runExtract(fakeDOM(page), 'main', 100_000);
  assert.ok(narrowed.text.startsWith('inside') && !narrowed.text.includes('outside'), narrowed.text);
  assert.deepEqual(runExtract(fakeDOM(page), 'article', 100_000), { no_match: true });
  assert.match(runExtract(fakeDOM(page), 'a!b', 100_000).bad_selector, /not a valid selector/);
  const cut = runExtract(fakeDOM(page), '', 20);
  assert.equal(cut.truncated, true);
  assert.ok(cut.text.length <= 20);
  // The selector is data: a quote cannot end its string literal.
  assert.doesNotThrow(() => new Function(capture.extractScript('"]); throw new Error("x"); (["')));
  assert.deepEqual(runExtract(fakeDOM(page), '"]); throw 1; (["', 100_000), { no_match: true });
});

test('act extract reads every match of its selector once, and drops NUL', () => {
  const page = el('body', {},
    el('div', { class: 'item' }, el('h2', {}, 'First'), el('p', { class: 'item' }, 'nested')),
    el('p', {}, 'between'),
    el('div', { class: 'item' }, el('h2', {}, 'Second'), 'a\u0000b'));
  const out = runExtract(fakeDOM(page), '.item', 100_000);
  assert.ok(out.text.includes('## First') && out.text.includes('## Second'), out.text);
  assert.equal(out.text.split('nested').length, 2, out.text);
  assert.ok(!out.text.includes('between') && !out.text.includes('\u0000') && out.text.includes('ab'), out.text);
});

test('extract pages are cut to their byte cap on a character boundary', () => {
  const p = capture.fitExtractBytes({ url: 'u', title: 't', text: 'é'.repeat(10), truncated: false }, 5);
  assert.equal(p.text, 'éé');
  assert.equal(p.truncated, true);
  const same = { url: 'u', title: 't', text: 'ok', truncated: false };
  assert.equal(capture.fitExtractBytes(same, 5), same);
});

test('extract output stays within the action output cap, escapes and all', () => {
  const page = { url: 'u', title: 't', text: '"\n'.repeat(150_000), truncated: false };
  const p = capture.fitExtractOutput(page, 100_000);
  assert.ok(Buffer.byteLength(JSON.stringify(p)) <= 100_000);
  assert.equal(p.truncated, true);
  assert.ok(p.text.length > 10_000);
});

// ---- Request control (ADR-20261214102716) ----------------------------------

const rr = await import('./gregale-browser.mjs');

test('request rule globs match the whole URL', () => {
  const re = rr.ruleGlob('*://api.example.com/v1/**');
  assert.ok(re.test('https://api.example.com/v1/items?x=1'));
  assert.ok(re.test('https://api.example.com/v1/a/b/c'));
  assert.ok(!re.test('https://api.example.com/v2/items'));
  assert.ok(!re.test('https://evil.test/?u=https://api.example.com/v1/'), '* never crosses a /');
  assert.ok(rr.ruleGlob('**/*.png').test('https://cdn.test/img/a.png'));
  assert.ok(!rr.ruleGlob('https://a.test/*.js').test('https://a.test/x/y.js'));
  assert.ok(rr.ruleGlob('https://a.test/p?q=1').test('https://a.test/p?q=1'), '? is literal');
  assert.ok(!rr.ruleGlob('https://a.test/p?q=1').test('https://a.test/pXq=1'));
  assert.ok(!rr.ruleGlob('https://a.test/a.b').test('https://a.test/aXb'), 'a dot is literal');
  assert.equal(rr.ruleGlob(''), null);
});

test('the first matching rule handles a request', () => {
  const rules = rr.compileRules([
    { id: 'api', url: '*://api.test/**', methods: ['POST'], action: 'mock', body: '{}' },
    { id: 'img', resource_types: ['image', 'font'], action: 'block' },
    { id: 'all', url: '**', action: 'modify', set_headers: { 'X-A': '1' } },
  ]);
  assert.equal(rr.matchRule(rules, { url: 'https://api.test/x', resourceType: 'XHR', method: 'POST' }).id, 'api');
  assert.equal(rr.matchRule(rules, { url: 'https://api.test/x', resourceType: 'XHR', method: 'GET' }).id, 'all');
  assert.equal(rr.matchRule(rules, { url: 'https://cdn.test/a.png', resourceType: 'Image', method: 'GET' }).id, 'img');
  assert.equal(rr.matchRule(rr.compileRules([{ id: 'f', resource_types: ['other'], action: 'block' }]),
    { url: 'https://a.test/', resourceType: 'Ping', method: 'POST' }).id, 'f', 'unknown types are other');
  assert.equal(rr.matchRule([], { url: 'https://a.test/', resourceType: 'Document', method: 'GET' }), null);
});

test('modify sets and removes headers case-insensitively', () => {
  const h = rr.modifiedHeaders({ Accept: 'text/html', 'X-Old': 'a', authorization: 'x' },
    { set_headers: { 'x-tenant': 'acme', Authorization: 'Bearer gregale_ph_x' }, remove_headers: ['x-old'] });
  assert.deepEqual(h, [{ name: 'Accept', value: 'text/html' }, { name: 'Authorization', value: 'Bearer gregale_ph_x' }, { name: 'x-tenant', value: 'acme' }]);
});

test('a mock body comes from body, body_base64 or a workspace file', () => {
  const warned = [];
  const [a, b, c, d] = rr.compileRules([
    { id: 'a', url: '*', action: 'mock', body: 'hi' },
    { id: 'b', url: '*', action: 'mock', body_base64: Buffer.from([0, 1]).toString('base64') },
    { id: 'c', url: '*', action: 'mock', body_path: '/workspace/m.json' },
    { id: 'd', url: '*', action: 'mock', body_path: '/workspace/missing.json' },
  ], { read: (p) => { if (p.endsWith('m.json')) { return Buffer.from('{"ok":1}'); } throw new Error('ENOENT'); }, warn: (m) => warned.push(m) });
  assert.equal(Buffer.from(a.mockBody, 'base64').toString(), 'hi');
  assert.deepEqual([...Buffer.from(b.mockBody, 'base64')], [0, 1]);
  assert.equal(Buffer.from(c.mockBody, 'base64').toString(), '{"ok":1}');
  assert.equal(d.mockBody, '');
  assert.match(warned[0], /request rule d: ENOENT; it answers with an empty body/);
});

test('a body_path read is lazy: a file that lands after the rules is served', () => {
  const warned = [];
  let present = false;
  let reads = 0;
  const [m] = rr.compileRules([{ id: 'm', url: '*', action: 'mock', body_path: '/workspace/late.json' }], {
    read: () => { reads++; if (!present) { throw new Error('ENOENT'); } return Buffer.from('late'); }, warn: (w) => warned.push(w) });
  assert.equal(reads, 0, 'compiling reads nothing');
  assert.equal(m.mockBody, '');
  assert.equal(m.mockBody, '');
  assert.equal(warned.length, 1, 'the same failure warns once');
  present = true;
  assert.equal(Buffer.from(m.mockBody, 'base64').toString(), 'late');
  assert.equal(Buffer.from(m.mockBody, 'base64').toString(), 'late');
  assert.equal(reads, 3, 'a read body is kept');
});

test('a resync replaces the rules whatever revision the browser holds', async () => {
  const store = rr.requestRuleStore({ rules: [{ id: 'a', url: '*', action: 'block' }], revision: 5 });
  assert.equal((await store.set([], 2)).revision, 5, 'an older change is ignored');
  const v = await store.set([{ id: 'b', url: '*', action: 'block' }], 2, { resync: true });
  assert.equal(v.revision, 2);
  assert.deepEqual(v.rules.map((r) => r.id), ['b']);
  assert.deepEqual(rr.requestRulesArgs(['request_rules', '--revision', '2', '--rules-b64', Buffer.from('[]').toString('base64'), '--resync']),
    { get: false, revision: 2, rules: [], resync: true });
});

test('a mock answers only hosts egress would let out', async () => {
  let t = 0;
  const asked = [];
  const gate = rr.mockGate({ lookup: async (h) => { asked.push(h); if (h === 'refused.test') { throw new Error('ENOTFOUND'); } }, now: () => t, ttl: 30_000 });
  assert.equal(await gate('http://localhost:3000/x'), true);
  assert.equal(await gate('http://127.0.0.1/x'), true);
  assert.equal(await gate('http://[::1]/x'), true);
  assert.equal(await gate('http://10.0.0.1/x'), false, 'an address is refused');
  assert.equal(await gate('https://ok.test/a'), true);
  assert.equal(await gate('https://refused.test/a'), false);
  assert.equal(await gate('https://ok.test/b'), true);
  assert.deepEqual(asked, ['ok.test', 'refused.test'], 'cached per name');
  t = 31_000;
  await gate('https://ok.test/c');
  assert.deepEqual(asked, ['ok.test', 'refused.test', 'ok.test'], 'the cache expires');
  assert.equal(await gate('not a url'), false);
});

// adr: 20261226130000
test('signed requests carry the signature of their own site, and only where no preflight follows', async () => {
  let t = 0;
  let down = false;
  const asked = [];
  const signer = rr.requestSigner({ now: () => t, warn: () => {}, ask: async (host) => {
    asked.push(host);
    if (down) {
      throw new Error('down');
    }
    return { 'Signature-Agent': '"https://a.test"', 'Signature-Input': `sig1 ${host}`, Signature: 's' };
  } });
  const store = rr.requestRuleStore({ signer, rules: [{ id: 'to', url: '*://old.test/**', action: 'modify', redirect_url: 'https://new.test/' },
    { id: 'no', url: '*://bad.test/**', action: 'block' }] });
  const input = async (url, resourceType = 'Document', headers = {}) => {
    const [m, p] = await store.decide({ requestId: 'r', resourceType, request: { url, method: 'GET', headers } });
    assert.equal(p.requestId, 'r');
    return m === 'Fetch.continueRequest' ? (p.headers || []).find((h) => h.name === 'Signature-Input')?.value : m;
  };
  assert.equal(await input('https://shop.test/a', 'Document', { Accept: '*/*' }), 'sig1 shop.test');
  assert.equal(await input('https://shop.test/b.js', 'Script', { Referer: 'https://shop.test/a' }), 'sig1 shop.test');
  assert.equal(await input('https://shop.test:8443/'), 'sig1 shop.test:8443');
  assert.equal(await input('https://cdn.test/b.js', 'Script', { Referer: 'https://shop.test/a' }), undefined, 'another origin would preflight');
  assert.equal(await input('https://shop.test/b.js', 'Script'), undefined);
  assert.equal(await input('http://shop.test/'), undefined, 'plain http is not signed');
  assert.equal(await input('https://shop.test/', 'Document', { Signature: 'own' }), undefined, 'a request with its own signature keeps it');
  assert.equal(await input('https://old.test/'), 'sig1 new.test', 'the site a rule sends it to');
  assert.equal(await input('https://bad.test/'), 'Fetch.failRequest');
  assert.deepEqual(asked, ['shop.test', 'shop.test:8443', 'new.test'], 'one signature serves a site');
  t = 60_000;
  down = true;
  assert.equal(await input('https://shop.test/'), undefined, 'without a signature the request still goes');
  await input('https://shop.test/');
  assert.equal(asked.length, 4, 'a failed site is not asked for every request');
  t += 10_000;
  down = false;
  assert.equal(await input('https://shop.test/'), 'sig1 shop.test');
});

test('signing pauses requests without any rule, and only when asked for', async () => {
  assert.equal(rr.requestSignerFromEnv({}), null);
  const store = rr.requestRuleStore({ signer: rr.requestSignerFromEnv({ GREGALE_BROWSER_SIGNED_REQUESTS: '1' }) });
  assert.deepEqual(store.pageCommands(), [['Fetch.enable', { patterns: rr.FETCH_PATTERNS }]]);
  const sent = [];
  store.attach('s1', async (m) => sent.push(m));
  await store.set([], 1);
  assert.deepEqual(sent, ['Fetch.enable'], 'clearing the rules keeps signing');
});

test('the rule store decides, counts hits and keeps a newer list', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'gb-rules-'));
  const sent = [];
  const store = rr.requestRuleStore({ rules: [{ id: 'img', resource_types: ['image'], action: 'block' }], dir,
    gate: async (u) => !u.includes('refused') });
  assert.deepEqual(store.pageCommands(), [['Fetch.enable', { patterns: rr.FETCH_PATTERNS }]]);
  store.attach('s1', async (m, p, s) => sent.push([m, s]));
  const paused = (url, resourceType = 'Document', method = 'GET', headers = {}) => ({ requestId: 'r', resourceType, request: { url, method, headers } });
  assert.deepEqual(await store.decide(paused('https://a.test/x.png', 'Image')),
    ['Fetch.failRequest', { requestId: 'r', errorReason: 'BlockedByClient' }, 'img', 'blocked']);
  assert.deepEqual(await store.decide(paused('https://a.test/')), ['Fetch.continueRequest', { requestId: 'r' }, '', '']);

  await store.set([
    { id: 'm', url: '*://api.test/**', action: 'mock', status: 201, headers: { 'Content-Type': 'application/json' }, body: '[]' },
    { id: 'r', url: '*://refused.test/**', action: 'mock' },
    { id: 'h', url: '**', action: 'modify', set_headers: { 'X-T': '1' }, redirect_url: 'https://b.test/' },
  ], 2);
  const [m, p, id, how] = await store.decide(paused('https://api.test/v1'));
  assert.deepEqual([m, id, how, p.responseCode, p.responseHeaders, Buffer.from(p.body, 'base64').toString()],
    ['Fetch.fulfillRequest', 'm', 'mocked', 201, [{ name: 'Content-Type', value: 'application/json' }], '[]']);
  assert.deepEqual((await store.decide(paused('https://refused.test/'))).slice(1),
    [{ requestId: 'r', errorReason: 'NameNotResolved' }, 'r', 'mock_refused']);
  assert.deepEqual(await store.decide(paused('https://c.test/', 'Document', 'GET', { A: 'b' })),
    ['Fetch.continueRequest', { requestId: 'r', headers: [{ name: 'A', value: 'b' }, { name: 'X-T', value: '1' }], url: 'https://b.test/' }, 'h', 'modified']);
  assert.deepEqual(store.view().hits, [{ id: 'm', hits: 1 }, { id: 'r', hits: 1 }, { id: 'h', hits: 1 }]);
  assert.equal((await store.set([], 1)).revision, 2, 'an older revision is ignored');
  assert.equal(store.view().rules.length, 3);

  const again = rr.requestRuleStore({ rules: [], dir });
  assert.equal(again.revision, 2, 'a restarted start keeps the list');
  assert.equal(again.view().rules[0].id, 'm');

  await store.set([], 3);
  assert.equal(store.active, false);
  assert.deepEqual(store.pageCommands(), []);
  assert.deepEqual(sent, [['Fetch.enable', 's1'], ['Fetch.disable', 's1']], 'live sessions follow the list');
});

test('a paused request is let go when the rules never answer', async () => {
  const handlers = {};
  const sent = [];
  const cdp = { on: (e, f) => { handlers[e] = f; }, send: async (m, p, s) => { sent.push([m, p.requestId, s]); } };
  const marks = [];
  rr.watchRequestRules(cdp, { decide: async () => ['Fetch.failRequest', { requestId: 'x', errorReason: 'BlockedByClient' }, 'b', 'blocked'] },
    { handled: (k, id, how) => marks.push([k, id, how]) });
  handlers['Fetch.requestPaused']({ requestId: 'x', networkId: 'n1' }, 's');
  await new Promise((r) => setTimeout(r, 10));
  assert.deepEqual(sent, [['Fetch.failRequest', 'x', 's']]);
  assert.deepEqual(marks, [['s:n1', 'b', 'blocked']]);
  sent.length = 0;
  rr.watchRequestRules(cdp, { decide: async () => { throw new Error('boom'); } }, null);
  handlers['Fetch.requestPaused']({ requestId: 'y' }, 's');
  await new Promise((r) => setTimeout(r, 10));
  assert.deepEqual(sent, [['Fetch.continueRequest', 'y', 's']]);
});

test('capture marks requests a rule handled, before or after they are logged', () => {
  const store = rr.captureStore();
  store.handled('s:1', 'img', 'blocked');
  store.request('s:1', 't', { request: { url: 'https://a.test/a.png', method: 'GET', headers: {} }, timestamp: 1 });
  store.request('s:2', 't', { request: { url: 'https://a.test/api', method: 'GET', headers: {} }, timestamp: 1 });
  store.handled('s:2', 'm', 'mocked');
  const entries = store.networkPage({ after: 0 }).entries;
  assert.deepEqual(entries.map((e) => [e.rule, e.handled]), [['img', 'blocked'], ['m', 'mocked']]);
});

test('act request_rules reads its flags', () => {
  const b64 = Buffer.from(JSON.stringify([{ id: 'a', url: '*', action: 'block' }])).toString('base64');
  assert.deepEqual(rr.requestRulesArgs(['request_rules', '--revision', '4', '--rules-b64', b64, '--action-id', 'x']),
    { get: false, revision: 4, rules: [{ id: 'a', url: '*', action: 'block' }], resync: false });
  assert.equal(rr.requestRulesArgs(['request_rules', '--get']).get, true);
  assert.throws(() => rr.requestRulesArgs(['request_rules', '--revision', '0', '--rules-b64', b64]), /--revision N/);
  assert.throws(() => rr.requestRulesArgs(['request_rules', '--rules-b64', Buffer.from('{}').toString('base64'), '--revision', '1']), /JSON list/);
  assert.throws(() => rr.requestRulesArgs(['request_rules', '--nope']), /unknown flag/);
});

test('the environment gives the rules and the revision they start at', () => {
  const env = (v) => ({ [rr.REQUEST_RULES_ENV]: Buffer.from(JSON.stringify(v)).toString('base64') });
  const rules = [{ id: 'ads', url: '**/ads/**', action: 'block' }];
  assert.deepEqual(rr.requestRulesFromEnv(env({ revision: 4, rules })), { rules, revision: 4 });
  assert.deepEqual(rr.requestRulesFromEnv({}), { rules: [], revision: 0 });
  // A bare list carries no revision, so it is refused.
  assert.deepEqual(rr.requestRulesFromEnv(env(rules)), { rules: [], revision: 0 });
  assert.deepEqual(rr.requestRulesFromEnv({ [rr.REQUEST_RULES_ENV]: 'not base64 json' }), { rules: [], revision: 0 });
  const store = rr.requestRuleStore({ ...rr.requestRulesFromEnv(env({ revision: 4, rules })) });
  return store.set([], 3).then((v) => assert.equal(v.revision, 4, 'an older live change does not replace the start rules'));
});

test('the capture socket gets and sets request rules', async () => {
  const socket = join(mkdtempSync(join(tmpdir(), 'gb-rsock-')), 'capture.sock');
  const rules = rr.requestRuleStore({ rules: [] });
  const server = rr.captureServer(rr.captureStore(), socket, undefined, null, rules);
  await new Promise((r) => server.once('listening', r));
  try {
    const big = 'x'.repeat(40_000);
    const set = await rr.captureWrite('/request-rules', { revision: 1, rules: [{ id: 'm', url: '*', action: 'mock', body: big }] }, socket);
    assert.deepEqual([set.revision, set.hits], [1, [{ id: 'm', hits: 0 }]]);
    const got = await rr.captureRead('/request-rules', socket);
    assert.equal(got.rules[0].body.length, 40_000, 'a list larger than a URL fits');
    await assert.rejects(rr.captureWrite('/request-rules', { rules: 'no' }, socket), /revision, rules/);
  } finally {
    server.close();
  }
});

// A ref inside a same-origin iframe is found, and its point is in the page's
// coordinates (the frame's box, border and padding added); a cross-origin
// frame, whose contentDocument throws, is skipped.
test('refs inside same-origin iframes', async () => {
  const { FRAME_FIND, pointScript } = await import('./gregale-browser.mjs');
  const el = { scrollIntoView() {}, getBoundingClientRect: () => ({ left: 5, top: 6, width: 10, height: 4 }) };
  const inner = { querySelector: (q) => (q === '#x' ? el : null), querySelectorAll: () => [] };
  const view = { getComputedStyle: () => ({ paddingLeft: '1px', paddingTop: '0px' }) };
  const crossOrigin = {
    get contentDocument() { throw new Error('cross-origin'); },
    getBoundingClientRect: () => ({ left: 0, top: 0 }), clientLeft: 0, clientTop: 0, ownerDocument: { defaultView: view },
  };
  const frame = { contentDocument: inner, getBoundingClientRect: () => ({ left: 10, top: 20 }), clientLeft: 2, clientTop: 3,
    ownerDocument: { defaultView: view } };
  const page = { querySelector: () => null, querySelectorAll: () => [crossOrigin, frame] };
  const find = new Function('document', `return ${FRAME_FIND}`)(page);
  assert.deepEqual(find('#x'), { el, dx: 13, dy: 23 });
  assert.equal(find('#missing'), null);
  const point = new Function('document', `return ${pointScript('#x')}`)(page);
  assert.deepEqual(point, { x: 13 + 5 + 5, y: 23 + 6 + 2 });
});


// ADR-20261128180713 §4: cross-origin frames.
test('paymentFrame names a payment provider host and nothing else', () => {
  assert.equal(paymentFrame('https://js.stripe.com/v3/elements-inner-card.html'), 'js.stripe.com');
  assert.equal(paymentFrame('https://checkoutshopper-live.adyen.com/x'), 'checkoutshopper-live.adyen.com');
  assert.equal(paymentFrame('https://assets.braintreegateway.com/hosted-fields'), 'assets.braintreegateway.com');
  assert.equal(paymentFrame('https://www.paypal.com/smart/buttons'), 'www.paypal.com');
  assert.equal(paymentFrame('https://notstripe.com/'), '');
  assert.equal(paymentFrame('https://stripe.com.evil.example/'), '');
  assert.equal(paymentFrame('https://shop.example/'), '');
  assert.equal(paymentFrame('about:blank'), '');
  assert.equal(paymentFrame('not a url'), '');
  assert.equal(paymentFramesSetting({ GREGALE_BROWSER_PAYMENT_FRAMES: '1' }), true);
  assert.equal(paymentFramesSetting({}), false);
});

test('crossRoot is a frame its parent cannot script', () => {
  assert.equal(crossRoot('https://a.example', 'https://a.example'), false);
  assert.equal(crossRoot('https://b.example', 'https://a.example'), true);
  assert.equal(crossRoot('null', 'https://a.example'), true);
  assert.equal(crossRoot('https://a.example', 'null'), true);
  assert.equal(crossRoot('', 'https://a.example'), true);
});

test('snapshotScript numbers refs from start', () => {
  assert.match(snapshotScript(100, 10, 7), /start = 7/);
  assert.match(snapshotScript(100), /start = 1/);
});

// fakeFrames is a CDP stand-in for a tab: frames are its frame trees by
// session ('' the tab's), owners their owners' boxes by frame id, remotes
// the out-of-process frames it attaches (frame id, session, parent).
function fakeFrames({ trees, owners, remotes = [], snapshots = {}, focus = {}, pageURL = 'https://shop.example/', cards = {} }) {
  const listeners = new Map();
  const sent = [];
  const cdp = {
    on(m, fn) {
      listeners.set(m, [...(listeners.get(m) || []), fn]);
    },
    async send(method, params = {}, session = undefined) {
      sent.push([method, params, session]);
      const s = session || '';
      switch (method) {
        case 'Target.setAutoAttach':
          if (!session) {
            for (const r of remotes) {
              for (const fn of listeners.get('Target.attachedToTarget') || []) {
                fn({ sessionId: r.session, targetInfo: { targetId: r.frameId, type: 'iframe' } }, r.parent || undefined);
              }
            }
          }
          return {};
        case 'Page.getFrameTree':
          return { frameTree: trees[s] };
        case 'DOM.getFrameOwner':
          if (!owners[params.frameId]) {
            throw new Error('no owner');
          }
          return { backendNodeId: params.frameId };
        case 'DOM.getBoxModel': {
          const o = owners[params.backendNodeId];
          return { model: { width: o.w, height: o.h, content: [o.x, o.y, o.x + o.w, o.y, o.x + o.w, o.y + o.h, o.x, o.y + o.h] } };
        }
        case 'Page.createIsolatedWorld':
          return { executionContextId: 100 + sent.length };
        case 'Runtime.evaluate': {
          if (params.expression === 'document.hasFocus()') {
            return { result: { value: !!focus[s] } };
          }
          if (params.expression === 'location.href') {
            return { result: { value: pageURL } };
          }
          if (params.expression.includes('document.activeElement')) {
            return { result: { value: !!cards.focused } };
          }
          if (params.expression.includes("querySelectorAll('*')")) {
            if (cards.throws) {
              return { exceptionDetails: { text: 'context gone' } };
            }
            return { result: { value: !!cards.present } };
          }
          if (!/start = \d+/.test(params.expression)) {
            return { result: { value: true } };
          }
          const start = Number(/start = (\d+)/.exec(params.expression)[1]);
          const snap = snapshots[s];
          return { result: { value: { ...snap, elements: snap.elements.map((e, i) => ({ ...e, ref: start + i })) } } };
        }
        default:
          return {};
      }
    },
  };
  return { cdp, sent };
}

const node = (id, url, childFrames = []) => ({ frame: { id, url, securityOrigin: new URL(url).origin }, childFrames });

test('frameIndex lists cross-origin roots in page order with their offsets', async () => {
  const { cdp } = fakeFrames({
    trees: {
      '': node('top', 'https://shop.example/', [
        node('same', 'https://shop.example/inner', [node('ads', 'https://ads.example/')]),
        node('hidden', 'https://hidden.example/'),
      ]),
      S2: node('pay', 'https://js.stripe.com/card', [node('nested', 'https://hooks.stripe.com/3ds')]),
      S1: node('login', 'https://login.example/'),
      S3: node('nested', 'https://hooks.stripe.com/3ds'),
    },
    owners: { ads: { x: 10, y: 20, w: 100, h: 50 }, hidden: { x: 0, y: 0, w: 0, h: 0 }, login: { x: 5, y: 900, w: 300, h: 200 },
      pay: { x: 40, y: 300, w: 400, h: 100 }, nested: { x: 7, y: 8, w: 50, h: 50 } },
    // login attaches before pay but sits below it.
    remotes: [{ frameId: 'login', session: 'S1' }, { frameId: 'pay', session: 'S2' }, { frameId: 'nested', session: 'S3', parent: 'S2' }],
  });
  const idx = frameIndex(cdp);
  const frames = await idx.list();
  assert.deepEqual(frames.map((f) => f.url), ['https://ads.example/', 'https://js.stripe.com/card', 'https://hooks.stripe.com/3ds',
    'https://login.example/']);
  const [ads, pay, nested, login] = frames;
  assert.equal(ads.session, undefined);
  assert.equal(pay.session, 'S2');
  assert.equal(nested.host, pay);
  assert.equal(login.host, null);
  assert.ok(frames.every((f) => f.contextId > 0));
  assert.deepEqual(await idx.offset(ads), { x: 10, y: 20 });
  assert.deepEqual(await idx.offset(nested), { x: 47, y: 308 });
  assert.deepEqual(await idx.offset(null), { x: 0, y: 0 });
});

test('frameIndex stops at CROSS_FRAMES_MAX', async () => {
  const kids = [];
  const owners = {};
  for (let i = 0; i < CROSS_FRAMES_MAX + 5; i++) {
    kids.push(node(`f${i}`, `https://f${i}.example/`));
    owners[`f${i}`] = { x: 0, y: i, w: 10, h: 10 };
  }
  const { cdp } = fakeFrames({ trees: { '': node('top', 'https://shop.example/', kids) }, owners });
  assert.equal((await frameIndex(cdp).list()).length, CROSS_FRAMES_MAX);
});

test('frameSnapshot numbers frame elements on and keeps maxChars', async () => {
  const { cdp } = fakeFrames({
    trees: {}, owners: {},
    snapshots: {
      '': { url: 'https://login.example/', elements: [{ role: 'textbox', name: 'Email' }], more_elements: false, text: 'Sign in', truncated: false },
      S2: { url: 'https://js.stripe.com/card', elements: [{ role: 'textbox', name: 'Card' }, { role: 'textbox', name: 'CVC' }],
        more_elements: false, text: 'Card details', truncated: false },
    },
  });
  const frames = [{ url: 'https://login.example/', origin: 'https://login.example', contextId: 5 },
    { url: 'https://js.stripe.com/card', origin: 'https://js.stripe.com', contextId: 6, session: 'S2' }];
  const page = { elements: [{ ref: 1, role: 'button', name: 'Pay' }], more_elements: false, text: 'Checkout', truncated: false };
  const snap = await frameSnapshot(cdp, frames, page, 1000);
  assert.deepEqual(snap.elements.map((e) => [e.ref, e.name, e.frame]), [[1, 'Pay', undefined], [2, 'Email', 'https://login.example'],
    [3, 'Card', 'https://js.stripe.com'], [4, 'CVC', 'https://js.stripe.com']]);
  assert.equal(snap.text, 'Checkout\n\n[frame https://login.example/]\nSign in\n\n[frame https://js.stripe.com/card]\nCard details');
  assert.equal(snap.truncated, false);

  const short = await frameSnapshot(cdp, frames, { elements: [], more_elements: false, text: 'Checkout', truncated: false }, 20);
  assert.equal(Array.from(short.text).length, 20);
  assert.equal(short.truncated, true);

  const full = await frameSnapshot(cdp, frames, { elements: [{ ref: 1 }, { ref: 2 }], more_elements: false, text: '', truncated: false }, 100, 2);
  assert.equal(full.elements.length, 2);
  assert.equal(full.more_elements, true);
});

test('frameSnapshot clears every frame first and hides payment field values', async () => {
  const { cdp, sent } = fakeFrames({
    trees: {}, owners: {},
    snapshots: {
      S1: { url: 'https://js.stripe.com/card', elements: [{ role: 'textbox', name: 'Card', value: '4242 4242 4242 4242' }],
        more_elements: false, text: 'Card', truncated: false },
      S2: { url: 'https://login.example/', elements: [{ role: 'textbox', name: 'Email', value: 'a@b.example' }],
        more_elements: false, text: 'Sign in', truncated: false },
    },
  });
  const frames = [{ url: 'https://js.stripe.com/card', origin: 'https://js.stripe.com', contextId: 5, session: 'S1' },
    { url: 'https://login.example/', origin: 'https://login.example', contextId: 6, session: 'S2' }];
  const snap = await frameSnapshot(cdp, frames, { elements: [], more_elements: false, text: '', truncated: false }, 1000);
  assert.equal(snap.elements[0].value, undefined, 'a payment frame field value reached the snapshot');
  assert.equal(snap.elements[1].value, 'a@b.example');
  const evals = sent.filter(([m]) => m === 'Runtime.evaluate').map(([, p, sess]) => [sess, /removeAttribute/.test(p.expression)]);
  // Both frames are cleared before either is numbered.
  assert.deepEqual(evals.slice(0, 2), [['S1', true], ['S2', true]]);
  // A frame past the element limit is cleared even though it is not numbered.
  const limited = fakeFrames({ trees: {}, owners: {}, snapshots: {} });
  await frameSnapshot(limited.cdp, frames, { elements: [{ ref: 1 }], more_elements: false, text: '', truncated: false }, 100, 1);
  assert.equal(limited.sent.filter(([m, p]) => m === 'Runtime.evaluate' && /removeAttribute/.test(p.expression)).length, 2);
});

test('mcpPaymentProblem refuses MCP typing into frames beside a payment frame', async () => {
  const tree = node('top', 'https://shop.example/', [node('pay', 'https://js.stripe.com/card')]);
  const withPay = () => fakeFrames({ trees: { '': tree }, owners: { pay: { x: 0, y: 0, w: 300, h: 100 } }, focus: { '': true } });
  // @playwright/mcp 0.0.83 names the element target, which apid passes.
  assert.match(await mcpPaymentProblem(withPay().cdp, 'browser_type', { target: 'f1e3', text: '4242' }), /payment frame on js\.stripe\.com/);
  assert.match(await mcpPaymentProblem(withPay().cdp, 'browser_select_option', { target: 'f2e1', values: ['US'] }),
    /allow_payment_frames/);
  // A selector can enter frames.
  assert.match(await mcpPaymentProblem(withPay().cdp, 'browser_type', { target: "iframe >> internal:control=enter-frame >> input",
    text: '4242' }), /frame or selector/);
  assert.match(await mcpPaymentProblem(withPay().cdp, 'browser_type', { ref: 'f1e3', text: '4242' }), /payment frame/);
  assert.equal(await mcpPaymentProblem(withPay().cdp, 'browser_type', { target: 'e3', text: 'hi' }), '');
  // Every element argument given must be a page ref.
  assert.match(await mcpPaymentProblem(withPay().cdp, 'browser_type', { target: 'e3', ref: 'f1e3', text: '4242' }), /payment frame/);
  assert.equal(await mcpPaymentProblem(withPay().cdp, 'browser_click', { target: 'f1e3' }), '');
  // In-process frames share the tab's session, so focus there is the frame's.
  assert.match(await mcpPaymentProblem(withPay().cdp, 'browser_press_key', { key: '4' }), /browser_press_key/);
  const unfocused = fakeFrames({ trees: { '': tree }, owners: { pay: { x: 0, y: 0, w: 300, h: 100 } } });
  assert.equal(await mcpPaymentProblem(unfocused.cdp, 'browser_press_key', { key: '4' }), '');
  const plain = fakeFrames({ trees: { '': node('top', 'https://shop.example/', [node('ads', 'https://ads.example/')]) },
    owners: { ads: { x: 0, y: 0, w: 300, h: 100 } } });
  assert.equal(await mcpPaymentProblem(plain.cdp, 'browser_type', { target: 'f1e3', text: 'hi' }), '');
  assert.equal(await mcpPaymentProblem(plain.cdp, 'browser_type', { target: '#email', text: 'hi' }), '');
});

test('mcpPaymentProblem refuses MCP typing on a hosted checkout with card fields', async () => {
  const checkout = (cards) => fakeFrames({ trees: { '': node('top', 'https://checkout.stripe.com/c/pay/cs_1') }, owners: {},
    pageURL: 'https://checkout.stripe.com/c/pay/cs_1', cards }).cdp;
  assert.match(await mcpPaymentProblem(checkout({ present: true }), 'browser_type', { target: 'e3', text: '4242' }),
    /card fields on checkout\.stripe\.com/);
  assert.match(await mcpPaymentProblem(checkout({ present: true }), 'browser_select_option', { target: 'e5', values: ['US'] }),
    /allow_payment_frames/);
  assert.match(await mcpPaymentProblem(checkout({ present: true, focused: true }), 'browser_press_key', { key: '4' }),
    /goes to a card field/);
  assert.equal(await mcpPaymentProblem(checkout({ present: true }), 'browser_press_key', { key: 'Tab' }), '');
  // A check that cannot run on a provider's page counts as card fields.
  assert.match(await mcpPaymentProblem(checkout({ throws: true }), 'browser_type', { target: 'e3', text: '4242' }), /card fields/);
  // A provider's page with no card fields (a dashboard's search) is not a checkout.
  assert.equal(await mcpPaymentProblem(checkout({}), 'browser_type', { target: 'e3', text: 'invoices' }), '');
  assert.equal(await mcpPaymentProblem(checkout({ present: true }), 'browser_click', { target: 'e3' }), '');
});

test('CARD_FIELD tells card fields by autocomplete, name and label', () => {
  const card = new Function('el', `return ${CARD_FIELD}(el);`);
  const el = (attrs, extra = {}) => ({ getAttribute: (k) => attrs[k] ?? null, id: attrs.id || '', labels: extra.labels || [] });
  assert.equal(card(el({ autocomplete: 'cc-number' })), true);
  assert.equal(card(el({ autocomplete: 'billing cc-exp' })), true);
  assert.equal(card(el({ name: 'cardnumber' })), true);
  assert.equal(card(el({ placeholder: 'MM / YY' })), true);
  for (const name of ['expMonth', 'exp_year', 'cardNo', 'card_no', 'pan', 'cc-exp-month', 'cardCode']) {
    assert.equal(card(el({ name })), true, name);
  }
  for (const name of ['company', 'expected', 'panel', 'cardholder_email']) {
    assert.equal(card(el({ name })), false, name);
  }
  assert.equal(card(el({ 'aria-label': 'CVC' })), true);
  assert.equal(card(el({}, { labels: [{ innerText: 'Card number' }] })), true);
  assert.equal(card(el({ name: 'email', autocomplete: 'email' })), false);
  assert.equal(card(el({ placeholder: 'Search' })), false);
  assert.equal(card(null), false);
});

test('redactPaymentSnapshot blanks payment frame fields and hosted checkout fields', () => {
  const snap = [
    '- iframe [ref=e5]:',
    '  - textbox "Card number" [ref=f1e3]:',
    '    - /placeholder: 1234 1234 1234 1234',
    '    - text: 4242 4242 4242 4242',
    '  - textbox "ZIP" [ref=f1e4]: "94107"',
    '  - combobox "Expiry month" [ref=f1e6]:',
    '    - option "07"',
    '    - option "08" [selected]',
    '- textbox "Kartennummer" [ref=e2]: 5555 4444',
    "- 'textbox \"Expiry: MM / YY\" [ref=e7]': 12/30",
    '- button "Pay" [ref=e9] [cursor=pointer]',
  ].join('\n');
  const frames = redactPaymentSnapshot(snap, { frames: true });
  assert.doesNotMatch(frames, /4242|94107|"08"/);
  assert.match(frames, /\/placeholder: 1234 1234 1234 1234/);
  assert.match(frames, /option "07"/);
  assert.match(frames, /- option "\[redacted\]" \[selected\]/);
  assert.match(frames, /5555 4444/);
  assert.match(frames, /12\/30/);
  // A provider's page: every field, whatever its label's language.
  const page = redactPaymentSnapshot(snap, { page: true });
  assert.doesNotMatch(page, /4242|94107|5555|12\/30|"08"/);
  assert.match(page, /button "Pay"/);
  assert.equal(redactPaymentSnapshot(snap, { all: true }), page);
  assert.equal(redactPaymentSnapshot(snap, {}), snap);
});

test('start answers act the session payment frames setting', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'gb-settings-'));
  const socket = join(dir, 'capture.sock');
  const capture = await import('./gregale-browser.mjs');
  const server = captureServer(capture.captureStore(), socket, () => {}, null, null, { paymentFrames: true });
  await new Promise((r) => server.once('listening', r));
  try {
    assert.equal(await sessionPaymentFrames(socket), true);
  } finally {
    server.close();
  }
  const off = captureServer(capture.captureStore(), socket, () => {}, null, null, { paymentFrames: false });
  await new Promise((r) => off.once('listening', r));
  try {
    assert.equal(await sessionPaymentFrames(socket), false);
  } finally {
    off.close();
  }
  assert.equal(await sessionPaymentFrames(join(dir, 'none.sock')), false, 'no answer is no');
});

// ADR-20261202083459 amendment 2.
test('act takes type_secret with a name and sites, never a value', () => {
  const ok = ['type_secret', '--ref', '3', '--name', 'acme', '--site', 'login.acme.com', '--site', '*.acme.com', '--submit'];
  const args = actArgs(ok);
  assert.deepEqual([args.name, args.sites, args.submit, args.value], ['acme', ['login.acme.com', '*.acme.com'], true, undefined]);
  assert.equal(actArgs([...ok, '--code']).code, true);
  for (const bad of [[...ok, '--', 'hunter22'], ['type_secret', '--ref', '3', '--name', 'acme'], ['type_secret', '--ref', '3', '--site', 'a.com'],
    ['type_secret', '--name', 'acme', '--site', 'a.com'], ['type_secret', '--ref', '3', '--name', '-x', '--site', 'a.com'],
    ['type_secret', '--ref', '3', '--name', 'acme', '--site', 'https://a.com'], ['type', '--ref', '3', '--name', 'acme', '--', 'x']]) {
    assert.throws(() => actArgs(bad), /gregale-browser act/, bad.join(' '));
  }
});

test('typed secrets are taken out in every form they show up in', () => {
  let now = 0;
  const s = capture.secretStore({ now: () => now });
  const v = 'p&ss "w/rd"+1 <é'.replace('é', '>');
  assert.deepEqual(s.scrub({ a: v }), { a: v }, 'nothing typed yet');
  s.add(v);
  const forms = [v, encodeURIComponent(v), encodeURIComponent(v).toLowerCase().replace(/%2f/g, '%2f'), new URLSearchParams({ v }).toString().slice(2),
    JSON.stringify(v).slice(1, -1), Buffer.from(v).toString('base64'), 'p&amp;ss &quot;w/rd&quot;+1 &lt;&gt;'];
  for (const f of forms) {
    assert.equal(s.scrub(`x ${f} y`), 'x [redacted] y', f);
  }
  assert.deepEqual(s.scrub({ n: 1, b: [null, { [v]: `u=${encodeURIComponent(v)}&z` }] }), { n: 1, b: [null, { '[redacted]': 'u=[redacted]&z' }] });
  assert.equal(s.scrub(`cut ${v.slice(0, 9)}`), 'cut [redacted]', 'a text cut inside the secret');
  s.add('123456', true);
  assert.equal(s.scrub('code 123456'), 'code [redacted]');
  now = 6 * 60_000;
  assert.equal(s.scrub(`code 123456 ${v}`), 'code 123456 [redacted]', 'a code expires, a password does not');
  s.add('abc');
  assert.equal(s.scrub('abcdef'), 'abcdef', 'too short to look for');
  assert.throws(() => s.add('línea'), /printable ASCII/);
});

test('typed secrets are found however a page or server writes them', () => {
  const s = capture.secretStore();
  const v = 'pw"a|b&<9!~x';
  s.add(v);
  const strict = (t) => t.replace(/[^A-Za-z0-9~]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`);
  for (const f of ['pw\\"a|b\\u0026\\u003c9!~x', strict(v), strict(v).replace(/%/g, '%25'), 'pw%22a|b%26%3C9!~x', 'pw&quot;a|b&amp;&lt;9!~x',
    'pw&#34;a&#x7c;b&#38;&#60;9&#33;~x', 'pw&amp;quot;a|b&amp;amp;&amp;lt;9!~x', JSON.stringify(JSON.stringify(v)).slice(3, -3), v.toUpperCase()]) {
    assert.equal(s.scrub(`<${f}>`), '<[redacted]>', f);
  }
  // Inside a longer base64: a Basic credential, wherever the value starts.
  for (const user of ['', 'a:', 'ab:', 'abc:', 'user:']) {
    for (const url of [false, true]) {
      let b = Buffer.from(user + v + '#tail').toString('base64');
      b = url ? b.replace(/\+/g, '-').replace(/\//g, '_') : b;
      const left = s.scrub(`Basic ${b}`).replace('[redacted]', '');
      assert.ok(s.scrub(`Basic ${b}`).includes('[redacted]') && left.length <= 'Basic '.length + 18, `${user} ${s.scrub(b)}`);
    }
  }
  // Values made of what the patterns themselves use, and the longest one.
  for (const odd of ['%41%%25&amp;', '\\\\n\\"\\', '$&[x]*(a|b)', 'a  b + c', '\\'.repeat(200) + '"'.repeat(200), '%'.repeat(4096), '&"'.repeat(2048)]) {
    const o = capture.secretStore();
    o.add(odd);
    for (const f of [odd, JSON.stringify(odd).slice(1, -1), encodeURIComponent(odd)]) {
      assert.equal(o.scrub(`<${f}>`), '<[redacted]>', f.slice(0, 40));
    }
    const began = Date.now();
    o.scrub(('\\'.repeat(500) + '%25'.repeat(500) + '&amp;'.repeat(500) + ' + ').repeat(40));
    assert.ok(Date.now() - began < 5_000, `slow on ${odd.slice(0, 20)}`);
  }
});

test('capture reads take typed secrets out before a filter, a cut and base64', async () => {
  const secrets = capture.secretStore();
  secrets.add('hunter22');
  secrets.add('4821');
  const store = capture.captureStore({ bodies: true, scrub: secrets.scrub, scrubBase64: secrets.scrubBase64 });
  const one = (key, url, type, body, base64) => {
    const e = store.request(key, 'T', { timestamp: 1, wallTime: 1, type: 'Document', request: { method: 'GET', url } });
    store.response(key, { response: { status: 200, mimeType: type } });
    store.finished(key, { timestamp: 2, encodedDataLength: 1 });
    store.setBody(e, body, base64);
  };
  one('a', 'https://a.test/login?p=hunter22', 'application/octet-stream', Buffer.from('\x00\xffecho hunter22\x01', 'latin1').toString('base64'), true);
  one('b', 'https://a.test/x.png', 'image/png', '/9j/AAAA4821BBBB', true);
  const page = (urlContains) => store.networkPage({ urlContains }).entries.length;
  assert.equal(page('a.test/login'), 1);
  assert.equal(page('p=h'), 0, 'the filter confirms no guess');
  const body = secrets.scrubCapture(store.body(1));
  assert.equal(Buffer.from(body.body, 'base64').toString('latin1'), '\x00\xffecho [redacted]\x01');
  assert.equal(secrets.scrubCapture(store.body(2)).body, '/9j/AAAA4821BBBB', 'a chance match in a picture');
  const har = JSON.stringify(secrets.scrubCapture(store.har()));
  assert.ok(har.includes('/9j/AAAA4821BBBB') && !har.includes('hunter22') && !har.includes(Buffer.from('hunter22').toString('base64').slice(0, 9)), har);
});

test('a saved profile leaves out what the browser kept of typed fields', () => {
  const dir = mkdtempSync(join(tmpdir(), 'gb-psec-'));
  mkdirSync(join(dir, 'a', 'Default', 'Sessions'), { recursive: true });
  for (const f of ['Sessions/Session_1', 'Web Data', 'Web Data-journal', 'Cookies']) {
    writeFileSync(join(dir, 'a', 'Default', f), 'hunter22');
  }
  capture.copyProfile(join(dir, 'a'), join(dir, 'b'));
  assert.deepEqual(readdirSync(join(dir, 'b', 'Default')), ['Cookies']);
  rmSync(dir, { recursive: true, force: true });
});

test('act answers nothing unchecked once a secret was typed, and captures leave it out', async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'gb-sec-'));
  const socket = join(dir, 's');
  const marker = join(dir, 'm');
  const secrets = capture.secretStore();
  const store = capture.captureStore({ bodies: true, scrub: secrets.scrub });
  const server = capture.captureServer(store, socket, () => {}, null, null, undefined, null, secrets);
  t.after(() => { server.close(); rmSync(dir, { recursive: true, force: true }); });
  await new Promise((r) => server.once('listening', r));
  const page = { text: 'hello hunter22!' };
  assert.equal(await capture.withoutSecrets(page, { marker, socket: join(dir, 'none') }), page, 'nothing typed: not asked');
  assert.deepEqual(await capture.captureWrite('/secret', { value: 'hunter22!' }, socket), { kept: true });
  writeFileSync(marker, '');
  assert.deepEqual(await capture.withoutSecrets(page, { marker, socket }), { text: 'hello [redacted]' });
  await assert.rejects(capture.withoutSecrets(page, { marker, socket: join(dir, 'none') }), /could not be checked/);
  store.request('k', 'T', { timestamp: 1, wallTime: 1, type: 'Document', request: { method: 'POST', url: 'https://a.test/?p=hunter22%21&q=1',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, postData: 'u=me&p=hunter22%21' } });
  store.console('T', { time: 1, level: 'info', source: 'console', text: 'pw hunter22!', url: '', line: 0 });
  for (const path of ['/network', '/console', '/har', '/body?entry=1']) {
    const out = JSON.stringify(await capture.captureRead(path, socket).catch((e) => e.message));
    assert.ok(!out.includes('hunter22'), `${path}: ${out}`);
  }
});

test('type_secret types only into a field on the credential\'s own https pages, drawn as dots', { skip: !CHROME && 'no Chromium here', timeout: 90_000 }, async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'gb-tsec-'));
  const form = `<style>body{margin:0}input,button{display:block;font:30px monospace;width:400px}</style><input type=password id=p aria-label=pass>
    <input id=u aria-label=user><input id=m maxlength=1 aria-label=digit><button id=b aria-label=go>go</button><textarea aria-label=note></textarea>
    <script>for (const n of ['URL', 'String']) window['real' + n] = window[n];
    window.origin = 'https://login.acme.test'; window.URL = function () { return { protocol: 'https:', hostname: 'login.acme.test' }; };</script>`;
  const pages = {
    'https://login.acme.test/': form,
    'https://evil.test/': form,
    'http://login.acme.test/': form,
    'https://evil.test/frame': `${form}<iframe src="https://login.acme.test/" style="width:500px;height:400px"></iframe>`,
    'https://www.acme.test/frame': `<iframe src="https://login.acme.test/" style="width:500px;height:400px"></iframe>`,
    'https://login.acme.test/swap': `<style>input,button{display:block;width:300px}</style><div id=box><input type=password id=p aria-label=pass></div><button aria-label=show
      onclick="const n=document.createElement('input');n.id='p';n.value=p.value;n.setAttribute('aria-label','pass');box.replaceChildren(n)">show</button><p id=echo></p><script>
      window.state='';box.addEventListener('input',(e)=>{state=e.target.value;echo.textContent='Your code is '+state;});</script>`,
    'https://login.acme.test/otp': `<input id=p aria-label=pass oninput="window.sent=(window.sent||'')+this.value;this.value=''"><input type=number id=n aria-label=num>`,
    'https://login.acme.test/srcdoc': `<iframe srcdoc='<input type=password aria-label=pass>' style="width:500px;height:400px"></iframe>`,
    'https://login.acme.test/sandboxed': `<iframe sandbox srcdoc='<input type=password aria-label=pass>' style="width:500px;height:400px"></iframe>`,
  };
  const chrome = spawn(CHROME, ['--headless=new', '--no-sandbox', '--no-first-run', '--disable-gpu', '--remote-debugging-port=0', '--window-size=800,600',
    '--site-per-process', `--user-data-dir=${join(dir, 'profile')}`, 'about:blank'], { stdio: 'ignore' });
  const exited = new Promise((r) => chrome.once('exit', r));
  const secrets = capture.secretStore();
  const server = capture.captureServer(capture.captureStore(), undefined, undefined, null, null, undefined, null, secrets);
  t.after(async () => {
    server.close();
    rmSync(join(process.env.GREGALE_BROWSER_STATE, 'secrets-typed'), { force: true });
    chrome.kill('SIGKILL');
    await exited;
    rmSync(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  });
  const portFile = join(dir, 'profile', 'DevToolsActivePort');
  while (!existsSync(portFile) || !readFileSync(portFile, 'utf8').includes('\n')) {
    await new Promise((r) => setTimeout(r, 50));
  }
  const port = Number(readFileSync(portFile, 'utf8').split('\n')[0]);
  const open = async (url) => {
    const ws = new WebSocket(url);
    await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
    t.after(() => ws.close());
    return capture.cdpSession(ws);
  };
  // The browser's own session answers every page, https ones too.
  const browser = await open((await (await fetch(`http://127.0.0.1:${port}/json/version`)).json()).webSocketDebuggerUrl);
  browser.on('Fetch.requestPaused', (p) => browser.send('Fetch.fulfillRequest', { requestId: p.requestId, responseCode: 200,
    responseHeaders: [{ name: 'content-type', value: 'text/html' }], body: Buffer.from(`<!doctype html><title>t</title>${pages[p.request.url.split('?')[0]] || ''}`).toString('base64') }).catch(() => {}));
  await browser.send('Fetch.enable', { patterns: [{ urlPattern: '*' }] });
  const act = (...argv) => capture.actOn(port, actArgs(argv));
  const value = 'Hunter-22!secret';
  // tries types value into the element named name on the page at url.
  let visits = 0;
  const tries = async (url, name, sites = ['login.acme.test'], v = value) => {
    const at = `${url}?${++visits}`;
    let page = await act('navigate', '--', at);
    for (let i = 0; i < 40 && !(page.url === at && page.elements.some((e) => e.name === name)); i++) {
      await new Promise((r) => setTimeout(r, 50));
      page = await act('snapshot');
    }
    const el = page.elements.findLast((e) => e.name === name);
    assert.ok(el, `${name} on ${url}: ${page.url} ${JSON.stringify(page.elements)}`);
    const args = actArgs(['type_secret', '--ref', String(el.ref), '--name', 'acme', ...sites.flatMap((s) => ['--site', s])]);
    return capture.actOn(port, { ...args, value: v }).catch((e) => { throw new Error(`${at} ${name}: ${e.message}`); });
  };
  const top = (await (await fetch(`http://127.0.0.1:${port}/json/list`)).json()).find((x) => x.type === 'page');
  const cdp = await open(top.webSocketDebuggerUrl);
  const ev = async (expression) => (await cdp.send('Runtime.evaluate', { expression, returnByValue: true })).result.value;

  let out = await tries('https://login.acme.test/', 'pass');
  assert.deepEqual(out.typed_secret, { name: 'acme', site: 'login.acme.test', field: 'password' });
  assert.equal(await ev('p.value'), value);
  // A page that shows its password field's text still draws dots, and the
  // snapshot leaves the value out.
  await ev("p.type = 'text'");
  assert.equal(await ev('getComputedStyle(p).webkitTextSecurity'), 'disc');
  assert.equal((await act('snapshot')).elements.find((e) => e.name === 'pass').value, '[redacted]');

  out = await tries('https://login.acme.test/', 'user', ['*.acme.test']);
  assert.equal(out.typed_secret.field, 'text');
  assert.equal(await ev('getComputedStyle(u).webkitTextSecurity'), 'disc');
  assert.ok(!JSON.stringify(out).includes(value));
  // Typing over it gives the field back.
  const user = out.elements.find((e) => e.name === 'user');
  out = await act('type', '--ref', String(user.ref), '--', 'plain');
  assert.equal(out.elements.find((e) => e.name === 'user').value, 'plain');
  assert.equal(await ev('getComputedStyle(u).webkitTextSecurity'), 'none');

  // The page puts another field in its place: still dots. What it prints
  // is taken out before the agent's cut, and a wait confirms no guess.
  out = await tries('https://login.acme.test/swap', 'pass');
  assert.equal(await ev('p.autocomplete'), 'off');
  await act('click', '--ref', String(out.elements.find((e) => e.name === 'show').ref));
  assert.equal(await ev('p.type + p.value'), `text${value}`);
  assert.equal(await ev('getComputedStyle(p).webkitTextSecurity'), 'disc');
  await ev("p.style.cssText = ''");
  await new Promise((r) => setTimeout(r, 50));
  assert.equal(await ev('getComputedStyle(p).webkitTextSecurity'), 'disc');
  const upTo = (await act('snapshot')).text.indexOf('Your code is ') + 'Your code is '.length;
  for (const n of [1, 5, value.length]) {
    const cutText = (await act('snapshot', '--max-chars', String(upTo + n))).text;
    assert.equal(cutText.slice(upTo), '[redacted]'.slice(0, n));
  }
  assert.equal((await act('wait', '--for', 'text', '--timeout', '3', '--', 'code is H')).wait_met, false);
  assert.equal((await act('wait', '--for', 'text', '--timeout', '3', '--', 'Your code is')).wait_met, true);
  // Cleared, the page hears of it.
  await act('type', '--ref', String((await act('snapshot')).elements.find((e) => e.name === 'pass').ref), '--', '');
  assert.equal(await ev('p.value + state'), '');
  // A field that takes a code and empties itself did take it.
  out = await tries('https://login.acme.test/otp', 'pass');
  assert.equal(out.typed_secret.site, 'login.acme.test');
  assert.equal(await ev('sent'), value);
  await assert.rejects(tries('https://login.acme.test/otp', 'num'), /did not take the text/);

  // Frames: every page up to the tab must be one of the sites.
  assert.equal((await tries('https://www.acme.test/frame', 'pass', ['*.acme.test'])).typed_secret.site, 'login.acme.test');
  assert.equal((await tries('https://login.acme.test/srcdoc', 'pass')).typed_secret.site, 'login.acme.test');
  await assert.rejects(tries('https://www.acme.test/frame', 'pass'), /page on www\.acme\.test is not one of the credential's sites/);
  await assert.rejects(tries('https://evil.test/frame', 'pass'), /page on evil\.test is not one/);
  await assert.rejects(tries('https://login.acme.test/sandboxed', 'pass'), /no address/);
  // The page lies about where it is (the form's script), and is refused.
  await assert.rejects(tries('https://evil.test/', 'pass'), /page on evil\.test is not one/);
  assert.equal(await ev('p.value'), '', 'nothing typed on a refused page');
  await assert.rejects(tries('http://login.acme.test/', 'pass'), /is not https/);
  await assert.rejects(tries('https://login.acme.test/', 'go'), /not a text or password field/);
  await assert.rejects(tries('https://login.acme.test/', 'note'), /not a text or password field/);
  await assert.rejects(tries('https://login.acme.test/', 'digit'), /takes only 1 characters/);
  assert.deepEqual(secrets.scrub(value), '[redacted]');
});

test('keyChord reads keys and chords as a desktop names them', async () => {
  const { keyChord } = capture;
  assert.deepEqual(keyChord('Return'), { key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13, text: '\r', modifiers: 0 });
  assert.deepEqual(keyChord('ctrl+a'), { key: 'a', code: 'KeyA', windowsVirtualKeyCode: 65, modifiers: 2 });
  assert.deepEqual(keyChord('shift+a'), { key: 'A', code: 'KeyA', windowsVirtualKeyCode: 65, text: 'A', modifiers: 8 });
  assert.equal(keyChord('shift+Tab').modifiers, 8);
  assert.equal(keyChord('Prior').key, 'PageUp');
  assert.equal(keyChord('7').code, 'Digit7');
  assert.equal(keyChord('slash').text, '/');
  assert.throws(() => keyChord('hyper+a'), /not a modifier/);
  assert.throws(() => keyChord('NoSuchKey'), /not a key/);
});

test('act reads points and keys as whole arguments', () => {
  assert.deepEqual(actArgs(['click_at', '--at', '10,20', '--button', 'right', '--clicks', '2']).at, { x: 10, y: 20 });
  assert.deepEqual(actArgs(['drag_to', '--at', '1,2', '--to-at', '3,4']).toAt, { x: 3, y: 4 });
  assert.deepEqual(actArgs(['keys', '--', 'ctrl+a', 'Return']).values, ['ctrl+a', 'Return']);
  for (const bad of [['click_at'], ['click_at', '--at', '1;2'], ['click_at', '--at', '-1,2'], ['click', '--ref', '1', '--at', '1,2'], ['type_text'],
    ['keys', '--'], ['keys', '--', ...Array(17).fill('a')], ['scroll_at', '--direction', 'in'], ['scroll', '--direction', 'left'],
    ['scroll_at', '--direction', 'up', '--amount', '51'], ['drag_to', '--at', '1,2']]) {
    assert.throws(() => actArgs(bad), /gregale-browser act/, bad.join(' '));
  }
});

test('actions do not wait for a load event that never comes', { skip: !CHROME && 'no Chromium here', timeout: 90_000 }, async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'gregale-spa-'));
  const pages = {
    'https://app.example/': `<h1>one</h1><button id=push onclick="history.pushState({}, '', '/two'); document.querySelector('h1').textContent = 'two'">p</button>
      <button id=same onclick="const f = document.createElement('iframe'); f.srcdoc = 'x'; document.body.append(f)">s</button>
      <button id=other onclick="const f = document.createElement('iframe'); f.src = 'https://other.example/'; document.body.append(f)">o</button>
      <button id=gone onclick="const f = document.createElement('iframe'); f.src = 'https://slow.example/'; document.body.append(f); setTimeout(() => f.remove(), 200)">g</button>
      <button id=pay onclick="const f = document.createElement('iframe'); f.src = 'https://pay.example/'; document.body.append(f)">y</button>
      <button id=hang onclick="const f = document.createElement('iframe'); f.src = 'https://hang.example/'; document.body.append(f)">h</button>
      <a id=real href="https://app.example/three">r</a>
      <a id=tab href="https://app.example/tab" target=_blank>t</a>
      <script>onpopstate = () => { document.querySelector('h1').textContent = 'one'; }</script>`,
    'https://app.example/three': '<h1>three</h1><img src="https://app.example/slow.png">',
    // A frame comes and goes while the opened page still loads.
    'https://app.example/tab': `<h1>opening</h1><img src="https://app.example/slow.png">
      <script>setTimeout(() => { const f = document.createElement('iframe'); f.srcdoc = 'x'; document.body.append(f); }, 900);
      onload = () => { document.querySelector('h1').textContent = 'opened'; }</script>`,
    'https://other.example/': 'other',
    'https://pay.example/': `<button id=b>wait</button><img src="https://pay.example/slow.png"><script>onload = () => { b.textContent = 'Pay now'; }</script>`,
    'https://hang.example/': '<img src="https://slow.example/">',
  };
  const chrome = spawn(CHROME, ['--headless=new', '--no-sandbox', '--no-first-run', '--disable-gpu', '--remote-debugging-port=0',
    '--site-per-process', `--user-data-dir=${join(dir, 'profile')}`, 'about:blank'], { stdio: 'ignore' });
  const exited = new Promise((r) => chrome.once('exit', r));
  t.after(async () => {
    chrome.kill('SIGKILL');
    await exited;
    rmSync(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  });
  const portFile = join(dir, 'profile', 'DevToolsActivePort');
  while (!existsSync(portFile) || !readFileSync(portFile, 'utf8').includes('\n')) {
    await new Promise((r) => setTimeout(r, 50));
  }
  const port = Number(readFileSync(portFile, 'utf8').split('\n')[0]);
  const ws = new WebSocket((await (await fetch(`http://127.0.0.1:${port}/json/version`)).json()).webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  t.after(() => ws.close());
  const browser = capture.cdpSession(ws);
  browser.on('Fetch.requestPaused', async (p) => {
    // slow.example never answers; slow.png holds the page's load event.
    if (p.request.url === 'https://slow.example/') {
      return;
    }
    if (p.request.url.endsWith('slow.png')) {
      await new Promise((r) => setTimeout(r, 1_500));
    }
    browser.send('Fetch.fulfillRequest', { requestId: p.requestId, responseCode: 200, responseHeaders: [{ name: 'content-type', value: 'text/html' }],
      body: Buffer.from(`<!doctype html><title>t</title>${pages[p.request.url] || ''}`).toString('base64') }).catch(() => {});
  });
  await browser.send('Fetch.enable', { patterns: [{ urlPattern: '*' }] });
  const act = async (...argv) => {
    const began = Date.now();
    const page = await capture.actOn(port, actArgs(argv));
    return { ...page, ms: Date.now() - began };
  };
  const b64 = (v) => Buffer.from(v).toString('base64');
  const quick = (r, what) => assert.ok(r.ms < 5_000, `${what} took ${r.ms} ms`);

  await act('navigate', '--', 'https://app.example/');
  const pushed = await act('click', '--selector-b64', b64('#push'));
  assert.match(pushed.text, /two/);
  assert.equal(pushed.url, 'https://app.example/two');
  quick(pushed, 'a view changed with pushState');
  const back = await act('back');
  assert.match(back.text, /one/);
  quick(back, 'back to a view of the same page');
  quick(await act('navigate', '--', 'https://app.example/#part'), 'a #fragment');
  quick(await act('click', '--selector-b64', b64('#same')), 'a frame on the page\'s site');
  quick(await act('click', '--selector-b64', b64('#other')), 'a frame on another site');
  quick(await act('click', '--selector-b64', b64('#gone')), 'a frame removed while it loads');
  const pay = await act('click', '--selector-b64', b64('#pay'));
  assert.match(JSON.stringify(pay), /Pay now/, 'a frame on another site is read once it has loaded');
  quick(pay, 'a slow frame on another site');
  const hung = await act('click', '--selector-b64', b64('#hang'));
  assert.ok(hung.ms < 9_000, `a frame on another site that never loads took ${hung.ms} ms`);
  // Real loads are still waited for.
  const real = await act('click', '--selector-b64', b64('#real'));
  assert.match(real.text, /three/);
  assert.ok(real.ms >= 1_500, `the page's load was not waited for: ${real.ms} ms`);
  await act('navigate', '--', 'https://app.example/');
  const opened = await act('click', '--selector-b64', b64('#tab'));
  assert.match(opened.text, /opened/, 'the page of a new tab is read once it has loaded');
  quick(opened, 'a new tab');
});

test('actions by position act where the screenshot shows', { skip: !CHROME && 'no Chromium here', timeout: 90_000 }, async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'gregale-at-'));
  const log = 'const log = []; for (const e of ["mousedown", "mouseup", "dblclick", "contextmenu"]) addEventListener(e, (v) => log.push(e + v.button));';
  const pages = {
    'https://app.example/': `<style>body{margin:0}*{position:absolute}</style><script>${log}</script>
      <button style="left:10px;top:10px;width:80px;height:30px" onclick="this.textContent = 'hit'">b</button>
      <input id=i style="left:10px;top:60px;width:200px;height:30px"><textarea id=a style="left:10px;top:110px;width:200px;height:60px"></textarea>
      <input id=r type=range min=0 max=100 value=0 style="left:300px;top:10px;width:200px;height:30px;margin:0">
      <select id=s style="left:300px;top:60px;width:120px;height:30px"><option>White<option>Blue<option>Green</select>
      <div id=src draggable=true style="left:300px;top:200px;width:60px;height:60px;background:red" ondragstart="event.dataTransfer.setData('text/plain','x')"></div>
      <div id=dst style="left:500px;top:200px;width:80px;height:80px;background:blue" ondragover="event.preventDefault()" ondrop="event.preventDefault();this.textContent='dropped'"></div>
      <div style="top:3000px;height:1px;width:1px"></div>`,
    'https://shop.example/': '<style>body{margin:0}</style><iframe src="https://js.stripe.com/card" style="position:absolute;left:0;top:0;width:300px;height:100px;border:0"></iframe>',
    'https://js.stripe.com/card': '<style>body{margin:0}</style><input id=n name=cardnumber style="width:200px;height:40px">',
    'https://checkout.stripe.com/pay': '<style>body{margin:0}*{position:absolute}</style><input id=n name=cardNumber style="left:0;top:0;width:200px;height:40px"><input id=e name=email style="left:0;top:60px;width:200px;height:40px">',
  };
  const chrome = spawn(CHROME, ['--headless=new', '--no-sandbox', '--no-first-run', '--disable-gpu', '--remote-debugging-port=0', '--window-size=800,600',
    '--site-per-process', `--user-data-dir=${join(dir, 'profile')}`, 'about:blank'], { stdio: 'ignore' });
  const exited = new Promise((r) => chrome.once('exit', r));
  t.after(async () => {
    chrome.kill('SIGKILL');
    await exited;
    rmSync(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  });
  const portFile = join(dir, 'profile', 'DevToolsActivePort');
  while (!existsSync(portFile) || !readFileSync(portFile, 'utf8').includes('\n')) {
    await new Promise((r) => setTimeout(r, 50));
  }
  const port = Number(readFileSync(portFile, 'utf8').split('\n')[0]);
  const open = async (url) => {
    const ws = new WebSocket(url);
    await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
    t.after(() => ws.close());
    return capture.cdpSession(ws);
  };
  const browser = await open((await (await fetch(`http://127.0.0.1:${port}/json/version`)).json()).webSocketDebuggerUrl);
  browser.on('Fetch.requestPaused', (p) => browser.send('Fetch.fulfillRequest', { requestId: p.requestId, responseCode: 200,
    responseHeaders: [{ name: 'content-type', value: 'text/html' }], body: Buffer.from(`<!doctype html><title>t</title>${pages[p.request.url] || ''}`).toString('base64') }).catch(() => {}));
  await browser.send('Fetch.enable', { patterns: [{ urlPattern: '*' }] });
  const act = (...argv) => capture.actOn(port, actArgs(argv));
  const top = (await (await fetch(`http://127.0.0.1:${port}/json/list`)).json()).find((x) => x.type === 'page');
  const cdp = await open(top.webSocketDebuggerUrl);
  const ev = async (expression) => (await cdp.send('Runtime.evaluate', { expression, returnByValue: true })).result.value;

  await act('navigate', '--', 'https://app.example/');
  assert.match((await act('click_at', '--at', '50,25')).text, /hit/);
  await act('click_at', '--at', '700,400', '--clicks', '2');
  await act('click_at', '--at', '700,400', '--button', 'right');
  const seen = await ev('log.join()');
  assert.match(seen, /dblclick0/);
  assert.match(seen, /mousedown2,contextmenu2/);

  await act('click_at', '--at', '50,75');
  await act('type_text', '--', 'a--b\tline 1\nline 2');
  assert.equal(await ev('i.value'), 'a--b');
  assert.equal(await ev('a.value'), 'line 1\nline 2', 'a tab moves the focus and a line break is Enter');
  await act('click_at', '--at', '50,75', '--clicks', '3');
  await act('keys', '--', 'BackSpace', 'x', 'shift+y', 'space', 'slash');
  assert.equal(await ev('i.value'), 'xY /');

  // A slider by drag, then by press, move and release across actions.
  await act('drag_to', '--at', '308,25', '--to-at', '400,25');
  const half = Number(await ev('r.value'));
  assert.ok(half > 40 && half < 60, `the slider is at ${half}`);
  await act('move_to', '--at', '400,25');
  await act('mouse_down');
  await act('move_to', '--at', '450,25');
  await act('move_to', '--at', '490,25');
  await act('mouse_up');
  assert.ok(Number(await ev('r.value')) > 90, `the slider is at ${await ev('r.value')}`);
  await act('move_to', '--at', '320,25');
  assert.ok(Number(await ev('r.value')) > 90, 'the button is up');
  await act('drag_to', '--at', '330,230', '--to-at', '540,240');
  assert.equal(await ev('dst.textContent'), 'dropped');

  // A drop-down is chosen with keys: its open list is not in a screenshot.
  await ev('s.focus()');
  await act('keys', '--', 'b');
  assert.equal(await ev('s.value'), 'Blue');

  await act('scroll_at', '--direction', 'down', '--amount', '5', '--at', '700,400');
  for (let i = 0; i < 40 && await ev('scrollY') < 500; i++) {
    await new Promise((r) => setTimeout(r, 50));
  }
  assert.equal(await ev('scrollY'), 500);

  // Card details stay with a person, in a provider's frame and on its page.
  await act('navigate', '--', 'https://shop.example/');
  await act('click_at', '--at', '50,20');
  await assert.rejects(act('type_text', '--', '4242'), /payment frame on js\.stripe\.com/);
  await assert.rejects(act('keys', '--', '4'), /payment frame/);
  await assert.rejects(act('keys', '--', 'ctrl+v'), /payment frame/);
  await act('navigate', '--', 'https://checkout.stripe.com/pay');
  await act('click_at', '--at', '50,80');
  await act('type_text', '--', 'a@b.c');
  assert.equal(await ev('e.value'), 'a@b.c');
  await act('click_at', '--at', '50,20');
  await assert.rejects(act('type_text', '--', '4242'), /card field on checkout\.stripe\.com/);
  await act('keys', '--', 'Tab');
  await act('keys', '--', 'shift+Tab');
  await assert.rejects(act('keys', '--', 'Tab', 'shift+Tab', '4'), /card field/);
  assert.equal(await ev('n.value'), '');
});

// A Chromium helper that outlives the browser would be in the snapshot, and in
// every session restored from it.
test('the prewarm stops the Chromium helpers that outlive it and removes the profile', async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'gb-prewarm-'));
  const profile = join(dir, 'profile');
  const chromium = join(dir, 'chromium');
  const pids = join(dir, 'pids');
  const helper = `const fs = require('fs'), d = process.argv[1]; const end = Date.now() + 30000; let i = 0;
    fs.appendFileSync(${JSON.stringify(pids)}, process.pid + '\\n');
    (function write() { try { fs.mkdirSync(d + '/Default', { recursive: true }); fs.writeFileSync(d + '/Default/' + i++, 'x'); } catch {}
      if (Date.now() < end) setImmediate(write); })();`;
  // One helper in Chromium's session and, where /proc can find it, one that left it.
  const helpers = existsSync('/proc/self/stat') ? [false, true] : [false];
  writeFileSync(chromium, `#!${process.execPath}
if (process.argv.includes('--version')) { console.log('Chromium 140.0.0.0'); process.exit(0); }
const fs = require('fs');
const arg = (n) => process.argv.find((a) => a.startsWith(n + '=')).slice(n.length + 1);
for (const detached of ${JSON.stringify(helpers)}) {
  require('child_process').spawn(process.execPath, ['-e', ${JSON.stringify(helper)}, arg('--user-data-dir')], { stdio: 'ignore', detached });
}
const ready = () => { try { return fs.readFileSync(${JSON.stringify(pids)}, 'utf8').trim().split('\\n').length === ${helpers.length}; } catch { return false; } };
const poll = setInterval(() => { if (ready()) { clearInterval(poll);
  require('http').createServer((q, r) => r.end('{}')).listen(Number(arg('--remote-debugging-port')), '127.0.0.1'); } }, 20);
process.on('SIGTERM', () => process.exit(0));
`, { mode: 0o755 });
  const started = () => (existsSync(pids) ? readFileSync(pids, 'utf8').trim().split('\n').map(Number) : []);
  const running = (pid) => {
    try {
      process.kill(pid, 0);
      return !existsSync('/proc/self/stat') || !/\) [ZX] /.test(readFileSync(`/proc/${pid}/stat`, 'latin1'));
    } catch {
      return false;
    }
  };
  t.after(() => {
    for (const pid of started().filter(running)) {
      process.kill(pid, 'SIGKILL');
    }
    rmSync(dir, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  });
  const child = spawn(process.execPath, [new URL('./gregale-browser.mjs', import.meta.url).pathname, '--prewarm'],
    { env: { ...process.env, GREGALE_BROWSER_CHROMIUM: chromium, GREGALE_BROWSER_PROFILE: profile } });
  let output = '';
  child.stdout.on('data', (b) => { output += b; });
  child.stderr.on('data', (b) => { output += b; });
  const code = await new Promise((r) => child.on('close', r));
  assert.equal(code, 0, output);
  assert.equal(started().length, helpers.length, 'the helpers did not start');
  assert.deepEqual(started().filter(running), [], 'a helper outlived the prewarm');
  assert.equal(existsSync(profile), false, 'the profile is left behind');
});

test('a navigation dropped by a network change is sent once more', async () => {
  const { navigateThroughNetworkChange } = await import('./gregale-browser.mjs');
  const answers = (list) => {
    const sent = [];
    return { sent, send: async (method, params) => (sent.push([method, params.url]), list[sent.length - 1]) };
  };
  const recovered = answers([{ errorText: 'net::ERR_NETWORK_CHANGED' }, { frameId: 'f1' }]);
  assert.deepEqual(await navigateThroughNetworkChange(recovered, 'https://example.com/', Infinity, 1), { frameId: 'f1' });
  assert.deepEqual(recovered.sent, [['Page.navigate', 'https://example.com/'], ['Page.navigate', 'https://example.com/']]);
  // Still changing: the second failure is the answer, not a third try.
  const still = answers([{ errorText: 'net::ERR_NETWORK_CHANGED' }, { errorText: 'net::ERR_NETWORK_CHANGED' }, { frameId: 'f2' }]);
  assert.equal((await navigateThroughNetworkChange(still, 'https://example.com/', Infinity, 1)).errorText, 'net::ERR_NETWORK_CHANGED');
  assert.equal(still.sent.length, 2);
  // Any other failure is the site's and is not retried.
  const other = answers([{ errorText: 'net::ERR_NAME_NOT_RESOLVED' }, { frameId: 'f3' }]);
  assert.equal((await navigateThroughNetworkChange(other, 'https://nope.invalid/', Infinity, 1)).errorText, 'net::ERR_NAME_NOT_RESOLVED');
  assert.equal(other.sent.length, 1);
  // No time left: the failure is the answer.
  const late = answers([{ errorText: 'net::ERR_NETWORK_CHANGED' }, { frameId: 'f4' }]);
  assert.equal((await navigateThroughNetworkChange(late, 'https://example.com/', Date.now(), 1)).errorText, 'net::ERR_NETWORK_CHANGED');
  assert.equal(late.sent.length, 1);
});
