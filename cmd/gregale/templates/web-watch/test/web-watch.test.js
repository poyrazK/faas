import test, { after, before, beforeEach } from 'node:test';
import assert from 'node:assert/strict';
import { once } from 'node:events';
import { readFile } from 'node:fs/promises';
import { createHmac } from 'node:crypto';
import { PGlite } from '@electric-sql/pglite';
import { Client, StreamableHTTPClientTransport } from '@modelcontextprotocol/client';
import { app } from '../server.js';
import { create, history, list, pause, remove, tick } from '../watches.js';
import { change, normalize, snapshot } from '../compare.js';
import { fetchPage, publicURL, resolvePublic, search } from '../fetch.js';

const config = {
  token: 'a'.repeat(32), hosted: true, webhookURL: 'https://agent.example/wake',
  webhookSecret: 'b'.repeat(32), searchURL: 'https://search.example/results', searchToken: 'only-for-search',
};
const url = 'https://shop.example/store';
const spec = { kind: 'url', url, interval_minutes: 15, selector: '.price', condition: 'value < 100' };
const html = text => ({ html: true, text });
const response = text => ({ status: 200, headers: { 'content-type': 'text/html' }, text });

let db;
before(async () => {
  db = await PGlite.create();
  const sql = await readFile(new URL('../schema.sql', import.meta.url), 'utf8');
  await db.exec(sql);
  await db.exec(sql);
});
after(async () => db.close());
beforeEach(async () => db.exec('TRUNCATE web_watches CASCADE'));
const due = () => db.exec("UPDATE web_watches SET last_check = now() - interval '1 hour', next_check = now()");

test('real MCP client, durable baseline, threshold crossing, signed retry, pause, resume and delete', async t => {
  let price = '120', accept = false;
  const attempts = [];
  const send = async (target, options) => {
    if (target.href === config.webhookURL) {
      attempts.push(options);
      return { status: accept ? 204 : 503 };
    }
    if (target.pathname === '/robots.txt') return { status: 404 };
    return response(price ? '<span class="price">$' + price + '</span>' : '<div>missing</div>');
  };
  const server = app(fn => fn(db), config, send).listen(0, '127.0.0.1');
  await once(server, 'listening');
  t.after(() => server.close());
  const base = 'http://127.0.0.1:' + server.address().port;
  const post = (path, headers = {}) => fetch(base + path, { method: 'POST', headers });
  const cron = { 'x-faas-invocation-source': 'cron' };
  assert.equal((await post('/mcp', cron)).status, 401);
  assert.equal((await post('/tick')).status, 401);
  assert.equal((await post('/mcp', { origin: 'https://example.com' })).status, 403);
  // Gregale's current client sends a self-contained request without initialize.
  const version = '2026-07-28';
  const modern = await fetch(base + '/mcp', {
    method: 'POST',
    headers: { authorization: 'Bearer ' + config.token, 'content-type': 'application/json',
      accept: 'application/json, text/event-stream', 'mcp-protocol-version': version,
      'mcp-method': 'tools/call', 'mcp-name': 'gregale_list_watches' },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call',
      params: { name: 'gregale_list_watches', arguments: {}, _meta: {
        'io.modelcontextprotocol/protocolVersion': version,
        'io.modelcontextprotocol/clientInfo': { name: 'gregale-test', version: '1' },
        'io.modelcontextprotocol/clientCapabilities': {},
      } } }),
  });
  assert.equal(modern.status, 200);
  assert.deepEqual((await modern.json()).result.structuredContent.watches, []);
  const client = new Client({ name: 'watch-test', version: '1.0.0' });
  await client.connect(new StreamableHTTPClientTransport(new URL(base + '/mcp'), {
    requestInit: { headers: { authorization: 'Bearer ' + config.token } },
  }));
  t.after(() => client.close());
  const catalog = await client.listTools();
  assert.deepEqual(catalog.tools.map(tool => tool.name).sort(), [
    'gregale_delete_watch', 'gregale_get_watch_changes', 'gregale_list_watches',
    'gregale_pause_watch', 'gregale_watch_search', 'gregale_watch_url',
  ]);
  const call = async (name, args = {}) => {
    const result = await client.callTool({ name: 'gregale_' + name, arguments: args });
    assert.ok(!result.isError, JSON.stringify(result.content));
    return result.structuredContent;
  };
  const input = { url, interval: '15m', selector: '.price', condition: 'value < 100' };
  const { id } = await call('watch_url', input);
  assert.equal((await call('watch_url', input)).id, id);
  assert.equal((await call('list_watches')).watches.length, 1);
  const read = () => call('get_watch_changes', { id });
  const check = async next => {
    price = next;
    await due();
    const result = await post('/tick', cron);
    assert.equal(result.status, 200);
    return (await result.json()).checked;
  };
  assert.equal(await check('120'), 1);
  assert.equal((await read()).watch.initialized, true);
  assert.equal((await (await post('/tick', cron)).json()).checked, 0);
  await check('120');
  await check(null);
  assert.match((await read()).watch.last_error, /Selector/);
  assert.equal(attempts.length, 0);
  await check('90');
  const [event] = (await read()).changes;
  assert.equal(event.details.before.excerpt, '$120');
  assert.equal(event.details.after.excerpt, '$90');
  assert.equal(event.delivery, 'pending');
  assert.equal(JSON.parse(attempts[0].body).id, event.id);
  assert.equal(attempts[0].headers['x-watch-signature'],
    'sha256=' + createHmac('sha256', config.webhookSecret).update(attempts[0].body).digest('hex'));
  assert.ok(!attempts[0].body.includes('$90'));
  await call('pause_watch', { id });
  await db.exec('UPDATE web_watch_changes SET retry_at = now()');
  assert.equal(await check('130'), 0);
  assert.equal(attempts.length, 1);
  await call('pause_watch', { id, paused: false });
  accept = true;
  await check('80');
  assert.equal(attempts[1].body, attempts[0].body);
  assert.equal((await read()).changes[0].delivery, 'delivered');
  await check('130');
  await check('70');
  assert.equal((await read()).changes.length, 2);
  assert.equal(attempts.length, 3);
  await call('delete_watch', { id });
  assert.equal((await db.query('SELECT * FROM web_watch_changes')).rows.length, 0);
  await call('watch_search', { query: 'Gregale releases' });
  assert.equal((await call('list_watches')).watches[0].spec.kind, 'search');
});

