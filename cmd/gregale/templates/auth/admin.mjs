import { createHash, createPrivateKey, randomBytes, sign, timingSafeEqual } from 'node:crypto'
import http from 'node:http'
import { gotrue, limits } from './config.mjs'
import { legacyDigestError, legacyResets } from './legacy.mjs'
import { loadEmailTemplates } from './email.mjs'
import { importOrgs } from './orgimport.mjs'
import { createTestSession } from './testusers.mjs'
import { auditColumns, auditPage, auditReply, HTTPError, readJSON, sqlError } from './authz.mjs'
import { activeHolds, releaseHolds, securityEvents } from './securitylog.mjs'
import { ssoRoute } from './sso.mjs'
import { oauthRoute } from './oauth.mjs'
import { emailRoute, notifyOrg } from './emails.mjs'
import { signupsRoute } from './signups.mjs'
import { impersonationsRoute, startImpersonation } from './impersonation.mjs'
import { adminRoute as serviceAccountsRoute } from './serviceaccounts.mjs'

// /admin/v1: owner administration of an application Auth app (ADR-1190
// phase 6). The owner holds the key; the app stores only its SHA-256 as
// AUTH_ADMIN_KEY_<id>. The Gregale dashboard calls this API from the owner's
// browser, so user records never pass through or stay in Gregale's control
// plane. User changes go through GoTrue's own admin API on loopback, with a
// service_role token this module mints for one minute.

const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

// Admin key scopes. A key holds 'all' or a list of these; each /admin/v1
// route needs one (requiredScope), and a route no scope names needs 'all',
// so a route added later is closed to narrower keys until it is mapped.
export const adminScopes = Object.freeze(['users:read', 'users:write', 'impersonate', 'sso', 'oauth-clients', 'service-accounts', 'emails', 'members:notify'])

// adminKeyHashes lists each admin key's ID (the secret name's suffix),
// SHA-256, scopes and expiry, so actions such as impersonation record which
// key acted. AUTH_ADMIN_KEY_<ID> holds the hex digest, optionally followed
// by ;scopes=<a,b> and ;expires=<Unix seconds>; a bare digest, as keys made
// before scopes existed are, holds every scope and never expires.
export function adminKeyHashes(env) {
  const keys = []
  for (const [name, value] of Object.entries(env)) {
    if (!/^AUTH_ADMIN_KEY_[0-9A-F]{8}$/.test(name) || typeof value !== 'string') continue
    const match = /^([0-9a-f]{64})(?:;scopes=([a-z:,-]{1,200}))?(?:;expires=([1-9][0-9]{9}))?$/.exec(value)
    if (!match) continue
    const scopes = match[2] ? [...new Set(match[2].split(','))] : ['all']
    if (!scopes.every(scope => scope === 'all' || adminScopes.includes(scope))) continue
    keys.push({ id: name.slice(-8), hash: Buffer.from(match[1], 'hex'), scopes: scopes.includes('all') ? ['all'] : scopes.sort(), expiresAt: match[3] ? Number(match[3]) * 1000 : null })
  }
  return keys
}

// adminKeySummary is what /settings/v1/admin-keys/<ID> reports of each
// admin key, so the CLI can list them: ID, scopes and expiry, never a
// digest. It is looked up by ID, never listed publicly.
export function adminKeySummary(keys) {
  return keys.map(key => ({ id: key.id, scopes: key.scopes, expires_at: key.expiresAt === null ? null : new Date(key.expiresAt).toISOString() }))
}

// requiredScope names the scope an /admin/v1 request needs.
export function requiredScope(method, parts) {
  const reads = method === 'GET'
  if (parts[0] === 'impersonations' || (parts[0] === 'users' && parts[2] === 'impersonate')) return 'impersonate'
  if (parts[0] === 'sso') return 'sso'
  if (parts[0] === 'oauth') return 'oauth-clients'
  if (parts[0] === 'service-accounts') return 'service-accounts'
  if (parts[0] === 'emails') return 'emails'
  // Customer updates (ADR-20261209093623) mail an organization's owners and
  // admins and read nothing else, so a workflow's key needs only this.
  if (parts[0] === 'orgs' && parts[2] === 'notify') return 'members:notify'
  if (['users', 'signups', 'activity', 'security-events', 'orgs'].includes(parts[0])) return reads ? 'users:read' : 'users:write'
  // A test session makes a test user if needed and signs it in.
  if (parts[0] === 'test-sessions') return 'users:write'
  return 'all'
}

export function keyAllows(key, scope) {
  return key.scopes.includes('all') || (scope !== 'all' && (key.scopes.includes(scope) || (scope === 'users:read' && key.scopes.includes('users:write'))))
}

export function newAdminKey() {
  const key = `gaak_${randomBytes(32).toString('base64url')}`
  return { key, hash: createHash('sha256').update(key).digest('hex') }
}

// keyMatches returns the admin key presented, or null.
function keyMatches(keys, header) {
  const key = /^Bearer (gaak_[A-Za-z0-9_-]{43})$/.exec(header ?? '')?.[1]
  if (!key) return null
  const presented = createHash('sha256').update(key).digest()
  // Compare against every hash so timing does not reveal which key matched.
  return keys.reduce((found, candidate) => timingSafeEqual(candidate.hash, presented) ? candidate : found, null)
}

