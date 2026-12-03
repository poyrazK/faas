import test from 'node:test'
import assert from 'node:assert/strict'
import http from 'node:http'
import { once } from 'node:events'
import { createServer } from '../server.mjs'
import { adminRoute, requiredScope } from '../admin.mjs'
import { createTestSession, withoutTestRecipients, matchesTestCode, testEmail, testOTPEnv, testPhone, testPhoneNumbers, testUsersConfig, testVerifyBody } from '../testusers.mjs'

const on = { code: '424242', testApp: false, scope: 'staging' }

test('test addresses are .test emails and +1 555 555 0100 to 0199', () => {
  for (const value of ['ann@shop.test', 'Ann@QA.Shop.TEST', ' bob@x.test ']) assert.equal(testEmail(value), true, value)
  for (const value of ['ann@shop.testing', 'ann@test', 'ann@shop.test.com', 'shop.test', null, 42]) assert.equal(testEmail(value), false, String(value))
  for (const value of ['+15555550100', '+1 555 555 0199', '15555550142', '+1 (555) 555-0123']) assert.equal(testPhone(value), true, value)
  for (const value of ['+15555550200', '+12025550142', '+1555555010', '5555550100', undefined]) assert.equal(testPhone(value), false, String(value))
  assert.equal(testPhoneNumbers.length, 100)
})

test('test users are on only with a code and outside production', () => {
  const logs = []
  const log = line => logs.push(JSON.parse(line))
  assert.equal(testUsersConfig({}, log), null)
  assert.equal(testUsersConfig({ AUTH_TEST_USERS: '0', AUTH_TEST_CODE: '424242' }, log), null)
  assert.deepEqual(testUsersConfig({ AUTH_TEST_USERS: '1', AUTH_TEST_CODE: '424242', AUTH_TEST_SCOPE: 'staging' }, log), { code: '424242', testApp: false, scope: 'staging' })
  assert.deepEqual(testUsersConfig({ AUTH_TEST_USERS: '1', AUTH_TEST_CODE: '1234567890', AUTH_TEST_APP: '1' }, log), { code: '1234567890', testApp: true, scope: '' })
  // A code set by hand, or turned on in default or production, stays inert.
  for (const scope of [undefined, 'default', 'production']) assert.equal(testUsersConfig({ AUTH_TEST_USERS: '1', AUTH_TEST_CODE: '424242', AUTH_TEST_SCOPE: scope }, log), null, String(scope))
  // A hand-set flag in production without a code stays inert; the app starts.
  assert.equal(testUsersConfig({ AUTH_TEST_USERS: '1' }, log), null)
  const refused = logs.filter(line => line.event === 'test_users_refused')
  assert.equal(refused.length, 4)
  assert.deepEqual(refused[0], { level: 'warning', event: 'test_users_refused', reason: 'production_scope' })
  // An app with test users on says so at every start.
  assert.deepEqual(logs.filter(line => line.event === 'test_users_enabled'), [{ level: 'warning', event: 'test_users_enabled', scope: 'staging', test_app: false }, { level: 'warning', event: 'test_users_enabled', scope: '', test_app: true }])
  for (const bad of [{ AUTH_TEST_USERS: 'yes' }, { AUTH_TEST_USERS: '1', AUTH_TEST_CODE: '12345', AUTH_TEST_SCOPE: 'staging' }, { AUTH_TEST_USERS: '1', AUTH_TEST_CODE: '12345678901', AUTH_TEST_SCOPE: 'staging' }, { AUTH_TEST_USERS: '1', AUTH_TEST_CODE: 'abcdef', AUTH_TEST_SCOPE: 'staging' }, { AUTH_TEST_USERS: '1', AUTH_TEST_CODE: '424242', AUTH_TEST_APP: 'true', AUTH_TEST_SCOPE: 'staging' }]) {
    assert.throws(() => testUsersConfig(bad, log), undefined, JSON.stringify(bad))
  }
})

test('GoTrue answers only the test numbers with the test code', () => {
  assert.deepEqual(testOTPEnv(null), {})
  const pairs = testOTPEnv(on).GOTRUE_SMS_TEST_OTP.split(',')
  assert.equal(pairs.length, 100)
  assert.equal(pairs[0], '15555550100:424242')
  assert.equal(pairs[99], '15555550199:424242')
})

