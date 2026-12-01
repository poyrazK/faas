import test from 'node:test'
import assert from 'node:assert/strict'
import http from 'node:http'
import { once } from 'node:events'
import { createHash, createHmac, pbkdf2Sync, scryptSync } from 'node:crypto'
import { createLegacySignIn, legacyConfig, legacyDigestError, legacyResets, legacySession, verifyLegacyPassword, verifyRemote } from '../legacy.mjs'
import { limits } from '../config.mjs'
import { createServer } from '../server.mjs'
import { budgets } from '../attempts.mjs'

const password = 'correct horse battery'

test('verifies each legacy digest format, either encoding', async () => {
  const django = `pbkdf2_sha256$1000$rawsalt$${pbkdf2Sync(password, 'rawsalt', 1000, 32, 'sha256').toString('base64')}`
  const clerkSalt = Buffer.from('saltbytes').toString('base64')
  const clerk = `pbkdf2_sha256$1000$${clerkSalt}$${pbkdf2Sync(password, Buffer.from('saltbytes'), 1000, 32, 'sha256').toString('hex')}`
  const sha512 = `pbkdf2_sha512$1000$s$${pbkdf2Sync(password, 's', 1000, 64, 'sha512').toString('base64')}`
  const scrypt = `$scrypt$n=1024,r=8,p=1$${Buffer.from('salt').toString('base64')}$${scryptSync(password, Buffer.from('salt'), 32, { N: 1024, r: 8, p: 1 }).toString('base64')}`
  for (const [hasher, digest] of [
    ['pbkdf2_sha256_django', django], ['pbkdf2_sha256', django], ['pbkdf2_sha256', clerk], ['pbkdf2_sha512', sha512],
    ['sha256', createHash('sha256').update(password).digest('hex')], ['sha512', createHash('sha512').update(password).digest('base64')],
    ['md5', createHash('md5').update(password).digest('hex')],
    ['sha256_salted', `pepper$${createHash('sha256').update('pepper' + password).digest('hex')}`],
    ['sha512_salted', `pepper$${createHash('sha512').update(password + 'pepper').digest('hex')}`],
    ['scrypt', scrypt],
  ]) {
    assert.equal(legacyDigestError(hasher, digest), null, hasher)
    assert.equal(await verifyLegacyPassword(hasher, digest, password), true, hasher)
    assert.equal(await verifyLegacyPassword(hasher, digest, password + '!'), false, hasher)
  }
  // Django's salt is never read as base64.
  assert.equal(await verifyLegacyPassword('pbkdf2_sha256_django', clerk, password), false)
})

test('refuses digests that are malformed or too costly to check', () => {
  for (const [hasher, digest] of [
    ['bcrypt', '$2b$10$x'], ['pbkdf2_sha256', 'pbkdf2_sha256$3000000$s$' + 'A'.repeat(44)], ['pbkdf2_sha256', 'pbkdf2_sha512$1000$s$' + 'A'.repeat(88)],
    ['sha256', 'abc'], ['md5', createHash('sha256').update('x').digest('hex')], ['sha256_salted', 'nosalt'],
    ['scrypt', `$scrypt$n=1048576,r=8,p=1$c2FsdA==$${'A'.repeat(44)}`], ['scrypt', `$scrypt$n=1000,r=8,p=1$c2FsdA==$${'A'.repeat(44)}`],
    ['md5', 'x'.repeat(2000)],
    // A scrypt hash that decodes to nothing would match any password.
    ['scrypt', '$scrypt$n=16384,r=8,p=1$c2FsdA==$================'], ['scrypt', `$scrypt$n=16384,r=8,p=1$c2FsdA==$${'A'.repeat(20)}`], ['scrypt', `$scrypt$n=16384,r=8,p=1$==$${'A'.repeat(44)}`],
    // A salt that reads as hex and base64 is derived three times: 3 × 1M
    // iterations is past the limit, and so is a hash longer than a block.
    ['pbkdf2_sha256', 'pbkdf2_sha256$1000000$abcd1234$' + 'A'.repeat(43) + '='], ['pbkdf2_sha256', 'pbkdf2_sha256$1000$s$' + 'A'.repeat(88)],
  ]) assert.notEqual(legacyDigestError(hasher, digest), null, `${hasher} ${digest.slice(0, 40)}`)
})

