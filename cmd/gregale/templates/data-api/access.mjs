import { createHash, timingSafeEqual } from 'node:crypto'
import { isIP } from 'node:net'
import pg from 'pg'
import { limits, relationPart, UnsafeConfiguration } from './config.mjs'
import { runtimeFailure } from './logging.mjs'

// Access kinds are gateway-owned claims (ADR 20261018170742). Every kind uses the
// binding login as its SQL role; PostgreSQL policies decide which rows match.
export const accessKinds = Object.freeze(['user', 'anonymous', 'server'])

export const serverKeyShape = /^gdsk_[A-Za-z0-9_-]{43}$/

// normalizeCredentials maps the headers supabase-js and other Supabase
// clients send onto the gateway's one credential, Authorization
// (ADR-20261208120000). The publishable key stands for "no credentials", so
// it is removed; any other apikey without a bearer token becomes the bearer
// token, as Supabase's gateway treats it, so an unknown key is refused like
// any unknown token and is never downgraded to anonymous access. A bearer
// token always wins over an apikey.
export function normalizeCredentials(req, publishableKey) {
  const apikey = req.headers.apikey
  delete req.headers.apikey
  if (typeof apikey === 'string' && apikey !== '' && apikey !== publishableKey && req.headers.authorization === undefined) req.headers.authorization = `Bearer ${apikey}`
  if (publishableKey && req.headers.authorization?.match(/^Bearer ([^\s]+)$/i)?.[1] === publishableKey) delete req.headers.authorization
}

// normalizeProfile lets Supabase clients, which name the "public" schema on
// every request, reach the default schema when "public" is not exposed
// (ADR-20261208120000). Any other unexposed schema still fails in PostgREST.
export function normalizeProfile(req, schemas) {
  if (schemas.includes('public')) return
  for (const name of ['accept-profile', 'content-profile']) if (req.headers[name] === 'public') delete req.headers[name]
}

// Returns the matching slot without short-circuiting on the first comparison.
export function matchServerKey(slots, token) {
  if (!slots || typeof token !== 'string' || !serverKeyShape.test(token)) return null
  const digest = createHash('sha256').update(token).digest()
  let matched = null
  for (const entry of slots) if (timingSafeEqual(digest, entry.hash) && matched === null) matched = entry.slot
  return matched
}

// Permissions narrow one server-key slot before admission; RLS still applies
// to whatever they allow. Read-only keys call only explicitly listed RPCs,
// because a function may write. Keys with allowlists cannot read the full
// OpenAPI catalog; the fingerprint-only serving contract stays readable.
export function serverKeyAllows(req, permissions, config, rpc) {
  if (!permissions) return true
  if ((req.headers['x-gregale-subject'] !== undefined || req.headers['x-gregale-tenant'] !== undefined) && !permissions.subjects) return false
  let url
  try { url = new URL(req.url, 'http://127.0.0.1') } catch { return false }
  if (url.pathname === '/__gregale/schema') return true
  if (['/openapi.json', '/openapi-3.1.json'].includes(url.pathname)) return !permissions.relations && !permissions.rpcs
  const listed = (list, schema, name) => list.some(entry => entry.schema === schema && entry.name === name)
  if (rpc) {
    if (permissions.rpcs) return listed(permissions.rpcs, rpc.schema, rpc.name)
    return permissions.access === 'write'
  }
  const read = ['GET', 'HEAD'].includes(req.method)
  if (!read && permissions.access !== 'write') return false
  if (!permissions.relations) return true
  const schema = req.headers[read ? 'accept-profile' : 'content-profile'] ?? config.schemas[0]
  let relation
  try { relation = decodeURIComponent(url.pathname.slice('/rest/v1/'.length)) } catch { return false }
  if (!listed(permissions.relations, schema, relation)) return false
  const selects = url.searchParams.getAll('select')
  if (selects.length > 1) return false
  const embedded = selects.length ? selectEmbeddings(selects[0]) : []
  return embedded !== null && embedded.every(name => listed(permissions.relations, schema, name))
}

