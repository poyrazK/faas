import test from 'node:test'
import assert from 'node:assert/strict'
import { createPublicKey, generateKeyPairSync, verify } from 'node:crypto'
import { once } from 'node:events'
import { adminKeyHashes, adminKeySummary, createAdminHandler, deleteOwnAccount, importExtras, importRecord, keyAllows, newAdminKey, requiredScope, serviceToken, signingKey } from '../admin.mjs'
import { createServer, goTrueAdminPath } from '../server.mjs'

const user = '0b5f2f0e-7a51-4d8f-8a3a-5c1b9d2e6f70'
const org = '6f1c1a52-34c0-4a8e-9c55-2f5d7c0e4a11'
const bcrypt = '$2a$10$' + 'N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy'
const dashboard = 'https://api.gregale.dev'

test('admin keys are random, hashed and parsed from the environment', () => {
  const { key, hash } = newAdminKey()
  assert.match(key, /^gaak_[A-Za-z0-9_-]{43}$/)
  assert.match(hash, /^[0-9a-f]{64}$/)
  assert.equal(adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash, AUTH_ADMIN_KEY_SHORT: hash, AUTH_ADMIN_KEY_0A1B2C3E: 'nothex', OTHER: hash }).length, 1)
})

test('admin keys carry scopes and an expiry; bare digests hold every scope', () => {
  const { hash } = newAdminKey()
  const keys = adminKeyHashes({
    AUTH_ADMIN_KEY_0A1B2C3D: hash,
    AUTH_ADMIN_KEY_0A1B2C3E: `${hash};scopes=users:read,sso;expires=1900000000`,
    AUTH_ADMIN_KEY_0A1B2C3F: `${hash};scopes=users:read,root`,
    AUTH_ADMIN_KEY_0A1B2C40: `${hash};expires=soon`,
  })
  assert.deepEqual(keys.map(key => [key.id, key.scopes, key.expiresAt]), [['0A1B2C3D', ['all'], null], ['0A1B2C3E', ['sso', 'users:read'], 1900000000000]])
  assert.deepEqual(adminKeySummary(keys)[1], { id: '0A1B2C3E', scopes: ['sso', 'users:read'], expires_at: '2030-03-17T17:46:40.000Z' })
  assert.ok(!JSON.stringify(adminKeySummary(keys)).includes(hash))
  for (const [method, path, scope] of [['GET', 'users', 'users:read'], ['POST', 'users/import', 'users:write'], ['POST', `users/${user}/impersonate`, 'impersonate'],
    ['GET', 'impersonations', 'impersonate'], ['POST', 'sso', 'sso'], ['GET', 'oauth/clients', 'oauth-clients'], ['POST', 'service-accounts', 'service-accounts'],
    ['PATCH', 'emails/welcome', 'emails'], ['GET', 'activity', 'users:read'], ['PATCH', `orgs/${org}`, 'users:write'], ['POST', `orgs/${org}/notify`, 'members:notify'], ['GET', `orgs/${org}`, 'users:read'], ['GET', 'unknown', 'all']]) {
    assert.equal(requiredScope(method, path.split('/')), scope, `${method} ${path}`)
  }
  const reader = keys[1]
  assert.equal(keyAllows(reader, 'users:read'), true)
  assert.equal(keyAllows(reader, 'users:write'), false)
  assert.equal(keyAllows(reader, 'all'), false)
  assert.equal(keyAllows({ scopes: ['users:write'] }, 'users:read'), true)
  assert.equal(keyAllows(keys[0], 'impersonate'), true)
})

test('expired and narrower keys are refused before any route runs', async t => {
  const full = newAdminKey(), reader = newAdminKey(), old = newAdminKey()
  const { admin } = fakeAdmin([[/^GET \/admin\/users\?/, () => ({ status: 200, headers: { 'x-total-count': '0' }, data: { users: [] } })]])
  const keys = adminKeyHashes({
    AUTH_ADMIN_KEY_0A1B2C3D: full.hash,
    AUTH_ADMIN_KEY_0A1B2C3E: `${reader.hash};scopes=users:read;expires=1900000000`,
    AUTH_ADMIN_KEY_0A1B2C3F: `${old.hash};expires=1600000000`,
  })
  const call = await serve(t, { admin, pool: fakePool(() => ({ rows: [] })), keys })
  assert.equal((await call('GET', '/admin/v1/users', { key: reader.key })).status, 200)
  const denied = await call('POST', `/admin/v1/users/${user}/sign-out`, { key: reader.key })
  assert.equal(denied.status, 403)
  assert.equal(denied.body.code, 'admin_key_scope')
  assert.equal((await call('GET', '/admin/v1/impersonations', { key: reader.key })).status, 403)
  const expired = await call('GET', '/admin/v1/users', { key: old.key })
  assert.equal(expired.status, 401)
  assert.equal(expired.body.code, 'admin_key_expired')
  assert.equal((await call('GET', '/admin/v1/users', { key: full.key })).status, 200)
})

