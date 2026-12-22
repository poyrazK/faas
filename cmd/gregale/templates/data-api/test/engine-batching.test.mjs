import test from 'node:test'
import assert from 'node:assert/strict'
import net from 'node:net'
import { once } from 'node:events'
import { createEngineBatching, engineBatchingReport, engineBatchingSupported, engineBatchingTarget, engineBatchingURL, withoutChannelBinding } from '../engine-batching.mjs'
import { runtimeConfig } from '../config.mjs'

// Engine batching (ADR-20261220183129) against a scripted database: which
// statements are answered by the proxy, and what the database is sent.

const message = (type, body = Buffer.alloc(0)) => { const out = Buffer.alloc(5 + body.length); out.write(type, 0, 'latin1'); out.writeInt32BE(4 + body.length, 1); body.copy(out, 5); return out }
const text = value => Buffer.concat([Buffer.from(value), Buffer.from([0])])
// statement is how the engine sends one statement: unnamed, described as a portal.
const statement = sql => Buffer.concat([
  message('P', Buffer.concat([text(''), text(sql), Buffer.from([0, 0])])),
  message('B', Buffer.concat([text(''), text(''), Buffer.from([0, 0, 0, 0, 0, 0])])),
  message('D', Buffer.concat([Buffer.from('P'), text('')])),
  message('E', Buffer.concat([text(''), Buffer.from([0, 0, 0, 0])])),
  message('S')])
function split(bytes) {
  const out = []
  for (let at = 0; at < bytes.length; at += 1 + bytes.readInt32BE(at + 1)) out.push({ type: String.fromCharCode(bytes[at]), body: bytes.subarray(at + 5, at + 1 + bytes.readInt32BE(at + 1)) })
  return out
}