test('reads remote verification settings', () => {
  assert.equal(legacyConfig({}), null)
  const cognito = legacyConfig({ AUTH_LEGACY_PROVIDER: 'cognito', AUTH_LEGACY_UNTIL: '2027-01-31T00:00:00Z', AUTH_LEGACY_CLIENT_ID: 'abc123', AUTH_LEGACY_COGNITO_REGION: 'us-east-1' })
  assert.equal(cognito.region, 'us-east-1')
  assert.equal(cognito.until.toISOString(), '2027-01-31T00:00:00.000Z')
  const auth0 = legacyConfig({ AUTH_LEGACY_PROVIDER: 'auth0', AUTH_LEGACY_UNTIL: '2027-01-31T00:00:00Z', AUTH_LEGACY_CLIENT_ID: 'abc', AUTH_LEGACY_CLIENT_SECRET: 's3cret', AUTH_LEGACY_AUTH0_DOMAIN: 'Shop.us.auth0.com' })
  assert.deepEqual([auth0.domain, auth0.connection], ['shop.us.auth0.com', 'Username-Password-Authentication'])
  for (const env of [
    { AUTH_LEGACY_PROVIDER: 'okta' },
    { AUTH_LEGACY_PROVIDER: 'cognito', AUTH_LEGACY_UNTIL: 'soon', AUTH_LEGACY_CLIENT_ID: 'a', AUTH_LEGACY_COGNITO_REGION: 'us-east-1' },
    { AUTH_LEGACY_PROVIDER: 'cognito', AUTH_LEGACY_UNTIL: '2027-01-31T00:00:00Z', AUTH_LEGACY_CLIENT_ID: 'a', AUTH_LEGACY_COGNITO_REGION: '169.254.169.254' },
    { AUTH_LEGACY_PROVIDER: 'auth0', AUTH_LEGACY_UNTIL: '2027-01-31T00:00:00Z', AUTH_LEGACY_CLIENT_ID: 'a', AUTH_LEGACY_CLIENT_SECRET: 's', AUTH_LEGACY_AUTH0_DOMAIN: 'localhost:8080' },
    { AUTH_LEGACY_PROVIDER: 'auth0', AUTH_LEGACY_UNTIL: '2027-01-31T00:00:00Z', AUTH_LEGACY_CLIENT_ID: 'a', AUTH_LEGACY_AUTH0_DOMAIN: 'shop.auth0.com' },
  ]) assert.throws(() => legacyConfig(env), JSON.stringify(env))
})

function fakeFetch(answer) {
  const calls = []
  return { calls, fetch: async (url, init) => { calls.push({ url, init, body: JSON.parse(init.body) }); return { status: answer.status, json: async () => answer.body } } }
}

