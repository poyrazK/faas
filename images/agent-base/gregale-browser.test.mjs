// Tests gregale-browser's relay against a fake Chromium DevTools endpoint.
// Run with: node --test images/agent-base/gregale-browser.test.mjs
import assert from 'node:assert/strict';
import http from 'node:http';
import net from 'node:net';
import { test } from 'node:test';
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

process.env.GREGALE_BROWSER_PORT = '19222';
process.env.GREGALE_BROWSER_MCP_PORT = '18931';
process.env.GREGALE_BROWSER_STATE = mkdtempSync(join(tmpdir(), 'gb-state-'));
const { MCP_TOOLS, mcpAct, mcpImage, mcpInlineSnapshot, mcpMessages, mcpResult, mcpServerArgs } = await import('./gregale-browser.mjs');
const { ACT_KEYS, PROFILE_SKIP, TABS_MAX, actArgs, copyProfile, fetchArgs, heldControl, liveMode, mayTakeControl, isLocal, liveArgs, liveInput, pageResult, reconcileTabs, refScript, relay,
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
// where the version goes; a high-density screenshot is one pixel per CSS
// pixel.
test('device user agents, client hints and screenshots', async () => {
  const { deviceUserAgent, localePageCommands, screenshotParams, userAgentMetadata } = await import('./gregale-browser.mjs');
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
  assert.deepEqual(screenshotParams({ x: 0, y: 120, width: 393, height: 852, dpr: 3 }),
    { format: 'jpeg', quality: 70, clip: { x: 0, y: 120, width: 393, height: 852, scale: 1 / 3 } });
  assert.deepEqual(screenshotParams({ x: 0, y: 0, width: 1280, height: 800, dpr: 1 }), { format: 'jpeg', quality: 70 });
  assert.deepEqual(screenshotParams(null), { format: 'jpeg', quality: 70 });
});
