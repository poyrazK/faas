import test from 'node:test'
import assert from 'node:assert/strict'
import net from 'node:net'
import tls from 'node:tls'
import { createHmac } from 'node:crypto'
import { execFileSync, spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { createRequire } from 'node:module'
const enabled = Boolean(process.env.DATA_API_TEST_DATABASE_URL && process.env.DATA_API_POSTGREST_BIN && process.env.DATA_API_RUNTIME_DIR)

// Engine batching (ADR-20261220183129) against the pinned PostgREST and a real
// PostgreSQL: the same requests answer the same with and without it, a
// request's transaction reaches the database in one batch, and requests that
// share a connection never see each other's settings.

const secret = 'engine-batching-test-secret-0123456789abcdef'
const sslRequest = 80877103, gssRequest = 80877104
const tlsHost = 'db.data-api.test'

function token(role, sub) {
  const part = value => Buffer.from(JSON.stringify(value)).toString('base64url')
  const head = `${part({ alg: 'HS256', typ: 'JWT' })}.${part({ role, sub, exp: Math.floor(Date.now() / 1000) + 3600 })}`
  return `${head}.${createHmac('sha256', secret).update(head).digest('base64url')}`
}

async function freePort() {
  const server = net.createServer()
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  const { port } = server.address()
  await new Promise(resolve => server.close(resolve))
  return port
}

// relay forwards to the database and counts what the client side writes: one
// write is one batch the database is asked to answer. With key and cert it
// terminates TLS first, like a hosted database's front end.
async function relay(target, secure) {
  const seen = { writes: 0, tls: 0 }
  const sockets = new Set()
  const pipe = client => {
    const upstream = net.connect(Number(target.port || 5432), target.hostname)
    sockets.add(client); sockets.add(upstream)
    client.on('data', chunk => { seen.writes++; upstream.write(chunk) })
    upstream.on('data', chunk => client.write(chunk))
    const close = () => { client.destroy(); upstream.destroy(); sockets.delete(client); sockets.delete(upstream) }
    client.on('error', close); upstream.on('error', close); client.on('close', close); upstream.on('close', close)
  }
  const server = net.createServer(socket => {
    if (!secure) { pipe(socket); return }
    socket.once('data', chunk => {
      if (chunk.length !== 8 || ![sslRequest, gssRequest].includes(chunk.readUInt32BE(4))) { socket.destroy(); return }
      socket.write('S')
      const session = new tls.TLSSocket(socket, { isServer: true, key: secure.key, cert: secure.cert })
      session.once('secure', () => { seen.tls++ })
      pipe(session)
    })
    socket.on('error', () => socket.destroy())
  })
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  return { seen, port: server.address().port, cut: () => { for (const socket of sockets) socket.destroy() }, close: () => { for (const socket of sockets) socket.destroy(); server.close() } }
}

function certificates(dir) {
  const run = args => execFileSync('openssl', args, { cwd: dir, stdio: ['ignore', 'ignore', 'pipe'] })
  writeFileSync(join(dir, 'server.ext'), `subjectAltName=DNS:${tlsHost}\nextendedKeyUsage=serverAuth\n`)
  run(['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1', '-subj', '/CN=Data API test CA', '-keyout', 'ca.key', '-out', 'ca.crt',
    '-addext', 'basicConstraints=critical,CA:true', '-addext', 'keyUsage=critical,keyCertSign'])
  run(['req', '-newkey', 'rsa:2048', '-nodes', '-subj', `/CN=${tlsHost}`, '-keyout', 'server.key', '-out', 'server.csr'])
  run(['x509', '-req', '-in', 'server.csr', '-CA', 'ca.crt', '-CAkey', 'ca.key', '-CAcreateserial', '-days', '1', '-extfile', 'server.ext', '-out', 'server.crt'])
  return { ca: join(dir, 'ca.crt'), key: readFileSync(join(dir, 'server.key')), cert: readFileSync(join(dir, 'server.crt')) }
}

// database makes a disposable database with a row-secured table, a wide
// table, a function that reports the caller, and the pre-request check.
async function database(t) {
  const runtime = pathToFileURL(process.env.DATA_API_RUNTIME_DIR + '/')
  const require = createRequire(new URL('package.json', runtime))
  const { default: pg } = await import(pathToFileURL(require.resolve('pg')))
  const suffix = `${process.pid}_${Date.now()}_${Math.floor(Math.random() * 1e6)}`, name = `engine_batching_${suffix}`, role = `engine_batching_login_${suffix}`
  const admin = new pg.Client({ connectionString: process.env.DATA_API_TEST_DATABASE_URL })
  await admin.connect()
  t.after(async () => {
    await admin.query(`DROP DATABASE IF EXISTS "${name}" WITH (FORCE)`)
    await admin.query(`DROP ROLE IF EXISTS "${role}"`)
    await admin.end()
  })
  await admin.query(`CREATE ROLE "${role}" LOGIN NOINHERIT NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD 'test-only'`)
  await admin.query(`CREATE DATABASE "${name}"`)
  const ownerURL = new URL(process.env.DATA_API_TEST_DATABASE_URL); ownerURL.pathname = `/${name}`
  const owner = new pg.Client({ connectionString: ownerURL.toString() })
  await owner.connect()
  await owner.query(`
    CREATE SCHEMA api;
    CREATE TABLE api.notes (
      id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
      subject text NOT NULL DEFAULT (current_setting('request.jwt.claims', true)::jsonb ->> 'sub'),
      body text NOT NULL CHECK (body <> 'refused by check'));
    ALTER TABLE api.notes ENABLE ROW LEVEL SECURITY;
    CREATE POLICY own_notes ON api.notes
      USING (subject = current_setting('request.jwt.claims', true)::jsonb ->> 'sub')
      WITH CHECK (subject = current_setting('request.jwt.claims', true)::jsonb ->> 'sub');
    CREATE TABLE api.wide (id integer PRIMARY KEY, filler text NOT NULL);
    INSERT INTO api.wide SELECT g, repeat(md5(g::text), 40) FROM generate_series(1, 1000) g;
    CREATE FUNCTION api.whoami() RETURNS text STABLE LANGUAGE sql AS $$ SELECT current_setting('request.jwt.claims', true)::jsonb ->> 'sub' $$;
    CREATE SCHEMA gregale_data_api;
    CREATE FUNCTION gregale_data_api.check_request() RETURNS void LANGUAGE plpgsql AS $$ BEGIN
      IF current_setting('request.jwt.claims', true)::jsonb ->> 'sub' = 'blocked' THEN
        RAISE SQLSTATE 'PGRST' USING MESSAGE = '{"code":"test_paused","message":"paused","details":null,"hint":null}', DETAIL = '{"status":503,"headers":{}}';
      END IF;
    END $$;
    GRANT USAGE ON SCHEMA api, gregale_data_api TO "${role}";
    GRANT SELECT, INSERT, UPDATE, DELETE ON api.notes TO "${role}";
    GRANT SELECT ON api.wide TO "${role}";
    GRANT EXECUTE ON FUNCTION api.whoami(), gregale_data_api.check_request() TO "${role}";`)
  await owner.end()
  return { name, role, target: new URL(process.env.DATA_API_TEST_DATABASE_URL) }
}

// engine starts PostgREST on the database through a counting relay, with or
// without engine batching, and returns a caller for it.
async function engine(t, db, { batching, preRequest = false, pool = 3, secure = null, env = {} }) {
  const { createEngineBatching } = await import(new URL('engine-batching.mjs', pathToFileURL(process.env.DATA_API_RUNTIME_DIR + '/')))
  const front = await relay(db.target, secure)
  const connection = secure
    ? `postgresql://${db.role}:test-only@${tlsHost}:${front.port}/${db.name}?hostaddr=127.0.0.1&sslmode=verify-full`
    : `postgresql://${db.role}:test-only@127.0.0.1:${front.port}/${db.name}`
  const proxy = batching ? createEngineBatching({ connection, env }) : null
  const uri = proxy ? await proxy.listen() : connection
  const port = await freePort(), admin = await freePort()
  const child = spawn(process.env.DATA_API_POSTGREST_BIN, [], { stdio: ['ignore', 'pipe', 'pipe'], env: { PATH: process.env.PATH, HOME: mkdtempSync(join(tmpdir(), 'engine-batching-home-')),
    PGRST_DB_URI: uri, PGRST_DB_SCHEMAS: 'api', PGRST_DB_ANON_ROLE: db.role, PGRST_JWT_SECRET: secret, PGRST_SERVER_HOST: '127.0.0.1', PGRST_SERVER_PORT: String(port),
    PGRST_ADMIN_SERVER_PORT: String(admin), PGRST_DB_POOL: String(pool), PGRST_DB_CHANNEL_ENABLED: 'false', PGRST_DB_PREPARED_STATEMENTS: 'false',
    ...(preRequest ? { PGRST_DB_PRE_REQUEST: 'gregale_data_api.check_request', PGRST_DB_CONFIG: 'false' } : {}) } })
  let logs = ''
  child.stdout.on('data', b => { logs += b }); child.stderr.on('data', b => { logs += b })
  // An engine still retrying its first connection does not leave on SIGTERM.
  const stop = async () => {
    if (child.exitCode === null && child.signalCode === null) {
      const exited = once(child, 'exit'), kill = setTimeout(() => child.kill('SIGKILL'), 2000)
      child.kill('SIGTERM')
      await exited; clearTimeout(kill)
    }
    await proxy?.close(); front.close()
  }
  t.after(stop)
  let ready = false
  for (const deadline = Date.now() + 20000; Date.now() < deadline && child.exitCode === null; await new Promise(r => setTimeout(r, 100))) {
    if (await fetch(`http://127.0.0.1:${admin}/ready`).then(r => r.status === 200, () => false)) { ready = true; break }
  }
  async function call(sub, method, path, body, headers = {}) {
    const response = await fetch(`http://127.0.0.1:${port}/${path}`, { method, body: body === undefined ? undefined : JSON.stringify(body),
      headers: { Authorization: `Bearer ${token(db.role, sub)}`, ...(body === undefined ? {} : { 'Content-Type': 'application/json' }), ...headers } })
    const text = await response.text()
    let parsed = text
    try { parsed = JSON.parse(text) } catch {}
    return { status: response.status, body: parsed }
  }
  // writes counts the batches one call makes the database answer: the fewest
  // of three tries, since a try may also open a pool connection.
  async function writes(run) {
    let result, fewest = Infinity
    for (let i = 0; i < 3; i++) {
      await new Promise(r => setTimeout(r, 100))
      const before = front.seen.writes
      result = await run()
      await new Promise(r => setTimeout(r, 100))
      fewest = Math.min(fewest, front.seen.writes - before)
    }
    return { result, writes: fewest }
  }
  return { ready, call, writes, front, proxy, logs: () => logs, stop }
}

// script is a fixed run of requests whose answers must not depend on batching.
async function script(api) {
  const out = []
  const step = async (...args) => out.push(await api.call(...args))
  const row = { Prefer: 'return=representation' }
  await step('alice', 'GET', 'notes?select=body&order=id')
  await step('alice', 'POST', 'notes', { body: 'first' }, row)
  await step('bob', 'POST', 'notes', { body: 'from bob' }, row)
  await step('alice', 'POST', 'notes', { body: 'second' }, row)
  await step('alice', 'GET', 'notes?select=subject,body&order=id')
  await step('bob', 'GET', 'notes?select=subject,body&order=id')
  await step('alice', 'GET', 'nope?select=id')
  await step('alice', 'GET', 'notes?select=missing_column')
  await step('alice', 'POST', 'notes', { body: 'refused by check' })
  await step('alice', 'POST', 'notes', { body: 'not mine', subject: 'bob' })
  await step('alice', 'POST', 'notes', {})
  await step('alice', 'GET', 'notes?select=body&order=id')
  await step('alice', 'PATCH', 'notes?body=eq.first', { body: 'edited' }, row)
  await step('bob', 'DELETE', 'notes?body=eq.from%20bob', undefined, row)
  await step('alice', 'POST', 'rpc/whoami', {})
  await step('alice', 'GET', 'rpc/whoami')
  await step('alice', 'HEAD', 'notes')
  await step('alice', 'GET', 'notes?select=body&order=id')
  await step('bob', 'GET', 'notes?select=body&order=id')
  return out
}

test('requests answer the same with engine batching, in one batch each', { skip: !enabled, timeout: 120000 }, async t => {
  const plainDB = await database(t), batchedDB = await database(t)
  const plain = await engine(t, plainDB, { batching: false }), batched = await engine(t, batchedDB, { batching: true })
  assert.ok(plain.ready, plain.logs()); assert.ok(batched.ready, batched.logs())
  assert.deepEqual(await script(batched), await script(plain))

  // Without batching the engine waits four times: BEGIN, settings, query,
  // COMMIT. With it the database is asked twice: the batch, and the COMMIT,
  // which a read does not wait for.
  for (const [name, run] of [['read', api => api.call('alice', 'GET', 'notes?select=body')], ['write', api => api.call('alice', 'POST', 'notes', { body: 'counted' })]]) {
    const without = await plain.writes(() => run(plain)), withIt = await batched.writes(() => run(batched))
    assert.equal(without.result.status, withIt.result.status, name)
    assert.equal(without.writes, 4, `${name} without batching`)
    assert.equal(withIt.writes, 2, `${name} with batching`)
  }
  const counts = batched.proxy.counts()
  assert.ok(counts.transactions > 0 && counts.backgroundEnds > 0 && counts.backgroundEndErrors === 0, JSON.stringify(counts))
})

test('a refusing pre-request check answers the same and the query never runs', { skip: !enabled, timeout: 120000 }, async t => {
  const plainDB = await database(t), batchedDB = await database(t)
  const plain = await engine(t, plainDB, { batching: false, preRequest: true }), batched = await engine(t, batchedDB, { batching: true, preRequest: true })
  assert.ok(plain.ready, plain.logs()); assert.ok(batched.ready, batched.logs())
  for (const api of [plain, batched]) {
    assert.deepEqual(await api.call('blocked', 'POST', 'notes', { body: 'must not be stored' }), { status: 503, body: { code: 'test_paused', message: 'paused', details: null, hint: null } })
    assert.deepEqual(await api.call('blocked', 'GET', 'notes?select=body'), { status: 503, body: { code: 'test_paused', message: 'paused', details: null, hint: null } })
    // The connection serves the next request, and nothing was stored.
    assert.deepEqual(await api.call('alice', 'POST', 'notes', { body: 'kept' }, { Prefer: 'return=representation' }), { status: 201, body: [{ id: 1, subject: 'alice', body: 'kept' }] })
  }
  assert.deepEqual(await script(batched), await script(plain))
  const without = await plain.writes(() => plain.call('alice', 'GET', 'notes?select=body')), withIt = await batched.writes(() => batched.call('alice', 'GET', 'notes?select=body'))
  assert.equal(without.writes, 5)
  assert.equal(withIt.writes, 2)
})

test('requests sharing a connection keep their own settings and rows', { skip: !enabled, timeout: 120000 }, async t => {
  const api = await engine(t, await database(t), { batching: true, pool: 3 })
  assert.ok(api.ready, api.logs())
  const subjects = Array.from({ length: 40 }, (_, i) => `user-${i}`)
  // Each caller asks who it is and stores a note, 40 at once over three
  // connections, three rounds: an answer or a row under another caller's
  // settings would show here.
  for (let round = 0; round < 3; round++) {
    const answers = await Promise.all(subjects.flatMap(sub => [api.call(sub, 'GET', 'rpc/whoami'), api.call(sub, 'POST', 'notes', { body: `round ${round}` }, { Prefer: 'return=representation' })]))
    subjects.forEach((sub, i) => {
      assert.deepEqual(answers[2 * i], { status: 200, body: sub })
      assert.equal(answers[2 * i + 1].status, 201)
      assert.equal(answers[2 * i + 1].body[0].subject, sub)
    })
  }
  const seen = await Promise.all(subjects.map(sub => api.call(sub, 'GET', 'notes?select=subject,body&order=id')))
  subjects.forEach((sub, i) => assert.deepEqual(seen[i].body, [0, 1, 2].map(round => ({ subject: sub, body: `round ${round}` }))))
})

test('a large answer passes whole and a lost connection is replaced', { skip: !enabled, timeout: 120000 }, async t => {
  const db = await database(t)
  const plain = await engine(t, db, { batching: false }), batched = await engine(t, db, { batching: true })
  assert.ok(plain.ready, plain.logs()); assert.ok(batched.ready, batched.logs())
  const want = await plain.call('alice', 'GET', 'wide?select=id,filler&order=id'), got = await batched.call('alice', 'GET', 'wide?select=id,filler&order=id')
  assert.equal(want.body.length, 1000)
  assert.ok(JSON.stringify(want.body).length > 1024 * 1024)
  assert.deepEqual(got, want)

  // Every database session is cut. The engine reconnects through the proxy.
  batched.front.cut()
  let status = 0
  for (const deadline = Date.now() + 15000; Date.now() < deadline && status !== 200; await new Promise(r => setTimeout(r, 200))) {
    status = (await batched.call('alice', 'GET', 'rpc/whoami')).status
  }
  assert.equal(status, 200)
  assert.deepEqual(await batched.call('alice', 'POST', 'notes', { body: 'after the cut' }, { Prefer: 'return=representation' }), { status: 201, body: [{ id: 1, subject: 'alice', body: 'after the cut' }] })
})

test('the proxy reaches a remote database over TLS verified by name, or not at all', { skip: !enabled, timeout: 120000 }, async t => {
  const db = await database(t)
  const { ca, key, cert } = certificates(mkdtempSync(join(tmpdir(), 'engine-batching-tls-')))
  const trusted = await engine(t, db, { batching: true, secure: { key, cert }, env: { NODE_EXTRA_CA_CERTS: ca } })
  assert.ok(trusted.ready, trusted.logs())
  assert.ok(trusted.front.seen.tls > 0, 'the proxy spoke TLS to the database')
  assert.deepEqual(await trusted.call('alice', 'POST', 'notes', { body: 'over tls' }, { Prefer: 'return=representation' }), { status: 201, body: [{ id: 1, subject: 'alice', body: 'over tls' }] })
  assert.deepEqual(await trusted.call('alice', 'GET', 'rpc/whoami'), { status: 200, body: 'alice' })
  await trusted.stop()

  // A store without the database's CA must refuse it.
  const untrusted = await engine(t, db, { batching: true, secure: { key, cert }, env: {} })
  assert.equal(untrusted.ready, false)
})

// pooler starts PgBouncer in transaction mode in front of the database, with
// two server connections and SCRAM logins, like a hosted database's pooler.
async function pooler(t, db) {
  const dir = mkdtempSync(join(tmpdir(), 'engine-batching-pooler-')), port = await freePort()
  writeFileSync(join(dir, 'users.txt'), `"${db.role}" "test-only"\n`)
  writeFileSync(join(dir, 'pgbouncer.ini'), `[databases]
* = host=${db.target.hostname} port=${db.target.port || 5432}
[pgbouncer]
listen_addr = 127.0.0.1
listen_port = ${port}
unix_socket_dir =
auth_type = scram-sha-256
auth_file = ${join(dir, 'users.txt')}
pool_mode = transaction
default_pool_size = 2
max_client_conn = 100
ignore_startup_parameters = extra_float_digits,options
logfile = ${join(dir, 'pgbouncer.log')}
pidfile = ${join(dir, 'pgbouncer.pid')}
`)
  const child = spawn(process.env.DATA_API_PGBOUNCER_BIN, [join(dir, 'pgbouncer.ini')], { stdio: 'ignore' })
  t.after(async () => { if (child.exitCode === null && child.signalCode === null) { const exited = once(child, 'exit'); child.kill('SIGKILL'); await exited } })
  for (const deadline = Date.now() + 10000; Date.now() < deadline; await new Promise(r => setTimeout(r, 100))) {
    const open = await new Promise(resolve => { const s = net.connect(port, '127.0.0.1'); s.once('connect', () => { s.destroy(); resolve(true) }); s.once('error', () => resolve(false)) })
    if (open) return { ...db, target: new URL(`postgres://127.0.0.1:${port}`) }
  }
  throw new Error('PgBouncer did not start')
}

// Hosted bindings reach the database through a transaction pooler, which
// hands each transaction to whichever server connection is free.
test('requests answer the same through a transaction pooler with password logins', { skip: !enabled || !process.env.DATA_API_PGBOUNCER_BIN, timeout: 120000 }, async t => {
  const plainDB = await database(t), batchedDB = await database(t)
  const plain = await engine(t, plainDB, { batching: false }), batched = await engine(t, await pooler(t, batchedDB), { batching: true, preRequest: true, pool: 4 })
  assert.ok(plain.ready, plain.logs()); assert.ok(batched.ready, batched.logs())
  assert.deepEqual(await script(batched), await script(plain))
  assert.deepEqual(await batched.call('blocked', 'POST', 'notes', { body: 'must not be stored' }), { status: 503, body: { code: 'test_paused', message: 'paused', details: null, hint: null } })

  // Four engine connections share two server connections: a statement that
  // reached the database outside its own transaction would answer for
  // another caller here.
  const subjects = Array.from({ length: 40 }, (_, i) => `pooled-${i}`)
  for (let round = 0; round < 3; round++) {
    const answers = await Promise.all(subjects.flatMap(sub => [batched.call(sub, 'GET', 'rpc/whoami'), batched.call(sub, 'POST', 'notes', { body: `round ${round}` }, { Prefer: 'return=representation' })]))
    subjects.forEach((sub, i) => {
      assert.deepEqual(answers[2 * i], { status: 200, body: sub })
      assert.equal(answers[2 * i + 1].status, 201)
      assert.equal(answers[2 * i + 1].body[0].subject, sub)
    })
  }
  const seen = await Promise.all(subjects.map(sub => batched.call(sub, 'GET', 'notes?select=subject,body&order=id')))
  subjects.forEach((sub, i) => assert.deepEqual(seen[i].body, [0, 1, 2].map(round => ({ subject: sub, body: `round ${round}` }))))
  const counts = batched.proxy.counts()
  assert.ok(counts.backgroundEnds > 0 && counts.backgroundEndErrors === 0, JSON.stringify(counts))
})