test('asks Cognito and Auth0, and counts only a completed sign-in', async () => {
  const cognito = { provider: 'cognito', region: 'eu-west-1', clientId: 'client', clientSecret: 'shh' }
  let fake = fakeFetch({ status: 200, body: { AuthenticationResult: { AccessToken: 'x' } } })
  assert.equal(await verifyRemote(cognito, { legacy_id: 'ann' }, password, '203.0.113.7', fake.fetch), true)
  const { url, init, body } = fake.calls[0]
  assert.equal(url, 'https://cognito-idp.eu-west-1.amazonaws.com/')
  assert.equal(init.headers['x-amz-target'], 'AWSCognitoIdentityProviderService.InitiateAuth')
  assert.deepEqual(body.AuthParameters, { USERNAME: 'ann', PASSWORD: password, SECRET_HASH: createHmac('sha256', 'shh').update('annclient').digest('base64') })
  assert.equal(body.UserContextData.IpAddress, '203.0.113.7')
  // A sign-in Cognito would finish with another step is neither a match
  // nor a wrong password; throttling is an outage, not a wrong password.
  fake = fakeFetch({ status: 200, body: { ChallengeName: 'SOFTWARE_TOKEN_MFA', Session: 's' } })
  assert.equal(await verifyRemote(cognito, { legacy_id: 'ann' }, password, '203.0.113.7', fake.fetch), null)
  fake = fakeFetch({ status: 400, body: { __type: 'NotAuthorizedException' } })
  assert.equal(await verifyRemote(cognito, { legacy_id: 'ann' }, password, '203.0.113.7', fake.fetch), false)
  fake = fakeFetch({ status: 400, body: { __type: 'TooManyRequestsException' } })
  await assert.rejects(verifyRemote(cognito, { legacy_id: 'ann' }, password, '203.0.113.7', fake.fetch), { name: 'ProviderUnavailable' })

  const auth0 = { provider: 'auth0', domain: 'shop.us.auth0.com', clientId: 'c', clientSecret: 's', connection: 'db' }
  const ann = { email: 'ann@example.com', legacy_id: 'auth0|1' }
  fake = fakeFetch({ status: 200, body: { access_token: 'x', id_token: idToken('auth0|1') } })
  assert.equal(await verifyRemote(auth0, ann, password, '203.0.113.7', fake.fetch), true)
  assert.equal(fake.calls[0].url, 'https://shop.us.auth0.com/oauth/token')
  assert.deepEqual([fake.calls[0].body.username, fake.calls[0].body.realm, fake.calls[0].init.headers['auth0-forwarded-for']], ['ann@example.com', 'db', '203.0.113.7'])
  fake = fakeFetch({ status: 403, body: { error: 'mfa_required' } })
  assert.equal(await verifyRemote(auth0, ann, password, '203.0.113.7', fake.fetch), null)
  fake = fakeFetch({ status: 403, body: { error: 'invalid_grant' } })
  assert.equal(await verifyRemote(auth0, ann, password, '203.0.113.7', fake.fetch), false)
  for (const status of [429, 503]) {
    fake = fakeFetch({ status, body: {} })
    await assert.rejects(verifyRemote(auth0, ann, password, '203.0.113.7', fake.fetch), { name: 'ProviderUnavailable' })
  }
  // Anyone can sign up at Auth0 with another user's email: only the
  // imported account counts, and a social-only user is never asked about.
  fake = fakeFetch({ status: 200, body: { access_token: 'x', id_token: idToken('auth0|attacker') } })
  assert.equal(await verifyRemote(auth0, ann, password, '203.0.113.7', fake.fetch), false)
  fake = fakeFetch({ status: 200, body: { access_token: 'x' } })
  assert.equal(await verifyRemote(auth0, ann, password, '203.0.113.7', fake.fetch), false)
  fake = fakeFetch({ status: 200, body: { access_token: 'x', id_token: idToken('google-oauth2|1') } })
  // Nothing to check is not a wrong password.
  assert.equal(await verifyRemote(auth0, { email: 'ann@example.com', legacy_id: 'google-oauth2|1' }, password, '203.0.113.7', fake.fetch), null)
  assert.equal(await verifyRemote(cognito, { legacy_id: null }, password, '203.0.113.7', fake.fetch), null)
  assert.equal(fake.calls.length, 0)
  // A user of another database connection is not asked about in this one.
  fake = fakeFetch({ status: 200, body: { access_token: 'x', id_token: idToken('auth0|1') } })
  assert.equal(await verifyRemote(auth0, { ...ann, connection: 'LegacyDB' }, password, '203.0.113.7', fake.fetch), null)
  assert.equal(await verifyRemote(auth0, { ...ann, connection: 'db' }, password, '203.0.113.7', fake.fetch), true)
  // A database account linked under a social primary: Auth0 names the
  // primary user, whichever identity signed in.
  const linked = { email: 'ann@example.com', legacy_id: 'auth0|abc', primary_id: 'google-oauth2|123' }
  fake = fakeFetch({ status: 200, body: { access_token: 'x', id_token: idToken('google-oauth2|123') } })
  assert.equal(await verifyRemote(auth0, linked, password, '203.0.113.7', fake.fetch), true)
  fake = fakeFetch({ status: 200, body: { access_token: 'x', id_token: idToken('google-oauth2|999') } })
  assert.equal(await verifyRemote(auth0, linked, password, '203.0.113.7', fake.fetch), false)
})

function idToken(sub) {
  return ['e30', Buffer.from(JSON.stringify({ sub })).toString('base64url'), 'sig'].join('.')
}

const id = '11111111-2222-4333-8444-555555555555'

function fakePool(row) {
  const queries = []
  return { queries, query: async (sql, args) => { queries.push({ sql, args }); return { rows: sql.startsWith('SELECT') && row ? [row] : [], rowCount: 0 } } }
}

function fakeAdmin(status = 200) {
  const calls = []
  return { calls, admin: async (method, path, body) => { calls.push({ method, path, body }); return { status, data: status === 200 ? { id } : { error_code: 'weak_password' } } } }
}

test('upgrades a matching legacy digest once and keeps nothing else', async () => {
  const digest = `md5`
  const row = { id, email: 'ann@example.com', email_confirmed: true, provider: 'clerk', legacy_id: 'user_a', hasher: 'md5', digest: createHash(digest).update(password).digest('hex') }
  let pool = fakePool(row), goTrue = fakeAdmin()
  const legacy = createLegacySignIn({ pool, admin: goTrue.admin })
  assert.equal(await legacy.check('email:ann@example.com', 'wrong', '203.0.113.7'), null)
  assert.equal(goTrue.calls.length, 0)
  assert.equal((await legacy.check('email:ann@example.com', password, '203.0.113.7')).source, 'digest')
  assert.deepEqual(goTrue.calls, [{ method: 'PUT', path: `/admin/users/${id}`, body: { password } }])
  // The digest goes; the row stays, inert, as the record of a whole import.
  assert.match(pool.queries.at(-1).sql, /^UPDATE gregale_auth.legacy_passwords SET hasher = NULL, digest = NULL/)
  assert.deepEqual(pool.queries.find(q => q.sql.includes('lower(u.email)')).args, ['email', 'ann@example.com'])

  // GoTrue's password policy refusing the old password keeps the digest.
  pool = fakePool(row); goTrue = fakeAdmin(422)
  assert.equal(await createLegacySignIn({ pool, admin: goTrue.admin }).check('email:ann@example.com', password, '203.0.113.7'), null)
  assert.equal(pool.queries.some(q => q.sql.includes('SET hasher = NULL')), false)
})