// signingKey picks the one ES256 key in GOTRUE_JWT_KEYS that signs. GoTrue
// accepts only its configured asymmetric methods, so HS256 is refused.
export function signingKey(keys) {
  const jwk = JSON.parse(keys).find(key => Array.isArray(key.key_ops) && key.key_ops.includes('sign'))
  return { kid: jwk.kid, key: createPrivateKey({ key: { kty: jwk.kty, crv: jwk.crv, x: jwk.x, y: jwk.y, d: jwk.d }, format: 'jwk' }) }
}

// serviceToken is accepted by GoTrue's admin API: role service_role, no
// session and no subject, valid for one minute.
export function serviceToken({ kid, key }, now = Date.now()) {
  const encode = value => Buffer.from(JSON.stringify(value)).toString('base64url')
  const iat = Math.floor(now / 1000)
  const unsigned = `${encode({ alg: 'ES256', typ: 'JWT', kid })}.${encode({ role: 'service_role', iat, exp: iat + 60 })}`
  return `${unsigned}.${sign('sha256', Buffer.from(unsigned), { key, dsaEncoding: 'ieee-p1363' }).toString('base64url')}`
}

// goTrueAdmin calls GoTrue's admin API on loopback.
export function goTrueAdmin(signer, port = gotrue.port) {
  return (method, path, body) => new Promise((resolve, reject) => {
    const payload = body === undefined ? undefined : JSON.stringify(body)
    const req = http.request({
      host: gotrue.host, port, method, path, timeout: 10000,
      headers: { Authorization: `Bearer ${serviceToken(signer)}`, ...(payload ? { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(payload) } : {}) },
    }, res => {
      const chunks = []
      let size = 0
      res.on('data', chunk => { size += chunk.length; if (size <= limits.adminBodyBytes) chunks.push(chunk) })
      res.on('end', () => {
        let data = null
        try { data = chunks.length ? JSON.parse(Buffer.concat(chunks).toString('utf8')) : null } catch { data = null }
        resolve({ status: res.statusCode, headers: res.headers, data })
      })
    })
    req.on('timeout', () => req.destroy())
    req.on('error', () => reject(new HTTPError(503, 'auth_unavailable')))
    req.end(payload)
  })
}

export function goTrueError({ status, data }) {
  if (status >= 500) return new HTTPError(503, 'auth_unavailable')
  if (status === 404) return new HTTPError(404, 'not_found')
  // GoTrue's error codes are stable identifiers; its messages are not echoed.
  const code = typeof data?.error_code === 'string' && /^[a-z0-9_]{1,64}$/.test(data.error_code) ? data.error_code : 'invalid_request'
  return new HTTPError(status === 422 ? 409 : 400, code)
}

// Only these fields leave the app; metadata stays in the database.
// Custom claims are the keys of a user's app_metadata other than GoTrue's
// own provider and providers. Only the admin API writes app_metadata, and
// GoTrue puts it in every access token, so a backend or row-level security
// reads them as app_metadata.<name> from the next token on.
const goTrueMetadata = new Set(['provider', 'providers'])
const claimName = /^[A-Za-z][A-Za-z0-9_]{0,63}$/

export function customClaims(appMetadata) {
  return Object.fromEntries(Object.entries(appMetadata ?? {}).filter(([name]) => !goTrueMetadata.has(name)))
}

// claimsChange checks {set, unset} against the user's current claims and
// returns GoTrue's merge patch (null removes a key) and the result.
export function claimsChange(current, body) {
  const plain = value => value !== null && typeof value === 'object' && !Array.isArray(value)
  if (!plain(body) || Object.keys(body).some(key => key !== 'set' && key !== 'unset')) throw new HTTPError(400, 'invalid_claims')
  const set = body.set ?? {}, unset = body.unset ?? []
  if (!plain(set) || !Array.isArray(unset) || (Object.keys(set).length === 0 && unset.length === 0)) throw new HTTPError(400, 'invalid_claims')
  for (const name of [...Object.keys(set), ...unset]) {
    if (typeof name !== 'string' || !claimName.test(name) || goTrueMetadata.has(name)) throw new HTTPError(400, 'invalid_claim_name')
  }
  if (Object.values(set).some(value => value === null) || unset.some(name => Object.hasOwn(set, name))) throw new HTTPError(400, 'invalid_claims')
  const next = { ...customClaims(current), ...set }
  for (const name of unset) delete next[name]
  if (Buffer.byteLength(JSON.stringify(next)) > limits.customClaimsBytes) throw new HTTPError(400, 'claims_too_large')
  return { patch: { ...set, ...Object.fromEntries(unset.map(name => [name, null])) }, next }
}

function userView(u) {
  return {
    id: u.id, email: u.email ?? null, phone: u.phone || null,
    created_at: u.created_at ?? null, last_sign_in_at: u.last_sign_in_at ?? null,
    email_confirmed_at: u.email_confirmed_at ?? null, banned_until: u.banned_until ?? null,
    providers: Array.isArray(u.app_metadata?.providers) ? u.app_metadata.providers.filter(p => typeof p === 'string') : [],
    anonymous: u.is_anonymous === true,
    claims: customClaims(u.app_metadata),
  }
}