// A trusted backend may act for one application subject. Values are opaque.
export function serverSubject(value) {
  if (value === undefined) return { subject: null }
  if (typeof value !== 'string' || !value || Buffer.byteLength(value) > limits.serverKeySubjectMaxBytes || /[\u0000-\u001f\u007f]/.test(value)) return { invalid: true }
  return { subject: value }
}

// The customer a trusted backend acts for, which becomes the gregale_server_tenant
// claim (ADR-20270101112429). Only a server key may name one. Node reads header
// bytes as Latin-1; the name is UTF-8, as documents store it.
export function serverTenant(value) {
  const named = serverSubject(utf8Header(value))
  return named.invalid ? named : { tenant: named.subject }
}

// utf8Header reads a header's bytes as UTF-8; an empty string, which no name
// may be, stands for bytes that are not. A subject is read this way only
// beside a tenant: alone it keeps the claim value deployed applications store.
export function utf8Header(value) {
  if (typeof value !== 'string') return value
  const bytes = Buffer.from(value, 'latin1'), text = bytes.toString('utf8')
  return Buffer.from(text).equals(bytes) ? text : ''
}

// A listed MCP agent's name (ADR-20261205134954), which becomes the
// gregale_agent claim. Only a server key may name one.
export function serverAgent(value) {
  if (value === undefined) return { agent: null }
  if (typeof value !== 'string' || !/^[a-z][a-z0-9-]{0,62}$/.test(value)) return { invalid: true }
  return { agent: value }
}

const aggregateFunctions = new Set(['sum', 'avg', 'min', 'max', 'count'])

// Lists every relation a PostgREST select parameter embeds. Returns null for
// syntax this conservative reader cannot classify; callers must then reject.
export function selectEmbeddings(select) {
  if (typeof select !== 'string' || select.length > 4096 || select.includes('"')) return null
  const embedded = []
  let depth = 0, start = 0
  for (let i = 0; i < select.length; i++) {
    const char = select[i]
    if (char === ',') start = i + 1
    else if (char === ')') {
      if (--depth < 0) return null
      start = i + 1
    } else if (char === '(') {
      depth++
      let token = select.slice(start, i).trim()
      start = i + 1
      // An alias precedes a single colon; casts use a double colon after ')'.
      const alias = /^([A-Za-z_][A-Za-z0-9_]*):(?!:)(.*)$/.exec(token)
      if (alias) token = alias[2]
      if (token.startsWith('...')) token = token.slice(3)
      const column = /^([A-Za-z_][A-Za-z0-9_]*)\.([a-z]+)$/.exec(token)
      if (column) {
        if (!aggregateFunctions.has(column[2]) || select[i + 1] !== ')') return null
        continue
      }
      if (token === 'count' && select[i + 1] === ')') continue
      const relation = token.split('!')[0]
      if (!relationPart.test(relation) || token.split('!').slice(1).some(hint => !relationPart.test(hint))) return null
      embedded.push(relation)
    }
  }
  return depth === 0 ? embedded : null
}

// Decides whether a request without Authorization may run anonymously. Unlisted
// targets answer like any missing token; unlisted embeddings are a policy denial.
export function publicReadTarget(req, config) {
  if (!config.publicRead || !['GET', 'HEAD'].includes(req.method)) return { code: 'token_required' }
  let url
  try { url = new URL(req.url, 'http://127.0.0.1') } catch { return { code: 'token_required' } }
  if (!url.pathname.startsWith('/rest/v1/')) return { code: 'token_required' }
  let relation
  try { relation = decodeURIComponent(url.pathname.slice('/rest/v1/'.length)) } catch { return { code: 'token_required' } }
  const schema = req.headers['accept-profile'] ?? config.schemas[0]
  const listed = name => config.publicRead.some(entry => entry.schema === schema && entry.relation === name)
  if (!relationPart.test(relation) || !listed(relation)) return { code: 'token_required' }
  const selects = url.searchParams.getAll('select')
  if (selects.length > 1) return { code: 'public_read_not_allowed' }
  const embedded = selects.length ? selectEmbeddings(selects[0]) : []
  if (!embedded || embedded.some(name => !listed(name))) return { code: 'public_read_not_allowed' }
  // A listed relation that is no longer row-secured is closed until the owner
  // restores RLS (the gate rereads the catalog; amendment 1).
  if ([relation, ...embedded].some(name => config.unsafePublicRead?.has(`${schema}.${name}`))) return { code: 'data_api_public_read_unsafe' }
  return { schema, relation, embedded }
}