test('asks the old provider only before the cutoff and for its own users', async () => {
  const row = { id, email: 'ann@example.com', email_confirmed: true, provider: 'auth0', legacy_id: 'auth0|1', hasher: null, digest: null }
  const config = { provider: 'auth0', until: new Date('2027-01-31T00:00:00Z'), domain: 'shop.us.auth0.com', clientId: 'c', clientSecret: 's', connection: 'db' }
  const fake = fakeFetch({ status: 200, body: { access_token: 'x', id_token: idToken('auth0|1') } })
  const goTrue = fakeAdmin()
  const before = createLegacySignIn({ pool: fakePool(row), admin: goTrue.admin, config, fetch: fake.fetch, now: () => new Date('2027-01-01T00:00:00Z') })
  assert.equal((await before.check('email:ann@example.com', password, '203.0.113.7')).source, 'provider')
  const after = createLegacySignIn({ pool: fakePool(row), admin: goTrue.admin, config, fetch: fake.fetch, now: () => new Date('2027-02-01T00:00:00Z') })
  assert.equal(await after.check('email:ann@example.com', password, '203.0.113.7'), null)
  const other = createLegacySignIn({ pool: fakePool({ ...row, provider: 'cognito' }), admin: goTrue.admin, config, fetch: fake.fetch, now: () => new Date('2027-01-01T00:00:00Z') })
  assert.equal(await other.check('email:ann@example.com', password, '203.0.113.7'), null)
  assert.equal(fake.calls.length, 1)
})

test('mints a session only for a confirmed email', async () => {
  const calls = []
  const admin = async (method, path, body) => {
    calls.push(path)
    if (path === '/admin/generate_link') return { status: 200, data: { hashed_token: 'h', verification_type: 'magiclink' } }
    return { status: 200, data: { access_token: 'a', refresh_token: 'r' } }
  }
  assert.equal(await legacySession(admin, { email: 'ann@example.com', email_confirmed: false }), null)
  assert.equal(calls.length, 0)
  assert.equal((await legacySession(admin, { email: 'ann@example.com', email_confirmed: true })).access_token, 'a')
})

function memoryAttempts() {
  const counts = new Map()
  const key = k => k.toString('hex')
  return {
    counts,
    async take({ key: k, budget }) { counts.set(key(k), (counts.get(key(k)) ?? 0) + 1); const count = counts.get(key(k)); return { count, wait: count > budget.limit ? budget.seconds : 0 } },
    async release(entries) { for (const { key: k } of entries) counts.set(key(k), Math.max(0, (counts.get(key(k)) ?? 0) - 1)) },
    async clear(entries) { for (const { key: k } of entries) counts.delete(key(k)) },
  }
}

async function listen(server) {
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  return server.address().port
}

// The fake GoTrue accepts "set" once the legacy check has stored it.
async function harness(t, { captcha = false, confirmed = true, busy = false, settled = false, retryFails = false, saturated = false } = {}) {
  const state = { stored: null, tokens: 0 }
  const upstream = http.createServer((req, res) => {
    let body = ''
    req.on('data', chunk => { body += chunk })
    req.on('end', () => {
      const parsed = JSON.parse(body || '{}')
      res.setHeader('Content-Type', 'application/json')
      state.tokens++
      if (state.stored !== null && retryFails) return req.socket.destroy()
      if (state.stored !== null && parsed.password === state.stored && !captcha) return res.end('{"access_token":"t"}')
      res.statusCode = 400
      res.end('{"code":400,"error_code":"invalid_credentials","msg":"Invalid login credentials"}')
    })
  })
  const legacy = { saturated: () => saturated, async check(subject, given) {
    if (subject !== 'email:ann@example.com' || given !== password) return null
    if (busy) return { busy: true }
    if (settled) return { settled: true }
    state.stored = given
    return { source: 'digest', user: { id, email: 'ann@example.com', email_confirmed: confirmed } }
  } }
  const goTrue = async path => ({ status: 200, data: { hashed_token: 'h', access_token: 'minted' } })
  const attempts = memoryAttempts()
  const front = createServer({ upstreamPort: await listen(upstream), attempts, legacy, goTrue: (method, path) => goTrue(path), captcha })
  const port = await listen(front)
  t.after(() => { front.close(); upstream.close() })
  return { base: `http://127.0.0.1:${port}`, state, attempts }
}

