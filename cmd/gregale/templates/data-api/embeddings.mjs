import http from 'node:http'
import { createHash, randomUUID } from 'node:crypto'
import pg from 'pg'
import { SignJWT } from 'jose'
import { limits, sqlDeadlineExpiry, UnsafeConfiguration } from './config.mjs'
import { runtimeFailure } from './logging.mjs'

// Embeddings (ADR-20261129170000). `data-api search add --embed-with` adds
// triggers that queue rows whose source text changed in
// <schema>.gregale_embed_jobs. The embedder claims queued rows through
// PostgREST, embeds their text with the AI gateway (the app's bound AI
// integration) and stores the vectors. Search functions also take query
// text: the gateway embeds it per call and hands the vector to SQL in a
// header bound to the text's hash (embeddings.sql, gregale_embed_query).

export const embedJobsTable = 'gregale_embed_jobs'
export const embedTargetsTable = 'gregale_embed_targets'
// The embedder's tables, never part of the API.
export const embedTables = Object.freeze([embedJobsTable, embedTargetsTable])
// The header carrying a query's vector to SQL. The gateway forwards only
// the headers it names, so a client cannot set it.
export const queryEmbeddingHeader = 'x-gregale-query-embedding'

const model = /^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$/
const identifier = /^[a-z_][a-z0-9_]{0,62}$/
const failureCode = /^[a-z0-9_]{1,64}$/

const installedQuery = `SELECT count(*)::int AS tables,
 bool_and(c.relrowsecurity) AS rls,
 (SELECT count(*) FROM pg_proc p WHERE p.pronamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1)
   AND p.proname IN ('gregale_embed_claim','gregale_embed_source','gregale_embed_store','gregale_embed_settle','gregale_embed_status')
   AND has_function_privilege(current_user, p.oid, 'EXECUTE'))::int AS functions
 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = ANY ($2::text[]) AND c.relkind = 'r'`

// checkEmbeddings reports whether the schema has the embedding queue: false
// when no table was ever embedded, true when it is complete. A partial or
// unprotected installation is refused.
export async function checkEmbeddings(connection, schema) {
  const client = new pg.Client({ connectionString: connection, statement_timeout: limits.queryMs, connectionTimeoutMillis: limits.queryMs })
  await client.connect()
  try {
    const { rows: [row] } = await client.query(installedQuery, [schema, embedTables])
    if (!row || row.tables === 0) return false
    if (row.tables !== embedTables.length || row.rls !== true || row.functions !== 5) throw new UnsafeConfiguration('the embedding queue is incomplete or unprotected; run gregale data-api search add again')
    return true
  } finally { await client.end() }
}

// vectorHeader is a query vector as the header gregale_embed_query reads:
// the SHA-256 of model and text, then the values. Nine significant digits
// keep the order of matches and the header small.
export function vectorHeader(name, text, vector) {
  return `${queryKey(name, text)}:${vector.map(value => String(Number(value.toPrecision(9)))).join(',')}`
}

export function queryKey(name, text) {
  return createHash('sha256').update(`${name}\n${text}`, 'utf8').digest('hex')
}

// validVector accepts a vector of the expected length of finite numbers.
function validVector(vector, dimensions) {
  return Array.isArray(vector) && vector.length === dimensions && vector.every(value => typeof value === 'number' && Number.isFinite(value))
}

// EmbeddingError carries the problem a search answers with.
export class EmbeddingError extends Error {
  constructor(status, code, retryable) { super(code); this.status = status; this.code = code; this.retryable = retryable }
}

// embed calls the gateway's OpenAI-format embeddings endpoint. Models that
// can shorten their vectors (text-embedding-3) are asked for the column's
// length; any other model must already return it. Calls are tagged with the
// table, so `data-api search costs` reads each table's usage from the AI
// gateway's tag usage (ADR-20261130140000).
export function embedTags(kind, target) {
  const table = identifier.test(target?.table ?? '') ? `,data_api_table=${target.table}` : ''
  return `feature=data-api-${kind}${table}`
}

