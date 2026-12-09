// Shared setup for the Supabase client compatibility suite
// (ADR-20261208120000): a disposable database with RLS, the pinned PostgREST
// 14.3, the Data API gateway and a stand-in for Gregale Auth (GoTrue) behind
// the API's /auth/v1 route.
import http from 'node:http'
import net from 'node:net'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { pathToFileURL } from 'node:url'
import { createRequire } from 'node:module'
import { readFile } from 'node:fs/promises'

export const enabled = Boolean(process.env.DATA_API_TEST_DATABASE_URL && process.env.DATA_API_POSTGREST_BIN && process.env.DATA_API_RUNTIME_DIR)

// A publishable key is public; this one only names the test API.
export const publishableKey = 'gpk_' + 'P'.repeat(43)
export const issuer = 'https://auth.example/auth/v1'

const issuedPorts = new Set()
export async function freePort() {
  for (;;) {
    const server = net.createServer()
    await new Promise(r => server.listen(0, '127.0.0.1', r))
    const value = server.address().port
    await new Promise(r => server.close(r))
    if (!issuedPorts.has(value)) { issuedPorts.add(value); return value }
  }
}

async function readJSON(req) {
  const chunks = []
  for await (const chunk of req) chunks.push(chunk)
  const text = Buffer.concat(chunks).toString('utf8')
  return text ? JSON.parse(text) : {}
}

// authStandIn answers the GoTrue calls supabase-js makes for password sign-in
// and getUser, signing ES256 access tokens like Gregale Auth.
async function authStandIn({ SignJWT, jwtVerify, privateKey, publicKey, users }) {
  const seen = [], ctx = {}
  const sessionFor = async user => ({
    access_token: await new SignJWT({ email: user.email, role: 'authenticated', session_id: 's-' + user.id })
      .setProtectedHeader({ alg: 'ES256' }).setSubject(user.id).setIssuer(ctx.issuer).setAudience('authenticated').setIssuedAt().setExpirationTime('10m').sign(privateKey),
    token_type: 'bearer', expires_in: 600, expires_at: Math.floor(Date.now() / 1000) + 600, refresh_token: 'refresh-' + user.id,
    user: { id: user.id, aud: 'authenticated', role: 'authenticated', email: user.email, app_metadata: {}, user_metadata: {}, created_at: new Date(0).toISOString() },
  })
  const server = http.createServer(async (req, res) => {
    seen.push({ method: req.method, url: req.url, headers: req.headers })
    const send = (status, body) => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(body)) }
    const url = new URL(req.url, 'http://auth')
    if (req.method === 'POST' && url.pathname === '/auth/v1/token' && url.searchParams.get('grant_type') === 'password') {
      const body = await readJSON(req)
      const user = users.find(u => u.email === body.email && u.password === body.password)
      if (!user) return send(400, { code: 400, error_code: 'invalid_credentials', msg: 'Invalid login credentials' })
      return send(200, await sessionFor(user))
    }
    if (req.method === 'GET' && url.pathname === '/auth/v1/user') {
      const token = req.headers.authorization?.match(/^Bearer (.+)$/)?.[1]
      try {
        const { payload } = await jwtVerify(token ?? '', publicKey, { issuer: ctx.issuer, audience: 'authenticated' })
        const user = users.find(u => u.id === payload.sub)
        return send(200, { id: user.id, aud: 'authenticated', role: 'authenticated', email: user.email, app_metadata: {}, user_metadata: {} })
      } catch { return send(401, { code: 401, error_code: 'bad_jwt', msg: 'invalid JWT' }) }
    }
    if (req.method === 'POST' && url.pathname === '/auth/v1/logout') { res.writeHead(204); return res.end() }
    send(404, { code: 404, msg: 'not found' })
  })
  await new Promise(r => server.listen(0, '127.0.0.1', r))
  const origin = `http://127.0.0.1:${server.address().port}`
  ctx.issuer = issuer
  return { server, seen, origin }
}

