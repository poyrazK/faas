import { createHash, createHmac, pbkdf2, scrypt, timingSafeEqual } from 'node:crypto'
import { promisify } from 'node:util'
import { limits } from './config.mjs'
import { HTTPError } from './authz.mjs'
import { messagesFor } from './email.mjs'

// Users imported from another provider (ADR-20261130090000 slice 2) sign in
// with their old password once: when GoTrue refuses a password for a user
// who has none, the front checks it against the digest kept at import
// (gregale_auth.legacy_passwords), or, until a cutoff, against the old
// provider itself. A match sets the password through GoTrue, which stores it
// as bcrypt, and the sign-in goes ahead.

const pbkdf2Async = promisify(pbkdf2)
const scryptAsync = promisify(scrypt)

// legacyHashers are the digest formats verified here; GoTrue verifies
// bcrypt, argon2 and Firebase scrypt itself.
export const legacyHashers = Object.freeze(['pbkdf2_sha256', 'pbkdf2_sha256_django', 'pbkdf2_sha512', 'sha256', 'sha512', 'sha256_salted', 'sha512_salted', 'md5', 'scrypt'])

const pbkdf2Format = /^pbkdf2_sha(256|512)\$([1-9][0-9]{0,7})\$([^$]{1,256})\$([A-Za-z0-9+/=_-]{16,256})$/
const plainFormat = /^([0-9a-fA-F]{32,128}|[A-Za-z0-9+/]{22,88}={0,2})$/
const saltedFormat = /^([^$]{1,256})\$([0-9a-fA-F]{64,128})$/
// A scrypt salt is at least one byte and its hash at least 16 (22 base64
// characters): a hash that decodes to nothing would match any password.
const scryptFormat = /^\$scrypt\$n=([1-9][0-9]{0,9}),r=([1-9][0-9]{0,2}),p=([1-9][0-9]{0,2})\$([A-Za-z0-9+/]{2,344}={0,2})\$([A-Za-z0-9+/]{22,344}={0,2})$/
const plainLengths = { md5: 16, sha256: 32, sha512: 64 }

// legacyDigestError returns why a digest cannot be verified, or null.
export function legacyDigestError(hasher, digest) {
  if (!legacyHashers.includes(hasher)) return 'unsupported_legacy_hasher'
  if (typeof digest !== 'string' || digest.length > limits.legacyDigestBytes) return 'invalid_legacy_digest'
  if (hasher.startsWith('pbkdf2_')) {
    const match = pbkdf2Format.exec(digest)
    const family = hasher === 'pbkdf2_sha512' ? '512' : '256'
    const size = family === '512' ? 64 : 32
    // Every salt candidate is derived on a wrong guess too, so the limit
    // bounds their iterations together.
    return match && match[1] === family && Number(match[2]) * pbkdf2Salts(hasher, match[3]).length <= limits.legacyPBKDF2MaxIterations && decodings(match[4]).some(d => d.length >= 16 && d.length <= size) ? null : 'invalid_legacy_digest'
  }
  if (hasher in plainLengths) return decodings(digest).some(d => d.length === plainLengths[hasher]) && plainFormat.test(digest) ? null : 'invalid_legacy_digest'
  if (hasher.endsWith('_salted')) {
    const match = saltedFormat.exec(digest)
    return match && match[2].length === (hasher === 'sha256_salted' ? 64 : 128) ? null : 'invalid_legacy_digest'
  }
  const match = scryptFormat.exec(digest)
  if (!match) return 'invalid_legacy_digest'
  const [n, r, p] = [Number(match[1]), Number(match[2]), Number(match[3])]
  return (n & (n - 1)) === 0 && n > 1 && 128 * n * r * p <= limits.legacyScryptMaxBytes ? null : 'invalid_legacy_digest'
}

// decodings are the byte strings an encoded hash may stand for: hex, then
// base64 (exports disagree on which they use).
function decodings(text) {
  const out = []
  if (/^[0-9a-fA-F]+$/.test(text) && text.length % 2 === 0) out.push(Buffer.from(text, 'hex'))
  if (/^[A-Za-z0-9+/_-]+={0,2}$/.test(text)) out.push(Buffer.from(text.replaceAll('-', '+').replaceAll('_', '/'), 'base64'))
  return out.filter(buffer => buffer.length > 0)
}