const signIn = (base, body) => fetch(`${base}/auth/v1/token?grant_type=password`, {
  method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Real-IP': '203.0.113.7' }, body: JSON.stringify(body),
})

test('a refused password that matches the legacy one signs in, and counts as a success', async t => {
  const { base, state, attempts } = await harness(t)
  let response = await signIn(base, { email: 'ann@example.com', password: 'wrong' })
  assert.equal(response.status, 400)
  assert.equal([...attempts.counts.values()].reduce((a, b) => a + b, 0) > 0, true)
  response = await signIn(base, { email: 'ann@example.com', password })
  assert.equal(response.status, 200)
  assert.equal((await response.json()).access_token, 't')
  assert.equal(state.tokens, 3) // the refusal, then the same request once more
  // The address's budget is cleared as for any success.
  assert.equal([...attempts.counts.values()].filter(count => count > 0).length, 1)
})

test('with a CAPTCHA the session is minted rather than asked for again', async t => {
  const { base, state } = await harness(t, { captcha: true })
  const response = await signIn(base, { email: 'ann@example.com', password, gotrue_meta_security: { captcha_token: 'used' } })
  assert.equal(response.status, 200)
  assert.equal((await response.json()).access_token, 'minted')
  assert.equal(state.tokens, 1)
  assert.ok(budgets.passwordAccount)
})

test('while checks are full a refused password for any account answers the same 429, counted', async t => {
  const { base, attempts } = await harness(t, { saturated: true })
  const response = await signIn(base, { email: 'bob@example.com', password: 'wrong' })
  assert.equal(response.status, 429)
  assert.equal((await response.json()).error_code, 'over_request_rate_limit')
  assert.equal([...attempts.counts.values()].reduce((a, b) => a + b, 0) > 0, true)
})

test('a check refused for load answers a rate limit, not a wrong password', async t => {
  const { base, attempts } = await harness(t, { busy: true })
  const response = await signIn(base, { email: 'ann@example.com', password })
  assert.equal(response.status, 429)
  assert.equal((await response.json()).error_code, 'over_request_rate_limit')
  assert.equal([...attempts.counts.values()].reduce((a, b) => a + b, 0), 0)
})

test('a request naming the password twice is not checked against the legacy one', async t => {
  const { base, state } = await harness(t)
  const response = await signIn(base, { email: 'ann@example.com', password, Password: 'other' })
  assert.equal(response.status, 400)
  assert.equal(state.stored, null)
})

test('a retry that fails after the password was set asks to sign in again and is not a failure', async t => {
  const { base, attempts } = await harness(t, { retryFails: true })
  const response = await signIn(base, { email: 'ann@example.com', password })
  assert.equal(response.status, 400)
  assert.equal((await response.json()).error_code, 'password_upgraded')
  assert.equal([...attempts.counts.values()].reduce((a, b) => a + b, 0), 0)
})

test('with a CAPTCHA, a password another sign-in just set asks to sign in again and is not a failure', async t => {
  const { base, attempts } = await harness(t, { captcha: true, settled: true })
  const response = await signIn(base, { email: 'ann@example.com', password, gotrue_meta_security: { captcha_token: 'used' } })
  assert.equal(response.status, 400)
  assert.equal((await response.json()).error_code, 'password_upgraded')
  assert.equal([...attempts.counts.values()].reduce((a, b) => a + b, 0), 0)
})

test('with a CAPTCHA and no confirmed email the user is told to sign in again, not that the password is wrong', async t => {
  const { base, attempts } = await harness(t, { captcha: true, confirmed: false })
  const response = await signIn(base, { email: 'ann@example.com', password, gotrue_meta_security: { captcha_token: 'used' } })
  assert.equal(response.status, 400)
  assert.equal((await response.json()).error_code, 'password_upgraded')
  // Not a failed attempt: whatever it took is given back.
  assert.equal([...attempts.counts.values()].reduce((a, b) => a + b, 0), 0)
})