// startStack builds the database from setupSQL (run as the owner, with
// {{role}} naming the API's login), then starts PostgREST, the gateway and
// the auth stand-in. extraEnv adds runtime settings such as storage.
export async function startStack(t, { name, setupSQL, users = [], extraEnv = {}, beforeConfig } = {}) {
  const runtime = pathToFileURL(process.env.DATA_API_RUNTIME_DIR + '/')
  const require = createRequire(new URL('package.json', runtime))
  const pg = require('pg')
  const { generateKeyPair, exportJWK, createLocalJWKSet, SignJWT, jwtVerify } = await import(pathToFileURL(require.resolve('jose')))
  const { runtimeConfig } = await import(new URL('config.mjs', runtime))
  const { inspect } = await import(new URL('types.mjs', runtime))
  const { createServer, tokenVerifier } = await import(new URL('server.mjs', runtime))
  const suffix = `${process.pid}_${Date.now()}`, database = `${name}_${suffix}`, role = `${name}_login_${suffix}`
  const admin = new pg.Client({ connectionString: process.env.DATA_API_TEST_DATABASE_URL })
  await admin.connect()
  let owner, child, gateway, auth
  t.after(async () => {
    if (gateway) { gateway.closeAllConnections(); await new Promise(r => gateway.close(r)) }
    if (child && child.exitCode === null) { child.kill(); await once(child, 'exit') }
    if (auth) { auth.server.closeAllConnections(); await new Promise(r => auth.server.close(r)) }
    await owner?.end()
    await admin.query(`DROP DATABASE IF EXISTS "${database}" WITH (FORCE)`)
    await admin.query(`DROP ROLE IF EXISTS "${role}"`)
    await admin.end()
  })
  await admin.query(`CREATE ROLE "${role}" LOGIN NOINHERIT NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD 'test-only'`)
  await admin.query(`CREATE DATABASE "${database}"`)
  const ownerURL = new URL(process.env.DATA_API_TEST_DATABASE_URL); ownerURL.pathname = `/${database}`
  owner = new pg.Client({ connectionString: ownerURL.toString() }); await owner.connect()
  await owner.query(`REVOKE ALL ON SCHEMA public FROM PUBLIC; CREATE SCHEMA api; GRANT USAGE ON SCHEMA api TO "${role}";`)
  await owner.query(setupSQL.replaceAll('{{role}}', `"${role}"`))
  const loginURL = new URL(ownerURL); loginURL.username = role; loginURL.password = 'test-only'

  const { privateKey, publicKey } = await generateKeyPair('ES256')
  const jwk = await exportJWK(publicKey)
  auth = await authStandIn({ SignJWT, jwtVerify, privateKey, publicKey, users })


  const env = { DATABASE_URL: loginURL.toString(), DATA_API_SCHEMAS: 'api', DATA_API_ISSUER: issuer, DATA_API_JWKS_URL: `${issuer}/.well-known/jwks.json`, DATA_API_AUDIENCE: 'authenticated',
    DATA_API_PUBLISHABLE_KEY: publishableKey, DATA_API_AUTH_URL: `${auth.origin}/auth/v1`, ...extraEnv }
  await beforeConfig?.({ owner, loginURL, runtime })
  const config = runtimeConfig(env)
  const snapshot = await inspect(loginURL.toString(), ['api'])
  config.snapshot = snapshot; config.functions = snapshot.functions
  if (config.storage) {
    const { checkStorageTable } = await import(new URL('storage.mjs', runtime))
    config.storage = Object.freeze({ ...config.storage, maintenance: await checkStorageTable(loginURL.toString(), 'api') })
  }
  const upstream = await freePort(), ready = await freePort()
  child = spawn(process.env.DATA_API_POSTGREST_BIN, [], { env: { ...process.env, ...config.postgrestEnv, PGRST_SERVER_PORT: String(upstream), PGRST_ADMIN_SERVER_PORT: String(ready) }, stdio: ['ignore', 'pipe', 'pipe'] })
  let logs = ''
  child.stdout.on('data', b => { logs += b }); child.stderr.on('data', b => { logs += b })
  gateway = createServer(config, tokenVerifier(config.auth, createLocalJWKSet({ keys: [jwk] })), upstream, ready, () => {})
  await new Promise(r => gateway.listen(0, '127.0.0.1', r))
  const url = `http://127.0.0.1:${gateway.address().port}`
  for (let i = 0; i < 100 && (await fetch(url + '/healthz')).status !== 200 && child.exitCode === null; i++) await new Promise(r => setTimeout(r, 50))
  const health = await fetch(url + '/healthz')
  if (health.status !== 200) throw new Error(`Data API not ready: ${health.status} ${await health.text()}\n${logs}`)
  return { url, owner, auth, config, logs: () => logs, sign: (sub, claims = {}) => new SignJWT({ role: 'authenticated', ...claims }).setProtectedHeader({ alg: 'ES256' }).setSubject(sub).setIssuer(issuer).setAudience('authenticated').setExpirationTime('5m').sign(privateKey) }
}

// bucketServer stands in for S3: it stores objects by path and accepts any
// SigV4-signed request (the header form, or a presigned query).
export async function bucketServer(t) {
  const objects = new Map()
  const server = http.createServer((req, res) => {
    const path = req.url.split('?')[0]
    const signed = req.headers.authorization?.startsWith('AWS4-HMAC-SHA256 ') || /[?&]X-Amz-Signature=[a-f0-9]{64}/.test(req.url)
    if (!signed) { res.writeHead(403); return res.end() }
    if (req.method === 'PUT') {
      const chunks = []
      req.on('data', chunk => chunks.push(chunk))
      req.on('end', () => { objects.set(path, Buffer.concat(chunks)); res.writeHead(200); res.end() })
      return
    }
    if (req.method === 'DELETE') { objects.delete(path); res.writeHead(204); return res.end() }
    const body = objects.get(path)
    if (!body) { res.writeHead(404); return res.end() }
    res.writeHead(200, { 'Content-Length': body.length })
    res.end(body)
  })
  await new Promise(r => server.listen(0, '127.0.0.1', r))
  t.after(async () => { server.closeAllConnections(); await new Promise(r => server.close(r)) })
  const origin = `http://127.0.0.1:${server.address().port}`
  const env = name => ({ [`GREGALE_S3_${name}_ENDPOINT`]: origin, [`GREGALE_S3_${name}_REGION`]: 'us-east-1', [`GREGALE_S3_${name}_BUCKET`]: `real-${name.toLowerCase()}`, [`GREGALE_S3_${name}_ACCESS_KEY_ID`]: 'AKID', [`GREGALE_S3_${name}_SECRET_ACCESS_KEY`]: 'secret' })
  return { objects, origin, env }
}

// storageSQL is the shipped storage_objects table for the api schema.
export async function storageSQL() {
  const read = name => readFile(new URL(`../../../cmd/gregale/templates/data-api/${name}`, import.meta.url), 'utf8')
  return (await Promise.all(['storage.sql', 'storage-sessions.sql', 'storage-cleanup.sql'].map(read))).map(sql => sql.replaceAll('{{schema}}', 'api')).join(';\n')
}