export function publicRpcListed(config, rpc) {
  return Boolean(rpc && config.publicRpc?.some(entry => entry.schema === rpc.schema && entry.name === rpc.name))
}

// Anonymous RPCs are listed functions called by GET or HEAD, which PostgREST
// runs in a read-only transaction; a STABLE function can still call a VOLATILE
// one, so the transaction, not volatility, stops writes. Embedded relations
// must be publicly readable.
export function publicRpcTarget(req, config, rpc) {
  if (!publicRpcListed(config, rpc)) return { code: 'token_required' }
  if (!['GET', 'HEAD'].includes(req.method)) return { code: 'public_rpc_requires_get' }
  let url
  try { url = new URL(req.url, 'http://127.0.0.1') } catch { return { code: 'token_required' } }
  const selects = url.searchParams.getAll('select')
  if (selects.length > 1) return { code: 'public_read_not_allowed' }
  const embedded = selects.length ? selectEmbeddings(selects[0]) : []
  const readable = name => config.publicRead?.some(entry => entry.schema === rpc.schema && entry.relation === name)
  if (!embedded || !embedded.every(readable)) return { code: 'public_read_not_allowed' }
  if (config.unsafePublicRpc?.has(`${rpc.schema}.${rpc.name}`)) return { code: 'data_api_public_rpc_unsafe' }
  if (embedded.some(name => config.unsafePublicRead?.has(`${rpc.schema}.${name}`))) return { code: 'data_api_public_read_unsafe' }
  return { schema: rpc.schema, rpc: rpc.name, embedded }
}

const jsonMediaRange = /^\s*(application\/json|\*\/\*)\s*$/i

// The gateway partitions full JSON responses by URL, Accept and profile.
export function publicReadCache(req, config, target) {
  if (!config.publicReadMaxAge || !(target?.relation || target?.rpc) || target.schema !== config.schemas[0]) return null
  const h = req.headers
  if (h.range !== undefined || h['range-unit'] !== undefined || h.prefer !== undefined || h.cookie !== undefined) return null
  if (h['accept-profile'] !== undefined && h['accept-profile'] !== config.schemas[0]) return null
  if (h.accept !== undefined && !jsonMediaRange.test(h.accept)) return null
  // Tags let owners purge one relation or function; every relation in the body
  // must be tagged. A function's own reads are not known, so its tag is separate.
  const own = target.rpc ? `data-api-rpc:${target.schema}.${target.rpc}` : `data-api:${target.schema}.${target.relation}`
  const tags = ['data-api', ...new Set([own, ...target.embedded.map(name => `data-api:${target.schema}.${name}`)])]
  if (tags.length > limits.cacheTagsMax || tags.some(tag => Buffer.byteLength(tag) > limits.cacheTagMaxBytes)) return null
  return Object.freeze({ cacheControl: `public, max-age=${config.publicReadMaxAge}`, tags: tags.join(', ') })
}

function expandIPv6(value) {
  const [head, tail = ''] = value.split('::')
  const parse = part => part ? part.split(':') : []
  const left = parse(head), right = parse(tail)
  const groups = value.includes('::') ? [...left, ...Array(8 - left.length - right.length).fill('0'), ...right] : left
  return groups.map(group => parseInt(group, 16))
}

