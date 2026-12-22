import net from 'node:net'
import tls from 'node:tls'
import { readFileSync } from 'node:fs'

// Engine batching (ADR-20261220183129). PostgREST sends a request's
// transaction as separate statements and waits for each answer: BEGIN, the
// request settings, an optional pre-request check, the query, COMMIT. With the
// database a network away, each wait is a round trip, and the round trips are
// most of a request's time.
//
// This is a PostgreSQL wire proxy on loopback between the engine and the
// database. It answers the statements whose answer is known in advance
// itself, holds them back, and sends them together with the query, so the
// database sees the same statements in the same order in one round trip:
//
//   BEGIN                  answered here, held
//   select set_config(...) answered here, held
//   pre-request check      answered here, held
//   the query              sent with everything held, in one batch
//   COMMIT                 read-only: answered here, sent in the background
//                          read-write: sent and waited for
//   ROLLBACK               answered here, sent in the background
//
// The held statements lose their own Sync, so an error in any of them makes
// the database skip the query; the engine then receives that error as the
// query's answer. A read-only transaction has nothing to make durable, so
// its COMMIT's answer carries no information the request needs. Anything
// this proxy does not recognise passes through unchanged.

const sslRequestCode = 80877103, gssRequestCode = 80877104, cancelRequestCode = 80877102

const message = (type, body = Buffer.alloc(0)) => {
  const out = Buffer.alloc(5 + body.length)
  out.write(type, 0, 'latin1'); out.writeInt32BE(4 + body.length, 1); body.copy(out, 5)
  return out
}
const text = value => Buffer.concat([Buffer.from(value, 'utf8'), Buffer.from([0])])
const readyFor = status => message('Z', Buffer.from(status, 'latin1'))
const parseComplete = message('1'), bindComplete = message('2'), noData = message('n'), sync = message('S')
const commandReply = (tag, status) => Buffer.concat([parseComplete, bindComplete, noData, message('C', text(tag)), readyFor(status)])

// rowReply is the answer to a one-row SELECT whose values the engine does not
// read: every column is NULL. oid is the column type (text 25, void 2278).
function rowReply(name, oid, columns) {
  const count = Buffer.alloc(2); count.writeInt16BE(columns, 0)
  const fields = [count], row = [count]
  for (let i = 0; i < columns; i++) {
    const field = Buffer.alloc(18)
    field.writeInt32BE(0, 0); field.writeInt16BE(0, 4); field.writeInt32BE(oid, 6); field.writeInt16BE(-1, 10); field.writeInt32BE(-1, 12); field.writeInt16BE(0, 16)
    fields.push(text(name), field)
    const empty = Buffer.alloc(4); empty.writeInt32BE(-1, 0); row.push(empty)
  }
  return Buffer.concat([parseComplete, bindComplete, message('T', Buffer.concat(fields)), message('D', Buffer.concat(row)), message('C', text('SELECT 1')), readyFor('T')])
}