// same compares in constant time; any candidate may match.
function same(computed, expected) {
  return computed.length === expected.length && timingSafeEqual(computed, expected)
}

// verifyLegacyPassword reports whether password matches a legacy digest.
// Formats whose salt or hash encoding exports disagree on are tried each
// way (Django's raw salt, or a base64 one; a base64 or hex hash).
export async function verifyLegacyPassword(hasher, digest, password) {
  if (legacyDigestError(hasher, digest) !== null || typeof password !== 'string' || password === '') return false
  const secret = Buffer.from(password, 'utf8')
  if (hasher.startsWith('pbkdf2_')) {
    const [, family, iterations, salt, hash] = pbkdf2Format.exec(digest)
    const salts = pbkdf2Salts(hasher, salt)
    // A PBKDF2 output's first block does not depend on the length asked
    // for, so one block per salt is derived and each encoding of the hash
    // (at most one block long, legacyDigestError) compared with its prefix.
    const size = family === '512' ? 64 : 32
    const hashes = decodings(hash).filter(d => d.length >= 16 && d.length <= size)
    let match = false
    for (const candidate of salts) {
      const derived = await pbkdf2Async(secret, candidate, Number(iterations), size, `sha${family}`)
      for (const expected of hashes) match = same(derived.subarray(0, expected.length), expected) || match
    }
    return match
  }
  if (hasher in plainLengths) {
    const computed = createHash(hasher).update(secret).digest()
    return decodings(digest).reduce((match, expected) => same(computed, expected) || match, false)
  }
  if (hasher.endsWith('_salted')) {
    const [, salt, hash] = saltedFormat.exec(digest)
    const algorithm = hasher === 'sha256_salted' ? 'sha256' : 'sha512'
    const expected = Buffer.from(hash, 'hex')
    const before = same(createHash(algorithm).update(salt).update(secret).digest(), expected)
    const after = same(createHash(algorithm).update(secret).update(salt).digest(), expected)
    return before || after
  }
  const [, n, r, p, salt, hash] = scryptFormat.exec(digest)
  const expected = Buffer.from(hash, 'base64')
  const computed = await scryptAsync(secret, Buffer.from(salt, 'base64'), expected.length, { N: Number(n), r: Number(r), p: Number(p), maxmem: limits.legacyScryptMaxBytes + 1024 * 1024 })
  return same(computed, expected)
}

// pbkdf2Salts are the salts a PBKDF2 digest may mean: Django's raw one, or
// for other exports also its hex or base64 decoding.
function pbkdf2Salts(hasher, salt) {
  const raw = Buffer.from(salt, 'utf8')
  return [raw, ...(hasher === 'pbkdf2_sha256_django' ? [] : decodings(salt).filter(d => !d.equals(raw)))]
}