// The edge stamps one trusted client address (x-faas-client-ip). IPv6 clients
// are grouped by /64 so address rotation inside one allocation shares a
// bucket, and by /48 when coarse: once the anonymous table is nearly full, so
// rotating through a /48 cannot fill it and lock other visitors out.
export function clientKey(req, coarse = false) {
  const value = req.headers['x-faas-client-ip']
  if (typeof value !== 'string') return 'unknown'
  const mapped = /^::ffff:(\d+\.\d+\.\d+\.\d+)$/i.exec(value)
  if (mapped) return mapped[1]
  const version = isIP(value)
  if (version === 4) return value
  if (version !== 6 || value.includes('.')) return 'unknown'
  const prefix = coarse ? 3 : 4
  return expandIPv6(value.toLowerCase()).slice(0, prefix).map(group => group.toString(16)).join(':') + `::/${prefix * 16}`
}

// anonymousClient is a visitor's budget key in the rate and concurrency
// tables: coarse once either table tracks anonymousCoarseSubjects subjects.
export function anonymousClient(req, ...tables) {
  const coarse = tables.some(table => (table?.tracked ?? 0) >= limits.anonymousCoarseSubjects)
  return ['anonymous', clientKey(req, coarse)]
}

const publicRelationsQuery = `SELECT t.schema, t.relation, c.relkind AS kind, c.relrowsecurity AS rls,
 COALESCE((SELECT lower(o.option_value) FROM pg_options_to_table(c.reloptions) o WHERE o.option_name='security_invoker'),'') AS invoker
 FROM unnest($1::text[],$2::text[]) AS t(schema,relation)
 LEFT JOIN pg_namespace n ON n.nspname=t.schema
 LEFT JOIN pg_class c ON c.relnamespace=n.oid AND c.relname=t.relation`

// PostgreSQL owns row decisions for RLS-enabled tables and security-invoker
// views. Policies themselves stay the owner's responsibility.
export function rowSecured(row) {
  return ['r', 'p'].includes(row.kind) && row.rls === true || row.kind === 'v' && ['true', 'on', 'yes', '1'].includes(row.invoker)
}

// Public reads require a row-secured relation for every listed relation.
export function unsafePublicRelations(rows) {
  return rows.filter(row => !rowSecured(row)).map(row => `${row.schema}.${row.relation}`)
}

// Knowledge base tables answer 404 for every caller: their rows name other
// readers, and their functions return what a caller should see.
export const isKnowledgeTable = name => name.startsWith('gregale_kb_')

// A server key's embedded selects are not checked against a list, so a select
// that names a knowledge base table anywhere is refused.
export function namesKnowledgeTable(url) {
  const at = url.indexOf('?')
  return at >= 0 && new URLSearchParams(url.slice(at)).getAll('select').some(select => select.includes('gregale_kb_'))
}

const servingRelationsQuery = `SELECT n.nspname AS schema, c.relname AS relation, c.relkind AS kind, c.relrowsecurity AS rls,
 COALESCE((SELECT lower(o.option_value) FROM pg_options_to_table(c.reloptions) o WHERE o.option_name='security_invoker'),'') AS invoker
 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname=ANY($1::text[]) AND c.relkind IN ('r','p','v','m','f') AND c.relname !~ '^gregale_kb_'
 ORDER BY 1,2 LIMIT ${limits.relations + 1}`

// The exposed relations and whether each is row-secured, read at boot with the
// rest of the serving contract (ADR 20261026140223).
export async function loadRowSecurity(connection, schemas) {
  const client = new pg.Client({ connectionString: connection, statement_timeout: limits.queryMs, connectionTimeoutMillis: limits.queryMs })
  await client.connect()
  try {
    const { rows } = await client.query(servingRelationsQuery, [schemas])
    if (rows.length > limits.relations) throw new Error('Too many exposed relations')
    return new Map(rows.map(row => [`${row.schema}.${row.relation}`, rowSecured(row)]))
  } finally { await client.end() }
}

