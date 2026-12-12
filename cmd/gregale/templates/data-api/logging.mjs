import { randomUUID, createHash } from 'node:crypto'
import { createTimings, timingPhases } from './timing.mjs'
import { readinessPath } from './config.mjs'

const trace = Symbol('requestTrace')
const codes = new Set(['storage_commit_unknown','storage_sessions_unavailable','storage_checksum_mismatch','storage_session_conflict','storage_part_conflict','storage_session_limit','storage_session_not_found','storage_invalid_session','storage_invalid_part','storage_version_conflict','change_hooks_unavailable','change_hooks_busy','change_hooks_observation_unavailable','hooks_owner_required','origin_not_allowed', 'not_found', 'invalid_path', 'method_not_allowed',
  'token_required', 'token_invalid', 'read_only_identity', 'serving_contract_unavailable', 'data_api_unavailable',
  'data_api_shared_budget_unavailable', 'data_api_budget_identity_required', 'data_api_refresh_paused', 'data_api_refresh_unavailable', 'data_api_overloaded', 'data_api_rate_limited', 'data_api_concurrency_limited',
  'request_too_large', 'response_too_large', 'query_timeout', 'request_deadline_exceeded', 'schema_document_too_large', 'schema_contract_mismatch', 'upstream_error',
  'public_read_not_allowed', 'public_rpc_requires_get', 'server_key_browser_forbidden', 'server_key_permission_denied', 'data_api_monthly_cap_reached', 'rls_required',
  'data_api_public_read_unsafe', 'data_api_public_rpc_unsafe', 'data_api_change_hooks_off', 'data_api_change_hooks_unavailable', 'data_api_change_hooks_not_production',
  'storage_unavailable', 'storage_busy', 'storage_client_busy', 'storage_backend_unavailable', 'storage_commit_failed', 'storage_forbidden', 'storage_rejected',
  'storage_not_found', 'storage_bucket_not_found', 'storage_invalid_name', 'storage_invalid_content_type', 'storage_invalid_length', 'storage_length_required',
  'storage_object_too_large', 'storage_range_not_satisfiable',
  'data_api_job_unknown', 'data_api_job_invalid', 'data_api_job_mismatch', 'data_api_job_function_unknown', 'data_api_job_failed',
  'data_api_indexes_owner_required', 'data_api_indexes_unavailable', 'storage_maintenance_unavailable',
  'data_api_query_too_long', 'data_api_embeddings_unavailable', 'data_api_embeddings_unreachable', 'data_api_embeddings_unconfigured',
  'data_api_embeddings_response_too_large', 'embedding_dimensions_mismatch'])
// A provider refusal is logged by its HTTP status; the provider's own code is
// not, because it is the provider's text.
const embeddingRefused = /^embedding_refused_\d{3}$/

// Unavailable codes say the runtime or a backend could not serve; busy codes
// say it shed load.
const unavailableCodes = new Set(['storage_commit_unknown','storage_sessions_unavailable','change_hooks_unavailable','change_hooks_observation_unavailable','data_api_shared_budget_unavailable','data_api_unavailable', 'data_api_refresh_unavailable', 'serving_contract_unavailable', 'data_api_change_hooks_unavailable',
  'storage_unavailable', 'storage_backend_unavailable', 'storage_commit_failed',
  'storage_maintenance_unavailable', 'data_api_embeddings_unavailable', 'data_api_embeddings_unreachable', 'data_api_embeddings_unconfigured'])
const overloadedCodes = new Set(['change_hooks_busy','data_api_overloaded', 'storage_busy', 'storage_client_busy'])

function route(url) {
  if (url === '/healthz' || url === '/livez' || url === readinessPath) return 'health'
  if (url === '/__gregale/schema' || url === '/__gregale/indexes') return 'schema'
  if (url === '/openapi.json' || url === '/openapi-3.1.json') return 'openapi'
  if (url.startsWith('/rest/v1/rpc/')) return 'rpc'
  if (url.startsWith('/rest/v1/')) return 'rest'
  if (url.startsWith('/storage/v1/')) return 'storage'
  if (url.startsWith('/__gregale/hooks/')) return 'hooks'
  if (url.startsWith('/__gregale/lifecycle/')) return 'lifecycle'
  if (url.startsWith('/__gregale/jobs/')) return 'jobs'
  return 'unknown'
}