test('service tokens are ES256 service_role tokens under the signing key', () => {
  const { privateKey } = generateKeyPairSync('ec', { namedCurve: 'P-256' })
  const jwk = privateKey.export({ format: 'jwk' })
  const keys = JSON.stringify([{ ...jwk, alg: 'ES256', kid: 'verifyonly01', key_ops: ['verify'] }, { ...jwk, alg: 'ES256', kid: 'signer000001', key_ops: ['sign', 'verify'] }])
  const token = serviceToken(signingKey(keys), 1700000000000)
  const [header, payload, signature] = token.split('.')
  assert.deepEqual(JSON.parse(Buffer.from(header, 'base64url')), { alg: 'ES256', typ: 'JWT', kid: 'signer000001' })
  assert.deepEqual(JSON.parse(Buffer.from(payload, 'base64url')), { role: 'service_role', iat: 1700000000, exp: 1700000060 })
  assert.equal(verify('sha256', Buffer.from(`${header}.${payload}`), { key: createPublicKey(privateKey), dsaEncoding: 'ieee-p1363' }, Buffer.from(signature, 'base64url')), true)
})

test('validates import records and refuses plain-text passwords', () => {
  assert.deepEqual(importRecord({ email: 'a@example.test', password_hash: bcrypt, email_confirmed: true, id: user, user_metadata: { name: 'A' } }),
    { email: 'a@example.test', email_confirm: true, id: user, password_hash: bcrypt, user_metadata: { name: 'A' } })
  assert.deepEqual(importRecord({ email: 'b@example.test' }), { email: 'b@example.test', email_confirm: false })
  assert.deepEqual(importRecord({ phone: '+12025550123', phone_confirmed: true }), { phone: '+12025550123', phone_confirm: true })
  assert.deepEqual(importRecord({ email: 'e@example.test', phone: '+442071838750' }), { email: 'e@example.test', email_confirm: false, phone: '+442071838750', phone_confirm: false })
  assert.doesNotThrow(() => importRecord({ email: 'c@example.test', password_hash: '$argon2id$v=19$m=65536,t=3,p=4$c2FsdHNhbHQ$aGFzaGhhc2g' }))
  assert.doesNotThrow(() => importRecord({ email: 'd@example.test', password_hash: '$fbscrypt$v=1,n=14,r=8,p=1,ss=Bw==,sk=a2V5$c2FsdA==$aGFzaA==' }))
  for (const [record, code] of [
    [{ email: 'a@example.test', password: 'hunter2' }, 'unknown_field'],
    [{ email: 'not-an-email' }, 'invalid_email'],
    [{ user_metadata: { name: 'A' } }, 'missing_email_or_phone'],
    [{ phone: '2025550123' }, 'invalid_phone'],
    [{ email: 'a@example.test', totp_secret: 'not base32!' }, 'invalid_totp_secret'],
    [{ email: 'a@example.test', identities: [{ provider: 'myspace', provider_id: '1' }] }, 'unsupported_identity_provider'],
    [{ email: 'a@example.test', identities: [{ provider: 'google', provider_id: '1' }, { provider: 'google', provider_id: '1' }] }, 'invalid_identities'],
    [{ email: 'a@example.test', identities: [{ provider: 'google', provider_id: '1', token: 'x' }] }, 'invalid_identities'],
    [{ email: 'a@example.test', legacy_password: { hasher: 'md5', digest: '5f4dcc3b5aa765d61d8327deb882cf99' }, password_hash: bcrypt }, 'conflicting_password'],
    [{ email: 'a@example.test', legacy_password: { hasher: 'crc32', digest: 'abc' } }, 'unsupported_legacy_hasher'],
    [{ email: 'a@example.test', legacy_password: { hasher: 'md5', digest: 'abc' } }, 'invalid_legacy_digest'],
    [{ email: 'a@example.test', legacy_password: { hasher: 'md5', digest: '5f4dcc3b5aa765d61d8327deb882cf99', extra: 1 } }, 'invalid_legacy_password'],
    [{ phone: '+12025550123', phone_confirmed: 1 }, 'invalid_phone_confirmed'],
    [{ email: 'a@example.test', password_hash: 'md5:abc' }, 'unsupported_password_hash'],
    [{ email: 'a@example.test', id: 'x' }, 'invalid_id'],
    [{ email: 'a@example.test', email_confirmed: 'yes' }, 'invalid_email_confirmed'],
    [{ email: 'a@example.test', app_metadata: [] }, 'invalid_app_metadata'],
    [[], 'invalid_record'],
  ]) {
    assert.throws(() => importRecord(record), { code }, JSON.stringify(record))
  }
})