// readAccessSafety reads the catalog state the access gate decides on: which
// exposed relations are row-secured, and which public relations and public
// RPCs are unsafe now (ADR 20261026140223 amendment 1).
export async function readAccessSafety(connection, config) {
  const client = new pg.Client({ connectionString: connection, statement_timeout: limits.queryMs, connectionTimeoutMillis: limits.queryMs })
  await client.connect()
  try {
    const { rows } = await client.query(servingRelationsQuery, [config.schemas])
    if (rows.length > limits.relations) throw new Error('Too many exposed relations')
    const safety = { rowSecurity: new Map(rows.map(row => [`${row.schema}.${row.relation}`, rowSecured(row)])), unsafePublicRead: new Set(), unsafePublicRpc: new Set() }
    if (config.publicRead) {
      const read = await client.query(publicRelationsQuery, [config.publicRead.map(r => r.schema), config.publicRead.map(r => r.relation)])
      safety.unsafePublicRead = new Set(unsafePublicRelations(read.rows))
    }
    if (config.publicRpc) {
      const rpc = await client.query(publicFunctionsQuery, [config.publicRpc.map(f => f.schema), config.publicRpc.map(f => f.name)])
      safety.unsafePublicRpc = new Set(unsafePublicFunctions(config.publicRpc, rpc.rows, config.functions ?? []))
    }
    return safety
  } finally { await client.end() }
}

// createAccessSafety keeps the access gate current while the API serves. The
// boot contract is read once and every wake restores it, while owners keep
// migrating: a table whose RLS was disabled, or dropped and recreated without
// it, a public relation or function made unsafe, would stay reachable until
// the next refresh. The gate is reread at most every accessRecheckMs while
// requests arrive, and after each restore before the API serves again. Only
// successful reads renew the safety lease. An expired or unknown lease holds
// data requests within their deadline and fails closed if the reread fails.
export function createAccessSafety(config, { read = readAccessSafety, monotonic = () => performance.now() } = {}) {
  let checkedAt = monotonic(), attemptedAt = -Infinity, running = null, required = false, generation = 0
  const apply = safety => {
    config.rowSecurity = safety.rowSecurity
    config.unsafePublicRead = safety.unsafePublicRead
    config.unsafePublicRpc = safety.unsafePublicRpc
  }
  const refresh = () => {
    if (running) return running
    const epoch = generation
    attemptedAt = monotonic()
    required = true
    const work = Promise.resolve().then(() => read(config.connection, config)).then(safety => {
      if (epoch !== generation) return false
      apply(safety)
      checkedAt = monotonic()
      required = false
      return true
    }, () => { runtimeFailure('data_api_access_recheck_unavailable'); return false })
      .finally(() => { if (running === work) running = null })
    running = work
    return running
  }
  const due = () => required || monotonic() - checkedAt >= limits.accessRecheckMs
  const retry = () => monotonic() - attemptedAt >= Math.min(limits.accessRecheckMs, limits.healthProbeMs)
  return Object.freeze({
    maybeRefresh: () => { if (due() && retry()) void refresh() },
    restored: () => {
      generation++
      running = null
      required = true
      void refresh()
    },
    ready: async waitMs => {
      if (!due()) return true
      if (!running && retry()) void refresh()
      if (!running || waitMs <= 0) return false
      let timer
      const expired = new Promise(resolve => { timer = setTimeout(() => resolve(false), Math.max(0, waitMs)); timer.unref?.() })
      try { return await Promise.race([running, expired]) } finally { clearTimeout(timer) }
    },
    refresh,
  })
}