function pageParams(query) {
  const page = Number(query.get('page') ?? 1)
  const perPage = Number(query.get('per_page') ?? 50)
  if (!Number.isInteger(page) || page < 1 || page > 100000) throw new HTTPError(400, 'invalid_page')
  if (!Number.isInteger(perPage) || perPage < 1 || perPage > limits.adminPageSize) throw new HTTPError(400, 'invalid_per_page')
  const search = query.get('search') ?? ''
  if (search.length > 200 || /[\x00-\x1f\x7f]/.test(search)) throw new HTTPError(400, 'invalid_search')
  return { page, perPage, search }
}

const likePattern = value => `%${value.replace(/[\\%_]/g, c => `\\${c}`)}%`

// A user who is the last owner of an organization with other members cannot
// be deleted: that organization would have no one able to manage it.
const lastOwnerSQL = `SELECT o.slug FROM gregale_auth.memberships m JOIN gregale_auth.organizations o ON o.id = m.org_id
  WHERE m.user_id = $1 AND m.role = 'owner'
    AND NOT EXISTS (SELECT 1 FROM gregale_auth.memberships x WHERE x.org_id = m.org_id AND x.user_id <> $1 AND x.role = 'owner')
    AND EXISTS (SELECT 1 FROM gregale_auth.memberships y WHERE y.org_id = m.org_id AND y.user_id <> $1)
  ORDER BY o.slug LIMIT 20`
const soleMemberSQL = `SELECT m.org_id FROM gregale_auth.memberships m
  WHERE m.user_id = $1 AND NOT EXISTS (SELECT 1 FROM gregale_auth.memberships x WHERE x.org_id = m.org_id AND x.user_id <> $1)`

// deleteUser removes a user through GoTrue's admin API and returns
// [status, body]. The last owner of an organization with other members is
// refused; organizations only this user belonged to would be unreachable,
// so they go too.
export async function deleteUser({ pool, admin }, user) {
  const { rows: blocked } = await pool.query(lastOwnerSQL, [user])
  if (blocked.length) return [409, { status: 409, code: 'last_owner', organizations: blocked.map(r => r.slug) }]
  const sole = (await pool.query(soleMemberSQL, [user])).rows.map(r => r.org_id)
  const response = await admin('DELETE', `/admin/users/${user}`)
  if (response.status !== 200) throw goTrueError(response)
  const { rowCount } = sole.length
    ? await pool.query('DELETE FROM gregale_auth.organizations o WHERE o.id = ANY($1::uuid[]) AND NOT EXISTS (SELECT 1 FROM gregale_auth.memberships x WHERE x.org_id = o.id)', [sole])
    : { rowCount: 0 }
  return [200, { deleted: true, organizations_deleted: rowCount }]
}

// hasFactorSQL is true when the user has a verified second factor; recovery
// codes only stand in for one.
const hasFactorSQL = user => `EXISTS (SELECT 1 FROM auth.mfa_factors f WHERE f.user_id = ${user} AND f.status = 'verified' AND f.factor_type::text <> 'recovery_code')`

// deleteOwnAccount lets a signed-in person delete themselves (AUTH_SELF_DELETION).
// Their session must be recent and, if they have a second factor, have
// passed it; an anonymous user cannot sign in again, so only holds the
// session. claims come from a token GoTrue verified.
export async function deleteOwnAccount({ pool, admin }, claims) {
  const { rows: [session] } = await pool.query(`SELECT u.is_anonymous OR (s.created_at > now() - make_interval(secs => $3)
      AND (s.aal = 'aal2' OR NOT ${hasFactorSQL('u.id')})) AS allowed
    FROM auth.sessions s JOIN auth.users u ON u.id = s.user_id WHERE s.id = $2 AND s.user_id = $1`, [claims.sub, claims.session_id, limits.reauthenticationSeconds])
  if (!session) throw new HTTPError(401, 'not_authenticated')
  if (!session.allowed) throw new HTTPError(403, 'reauthentication_required')
  return deleteUser({ pool, admin }, claims.sub)
}

const hashFormats = [/^\$2[aby]\$\d{2}\$[./A-Za-z0-9]{53}$/, /^\$argon2(id|i|d)\$v=(16|19)\$m=\d+,t=\d+,p=\d+(,[^$]*)?\$[^$]*\$[^$]+$/, /^\$fbscrypt\$v=\d+,n=\d+,r=\d+,p=\d+(,[^$]*)?\$[^$]+\$[^$]+$/]