// The statements the engine sends that are answered here, by their SQL text.
const beginPattern = /^BEGIN\b/
const endPattern = /^(COMMIT|ROLLBACK)\b/
const settingsPattern = /^select set_config\(/
const preRequestPattern = /^select "gregale_data_api"\."check_(deadline_|pipeline_)?request"\(\)$/
const heldBegin = ['1', '2', 'n', 'C'], heldRow = ['1', '2', 'T', 'D', 'C']

// frames calls onMessage with each whole typed message of a byte stream.
function frames(onMessage) {
  let pending = null
  return chunk => {
    pending = pending ? Buffer.concat([pending, chunk]) : chunk
    while (pending.length >= 5) {
      const length = pending.readInt32BE(1)
      if (length < 4) throw new Error('Invalid PostgreSQL message length')
      if (pending.length < 1 + length) return
      onMessage(String.fromCharCode(pending[0]), pending.subarray(0, 1 + length))
      pending = pending.subarray(1 + length)
    }
    if (pending.length === 0) pending = null
  }
}

// withoutChannelBinding removes SCRAM-SHA-256-PLUS from the mechanisms a
// database offers. The proxy, not the engine, holds the TLS session, so the
// engine cannot bind to its channel, and libpq refuses a server that offers
// it over the plain loopback connection ("server offered SCRAM-SHA-256-PLUS
// authentication over a non-SSL connection"), as Neon does. Without it the
// engine authenticates with SCRAM-SHA-256, which every SCRAM server accepts
// from a client that does not support binding. The database is still
// verified by name over TLS by the proxy. Other messages pass unchanged.
export function withoutChannelBinding(raw) {
  if (raw.length < 9 || raw.readInt32BE(5) !== 10) return raw
  const names = raw.toString('utf8', 9, raw.length).split('\0').filter(Boolean)
  const kept = names.filter(name => name !== 'SCRAM-SHA-256-PLUS')
  if (kept.length === names.length || kept.length === 0) return raw
  const code = Buffer.alloc(4); code.writeInt32BE(10, 0)
  return message('R', Buffer.concat([code, ...kept.map(text), Buffer.from([0])]))
}

// statementOf returns the SQL of a batch that is exactly one unnamed
// statement run through an unnamed portal (Parse, Bind, Describe portal,
// Execute, Sync), the only shape answered here; otherwise ''.
function statementOf(batch) {
  if (batch.length !== 5 || batch.map(m => m.type).join('') !== 'PBDES') return ''
  const parse = batch[0].raw, bind = batch[1].raw, describe = batch[2].raw
  // Unnamed statement, unnamed portal, and a Describe of the portal.
  if (parse[5] !== 0 || bind[5] !== 0 || bind[6] !== 0 || describe[5] !== 0x50 || describe[6] !== 0) return ''
  const end = parse.indexOf(0, 6)
  return end < 0 ? '' : parse.toString('utf8', 6, end)
}

// engineBatchingTarget reads where the database is from its connection URL.
export function engineBatchingTarget(connection) {
  const url = new URL(connection)
  const host = url.hostname.replace(/^\[|\]$/g, '')
  // hostaddr is libpq's address to dial; the name is still what TLS verifies.
  return { host, address: url.searchParams.get('hostaddr') || host, port: Number(url.port || 5432), secure: url.searchParams.get('sslmode') === 'verify-full',
    rootFile: url.searchParams.get('sslrootcert') }
}

// engineBatchingSupported reports whether the proxy can stand in for the
// engine's own connection: a TCP host reached in the clear (a local database)
// or over TLS verified by name (every remote one). Other TLS modes and Unix
// sockets keep the engine's direct connection.
export function engineBatchingSupported(connection) {
  let url
  try { url = new URL(connection) } catch { return false }
  const mode = url.searchParams.get('sslmode')
  return Boolean(url.hostname) && !url.searchParams.has('host') && !url.searchParams.has('sslcert') && (mode === null || mode === 'disable' || mode === 'verify-full')
}

// engineBatchingReport is the readiness view of the proxy's counts since the
// runtime started: transactions batched, read commits and rollbacks sent
// without waiting and how many of them the database refused, and statements
// that passed through unbatched.
export function engineBatchingReport(counts) {
  return { state: 'on', transactions: counts.transactions, background_ends: counts.backgroundEnds,
    background_end_errors: counts.backgroundEndErrors, passed_through: counts.passedThrough }
}

// trustedRoots is the store the runtime verifies the database with: Node's
// bundled roots plus NODE_EXTRA_CA_CERTS, or the connection's own sslrootcert.
export function trustedRoots(target, env) {
  if (target.rootFile) return [readFileSync(target.rootFile, 'utf8')]
  let extra = ''
  // Node also starts without an unreadable NODE_EXTRA_CA_CERTS file.
  try { extra = env.NODE_EXTRA_CA_CERTS ? readFileSync(env.NODE_EXTRA_CA_CERTS, 'utf8') : '' } catch {}
  return [...tls.rootCertificates, extra].filter(Boolean)
}

// engineBatchingURL is the connection URL the engine uses instead: the same
// role, password and database on the loopback listener, without TLS (the
// proxy holds the verified TLS session to the database).
export function engineBatchingURL(connection, port) {
  const url = new URL(connection)
  url.hostname = '127.0.0.1'; url.port = String(port)
  for (const key of ['sslmode', 'sslrootcert', 'sslcert', 'sslkey', 'channel_binding', 'gssencmode', 'hostaddr']) url.searchParams.delete(key)
  url.searchParams.set('sslmode', 'disable')
  url.searchParams.set('gssencmode', 'disable')
  return url.toString()
}

export function createEngineBatching({ connection, env = process.env, connectTimeoutMs = 10000 }) {
  const target = engineBatchingTarget(connection)
  const roots = target.secure ? trustedRoots(target, env) : null
  const counts = { transactions: 0, heldStatements: 0, backgroundEnds: 0, backgroundEndErrors: 0, batchesSent: 0, passedThrough: 0, connections: 0 }
  const sockets = new Set()

  // dial opens the database connection, with verified TLS when required.
  function dial(onReady, onFail) {
    const raw = net.connect({ host: target.address, port: target.port })
    raw.setNoDelay(true)
    const timer = setTimeout(() => raw.destroy(new Error('Database connection timed out')), connectTimeoutMs)
    raw.once('error', error => { clearTimeout(timer); onFail(error) })
    raw.once('connect', () => {
      if (!target.secure) { clearTimeout(timer); onReady(raw); return }
      const request = Buffer.alloc(8); request.writeInt32BE(8, 0); request.writeInt32BE(sslRequestCode, 4)
      raw.write(request)
      raw.once('data', answer => {
        // A database that will not speak TLS is never used in the clear.
        if (answer.length !== 1 || answer[0] !== 0x53) { clearTimeout(timer); raw.destroy(); onFail(new Error('Database refused TLS')); return }
        const secure = tls.connect({ socket: raw, servername: net.isIP(target.host) ? undefined : target.host, host: target.host, ca: roots })
        secure.once('error', error => { clearTimeout(timer); onFail(error) })
        secure.once('secureConnect', () => { clearTimeout(timer); onReady(secure) })
      })
    })
    return raw
  }

  function serve(client) {
    counts.connections++
    client.setNoDelay(true)
    sockets.add(client)
    let upstream = null, closed = false
    let started = false   // the database has reported ReadyForQuery once
    let batch = []        // client messages of the batch being read
    let held = null       // { parts: [Buffer], skip: [type] } answered here, not yet sent
    let readOnly = false
    const expected = []   // one entry per Sync sent to the database, in order
    const early = []      // client bytes that arrived before the database connection
    const close = () => {
      if (closed) return
      closed = true
      sockets.delete(client); client.destroy()
      if (upstream) { sockets.delete(upstream); upstream.destroy() }
    }
    client.on('error', close); client.on('close', close)

    // Writes respect the other side's pace: a slow reader pauses its source.
    const toClient = bytes => { if (!closed && !client.write(bytes) && upstream) { upstream.pause(); client.once('drain', () => upstream.resume()) } }
    const toDatabase = bytes => { counts.batchesSent++; if (!closed && !upstream.write(bytes)) { client.pause(); upstream.once('drain', () => client.resume()) } }

    const fromDatabase = frames((type, raw) => {
      if (!started) { toClient(type === 'R' ? withoutChannelBinding(raw) : raw); if (type === 'Z') started = true; return }
      const entry = expected[0]
      if (!entry) { toClient(raw); return }
      if (entry.background) {
        if (type === 'E') counts.backgroundEndErrors++
        if (type === 'Z') expected.shift()
        return
      }
      if (entry.skip.length > 0) {
        if (type === entry.skip[0]) { entry.skip.shift(); return }
        // Notices and parameter changes may arrive in between. Anything else
        // is the error of a held statement: it and what follows pass on.
        if (type !== 'N' && type !== 'S' && type !== 'A') entry.skip.length = 0
      }
      toClient(raw)
      if (type === 'Z') expected.shift()
    })

    const hold = (body, skip, reply) => {
      counts.heldStatements++
      held = { parts: [...(held?.parts ?? []), body], skip: [...(held?.skip ?? []), ...skip] }
      toClient(reply)
    }
    function dispatch() {
      const sql = statementOf(batch)
      const types = batch.map(m => m.type).join('')
      const all = Buffer.concat(batch.map(m => m.raw))
      const body = sql ? Buffer.concat(batch.slice(0, -1).map(m => m.raw)) : null
      batch = []
      if (sql && !held && beginPattern.test(sql)) {
        counts.transactions++
        readOnly = /\bREAD ONLY\b/.test(sql)
        hold(body, heldBegin, commandReply('BEGIN', 'T'))
        return
      }
      if (sql && endPattern.test(sql)) {
        const tag = sql.startsWith('ROLLBACK') ? 'ROLLBACK' : 'COMMIT'
        if (held) {
          // Nothing of this transaction reached the database.
          held = null
          toClient(commandReply(tag, 'I'))
          return
        }
        if (tag === 'ROLLBACK' || readOnly) {
          counts.backgroundEnds++
          toClient(commandReply(tag, 'I'))
          expected.push({ background: true }); toDatabase(all)
          return
        }
        expected.push({ skip: [] }); toDatabase(all)
        return
      }
      if (sql && held && settingsPattern.test(sql)) { hold(body, heldRow, rowReply('set_config', 25, sql.split('set_config(').length - 1)); return }
      if (sql && held && preRequestPattern.test(sql)) { hold(body, heldRow, rowReply(sql.slice(sql.lastIndexOf('."') + 2, -3), 2278, 1)); return }
      if (held && types.endsWith('S')) {
        expected.push({ skip: held.skip }); toDatabase(Buffer.concat([...held.parts, all])); held = null
        return
      }
      if (held) {
        // Not a batch the held statements can ride with: they go first.
        expected.push({ background: true }); toDatabase(Buffer.concat([...held.parts, sync])); held = null
      }
      counts.passedThrough++
      if (types.endsWith('S') || types.endsWith('Q')) expected.push({ skip: [] })
      toDatabase(all)
    }
    const fromClient = frames((type, raw) => {
      batch.push({ type, raw })
      // Sync, simple Query, Terminate and Flush each end what the client sends
      // before it waits; copy data is never held back.
      if (type === 'S' || type === 'Q' || type === 'X' || type === 'H' || type === 'd' || type === 'c' || type === 'f') dispatch()
    })

    let opening = true
    function onClientData(chunk) {
      try {
        if (!upstream) { early.push(chunk); return }
        if (started) { fromClient(chunk); return }
        // Before the session is ready the client speaks startup and
        // authentication, which pass through as they are.
        upstream.write(chunk)
      } catch { close() }
    }
    client.on('data', chunk => {
      if (opening) {
        // TLS and GSS encryption are refused on loopback; a cancel request
        // is forwarded on its own connection.
        if (chunk.length === 8 && [sslRequestCode, gssRequestCode].includes(chunk.readInt32BE(4))) { client.write('N'); return }
        opening = false
        if (chunk.length === 16 && chunk.readInt32BE(4) === cancelRequestCode) {
          const cancel = dial(socket => { sockets.add(socket); socket.end(chunk); socket.once('close', () => sockets.delete(socket)) }, () => {})
          cancel.once('close', close)
          return
        }
        dial(socket => {
          if (closed) { socket.destroy(); return }
          upstream = socket
          sockets.add(upstream)
          upstream.on('data', bytes => { try { fromDatabase(bytes) } catch { close() } })
          upstream.on('error', close); upstream.on('close', close)
          for (const bytes of early.splice(0)) onClientData(bytes)
        }, close)
      }
      onClientData(chunk)
    })
  }

  const server = net.createServer(serve)
  return {
    // listen starts the loopback listener and returns the engine's URL.
    listen: () => new Promise((resolve, reject) => {
      server.once('error', reject)
      server.listen(0, '127.0.0.1', () => { server.off('error', reject); resolve(engineBatchingURL(connection, server.address().port)) }) // gregale:local-only — the engine's own database proxy inside the VM, never gateway traffic
    }),
    // closeConnections ends every session: a VM snapshot must not capture one.
    closeConnections() { for (const socket of sockets) socket.destroy() },
    close() { for (const socket of sockets) socket.destroy(); return new Promise(resolve => server.close(resolve)) },
    counts: () => ({ ...counts }),
  }
}