function fakeGoTrue(answers) {
  const calls = []
  const admin = async (method, path, body) => {
    calls.push({ method, path, body })
    const answer = answers[`${method} ${path}`]
    return typeof answer === 'function' ? answer(body) : answer ?? { status: 404, data: null }
  }
  return { admin, calls }
}

test('a test email address exchanges the test code for a generated link', async () => {
  const { admin, calls } = fakeGoTrue({ 'POST /admin/generate_link': { status: 200, data: { hashed_token: 'h1', verification_type: 'magiclink' } } })
  const body = Buffer.from(JSON.stringify({ type: 'email', email: 'Ann@Shop.test', token: '424242' }))
  assert.deepEqual(JSON.parse(await testVerifyBody({ testUsers: on, admin }, body)), { type: 'magiclink', token_hash: 'h1' })
  assert.deepEqual(calls, [{ method: 'POST', path: '/admin/generate_link', body: { type: 'magiclink', email: 'ann@shop.test' } }])
  const recovery = Buffer.from(JSON.stringify({ type: 'recovery', email: 'ann@shop.test', token: '424242' }))
  await testVerifyBody({ testUsers: on, admin }, recovery)
  assert.equal(calls[1].body.type, 'recovery')
  // Anything else goes to GoTrue unchanged.
  for (const other of [{ type: 'email', email: 'ann@shop.test', token: '111111' }, { type: 'email', email: 'ann@shop.com', token: '424242' }, { type: 'sms', phone: '+15555550100', token: '424242' }, { type: 'email_change', email: 'ann@shop.test', token: '424242' }]) {
    assert.equal(await testVerifyBody({ testUsers: on, admin }, Buffer.from(JSON.stringify(other))), null, JSON.stringify(other))
  }
  assert.equal(await testVerifyBody({ testUsers: on, admin }, Buffer.from('not json')), null)
  assert.equal(await testVerifyBody({ testUsers: null, admin }, body), null)
  // Field names match without regard to case, as GoTrue reads them.
  const shouted = Buffer.from(JSON.stringify({ Type: 'email', Email: 'ann@shop.test', Token: '424242' }))
  assert.notEqual(await testVerifyBody({ testUsers: on, admin }, shouted), null)
  calls.pop()
  assert.equal(calls.length, 2)
  // Only an existing user: the admin API would make one past the sign-up policy.
  assert.equal(await testVerifyBody({ testUsers: on, admin, exists: async email => email !== 'ann@shop.test' }, body), null)
  assert.equal(calls.length, 2)
})

test('a test session makes and signs in a test user without a message', async () => {
  const session = { access_token: 'a', refresh_token: 'r', user: { id: 'u1' } }
  const { admin, calls } = fakeGoTrue({
    'POST /admin/users': { status: 422, data: { error_code: 'email_exists' } },
    'POST /admin/generate_link': { status: 200, data: { hashed_token: 'h2', verification_type: 'magiclink' } },
    'POST /verify': body => body.token_hash === 'h2' || body.token === '424242' ? { status: 200, data: session } : { status: 403, data: { error_code: 'otp_expired' } },
    'PUT /admin/users/u9': body => body.password?.length >= 32 ? { status: 200, data: {} } : { status: 422, data: {} },
    'POST /token?grant_type=password': { status: 200, data: session },
  })
  const phoneUserId = async phone => phone === '15555550142' ? 'u9' : null
  assert.deepEqual(await createTestSession({ testUsers: on, admin, phoneUserId }, { email: 'ann@shop.test' }), session)
  assert.deepEqual(calls.map(c => c.path), ['/admin/users', '/admin/generate_link', '/verify'])
  calls.length = 0
  // A phone signs in with a fresh password, never through /otp, so a suite
  // may start many sessions for one number within GoTrue's SMS interval.
  for (let i = 0; i < 2; i++) assert.deepEqual(await createTestSession({ testUsers: on, admin, phoneUserId }, { phone: '+1 555 555 0142' }), session)
  assert.equal(calls.some(c => c.path === '/otp'), false)
  const [, set, token] = calls
  assert.deepEqual([set.path, token.path, token.body.phone], ['/admin/users/u9', '/token?grant_type=password', '15555550142'])
  assert.equal(token.body.password, set.body.password)
  assert.equal(set.body.password.length, 72,'meets the longest minimum an owner may set')
  assert.notEqual(calls[4].body.password, set.body.password, 'each session gets a new password')
  for (const [body, code] of [[{ email: 'ann@shop.com' }, 'not_a_test_address'], [{ phone: '+12025550142' }, 'not_a_test_address'], [{}, 'email_or_phone_required'], [{ email: 'a@b.test', phone: '+15555550100' }, 'email_or_phone_required']]) {
    await assert.rejects(createTestSession({ testUsers: on, admin }, body), { code }, JSON.stringify(body))
  }
  await assert.rejects(createTestSession({ testUsers: null, admin }, { email: 'ann@shop.test' }), { status: 404, code: 'test_users_off' })
  const noPhone = fakeGoTrue({ 'POST /admin/users': { status: 200, data: { id: 'u1' } }, 'PUT /admin/users/u1': { status: 200, data: {} }, 'POST /token?grant_type=password': { status: 422, data: { error_code: 'phone_provider_disabled' } } })
  await assert.rejects(createTestSession({ testUsers: on, admin: noPhone.admin }, { phone: '+15555550100' }), { status: 409, code: 'phone_sign_in_off' })
})