// importRecord validates one user before it reaches GoTrue. Plain-text
// passwords are refused: an export file should never hold them. A user needs
// an email, an E.164 phone number, or both.
export function importRecord(record) {
  if (!record || typeof record !== 'object' || Array.isArray(record)) throw new HTTPError(400, 'invalid_record')
  const allowed = new Set(['id', 'email', 'phone', 'password_hash', 'legacy_password', 'password_at_provider', 'totp_secret', 'identities', 'email_confirmed', 'phone_confirmed', 'user_metadata', 'app_metadata'])
  if (Object.keys(record).some(k => !allowed.has(k))) throw new HTTPError(400, 'unknown_field')
  const { id, email, phone, password_hash: hash, email_confirmed: confirmed, phone_confirmed: phoneConfirmed, user_metadata: userMetadata, app_metadata: appMetadata } = record
  if (email === undefined && phone === undefined) throw new HTTPError(400, 'missing_email_or_phone')
  if (email !== undefined && (typeof email !== 'string' || email.length > 320 || !/^[^\s@]+@[^\s@]+$/.test(email))) throw new HTTPError(400, 'invalid_email')
  if (phone !== undefined && (typeof phone !== 'string' || !/^\+[1-9][0-9]{6,14}$/.test(phone))) throw new HTTPError(400, 'invalid_phone')
  if (id !== undefined && (typeof id !== 'string' || !uuid.test(id))) throw new HTTPError(400, 'invalid_id')
  if (hash !== undefined && (typeof hash !== 'string' || hash.length > 512 || !hashFormats.some(f => f.test(hash)))) throw new HTTPError(400, 'unsupported_password_hash')
  if (hash !== undefined && record.legacy_password !== undefined) throw new HTTPError(400, 'conflicting_password')
  // password_at_provider: the user signed in with a password at the
  // provider they came from (app_metadata.legacy_provider), which can still
  // be asked or reset; a social-only user has none.
  if (record.password_at_provider !== undefined && record.password_at_provider !== true) throw new HTTPError(400, 'invalid_password_at_provider')
  if (record.password_at_provider && (hash !== undefined || record.legacy_password !== undefined)) throw new HTTPError(400, 'conflicting_password')
  if (record.password_at_provider && typeof appMetadata?.legacy_provider !== 'string') throw new HTTPError(400, 'missing_legacy_provider')
  importLegacyPassword(record)
  importExtras(record)
  if (confirmed !== undefined && typeof confirmed !== 'boolean') throw new HTTPError(400, 'invalid_email_confirmed')
  if (phoneConfirmed !== undefined && typeof phoneConfirmed !== 'boolean') throw new HTTPError(400, 'invalid_phone_confirmed')
  for (const [name, value] of [['user_metadata', userMetadata], ['app_metadata', appMetadata]]) {
    if (value !== undefined && (!value || typeof value !== 'object' || Array.isArray(value) || JSON.stringify(value).length > 16384)) throw new HTTPError(400, `invalid_${name}`)
  }
  return {
    ...(email !== undefined ? { email, email_confirm: confirmed === true } : {}),
    ...(phone !== undefined ? { phone, phone_confirm: phoneConfirmed === true } : {}),
    ...(id ? { id } : {}), ...(hash ? { password_hash: hash } : {}),
    ...(userMetadata ? { user_metadata: userMetadata } : {}), ...(appMetadata ? { app_metadata: appMetadata } : {}),
  }
}

// importLegacyPassword returns a record's legacy password ({ hasher,
// digest }, verified at the user's first sign-in by legacy.mjs), or null.
export function importLegacyPassword(record) {
  const legacy = record.legacy_password
  if (legacy === undefined) return null
  if (!legacy || typeof legacy !== 'object' || Array.isArray(legacy) || Object.keys(legacy).some(k => k !== 'hasher' && k !== 'digest')) throw new HTTPError(400, 'invalid_legacy_password')
  const error = legacyDigestError(legacy.hasher, legacy.digest)
  if (error) throw new HTTPError(400, error)
  return { hasher: legacy.hasher, digest: legacy.digest }
}

// importIdentityProviders are the sign-in providers an imported identity
// may name: GoTrue's, whose provider_id the old provider's id matches.
export const importIdentityProviders = Object.freeze(['apple', 'discord', 'facebook', 'github', 'gitlab', 'google'])

// importExtras returns what a record adds beside the GoTrue user
// (ADR-20261130090000 slice 4): an authenticator-app secret, kept as a
// verified TOTP factor, and identities a social sign-in finds the user by.
export function importExtras(record) {
  let totp = null
  if (record.totp_secret !== undefined) {
    if (typeof record.totp_secret !== 'string') throw new HTTPError(400, 'invalid_totp_secret')
    totp = record.totp_secret.replaceAll(' ', '').toUpperCase().replace(/=+$/, '')
    if (!new RegExp(`^[A-Z2-7]{${limits.importTOTPMinChars},${limits.importTOTPMaxChars}}$`).test(totp)) throw new HTTPError(400, 'invalid_totp_secret')
  }
  const identities = record.identities ?? []
  if (!Array.isArray(identities) || identities.length > limits.importIdentities) throw new HTTPError(400, 'invalid_identities')
  const seen = new Set()
  for (const identity of identities) {
    if (!identity || typeof identity !== 'object' || Object.keys(identity).some(k => !['provider', 'provider_id', 'email'].includes(k))) throw new HTTPError(400, 'invalid_identities')
    if (!importIdentityProviders.includes(identity.provider)) throw new HTTPError(400, 'unsupported_identity_provider')
    if (typeof identity.provider_id !== 'string' || !new RegExp(`^[A-Za-z0-9._:@|-]{1,${limits.importProviderIDChars}}$`).test(identity.provider_id)) throw new HTTPError(400, 'invalid_identities')
    if (identity.email !== undefined && (typeof identity.email !== 'string' || identity.email.length > 320 || !/^[^\s@]+@[^\s@]+$/.test(identity.email))) throw new HTTPError(400, 'invalid_identities')
    const key = `${identity.provider}:${identity.provider_id}`
    if (seen.has(key)) throw new HTTPError(400, 'invalid_identities')
    seen.add(key)
  }
  return { totp, identities: identities.map(({ provider, provider_id: id, email }) => ({ provider, provider_id: id, ...(email ? { email } : {}) })) }
}