test('wrong passwords stop going to the old provider before it locks the account there', async () => {
  const row = { id, email: 'ann@example.com', email_confirmed: true, provider: 'auth0', legacy_id: 'auth0|1', hasher: null, digest: null }
  const config = { provider: 'auth0', until: new Date('2027-01-31T00:00:00Z'), domain: 'shop.us.auth0.com', clientId: 'c', clientSecret: 's', connection: 'db' }
  const calls = []
  const fetch = async (url, init) => {
    const body = JSON.parse(init.body)
    calls.push(body)
    return body.password === password
      ? { status: 200, json: async () => ({ access_token: 'x', id_token: idToken('auth0|1') }) }
      : { status: 403, json: async () => ({ error: 'invalid_grant' }) }
  }
  let at = new Date('2027-01-01T00:00:00Z')
  const legacy = createLegacySignIn({ pool: fakePool(row), admin: fakeAdmin().admin, config, fetch, now: () => at })
  for (let i = 0; i < limits.legacyRemoteFailures; i++) assert.equal(await legacy.check('email:ann@example.com', 'wrong', '203.0.113.7'), null)
  assert.equal(await legacy.check('email:ann@example.com', password, '203.0.113.7'), null)
  assert.equal(calls.length, limits.legacyRemoteFailures)
  at = new Date(at.getTime() + limits.attemptWindowSeconds * 1000)
  assert.equal((await legacy.check('email:ann@example.com', password, '203.0.113.7')).source, 'provider')
  assert.equal(calls.length, limits.legacyRemoteFailures + 1)
})

test('concurrent wrong passwords cannot pass the old provider limit together, and outages are not counted', async () => {
  const row = { id, email: 'ann@example.com', email_confirmed: true, provider: 'auth0', legacy_id: 'auth0|1', hasher: null, digest: null }
  const config = { provider: 'auth0', until: new Date('2027-01-31T00:00:00Z'), domain: 'shop.us.auth0.com', clientId: 'c', clientSecret: 's', connection: 'db' }
  let sent = 0, down = false, release
  const gate = new Promise(resolve => { release = resolve })
  const fetch = async (url, init) => {
    sent++
    if (down) return { status: 503, json: async () => ({}) }
    await gate
    return JSON.parse(init.body).password === password
      ? { status: 200, json: async () => ({ access_token: 'x', id_token: idToken('auth0|1') }) }
      : { status: 403, json: async () => ({ error: 'invalid_grant' }) }
  }
  const legacy = createLegacySignIn({ pool: fakePool(row), admin: fakeAdmin().admin, config, fetch, now: () => new Date('2027-01-01T00:00:00Z') })
  const guesses = Array.from({ length: limits.legacyRemoteConcurrent }, (_, i) => legacy.check('email:ann@example.com', 'wrong', `203.0.113.${i + 1}`))
  await new Promise(resolve => setImmediate(resolve))
  release()
  assert.deepEqual(await Promise.all(guesses), Array(limits.legacyRemoteConcurrent).fill(null))
  assert.equal(sent, limits.legacyRemoteFailures)

  // The provider down answers busy and counts nothing against the user.
  sent = 0
  const other = createLegacySignIn({ pool: fakePool(row), admin: fakeAdmin().admin, config, fetch, now: () => new Date('2027-01-01T00:00:00Z') })
  down = true
  for (let i = 0; i <= limits.legacyRemoteFailures; i++) assert.deepEqual(await other.check('email:ann@example.com', password, '203.0.113.7'), { busy: true })
  down = false
  assert.equal((await other.check('email:ann@example.com', password, '203.0.113.7')).source, 'provider')
})

test('a link emailed but not marked is still reported sent', async () => {
  const pool = { query: async sql => {
    if (sql.startsWith('UPDATE')) throw Object.assign(new Error('failover'), { code: '57P01' })
    return { rows: sql.includes('ORDER BY u.id') ? [{ id, email: 'ann@example.com' }] : [] }
  } }
  const admin = async () => ({ status: 200, data: { hashed_token: 'h', verification_type: 'recovery' } })
  const emails = { api: 'https://shop-auth.gregale.app/auth/v1', app: 'Shop', mailer: { send: async () => {} } }
  const result = await legacyResets({ pool, admin, emails, templates: async () => ({}) }, {})
  assert.deepEqual([result.sent, result.failed], [1, []])
})

