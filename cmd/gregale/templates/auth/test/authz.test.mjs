import test from 'node:test'
import assert from 'node:assert/strict'
import http from 'node:http'
import { once } from 'node:events'
import { createHash } from 'node:crypto'
import { createAuthzHandler, hashToken, HTTPError, liveSessions, sessionLive } from '../authz.mjs'
import { createServer } from '../server.mjs'

const org = '6f1c1a52-34c0-4a8e-9c55-2f5d7c0e4a11'
const member = '0b5f2f0e-7a51-4d8f-8a3a-5c1b9d2e6f70'
const token = 'eyJhbGciOiJFUzI1NiJ9.eyJzdWIiOiJ4In0.c2ln'

function fakePool(respond) {
  const log = []
  return {
    log,
    async connect() {
      return {
        async query(sql, args) {
          log.push({ sql, args })
          if (/^(BEGIN|COMMIT|ROLLBACK)$/.test(sql) || sql.includes('set_config')) return { rows: [] }
          return respond(sql, args)
        },
        release() { log.push({ sql: 'release' }) },
      }
    },
  }
}

async function serve(t, pool, { authenticate = async () => ({ sub: member, session_id: 'session' }), origins = ['https://app.example.test'], invitations, storage, workflows, teamEnabled = false, deleteAccount = null, orgClaims = false, sessions = null, oauthOrgResources = [] } = {}) {
  const server = createServer({ upstreamPort: 1, authz: createAuthzHandler({ pool, authenticate, origins, invitations, storage, workflows, teamEnabled, deleteAccount, orgClaims, sessions, oauthOrgResources }) })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  t.after(() => server.close())
  const base = `http://127.0.0.1:${server.address().port}/authz/v1`
  return async (method, path, { body, headers = {} } = {}) => {
    const response = await fetch(base + path, { method, headers: { Authorization: `Bearer ${token}`, ...(body ? { 'Content-Type': 'application/json' } : {}), ...headers }, body: body ? JSON.stringify(body) : undefined })
    const text = await response.text()
    return { status: response.status, headers: response.headers, body: text ? JSON.parse(text) : null }
  }
}

test('team endpoints are hidden before authentication and preflight unless explicitly enabled', async t => {
  const pool = fakePool(() => { throw new Error('must not query') })
  let authenticated = 0
  const call = await serve(t, pool, { authenticate: async () => { authenticated++; throw new Error('must not authenticate') } })
  for (const [method, path] of [['GET', `/orgs/${org}/team`], ['POST', `/orgs/${org}/team-actions`], ['GET', `/orgs/${org}/team-actions/${member}`], ['OPTIONS', `/orgs/${org}/team-actions`]]) {
    assert.equal((await call(method, path)).status, 404)
  }
  assert.equal(authenticated, 0); assert.equal(pool.log.length, 0)
})

test('team actions reject ambiguous fields, unsafe context, and malformed cursors before SQL', async t => {
  const pool = fakePool(() => { throw new Error('must not query') })
  const call = await serve(t, pool, { teamEnabled: true })
  const action = { id: member, action: 'invite', email: 'friend@example.test', role: 'member', expected_snapshot: 'a'.repeat(64) }
  for (const patch of [{ tenant_id: org }, { context: { token: 'secret' } }, { context: { product_id: 'wrong' } }, { expires_in: 1 }, { target_id: member }, { role: 'Owner' }, { email: 'a@b\nsecret' }, { email: `${'é'.repeat(200)}@example.test` }, { action: 'set_role', target_id: member }]) {
    const value = await call('POST', `/orgs/${org}/team-actions`, { body: { ...action, ...patch } })
    assert.equal(value.status, 400, JSON.stringify(patch)); assert.ok(!JSON.stringify(value.body).includes('secret'))
  }
  for (const query of ['cursor=wrong', 'cursor=a&cursor=b', 'tenant_id=foreign']) assert.equal((await call('GET', `/orgs/${org}/team-actions?${query}`)).status, 400)
  assert.equal(pool.log.filter(entry => entry.sql.includes('gregale_auth.')).length, 0)
})

