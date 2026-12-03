// Test users (ADR-20261129091127): addresses that can never belong to a
// person sign in with the app's fixed test code, and an admin key can mint a
// session for one without any message. They exist only outside production:
// in an environment scope other than default or production, or in an app
// its owner marked as a test app. The platform does not tell an app its
// scope, so the CLI records the scope it turned test users on in
// (AUTH_TEST_SCOPE) and the app refuses them at start otherwise: a test code
// set by hand without that stays inert. AUTH_TEST_SCOPE is itself an app
// secret, so an owner who sets it by hand, or copies a staging scope's
// secrets into production, does turn them on; the app logs
// test_users_enabled at every start so that shows.
import { randomBytes, timingSafeEqual } from 'node:crypto'
import { HTTPError } from './authz.mjs'
import { limits } from './config.mjs'

// config.mjs imports this module, so its limits are read when called.
const validCode = code => new RegExp(`^[0-9]{${limits.testCodeMinDigits},${limits.testCodeMaxDigits}}$`).test(code)
const productionScopes = new Set(['', 'default', 'production'])

// A test email address is under the reserved .test top-level domain (RFC
// 6761), which can never receive mail.
export function testEmail(value) {
  return typeof value === 'string' && /^[^@\s]+@([a-z0-9-]+\.)*[a-z0-9-]+\.test$/i.test(value.trim())
}

// testPhoneNumbers are +1 555 555 0100 to 0199: the 555 area code is not
// assigned and 555-01xx lines are reserved for fiction, so no person has
// one. GoTrue stores numbers as digits only.
export const testPhoneNumbers = Object.freeze(Array.from({ length: 100 }, (_, i) => `155555501${String(i).padStart(2, '0')}`))
const testPhones = new Set(testPhoneNumbers)

export function testPhone(value) {
  return typeof value === 'string' && testPhones.has(value.replace(/[\s()+-]/g, ''))
}

// testUsersConfig reads the test-user settings. It returns null when they
// are off, and when they are on in what may be production, which it logs.
export function testUsersConfig(env, log = console.error) {
  if (env.AUTH_TEST_USERS === undefined || env.AUTH_TEST_USERS === '0') return null
  if (env.AUTH_TEST_USERS !== '1') throw new Error('Invalid AUTH_TEST_USERS')
  const scope = env.AUTH_TEST_SCOPE ?? ''
  const testApp = env.AUTH_TEST_APP === '1'
  // Refused in production before anything else is checked, so a hand-set
  // flag there stays inert rather than stopping the app.
  if (!testApp && productionScopes.has(scope)) {
    log(JSON.stringify({ level: 'warning', event: 'test_users_refused', reason: 'production_scope' }))
    return null
  }
  if (env.AUTH_TEST_APP !== undefined && env.AUTH_TEST_APP !== '1' && env.AUTH_TEST_APP !== '0') throw new Error('Invalid AUTH_TEST_APP')
  if (!validCode(env.AUTH_TEST_CODE ?? '')) throw new Error('AUTH_TEST_CODE must be 6 to 10 digits when AUTH_TEST_USERS is on')
  log(JSON.stringify({ level: 'warning', event: 'test_users_enabled', scope, test_app: testApp }))
  return { code: env.AUTH_TEST_CODE, testApp, scope }
}

// withoutTestRecipients wraps a mailer so mail to test addresses is dropped
// while test users are on; otherwise it returns the mailer unchanged.
export function withoutTestRecipients(mailer, testUsers) {
  if (!mailer || !testUsers) return mailer
  return { ...mailer, async send(m, idempotencyKey) { if (testEmail(m?.to)) return undefined; return mailer.send(m, idempotencyKey) } }
}

// matchesTestCode compares a submitted code with the test code in constant
// time.
export function matchesTestCode(testUsers, token) {
  if (!testUsers || typeof token !== 'string') return false
  const given = Buffer.from(token), code = Buffer.from(testUsers.code)
  return given.length === code.length && timingSafeEqual(given, code)
}

// testAddressRequest reports a /verify request for a test address.
export function testAddressRequest(request) {
  if (!request || typeof request !== 'object' || Array.isArray(request)) return false
  // GoTrue matches JSON field names without regard to case (sends.mjs), so
  // {"Phone": ...} names a phone as much as {"phone": ...} does.
  return Object.entries(request).some(([key, value]) => (key.toLowerCase() === 'email' && testEmail(value)) || (key.toLowerCase() === 'phone' && testPhone(value)))
}

// bodyField reads a field as GoTrue does, matching its name without regard
// to case; a name given more than once reads as absent.
export function bodyField(request, name) {
  if (!request || typeof request !== 'object' || Array.isArray(request)) return undefined
  const values = Object.entries(request).filter(([key]) => key.toLowerCase() === name).map(([, value]) => value)
  return values.length === 1 ? values[0] : undefined
}

// testOTPEnv makes GoTrue answer the test phone numbers with the test code
// instead of texting them, after any fixed codes the owner set (owned).
export function testOTPEnv(testUsers, owned = '') {
  if (!testUsers) return {}
  const kept = (owned ?? '').split(',').map(entry => entry.trim()).filter(entry => entry && !testPhones.has(entry.split(':')[0].replace(/[\s()+-]/g, '')))
  return { GOTRUE_SMS_TEST_OTP: [...kept, ...testPhoneNumbers.map(number => `${number}:${testUsers.code}`)].join(',') }
}

// emailVerifyTypes are the /verify types a test code may stand in for, with
// the link GoTrue's admin API generates for each.
const emailVerifyTypes = { email: 'magiclink', magiclink: 'magiclink', signup: 'magiclink', recovery: 'recovery' }