test('a full table of remote failures never forgets a count inside its window', async () => {
  const config = { provider: 'auth0', until: new Date('2027-01-31T00:00:00Z'), domain: 'shop.us.auth0.com', clientId: 'c', clientSecret: 's', connection: 'db' }
  const pool = { query: async (sql, args) => {
    if (!sql.startsWith('SELECT')) return { rows: [] }
    if (!sql.includes('lower(u.email)')) return { rows: [{}] }
    const n = args[1].split('@')[0]
    return { rows: [{ id: `00000000-0000-4000-8000-${n.padStart(12, '0')}`, email: args[1], email_confirmed: true, provider: 'auth0', legacy_id: `auth0|${n}`, hasher: null, digest: null }] }
  } }
  let sent = 0
  const fetch = async () => { sent++; return { status: 403, json: async () => ({ error: 'invalid_grant' }) } }
  let at = new Date('2027-01-01T00:00:00Z')
  const legacy = createLegacySignIn({ pool, admin: fakeAdmin().admin, config, fetch, now: () => at })
  // User 0 is blocked; then the table fills with one failure each.
  for (let i = 0; i < limits.legacyRemoteFailures; i++) await legacy.check('email:0@example.com', 'wrong', '203.0.113.7')
  for (let i = 1; i < limits.legacyRemoteTracked; i++) await legacy.check(`email:${i}@example.com`, 'wrong', '203.0.113.7')
  // A new user waits rather than lift user 0's block.
  assert.deepEqual(await legacy.check(`email:${limits.legacyRemoteTracked}@example.com`, 'wrong', '203.0.113.7'), { busy: true })
  const before = sent
  assert.equal(await legacy.check('email:0@example.com', 'wrong', '203.0.113.7'), null)
  assert.equal(sent, before)
  // Once the window has passed the expired counts make room.
  at = new Date(at.getTime() + limits.attemptWindowSeconds * 1000)
  assert.equal(await legacy.check(`email:${limits.legacyRemoteTracked}@example.com`, 'wrong', '203.0.113.7'), null)
  assert.equal(sent, before + 1)
})

test('a reset email carries the one-time code for templates that show it', async () => {
  const pool = { query: async sql => ({ rows: sql.includes('ORDER BY u.id') ? [{ id, email: 'ann@example.com' }] : [] }) }
  const admin = async () => ({ status: 200, data: { hashed_token: 'h', email_otp: '654321', verification_type: 'recovery' } })
  const sent = []
  const emails = { api: 'https://shop-auth.gregale.app/auth/v1', app: 'Shop', mailer: { send: async message => { sent.push(message) } } }
  const templates = async () => ({ recovery: { subject: 'Reset', body: 'Your code is {{code}}. {{link}}' } })
  assert.equal((await legacyResets({ pool, admin, emails, templates }, {})).sent, 1)
  assert.match(sent[0].text, /Your code is 654321/)
})

test('emails reset links to imported users still without a password, a batch at a time', async () => {
  const users = Array.from({ length: limits.legacyResetBatch + 2 }, (_, i) => ({ id: `00000000-0000-4000-8000-${String(i).padStart(12, '0')}`, email: `u${i}@example.com` }))
  const queries = []
  const pool = { query: async (sql, args) => {
    queries.push({ sql, args })
    if (sql.includes("count(*)") && sql.includes("coalesce(u.email, '') = ''")) return { rows: [{ users: 3 }] }
    if (sql.includes('count(*)')) return { rows: [{ users: users.length }] }
    const after = args[1]
    return { rows: users.filter(u => after === null || u.id > after).slice(0, args[2]) }
  } }
  const links = []
  const admin = async (method, path, body) => {
    links.push(body)
    if (body.email === 'u1@example.com') return { status: 422, data: { error_code: 'user_not_found' } }
    return { status: 200, data: { hashed_token: `hash-${body.email}`, verification_type: 'recovery' } }
  }
  const sent = []
  const emails = { api: 'https://shop-auth.gregale.app/auth/v1', app: 'Shop', mailer: { send: async (message, key) => { sent.push({ message, key }) } } }
  const context = { pool, admin, emails, templates: async () => ({}) }

  assert.deepEqual(await legacyResets(context, { dry_run: true, provider: 'cognito' }), { users: users.length, sent: 0, failed: [], next: null, no_email: 3 })
  assert.deepEqual(queries[0].args, ['cognito'])
  assert.equal(sent.length, 0)

  const first = await legacyResets(context, {})
  assert.equal(first.sent, limits.legacyResetBatch - 1)
  assert.deepEqual(first.failed, [{ id: users[1].id, code: 'user_not_found' }])
  assert.equal(first.next, users[limits.legacyResetBatch - 1].id)
  // Users with only a phone number are counted once, on the first batch.
  assert.equal(first.no_email, 3)
  assert.equal(links[0].type, 'recovery')
  const ann = sent.find(s => s.message.to === 'u0@example.com')
  // The key follows the token, so a link minted again is not deduplicated
  // away while the first one is dead.
  assert.equal(ann.key, `legacy-reset-${users[0].id}-${createHash('sha256').update('hash-u0@example.com').digest('hex').slice(0, 16)}`)
  assert.match(ann.message.text, /hash-u0%40example\.com|hash-u0@example\.com/)
  assert.equal(ann.message.subject, 'Reset your password')
  // Each user sent a link is marked, so a run started again skips them; a
  // failed one is not.
  const marked = queries.filter(q => q.sql.startsWith('UPDATE gregale_auth.legacy_passwords SET reset_sent_at')).map(q => q.args[0])
  assert.equal(marked.length, first.sent)
  assert.equal(marked.includes(users[1].id), false)
  assert.match(queries.find(q => q.sql.includes('ORDER BY u.id')).sql, /l\.reset_sent_at IS NULL/)

  const second = await legacyResets(context, { after: first.next })
  assert.deepEqual([second.sent, second.next, second.no_email], [2, null, undefined])

  await assert.rejects(legacyResets({ ...context, emails: { ...emails, mailer: null } }, {}), { code: 'email_not_configured' })
  await assert.rejects(legacyResets(context, { after: "x' OR 1=1" }), { code: 'invalid_cursor' })
  await assert.rejects(legacyResets(context, { provider: 'Bad Name' }), { code: 'invalid_provider' })
  // The provider going down stops every worker before the batch answers.
  let attempts = 0
  const down = { ...context, emails: { ...emails, mailer: { send: async () => { attempts++; throw Object.assign(new Error('x'), { code: 'email_provider_unavailable' }) } } } }
  await assert.rejects(legacyResets(down, {}), { code: 'email_provider_unavailable' })
  assert.ok(attempts <= 4, `${attempts} sends after the provider went down`)
})