test('the admin API mints test sessions with users:write and records them', async () => {
  assert.equal(requiredScope('POST', ['test-sessions']), 'users:write')
  const { admin } = fakeGoTrue({
    'POST /admin/users': { status: 200, data: {} },
    'POST /admin/generate_link': { status: 200, data: { hashed_token: 'h3' } },
    'POST /verify': { status: 200, data: { access_token: 'a', user: { id: 'u2' } } },
  })
  const events = []
  const securityLog = { record: (kind, entry) => events.push([kind, entry]) }
  const [status, payload] = await adminRoute({ pool: null, admin, testUsers: on, securityLog, keyId: 'ABCD1234' }, 'POST', new URL('http://admin.invalid/admin/v1/test-sessions'), { email: 'ann@shop.test' })
  assert.equal(status, 200)
  assert.equal(payload.access_token, 'a')
  assert.deepEqual(events, [['test_user_signed_in', { userId: 'u2', detail: { method: 'test_session', admin_key: 'ABCD1234' } }]])
})

async function listen(server) {
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  return server.address().port
}

test('the front swaps a test code on /verify, records the sign-in and spends no message budget', async t => {
  const seen = []
  const upstream = http.createServer((req, res) => {
    let body = ''
    req.on('data', chunk => { body += chunk })
    req.on('end', () => {
      seen.push({ url: req.url, body })
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify({ access_token: 'x.eyJzdWIiOiJ1MyIsInNlc3Npb25faWQiOiJzMyJ9.y', refresh_token: 'r', user: { id: 'u3' } }))
    })
  })
  const upstreamPort = await listen(upstream)
  const { admin } = fakeGoTrue({ 'POST /admin/generate_link': { status: 200, data: { hashed_token: 'h4', verification_type: 'magiclink' } } })
  const events = []
  const taken = []
  const sends = { recipients: async () => ['email:ann@shop.test', 'email:bob@shop.com'], take: async recipients => { taken.push(recipients); return { taken: [] } }, release: async () => {} }
  const front = createServer({ upstreamPort, testUsers: on, goTrue: admin, sends, securityLog: { record: (kind, entry) => events.push([kind, entry]) } })
  const port = await listen(front)
  t.after(() => { front.close(); upstream.close() })
  const post = (path, body) => fetch(`http://127.0.0.1:${port}${path}`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
  assert.equal((await post('/auth/v1/verify', { type: 'email', email: 'ann@shop.test', token: '424242' })).status, 200)
  assert.deepEqual(JSON.parse(seen[0].body), { type: 'magiclink', token_hash: 'h4' })
  assert.equal(events[0][0], 'test_user_signed_in')
  assert.equal(events[0][1].detail.method, 'email_code')
  // Another code, or another address, goes to GoTrue as sent and is no test sign-in.
  await post('/auth/v1/verify', { type: 'email', email: 'ann@shop.com', token: '424242' })
  assert.deepEqual(JSON.parse(seen[1].body), { type: 'email', email: 'ann@shop.com', token: '424242' })
  // GoTrue itself answers a test number's code; the sign-in is still recorded.
  await post('/auth/v1/verify', { type: 'sms', phone: '+15555550100', token: '424242' })
  assert.deepEqual(JSON.parse(seen[2].body), { type: 'sms', phone: '+15555550100', token: '424242' })
  assert.deepEqual(events.map(([kind, entry]) => [kind, entry.detail.method]), [['test_user_signed_in', 'email_code'], ['test_user_signed_in', 'phone_code']])
  // GoTrue reads field names without regard to case; so does the record.
  await post('/auth/v1/verify', { type: 'sms', Phone: '+15555550100', token: '424242' })
  assert.equal(events.length, 3)
  await post('/auth/v1/otp', { email: 'ann@shop.test' })
  assert.deepEqual(taken, [['email:bob@shop.com']])
})