test('blocks GoTrue admin endpoints on the public path', () => {
  for (const path of ['/admin/users', '/admin', '/Admin/users', '//admin/users', '/%61dmin/users', '/invite', '/invite/', '/%zz']) assert.equal(goTrueAdminPath(path), true, path)
  for (const path of ['/user', '/token?grant_type=password', '/administrator', '/settings', '/invitee']) assert.equal(goTrueAdminPath(path), false, path)
})

function fakeAdmin(handlers) {
  const calls = []
  const admin = async (method, path, body) => {
    calls.push({ method, path, body })
    for (const [pattern, handler] of handlers) if (pattern.test(`${method} ${path}`)) return handler(body)
    return { status: 404, headers: {}, data: { error_code: 'user_not_found' } }
  }
  return { admin, calls }
}

function fakePool(answer) {
  const log = []
  const query = async (sql, args) => { log.push({ sql, args }); return answer(sql, args) }
  return { log, query, connect: async () => ({ query, release() {} }) }
}

async function serve(t, { admin, pool, keys }) {
  const server = createServer({ upstreamPort: 1, admin: createAdminHandler({ pool, admin, keys, origins: [dashboard] }) })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  t.after(() => server.close())
  const base = `http://127.0.0.1:${server.address().port}`
  return async (method, path, { key, body, headers = {} } = {}) => {
    const response = await fetch(base + path, { method, headers: { ...(key ? { Authorization: `Bearer ${key}` } : {}), ...(body ? { 'Content-Type': 'application/json' } : {}), ...headers }, body: body ? JSON.stringify(body) : undefined })
    const text = await response.text()
    return { status: response.status, headers: response.headers, body: text ? JSON.parse(text) : null }
  }
}