export async function embed(settings, target, inputs, { fetchImpl = fetch, signal, kind }) {
  let response
  try {
    response = await fetchImpl(settings.endpoint, { method: 'POST', redirect: 'error', signal,
      headers: { 'content-type': 'application/json', authorization: 'Bearer gregale-managed', 'x-gregale-ai-tags': embedTags(kind, target) },
      body: JSON.stringify({ model: target.model, input: inputs, encoding_format: 'float', ...(target.model.startsWith('text-embedding-3') ? { dimensions: target.dimensions } : {}) }) })
  } catch { throw new EmbeddingError(503, 'data_api_embeddings_unreachable', true) }
  const reader = response.body?.getReader()
  const chunks = []
  let bytes = 0
  for (;;) {
    const chunk = reader ? await reader.read() : { done: true }
    if (chunk.done) break
    bytes += chunk.value.length
    if (bytes > limits.embedResponseBytes) { await reader.cancel(); throw new EmbeddingError(502, 'data_api_embeddings_response_too_large', false) }
    chunks.push(chunk.value)
  }
  let json = null
  try { json = JSON.parse(Buffer.concat(chunks).toString('utf8')) } catch { /* status decides */ }
  if (!response.ok) {
    const code = json?.code ?? json?.error?.code
    const retryable = response.status === 429 || response.status >= 500
    throw new EmbeddingError(retryable ? 503 : 502, typeof code === 'string' && failureCode.test(code) ? code : `embedding_refused_${response.status}`, retryable)
  }
  const data = Array.isArray(json?.data) ? json.data : []
  const vectors = new Array(inputs.length)
  for (const item of data) if (Number.isInteger(item?.index) && item.index >= 0 && item.index < inputs.length) vectors[item.index] = item.embedding
  if (!vectors.every(vector => validVector(vector, target.dimensions))) throw new EmbeddingError(502, 'embedding_dimensions_mismatch', false)
  return vectors
}

// Progress reports ride on usage reporting's workload identity
// (ADR-20261129170000).
const reportingFor = config => config.usage ? { endpoint: new URL('/v1/runtime/data-api/embedding-status', config.usage.endpoint).href, identity: config.usage.identity } : null

// postReport sends one report and answers the platform's status, or 0 when
// it was not sent. It never logs tokens or platform errors.
async function postReport(reporting, fetchImpl, signature) {
  try {
    const signal = AbortSignal.timeout(limits.changeEventsPublishMs)
    const identity = await fetchImpl(reporting.identity, { signal, redirect: 'error' })
    if (!identity.ok) { await identity.body?.cancel(); return 0 }
    const token = await identity.json()
    if (token?.token_type !== 'Bearer' || typeof token.access_token !== 'string' || !token.access_token) return 0
    const response = await fetchImpl(reporting.endpoint, { method: 'POST', redirect: 'error', signal,
      headers: { Authorization: `Bearer ${token.access_token}`, 'Content-Type': 'application/json' }, body: signature })
    await response.body?.cancel()
    return response.status
  } catch { return 0 }
}

// reportNoEmbeddings tells the platform, once at start, that a runtime
// without an embedding queue embeds no tables. A report left by an earlier
// release would otherwise say the drain schedule is still needed.
export async function reportNoEmbeddings(config, { fetchImpl = fetch } = {}) {
  const reporting = reportingFor(config)
  if (!reporting || config.embeddingsInstalled) return 0
  return postReport(reporting, fetchImpl, JSON.stringify({ version: 1, tables: [] }))
}