// importKeys are the values two records of one batch must not share.
function importKeys(record) {
  return [
    ...(record.email ? [`email:${record.email.toLowerCase()}`] : []),
    ...(record.phone ? [`phone:${record.phone}`] : []),
    ...(record.id ? [`id:${record.id.toLowerCase()}`] : []),
  ]
}

// refusalCode names an address GoTrue already holds for the very user the
// record names (an earlier run imported it) already_imported, when what the
// record brings beside the user is there too; a user an earlier run left
// without it is incomplete_import, to delete and import again.
async function refusalCode(pool, record, code, { pending, extras }) {
  if ((code !== 'email_exists' && code !== 'phone_exists') || !record.id || !pool) return code
  const keys = extras.identities.map(i => `${i.provider}:${i.provider_id}`)
  const { rows: [held] } = await pool.query(`SELECT EXISTS (SELECT 1 FROM gregale_auth.legacy_passwords WHERE user_id = u.id) AS legacy,
      EXISTS (SELECT 1 FROM auth.mfa_factors WHERE user_id = u.id AND factor_type = 'totp') AS totp,
      (SELECT count(*) FROM auth.identities WHERE user_id = u.id AND provider || ':' || provider_id = ANY($2::text[]))::int AS identities
    FROM auth.users u WHERE u.id = $1`, [record.id, keys])
  if (!held) return code
  const complete = (!pending || held.legacy) && (!extras.totp || held.totp) && held.identities === keys.length
  return complete ? 'already_imported' : 'incomplete_import'
}

async function importUsers(admin, users, pool) {
  if (!Array.isArray(users) || users.length === 0 || users.length > limits.importBatch) throw new HTTPError(400, 'invalid_batch')
  let created = 0
  const skipped = []
  // GoTrue checks for an existing email before inserting, so two concurrent
  // creates of one address race; repeats within a batch are skipped here.
  const seen = new Set()
  const records = users.map((user, index) => {
    try {
      const record = importRecord(user)
      const extras = importExtras(user)
      const keys = [...importKeys(record), ...extras.identities.map(i => `identity:${i.provider}:${i.provider_id}`)]
      if (keys.some(key => seen.has(key))) throw new HTTPError(400, 'duplicate_in_batch')
      keys.forEach(key => seen.add(key))
      const legacy = importLegacyPassword(user)
      const pending = legacy !== null || user.password_at_provider === true
      return { index, record, legacy, pending, extras }
    } catch (err) {
      skipped.push({ index, code: err.code })
      return null
    }
  }).filter(Boolean)
  let next = 0
  const worker = async () => {
    while (next < records.length) {
      const { index, record, legacy, pending, extras } = records[next++]
      try {
        const response = await admin('POST', '/admin/users', record)
        if (response.status !== 200 && response.status !== 201) skipped.push({ index, code: await refusalCode(pool, record, goTrueError(response).code, { pending, extras }) })
        else {
          const code = await storeImportExtras(admin, pool, response.data?.id, { legacy, pending }, extras)
          if (code) skipped.push({ index, code })
          else created++
        }
      } catch (err) {
        if (err instanceof HTTPError && err.status === 503) throw err
        skipped.push({ index, code: err instanceof HTTPError ? err.code : 'invalid_record' })
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(4, records.length) }, worker))
  return { created, skipped: skipped.sort((a, b) => a.index - b.index) }
}

// storeImportExtras keeps what a just-created user brought beside the
// GoTrue user, in one transaction: the legacy_passwords row of a user with
// no password of their own (GoTrue's placeholder hash, and a digest when one
// was imported; sql/0029), an authenticator-app
// secret (a verified TOTP factor, which GoTrue then asks for at sign-in) and
// social identities. A user whose extras could not be kept is deleted again,
// so re-running the import creates them whole rather than reporting
// email_exists. It returns null, or the code the user was skipped with:
// identity_exists when a social sign-in already belongs to another user.
async function storeImportExtras(admin, pool, id, { legacy, pending }, { totp, identities }) {
  if (!pending && !totp && identities.length === 0) return null
  let client = null
  try {
    if (!uuid.test(id ?? '')) throw new Error('GoTrue returned no user id')
    client = await pool.connect()
    await client.query('BEGIN')
    if (pending) {
      const marked = await client.query(`INSERT INTO gregale_auth.legacy_passwords (user_id, hasher, digest, placeholder)
        SELECT id, $2, $3, coalesce(encrypted_password, '') FROM auth.users WHERE id = $1`, [id, legacy?.hasher ?? null, legacy?.digest ?? null])
      if (marked.rowCount !== 1) throw new Error('imported user not found')
    }
    if (totp) {
      await client.query(`INSERT INTO auth.mfa_factors (id, user_id, friendly_name, factor_type, status, secret, created_at, updated_at)
        VALUES (gen_random_uuid(), $1, 'Imported authenticator', 'totp', 'verified', $2, now(), now())`, [id, totp])
    }
    for (const identity of identities) {
      await client.query(`INSERT INTO auth.identities (id, user_id, provider, provider_id, identity_data, created_at, updated_at)
        VALUES (gen_random_uuid(), $1, $2, $3, $4::jsonb, now(), now())`, [id, identity.provider, identity.provider_id, JSON.stringify({ sub: identity.provider_id, ...(identity.email ? { email: identity.email } : {}) })])
    }
    await client.query('COMMIT')
    return null
  } catch (err) {
    await client?.query('ROLLBACK').catch(() => {})
    const taken = err?.code === '23505' && err?.constraint === 'identities_provider_id_provider_unique'
    if (!taken) console.error(JSON.stringify({ level: 'error', event: 'import_extras_store_failed', sqlstate: err?.code ?? null }))
    // The user is removed so a fixed re-run creates them whole; when that
    // fails too they stay half-imported, which a re-run would report as
    // email_exists, so it is reported as its own code.
    const removed = uuid.test(id ?? '') && await admin('DELETE', `/admin/users/${id}`).then(r => r.status === 200 || r.status === 404, () => false)
    if (!removed) return 'extras_not_stored'
    return taken ? 'identity_exists' : 'auth_unavailable'
  } finally {
    client?.release()
  }
}

