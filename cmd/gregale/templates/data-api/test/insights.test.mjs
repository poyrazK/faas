import test from 'node:test'
import assert from 'node:assert/strict'
import http from 'node:http'
import { EventEmitter } from 'node:events'
import { createHash } from 'node:crypto'
import { createServer } from '../server.mjs'
import { runtimeConfig, slowQueryConfig } from '../config.mjs'
import { traceRequest, markDatabaseTimings, configureSlowQueries } from '../logging.mjs'

// Query insights (ADR-20261130200000): the owner-only index inventory and
// slow-query log lines.

const baseEnv = { DATABASE_URL: 'postgres://restricted:private-password@127.0.0.1:1/db', DATA_API_ISSUER: 'https://issuer.example', DATA_API_JWKS_URL: 'https://issuer.example/jwks', DATA_API_AUDIENCE: 'notes' }
const keyA = 'gdsk_' + 'A'.repeat(43), keyB = 'gdsk_' + 'B'.repeat(43)
const hash = key => createHash('sha256').update(key).digest('hex')

test('the slow-query threshold is 10 ms to 60 s, off when unset', () => {
  assert.equal(slowQueryConfig(undefined), null)
  assert.equal(slowQueryConfig('500'), 500)
  for (const bad of ['', '9', '0', '-5', '60001', '1e3', '500ms', '0500']) assert.throws(() => slowQueryConfig(bad), /slow-query/)
  assert.equal(runtimeConfig({ ...baseEnv, DATA_API_SLOW_QUERY_MS: '250' }).slowQueryMs, 250)
  assert.equal(runtimeConfig(baseEnv).slowQueryMs, null)
})

function traced(transactionMs, query) {
  const req = Object.assign(new EventEmitter(), { method: 'GET', url: '/rest/v1/orders?status=eq.paid', headers: {} })
  const res = Object.assign(new EventEmitter(), { statusCode: 200, headersSent: true, setHeader() {} })
  const logs = []
  traceRequest(req, res, record => logs.push(record))
  if (transactionMs !== null) markDatabaseTimings(res, { version: 1, source: 'engine_server_timing', state: 'observed', sql_execution: 'unknown', pool_wait: 'unknown',
    phases: { jwt: { duration_ms: 0.1, complete: true }, parse: { duration_ms: 0.1, complete: true }, plan: { duration_ms: 0.1, complete: true }, transaction: { duration_ms: transactionMs, complete: true }, response: { duration_ms: 0.1, complete: true } } })
  if (query) for (const symbol of Object.getOwnPropertySymbols(res)) if (typeof res[symbol]?.id === 'string') res[symbol].query = query
  res.emit('finish')
  return logs
}

test('a request slower than the threshold logs a data_api_slow_query line', t => {
  t.after(() => configureSlowQueries(null))
  configureSlowQueries(null)
  assert.equal(traced(900, null).length, 1, 'off without a threshold')
  configureSlowQueries(500)
  assert.equal(traced(499.9, null).length, 1)
  assert.equal(traced(null, null).length, 1, 'no database timings, no line')
  const logs = traced(512.3, { operation: 'api.orders', operation_kind: 'relation', query_shape_id: 'f'.repeat(64), query_shape: {}, schema_fingerprint: 'a'.repeat(64) })
  assert.equal(logs.length, 2)
  const [request, slow] = logs
  assert.equal(request.event, 'data_api_request')
  assert.deepEqual(Object.keys(slow).sort(), ['event', 'level', 'method', 'operation', 'query_shape_id', 'request_id', 'route', 'threshold_ms', 'time', 'transaction_ms'])
  assert.equal(slow.event, 'data_api_slow_query')
  assert.equal(slow.request_id, request.request_id)
  assert.equal(slow.transaction_ms, 512.3)
  assert.equal(slow.threshold_ms, 500)
  assert.equal(slow.operation, 'api.orders')
  assert.equal(slow.route, 'rest')
})

