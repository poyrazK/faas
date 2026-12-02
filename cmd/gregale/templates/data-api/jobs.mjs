import http from 'node:http'
import { SignJWT } from 'jose'
import { limits, sqlDeadlineExpiry } from './config.mjs'

// Scheduled jobs (ADR-20261130160000). A job is one platform cron on the
// Data API app whose POST names the job; the definition (function, args,
// subject) is the owner's DATA_API_JOB_<NAME> secret. The runtime calls the
// function on PostgREST as the cron identity: gregale_access "cron", the
// job's name, and sub only when the job names a subject. Never the owner.
export const jobsPathPrefix = '/__gregale/jobs/'
const jobPath = /^\/__gregale\/jobs\/([a-z][a-z0-9_]{0,31})(?:\?(.*))?$/

// jobRequest parses a job path: the job name and the call/as it mirrors.
export function jobRequest(url) {
  const match = jobPath.exec(url)
  if (!match) return null
  const query = new URLSearchParams(match[2] ?? '')
  return { name: match[1], call: query.get('call'), as: query.get('as') }
}

// summarizeResult keeps a job's answer small enough to log and return: an
// array becomes its row count, anything else is cut to jobResultBytes.
export function summarizeResult(json) {
  if (Array.isArray(json)) return { rows: json.length }
  const text = JSON.stringify(json ?? null)
  if (Buffer.byteLength(text) <= limits.jobResultBytes) return json ?? null
  return { truncated: true, preview: Buffer.from(text).subarray(0, limits.jobResultBytes).toString('utf8') }
}

export function createJobs(config, { upstreamPort, now = Date.now, monotonic = () => performance.now() } = {}) {
  if (!config.jobs) return null
  const key = new TextEncoder().encode(config.secret.toString('base64url'))

  const token = (job, requestId) => {
    const claims = { role: config.role, exp: Math.ceil(now() / 1000) + Math.ceil(limits.queryMs / 1000) + 5, gregale_access: 'cron', gregale_cron_job: job.name }
    if (requestId) claims.gregale_request_id = requestId
    if (job.subject !== null) claims.sub = job.subject
    if (config.sqlDeadline) claims.gregale_sql_deadline = { version: 1, expires_at_ms: sqlDeadlineExpiry(now() + limits.queryMs), coordinated_refresh: config.coordinatedRefresh === true }
    if (config.coordinatedRefresh) claims.gregale_serving_fingerprint = config.fingerprint
    return new SignJWT(claims).setProtectedHeader({ alg: 'HS256' }).sign(key)
  }

  async function call(job, requestId) {
    const payload = Buffer.from(JSON.stringify(job.args))
    const headers = { authorization: `Bearer ${await token(job, requestId)}`, accept: 'application/json', 'content-type': 'application/json', 'content-profile': job.schema, 'content-length': String(payload.length) }
    return new Promise(resolve => {
      const request = http.request({ hostname: '127.0.0.1', port: upstreamPort, path: `/rpc/${job.function}`, method: 'POST', signal: AbortSignal.timeout(limits.queryMs), headers }, response => {
        const chunks = []
        let bytes = 0
        response.on('data', chunk => {
          bytes += chunk.length
          if (bytes > limits.responseBytes) { response.destroy(); resolve({ status: 0, code: 'data_api_job_response_too_large' }) } else chunks.push(chunk)
        })
        response.on('error', () => resolve({ status: 0 }))
        response.on('end', () => {
          let json = null
          try { json = JSON.parse(Buffer.concat(chunks).toString('utf8') || 'null') } catch { /* status decides */ }
          resolve({ status: response.statusCode, json })
        })
      })
      request.on('error', () => resolve({ status: 0 }))
      request.end(payload)
    })
  }

  // run answers a job request: { status, body } for the HTTP response.
  async function run(parsed, requestId = null) {
    const job = config.jobs.get(parsed.name)
    if (!job) return { status: 404, body: { code: 'data_api_job_unknown', detail: `no job ${parsed.name}; add it with gregale data-api cron add` } }
    if (job.invalid) return { status: 422, body: { code: 'data_api_job_invalid', detail: `${job.invalid}; fix it with gregale data-api cron add or remove it with gregale data-api cron remove` } }
    const fn = `${job.schema}.${job.function}`
    if (parsed.call !== fn || (parsed.as ?? null) !== job.subject) {
      return { status: 409, body: { code: 'data_api_job_mismatch', detail: `the cron path does not match job ${job.name}; rerun gregale data-api cron add` } }
    }
    if (!config.functions?.some(f => f.schema === job.schema && f.name === job.function)) {
      return { status: 404, body: { code: 'data_api_job_function_unknown', detail: `the API does not expose ${fn}` } }
    }
    const started = monotonic()
    const answer = await call(job, requestId)
    const duration = Math.round(monotonic() - started)
    if (answer.status >= 200 && answer.status < 300) {
      return { status: 200, body: { version: 1, job: job.name, function: fn, duration_ms: duration, result: summarizeResult(answer.json) } }
    }
    const code = typeof answer.json?.code === 'string' ? answer.json.code : answer.code ?? (answer.status ? `http_${answer.status}` : 'engine_unreachable')
    const message = typeof answer.json?.message === 'string' ? answer.json.message.slice(0, 512) : undefined
    return { status: answer.status === 0 || answer.status === 503 ? 503 : 500, body: { code: 'data_api_job_failed', job: job.name, function: fn, duration_ms: duration, error: { code, ...(message ? { message } : {}) } } }
  }

  return { run, names: () => [...config.jobs.keys()] }
}