test('team reads use verified claims and a scoped transaction and hide upstream failures', async t => {
  const value = { actor_id: member, actor_role: 'owner', members: [], invitations: [], roles: [] }
  const pool = fakePool((sql, args) => {
    assert.match(sql, /gregale_auth.team_state/); assert.equal(args[0], org)
    return { rows: [{ state: value }] }
  })
  const call = await serve(t, pool, { teamEnabled: true })
  const response = await call('GET', `/orgs/${org}/team`)
  assert.equal(response.status, 200); assert.equal(response.body.protocol, 1); assert.match(response.body.snapshot, /^[a-f0-9]{64}$/)
  assert.deepEqual(JSON.parse(pool.log[1].args[0]), { sub: member, session_id: 'session' })
  assert.equal(response.headers.get('cache-control'), 'no-store')
  const bad = await serve(t, fakePool(() => { throw new Error('database password and token') }), { teamEnabled: true })
  assert.deepEqual((await bad('GET', `/orgs/${org}/team`)).body, { status: 500, code: 'internal_error' })
})

test('serves the organization audit log a page at a time, cursor at full precision', async t => {
  const id = i => `0b5f2f0e-7a51-4d8f-8a3a-5c1b9d2e6f7${i}`
  const entry = i => ({ id: id(i), occurred_at: '2026-10-19T10:00:00.123Z', position: `2026-10-19 10:00:00.12345${i}+00`, action: 'member.added' })
  const pool = fakePool((sql, args) => sql.includes('org_audit_entries') ? { rows: Array.from({ length: Math.min(args[3], 3) }, (_, i) => entry(i)) } : { rows: [] })
  const call = await serve(t, pool)
  const first = await call('GET', `/orgs/${org}/audit-log?limit=2`)
  assert.deepEqual(first.body.entries.map(e => Object.keys(e).includes('position')), [false, false], 'positions stay internal')
  assert.deepEqual(pool.log.find(q => q.sql.includes('org_audit_entries')).args, [org, null, null, 2])
  const last = await call('GET', `/orgs/${org}/audit-log?cursor=${first.body.next}`)
  assert.equal(last.body.next, null, 'a short page is the last')
  assert.deepEqual(pool.log.filter(q => q.sql.includes('org_audit_entries')).at(-1).args, [org, '2026-10-19 10:00:00.123451+00', id(1), 50])
  for (const query of ['limit=0', 'limit=101', 'limit=x', 'cursor=nope', `cursor=${Buffer.from('["x","y"]').toString('base64url')}`]) {
    assert.equal((await call('GET', `/orgs/${org}/audit-log?${query}`)).status, 400, query)
  }
})

test('authenticates before any database work', async t => {
  const pool = fakePool(() => ({ rows: [] }))
  const call = await serve(t, pool, { authenticate: async () => { throw new HTTPError(401, 'not_authenticated') } })
  assert.equal((await call('GET', '/orgs')).status, 401)
  assert.equal((await call('GET', '/orgs', { headers: { Authorization: 'Bearer not-a-jwt' } })).status, 401)
  assert.equal((await call('GET', '/orgs', { headers: { Authorization: '' } })).status, 401)
  assert.equal(pool.log.length, 0)
})

test('runs each call in one transaction scoped to the caller claims', async t => {
  const pool = fakePool(() => ({ rows: [{ id: org, slug: 'acme', name: 'Acme', role: 'owner' }] }))
  const call = await serve(t, pool)
  const response = await call('GET', '/orgs')
  assert.equal(response.status, 200)
  assert.equal(response.body.organizations[0].slug, 'acme')
  const statements = pool.log.map(entry => entry.sql)
  assert.deepEqual(statements.slice(0, 2), ['BEGIN', "SELECT set_config('request.jwt.claims', $1, true)"])
  assert.deepEqual(JSON.parse(pool.log[1].args[0]), { sub: member, session_id: 'session' })
  assert.match(statements[2], /gregale_auth\.list_organizations\(\)/)
  assert.deepEqual(statements.slice(3), ['COMMIT', 'release'])
})