test('search ignores ordering and duplicate links and reports additions and removals', async () => {
  const { id } = await create(db, { kind: 'search', query: 'release notes', interval_minutes: 20 }, config);
  for (const paths of [['1','2'], ['2','1','2'], ['1','3']]) {
    await due();
    await tick(db, { ...config, webhookURL: null }, async (target, options) => {
      assert.equal(target.searchParams.get('q'), 'release notes');
      assert.equal(options.headers.authorization, 'Bearer only-for-search');
      return response(JSON.stringify({ results: paths.map(path => ({ url: 'https://docs.example/' + path })) }));
    });
  }
  const { changes } = await history(db, { id, limit: 10 });
  assert.equal(changes.length, 1);
  assert.equal(changes[0].delivery, 'history_only');
  assert.deepEqual(changes[0].details, { added: ['https://docs.example/3'], added_count: 1,
    removed: ['https://docs.example/2'], removed_count: 1 });
  await assert.rejects(search('test', {}, null), /WATCH_SEARCH_URL/);
});

test('overlapping ticks and late responses cannot undo pause or deletion', async () => {
  const { id } = await create(db, spec, config);
  const second = await create(db, { ...spec, url: url + '/second' }, config);
  let started, finish;
  const waiting = new Promise(resolve => { started = resolve; });
  const page = new Promise(resolve => { finish = resolve; });
  const first = tick(db, config, async target => {
    if (target.pathname === '/robots.txt') return { status: 404 };
    started();
    return page;
  });
  await waiting;
  assert.equal((await tick(db, config, () => assert.fail('duplicate fetch'))).checked, 0);
  await pause(db, { id, paused: true });
  await remove(db, second);
  finish(response('<b class="price">90</b>'));
  await first;
  const { watches } = await list(db);
  assert.equal(watches.length, 1);
  assert.equal(watches[0].initialized, false);
  assert.equal(watches[0].paused, true);
});