// createEmbedder starts the embedder. tryAcquire lends it a free engine
// slot; it never queues behind client requests.
export function createEmbedder(config, { upstreamPort, tryAcquire, fetchImpl = fetch, now = Date.now, monotonic = () => performance.now(),
  setTimer = (work, delay) => setTimeout(work, delay).unref(), clearTimer = clearTimeout } = {}) {
  if (!config.embeddingsInstalled) return null
  const settings = config.embeddings
  const schema = settings?.schema ?? config.schemas[0]
  const key = new TextEncoder().encode(config.secret.toString('base64url'))
  let relay = `embed.${randomUUID()}`, offset = now() - monotonic()
  let timer = null, dueAt = Infinity, running = null, again = false, stopped = false
  let idle = limits.embedIdleMinMs, retry = limits.embedIdleMinMs
  let targets = new Map(), targetsAt = -Infinity
  // Rows per minute: a token bucket refilled continuously.
  let tokens = limits.embedRowsPerMinute, refilledAt = monotonic()
  const cache = new Map()
  if (!settings) runtimeFailure('data_api_embeddings_unconfigured')
  // Progress reports: the last one sent, when, and whether the platform
  // takes them.
  const reporting = reportingFor(config)
  let reported = null, reportedAt = -Infinity, reportsRefused = false, embeddedAt = null
  // emptied is set by a cycle that found nothing to claim; a drain stops on it.
  let emptied = false

  // A restored snapshot copy takes a new identity so copies never share a claim.
  const restored = () => {
    const current = now() - monotonic()
    if (Math.abs(current - offset) <= limits.usageRestoreJumpMs) return
    offset = current
    relay = `embed.${randomUUID()}`
    cache.clear()
  }

  const schedule = delay => {
    if (stopped) return
    const at = monotonic() + delay
    if (timer && at >= dueAt) return
    clearTimer(timer)
    dueAt = at
    timer = setTimer(() => { timer = null; dueAt = Infinity; void cycle() }, delay)
  }

  const token = () => {
    const claims = { role: config.role, exp: Math.ceil(now() / 1000) + Math.ceil(limits.queryMs / 1000) + 5, gregale_access: 'embed' }
    if (config.sqlDeadline) claims.gregale_sql_deadline = { version: 1, expires_at_ms: sqlDeadlineExpiry(now() + limits.queryMs), coordinated_refresh: config.coordinatedRefresh === true }
    if (config.coordinatedRefresh) claims.gregale_serving_fingerprint = config.fingerprint
    return new SignJWT(claims).setProtectedHeader({ alg: 'HS256' }).sign(key)
  }

  // loopback calls PostgREST as the embedder, only with a free engine slot.
  async function loopback(method, path, body) {
    const release = tryAcquire()
    if (!release) return { status: 0, busy: true }
    try {
      const payload = body === undefined ? null : Buffer.from(JSON.stringify(body))
      const headers = { authorization: `Bearer ${await token()}`, accept: 'application/json' }
      if (payload) Object.assign(headers, { 'content-type': 'application/json', 'content-profile': schema, 'content-length': String(payload.length) })
      else headers['accept-profile'] = schema
      return await new Promise(resolve => {
        const request = http.request({ hostname: '127.0.0.1', port: upstreamPort, path, method, signal: AbortSignal.timeout(limits.queryMs), headers }, response => {
          const chunks = []
          let bytes = 0
          response.on('data', chunk => {
            bytes += chunk.length
            if (bytes > limits.responseBytes) { response.destroy(); resolve({ status: 0 }) } else chunks.push(chunk)
          })
          response.on('error', () => resolve({ status: 0 }))
          response.on('end', () => {
            let json = null
            try { json = JSON.parse(Buffer.concat(chunks).toString('utf8') || 'null') } catch { /* status decides */ }
            resolve({ status: response.statusCode, json })
          })
        })
        request.on('error', () => resolve({ status: 0 }))
        request.end(payload ?? undefined)
      })
    } finally { release() }
  }
  const rpc = (name, body) => loopback('POST', `/rpc/${name}`, body)

  // readStatus reads the queue counts and remembers the last good answer.
  // With wait set it retries while every engine slot is busy, for up to
  // admissionWaitMs, then answers with the last counts it read.
  let lastStatus = null
  async function readStatus(wait = false) {
    const until = monotonic() + (wait ? limits.admissionWaitMs : 0)
    for (;;) {
      const result = await rpc('gregale_embed_status', {})
      if (result.status === 200 && result.json?.version === 1 && Array.isArray(result.json.tables)) {
        lastStatus = result.json
        return result.json
      }
      if (!result.busy || stopped || monotonic() >= until) return wait ? lastStatus : null
      await new Promise(resolve => setTimer(resolve, Math.min(50, Math.max(until - monotonic(), 0))))
    }
  }

  // loadTargets reads what each table embeds, at most once a refresh interval.
  async function loadTargets(force = false) {
    if (!force && monotonic() - targetsAt < limits.embedTargetsRefreshMs) return targets
    const answer = await loopback('GET', `/${embedTargetsTable}?select=relation_name,model,dimensions,match_function,hybrid_function`)
    if (answer.status !== 200 || !Array.isArray(answer.json)) return targets
    const next = new Map()
    for (const row of answer.json) {
      if (!identifier.test(row?.relation_name ?? '') || !model.test(row?.model ?? '') || !Number.isInteger(row?.dimensions) || !identifier.test(row?.match_function ?? '')) continue
      const target = Object.freeze({ table: row.relation_name, model: row.model, dimensions: row.dimensions })
      next.set(row.match_function, target)
      // hybrid_search_<table> (ADR-20261129190000) embeds its query the same way.
      if (identifier.test(row.hybrid_function ?? '')) next.set(row.hybrid_function, target)
    }
    targets = next
    targetsAt = monotonic()
    return targets
  }

  // report sends progress when it changed (at most once an interval) or
  // when the last report is a heartbeat old.
  async function report(force = false) {
    if (!reporting || reportsRefused) return
    const at = monotonic()
    if (!force && at - reportedAt < limits.embedReportIntervalMs) return
    const status = await readStatus()
    if (!status) return
    const body = { version: 1, tables: status.tables.slice(0, limits.embedReportTables).map(t => ({ table: t.table, model: t.model, pending: t.pending, failed: t.failed,
      ...(t.pending && t.oldest_pending_at ? { oldest_pending_at: new Date(t.oldest_pending_at).toISOString() } : {}), ...(t.last_failure_code ? { last_failure_code: t.last_failure_code } : {}) })),
      ...(embeddedAt ? { last_embedded_at: embeddedAt } : {}) }
    const signature = JSON.stringify(body)
    if (Buffer.byteLength(signature) > limits.embedReportBytes) return
    if (signature === reported && at - reportedAt < limits.embedReportHeartbeatMs) return
    reportedAt = at
    const sent = await postReport(reporting, fetchImpl, signature)
    // An older platform without the route is not asked again until restart.
    if (sent === 404 || sent === 403) reportsRefused = true
    else if (sent >= 200 && sent < 300) reported = signature
  }

  function takeTokens(wanted) {
    const at = monotonic()
    tokens = Math.min(limits.embedRowsPerMinute, tokens + (at - refilledAt) * limits.embedRowsPerMinute / 60000)
    refilledAt = at
    const granted = Math.min(wanted, Math.floor(tokens))
    tokens -= granted
    return granted
  }

  function cycle() {
    if (stopped) return Promise.resolve()
    if (running) { again = true; return running }
    // A cycle asked for after this one decided its next delay runs at once.
    running = runCycle().finally(() => {
      running = null
      if (again) { again = false; schedule(0) }
    })
    return running
  }

  async function runCycle() {
    let next = idle
    try {
      restored()
      await loadTargets()
      if (!settings) { next = limits.embedIdleMaxMs; return }
      const allowed = takeTokens(limits.embedBatch)
      if (allowed < 1) { next = Math.ceil(60000 / limits.embedRowsPerMinute); return }
      const claim = await rpc('gregale_embed_claim', { relay, max_jobs: allowed, lease_ms: limits.embedLeaseMs })
      if (claim.busy) { tokens += allowed; next = limits.embedIdleMinMs; return }
      if (claim.status !== 200 || !Array.isArray(claim.json)) { tokens += allowed; next = retry; retry = Math.min(retry * 2, limits.embedIdleMaxMs); return }
      tokens += allowed - claim.json.length
      if (!claim.json.length) { emptied = true; next = idle; idle = Math.min(idle * 2, limits.embedIdleMaxMs); await report(); return }
      idle = limits.embedIdleMinMs
      const ids = claim.json.map(row => row?.id).filter(Number.isSafeInteger)
      const sources = await rpc('gregale_embed_source', { relay, job_ids: ids })
      if (sources.status !== 200 || !Array.isArray(sources.json)) {
        await rpc('gregale_embed_settle', { relay, done: [], failed: [], retry_after_ms: retry })
        next = retry; retry = Math.min(retry * 2, limits.embedIdleMaxMs)
        return
      }
      const done = [], failed = [], results = []
      let transient = false
      // Rows with text, grouped by model.
      const groups = new Map()
      for (const row of sources.json) {
        if (!Number.isSafeInteger(row?.id)) continue
        if (row.content === null || row.content === undefined || !model.test(row.model ?? '') || !Number.isInteger(row.dimensions)) { done.push(row.id); continue }
        if (String(row.content).trim() === '') { results.push({ id: row.id, version: row.version, embedding: null }); continue }
        const group = `${row.model}\n${row.dimensions}`
        if (!groups.has(group)) groups.set(group, { target: { model: row.model, dimensions: row.dimensions }, rows: [] })
        groups.get(group).rows.push(row)
      }
      for (const { target, rows } of groups.values()) {
        try {
          const vectors = await embed(settings, target, rows.map(row => String(row.content).slice(0, limits.embedTextMaxChars)), { fetchImpl, signal: AbortSignal.timeout(limits.embedRequestMs), kind: 'index' })
          rows.forEach((row, index) => results.push({ id: row.id, version: row.version, embedding: vectors[index] }))
        } catch (error) {
          if (error instanceof EmbeddingError && !error.retryable) for (const row of rows) failed.push({ id: row.id, code: error.code })
          else transient = true
          runtimeFailure('data_api_embeddings_failed')
        }
      }
      if (results.length) {
        const stored = await rpc('gregale_embed_store', { relay, results })
        if (stored.status !== 200) { runtimeFailure('data_api_embeddings_unstored'); transient = true } else embeddedAt = new Date(now()).toISOString()
      }
      await rpc('gregale_embed_settle', { relay, done, failed, retry_after_ms: transient ? retry : 0 })
      await report(failed.length > 0)
      if (transient) { next = retry; retry = Math.min(retry * 2, limits.embedIdleMaxMs) } else { retry = limits.embedIdleMinMs; next = 0 }
    } catch { next = retry } finally {
      if (again) { again = false; next = 0 }
      schedule(next)
    }
  }

  // queryHeader embeds a search function's query text and returns the
  // header value for SQL, from a short in-memory cache when the same text
  // was searched recently.
  async function queryHeader(target, text, signal) {
    if (!settings) throw new EmbeddingError(503, 'data_api_embeddings_unconfigured', true)
    // Two tables may embed with one model at different dimensions; a vector
    // cached for one never answers the other.
    const cacheKey = queryKey(`${target.model}\n${target.dimensions}`, text)
    const hit = cache.get(cacheKey)
    if (hit && monotonic() - hit.at < limits.embedQueryCacheMs) return hit.header
    const [vector] = await embed(settings, target, [text], { fetchImpl, signal, kind: 'search' })
    const header = vectorHeader(target.model, text, vector)
    cache.delete(cacheKey)
    cache.set(cacheKey, { header, at: monotonic() })
    while (cache.size > limits.embedQueryCacheEntries) cache.delete(cache.keys().next().value)
    return header
  }

  // drain embeds queued rows until the queue is empty or waitMs passes, for
  // the drain schedule's platform cron that wakes a parked API
  // (ADR-20261129170000 amendment 1). It keeps the row rate and the free-slot
  // rule, then reports progress and returns the queue's counts.
  async function drain(waitMs) {
    if (stopped) return null
    const deadline = monotonic() + waitMs
    idle = limits.embedIdleMinMs
    while (!stopped && monotonic() < deadline) {
      emptied = false
      await cycle()
      if (emptied || !settings) break
      const wait = Math.min(Math.max(dueAt - monotonic(), 0), deadline - monotonic())
      if (wait > 0) await new Promise(resolve => setTimer(resolve, wait))
    }
    if (stopped) return null
    await report(true)
    // A busy engine at the end of a drain does not fail the caller: it gets
    // the last counts read, or null only when none were ever read.
    return readStatus(true)
  }

  schedule(0)
  return Object.freeze({
    drain,
    // searchTarget returns the target of a search function, or null. It
    // reads what the last cycle loaded: a client request never waits for
    // a second engine slot.
    searchTarget: rpcName => rpcName.schema === schema ? targets.get(rpcName.name) ?? null : null,
    queryHeader,
    kick: () => { idle = limits.embedIdleMinMs; schedule(0) },
    stop: () => { stopped = true; clearTimer(timer) },
    cycle,
    status: async () => {
      return readStatus()
    },
  })
}