// testVerifyBody returns the /verify body to send GoTrue for a test email
// address that typed the test code: the code GoTrue sent (to nobody) is
// exchanged for a link GoTrue's admin API generates. It returns null for
// any other request, which goes to GoTrue unchanged. Test phone numbers
// need no exchange: GoTrue itself answers them with the test code.
export async function testVerifyBody({ testUsers, admin, exists = null }, body) {
  if (!testUsers) return null
  let request
  try { request = JSON.parse(body.toString('utf8')) } catch { return null }
  // Field names match without regard to case, as GoTrue reads them.
  const linkType = emailVerifyTypes[bodyField(request, 'type')]
  const given = bodyField(request, 'email')
  if (!linkType || !testEmail(given) || !matchesTestCode(testUsers, bodyField(request, 'token'))) return null
  const email = given.trim().toLowerCase()
  // GoTrue's admin API would make a missing user, past disable_signup and
  // the sign-up restrictions; the test code signs in existing users only
  // (a sign-up page's /otp or /signup makes them, under the app's policy).
  if (exists && !(await exists(email))) return null
  const link = await admin('POST', '/admin/generate_link', { type: linkType, email })
  if (link.status !== 200) {
    // GoTrue then refuses the test code itself; say why here.
    console.error(JSON.stringify({ level: 'warning', event: 'test_code_link_failed', status: link.status, code: typeof link.data?.error_code === 'string' ? link.data.error_code : null }))
    return null
  }
  const tokenHash = link.data?.hashed_token ?? link.data?.properties?.hashed_token
  if (typeof tokenHash !== 'string') return null
  const type = link.data?.verification_type ?? link.data?.properties?.verification_type ?? linkType
  return Buffer.from(JSON.stringify({ type, token_hash: tokenHash }))
}

// createTestSession signs a test address in without any message and returns
// GoTrue's session: an email address through a generated link, a phone
// number through a fresh random password (GoTrue's /otp limits each number to
// one code a minute, which a test suite would hit). The user is made,
// confirmed, if new; phoneUserId finds an existing phone user's id.
export async function createTestSession({ testUsers, admin, phoneUserId }, body) {
  if (!testUsers) throw new HTTPError(404, 'test_users_off')
  const email = typeof body?.email === 'string' ? body.email.trim().toLowerCase() : null
  const phone = typeof body?.phone === 'string' ? body.phone.replace(/[\s()+-]/g, '') : null
  if ((email === null) === (phone === null)) throw new HTTPError(400, 'email_or_phone_required')
  if (email !== null && !testEmail(email)) throw new HTTPError(400, 'not_a_test_address')
  if (phone !== null && !testPhone(phone)) throw new HTTPError(400, 'not_a_test_address')
  if (phone !== null && testUsers.phoneSignIn === false) throw new HTTPError(409, 'phone_sign_in_off')
  const created = await admin('POST', '/admin/users', email !== null ? { email, email_confirm: true } : { phone, phone_confirm: true })
  if (created.status !== 200 && !['email_exists', 'phone_exists'].includes(created.data?.error_code)) throw goTrueFailure(created)
  // A user has one link and one password at a time, so a session started at
  // the same moment for the same address can replace this one's; it is
  // tried again (parallel CI jobs should still use different addresses).
  for (let tries = 1; ; tries++) {
    try {
      return email !== null ? await emailTestSession(admin, email) : await phoneTestSession(admin, phone, created.status === 200 ? created.data?.id : await phoneUserId(phone))
    } catch (err) {
      if (tries >= 3 || !['otp_expired', 'invalid_credentials'].includes(err?.code)) throw err
    }
  }
}

async function emailTestSession(admin, email) {
  const link = await admin('POST', '/admin/generate_link', { type: 'magiclink', email })
  if (link.status !== 200) throw goTrueFailure(link)
  const tokenHash = link.data?.hashed_token ?? link.data?.properties?.hashed_token
  if (typeof tokenHash !== 'string') throw new HTTPError(503, 'auth_unavailable')
  return verified(await admin('POST', '/verify', { type: link.data?.verification_type ?? 'magiclink', token_hash: tokenHash }))
}

async function phoneTestSession(admin, phone, id) {
  if (typeof id !== 'string') throw new HTTPError(503, 'auth_unavailable')
  // Random, and meeting any password policy: all four classes, and the
  // longest minimum an owner may set (72, GoTrue's bcrypt maximum). A test
  // phone user's own password is replaced by each test session.
  const password = randomBytes(51).toString('base64url') + 'aA1!'
  const set = await admin('PUT', `/admin/users/${encodeURIComponent(id)}`, { password })
  if (set.status !== 200) throw goTrueFailure(set)
  const signedIn = await admin('POST', '/token?grant_type=password', { phone, password })
  if (signedIn.data?.error_code === 'phone_provider_disabled') throw new HTTPError(409, 'phone_sign_in_off')
  return verified(signedIn)
}

function verified(answer) {
  if (answer.status !== 200 || typeof answer.data?.access_token !== 'string') throw goTrueFailure(answer)
  return answer.data
}

function goTrueFailure({ status, data }) {
  if (status >= 500 || status === 0) return new HTTPError(503, 'auth_unavailable')
  const code = typeof data?.error_code === 'string' && /^[a-z0-9_]{1,64}$/.test(data.error_code) ? data.error_code : 'invalid_request'
  // A rate limit stays a 429, so callers can tell it from a bad request and
  // wait; GoTrue's other refusals are the caller's to fix.
  return new HTTPError(status === 429 ? 429 : status === 422 ? 409 : 400, code)
}