test('maps stable SQL errors and hides everything else', async t => {
  let failure
  const pool = fakePool(() => { throw failure })
  const call = await serve(t, pool)
  for (const [error, status, code] of [
    [{ code: '23505', message: 'slug_taken' }, 409, 'slug_taken'],
    [{ code: '42501', message: 'forbidden' }, 403, 'forbidden'],
    [{ code: '23514', message: 'last_owner' }, 409, 'last_owner'],
    [{ code: '28000', message: 'not_authenticated' }, 401, 'not_authenticated'],
    [{ code: '42501', message: 'permission denied for table memberships' }, 403, 'invalid_request'],
    [{ code: 'XX000', message: 'internal detail with secrets' }, 500, 'internal_error'],
  ]) {
    failure = Object.assign(new Error(error.message), { code: error.code })
    const response = await call('POST', '/orgs', { body: { slug: 'acme', name: 'Acme' } })
    assert.equal(response.status, status, error.message)
    assert.deepEqual(response.body, { status, code })
  }
  assert.ok(pool.log.some(entry => entry.sql === 'ROLLBACK'))
})

test('validates input before calling SQL', async t => {
  const pool = fakePool(() => ({ rows: [{}] }))
  const call = await serve(t, pool)
  assert.equal((await call('POST', '/orgs', { body: { name: 'Acme' } })).body.code, 'invalid_slug')
  assert.equal((await call('GET', '/orgs/not-a-uuid/members')).body.code, 'invalid_id')
  assert.equal((await call('PATCH', `/orgs/${org}/members/${member}`, { body: { role: '' } })).body.code, 'invalid_role')
  assert.equal((await call('POST', `/orgs/${org}/invitations`, { body: { email: 'a@example.test', role: 'member', expires_in: 1.5 } })).body.code, 'invalid_expires_in')
  assert.equal((await call('POST', '/invitations/accept', { body: { token: 'short' } })).body.code, 'invalid_token')
  assert.equal((await call('GET', '/nowhere')).status, 404)
  assert.equal(pool.log.filter(entry => entry.sql.includes('gregale_auth.')).length, 0)
})

test('rejects non-JSON bodies', async t => {
  const call = await serve(t, fakePool(() => ({ rows: [{}] })))
  const response = await call('POST', '/orgs', { headers: { 'Content-Type': 'text/plain' } })
  assert.equal(response.status, 415)
})

test('returns an invitation token once and stores only its hash', async t => {
  const pool = fakePool((sql, args) => ({ rows: [{ id: member, email: args[1], role: args[2], expires_at: 'later' }] }))
  const call = await serve(t, pool)
  const response = await call('POST', `/orgs/${org}/invitations`, { body: { email: 'bob@example.test', role: 'member' } })
  assert.equal(response.status, 201)
  assert.match(response.body.token, /^[A-Za-z0-9_-]{43}$/)
  const invite = pool.log.find(entry => entry.sql.includes('gregale_auth.invite('))
  const expected = createHash('sha256').update(Buffer.from(response.body.token, 'base64url')).digest()
  assert.deepEqual(invite.args[3], expected)
  assert.equal(invite.args[4], 604800)
  assert.ok(!JSON.stringify(invite.args).includes(response.body.token))
  assert.deepEqual(hashToken(response.body.token), expected)
})

test('answers authorization checks', async t => {
  const pool = fakePool(() => ({ rows: [{ allowed: true }] }))
  const call = await serve(t, pool)
  const response = await call('POST', '/authorize', { body: { action: 'read', resource: `org/${org}/doc/1` } })
  assert.deepEqual(response.body, { allowed: true })
  assert.deepEqual(pool.log.find(entry => entry.sql.includes('authorize(')).args, ['read', `org/${org}/doc/1`])
})

test('allows browser calls only from the application origins', async t => {
  const call = await serve(t, fakePool(() => ({ rows: [] })))
  const allowed = await call('OPTIONS', '/orgs', { headers: { Origin: 'https://app.example.test' } })
  assert.equal(allowed.status, 204)
  assert.equal(allowed.headers.get('access-control-allow-origin'), 'https://app.example.test')
  const denied = await call('OPTIONS', '/orgs', { headers: { Origin: 'https://evil.example.test' } })
  assert.equal(denied.status, 403)
  const plain = await call('GET', '/orgs', { headers: { Origin: 'https://evil.example.test' } })
  assert.equal(plain.headers.get('access-control-allow-origin'), null)
})