test('the test code compares in constant time and needs the whole code', () => {
  assert.equal(matchesTestCode(on, '424242'), true)
  for (const token of ['42424', '4242420', '', null, 424242]) assert.equal(matchesTestCode(on, token), false, String(token))
  assert.equal(matchesTestCode(null, '424242'), false)
})

test('wrong codes for test addresses spend a per-network budget', async t => {
  const upstream = http.createServer((req, res) => { req.resume(); req.on('end', () => { res.writeHead(403, { 'Content-Type': 'application/json' }); res.end('{"error_code":"otp_expired"}') }) })
  const upstreamPort = await listen(upstream)
  // Counted before forwarding (so parallel guesses each count) and given
  // back unless GoTrue refused a wrong code: counted is what stays spent.
  let counted = 0, wait = 0
  const attempts = { reserve: async entries => { counted += entries.length; return wait }, release: async entries => { counted -= entries.length } }
  const front = createServer({ upstreamPort, testUsers: on, goTrue: fakeGoTrue({}).admin, attempts })
  const port = await listen(front)
  t.after(() => { front.close(); upstream.close() })
  const post = body => fetch(`http://127.0.0.1:${port}/auth/v1/verify`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
  assert.equal((await post({ type: 'email', email: 'ann@shop.test', token: '111111' })).status, 403)
  assert.equal(counted, 1)
  // Codes for real addresses are GoTrue's to count.
  await post({ type: 'email', email: 'ann@shop.com', token: '111111' })
  assert.equal(counted, 1)
  // GoTrue reads field names without regard to case, and so does the budget.
  await post({ type: 'sms', Phone: '15555550100', token: '111111' })
  assert.equal(counted, 2)
  // The right code is never a guess, even when GoTrue refuses it.
  await post({ type: 'sms', phone: '15555550100', token: '424242' })
  assert.equal(counted, 2)
  wait = 60
  const held = await post({ type: 'email', email: 'ann@shop.test', token: '424242' })
  assert.equal(held.status, 429)
  assert.equal((await held.json()).code, 'too_many_attempts')
  assert.equal(counted, 2, 'a held guess is given back')
})

test('no path mails a test address while test users are on', async () => {
  const sent = []
  const mailer = { send: async m => { sent.push(m.to) }, other: 1 }
  assert.equal(withoutTestRecipients(mailer, null), mailer)
  assert.equal(withoutTestRecipients(null, on), null)
  const wrapped = withoutTestRecipients(mailer, on)
  await wrapped.send({ to: 'ci@shop.test' }, 'k1')
  await wrapped.send({ to: 'ann@shop.com' }, 'k2')
  assert.deepEqual(sent, ['ann@shop.com'])
  assert.equal(wrapped.other, 1)
})

test('a test number never becomes a phone second step or an existing user\'s number', async t => {
  let forwarded = 0
  const upstream = http.createServer((req, res) => { req.resume(); req.on('end', () => { forwarded++; res.writeHead(200, { 'Content-Type': 'application/json' }); res.end('{}') }) })
  const upstreamPort = await listen(upstream)
  const sends = { recipients: async () => [], take: async () => ({ taken: [] }), release: async () => {} }
  const front = createServer({ upstreamPort, testUsers: on, goTrue: fakeGoTrue({}).admin, sends, smsCountries: ['1'] })
  const port = await listen(front)
  t.after(() => { front.close(); upstream.close() })
  const call = (method, path, body) => fetch(`http://127.0.0.1:${port}/auth/v1${path}`, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
  for (const [method, path, body] of [['POST', '/factors', { factor_type: 'phone', phone: '+1 555 555 0100' }], ['POST', '/factors', { factor_type: 'phone', phone: '+15555550100', PHONE: '+15555550100' }], ['PUT', '/user', { Phone: '15555550142' }]]) {
    const refused = await call(method, path, body)
    assert.equal(refused.status, 422, path)
    assert.equal((await refused.json()).code, 'test_number_refused')
  }
  assert.equal(forwarded, 0)
  assert.equal((await call('POST', '/factors', { factor_type: 'phone', phone: '+12025550142' })).status, 200)
  assert.equal(forwarded, 1)
  // Any other number still meets the SMS country allowlist.
  const abroad = await call('POST', '/factors', { factor_type: 'phone', phone: '+447700900123' })
  assert.equal(abroad.status, 422)
  assert.equal((await abroad.json()).code, 'sms_country_not_allowed')
  assert.equal(forwarded, 1)
})

test('a test number reaches no real user\'s texts, but its own user may repeat it', async t => {
  let forwarded = 0
  const upstream = http.createServer((req, res) => { req.resume(); req.on('end', () => { forwarded++; res.writeHead(200, { 'Content-Type': 'application/json' }); res.end('{}') }) })
  const upstreamPort = await listen(upstream)
  const user = '0b8f7c4e-2a1d-4c3b-9e8f-7a6b5c4d3e2f', factor = '1c9e8d5f-3b2e-4d4c-8f9e-8b7c6d5e4f3a', other = '2d0f9e6a-4c3f-4e5d-9a0f-9c8d7e6f5a4b'
  const sends = { recipients: async () => [], take: async () => ({ taken: [] }), release: async () => {} }
  const testLookups = { exists: async () => true, phoneOf: async id => id === user ? '15555550100' : null, factorPhone: async (id, f) => id === user && f === factor ? '15555550150' : '12025550142' }
  const front = createServer({ upstreamPort, testUsers: on, goTrue: fakeGoTrue({}).admin, sends, testLookups })
  const port = await listen(front)
  t.after(() => { front.close(); upstream.close() })
  const token = 'x.' + Buffer.from(JSON.stringify({ sub: user, session_id: 's' })).toString('base64url') + '.y'
  const call = (method, path, body) => fetch(`http://127.0.0.1:${port}/auth/v1${path}`, { method, headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` }, body: JSON.stringify(body) })
  // The caller's own test number may be repeated in a profile update.
  assert.equal((await call('PUT', '/user', { phone: '+1 555 555 0100', data: { name: 'x' } })).status, 200)
  assert.equal((await call('PUT', '/user', { phone: '+15555550101' })).status, 422)
  // A phone factor enrolled on a test number before test users were on is not
  // challenged: the shared code would answer it.
  const challenge = await call('POST', `/factors/${factor}/challenge`, {})
  assert.equal(challenge.status, 422)
  assert.equal((await challenge.json()).code, 'test_number_refused')
  assert.equal((await call('POST', `/factors/${other}/challenge`, {})).status, 200)
  assert.equal(forwarded, 2)
})

test('a test session started at the same moment for the same address is tried again', async () => {
  let verifies = 0
  const { admin } = fakeGoTrue({
    'POST /admin/users': { status: 422, data: { error_code: 'email_exists' } },
    'POST /admin/generate_link': { status: 200, data: { hashed_token: 'h' } },
    // The first link was replaced by another session's.
    'POST /verify': () => ++verifies === 1 ? { status: 403, data: { error_code: 'otp_expired' } } : { status: 200, data: { access_token: 'a', user: { id: 'u' } } },
  })
  assert.equal((await createTestSession({ testUsers: on, admin }, { email: 'ci@shop.test' })).access_token, 'a')
  assert.equal(verifies, 2)
})

test('a phone test session on an app without phone sign-in makes no user', async () => {
  const { admin, calls } = fakeGoTrue({})
  await assert.rejects(createTestSession({ testUsers: { ...on, phoneSignIn: false }, admin }, { phone: '+15555550100' }), { status: 409, code: 'phone_sign_in_off' })
  assert.deepEqual(calls, [])
})

test('a rate limit on a test session stays a 429', async () => {
  const { admin } = fakeGoTrue({
    'POST /admin/users': { status: 422, data: { error_code: 'email_exists' } },
    'POST /admin/generate_link': { status: 429, data: { error_code: 'over_request_rate_limit' } },
  })
  await assert.rejects(createTestSession({ testUsers: on, admin }, { email: 'ci@shop.test' }), { status: 429, code: 'over_request_rate_limit' })
})
