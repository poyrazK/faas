// Tests gregale-browser's relay against a fake Chromium DevTools endpoint.
// Run with: node --test images/agent-base/gregale-browser.test.mjs
import assert from 'node:assert/strict';
import http from 'node:http';
import net from 'node:net';
import { test } from 'node:test';
import { mkdirSync, mkdtempSync, readdirSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

process.env.GREGALE_BROWSER_PORT = '19222';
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