test('emails invitations through the provider and withholds the token', async t => {
  const sent = []
  // The owner's invitation template is read in the same transaction.
  const pool = fakePool((sql, args) => sql.includes('email_templates') ? { rows: [{ type: 'organization_invitation', subject: 'Welcome to {{org}}', body: 'Hi! {{org}} uses {{app}}.' }] } : { rows: [{ id: member, email: args[1], role: args[2], expires_at: 'later', org_name: 'Acme' }] })
  const call = await serve(t, pool, { invitations: { mailer: { send: async (m, key) => { sent.push({ m, key }) } }, external: 'https://shop-auth.gregale.app', app: 'shop.example.test' } })
  const response = await call('POST', `/orgs/${org}/invitations`, { body: { email: 'bob@example.test', role: 'member' } })
  assert.equal(response.status, 201)
  assert.equal(response.body.delivered, true)
  assert.equal(response.body.token, undefined)
  assert.equal(response.body.org_name, undefined)
  assert.equal(sent[0].m.to, 'bob@example.test')
  assert.equal(sent[0].m.subject, 'Welcome to Acme')
  assert.match(sent[0].m.text, /^Hi! Acme uses shop\.example\.test\.$/m)
  assert.match(sent[0].m.text, /^https:\/\/shop-auth\.gregale\.app\/ui\/invitation#token=[A-Za-z0-9_-]{43}$/m)
  // The email goes out before the invitation commits.
  const order = pool.log.map(entry => entry.sql)
  assert.ok(order.indexOf('COMMIT') > order.findIndex(sql => sql.includes('gregale_auth.invite(')))
})

test('a failed invitation email rolls the invitation back', async t => {
  const pool = fakePool((sql, args) => sql.includes('email_templates') ? { rows: [] } : { rows: [{ id: member, email: args[1], role: args[2], expires_at: 'later', org_name: 'Acme' }] })
  const { EmailError } = await import('../email.mjs')
  const call = await serve(t, pool, { invitations: { mailer: { send: async () => { throw new EmailError(503, 'email_provider_unavailable') } }, external: 'https://x.test', app: 'x' } })
  const response = await call('POST', `/orgs/${org}/invitations`, { body: { email: 'bob@example.test', role: 'member' } })
  assert.deepEqual(response.body, { status: 503, code: 'email_provider_unavailable' })
  assert.ok(pool.log.some(entry => entry.sql === 'ROLLBACK'))
  assert.ok(!pool.log.some(entry => entry.sql === 'COMMIT'))
})

test('signs object URLs only after authorize allows the operation', async t => {
  let allowed = true
  const pool = fakePool(() => ({ rows: [{ allowed }] }))
  const storage = new Map([['uploads', { endpoint: new URL('https://s3.gregale.dev'), region: 'us-east-1', bucket: 'b-123', accessKeyId: 'AK', secretAccessKey: 'SK', virtualHosted: false }]])
  const call = await serve(t, pool, { storage })
  const key = `org/${org}/reports/q3.pdf`
  const read = await call('POST', '/storage/sign', { body: { bucket: 'uploads', key } })
  assert.equal(read.status, 200)
  assert.equal(read.body.method, 'GET')
  assert.equal(read.body.expires_in, 60)
  assert.match(read.body.url, /^https:\/\/s3\.gregale\.dev\/b-123\/org\/[0-9a-f-]+\/reports\/q3\.pdf\?X-Amz-Algorithm=AWS4-HMAC-SHA256&.*X-Amz-Expires=60&.*X-Amz-Signature=[0-9a-f]{64}$/)
  assert.doesNotMatch(read.body.url, /SK/)
  assert.deepEqual(pool.log.find(entry => entry.sql.includes('authorize(')).args, ['storage:read', `org/${org}/uploads/reports/q3.pdf`])
  const write = await call('POST', '/storage/sign', { body: { bucket: 'uploads', key, operation: 'write', size: 2048, content_type: 'application/pdf' } })
  assert.equal(write.body.method, 'PUT')
  assert.deepEqual(write.body.headers, { 'Content-Length': '2048', 'Content-Type': 'application/pdf' })
  assert.match(write.body.url, /X-Amz-SignedHeaders=content-length%3Bcontent-type%3Bhost&/)
  assert.equal((await call('POST', '/storage/sign', { body: { bucket: 'uploads', key, operation: 'write' } })).body.code, 'invalid_size')
  assert.equal((await call('POST', '/storage/sign', { body: { bucket: 'uploads', key, operation: 'write', size: 104857601 } })).body.code, 'object_too_large')
  assert.equal((await call('POST', '/storage/sign', { body: { bucket: 'uploads', key, operation: 'write', size: 10, content_type: 'a\nb' } })).body.code, 'invalid_content_type')
  assert.equal((await call('POST', '/storage/sign', { body: { bucket: 'uploads', key, size: 10 } })).body.code, 'invalid_operation')
  allowed = false
  assert.equal((await call('POST', '/storage/sign', { body: { bucket: 'uploads', key } })).status, 403)
  assert.equal((await call('POST', '/storage/sign', { body: { bucket: 'other', key } })).body.code, 'unknown_bucket')
  assert.equal((await call('POST', '/storage/sign', { body: { bucket: 'uploads', key: 'no-org/x' } })).body.code, 'invalid_key')
  assert.equal((await call('POST', '/storage/sign', { body: { bucket: 'uploads', key, operation: 'move' } })).body.code, 'invalid_operation')
  assert.equal((await call('POST', '/storage/sign', { body: { bucket: 'uploads', key, operation: 'delete', size: 10 } })).body.code, 'invalid_operation')
  allowed = true
  const removal = await call('POST', '/storage/sign', { body: { bucket: 'uploads', key, operation: 'delete' } })
  assert.equal(removal.body.method, 'DELETE')
  assert.equal(removal.body.headers, undefined)
  assert.deepEqual(pool.log.findLast(entry => entry.sql.includes('authorize(')).args, ['storage:delete', `org/${org}/uploads/reports/q3.pdf`])
})

test('starts workflows only when authorized and configured', async t => {
  let allowed = true
  const starts = []
  const pool = fakePool(() => ({ rows: [{ allowed }] }))
  const call = await serve(t, pool, { workflows: async request => { starts.push(request); return { accepted: true, duplicate: false, source: 'app.x' } } })
  const response = await call('POST', '/workflows/onboard/start', { body: { org, input: { plan: 'pro' }, idempotency_key: 'req-1' } })
  assert.equal(response.status, 202)
  assert.deepEqual(starts[0], { name: 'onboard', org, user: member, input: { plan: 'pro' }, idempotencyKey: 'req-1' })
  assert.deepEqual(pool.log.find(entry => entry.sql.includes('authorize(')).args, ['workflow:start', `org/${org}/workflow/onboard`])
  assert.equal((await call('POST', '/workflows/onboard/start', { body: { org, idempotency_key: 'has space' } })).body.code, 'invalid_idempotency_key')
  assert.equal((await call('POST', '/workflows/Bad Name/start', { body: { org } })).status, 404)
  allowed = false
  assert.equal((await call('POST', '/workflows/onboard/start', { body: { org } })).status, 403)
  assert.equal(starts.length, 1)
  const unconfigured = await serve(t, fakePool(() => ({ rows: [{ allowed: true }] })))
  assert.equal((await unconfigured('POST', '/workflows/onboard/start', { body: { org } })).body.code, 'workflows_unconfigured')
})

test('lists the caller own sessions and ends another one', async t => {
  const other = '7a1b2c3d-0000-4000-8000-000000000002'
  const pool = fakePool(sql => {
    if (sql.includes('list_sessions')) return { rows: [{ id: other, created_at: '2026-10-18T09:00:00Z', last_active_at: '2026-10-18T10:00:00Z', user_agent: 'Mozilla/5.0', ip: '203.0.113.7', aal: 'aal1', current: false }] }
    if (sql.includes('end_session')) {
      const failure = Object.assign(new Error('current_session'), { code: '22023' })
      if (pool.log.at(-1).args[0] !== other) throw failure
      return { rows: [{}] }
    }
    throw new Error(`unexpected ${sql}`)
  })
  const call = await serve(t, pool)
  const listed = await call('GET', '/sessions')
  assert.equal(listed.status, 200)
  assert.equal(listed.body.sessions[0].ip, '203.0.113.7')
  assert.equal((await call('DELETE', `/sessions/${other}`)).status, 204)
  assert.deepEqual(pool.log.filter(q => q.sql.includes('end_session')).map(q => q.args), [[other]])
  assert.deepEqual((await call('DELETE', `/sessions/${member}`)).body, { status: 400, code: 'current_session' })
  assert.equal((await call('DELETE', '/sessions/not-a-session')).status, 400)
  assert.equal((await call('POST', '/sessions', { body: {} })).status, 404)
})

test('deletes the caller own account only when the app allows it', async t => {
  const pool = fakePool(sql => { throw new Error(`unexpected ${sql}`) })
  const off = await serve(t, pool)
  assert.equal((await off('DELETE', '/account')).status, 404)
  const deleted = []
  const on = await serve(t, pool, { deleteAccount: async claims => { deleted.push(claims.sub); return [409, { status: 409, code: 'last_owner', organizations: ['acme'] }] } })
  assert.deepEqual((await on('DELETE', '/account')).body, { status: 409, code: 'last_owner', organizations: ['acme'] })
  assert.deepEqual(deleted, [member])
  const client = await serve(t, pool, { authenticate: async () => ({ sub: member, session_id: 'session', client_id: 'c1' }), deleteAccount: async () => { throw new Error('reached') } })
  assert.equal((await client('DELETE', '/account')).body.code, 'oauth_client_token')
})

test('requires a second factor for an organization and tells members refused for lacking one', async t => {
  let blocked = true
  const pool = fakePool((sql, args) => {
    if (sql.includes('set_organization_mfa')) return { rows: [{ id: args[0], slug: 'acme', name: 'Acme', mfa_required: args[1] }] }
    if (sql.includes('list_members')) throw Object.assign(new Error('forbidden'), { code: '42501' })
    if (sql.includes('mfa_blocks')) return { rows: [{ blocked }] }
    if (sql.includes('list_organizations')) return { rows: [{ id: org, slug: 'acme', mfa_required: true }] }
    return { rows: [] }
  })
  const call = await serve(t, pool)
  assert.deepEqual((await call('PATCH', `/orgs/${org}`, { body: { mfa_required: true } })).body, { id: org, slug: 'acme', name: 'Acme', mfa_required: true })
  for (const body of [{}, { mfa_required: 'yes' }, { mfa_required: null }]) assert.equal((await call('PATCH', `/orgs/${org}`, { body })).body.code, 'invalid_mfa_required')
  assert.equal((await call('GET', '/orgs')).body.organizations[0].mfa_required, true)
  assert.match(pool.log.find(q => q.sql.includes('list_organizations')).sql, /mfa_required FROM gregale_auth\.list_organizations/)
  assert.deepEqual((await call('GET', `/orgs/${org}/members`)).body, { status: 403, code: 'mfa_required' })
  assert.deepEqual(pool.log.find(q => q.sql.includes('mfa_blocks')).args, [org])
  blocked = false
  assert.deepEqual((await call('GET', `/orgs/${org}/members`)).body, { status: 403, code: 'forbidden' }, 'a refusal for another reason stays forbidden')
  assert.equal((await call('GET', `/orgs/${org}/nowhere`)).status, 404)
})

test('chooses the session organization only when organization claims are on', async t => {
  const pool = fakePool((sql, args) => sql.includes('set_active_organization') ? { rows: args[0] ? [{ id: args[0], slug: 'acme', role: 'member' }] : [] } : { rows: [] })
  const off = await serve(t, pool)
  assert.equal((await off('POST', '/active-organization', { body: { org } })).status, 404)
  const on = await serve(t, pool, { orgClaims: true })
  assert.deepEqual((await on('POST', '/active-organization', { body: { org } })).body, { organization: { id: org, slug: 'acme', role: 'member' } })
  assert.deepEqual((await on('POST', '/active-organization', { body: { org: null } })).body, { organization: null })
  assert.deepEqual(pool.log.filter(q => q.sql.includes('set_active_organization')).map(q => q.args), [[org], [null]])
  assert.equal((await on('POST', '/active-organization', { body: { org: 'acme' } })).status, 400)
  assert.equal((await on('POST', '/active-organization', { body: {} })).status, 400)
})

test('leaves sessions past the app limits out of the list', async t => {
  const now = Date.parse('2026-10-18T12:00:00Z')
  const policy = { maxAgeMinutes: 60, idleMinutes: 30 }
  const session = (created, active) => ({ created_at: new Date(now - created * 60000).toISOString(), last_active_at: new Date(now - active * 60000).toISOString() })
  assert.equal(sessionLive(session(50, 10), policy, now), true)
  assert.equal(sessionLive(session(70, 10), policy, now), false, 'older than the maximum age')
  assert.equal(sessionLive(session(50, 40), policy, now), false, 'idle too long')
  assert.equal(sessionLive(session(5000, 5000), null, now), true, 'no limits')
  const old = { id: 'o', created_at: '2020-01-01T00:00:00Z', last_active_at: '2020-01-01T00:00:00Z', current: false }
  const mine = { ...old, id: 'm', current: true }
  const pool = fakePool(sql => sql.includes('list_sessions') ? { rows: [old, mine] } : { rows: [] })
  const call = await serve(t, pool, { sessions: { maxAgeMinutes: 60, idleMinutes: null } })
  assert.deepEqual((await call('GET', '/sessions')).body.sessions.map(s => s.id), ['m'], 'the caller\'s own session always shows')
})

test('with one session per user, lists only the most recently active session and the caller\'s', async t => {
  const now = Date.parse('2026-10-20T12:00:00Z')
  const at = minutes => new Date(now - minutes * 60000).toISOString()
  const session = (id, active, current = false) => ({ id, created_at: at(active + 1), last_active_at: at(active), current })
  const newest = session('n', 1), older = session('o', 5), oldest = session('x', 9)
  const single = { maxAgeMinutes: null, idleMinutes: null, singlePerUser: true }
  assert.deepEqual(liveSessions([newest, older, oldest], single, now).map(s => s.id), ['n'])
  assert.deepEqual(liveSessions([oldest, newest, older], single, now).map(s => s.id), ['n'], 'whatever order the rows come in')
  assert.deepEqual(liveSessions([newest, { ...older, current: true }, oldest], single, now).map(s => s.id), ['n', 'o'], 'the caller\'s revoked session still shows')
  assert.deepEqual(liveSessions([newest, older], { ...single, singlePerUser: false }, now).map(s => s.id), ['n', 'o'])
  // A newer session past the idle limit is not the one that lives.
  assert.deepEqual(liveSessions([newest, older], { ...single, idleMinutes: 3 }, now).map(s => s.id), ['n'])
  assert.deepEqual(liveSessions([session('i', 10), older], { ...single, idleMinutes: 8 }, now).map(s => s.id), ['o'])
  const pool = fakePool(sql => sql.includes('list_sessions') ? { rows: [newest, older, { ...oldest, current: true }] } : { rows: [] })
  const call = await serve(t, pool, { sessions: single })
  assert.deepEqual((await call('GET', '/sessions')).body.sessions.map(s => s.id), ['n', 'x'])
})

test('a client token lists organizations only for a resource the owner named', async t => {
  const resource = 'https://shop.example.com/mcp'
  const pool = fakePool(sql => sql.includes('list_organizations') ? { rows: [{ id: org, slug: 'acme', name: 'Acme', role: 'member' }] } : { rows: [] })
  const as = aud => ({ authenticate: async () => ({ sub: member, session_id: 'session', client_id: 'c1', aud }), oauthOrgResources: [resource] })
  const allowed = await (await serve(t, pool, as(resource)))('GET', '/orgs')
  assert.equal(allowed.status, 200)
  assert.equal(allowed.body.organizations[0].id, org)
  for (const aud of ['oauth-client', 'https://other.example.com/mcp', [resource, 'oauth-client'], undefined]) {
    assert.equal((await (await serve(t, pool, as(aud)))('GET', '/orgs')).body.code, 'oauth_client_token', JSON.stringify(aud))
  }
  // Creating an organization, and every other route, stays closed.
  assert.equal((await (await serve(t, pool, as(resource)))('POST', '/orgs', { body: { slug: 'x', name: 'X' } })).body.code, 'oauth_client_token')
  assert.equal((await (await serve(t, pool, as(resource)))('GET', `/orgs/${org}/members`)).body.code, 'oauth_client_token')
  // Without the setting no client token lists organizations.
  assert.equal((await (await serve(t, pool, { authenticate: as(resource).authenticate }))('GET', '/orgs')).body.code, 'oauth_client_token')
})