// activity reads GoTrue's audit log (sign-ins, sign-ups, password and
// account changes), newest first, overall or for one user. search matches an
// action exactly or an address in part. Pages carry no total, which would
// count the whole log. GoTrue v2.197.0 leaves the log's IP address empty, so
// none is returned. GoTrue records administrator actions (this API acting
// as service_role) with the zero actor ID and the affected user in traits;
// they are reported against that user, marked as an administrator's.
const administratorID = '00000000-0000-0000-0000-000000000000'
async function activity(query, params) {
  const { page, perPage, search } = pageParams(params)
  const user = params.get('user') ?? ''
  if (user && !uuid.test(user)) throw new HTTPError(400, 'invalid_id')
  const rows = await query(`SELECT id, created_at, payload->>'action' AS action,
      CASE WHEN payload->>'actor_id' = $6 THEN 'administrator' ELSE 'user' END AS actor,
      COALESCE(NULLIF(payload->'traits'->>'user_id', ''), NULLIF(payload->>'actor_id', $6)) AS user_id,
      COALESCE(NULLIF(payload->'traits'->>'user_email', ''), CASE WHEN payload->>'actor_id' = $6 THEN NULL ELSE payload->>'actor_username' END) AS email
    FROM auth.audit_log_entries
    WHERE ($1 = '' OR payload->>'actor_id' = $1 OR payload->'traits'->>'user_id' = $1)
      AND ($2 = '' OR payload->>'action' = $2 OR payload->>'actor_username' ILIKE $3 ESCAPE '\\' OR payload->'traits'->>'user_email' ILIKE $3 ESCAPE '\\')
    ORDER BY created_at DESC, id LIMIT $4 OFFSET $5`, [user, search, likePattern(search), perPage + 1, (page - 1) * perPage, administratorID])
  return { entries: rows.slice(0, perPage), more: rows.length > perPage, page, per_page: perPage }
}