test('only the owner server key reads the index inventory', async t => {
  const config = runtimeConfig({ ...baseEnv, DATA_API_SERVER_KEY_A_SHA256: hash(keyA), DATA_API_SERVER_KEY_B_SHA256: hash(keyB), DATA_API_SERVER_KEY_B_PERMISSIONS: '{"version":1,"access":"read","relations":["api.notes"]}' })
  config.fingerprint = 'a'.repeat(64)
  config.functions = []
  config.snapshot = { tables: [{ schema: 'api', name: 'notes', columns: [] }] }
  const logs = []
  const server = createServer(config, async () => ({ sub: 'user-1', exp: 9999999999 }), 1, 1, record => logs.push(record))
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => { server.closeAllConnections(); server.close() })
  const get = (headers, method = 'GET') => fetch(`http://127.0.0.1:${server.address().port}/__gregale/indexes`, { method, headers })
  const code = async response => (await response.json()).code
  let response = await get({ Authorization: 'Bearer user-token' })
  assert.equal(response.status, 403)
  assert.equal(await code(response), 'data_api_indexes_owner_required')
  response = await get({ Authorization: `Bearer ${keyB}` })
  assert.equal(response.status, 403, 'a restricted server key is not the owner')
  response = await get({ Authorization: `Bearer ${keyA}`, Origin: 'https://app.example' })
  assert.equal(response.status, 403, 'never from a browser')
  response = await get({ Authorization: `Bearer ${keyA}` }, 'POST')
  assert.equal(response.status, 405)
  // The owner key gets through; this fixture has no database.
  response = await get({ Authorization: `Bearer ${keyA}` })
  assert.equal(response.status, 503)
  assert.equal(await code(response), 'data_api_indexes_unavailable')
  assert.equal(logs.at(-1).route, 'schema')
  assert.equal(logs.at(-1).code, 'data_api_indexes_unavailable')
})

test('the index inventory lists exposed tables only, from the live catalog', { skip: !process.env.DATA_API_TEST_DATABASE_URL }, async () => {
  const { readIndexes } = await import('../indexes.mjs')
  const pg = (await import('pg')).default
  const owner = new pg.Client({ connectionString: process.env.DATA_API_TEST_DATABASE_URL })
  await owner.connect()
  try {
    await owner.query(`DROP SCHEMA IF EXISTS insights_api CASCADE; CREATE SCHEMA insights_api;
      CREATE TABLE insights_api.orders (id int PRIMARY KEY, customer text, status text, created_at timestamptz);
      CREATE INDEX orders_customer_created ON insights_api.orders (customer, created_at DESC);
      CREATE INDEX orders_lower_status ON insights_api.orders (lower(status)) WHERE status IS NOT NULL;
      CREATE TABLE insights_api.hidden (id int PRIMARY KEY);
      CREATE TABLE insights_api.a1 (id int); CREATE TABLE insights_api.a2 (id int); CREATE TABLE insights_api.a3 (id int);
      INSERT INTO insights_api.orders SELECT g, 'c' || (g % 10), 'new', now() FROM generate_series(1, 50) g; ANALYZE insights_api.orders`)
    // More unexposed tables than the cap sort before the exposed one: it is
    // still listed, and the answer is not truncated.
    const snapshot = { tables: [{ schema: 'insights_api', name: 'orders' }] }
    const first = readIndexes(process.env.DATA_API_TEST_DATABASE_URL, snapshot, 2)
    assert.equal(readIndexes(process.env.DATA_API_TEST_DATABASE_URL, snapshot, 2), first, 'concurrent reads share one catalog read')
    const inventory = await first
    assert.equal(inventory.version, 1)
    assert.equal(inventory.truncated, false)
    assert.deepEqual(inventory.tables.map(t => t.name), ['orders'])
    const [orders] = inventory.tables
    assert.equal(orders.rows, 50)
    assert.ok(orders.size_bytes > 0)
    assert.deepEqual(orders.indexes.map(i => [i.name, i.columns, i.method, i.unique, i.primary, i.partial]), [
      ['orders_customer_created', ['customer', 'created_at'], 'btree', false, false, false],
      ['orders_lower_status', [''], 'btree', false, false, true],
      ['orders_pkey', ['id'], 'btree', true, true, false],
    ])
  } finally {
    await owner.query('DROP SCHEMA IF EXISTS insights_api CASCADE')
    await owner.end()
  }
})