const cognitoRegion = /^[a-z]{2}(-[a-z]+)+-[0-9]$/
const hostName = /^(?=.{1,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/
const clientID = /^[A-Za-z0-9_.-]{1,128}$/

// legacyConfig reads remote verification against the provider users were
// imported from: AUTH_LEGACY_PROVIDER (cognito or auth0), AUTH_LEGACY_UNTIL
// (the cutoff, an RFC 3339 time) and the provider's client settings. It is
// null when off.
export function legacyConfig(env) {
  const provider = env.AUTH_LEGACY_PROVIDER ?? ''
  if (provider === '') return null
  if (provider !== 'cognito' && provider !== 'auth0') throw new Error('AUTH_LEGACY_PROVIDER must be cognito or auth0')
  const until = new Date(env.AUTH_LEGACY_UNTIL ?? '')
  if (!/^\d{4}-\d{2}-\d{2}T/.test(env.AUTH_LEGACY_UNTIL ?? '') || Number.isNaN(until.getTime())) throw new Error('AUTH_LEGACY_UNTIL must be an RFC 3339 time with AUTH_LEGACY_PROVIDER')
  const id = env.AUTH_LEGACY_CLIENT_ID ?? '', secret = env.AUTH_LEGACY_CLIENT_SECRET ?? ''
  if (!clientID.test(id)) throw new Error('AUTH_LEGACY_CLIENT_ID is required with AUTH_LEGACY_PROVIDER')
  if (secret.length > limits.legacyClientSecretBytes || /\s/.test(secret)) throw new Error('Invalid AUTH_LEGACY_CLIENT_SECRET')
  if (provider === 'cognito') {
    if (!cognitoRegion.test(env.AUTH_LEGACY_COGNITO_REGION ?? '')) throw new Error('AUTH_LEGACY_COGNITO_REGION must be an AWS region such as us-east-1')
    return { provider, until, clientId: id, clientSecret: secret, region: env.AUTH_LEGACY_COGNITO_REGION }
  }
  const domain = (env.AUTH_LEGACY_AUTH0_DOMAIN ?? '').toLowerCase()
  if (!hostName.test(domain)) throw new Error('AUTH_LEGACY_AUTH0_DOMAIN must be your Auth0 domain, such as example.us.auth0.com')
  if (secret === '') throw new Error('AUTH_LEGACY_CLIENT_SECRET is required for auth0')
  const connection = env.AUTH_LEGACY_AUTH0_CONNECTION || 'Username-Password-Authentication'
  if (!/^[A-Za-z0-9_-]{1,128}$/.test(connection)) throw new Error('Invalid AUTH_LEGACY_AUTH0_CONNECTION')
  return { provider, until, clientId: id, clientSecret: secret, domain, connection }
}

// legacySettings is what /settings/v1 says about remote verification.
export function legacySettings(config) {
  return config ? { provider: config.provider, until: config.until.toISOString() } : null
}

// verifyRemote asks the old provider whether the password is right. Only a
// completed sign-in counts: a provider that wants a second factor or a new
// password has not vouched for the user alone.
export async function verifyRemote(config, user, password, address, fetchImpl = globalThis.fetch) {
  const signal = AbortSignal.timeout(limits.legacyCheckTimeoutMs)
  if (config.provider === 'cognito') {
    if (!user.legacy_id) return null
    const parameters = { USERNAME: user.legacy_id, PASSWORD: password }
    if (config.clientSecret) parameters.SECRET_HASH = createHmac('sha256', config.clientSecret).update(user.legacy_id + config.clientId).digest('base64')
    const response = await fetchImpl(`https://cognito-idp.${config.region}.amazonaws.com/`, {
      method: 'POST', redirect: 'error', signal,
      headers: { 'content-type': 'application/x-amz-json-1.1', 'x-amz-target': 'AWSCognitoIdentityProviderService.InitiateAuth' },
      body: JSON.stringify({ AuthFlow: 'USER_PASSWORD_AUTH', ClientId: config.clientId, AuthParameters: parameters, UserContextData: { IpAddress: address } }),
    })
    const body = await response.json().catch(() => null)
    if (response.status === 200) return typeof body?.AuthenticationResult?.AccessToken === 'string' ? true : null
    // Throttling and Cognito's own faults are not a wrong password.
    if (response.status >= 500 || /TooManyRequests|LimitExceeded|Throttl|InternalError/.test(String(body?.__type ?? ''))) throw providerUnavailable(response.status)
    return false
  }
  // Only a user of the connection checked (auth0|…) can match: anyone may
  // sign up there with another user's email, so the account that answers
  // must be the one imported. Auth0 names a linked account by its primary
  // user (primary_id), whichever of its identities signed in.
  if (!user.email || !user.legacy_id?.startsWith('auth0|')) return null
  // A user of another database connection is not asked about in this one.
  if (user.connection && user.connection !== config.connection) return null
  const response = await fetchImpl(`https://${config.domain}/oauth/token`, {
    method: 'POST', redirect: 'error', signal,
    // Auth0 attributes the attempt to the user's address when the
    // application trusts this header ("Trust Token Endpoint IP Header").
    headers: { 'content-type': 'application/json', 'auth0-forwarded-for': address },
    body: JSON.stringify({ grant_type: 'http://auth0.com/oauth/grant-type/password-realm', client_id: config.clientId, client_secret: config.clientSecret, username: user.email, password, realm: config.connection, scope: 'openid' }),
  })
  const body = await response.json().catch(() => null)
  if (response.status === 429 || response.status >= 500) throw providerUnavailable(response.status)
  // mfa_required: the password was right, but Auth0 wants a second factor.
  if (response.status === 403 && body?.error === 'mfa_required') return null
  return response.status === 200 && typeof body?.access_token === 'string' && [user.legacy_id, user.primary_id].includes(tokenSubject(body?.id_token) ?? '')
}

function providerUnavailable(status) {
  return Object.assign(new Error(`old provider answered ${status}`), { name: 'ProviderUnavailable' })
}

// tokenSubject reads the sub claim of an ID token received straight from
// the provider over TLS; its signature is not what vouches for it.
function tokenSubject(token) {
  if (typeof token !== 'string') return null
  try {
    return JSON.parse(Buffer.from(token.split('.')[1] ?? '', 'base64url').toString('utf8'))?.sub ?? null
  } catch {
    return null
  }
}

// legacyUser finds the one imported user a sign-in subject names who has no
// password of their own yet (a legacy_passwords row whose placeholder is
// still their password hash), with a digest kept at import, or else the
// provider they came
// from. Banned, deleted, SSO and anonymous users are never upgraded.
export async function legacyUser(pool, subject) {
  const split = subject.indexOf(':')
  const kind = subject.slice(0, split), value = subject.slice(split + 1)
  if (kind !== 'email' && kind !== 'phone') return null
  const { rows } = await pool.query(`SELECT u.id, u.email, u.email_confirmed_at IS NOT NULL AS email_confirmed,
      u.raw_app_meta_data->>'legacy_provider' AS provider, coalesce(u.raw_app_meta_data->>'legacy_password_id', u.raw_app_meta_data->>'legacy_id') AS legacy_id,
      u.raw_app_meta_data->>'legacy_id' AS primary_id, u.raw_app_meta_data->>'legacy_connection' AS connection, l.hasher, l.digest
    FROM auth.users u JOIN gregale_auth.legacy_passwords l ON l.user_id = u.id AND l.placeholder = coalesce(u.encrypted_password, '')
    WHERE CASE WHEN $1 = 'email' THEN lower(u.email) = $2 ELSE u.phone = $2 END
      AND u.deleted_at IS NULL AND u.is_sso_user = false AND u.is_anonymous = false
      AND (u.banned_until IS NULL OR u.banned_until < now())
      AND (l.hasher IS NOT NULL OR u.raw_app_meta_data ? 'legacy_provider')
    LIMIT 2`, [kind, value])
  return rows.length === 1 ? rows[0] : null
}

// createLegacySignIn returns check(subject, password, address), which
// reports how the password was confirmed ({ source: 'digest' | 'provider',
// user }) after setting it, { busy } when too many checks run, { settled }
// when the password was set meanwhile, or null when it did not match.
export function createLegacySignIn({ pool, admin, config = null, fetch: fetchImpl = globalThis.fetch, now = () => new Date() }) {
  // Digest checks run on Node's small shared threadpool (PBKDF2, scrypt):
  // at most legacyChecksConcurrent at once and one per client address, so
  // one caller cannot hold every turn. A check waits legacyCheckWaitMs for
  // a turn, in order, skipping waiters whose address already has one; an
  // address has at most one check waiting, and one past that, or one that
  // waited too long, is refused ({ busy }).
  const running = new Set()
  const waiting = []
  const take = address => { running.add(address); return true }
  const turn = address => {
    if (waiting.some(w => w.address === address)) return Promise.resolve(false)
    if (running.size < limits.legacyChecksConcurrent && !running.has(address)) return Promise.resolve(take(address))
    return new Promise(resolve => {
      const waiter = { address, resolve, timer: setTimeout(() => { waiting.splice(waiting.indexOf(waiter), 1); resolve(false) }, limits.legacyCheckWaitMs) }
      waiting.push(waiter)
    })
  }
  const done = address => {
    running.delete(address)
    while (running.size < limits.legacyChecksConcurrent) {
      const index = waiting.findIndex(w => !running.has(w.address))
      if (index < 0) return
      const [next] = waiting.splice(index, 1)
      clearTimeout(next.timer)
      next.resolve(take(next.address))
    }
  }
  // Wrong passwords sent to the old provider count against the user's
  // account there (Cognito and Auth0 lock it after a few): past
  // legacyRemoteFailures within the attempt window none are sent for that
  // user, and at most legacyRemoteConcurrent are in flight. A check counts
  // as a failure before it is sent, so concurrent guesses cannot pass the
  // limit together; it is given back unless the provider refused it.
  let remoteChecking = 0, providerDownUntil = 0
  const remoteFailures = new Map()
  const remoteBlocked = id => {
    const entry = remoteFailures.get(id)
    if (entry && now().getTime() - entry.since >= limits.attemptWindowSeconds * 1000) remoteFailures.delete(id)
    return (remoteFailures.get(id)?.count ?? 0) >= limits.legacyRemoteFailures
  }
  const remoteCount = (id, by) => {
    const entry = remoteFailures.get(id) ?? { count: 0, since: now().getTime() }
    remoteFailures.delete(id)
    if (entry.count + by <= 0) return
    remoteFailures.set(id, { since: entry.since, count: entry.count + by })
  }
  // Most apps never imported anyone: "no legacy rows" is kept for
  // legacyNoRowsCacheMs, so a wrong password costs no join and a fresh
  // import is seen almost at once. Rows found are not cached.
  let pending = { any: true, at: -Infinity }
  const anyPending = async () => {
    const at = now().getTime()
    if (pending.any || at - pending.at >= limits.legacyNoRowsCacheMs) {
      const { rows } = await pool.query('SELECT 1 FROM gregale_auth.legacy_passwords LIMIT 1')
      pending = { any: rows.length > 0, at }
    }
    return pending.any
  }
  const busy = () => {
    console.error(JSON.stringify({ level: 'warning', event: 'legacy_check_busy' }))
    return 'busy'
  }
  const checkDigest = async (hasher, digest, password, address) => {
    const from = String(address ?? '')
    if (!await turn(from)) return busy()
    try { return await verifyLegacyPassword(hasher, digest, password) } finally { done(from) }
  }
  // A full table forgets only expired counts; a count still in its window
  // is never dropped to make room (that would lift a user's block), so a
  // new user waits ({ busy }) until one expires.
  const roomFor = id => {
    if (remoteFailures.has(id) || remoteFailures.size < limits.legacyRemoteTracked) return true
    const oldest = now().getTime() - limits.attemptWindowSeconds * 1000
    for (const [key, entry] of remoteFailures) if (entry.since <= oldest) remoteFailures.delete(key)
    return remoteFailures.size < limits.legacyRemoteTracked
  }
  const checkRemote = async (user, password, address) => {
    if (remoteBlocked(user.id)) return false
    if (remoteChecking >= limits.legacyRemoteConcurrent || !roomFor(user.id)) return busy()
    remoteChecking++
    remoteCount(user.id, 1)
    let matched = null
    try {
      matched = await verifyRemote(config, user, password, address, fetchImpl)
      return matched
    } finally {
      remoteChecking--
      if (matched === true) remoteFailures.delete(user.id)
      else if (matched !== false) remoteCount(user.id, -1)
    }
  }
  return {
    // saturated reports that a refused password may have been answered
    // busy: then every refused password is, so a 429 does not tell which
    // accounts are imported and still pending.
    saturated() {
      return running.size >= limits.legacyChecksConcurrent || waiting.length > 0 || remoteChecking >= limits.legacyRemoteConcurrent || now().getTime() < providerDownUntil
    },
    async check(subject, password, address) {
      if (typeof subject !== 'string' || typeof password !== 'string' || password === '') return null
      if (!await anyPending()) return null
      const user = await legacyUser(pool, subject)
      if (!user) return null
      let source = null
      if (user.hasher) {
        const matched = await checkDigest(user.hasher, user.digest, password, address)
        if (matched === 'busy') return { busy: true }
        if (matched) source = 'digest'
      } else if (config && now() < config.until && user.provider === config.provider) {
        try {
          const matched = await checkRemote(user, password, address)
          if (matched === 'busy') return { busy: true }
          if (matched === true) source = 'provider'
        } catch (err) {
          // Not a wrong password: the user tries again later.
          console.error(JSON.stringify({ level: 'warning', event: 'legacy_provider_unreachable', provider: config.provider, error: err?.name ?? 'error' }))
          providerDownUntil = now().getTime() + limits.legacyProviderDownMs
          return { busy: true }
        }
      }
      if (source === null) return null
      // The check may have waited on the old provider: a password the user
      // set meanwhile (a reset link) must not be replaced by the old one.
      // (A reset finishing between this and the PUT below can still lose;
      // GoTrue offers no conditional update.) A concurrent sign-in that set
      // it first is settled: GoTrue is asked again.
      if (!await stillPending(pool, user.id)) return { settled: true }
      // GoTrue applies the app's password policy; a password it refuses
      // stays unset, and the user resets it instead.
      const updated = await admin('PUT', `/admin/users/${user.id}`, { password })
      if (updated.status !== 200) {
        console.error(JSON.stringify({ level: 'warning', event: 'legacy_password_refused', code: updated.data?.error_code ?? String(updated.status) }))
        return null
      }
      // The digest goes; the row stays, inert (its placeholder no longer
      // matches), as the record that the import was whole.
      await pool.query('UPDATE gregale_auth.legacy_passwords SET hasher = NULL, digest = NULL WHERE user_id = $1', [user.id])
      console.error(JSON.stringify({ level: 'info', event: 'legacy_password_upgraded', source }))
      return { source, user }
    },
  }
}

// stillPending reports that the user still has no password of their own.
async function stillPending(pool, id) {
  const { rows } = await pool.query(`SELECT 1 FROM gregale_auth.legacy_passwords l JOIN auth.users u ON u.id = l.user_id
    WHERE l.user_id = $1 AND l.placeholder = coalesce(u.encrypted_password, '')`, [id])
  return rows.length > 0
}

// legacySession signs in a user whose password was just set, when the
// original request cannot be sent again (its CAPTCHA token is spent): a
// magic link minted and verified here, for a confirmed email only, so this
// never confirms an address on the user's behalf.
export async function legacySession(admin, user) {
  if (!user.email || !user.email_confirmed) return null
  const link = await admin('POST', '/admin/generate_link', { type: 'magiclink', email: user.email })
  const tokenHash = link.data?.hashed_token ?? link.data?.properties?.hashed_token
  if (link.status !== 200 || typeof tokenHash !== 'string') return null
  const session = await admin('POST', '/verify', { type: link.data?.verification_type ?? 'magiclink', token_hash: tokenHash })
  return session.status === 200 && typeof session.data?.access_token === 'string' ? session.data : null
}

// legacyPendingWhere picks imported users who never set a password here and
// were not sent a reset link yet, optionally from one provider ($1);
// legacyResetWhere those of them who can get email.
const legacyPendingWhere = `($1 = '' OR u.raw_app_meta_data->>'legacy_provider' = $1)
  AND EXISTS (SELECT 1 FROM gregale_auth.legacy_passwords l WHERE l.user_id = u.id AND l.reset_sent_at IS NULL AND l.placeholder = coalesce(u.encrypted_password, ''))
  AND u.deleted_at IS NULL AND u.is_sso_user = false AND u.is_anonymous = false AND (u.banned_until IS NULL OR u.banned_until < now())`
const legacyResetWhere = `${legacyPendingWhere} AND coalesce(u.email, '') <> ''`

// legacyNoEmail counts the pending users a reset link cannot reach (a phone
// only): the CLI keeps the old provider's check on for them.
async function legacyNoEmail(pool, provider) {
  const { rows: [row] } = await pool.query(`SELECT count(*)::int AS users FROM auth.users u WHERE ${legacyPendingWhere} AND coalesce(u.email, '') = ''`, [provider])
  return row?.users ?? 0
}

// legacyResets emails a password reset link to the next batch of imported
// users still without a password (ADR-20261130090000 slice 3), through the
// app's mailer and its recovery template, by id after the cursor. A dry run
// only counts them. A user sent a link is marked and not picked again, so a
// stopped run is resumed by running it again. It returns
// { users, sent, failed, next, no_email }, next being the cursor for the
// following batch, or null when this was the last; no_email (first batch
// and dry run only) the users left without a link because they have no
// email.
export async function legacyResets({ pool, admin, emails, templates }, body) {
  const provider = body?.provider ?? ''
  if (typeof provider !== 'string' || (provider !== '' && !/^[a-z0-9]{1,32}$/.test(provider))) throw new HTTPError(400, 'invalid_provider')
  const after = body?.after ?? null
  if (after !== null && (typeof after !== 'string' || !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(after))) throw new HTTPError(400, 'invalid_cursor')
  const redirectTo = body?.redirect_to
  if (redirectTo !== undefined && (typeof redirectTo !== 'string' || redirectTo.length > limits.legacyRedirectBytes)) throw new HTTPError(400, 'invalid_redirect_to')
  if (body?.dry_run === true) {
    const { rows: [row] } = await pool.query(`SELECT count(*)::int AS users FROM auth.users u WHERE ${legacyResetWhere}`, [provider])
    return { users: row?.users ?? 0, sent: 0, failed: [], next: null, no_email: await legacyNoEmail(pool, provider) }
  }
  if (!emails?.mailer) throw new HTTPError(409, 'email_not_configured')
  const { rows } = await pool.query(`SELECT u.id, u.email FROM auth.users u WHERE ${legacyResetWhere} AND ($2::uuid IS NULL OR u.id > $2::uuid)
    ORDER BY u.id LIMIT $3`, [provider, after, limits.legacyResetBatch])
  const owned = await templates()
  let sent = 0, next = 0, down = false
  const failed = []
  const worker = async () => {
    while (next < rows.length && !down) {
      const { id, email } = rows[next++]
      try {
        const link = await admin('POST', '/admin/generate_link', { type: 'recovery', email, ...(redirectTo ? { redirect_to: redirectTo } : {}) })
        const tokenHash = link.data?.hashed_token ?? link.data?.properties?.hashed_token
        if (link.status !== 200 || typeof tokenHash !== 'string') throw new HTTPError(502, link.data?.error_code ?? 'link_failed')
        const [message] = messagesFor({ user: { email }, email_data: { email_action_type: 'recovery', token_hash: tokenHash, token: link.data?.email_otp ?? link.data?.properties?.email_otp, redirect_to: link.data?.redirect_to ?? link.data?.properties?.redirect_to ?? redirectTo } }, { api: emails.api, app: emails.app, templates: owned })
        // The key follows the token: a link minted again (after a send the
        // mark missed) replaces the one already mailed, so it must go out.
        await emails.mailer.send(message, `legacy-reset-${id}-${createHash('sha256').update(tokenHash).digest('hex').slice(0, 16)}`)
        sent++
        // The link went out; a user left unmarked is only emailed again by
        // a later run.
        await pool.query('UPDATE gregale_auth.legacy_passwords SET reset_sent_at = now() WHERE user_id = $1', [id])
          .catch(err => console.error(JSON.stringify({ level: 'warning', event: 'legacy_reset_unmarked', error: err?.code ?? 'error' })))
      } catch (err) {
        // The provider being down stops every worker; the users not marked
        // are picked again by the next run.
        if (err?.code === 'email_provider_unavailable') down = true
        else failed.push({ id, code: err?.code ?? 'send_failed' })
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(limits.legacyResetWorkers, rows.length) }, worker))
  if (down) throw new HTTPError(503, 'email_provider_unavailable')
  return {
    users: rows.length, sent, failed: failed.sort((x, y) => x.id.localeCompare(y.id)), next: rows.length === limits.legacyResetBatch ? rows.at(-1).id : null,
    ...(after === null ? { no_email: await legacyNoEmail(pool, provider) } : {}),
  }
}