// adminRoute returns [status, body] for one authorized request.
export async function adminRoute({ pool, admin, external, emails = {}, impersonation = null, serviceAccounts = false, keyId = null, testUsers = null, securityLog = null }, method, url, body) {
  const path = url.pathname.replace(/^\/admin\/v1/, '')
  const parts = path.split('/').filter(Boolean)
  if (parts[0] === 'test-sessions' && parts.length === 1 && method === 'POST') {
    const phoneUserId = async phone => (await pool.query('SELECT id FROM auth.users WHERE phone = $1 LIMIT 1', [phone])).rows[0]?.id ?? null
    const session = await createTestSession({ testUsers, admin, phoneUserId }, body)
    securityLog?.record('test_user_signed_in', { userId: session.user?.id ?? null, detail: { method: 'test_session', admin_key: keyId } })
    return [200, session]
  }
  const query = async (sql, args) => (await pool.query(sql, args)).rows
  if (parts[0] === 'sso') return ssoRoute({ query, admin, goTrueError, external }, method, parts, body)
  if (parts[0] === 'oauth') return oauthRoute({ admin, goTrueError }, method, parts, body)
  if (parts[0] === 'emails') return emailRoute({ pool, external, ...emails }, method, parts, body)
  if (parts[0] === 'signups') return signupsRoute({ pool, mailer: emails.mailer, external, app: emails.app, pageParams, likePattern }, method, parts, url, body)
  if (parts[0] === 'service-accounts') {
    if (!serviceAccounts) throw new HTTPError(404, 'service_accounts_disabled')
    // The SQL functions' stable errors become their HTTP statuses.
    const rows = async (sql, args) => { try { return (await pool.query(sql, args)).rows } catch (err) { throw sqlError(err) } }
    return serviceAccountsRoute(rows, method, parts.slice(1), url.searchParams, body)
  }
  if (parts[0] === 'impersonations') {
    if (!impersonation) throw new HTTPError(404, 'impersonation_disabled')
    return impersonationsRoute({ pool }, method, parts, url)
  }
  const user = parts[0] === 'users' && parts[1] && parts[1] !== 'import' && parts[1] !== 'legacy-resets' ? (uuid.test(parts[1]) ? parts[1] : null) : undefined
  if (user === null) throw new HTTPError(400, 'invalid_id')

  if (path === '/users' && method === 'GET') {
    const { page, perPage, search } = pageParams(url.searchParams)
    const qs = new URLSearchParams({ page: String(page), per_page: String(perPage), ...(search ? { filter: search } : {}) })
    const response = await admin('GET', `/admin/users?${qs}`)
    if (response.status !== 200) throw goTrueError(response)
    const total = Number(response.headers['x-total-count'])
    return [200, { users: (response.data?.users ?? []).map(userView), total: Number.isFinite(total) ? total : null, page, per_page: perPage }]
  }
  if (path === '/users/import' && method === 'POST') return [200, await importUsers(admin, body?.users, pool)]
  if (path === '/users/legacy-resets' && method === 'POST') return [200, await legacyResets({ pool, admin, emails, templates: () => loadEmailTemplates(pool) }, body)]
  if (user && parts.length === 2 && method === 'GET') {
    const response = await admin('GET', `/admin/users/${user}`)
    if (response.status !== 200) throw goTrueError(response)
    // holds are the sign-in protection's holds on the user that still refuse.
    const [organizations, [{ sessions }], holds] = await Promise.all([
      query('SELECT o.id, o.slug, o.name, m.role FROM gregale_auth.memberships m JOIN gregale_auth.organizations o ON o.id = m.org_id WHERE m.user_id = $1 ORDER BY o.slug LIMIT 500', [user]),
      query('SELECT count(*)::int AS sessions FROM auth.sessions WHERE user_id = $1 AND (not_after IS NULL OR not_after > now())', [user]),
      activeHolds(query, user),
    ])
    return [200, { user: userView(response.data), organizations, active_sessions: sessions, holds }]
  }
  if (user && parts[2] === 'claims' && parts.length === 3 && method === 'PATCH') {
    const current = await admin('GET', `/admin/users/${user}`)
    if (current.status !== 200) throw goTrueError(current)
    const { patch } = claimsChange(current.data?.app_metadata, body)
    const response = await admin('PUT', `/admin/users/${user}`, { app_metadata: patch })
    if (response.status !== 200) throw goTrueError(response)
    return [200, { claims: customClaims(response.data?.app_metadata) }]
  }
  if (user && parts[2] === 'impersonate' && parts.length === 3 && method === 'POST') {
    if (!impersonation) throw new HTTPError(404, 'impersonation_disabled')
    return startImpersonation({ pool, admin, goTrueError, siteURL: impersonation.siteURL, keyId }, user, body)
  }
  if (user && parts[2] === 'sign-out' && parts.length === 3 && method === 'POST') {
    // GoTrue has no admin sign-out; deleting sessions ends their refresh
    // tokens, and every authorize() check fails from the next request.
    const { rowCount } = await pool.query('DELETE FROM auth.sessions WHERE user_id = $1', [user])
    return [200, { sessions_ended: rowCount }]
  }
  // release-holds clears every budget holding the user (securitylog.mjs).
  if (user && parts[2] === 'release-holds' && parts.length === 3 && method === 'POST') {
    return [200, await releaseHolds(query, user.toLowerCase(), keyId)]
  }
  if (user && parts[2] === 'ban' && parts.length === 3 && method === 'POST') {
    const duration = body?.duration
    if (typeof duration !== 'string' || !/^([1-9]\d{0,5}h|none)$/.test(duration)) throw new HTTPError(400, 'invalid_duration')
    const response = await admin('PUT', `/admin/users/${user}`, { ban_duration: duration })
    if (response.status !== 200) throw goTrueError(response)
    // A ban stops refresh; ending sessions also stops checks at once.
    if (duration !== 'none') await pool.query('DELETE FROM auth.sessions WHERE user_id = $1', [user])
    return [200, { user: userView(response.data) }]
  }
  if (user && parts.length === 2 && method === 'DELETE') return deleteUser({ pool, admin }, user)
  if (path === '/activity' && method === 'GET') return [200, await activity(query, url.searchParams)]
  if (path === '/security-events' && method === 'GET') return [200, await securityEvents(query, url.searchParams)]
  if (path === '/orgs' && method === 'GET') {
    const { page, perPage, search } = pageParams(url.searchParams)
    const rows = await query(`SELECT o.id, o.slug, o.name, o.created_at, o.mfa_required, (SELECT count(*)::int FROM gregale_auth.memberships m WHERE m.org_id = o.id) AS members, count(*) OVER ()::int AS total
      FROM gregale_auth.organizations o WHERE $1 = '' OR o.slug ILIKE $2 ESCAPE '\\' OR o.name ILIKE $2 ESCAPE '\\'
      ORDER BY o.created_at DESC, o.id LIMIT $3 OFFSET $4`, [search, likePattern(search), perPage, (page - 1) * perPage])
    return [200, { organizations: rows.map(({ total, ...org }) => org), total: rows[0]?.total ?? 0, page, per_page: perPage }]
  }
  if (path === '/orgs/import' && method === 'POST') return [200, await importOrgs(pool, body?.organizations)]
  if (parts[0] === 'orgs' && parts.length === 3 && parts[2] === 'notify' && method === 'POST') return notifyOrg({ pool, ...emails }, parts[1], body)
  if (parts[0] === 'orgs' && parts.length === 3 && parts[2] === 'audit-log' && method === 'GET') {
    if (!uuid.test(parts[1])) throw new HTTPError(400, 'invalid_id')
    const { at, id, limit } = auditPage(url.searchParams)
    return auditReply(await query(`SELECT ${auditColumns} FROM gregale_auth.org_audit_feed($1, $2, $3, $4)`, [parts[1], at, id, limit]), limit)
  }
  if (parts[0] === 'orgs' && parts.length === 2 && method === 'GET') {
    if (!uuid.test(parts[1])) throw new HTTPError(400, 'invalid_id')
    const [org] = await query('SELECT id, slug, name, created_at, mfa_required FROM gregale_auth.organizations WHERE id = $1', [parts[1]])
    if (!org) throw new HTTPError(404, 'not_found')
    const [members, invitations, domains] = await Promise.all([
      query(`SELECT m.user_id, u.email, m.role, m.created_at, ${hasFactorSQL('m.user_id')} AS mfa_enabled
        FROM gregale_auth.memberships m JOIN auth.users u ON u.id = m.user_id WHERE m.org_id = $1 ORDER BY m.created_at LIMIT 500`, [org.id]),
      query('SELECT id, email, role, expires_at, created_at FROM gregale_auth.invitations WHERE org_id = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now() ORDER BY created_at DESC LIMIT 500', [org.id]),
      // Its email domains, and whether people at each join (sql/0017).
      query('SELECT domain, verified_at, join_mode, join_role FROM gregale_auth.org_domains WHERE org_id = $1 ORDER BY domain', [org.id]),
    ])
    return [200, { organization: org, members, invitations, domains: domains.map(d => ({ domain: d.domain, verified: d.verified_at !== null, join: { mode: d.join_mode, role: d.join_role } })) }]
  }
  // The application's operator may change an organization's second-factor
  // requirement (sql/0016) without being a member, for example to restore
  // access after its owners lost their factors.
  if (parts[0] === 'orgs' && parts.length === 2 && method === 'PATCH') {
    if (!uuid.test(parts[1])) throw new HTTPError(400, 'invalid_id')
    if (typeof body?.mfa_required !== 'boolean') throw new HTTPError(400, 'invalid_mfa_required')
    const [org] = await query('UPDATE gregale_auth.organizations SET mfa_required = $2 WHERE id = $1 RETURNING id, slug, name, created_at, mfa_required', [parts[1], body.mfa_required])
    if (!org) throw new HTTPError(404, 'not_found')
    return [200, { organization: org }]
  }
  throw new HTTPError(404, 'not_found')
}