// Signed-in requests reach only row-secured relations, or ones the owner lists
// in DATA_API_ALLOW_WITHOUT_RLS, as their target, embeddings and computed
// relationship targets. A relation the boot contract does not know is not
// served until a refresh. Returns the refusal, or null.
export function rowSecurityDenial(req, config, rpc) {
  const secured = config.rowSecurity
  if (!secured) return null
  let url
  try { url = new URL(req.url, 'http://127.0.0.1') } catch { return { status: 400, code: 'invalid_path' } }
  // /openapi.json and /__gregale/schema describe the contract; they read no rows.
  if (!url.pathname.startsWith('/rest/v1/')) return null
  const schema = rpc ? rpc.schema : req.headers[['GET', 'HEAD'].includes(req.method) ? 'accept-profile' : 'content-profile'] ?? config.schemas[0]
  const exempt = name => config.allowWithoutRLS?.some(entry => entry.schema === schema && entry.relation === name) ?? false
  const check = name => {
    const state = secured.get(`${schema}.${name}`)
    if (state === undefined) return { status: 404, code: 'not_found' }
    return state || exempt(name) ? null : { status: 403, code: 'rls_required' }
  }
  if (!rpc) {
    let relation
    try { relation = decodeURIComponent(url.pathname.slice('/rest/v1/'.length)) } catch { return { status: 400, code: 'invalid_path' } }
    // The bare /rest/v1/ root describes the schema; it reads no rows.
    const denial = relation ? check(relation) : null
    if (denial) return denial
  }
  for (const select of url.searchParams.getAll('select')) {
    const embedded = selectEmbeddings(select)
    if (!embedded) {
      // Select syntax this reader cannot classify is refused only where an
      // unprotected relation could be embedded.
      for (const [key, state] of secured) {
        if (!state && key.startsWith(`${schema}.`) && !exempt(key.slice(schema.length + 1))) return { status: 403, code: 'rls_required' }
      }
      continue
    }
    for (const name of embedded) {
      const computed = config.functions?.find(f => f.schema === schema && f.name === name && f.setof?.from)
      const denial = check(computed ? computed.setof.to : name)
      if (denial) return denial
    }
  }
  return null
}

const publicFunctionsQuery = `SELECT t.schema, t.name, p.provolatile AS volatility, p.prosecdef AS definer
 FROM unnest($1::text[],$2::text[]) AS t(schema,name)
 LEFT JOIN pg_namespace n ON n.nspname=t.schema
 LEFT JOIN pg_proc p ON p.pronamespace=n.oid AND p.proname=t.name`

// Public RPCs must be in the serving contract (annotated, one overload,
// security invoker) and declared STABLE or IMMUTABLE, so their intent is to
// read; the read-only transaction enforces it.
export function unsafePublicFunctions(entries, rows, approved) {
  const unsafe = []
  for (const entry of entries) {
    const found = rows.filter(row => row.schema === entry.schema && row.name === entry.name && row.volatility !== null)
    const callable = approved.some(f => f.schema === entry.schema && f.name === entry.name)
    if (!callable || found.length !== 1 || !['s', 'i'].includes(found[0].volatility) || found[0].definer !== false) unsafe.push(`${entry.schema}.${entry.name}`)
  }
  return unsafe
}

export async function checkPublicFunctions(connection, entries, approved) {
  const client = new pg.Client({ connectionString: connection, statement_timeout: limits.queryMs, connectionTimeoutMillis: limits.queryMs })
  await client.connect()
  try {
    const { rows } = await client.query(publicFunctionsQuery, [entries.map(f => f.schema), entries.map(f => f.name)])
    const unsafe = unsafePublicFunctions(entries, rows, approved)
    if (unsafe.length) throw new UnsafeConfiguration(`Public RPCs require approved STABLE or IMMUTABLE functions: ${unsafe.join(', ')}`)
  } finally { await client.end() }
}

export async function checkPublicRelations(connection, relations) {
  const client = new pg.Client({ connectionString: connection, statement_timeout: limits.queryMs, connectionTimeoutMillis: limits.queryMs })
  await client.connect()
  try {
    const { rows } = await client.query(publicRelationsQuery, [relations.map(r => r.schema), relations.map(r => r.relation)])
    const unsafe = unsafePublicRelations(rows)
    if (unsafe.length) throw new UnsafeConfiguration(`Public reads require RLS tables or security-invoker views: ${unsafe.join(', ')}`)
  } finally { await client.end() }
}