// database answers every statement like PostgreSQL would and records each
// write it receives as the message types and statements in it.
async function database(t) {
  const batches = [], sockets = new Set()
  const server = net.createServer(socket => {
    let started = false, inTransaction = false, select = false
    sockets.add(socket)
    socket.on('error', () => {})
    socket.on('data', chunk => {
      if (!started) { started = true; socket.write(Buffer.concat([message('R', Buffer.alloc(4)), message('Z', Buffer.from('I'))])); return }
      const messages = split(chunk), replies = []
      batches.push({ types: messages.map(m => m.type).join(''), sql: messages.filter(m => m.type === 'P').map(m => m.body.toString('utf8', 1, m.body.indexOf(0, 1))) })
      for (const { type, body } of messages) {
        if (type === 'P') { const sql = body.toString('utf8', 1, body.indexOf(0, 1)); select = /^select/i.test(sql); if (/^BEGIN/.test(sql)) inTransaction = true; if (/^(COMMIT|ROLLBACK)/.test(sql)) inTransaction = false; replies.push(message('1')) }
        if (type === 'B') replies.push(message('2'))
        if (type === 'D') replies.push(select ? message('T', Buffer.from([0, 0])) : message('n'))
        if (type === 'E') replies.push(...(select ? [message('D', Buffer.from([0, 0]))] : []), message('C', text('FROM DATABASE')))
        if (type === 'S') replies.push(message('Z', Buffer.from(inTransaction ? 'T' : 'I')))
      }
      socket.write(Buffer.concat(replies))
    })
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => { for (const socket of sockets) socket.destroy(); return new Promise(resolve => server.close(resolve)) })
  return { batches, port: server.address().port }
}

// session logs in through the proxy; ask sends one statement and resolves
// with the answer up to ReadyForQuery.
async function session(t, url) {
  const target = new URL(url), socket = net.connect(Number(target.port), target.hostname)
  t.after(() => socket.destroy())
  let pending = Buffer.alloc(0), waiting = null
  socket.on('data', chunk => {
    pending = Buffer.concat([pending, chunk])
    const messages = split(pending)
    if (waiting && messages.at(-1)?.type === 'Z') { pending = Buffer.alloc(0); waiting(messages); waiting = null }
  })
  const answer = () => new Promise(resolve => { waiting = resolve })
  const startup = Buffer.concat([Buffer.alloc(4), Buffer.from([0, 3, 0, 0]), text('user'), text('u'), Buffer.from([0])]); startup.writeInt32BE(startup.length, 0)
  const ready = answer(); socket.write(startup); await ready
  return async sql => { const reply = answer(); socket.write(statement(sql)); const messages = await reply; return { types: messages.map(m => m.type).join(''), status: messages.at(-1).body.toString(), tag: messages.at(-2).body.toString('utf8', 0, messages.at(-2).body.length - 1) } }
}

const settled = () => new Promise(resolve => setTimeout(resolve, 50))

test('a read reaches the database as one batch and does not wait for its COMMIT', async t => {
  const db = await database(t), proxy = createEngineBatching({ connection: `postgres://u:p@127.0.0.1:${db.port}/d` })
  t.after(() => proxy.close())
  const ask = await session(t, await proxy.listen())
  assert.deepEqual(await ask('BEGIN ISOLATION LEVEL READ COMMITTED READ ONLY'), { types: '12nCZ', status: 'T', tag: 'BEGIN' })
  assert.deepEqual(await ask("select set_config('search_path', $1, true), set_config('role', $2, true)"), { types: '12TDCZ', status: 'T', tag: 'SELECT 1' })
  assert.deepEqual(await ask('select "gregale_data_api"."check_deadline_request"()'), { types: '12TDCZ', status: 'T', tag: 'SELECT 1' })
  assert.deepEqual(db.batches, [], 'nothing reached the database before the query')
  // The query's answer is the database's, without the held statements' answers.
  assert.deepEqual(await ask('select 1 from notes'), { types: '12TDCZ', status: 'T', tag: 'FROM DATABASE' })
  assert.equal(db.batches.length, 1)
  assert.equal(db.batches[0].types, 'PBDEPBDEPBDEPBDES')
  assert.deepEqual(db.batches[0].sql.map(sql => sql.split(/[ (]/)[0]), ['BEGIN', 'select', 'select', 'select'])
  assert.deepEqual(await ask('COMMIT'), { types: '12nCZ', status: 'I', tag: 'COMMIT' })
  await settled()
  assert.deepEqual(db.batches[1], { types: 'PBDES', sql: ['COMMIT'] })
  // The next transaction on the session is not confused by the late answer.
  await ask('BEGIN ISOLATION LEVEL READ COMMITTED READ ONLY')
  assert.equal((await ask('select 2 from notes')).tag, 'FROM DATABASE')
  assert.deepEqual(await ask('ROLLBACK'), { types: '12nCZ', status: 'I', tag: 'ROLLBACK' })
  const counts = proxy.counts()
  assert.deepEqual([counts.transactions, counts.heldStatements, counts.backgroundEnds, counts.backgroundEndErrors], [2, 4, 2, 0])
  assert.deepEqual(engineBatchingReport(counts), { state: 'on', transactions: 2, background_ends: 2, background_end_errors: 0, passed_through: 0 })
})

test('a write waits for the database to answer its COMMIT', async t => {
  const db = await database(t), proxy = createEngineBatching({ connection: `postgres://u:p@127.0.0.1:${db.port}/d` })
  t.after(() => proxy.close())
  const ask = await session(t, await proxy.listen())
  await ask('BEGIN ISOLATION LEVEL READ COMMITTED READ WRITE')
  await ask("select set_config('role', $1, true)")
  assert.equal((await ask('insert into notes default values')).tag, 'FROM DATABASE')
  assert.deepEqual(await ask('COMMIT'), { types: '12nCZ', status: 'I', tag: 'FROM DATABASE' })
  assert.equal(proxy.counts().backgroundEnds, 0)
})

test('a transaction that never ran a query never reaches the database, and other statements pass unchanged', async t => {
  const db = await database(t), proxy = createEngineBatching({ connection: `postgres://u:p@127.0.0.1:${db.port}/d` })
  t.after(() => proxy.close())
  const ask = await session(t, await proxy.listen())
  await ask('BEGIN ISOLATION LEVEL READ COMMITTED READ ONLY')
  assert.deepEqual(await ask('COMMIT'), { types: '12nCZ', status: 'I', tag: 'COMMIT' })
  assert.deepEqual(db.batches, [])
  // Outside a transaction the settings statement is not held.
  assert.equal((await ask("select set_config('role', $1, true)")).tag, 'FROM DATABASE')
  assert.equal((await ask('select version()')).tag, 'FROM DATABASE')
  assert.deepEqual(db.batches.map(b => b.types), ['PBDES', 'PBDES'])
  assert.equal(proxy.counts().passedThrough, 2)
})

test('the engine is pointed at loopback and the proxy keeps the database address and TLS requirement', () => {
  const connection = 'postgresql://role:p%40ss@db.example.com:6543/app?sslmode=verify-full&sslrootcert=/etc/ca.pem&channel_binding=require&hostaddr=192.0.2.7&application_name=api'
  assert.deepEqual(engineBatchingTarget(connection), { host: 'db.example.com', address: '192.0.2.7', port: 6543, secure: true, rootFile: '/etc/ca.pem' })
  assert.equal(engineBatchingURL(connection, 7001), 'postgresql://role:p%40ss@127.0.0.1:7001/app?application_name=api&sslmode=disable&gssencmode=disable')
  assert.deepEqual(engineBatchingTarget('postgres://u:p@localhost/d'), { host: 'localhost', address: 'localhost', port: 5432, secure: false, rootFile: null })
})

test('only a plain or name-verified TCP connection is batched', () => {
  for (const [connection, want] of [
    ['postgres://u:p@localhost/d', true], ['postgres://u:p@localhost/d?sslmode=disable', true], ['postgres://u:p@db.example.com/d?sslmode=verify-full', true],
    ['postgres://u:p@localhost/d?sslmode=require', false], ['postgres://u:p@localhost/d?sslmode=prefer', false], ['postgres://u:p@db.example.com/d?sslmode=verify-ca', false],
    ['postgres://u:p@db.example.com/d?sslmode=verify-full&sslcert=/c.pem', false], ['postgres:///d?host=/var/run/postgresql', false], ['not a url', false],
  ]) assert.equal(engineBatchingSupported(connection), want, connection)
})

test('engine batching is on unless set to 0, and other values are refused', () => {
  const env = { DATABASE_URL: 'postgres://restricted:p@localhost/db', DATA_API_ISSUER: 'https://issuer.example', DATA_API_JWKS_URL: 'https://issuer.example/jwks', DATA_API_AUDIENCE: 'notes' }
  assert.equal(runtimeConfig(env).engineBatching, true)
  assert.equal(runtimeConfig({ ...env, DATA_API_ENGINE_BATCHING: '1' }).engineBatching, true)
  assert.equal(runtimeConfig({ ...env, DATA_API_ENGINE_BATCHING: '0' }).engineBatching, false)
  assert.throws(() => runtimeConfig({ ...env, DATA_API_ENGINE_BATCHING: 'on' }), /engine batching/)
})

// Neon, like any PostgreSQL server reached over TLS, offers SCRAM-SHA-256-PLUS.
// The engine speaks to the proxy without TLS, and libpq refuses a server that
// offers channel binding there, so the proxy never relays it.
const sasl = (...names) => message('R', Buffer.concat([Buffer.from([0, 0, 0, 10]), ...names.map(text), Buffer.from([0])]))
const mechanisms = raw => raw.toString('utf8', 9).split('\0').filter(Boolean)

test('the engine is never offered channel binding it cannot use', async t => {
  assert.deepEqual(mechanisms(withoutChannelBinding(sasl('SCRAM-SHA-256-PLUS', 'SCRAM-SHA-256'))), ['SCRAM-SHA-256'])
  assert.deepEqual(withoutChannelBinding(sasl('SCRAM-SHA-256')), sasl('SCRAM-SHA-256'))
  // A server offering only binding is left to refuse the engine as before.
  assert.deepEqual(withoutChannelBinding(sasl('SCRAM-SHA-256-PLUS')), sasl('SCRAM-SHA-256-PLUS'))
  const md5 = message('R', Buffer.from([0, 0, 0, 5, 1, 2, 3, 4]))
  assert.deepEqual(withoutChannelBinding(md5), md5)

  // Through the proxy: the database offers both, the engine sees one.
  const server = net.createServer(socket => {
    socket.on('error', () => {})
    socket.once('data', () => socket.write(sasl('SCRAM-SHA-256-PLUS', 'SCRAM-SHA-256')))
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  const proxy = createEngineBatching({ connection: `postgres://u:p@127.0.0.1:${server.address().port}/d` })
  t.after(async () => { await proxy.close(); server.close() })
  const target = new URL(await proxy.listen())
  const socket = net.connect(Number(target.port), target.hostname)
  t.after(() => socket.destroy())
  const startup = Buffer.concat([Buffer.alloc(4), Buffer.from([0, 3, 0, 0]), text('user'), text('u'), Buffer.from([0])]); startup.writeInt32BE(startup.length, 0)
  socket.write(startup)
  const [reply] = await once(socket, 'data')
  assert.deepEqual(mechanisms(reply), ['SCRAM-SHA-256'])
})