test('digest checks take turns: one per address, the rest wait briefly', async () => {
  const digest = 'pbkdf2_sha256$1000$salt$' + pbkdf2Sync(password, 'salt', 1000, 32, 'sha256').toString('base64')
  const row = { id, email: 'ann@example.com', email_confirmed: true, provider: 'clerk', legacy_id: 'user_a', hasher: 'pbkdf2_sha256', digest }
  const legacy = createLegacySignIn({ pool: fakePool(row), admin: fakeAdmin().admin })
  const outcome = c => c?.source ?? (c?.busy ? 'busy' : null)
  // Past the limit from other addresses: queued, not refused.
  const spread = await Promise.all(Array.from({ length: limits.legacyChecksConcurrent + 1 }, (_, i) => legacy.check('email:ann@example.com', password, `203.0.113.${i + 1}`)))
  assert.deepEqual(spread.map(outcome), Array(limits.legacyChecksConcurrent + 1).fill('digest'))
  // One address runs one check at a time: a second waits its turn, a
  // third is refused.
  const same = await Promise.all([1, 2, 3].map(() => legacy.check('email:ann@example.com', password, '198.51.100.7')))
  assert.deepEqual(same.map(outcome), ['digest', 'digest', 'busy'])
  // Once they finish, a check goes ahead again.
  assert.equal((await legacy.check('email:ann@example.com', password, '203.0.113.7')).source, 'digest')
})

test('a password set while the check ran is not replaced, and apps with nothing imported skip the lookup', async () => {
  const row = { id, email: 'ann@example.com', email_confirmed: true, provider: 'clerk', legacy_id: 'user_a', hasher: 'md5', digest: createHash('md5').update(password).digest('hex') }
  // The user set a password (a reset link) while the check ran: the row's
  // placeholder no longer matches. It is settled: GoTrue is asked again.
  const queries = []
  const pool = { query: async sql => { queries.push(sql); return { rows: sql.includes('l.placeholder = coalesce') && !sql.includes('lower(u.email)') ? [] : [row] } } }
  const goTrue = fakeAdmin()
  assert.deepEqual(await createLegacySignIn({ pool, admin: goTrue.admin }).check('email:ann@example.com', password, '203.0.113.7'), { settled: true })
  assert.equal(goTrue.calls.length, 0)

  // Nothing imported: one probe, then no lookups until it is a minute old.
  let clock = Date.parse('2027-01-01T00:00:00Z')
  const empty = { queries: [], query: async sql => { empty.queries.push(sql); return { rows: [] } } }
  const legacy = createLegacySignIn({ pool: empty, admin: goTrue.admin, now: () => new Date(clock) })
  for (let i = 0; i < 3; i++) assert.equal(await legacy.check('email:ann@example.com', password, '203.0.113.7'), null)
  assert.equal(empty.queries.length, 1)
  clock += 60000
  await legacy.check('email:ann@example.com', password, '203.0.113.7')
  assert.equal(empty.queries.length, 2)
})