// createAdminHandler serves /admin/v1. Without a key it does not exist.
export function createAdminHandler({ pool, admin, keys, origins = [], external, emails = {}, impersonation = null, serviceAccounts = false, testUsers = null, securityLog = null, now = Date.now }) {
  const allowed = new Set(origins)
  return async (req, res) => {
    const headers = { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' }
    const origin = req.headers.origin
    if (origin && allowed.has(origin)) Object.assign(headers, { 'Access-Control-Allow-Origin': origin, Vary: 'Origin' })
    const reply = (status, payload) => { res.writeHead(status, headers); res.end(payload === undefined ? undefined : JSON.stringify(payload)) }
    if (keys.length === 0) { req.resume(); return reply(404, { status: 404, code: 'not_found' }) }
    if (req.method === 'OPTIONS') {
      if (!origin || !allowed.has(origin)) return reply(403, { status: 403, code: 'origin_not_allowed' })
      res.writeHead(204, { ...headers, 'Access-Control-Allow-Methods': 'GET,POST,PATCH,DELETE,OPTIONS', 'Access-Control-Allow-Headers': 'Authorization,Content-Type', 'Access-Control-Max-Age': '600' })
      return res.end()
    }
    try {
      const key = keyMatches(keys, req.headers.authorization)
      if (!key) { req.resume(); throw new HTTPError(401, 'invalid_admin_key') }
      if (key.expiresAt !== null && key.expiresAt <= now()) { req.resume(); throw new HTTPError(401, 'admin_key_expired') }
      const url = new URL(req.url, 'http://admin.invalid')
      if (!keyAllows(key, requiredScope(req.method, url.pathname.replace(/^\/admin\/v1/, '').split('/').filter(Boolean)))) { req.resume(); throw new HTTPError(403, 'admin_key_scope') }
      const keyId = key.id
      const body = await readJSON(req, limits.adminBodyBytes)
      const [status, payload] = await adminRoute({ pool, admin, external, emails, impersonation, serviceAccounts, keyId, testUsers, securityLog }, req.method, url, body)
      reply(status, payload)
    } catch (err) {
      const failure = err instanceof HTTPError ? err : new HTTPError(500, 'internal_error')
      if (failure.status >= 500) console.error(JSON.stringify({ level: 'error', event: 'admin_failed', code: failure.code, sqlstate: err?.code ?? null }))
      if (res.headersSent) return res.destroy()
      reply(failure.status, { status: failure.status, code: failure.code })
    }
  }
}