test('authenticates owner keys and answers the dashboard origin only', async t => {
  const { key, hash } = newAdminKey()
  const { admin } = fakeAdmin([[/^GET \/admin\/users\?/, () => ({ status: 200, headers: { 'x-total-count': '1' }, data: { users: [] } })]])
  const call = await serve(t, { admin, pool: fakePool(() => ({ rows: [] })), keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  assert.equal((await call('GET', '/admin/v1/users')).status, 401)
  assert.equal((await call('GET', '/admin/v1/users', { key: newAdminKey().key })).status, 401)
  const ok = await call('GET', '/admin/v1/users', { key, headers: { Origin: dashboard } })
  assert.equal(ok.status, 200)
  assert.equal(ok.headers.get('access-control-allow-origin'), dashboard)
  const elsewhere = await call('GET', '/admin/v1/users', { key, headers: { Origin: 'https://evil.example' } })
  assert.equal(elsewhere.headers.get('access-control-allow-origin'), null)
  const preflight = await call('OPTIONS', '/admin/v1/users', { headers: { Origin: dashboard, 'Access-Control-Request-Method': 'GET' } })
  assert.equal(preflight.status, 204)
  assert.equal((await call('OPTIONS', '/admin/v1/users', { headers: { Origin: 'https://evil.example' } })).status, 403)
  const disabled = await serve(t, { admin, pool: fakePool(() => ({ rows: [] })), keys: [] })
  assert.equal((await disabled('GET', '/admin/v1/users', { key })).status, 404)
})

test('lists users through GoTrue and returns only the user projection', async t => {
  const { key, hash } = newAdminKey()
  const { admin, calls } = fakeAdmin([[/^GET \/admin\/users\?/, () => ({ status: 200, headers: { 'x-total-count': '120' }, data: { users: [{ id: user, email: 'a@example.test', created_at: 'c', app_metadata: { provider: 'email', providers: ['email', 7], plan: 'pro' }, user_metadata: { secret: 'x' }, encrypted_password: 'nope' }] } })]])
  const call = await serve(t, { admin, pool: fakePool(() => ({ rows: [] })), keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  const listed = await call('GET', '/admin/v1/users?page=2&per_page=50&search=ali%25', { key })
  assert.equal(listed.status, 200)
  assert.equal(calls[0].path, '/admin/users?page=2&per_page=50&filter=ali%25')
  assert.deepEqual(listed.body, { users: [{ id: user, email: 'a@example.test', phone: null, created_at: 'c', last_sign_in_at: null, email_confirmed_at: null, banned_until: null, providers: ['email'], anonymous: false, claims: { plan: 'pro' } }], total: 120, page: 2, per_page: 50 })
  for (const bad of ['per_page=500', 'page=0', 'search=%00']) assert.equal((await call('GET', `/admin/v1/users?${bad}`, { key })).status, 400, bad)
})

test('custom claims merge into app_metadata, never GoTrue\'s own keys, within the size limit', async t => {
  const { key, hash } = newAdminKey()
  let metadata = { provider: 'email', providers: ['email'], plan: 'free', trial: true }
  const { admin, calls } = fakeAdmin([
    [/^GET \/admin\/users\//, () => ({ status: 200, headers: {}, data: { id: user, app_metadata: metadata } })],
    [/^PUT \/admin\/users\//, body => {
      metadata = { ...metadata, ...body.app_metadata }
      for (const [name, value] of Object.entries(metadata)) if (value === null) delete metadata[name]
      return { status: 200, headers: {}, data: { id: user, app_metadata: metadata } }
    }],
  ])
  const call = await serve(t, { admin, pool: fakePool(() => ({ rows: [] })), keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  const changed = await call('PATCH', `/admin/v1/users/${user}/claims`, { key, body: { set: { plan: 'pro', seats: 5, flags: { beta: true } }, unset: ['trial'] } })
  assert.deepEqual(changed.body, { claims: { plan: 'pro', seats: 5, flags: { beta: true } } })
  assert.deepEqual(calls.at(-1).body, { app_metadata: { plan: 'pro', seats: 5, flags: { beta: true }, trial: null } }, 'a merge patch; null removes')
  assert.deepEqual(metadata.providers, ['email'], "GoTrue's keys stay")
  for (const [body, code] of [
    [{ set: { providers: ['x'] } }, 'invalid_claim_name'], [{ unset: ['provider'] }, 'invalid_claim_name'], [{ set: { '1st': 1 } }, 'invalid_claim_name'],
    [{ set: { plan: null } }, 'invalid_claims'], [{ set: { plan: 'a' }, unset: ['plan'] }, 'invalid_claims'], [{}, 'invalid_claims'], [{ set: [] }, 'invalid_claims'], [{ add: {} }, 'invalid_claims'],
    [{ set: { blob: 'x'.repeat(1000) } }, 'claims_too_large'],
  ]) assert.deepEqual((await call('PATCH', `/admin/v1/users/${user}/claims`, { key, body })).body, { status: 400, code }, JSON.stringify(body).slice(0, 60))
  assert.equal(calls.filter(c => c.method === 'PUT').length, 1, 'refused changes send nothing')
})

test('signs out, bans and deletes users with organization safety', async t => {
  const { key, hash } = newAdminKey()
  let lastOwner = []
  const pool = fakePool(sql => {
    if (sql.includes("m.role = 'owner'")) return { rows: lastOwner }
    if (sql.startsWith('SELECT m.org_id')) return { rows: [{ org_id: org }] }
    if (sql.startsWith('DELETE FROM auth.sessions')) return { rows: [], rowCount: 2 }
    if (sql.startsWith('DELETE FROM gregale_auth.organizations')) return { rows: [], rowCount: 1 }
    if (sql.includes('count(*)::int AS sessions')) return { rows: [{ sessions: 3 }] }
    return { rows: [{ id: org, slug: 'acme', name: 'Acme', role: 'owner' }] }
  })
  const { admin, calls } = fakeAdmin([
    [new RegExp(`^GET /admin/users/${user}$`), () => ({ status: 200, headers: {}, data: { id: user, email: 'a@example.test' } })],
    [/^PUT \/admin\/users\//, body => ({ status: 200, headers: {}, data: { id: user, banned_until: body.ban_duration === 'none' ? null : 'later' } })],
    [/^DELETE \/admin\/users\//, () => ({ status: 200, headers: {}, data: {} })],
  ])
  const call = await serve(t, { admin, pool, keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  const detail = await call('GET', `/admin/v1/users/${user}`, { key })
  assert.equal(detail.body.active_sessions, 3)
  assert.deepEqual(detail.body.organizations, [{ id: org, slug: 'acme', name: 'Acme', role: 'owner' }])
  assert.deepEqual((await call('POST', `/admin/v1/users/${user}/sign-out`, { key, body: {} })).body, { sessions_ended: 2 })
  const banned = await call('POST', `/admin/v1/users/${user}/ban`, { key, body: { duration: '24h' } })
  assert.equal(banned.body.user.banned_until, 'later')
  assert.deepEqual(calls.at(-1).body, { ban_duration: '24h' })
  assert.equal(pool.log.filter(entry => entry.sql.startsWith('DELETE FROM auth.sessions')).length, 2)
  await call('POST', `/admin/v1/users/${user}/ban`, { key, body: { duration: 'none' } })
  assert.equal(pool.log.filter(entry => entry.sql.startsWith('DELETE FROM auth.sessions')).length, 2)
  assert.equal((await call('POST', `/admin/v1/users/${user}/ban`, { key, body: { duration: '1d' } })).body.code, 'invalid_duration')
  lastOwner = [{ slug: 'acme' }]
  assert.deepEqual((await call('DELETE', `/admin/v1/users/${user}`, { key })).body, { status: 409, code: 'last_owner', organizations: ['acme'] })
  assert.equal(calls.filter(c => c.method === 'DELETE').length, 0)
  lastOwner = []
  assert.deepEqual((await call('DELETE', `/admin/v1/users/${user}`, { key })).body, { deleted: true, organizations_deleted: 1 })
  assert.equal((await call('GET', '/admin/v1/users/not-a-uuid', { key })).status, 400)
  assert.equal((await call('GET', `/admin/v1/users/${org}`, { key })).body.code, 'not_found')
})

test('imports in bounded batches and reports skipped rows by index', async t => {
  const { key, hash } = newAdminKey()
  const { admin, calls } = fakeAdmin([[/^POST \/admin\/users$/, body => body.email?.startsWith('dup') ? { status: 422, headers: {}, data: { error_code: 'email_exists', msg: 'A user with this email address has already been registered' } } : { status: 200, headers: {}, data: { id: user } }]])
  const call = await serve(t, { admin, pool: fakePool(() => ({ rows: [] })), keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  const result = await call('POST', '/admin/v1/users/import', { key, body: { users: [
    { email: 'a@example.test', password_hash: bcrypt, email_confirmed: true },
    { email: 'dup@example.test' },
    { email: 'c@example.test', password: 'plain' },
    { email: 'd@example.test' },
    { email: 'A@Example.test' },
    { phone: '+12025550123' },
    { phone: '+12025550123' },
  ] } })
  assert.deepEqual(result.body, { created: 3, skipped: [{ index: 1, code: 'email_exists' }, { index: 2, code: 'unknown_field' }, { index: 4, code: 'duplicate_in_batch' }, { index: 6, code: 'duplicate_in_batch' }] })
  assert.equal(calls.length, 4)
  assert.equal(JSON.stringify(result.body).includes('@'), false)
  assert.equal((await call('POST', '/admin/v1/users/import', { key, body: { users: Array.from({ length: 101 }, (_, i) => ({ email: `u${i}@example.test` })) } })).body.code, 'invalid_batch')
})

test('lists organizations and shows members and pending invitations', async t => {
  const { key, hash } = newAdminKey()
  const pool = fakePool((sql, args) => {
    if (sql.includes('count(*) OVER ()')) return { rows: [{ id: org, slug: 'acme', name: 'Acme', created_at: 'c', mfa_required: false, members: 2, total: 7 }] }
    if (sql.startsWith('SELECT id, slug, name, created_at, mfa_required FROM gregale_auth.organizations')) return { rows: [{ id: org, slug: 'acme', name: 'Acme', created_at: 'c', mfa_required: true }] }
    if (sql.includes('FROM gregale_auth.memberships m JOIN auth.users')) return { rows: [{ user_id: user, email: 'a@example.test', role: 'owner', created_at: 'c', mfa_enabled: false }] }
    if (sql.startsWith('UPDATE gregale_auth.organizations SET mfa_required')) return { rows: args[0] === org ? [{ id: org, slug: 'acme', name: 'Acme', created_at: 'c', mfa_required: args[1] }] : [] }
    if (sql.includes('FROM gregale_auth.org_domains')) return { rows: [{ domain: 'acme.com', verified_at: 'v', join_mode: 'suggest', join_role: 'member' }, { domain: 'acme.io', verified_at: null, join_mode: 'off', join_role: 'member' }] }
    return { rows: [{ id: user, email: 'b@example.test', role: 'member', expires_at: 'e', created_at: 'c' }] }
  })
  const { admin } = fakeAdmin([])
  const call = await serve(t, { admin, pool, keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  const listed = await call('GET', '/admin/v1/orgs?search=a_c', { key })
  assert.deepEqual(listed.body, { organizations: [{ id: org, slug: 'acme', name: 'Acme', created_at: 'c', mfa_required: false, members: 2 }], total: 7, page: 1, per_page: 50 })
  assert.deepEqual(pool.log[0].args, ['a_c', '%a\\_c%', 50, 0])
  const detail = await call('GET', `/admin/v1/orgs/${org}`, { key })
  assert.equal(detail.body.organization.mfa_required, true)
  assert.equal(detail.body.members[0].role, 'owner')
  assert.equal(detail.body.members[0].mfa_enabled, false)
  assert.match(pool.log.find(q => q.sql.includes('JOIN auth.users')).sql, /EXISTS \(SELECT 1 FROM auth\.mfa_factors f WHERE f\.user_id = m\.user_id AND f\.status = 'verified' AND f\.factor_type::text <> 'recovery_code'\) AS mfa_enabled/)
  assert.equal(detail.body.invitations[0].email, 'b@example.test')
  assert.deepEqual(detail.body.domains, [{ domain: 'acme.com', verified: true, join: { mode: 'suggest', role: 'member' } }, { domain: 'acme.io', verified: false, join: { mode: 'off', role: 'member' } }])
  assert.equal((await call('GET', '/admin/v1/orgs/nope', { key })).status, 400)
  // The operator can change the second-factor requirement without being a member.
  assert.deepEqual((await call('PATCH', `/admin/v1/orgs/${org}`, { key, body: { mfa_required: false } })).body.organization.mfa_required, false)
  assert.equal((await call('PATCH', `/admin/v1/orgs/${org}`, { key, body: { mfa_required: 'off' } })).body.code, 'invalid_mfa_required')
  assert.equal((await call('PATCH', `/admin/v1/orgs/${user}`, { key, body: { mfa_required: true } })).status, 404)
})

test('lists sign-in activity newest first, for everyone or one user', async t => {
  const { key, hash } = newAdminKey()
  const entry = i => ({ id: `e${i}`, created_at: `t${i}`, action: 'login', actor: 'user', user_id: user, email: 'a@example.test' })
  const pool = fakePool(() => ({ rows: [entry(1), entry(2), entry(3)] }))
  const call = await serve(t, { admin: fakeAdmin([]).admin, pool, keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  const listed = await call('GET', `/admin/v1/activity?user=${user}&per_page=2&page=3&search=log%25in`, { key })
  assert.equal(listed.status, 200)
  // One extra row tells the page there is more, without counting the log.
  assert.deepEqual(listed.body, { entries: [entry(1), entry(2)], more: true, page: 3, per_page: 2 })
  const { sql, args } = pool.log.at(-1)
  assert.match(sql, /FROM auth\.audit_log_entries/)
  assert.match(sql, /ORDER BY created_at DESC/)
  assert.deepEqual(args, [user, 'log%in', '%log\\%in%', 3, 4, '00000000-0000-0000-0000-000000000000'])
  // An administrator's action counts against the affected user.
  assert.match(sql, /payload->'traits'->>'user_id' = \$1/)
  assert.deepEqual((await call('GET', '/admin/v1/activity', { key })).body.more, false)
  assert.equal(pool.log.at(-1).args[0], '')
  assert.equal((await call('GET', '/admin/v1/activity?user=not-a-uuid', { key })).status, 400)
  assert.equal((await call('GET', '/admin/v1/activity')).status, 401)
})

test("deletes a user's own account only after a recent sign-in with any second step", async () => {
  const session = '5c1b9d2e-0b5f-4d8f-8a3a-7a512f0e6f70'
  let check = [{ allowed: true }]
  const pool = fakePool(sql => {
    if (sql.includes('make_interval')) return { rows: check }
    if (sql.includes("m.role = 'owner'")) return { rows: [] }
    if (sql.startsWith('SELECT m.org_id')) return { rows: [] }
    throw new Error(`unexpected ${sql}`)
  })
  const { admin, calls } = fakeAdmin([[new RegExp(`^DELETE /admin/users/${user}$`), () => ({ status: 200, headers: {}, data: {} })]])
  const claims = { sub: user, session_id: session }
  assert.deepEqual(await deleteOwnAccount({ pool, admin }, claims), [200, { deleted: true, organizations_deleted: 0 }])
  assert.deepEqual(pool.log[0].args, [user, session, 600], 'the session of the token, within AuthReauthenticationSeconds')
  assert.match(pool.log[0].sql, /is_anonymous OR/)
  assert.match(pool.log[0].sql, /aal = 'aal2' OR NOT EXISTS/)
  check = [{ allowed: false }]
  await assert.rejects(deleteOwnAccount({ pool, admin }, claims), { status: 403, code: 'reauthentication_required' })
  check = []
  await assert.rejects(deleteOwnAccount({ pool, admin }, claims), { status: 401, code: 'not_authenticated' })
  assert.equal(calls.length, 1, 'refusals never reach GoTrue')
})

test('serves email templates behind the admin key', async t => {
  const { key, hash } = newAdminKey()
  const call = await serve(t, { admin: fakeAdmin([]).admin, pool: fakePool(() => ({ rows: [] })), keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  assert.equal((await call('GET', '/admin/v1/emails')).status, 401)
  const listed = await call('GET', '/admin/v1/emails', { key })
  assert.equal(listed.status, 200)
  assert.equal(listed.body.emails.length, 11)
  assert.equal((await call('PATCH', '/admin/v1/emails/signup', { key, body: { body: '{{nope}}' } })).body.code, 'unknown_placeholder')
})

test('keeps an imported legacy password beside the new user, or undoes the user', async t => {
  const { key, hash } = newAdminKey()
  const { admin, calls } = fakeAdmin([[/^POST \/admin\/users$/, () => ({ status: 200, headers: {}, data: { id: user } })], [/^DELETE /, () => ({ status: 200, headers: {}, data: {} })]])
  const inserts = []
  let fail = false
  const pool = fakePool((sql, args) => {
    if (sql.startsWith('INSERT INTO gregale_auth.legacy_passwords')) {
      if (fail) throw Object.assign(new Error('down'), { code: '57P01' })
      inserts.push(args)
      return { rows: [], rowCount: 1 }
    }
    return { rows: [] }
  })
  const call = await serve(t, { admin, pool, keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  const legacy = { hasher: 'md5', digest: '5f4dcc3b5aa765d61d8327deb882cf99' }
  let result = await call('POST', '/admin/v1/users/import', { key, body: { users: [{ email: 'a@example.test', legacy_password: legacy }] } })
  assert.deepEqual(result.body, { created: 1, skipped: [] })
  assert.deepEqual(inserts, [[user, 'md5', legacy.digest]])
  assert.equal('legacy_password' in calls[0].body, false)
  // A user who had a password at the old provider is marked too, so it can
  // be asked or a reset sent; a social-only user and one whose hash GoTrue
  // took are not.
  const from = { legacy_provider: 'cognito', legacy_id: 'c' }
  result = await call('POST', '/admin/v1/users/import', { key, body: { users: [
    { email: 'c@example.test', app_metadata: from, password_at_provider: true },
    { email: 'social@example.test', app_metadata: from },
    { email: 'd@example.test', app_metadata: from, password_hash: '$2a$10$' + 'a'.repeat(53) },
  ] } })
  assert.deepEqual(result.body, { created: 3, skipped: [] })
  assert.deepEqual(inserts.slice(1), [[user, null, null]])
  inserts.length = 1
  for (const [record, code] of [
    [{ email: 'e@example.test', app_metadata: from, password_at_provider: 'yes' }, 'invalid_password_at_provider'],
    [{ email: 'e@example.test', app_metadata: from, password_at_provider: true, legacy_password: legacy }, 'conflicting_password'],
    [{ email: 'e@example.test', password_at_provider: true }, 'missing_legacy_provider'],
  ]) assert.throws(() => importRecord(record), { code })
  fail = true
  result = await call('POST', '/admin/v1/users/import', { key, body: { users: [{ email: 'b@example.test', legacy_password: legacy }] } })
  assert.deepEqual(result.body, { created: 0, skipped: [{ index: 0, code: 'auth_unavailable' }] })
  assert.deepEqual(calls.at(-1), { method: 'DELETE', path: `/admin/users/${user}`, body: undefined })
})

test('an address already held by the very user a record names is already_imported, when whole', async t => {
  const { key, hash } = newAdminKey()
  const taken = { status: 422, headers: {}, data: { error_code: 'email_exists', msg: 'taken' } }
  const { admin } = fakeAdmin([[/^POST \/admin\/users$/, () => taken]])
  const held = '00000000-0000-5000-8000-000000000001', half = '00000000-0000-5000-8000-000000000003'
  // held has its legacy row; half was left without it by an earlier run.
  const pool = fakePool((sql, args) => ({ rows: !sql.startsWith('SELECT EXISTS') ? [] : args[0] === held ? [{ legacy: true, totp: false, identities: 0 }] : args[0] === half ? [{ legacy: false, totp: false, identities: 0 }] : [] }))
  const call = await serve(t, { admin, pool, keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  const legacy = { hasher: 'md5', digest: '5f4dcc3b5aa765d61d8327deb882cf99' }
  const result = await call('POST', '/admin/v1/users/import', { key, body: { users: [
    { id: held, email: 'again@example.test', legacy_password: legacy },
    { id: '00000000-0000-5000-8000-000000000002', email: 'taken@example.test' },
    { email: 'noid@example.test' },
    { id: half, email: 'half@example.test', legacy_password: legacy },
    { id: held, phone: '+15555550100', identities: [{ provider: 'google', provider_id: '9' }] },
  ] } })
  assert.deepEqual(result.body.skipped, [{ index: 0, code: 'already_imported' }, { index: 1, code: 'email_exists' }, { index: 2, code: 'email_exists' }, { index: 3, code: 'incomplete_import' }, { index: 4, code: 'duplicate_in_batch' }])
})

test('imports an authenticator secret and social identities beside the user', async t => {
  assert.deepEqual(importExtras({ totp_secret: 'jbsw y3dp ehpk 3pxp', identities: [{ provider: 'google', provider_id: '1093', email: 'a@example.test' }] }),
    { totp: 'JBSWY3DPEHPK3PXP', identities: [{ provider: 'google', provider_id: '1093', email: 'a@example.test' }] })
  const { key, hash } = newAdminKey()
  const { admin } = fakeAdmin([[/^POST \/admin\/users$/, () => ({ status: 200, headers: {}, data: { id: user } })]])
  const pool = fakePool(() => ({ rows: [] }))
  const call = await serve(t, { admin, pool, keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  const result = await call('POST', '/admin/v1/users/import', { key, body: { users: [{ email: 'a@example.test', totp_secret: 'JBSWY3DPEHPK3PXP', identities: [{ provider: 'github', provider_id: '583231' }] }] } })
  assert.deepEqual(result.body, { created: 1, skipped: [] })
  const statements = pool.log.map(q => q.sql.trim().split(/\s+/).slice(0, 3).join(' '))
  assert.deepEqual(statements, ['BEGIN', 'INSERT INTO auth.mfa_factors', 'INSERT INTO auth.identities', 'COMMIT'])
  assert.deepEqual(pool.log[1].args, [user, 'JBSWY3DPEHPK3PXP'])
  assert.deepEqual(pool.log[2].args, [user, 'github', '583231', '{"sub":"583231"}'])
})

test('a social sign-in claimed twice skips the later user with its own code', async t => {
  const { key, hash } = newAdminKey()
  const { admin, calls } = fakeAdmin([
    [/^POST \/admin\/users$/, () => ({ status: 200, headers: {}, data: { id: user } })],
    [/^DELETE /, () => ({ status: 200, headers: {}, data: {} })],
  ])
  const pool = fakePool(sql => {
    if (sql.includes('auth.identities')) throw Object.assign(new Error('duplicate'), { code: '23505', constraint: 'identities_provider_id_provider_unique' })
    return { rows: [] }
  })
  const call = await serve(t, { admin, pool, keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  const google = [{ provider: 'google', provider_id: '1093' }]
  // Within one batch the second claim never reaches GoTrue.
  const result = await call('POST', '/admin/v1/users/import', { key, body: { users: [{ email: 'a@example.test', identities: google }, { email: 'b@example.test', identities: google }] } })
  assert.deepEqual(result.body, { created: 0, skipped: [{ index: 0, code: 'identity_exists' }, { index: 1, code: 'duplicate_in_batch' }] })
  assert.deepEqual(calls.map(c => c.method), ['POST', 'DELETE'])
})

test('a user whose extras failed and who could not be removed is reported, not hidden', async t => {
  const { key, hash } = newAdminKey()
  const { admin } = fakeAdmin([
    [/^POST \/admin\/users$/, () => ({ status: 200, headers: {}, data: { id: user } })],
    [/^DELETE /, () => ({ status: 503, headers: {}, data: {} })],
  ])
  const pool = fakePool(sql => {
    if (sql.includes('auth.mfa_factors')) throw Object.assign(new Error('down'), { code: '57P01' })
    return { rows: [] }
  })
  const call = await serve(t, { admin, pool, keys: adminKeyHashes({ AUTH_ADMIN_KEY_0A1B2C3D: hash }) })
  const result = await call('POST', '/admin/v1/users/import', { key, body: { users: [{ email: 'a@example.test', totp_secret: 'JBSWY3DPEHPK3PXP' }] } })
  assert.deepEqual(result.body, { created: 0, skipped: [{ index: 0, code: 'extras_not_stored' }] })
})