test('text and selector normalization, thresholds and quiet rechecks', () => {
  const page = html('<div><b class="price"> $1,299.99 </b></div><script>ignored</script><p hidden>ignored</p>');
  assert.equal(snapshot(page, {}).excerpt, '$1,299.99');
  assert.equal(snapshot(page, spec).matches, false);
  assert.equal(snapshot(html('Hello'), {}).excerpt, 'Hello');
  const selected = { selector: '.price' };
  const same = html('<span class="price">$1,299.99</span><p>new banner</p>');
  assert.equal(change(snapshot(page, selected), snapshot(same, selected)), null);
  const word = { contains: 'In stock' };
  const available = snapshot(html('in   stock!'), word);
  assert.equal(change(null, available), null);
  assert.ok(change(snapshot(html('Sold out'), word), available));
  assert.throws(() => snapshot(html('<b class="price">10 to 20</b>'), spec), /single number/);
  assert.throws(() => normalize({ ...spec, selector: '*:has(*)' }, {}), /selectors/);
  assert.throws(() => normalize({ ...spec, condition: 'eval(0)' }, {}), /condition/);
});

test('public destinations only, including redirects, robots and DNS answers', async () => {
  for (const raw of ['http://127.0.0.1', 'http://[::1]', 'http://[::ffff:127.0.0.1]',
    'http://169.254.169.254', 'https://user:pass@example.com', 'file:///x', 'https://site.example:8080']) {
    assert.throws(() => publicURL(raw));
  }
  await assert.rejects(resolvePublic('example.com', async () => [
    { address: '1.1.1.1' }, { address: '192.168.0.5' },
  ]), /not public/);
  await assert.rejects(fetchPage(url, null, async target => target.pathname === '/robots.txt'
    ? { status: 404 } : { status: 302, headers: { location: 'http://localhost' } }), /public/);
  let count = 0;
  await assert.rejects(fetchPage(url, null, async () => {
    count++;
    return response('User-agent: *\nDisallow: /store');
  }), /robots/);
  assert.equal(count, 1);
});

test('expired claims recover, deliveries stop retrying, history remains bounded', async () => {
  const { id } = await create(db, spec, config);
  const send = async target => {
    if (target.href === config.webhookURL) return { status: 500 };
    if (target.pathname === '/robots.txt') return { status: 404 };
    return response('<b class="price">$110</b>');
  };
  await db.exec("UPDATE web_watches SET lease = gen_random_uuid(), lease_until = now() + interval '1 minute'");
  assert.equal((await tick(db, config, send)).checked, 0);
  await db.exec("UPDATE web_watches SET lease_until = now() - interval '1 minute'");
  assert.equal((await tick(db, config, send)).checked, 1);
  assert.equal((await list(db)).watches[0].initialized, true);
  await db.query("INSERT INTO web_watch_changes (watch_id, details, delivery) VALUES ($1, '{}', 'pending')", [id]);
  for (let i = 0; i < 7; i++) {
    await db.exec('UPDATE web_watch_changes SET retry_at = now()');
    await tick(db, config, send);
  }
  const [failed] = (await history(db, { id, limit: 1 })).changes;
  assert.equal(failed.delivery, 'failed');
  assert.equal(failed.attempts, 6);
  await db.query("INSERT INTO web_watch_changes (watch_id, details, delivery) SELECT $1, '{}', 'delivered' FROM generate_series(1,60)", [id]);
  await tick(db, config, send);
  assert.equal((await db.query('SELECT id FROM web_watch_changes')).rows.length, 50);
});

test('local ticks require a bearer and a broken deployment cannot start open', async t => {
  assert.throws(() => app(() => {}, {}), /WATCH_TOKEN/);
  assert.throws(() => app(() => {}, { ...config, webhookSecret: '' }), /WATCH_WEBHOOK_SECRET/);
  const server = app(fn => fn(db), { ...config, hosted: false }).listen(0, '127.0.0.1');
  await once(server, 'listening');
  t.after(() => server.close());
  const endpoint = 'http://127.0.0.1:' + server.address().port + '/tick';
  const post = headers => fetch(endpoint, { method: 'POST', headers });
  assert.equal((await post({ 'x-faas-invocation-source': 'cron' })).status, 401);
  assert.equal((await post({ authorization: 'Bearer ' + config.token })).status, 200);
});