function outcome(code, status) {
  if (code === 'token_required' || code === 'token_invalid') return 'authentication_failed'
  if (code === 'query_timeout' || code === 'request_deadline_exceeded') return 'query_timeout'
  if (overloadedCodes.has(code)) return 'overloaded'
  if (unavailableCodes.has(code)) return 'unavailable'
  if (code === 'upstream_error') return 'upstream_error'
  return status >= 400 ? 'rejected' : 'completed'
}

function writeLog(record) { process.stderr.write(logLine(record) + '\n') }

// Data API settings are sealed app variables, and guest-init masks every
// sealed value of 8 bytes or more wherever it appears in the app's output. A
// setting such as DATA_API_PUBLIC_READ=api.notes or DATA_API_SCHEMAS=analytics
// therefore masked the operation (or a column) of matching requests, also as
// part of a longer name, and `data-api insights` dropped the line. A catalog
// name (the operation or a shape column) that contains an environment value is
// written with every character as a JSON escape: the same string, but not the
// masked bytes. Only these catalog names are escaped, so other fields stay
// subject to redaction.
const redactedMinBytes = 8
let environmentValues = null
function maskedEnvironmentValues() {
  environmentValues ??= Object.values(process.env).filter(value => typeof value === 'string' && Buffer.byteLength(value) >= redactedMinBytes)
  return environmentValues
}
function catalogNames(record) {
  const shape = record.query_shape
  return [record.operation, ...(shape?.projection ?? []), ...(shape?.filters ?? []).map(f => f?.column), ...(shape?.order ?? []).map(o => o?.column)]
    .filter(name => typeof name === 'string' && /^[A-Za-z0-9_.]+$/.test(name))
}
const escapeAll = name => '"' + [...name].map(c => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0')).join('') + '"'
export function logLine(record, values = maskedEnvironmentValues()) {
  const text = JSON.stringify(record)
  const exposed = new Set(catalogNames(record).filter(name => values.some(value => name.includes(value))))
  if (!exposed.size) return text
  return text.replace(/"([A-Za-z0-9_.]+)"/g, (match, name) => exposed.has(name) ? escapeAll(name) : match)
}

// DATA_API_SLOW_QUERY_MS (ADR-20261130200000): a request whose database
// transaction took at least this long also logs a data_api_slow_query line,
// which a log-search alert rule counts. Off when unset.
let slowQueryMs = null
export function configureSlowQueries(ms) { slowQueryMs = Number.isSafeInteger(ms) && ms > 0 ? ms : null }
function slowQuery(state, record) {
  const transaction = state.databaseTimings?.phases?.transaction?.duration_ms
  if (!slowQueryMs || typeof transaction !== 'number' || transaction < slowQueryMs) return null
  return { time: record.time, level: 'warn', event: 'data_api_slow_query', request_id: record.request_id, method: record.method, route: record.route,
    transaction_ms: transaction, threshold_ms: slowQueryMs, ...(state.query ? { operation: state.query.operation, query_shape_id: state.query.query_shape_id } : {}) }
}

export function traceRequest(req, res, emit = writeLog) {
  const started = performance.now()
  const state = { id: randomUUID(), code: null }
  res[trace] = state
  res.setHeader('X-Request-Id', state.id)
  const method = ['GET', 'HEAD', 'POST', 'PATCH', 'DELETE', 'OPTIONS', 'PUT'].includes(req.method) ? req.method : 'OTHER'
  const category = route(req.url)
  let emitted = false
  const finish = completed => {
    if (emitted) return
    emitted = true
    state.closed = true
    const finishedAt = performance.now()
    const interrupted = !completed || state.code === 'query_timeout' || state.code === 'request_deadline_exceeded' || state.code === 'response_too_large'
    const timings = state.timing?.snapshot(finishedAt, !interrupted)
    const status = completed || res.headersSent ? res.statusCode : null
    const result = completed ? outcome(state.code, status) : 'aborted'
    const record = { time: new Date().toISOString(), level: completed && status < 400 ? 'info' : 'warn',
      event: 'data_api_request', request_id: state.id, method, route: category, status,
      duration_ms: Math.round((finishedAt - started) * 1000) / 1000, outcome: result, code: state.code, ...(state.access ? { access: state.access } : {}), ...(state.admission ? { admission: state.admission } : {}), ...(state.deadline ? { deadline: state.deadline } : {}), ...(state.responseLimit ? { response_limit: state.responseLimit } : {}), ...(state.rateLimit ? { rate_limit: state.rateLimit } : {}), ...(state.concurrencyLimit ? { concurrency_limit: state.concurrencyLimit } : {}), ...(timings ? { timings } : {}), ...(state.databaseTimings ? { database_timings: state.databaseTimings } : {}), ...(state.job ? { job: state.job } : {}), ...(state.query ?? {}) }
    try { emit(record) } catch { /* Logging failure must not change the response. */ }
    const slow = slowQuery(state, record)
    if (slow) try { emit(slow) } catch { /* As above. */ }
  }
  res.once('finish', () => finish(true))
  res.once('close', () => finish(false))
}

export function markRequest(res, code) {
  if (res[trace] && (codes.has(code) || embeddingRefused.test(code))) res[trace].code = code
}

// Access kind and server-key slot only: never subjects, client addresses or keys.
export function markAccess(res, access) {
  if (res[trace] && ['user', 'anonymous', 'server'].includes(access?.kind)) res[trace].access = { kind: access.kind, ...(['a', 'b', 'm'].includes(access.server_key_slot) ? { server_key_slot: access.server_key_slot, ...(access.server_key_restricted === true ? { server_key_restricted: true } : {}) } : {}) }
}

// A scheduled job's name, function and the error code its function returned
// (ADR-20261130160000); never its arguments, subject or result.
export function markJob(res, job) {
  if (res[trace] && !res[trace].closed) res[trace].job = { name: job.name, function: job.function, ...(job.error ? { error: job.error } : {}) }
}

export function markAdmission(res, admission) {
  if (res[trace]) res[trace].admission = admission
}

export function markDeadline(res, deadline) {
  if (res[trace]) res[trace].deadline = deadline
}

export function markResponseLimit(res, limit) {
  if (res[trace] && !res[trace].closed) res[trace].responseLimit = limit
}

export function markRateLimit(res, limit) {
  if (res[trace] && !res[trace].closed) res[trace].rateLimit = limit
}

export function markConcurrencyLimit(res, limit) {
  if (res[trace] && !res[trace].closed) res[trace].concurrencyLimit = limit
}

export function markPhase(res, phase) {
  const state = res[trace]
  if (!state || state.closed || !timingPhases.includes(phase)) return
  state.timing ??= createTimings()
  state.timing.enter(phase, performance.now())
}

export function markDatabaseTimings(res, timings) {
  if (res[trace] && !res[trace].closed) res[trace].databaseTimings = timings
}

export function requestID(res) { return res[trace]?.id }

const failureStages = new Set(['configuration', 'engine', 'database', 'inspection', 'startup'])
// Configuration errors name a setting, never its value ("Invalid
// DATABASE_URL"). A message is logged only when it is plain text of that
// shape; otherwise only the error's code (a SQLSTATE or ECONNREFUSED) or
// class name is, so driver text that may quote a host, user or URL never is.
export function failureReason(error) {
  const message = typeof error?.message === 'string' ? error.message : ''
  if (/^[A-Za-z0-9_ ,.()-]{1,160}$/.test(message)) return message
  const code = typeof error?.code === 'string' ? error.code : ''
  if (/^[A-Za-z0-9_]{1,40}$/.test(code)) return code
  const name = typeof error?.name === 'string' ? error.name : ''
  return /^[A-Za-z]{1,40}$/.test(name) ? name : 'Error'
}

// runtimeFailure logs an allowlisted event. stage and reason say why startup
// failed: without them every snapshot_prepare crash read only
// data_api_configuration_invalid (ChronoLake finding 19).
export function runtimeFailure(event, { stage, error } = {}) {
  const allowed = ['data_api_configuration_invalid', 'data_api_database_unavailable', 'data_api_postgrest_start_failed', 'data_api_public_read_unsafe', 'data_api_public_rpc_unsafe', 'data_api_storage_unsafe', 'data_api_change_events_unavailable', 'data_api_change_event_rejected', 'data_api_change_events_unsettled', 'data_api_change_hooks_not_production', 'data_api_change_hooks_unbounded', 'data_api_access_recheck_unavailable', 'data_api_embeddings_unconfigured', 'data_api_embeddings_failed', 'data_api_embeddings_unstored']
  const record = { time: new Date().toISOString(), level: 'error', event: allowed.includes(event) ? event : 'data_api_runtime_failed' }
  if (failureStages.has(stage)) record.stage = stage
  if (error !== undefined) record.reason = failureReason(error)
  try { writeLog(record) } catch {}
}

const identifier = /^[A-Za-z_][A-Za-z0-9_]{0,62}$/
const operators = new Set(['eq','neq','gt','gte','lt','lte','like','ilike','in','is','cs','cd','ov','sl','sr','nxl','nxr','adj','fts','plfts','phfts','wfts'])
// Only authenticated, catalog-recognized operations may contribute query metadata.
export function markQueryShape(req, res, config) {
 if (!config.queryShapes || !res[trace] || req.url.length > 4096 || !/^[a-f0-9]{64}$/.test(config.fingerprint ?? '')) return
 try {
  const url = new URL(req.url, 'http://127.0.0.1')
  const rpc = url.pathname.startsWith('/rest/v1/rpc/')
  const name = decodeURIComponent(url.pathname.slice(rpc ? '/rest/v1/rpc/'.length : '/rest/v1/'.length))
  const schema = req.headers[['GET','HEAD'].includes(req.method) ? 'accept-profile' : 'content-profile'] ?? config.schemas[0]
  if (!identifier.test(name) || !identifier.test(schema)) return
  const catalog = rpc ? config.functions?.find(item => item.schema === schema && item.name === name) : config.snapshot?.tables.find(item => item.schema === schema && item.name === name)
  if (!catalog) return
  const columns = new Set((rpc ? catalog.args : catalog.columns).map(column => column.name).filter(name => identifier.test(name)))
  const shape = { projection: [], filters: [], order: [], complex: false, limit: false, offset: false, count: 'none' }
  let parameters = 0
  for (const [key,value] of url.searchParams) {
   if (++parameters > 64) return
   if (key === 'select') {
    for (const column of value.split(',')) { if (column === '*' || columns.has(column)) shape.projection.push(column); else shape.complex = true }
   } else if (key === 'order') {
    for (const item of value.split(',')) {
     const [column,direction='asc',nullsValue,...extra] = item.split('.')
     const nulls = nullsValue ?? (direction === 'asc' ? 'nullslast' : 'nullsfirst')
     if (columns.has(column) && ['asc','desc'].includes(direction) && ['nullsfirst','nullslast'].includes(nulls) && !extra.length) shape.order.push({column,ascending:direction==='asc',nulls_first:nulls==='nullsfirst'})
     else shape.complex = true
    }
   } else if (key === 'limit') shape.limit = true
   else if (key === 'offset') shape.offset = true
   else if (columns.has(key)) {
    const parts = value.split('.'), negated = parts[0] === 'not', operator = parts[negated ? 1 : 0]
    shape.filters.push({column:key,operator:operators.has(operator) ? (negated ? 'not.' : '')+operator : 'unknown'})
   } else shape.complex = true
  }
  if (!shape.projection.length) shape.projection = ['*']
  shape.projection = [...new Set(shape.projection)].sort()
  shape.filters.sort((a,b) => a.column.localeCompare(b.column) || a.operator.localeCompare(b.operator))
  const prefer = typeof req.headers.prefer === 'string' ? req.headers.prefer : ''
  const count = /(?:^|,)\s*count=(exact|planned|estimated)(?:\s*,|$)/.exec(prefer)
  if (count) shape.count = count[1]
  if (shape.projection.length > 64 || shape.filters.length > 64 || shape.order.length > 16) return
  const operation = `${schema}.${name}`, operation_kind = rpc ? 'rpc' : 'relation'
  const query_shape_id = createHash('sha256').update(JSON.stringify([req.method,operation,operation_kind,shape])).digest('hex')
  res[trace].query = { operation, operation_kind, query_shape_id, query_shape: shape, schema_fingerprint: config.fingerprint }
 } catch { /* Invalid/complex caller input must never disrupt logging or a response. */ }
}
