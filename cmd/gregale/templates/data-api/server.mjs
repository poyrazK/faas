import http from 'node:http'
import { refreshStatusReader, refreshTokenHash } from './refresh.mjs'
import { execFile } from 'node:child_process'
import { promisify } from 'node:util'
import { totalmem } from 'node:os'
import { pathToFileURL } from 'node:url'
import { createRemoteJWKSet, jwtVerify, SignJWT } from 'jose'
import { traceRequest, markRequest, markAccess, markQueryShape, markDatabaseTimings, requestID, runtimeFailure, markJob, configureSlowQueries } from './logging.mjs'
import { indexesPath, readIndexes } from './indexes.mjs'
import { parseDatabaseTimings, unknownDatabaseTimings } from './database-timing.mjs'
import { inspect, fingerprint, enrichOpenAPI } from './types.mjs'
import { openAPI31 } from './openapi31.mjs'
import { runtimeConfig, servingContracts, limits, enginePool, sqlDeadlineExpiry, UnsafeConfiguration, readinessPath } from './config.mjs'
import { createAdmission } from './admission.mjs'
import { sharedBudgetConfig, createSharedBudget } from './shared-budget.mjs'
import { createHealth } from './health.mjs'
import { createDeadline } from './deadline.mjs'
import { checkSQLDeadlineConnection } from './sql-deadline.mjs'
import { configurePipelineReadGate } from './pipeline-read-gate.mjs'
import { streamResponse } from './response-limit.mjs'
import { createRateLimiter, admitRateLimit, admitServerKeyRate } from './rate-limit.mjs'
import { createUserConcurrency, admitUserConcurrency, createServerKeyConcurrency, admitServerKeyConcurrency } from './user-concurrency.mjs'
import { qualifiedConnectionEngine, startConnectionReporter } from './connection-observations.mjs'
import { createPoolObservation } from './pool.mjs'
import { createUsage, addResponseBytes, accessReport } from './usage.mjs'
import { storageRoute, handleStorage, storageAnonymousTarget, storageServerKeyAllows, checkStorageTable, storageActor, isSignedObjectRequest, serveSignedObject, objectURL } from './storage.mjs'
import { supabaseError } from './storage-compat.mjs'
import { createEngine, lifecyclePaths, engineStopGraceMs } from './engine.mjs'
import { createEngineBatching, engineBatchingReport, engineBatchingSupported } from './engine-batching.mjs'
import { normalizeCredentials, normalizeProfile, publicReadTarget, publicRpcTarget, publicRpcListed, publicReadCache, anonymousClient, matchServerKey, serverKeyAllows, serverSubject, serverTenant, utf8Header, serverAgent, checkPublicRelations, checkPublicFunctions, loadRowSecurity, rowSecurityDenial, createAccessSafety, isKnowledgeTable, namesKnowledgeTable } from './access.mjs'
import { relayTables, changeHooksDrainPath, createChangeRelay, checkChangeEvents } from './changes.mjs'
import { embedTables, queryEmbeddingHeader, createEmbedder, checkEmbeddings, reportNoEmbeddings, EmbeddingError } from './embeddings.mjs'
import { createJobs, jobRequest } from './jobs.mjs'
import { uploadTable } from './storage-sessions.mjs'
import { isAuthProxyRequest, proxyAuth } from './auth-proxy.mjs'

// At each cold boot guest-init asks an app, on loopback and without a
// credential, whether it serves an OpenAPI document (guest/init
// characterize_linux.go). The answer is a 401 the customer never asked for,
// so it is neither usage nor a failed sign-in in the request log.
// Requests through the gateway never arrive from loopback.
function isBootProbe(req) {
  return req.method === 'GET' && req.url === '/openapi.json' && !req.headers.authorization && !req.headers.apikey &&
    ['127.0.0.1', '::ffff:127.0.0.1', '::1'].includes(req.socket.remoteAddress)
}

export function createServer(config, verify, upstreamPort = 3000, readyPort = 3001, log) {
  const servingFingerprint = config.fingerprint
  const acceptedFingerprints = servingContracts(config)
  // Tests drive the health cache with config.healthClock.
  const health = createHealth(config, upstreamPort, readyPort, config.healthClock ? { monotonic: config.healthClock } : {})
  const rateLimiter = createRateLimiter(config.rateLimit)
  const sharedBudget = createSharedBudget(config.sharedBudget)
  // Anonymous clients always have a budget and never use subject tracking slots.
  const anonymousLimiter = config.publicRead || config.publicRpc ? createRateLimiter(config.rateLimit ?? { perSecond: limits.rateLimitDefaultPerSecond, burst: limits.rateLimitDefaultBurst }) : null
  const userConcurrency = createUserConcurrency(config.userConcurrency, enginePool(config))
  const serverKeyRate = config.serverKeyRateLimit ? createRateLimiter(config.serverKeyRateLimit) : null
  const serverKeyConcurrency = config.serverKeyConcurrency ? createServerKeyConcurrency(config.serverKeyConcurrency) : null
  const admitted = createAdmission(enginePool(config), res => {
    res.setHeader('Retry-After', String(limits.overloadRetrySeconds))
    problem(res, 503, 'data_api_overloaded')
  })
  const usage = createUsage(config.usage, { access: accessReport(config) })
  // Change hooks (ADR-20261022121642) borrow free engine slots, never queue.
  const changes = createChangeRelay(config, { upstreamPort, tryAcquire: admitted.tryAcquire })
  // Embeddings (ADR-20261129170000) borrow free engine slots the same way.
  const embedder = createEmbedder(config, { upstreamPort, tryAcquire: admitted.tryAcquire })
  // Scheduled jobs (ADR-20261130160000) wait for an engine slot like requests.
  const jobs = createJobs(config, { upstreamPort })
  const transfers = { active: 0 }
  let hooksRequests = 0
  const server = http.createServer(async (req, res) => {
    const guarded = /^\/__gregale\/contract\/([a-f0-9]{64})(\/rest\/v1\/.*)$/.exec(req.url)
    if (guarded) req.url = guarded[2]
    const bootProbe = isBootProbe(req)
    traceRequest(req, res, bootProbe ? () => {} : log)
    normalizeCredentials(req, config.publishableKey); normalizeProfile(req, config.schemas)
    const origin = req.headers.origin
    if (config.publicReadMaxAge && req.headers.authorization === undefined && req.method !== 'OPTIONS' && !isAuthProxyRequest(req.url)) {
      // Edge-cached public reads are shared across origins, so they cannot vary
      // on Origin. They carry no credentials; any origin may read public rows.
      // Sign-in is not a public read: it keeps the origin allowlist.
      res.setHeader('Access-Control-Allow-Origin', '*')
      res.setHeader('Access-Control-Expose-Headers', 'Content-Range,Preference-Applied,X-Request-Id,Retry-After,X-Gregale-Storage-Version')
    } else if (origin && config.origins.includes(origin)) {
      res.setHeader('Access-Control-Allow-Origin', origin)
      res.setHeader('Vary', 'Origin')
      res.setHeader('Access-Control-Expose-Headers', 'Content-Range,Preference-Applied,X-Request-Id,Retry-After,ETag,X-Gregale-Storage-Version')
    }
    if (req.method === 'OPTIONS') {
      if (!origin || !config.origins.includes(origin)) return problem(res, 403, 'origin_not_allowed')
      res.writeHead(204, { 'Access-Control-Allow-Methods': config.storage || config.authProxy ? 'GET,HEAD,POST,PUT,PATCH,DELETE,OPTIONS' : 'GET,HEAD,POST,PATCH,DELETE,OPTIONS', 'Access-Control-Allow-Headers': 'Authorization,Content-Type,Prefer,Range,Range-Unit,Accept-Profile,Content-Profile,X-Content-Sha256,Apikey,X-Client-Info,X-Supabase-Api-Version,X-Upsert,Cache-Control', 'Access-Control-Max-Age': '600' })
      return res.end()
    }
    if (req.url === '/livez' && req.method === 'GET') return healthResponse(res, 200, { version: 1, live: true })
    if ((req.url === '/healthz' || req.url === readinessPath) && req.method === 'GET') {
      const report = await health.snapshot(admitted.snapshot)
      if (!report.ready) markRequest(res, report.checks.refresh === 'unavailable' ? 'data_api_refresh_unavailable' : 'data_api_unavailable')
      return healthResponse(res, report.ready ? 200 : 503, report)
    }
    // guest-init calls these on loopback; the gateway strips inbound x-faas-*
    // headers, so a public request cannot carry them.
    if (config.lifecycle && req.method === 'POST' && req.url === lifecyclePaths.beforeCheckpoint && req.headers['x-faas-before-checkpoint'] === '1') {
      try { await config.lifecycle.beforeCheckpoint() } catch { return problem(res, 503, 'data_api_unavailable') }
      res.writeHead(204)
      return res.end()
    }
    if (config.lifecycle && req.method === 'POST' && req.url === lifecyclePaths.afterRestore && req.headers['x-faas-after-restore'] === '1') {
      config.lifecycle.afterRestore()
      res.writeHead(204)
      return res.end()
    }
    // A drain schedule's platform cron (ADR-20261022121642 amendment 1) wakes
    // a parked API so changes other writers recorded meanwhile publish. Only
    // invocations the platform dispatches qualify (platformCron); the answer is
    // delivery counts, and a drain publishes nothing that would not publish.
    // The same schedule embeds rows queued while parked (ADR-20261129170000
    // amendment 1); both drains share the wait.
    if (req.method === 'POST' && req.url === changeHooksDrainPath && platformCron(req)) {
      if (!changes && !embedder) return problem(res, 409, 'data_api_change_hooks_off')
      const [state, embedded] = await Promise.all([changes?.drain(limits.changeHooksDrainWaitMs), embedder?.drain(limits.changeHooksDrainWaitMs)])
      const embeddings = embedded ? { embeddings: { tables: embedded.tables.map(t => ({ table: t.table, pending: t.pending, failed: t.failed })) } } : {}
      if (changes && !state) return problem(res, 503, 'data_api_change_hooks_unavailable')
      if (state?.refused) return problem(res, 409, 'data_api_change_hooks_not_production')
      if (embedder && !embedded) return problem(res, 503, 'data_api_embeddings_unavailable')
      if (!state) return healthResponse(res, 200, { version: 1, ...embeddings })
      return healthResponse(res, state.publishing === 'retrying' ? 503 : 200, { version: 1, pending: state.pending, failed: state.failed, publishing: state.publishing,
        ...(state.oldestPendingAt ? { oldest_pending_at: state.oldestPendingAt } : {}), ...embeddings })
    }
    // A scheduled job's platform cron names a job the owner defined; the
    // definition, not the request, chooses the function, args and subject.
    if (req.method === 'POST' && req.url.startsWith('/__gregale/jobs/') && platformCron(req)) {
      const parsed = jobRequest(req.url)
      if (!parsed || !jobs) return problem(res, 404, 'data_api_job_unknown', { detail: 'no scheduled jobs are defined; add one with gregale data-api cron add' })
      return admitted(req, res, async () => {
        const answer = await jobs.run(parsed, requestID(res))
        markJob(res, { name: parsed.name, function: answer.body.function, error: answer.body.error?.code })
        if (answer.status === 200) return healthResponse(res, 200, answer.body)
        const { code, ...extra } = answer.body
        return problem(res, answer.status, code, extra)
      })
    }
    // Sign-in on the Data API's URL for supabase-js (ADR-20261208120000):
    // forwarded to the bound Auth app, not Data API usage.
    if (isAuthProxyRequest(req.url)) {
      if (!config.authProxy) return problem(res, 404, 'not_found')
      return proxyAuth(req, res, config.authProxy, problem, fetch, config.authForwardSecret)
    }
    // Health checks, preflights and the platform's boot probe are not usage.
    const counted = bootProbe ? undefined : usage?.start(res)
    // A storage-js signed URL carries its own authority to the bucket.
    if (!config.storageUnavailable && isSignedObjectRequest(req, config.storage)) return serveSignedObject(req, res, config.storage, problem, objectURL)
    // Keep the access gate current with the owner's migrations (amendment 1).
    config.accessSafety?.maybeRefresh()
    // File storage (ADR-20261021101510) shares REST's credentials and admission.
    let storage = null
    const hooksOperation = !guarded && ({ '/__gregale/hooks/status': 'status', '/__gregale/hooks/drain': 'drain' })[req.url]
    const indexes = !guarded && req.url === indexesPath
    if (hooksOperation && req.headers.authorization === undefined) return problem(res, 404, 'not_found')
    if (hooksOperation && req.method !== (hooksOperation === 'status' ? 'GET' : 'POST')) return problem(res, 405, 'method_not_allowed')
    if (config.storage && req.url.startsWith('/storage/v1/') && !guarded) {
      // A missing or unsafe storage_objects table disables storage, not the API.
      if (config.storageUnavailable) return problem(res, 503, 'storage_unavailable')
      storage = storageRoute(req, config.storage)
      if (storage.code) { const { code: _, ...fields } = supabaseError(storage.status, storage.code); return problem(res, storage.status, storage.code, storage.compat ? { ...supabaseError(storage.status, storage.code), gregale_code: storage.code } : fields) }
    } else if (!hooksOperation && !indexes && !req.url.startsWith('/rest/v1/') && !['/openapi.json', '/openapi-3.1.json', '/__gregale/schema'].includes(req.url)) return problem(res, 404, 'not_found')
    const writes = storage ? storage.write : !['GET', 'HEAD'].includes(req.method)
    // A committed write may have recorded changes: publish them promptly.
    if (changes && writes) res.once('finish', () => { if (res.statusCode < 300) changes.kick() })
    // A committed write may have queued rows to embed.
    if (embedder && writes) res.once('finish', () => { if (res.statusCode < 300) embedder.kick() })
    let rpc
    if (req.url.startsWith('/rest/v1/')) {
      const raw = req.url.slice('/rest/v1/'.length).split('?')[0]
      let path
      try { path = decodeURIComponent(raw) } catch { return problem(res, 400, 'invalid_path') }
      // Only the change event relay reads its tables, over loopback, and only
      // a knowledge base's functions read its tables.
      if ([...relayTables, ...embedTables, uploadTable].includes(path) || isKnowledgeTable(path) || namesKnowledgeTable(req.url)) return problem(res, 404, 'not_found')
      if (path.includes('/')) {
        const match = /^rpc\/([a-z][a-z0-9_]{0,62})$/.exec(path)
        const read = ['GET', 'HEAD'].includes(req.method)
        const schema = req.headers[read ? 'accept-profile' : 'content-profile'] ?? config.schemas[0]
        if (raw !== path || !match) return problem(res, 404, 'not_found')
        rpc = { schema, name: match[1] }
        if (!guarded && !config.functions?.some(f => f.schema === rpc.schema && f.name === rpc.name)) return problem(res, 404, 'not_found')
        // Public functions and server keys take GET, which PostgREST runs
        // read-only; the MCP read tools call functions that way.
        if (req.method !== 'POST' && !(read && (publicRpcListed(config, rpc) || /^Bearer gdsk_/i.test(req.headers.authorization ?? '')))) return problem(res, 405, 'method_not_allowed')
      }
    }
    if (!storage && !['GET', 'HEAD', 'POST', 'PATCH', 'DELETE'].includes(req.method)) return problem(res, 405, 'method_not_allowed')
    if ((indexes || ['/__gregale/schema', '/openapi.json', '/openapi-3.1.json'].includes(req.url)) && req.method !== 'GET') return problem(res, 405, 'method_not_allowed')
    const token = req.headers.authorization?.match(/^Bearer ([^\s]+)$/i)?.[1]
    let access = 'user', serverKeySlot = null, serverKeyPermissions = null, subject = null, tenant = null, agent = null, publicCache = null
    if (req.headers.authorization === undefined) {
      // Never downgrade a present but invalid credential to anonymous access.
      const target = storage ? storageAnonymousTarget(storage, config) : rpc ? publicRpcTarget(req, config, rpc) : publicReadTarget(req, config)
      if (target.code === 'public_rpc_requires_get') res.setHeader('Allow', 'GET, HEAD')
      if (target.code) return problem(res, { public_read_not_allowed: 403, public_rpc_requires_get: 405, data_api_public_read_unsafe: 503, data_api_public_rpc_unsafe: 503 }[target.code] ?? 401, target.code)
      access = 'anonymous'
      publicCache = storage ? null : publicReadCache(req, config, target)
    } else if (!token) return problem(res, 401, 'token_required')
    else if (token.startsWith('gdsk_')) {
      access = 'server'
      if (req.headers.origin !== undefined) return problem(res, 403, 'server_key_browser_forbidden')
      serverKeySlot = matchServerKey(config.serverKeys, token)
      const customer = serverTenant(req.headers['x-gregale-tenant'])
      const named = serverSubject(customer.tenant ? utf8Header(req.headers['x-gregale-subject']) : req.headers['x-gregale-subject'])
      const listed = serverAgent(req.headers['x-gregale-agent'])
      if (!serverKeySlot || named.invalid || customer.invalid || listed.invalid) return problem(res, 401, 'token_invalid')
      subject = named.subject
      tenant = customer.tenant
      agent = listed.agent
      serverKeyPermissions = config.serverKeys.find(entry => entry.slot === serverKeySlot).permissions
    }
    markAccess(res, { kind: access, ...(serverKeySlot ? { server_key_slot: serverKeySlot, ...(serverKeyPermissions ? { server_key_restricted: true } : {}) } : {}) })
    if (serverKeyPermissions && !(storage ? storageServerKeyAllows(storage, serverKeyPermissions, config) : serverKeyAllows(req, serverKeyPermissions, config, rpc))) return problem(res, 403, 'server_key_permission_denied')
    if (hooksOperation && (access !== 'server' || serverKeyPermissions || origin)) return problem(res, 403, 'hooks_owner_required')
    // The index inventory is for the owner (apid's MCP key), like hooks.
    if (indexes && (access !== 'server' || serverKeyPermissions || origin)) return problem(res, 403, 'data_api_indexes_owner_required')
    if (access === 'server' && config.readOnly === true && writes) return problem(res, 403, 'read_only_identity')
    // Server keys skip per-user budgets but have their own (ADR-20261021180534).
    if (access === 'server' && serverKeyRate && !admitServerKeyRate(serverKeyRate, serverKeySlot, res, problem)) return
    // Owner caps are checked before admission, against month-to-date totals.
    const cap = usage?.capReached(access)
    if (cap) {
      if (counted) counted.capped = true
      res.setHeader('Retry-After', String(cap.retryAfter))
      return problem(res, 429, 'data_api_monthly_cap_reached', { cap: cap.name, limit: cap.limit, observed: cap.observed, docs: 'https://gregale.dev/docs/data-api-reference#usage-and-monthly-caps' })
    }
    const declared = Number(req.headers['content-length'] ?? 0)
    if (storage?.action === 'upload' || storage?.action === 'sessionPart') {
      // The bucket stores exactly the size the owner's policy approved.
      if (req.headers['content-length'] === undefined || req.headers['transfer-encoding'] !== undefined) return problem(res, 411, 'storage_length_required')
      if (!Number.isSafeInteger(declared) || declared < 0) return problem(res, 400, 'storage_invalid_length')
      // A storage-js FormData upload carries its form fields around the file.
      const maxBytes = storage.action === 'sessionPart' ? limits.storageChunkBytes : config.storage.maxObjectBytes + (storage.multipart ? limits.storageMultipartOverheadBytes : 0)
      if (declared > maxBytes) return problem(res, 413, 'storage_object_too_large', { limit: maxBytes, observed: declared })
    } else if (!Number.isSafeInteger(declared) || declared < 0 || declared > limits.bodyBytes) return problem(res, 413, 'request_too_large')
    // A server-key lease spans admission's queue too, and settles even when
    // admission never runs the handler.
    const serverKeyLease = access === 'server' && serverKeyConcurrency ? await admitServerKeyConcurrency(serverKeyConcurrency, req, res, problem) : null
    if (serverKeyLease === false) return
    return admitted(req, res, async release => {
      const deadline = createDeadline(req, res, () => {
        if (!res.headersSent) res.setHeader('Connection', 'close')
        problem(res, 504, 'request_deadline_exceeded')
      })
      // Server-key leases settle exactly as user leases do.
      let userLease = serverKeyLease ?? undefined
      try {
        if (hooksOperation) {
          if (!changes) return problem(res, 503, 'change_hooks_unavailable')
          if (hooksRequests >= limits.changeEventsOwnerRequests) { res.setHeader('Retry-After','1'); return problem(res,503,'change_hooks_busy') }
          // The relay acquires its own free SQL slots. Release this HTTP
          // admission before waiting, including when the pool has one slot.
          release()
          deadline.stop()
          hooksRequests++
          try {
            if (hooksOperation === 'drain') await changes.cycle()
            const status = await changes.status()
            if (!status) return problem(res, 503, 'change_hooks_observation_unavailable')
            return healthResponse(res, 200, { version: 1, ...status })
          } finally { hooksRequests-- }
        }
        if (indexes) {
          try {
            if (!deadline.enter('readiness')) return
            const inventory = await readIndexes(config.connection, config.snapshot)
            if (!deadline.check()) return
            return healthResponse(res, 200, inventory)
          } catch { if (deadline.check()) problem(res, 503, 'data_api_indexes_unavailable'); return }
        }
        let payload, concurrencyKey = null
        if (access === 'user') {
          try { payload = await verify(token) } catch {
            if (deadline.check()) problem(res, 401, 'token_invalid')
            return
          }
          if (!deadline.check()) return
          if (typeof payload.sub !== 'string' || !payload.sub || typeof payload.exp !== 'number') return problem(res, 401, 'token_invalid')
          if (payload.gregale_read_only !== undefined && typeof payload.gregale_read_only !== 'boolean') return problem(res, 401, 'token_invalid')
          if (!admitRateLimit(rateLimiter, payload.sub, res, problem)) return
          if (sharedBudget) {
            const refusal=await sharedBudget(payload,deadline.signal)
            if(!deadline.check())return
            if(refusal){
              if(refusal.retry)res.setHeader('Retry-After',String(refusal.retry))
              return problem(res,refusal.status,refusal.code,{reason:'shared_tenant',...(refusal.status===429?{limit:{requests:config.sharedBudget.requests,window_seconds:config.sharedBudget.window_seconds},observed:{available_requests:0},docs:'https://gregale.dev/docs/data-api-reference#shared-request-budgets'}:{})})
            }
          }
          if ((config.readOnly === true || payload.gregale_read_only === true) && writes) return problem(res, 403, 'read_only_identity')
          // Storage authorizes through storage_objects' own RLS policies.
          const denial = storage ? null : rowSecurityDenial(req, config, rpc)
          if (denial) return problem(res, denial.status, denial.code)
          concurrencyKey = payload.sub
        } else if (access === 'anonymous') {
          const client = anonymousClient(req, anonymousLimiter, userConcurrency)
          if (!admitRateLimit(anonymousLimiter, client, res, problem)) return
          concurrencyKey = client
        }
        if (guarded) {
          if (!/^[a-f0-9]{64}$/.test(servingFingerprint ?? '')) return problem(res, 503, 'serving_contract_unavailable')
          if (guarded[1] !== servingFingerprint && !acceptedFingerprints.has(guarded[1])) return problem(res, 409, 'schema_contract_mismatch')
          if (rpc && !config.functions?.some(f => f.schema === rpc.schema && f.name === rpc.name)) return problem(res, 404, 'not_found')
        }
        // Trusted server keys skip per-user budgets, never HTTP admission.
        if (concurrencyKey !== null) {
          userLease = admitUserConcurrency(userConcurrency, concurrencyKey, req, res, problem)
          if (userLease === false) return
        }
        // Only an admitted request counts toward usage and monthly caps
        // (ADR 20261019102108): one past its credential, rate, row-security
        // and concurrency checks. Refusals before here count as rejected, so
        // invalid tokens or a throttled flood cannot use up an owner's cap.
        if (req.url.startsWith('/rest/v1/')) markQueryShape(req, res, config)
        if (req.url === '/__gregale/schema') {
          if (counted) counted.access = access
          if (!/^[a-f0-9]{64}$/.test(servingFingerprint ?? '')) return problem(res, 503, 'serving_contract_unavailable')
          try {
            if (!deadline.enter('refresh')) return
            if (config.refreshStatus) userLease?.dispatched()
            const gate = config.refreshStatus ? await config.refreshStatus(req.headers['x-gregale-refresh-token']) : null
            userLease?.completed()
            if (!deadline.enter('readiness')) return
            return await readiness(res, health, { version: 1, fingerprint: servingFingerprint, ...(gate ? { refresh_protocol: 1, refresh_paused: gate.paused, refresh_verified: gate.owns_pause === true, refresh_fingerprint: gate.fingerprint } : {}) }, deadline, userLease)
          } catch { return problem(res, 503, 'data_api_refresh_unavailable') }
        }
        if (!await admitRefreshRequest(config, req, res, deadline, userLease)) return
        // After a restore the engine reconnects; wait for it within the deadline.
        if (config.lifecycle && !await config.lifecycle.ready(deadline.expiresAt - Date.now())) {
          if (deadline.check()) problem(res, 503, 'data_api_unavailable')
          return
        }
        if (config.accessSafety && !await config.accessSafety.ready(deadline.expiresAt - Date.now())) {
          return problem(res, 503, 'data_api_unavailable', { reason: 'access_safety' })
        }
        // A restore may have changed safety while this request waited. Make
        // the final authorization decision against the refreshed generation.
        if (access === 'user' && !storage) {
          const denial = rowSecurityDenial(req, config, rpc)
          if (denial) return problem(res, denial.status, denial.code)
        } else if (access === 'anonymous') {
          const target = storage ? storageAnonymousTarget(storage, config) : rpc ? publicRpcTarget(req, config, rpc) : publicReadTarget(req, config)
          if (target.code) return problem(res, { public_read_not_allowed: 403, data_api_public_read_unsafe: 503, data_api_public_rpc_unsafe: 503 }[target.code] ?? 401, target.code)
          publicCache = storage ? null : publicReadCache(req, config, target)
        }
        if (counted) counted.access = access
        if (!deadline.enter('signing')) return
        // Only the binding login may become the SQL role. External role claims
        // cannot select an administrator, owner or another application's role.
        const expires = Math.ceil(Date.now() / 1000) + Math.ceil(limits.queryMs / 1000) + 5
        const claims = access === 'user' ? { ...payload, role: config.role } : { role: config.role, exp: expires, ...(subject !== null ? { sub: subject } : {}) }
        // Access kinds, the server-key slot and storage writes are gateway-owned
        // claims: storage_objects' guard trusts gregale_storage.
        delete claims.gregale_server_key
        delete claims.gregale_storage
        delete claims.gregale_storage_actor
        claims.gregale_access = access
        // Row history (ADR-20261130180000) records the request a change came from.
        delete claims.gregale_request_id
        claims.gregale_request_id = requestID(res)
        if (serverKeySlot) claims.gregale_server_key = serverKeySlot
        // The listed MCP agent (ADR-20261205134954) is gateway-owned too: a
        // user's JWT can never claim to be an agent.
        delete claims.gregale_agent
        if (agent !== null) claims.gregale_agent = agent
        // The tenant a server key names (ADR-20270101112429), never a user's.
        delete claims.gregale_server_tenant
        if (tenant !== null) claims.gregale_server_tenant = tenant
        // A caller cannot extend or enable the internal SQL retry deadline.
        delete claims.gregale_sql_deadline
        delete claims.gregale_pipeline_request
        if (config.pipelineReadGate) claims.gregale_pipeline_request = { version: 1, previous_hook: config.pipelinePreviousHook }
        if (config.sqlDeadline) claims.gregale_sql_deadline = { version: 1, expires_at_ms: sqlDeadlineExpiry(deadline.expiresAt), coordinated_refresh: config.coordinatedRefresh === true }
        // Never accept reserved coordination claims from an application JWT.
        if (config.coordinatedRefresh) {
          delete claims.gregale_refresh_hash
          delete claims.gregale_serving_fingerprint
          claims.gregale_serving_fingerprint = servingFingerprint
          const refreshHash = refreshTokenHash(req.headers['x-gregale-refresh-token'])
          if (refreshHash) claims.gregale_refresh_hash = refreshHash
        }
        const key = new TextEncoder().encode(config.secret.toString('base64url'))
        if (storage) {
          // Storage calls PostgREST more than once, after a transfer too, so
          // each call gets a fresh token and SQL deadline.
          const token = write => {
            const fresh = { ...claims, gregale_storage_actor: storageActor(claims), exp: Math.ceil(Date.now() / 1000) + Math.ceil(limits.queryMs / 1000) + 5, ...(write ? { gregale_storage: 'write' } : {}) }
            if (fresh.gregale_sql_deadline) fresh.gregale_sql_deadline = { ...fresh.gregale_sql_deadline, expires_at_ms: sqlDeadlineExpiry(Date.now() + limits.queryMs) }
            return new SignJWT(fresh).setProtectedHeader({ alg: 'HS256' }).sign(key)
          }
          if (!deadline.enter('upstream')) return
          return await handleStorage({ req, res, route: storage, config, token, deadline, release, transfers, client: concurrencyKey, upstreamPort, problem })
        }
        // A search function's query text is embedded here, after every
        // check, so refused requests never spend AI calls.
        const search = rpc && embedder ? embedder.searchTarget(rpc) : null
        let body = null, extraHeaders = null
        if (search) {
          if (!deadline.check()) return
          const read = ['GET', 'HEAD'].includes(req.method)
          let text = null
          if (read) text = new URL(req.url, 'http://127.0.0.1').searchParams.get('query')
          else {
            body = await readBody(req, limits.bodyBytes)
            if (body === null) return problem(res, 413, 'request_too_large')
            try { const args = JSON.parse(body.toString('utf8') || '{}'); if (typeof args?.query === 'string') text = args.query } catch { /* the engine answers */ }
          }
          if (text !== null) {
            if (text.length > limits.embedQueryMaxChars) return problem(res, 422, 'data_api_query_too_long', { limit: limits.embedQueryMaxChars, observed: text.length })
            try { extraHeaders = { [queryEmbeddingHeader]: await embedder.queryHeader(search, text, deadline.signal) } } catch (error) {
              if (!deadline.check()) return
              return problem(res, error instanceof EmbeddingError ? error.status : 503, error instanceof EmbeddingError ? error.code : 'data_api_embeddings_unavailable')
            }
            if (!deadline.check()) return
          }
        }
        const internal = await new SignJWT(claims).setProtectedHeader({ alg: 'HS256' }).sign(key)
        if (!deadline.check()) return
        proxy(req, res, internal, upstreamPort, config, guarded ? `/__gregale/contract/${guarded[1]}/rest/v1` : '/rest/v1', deadline, userLease, guarded ? null : publicCache, { body, extraHeaders })
      } catch { problem(res, 503, 'data_api_unavailable') }
      finally { if (userLease) userLease.settled() }
    }).finally(() => serverKeyLease?.settled())
  })
  server.usage = usage
  server.changes = changes
  // The engine's owner calls this when the engine stops, starts, reloads or
  // is restored, so /healthz never answers for an engine that is gone.
  server.invalidateHealth = () => health.invalidate()
  server.embedder = embedder
  server.on('close', () => { usage?.stop(); changes?.stop(); embedder?.stop() })
  return server
}

// A deliberate pause is an admission decision, not an engine failure.
// PostgREST recovers its pool/schema cache for HTTP 503 responses, so block
// known paused traffic here. Its SQL pre-request hook still fences races.
async function admitRefreshRequest(config, req, res, deadline, userLease) {
  if (!config.coordinatedRefresh) return true
  try {
    if (!deadline.enter('refresh')) return false
    if (typeof config.refreshStatus !== 'function') throw new Error('Refresh reader unavailable')
    userLease?.dispatched()
    const gate = await config.refreshStatus(req.headers['x-gregale-refresh-token'])
    userLease?.completed()
    if (!deadline.check()) return false
    if (!gate || typeof gate.paused !== 'boolean' || !/^[a-f0-9]{64}$/.test(gate.fingerprint ?? '')) throw new Error('Invalid refresh state')
    if (gate.paused && gate.owns_pause !== true) {
      problem(res, 503, 'data_api_refresh_paused')
      return false
    }
    return true
  } catch {
    problem(res, 503, 'data_api_refresh_unavailable')
    return false
  }
}

// platformCron reports a request the platform's cron dispatched. The gateway
// delivers it with x-faas-invocation-source: cron and strips every other
// x-faas-* header, including the x-faas-cron the scheduler stores, so
// checking only that one sent every job and drain to 404 in production. A
// public request can carry neither: the gateway strips inbound x-faas-*.
// x-faas-cron still counts for local serving, which does not strip it.
// An owner's replay of a failed cron run arrives as source replay with the
// gateway's x-faas-invocation-replay-of: cron and runs the job again. A replay
// of anything else (an async invoke someone aimed at a job path) never carries
// it. The job definition, not the request, still chooses what runs.
export function platformCron(req) {
  const source = req.headers['x-faas-invocation-source']
  if (source === 'replay') return req.headers['x-faas-invocation-replay-of'] === 'cron' && Boolean(req.headers['x-faas-invocation-replayed-from'])
  return source === 'cron' || req.headers['x-faas-cron'] === 'true'
}

function problem(res, status, code, extra = {}) {
  if (res.destroyed || res.writableEnded) return
  markRequest(res, code)
  if (res.headersSent) { res.destroy(); return }
  res.writeHead(status, { 'Content-Type': 'application/problem+json', 'Cache-Control': 'no-store' })
  res.end(JSON.stringify({ type: 'about:blank', title: code, status, code, request_id: requestID(res), ...extra }))
}

function healthResponse(res, status, body) {
  if (res.destroyed || res.writableEnded) return
  res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' })
  res.end(JSON.stringify(body))
}

async function readiness(res, health, contract = {}, deadline, userLease) {
  userLease?.dispatched()
  const sql = await health.sql()
  if (sql !== 'unknown') userLease?.completed()
  const ready = sql === 'ready'
  if (deadline && !deadline.check()) return
  if (!ready) markRequest(res, 'data_api_unavailable')
  return healthResponse(res, ready ? 200 : 503, { ready, ...(ready ? contract : {}) })
}

function proxy(req, res, token, port, config, restBasePath, deadline, userLease, publicCache = null, { body = null, extraHeaders = null } = {}) {
  const declared = Number(req.headers['content-length'] ?? 0)
  if (!Number.isSafeInteger(declared) || declared < 0 || declared > limits.bodyBytes) return problem(res, 413, 'request_too_large')
  const headers = { authorization: `Bearer ${token}` }
  // Forward only PostgREST's data contract, never client-supplied internal
  // identity, proxy credentials or hop-by-hop headers.
  for (const name of ['accept', 'content-type', 'prefer', 'range', 'range-unit', 'accept-profile', 'content-profile']) if (req.headers[name]) headers[name] = req.headers[name]
  // Gateway-owned headers, such as a search's query vector.
  if (extraHeaders) Object.assign(headers, extraHeaders)
  // A body the gateway already read (to embed a query) is sent as read.
  if (body) headers['content-length'] = String(body.length)
  const path = ['/openapi.json', '/openapi-3.1.json'].includes(req.url) ? '/' : req.url.slice('/rest/v1'.length)
  if (!deadline.enter('upstream') || !deadline.dispatch()) return
  userLease?.dispatched()
  markDatabaseTimings(res, unknownDatabaseTimings('no_response'))
  // The total deadline owns expiry and aborts this request. A second socket
  // timer can fire early and preempt its stable response and deadline evidence.
  const upstream = http.request({ hostname: '127.0.0.1', port, path, method: req.method, headers, signal: deadline.signal }, response => {
    userLease?.completed()
    if (!deadline.enter('streaming')) { response.destroy(); return }
    markDatabaseTimings(res, parseDatabaseTimings(response.headers['server-timing']))
    response.on('data', () => deadline.check())
    if (req.method === 'GET' && path.split('?')[0] === '/' && response.statusCode === 200) return openAPISpec(response, res, config, restBasePath, deadline, req.url === '/openapi-3.1.json')
    if (response.statusCode >= 400) markRequest(res, 'upstream_error')
    // The engine names a created row from its own root; clients reach it below restBasePath.
    if (typeof response.headers.location === 'string' && response.headers.location.startsWith('/')) response.headers.location = restBasePath + response.headers.location
    streamResponse(response, res, req.method, deadline, problem, publicCache)
  })
  let bytes = 0
  req.on('data', chunk => {
    bytes += chunk.length
    if (bytes > limits.bodyBytes) { problem(res, 413, 'request_too_large'); upstream.destroy() }
  })
  req.on('aborted', () => upstream.destroy())
  res.on('close', () => { if (!res.writableEnded) upstream.destroy() })
  upstream.on('error', () => { if (deadline.check()) problem(res, 503, 'data_api_unavailable') })
  if (body) upstream.end(body)
  else req.pipe(upstream)
}

// readBody reads a request body up to limit bytes, or returns null.
function readBody(req, limit) {
  return new Promise(resolve => {
    const chunks = []
    let bytes = 0
    req.on('data', chunk => {
      bytes += chunk.length
      if (bytes > limit) { resolve(null); req.destroy() } else chunks.push(chunk)
    })
    req.on('end', () => resolve(Buffer.concat(chunks)))
    req.on('error', () => resolve(null))
  })
}

function openAPISpec(response, res, config, restBasePath, deadline, version31 = false) {
  let bytes = 0
  const chunks = []
  response.on('data', chunk => {
    if (!deadline.check()) return
    bytes += chunk.length
    if (bytes > limits.outputBytes) { problem(res, 503, 'schema_document_too_large'); response.destroy(); return }
    chunks.push(chunk)
  })
  response.on('error', () => { if (!res.writableEnded) problem(res, 503, 'data_api_unavailable') })
  response.on('end', () => {
    if (!deadline.check()) return
    try {
      const document = JSON.parse(Buffer.concat(chunks).toString('utf8'))
      // Swagger 2 defaults an omitted host/scheme to the document's origin.
      // The engine's loopback address must not become the public client URL.
      delete document.host
      delete document.schemes
      document.basePath = restBasePath
      const schema = response.req.getHeader('accept-profile') ?? config.schemas[0]
      // The change event, embedding and knowledge base tables are the runtime's, never part of the API.
      for (const table of [...relayTables, ...embedTables, uploadTable, ...Object.keys(document.definitions ?? {}).filter(isKnowledgeTable)]) {
        delete document.paths?.[`/${table}`]
        delete document.definitions?.[table]
        for (const name of Object.keys(document.parameters ?? {})) if (name === `body.${table}` || name.startsWith(`rowFilter.${table}.`)) delete document.parameters[name]
      }
      for (const path of Object.keys(document.paths ?? {})) if (path.startsWith('/rpc/')) {
        if (!config.functions?.some(f => f.schema === schema && f.name === path.slice(5))) delete document.paths[path]
        else for (const method of Object.keys(document.paths[path])) if (method !== 'post' && method !== 'parameters' && !(method === 'get' && publicRpcListed(config, { schema, name: path.slice(5) }))) delete document.paths[path][method]
      }
      const enriched = enrichOpenAPI(document, config.snapshot, schema)
      const output = JSON.stringify(version31 ? openAPI31(enriched) : enriched)
      if (Buffer.byteLength(output) > limits.outputBytes) return problem(res, 503, 'schema_document_too_large')
      if (!deadline.check()) return
      res.writeHead(200, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' })
      addResponseBytes(res, Buffer.byteLength(output))
      res.end(output)
    } catch { problem(res, 503, 'data_api_unavailable') }
  })
}

export async function main(env = process.env) {
  const config = await startupStage('configuration', 'data_api_configuration_invalid', () => ({...runtimeConfig(env, { memoryBytes: totalmem() }), sharedBudget: sharedBudgetConfig(env)}))
  configureSlowQueries(config.slowQueryMs)
  if (config.connectionObservation || config.sqlDeadline) {
    await startupStage('engine', 'data_api_configuration_invalid', async () => {
      const { stdout } = await promisify(execFile)(env.DATA_API_POSTGREST_BIN || '/usr/local/bin/postgrest', ['--version'], { timeout: limits.connectionReportMs, maxBuffer: limits.healthBytes })
      if (!qualifiedConnectionEngine(stdout)) throw new Error('Unsupported connection observation engine')
    })
  }
  if (config.sqlDeadline) await startupStage('database', 'data_api_configuration_invalid', () => checkSQLDeadlineConnection(config.connection, { coordinatedRefresh: config.coordinatedRefresh }))
  // Inspection connects first, with the full query budget, so a suspended
  // database is awake before the configuration checks run.
  const snapshot = await startupStage('inspection', 'data_api_configuration_invalid', () => inspect(config.connection, config.schemas))
  if (config.readOnly) await startupStage('pipeline', 'data_api_configuration_invalid', () => configurePipelineReadGate(config))
  config.snapshot = snapshot
  config.functions = snapshot.functions
  if (config.publicRead) await bootCheck(() => checkPublicRelations(config.connection, config.publicRead), 'data_api_public_read_unsafe', 'Unsafe public read configuration')
  if (config.storage) {
    // An unsafe table disables storage on its own: REST keeps serving while
    // the owner's migration adds or repairs storage_objects. An unreachable
    // database fails the boot instead, because a disabled storage would be
    // captured in the snapshot every wake restores.
    try { config.storage = Object.freeze({ ...config.storage, maintenance: await checkStorageTable(config.connection, config.storage.schema) }) } catch (error) {
      if (!(error instanceof UnsafeConfiguration)) {
        runtimeFailure('data_api_database_unavailable')
        throw Object.assign(new Error('Database unavailable during startup'), { cause: error, reported: true })
      }
      runtimeFailure('data_api_storage_unsafe')
      config.storageUnavailable = true
    }
  }
  if (config.changeEvents) {
    // Like storage, change hooks fail closed alone: an unsafe outbox turns
    // them off, the API keeps serving and recorded changes wait in the table.
    // An unreachable database fails the boot instead, because hooks turned
    // off here would be captured in the snapshot every wake restores.
    try {
      const { bounded } = await checkChangeEvents(config.connection, config.changeEvents.schema)
      // Hooks installed before the backlog bound still publish; say so once.
      if (!bounded) runtimeFailure('data_api_change_hooks_unbounded')
    } catch (error) {
      if (!(error instanceof UnsafeConfiguration)) {
        runtimeFailure('data_api_database_unavailable')
        throw Object.assign(new Error('Database unavailable during startup'), { cause: error, reported: true })
      }
      runtimeFailure('data_api_change_events_unavailable')
      config.changeEventsUnavailable = true
    }
  }
  // Embeddings fail closed alone, like change hooks: an incomplete queue
  // turns them off and the API keeps serving.
  try { config.embeddingsInstalled = await checkEmbeddings(config.connection, config.schemas[0]) } catch (error) {
    if (!(error instanceof UnsafeConfiguration)) {
      runtimeFailure('data_api_database_unavailable')
      throw Object.assign(new Error('Database unavailable during startup'), { cause: error, reported: true })
    }
    runtimeFailure('data_api_embeddings_failed')
    config.embeddingsInstalled = false
  }
  config.rowSecurity = await loadRowSecurity(config.connection, config.schemas)
  if (config.publicRpc) await bootCheck(() => checkPublicFunctions(config.connection, config.publicRpc, snapshot.functions), 'data_api_public_rpc_unsafe', 'Unsafe public RPC configuration')
  config.fingerprint = fingerprint(snapshot)
  // Reject stale owner policies before starting an engine process.
  servingContracts(config)
  const refresh = config.coordinatedRefresh ? refreshStatusReader(config.connection) : null
  if (refresh) {
    let gate
    try { gate = await refresh.read() } catch (error) { await refresh.close(); throw error }
    if (!gate.paused && gate.fingerprint && gate.fingerprint !== config.fingerprint) { await refresh.close(); throw new Error('Serving refresh contract changed') }
    config.refreshStatus = refresh.read
  }
  const jwks = createRemoteJWKSet(config.auth.jwks, { timeoutDuration: 3000, cacheMaxAge: 300000 })
  config.poolObservation = createPoolObservation(3001, config.engine)
  const verify = tokenVerifier(config.auth, jwks)
  // Avoid inheriting arbitrary PGRST_* overrides from application secrets.
  const childEnv = Object.fromEntries(Object.entries(env).filter(([k]) => !k.startsWith('PGRST_')))
  let server, stopping = false
  // With engine batching the engine reaches the database through a loopback
  // proxy that sends a request's transaction in one round trip (ADR-20261220183129).
  const batching = config.engineBatching && engineBatchingSupported(config.connection) ? createEngineBatching({ connection: config.connection, env }) : null
  if (batching) config.postgrestEnv.PGRST_DB_URI = await batching.listen()
  // Readiness reports whether requests are batched, and the proxy's counts.
  config.engineBatchingStatus = batching ? () => engineBatchingReport(batching.counts())
    : () => (config.engineBatching ? { state: 'direct', reason: 'unsupported_connection' } : { state: 'off' })
  // An engine that exits on its own ends the server; a stopped one does not.
  const engine = createEngine({ bin: env.DATA_API_POSTGREST_BIN || '/usr/local/bin/postgrest', env: { ...childEnv, ...config.postgrestEnv }, readyPort: 3001,
    onExit({ error, code }) {
      if (error) runtimeFailure('data_api_postgrest_start_failed')
      process.exitCode = error ? 1 : stopping ? 0 : (code || 1)
      server.close()
    } })
  // A snapshot must not capture SQL sessions (lifecycle hooks set by the CLI).
  // The access gate read at boot is rechecked while serving and after every
  // restore, so a migration since cannot leave it stale (amendment 1).
  config.accessSafety = createAccessSafety(config)
  // The CLI registers the hooks with a 2 s budget (api.SetDataAPILifecycle);
  // the engine stops within engineStopGraceMs of it.
  const checkpointFlushMs = engineStopGraceMs
  config.lifecycle = {
    ready: async waitMs => {
      const started = Date.now()
      return await engine.ready(waitMs) && await config.accessSafety.ready(waitMs - (Date.now() - started))
    },
    // Usage counted since the last report would be dropped by the restore
    // check, so it is reported before the snapshot, within the hook's budget;
    // a report still in flight keeps its id and is applied once.
    // The snapshot carries no health answer: the engine it described stops here.
    beforeCheckpoint: () => { server?.invalidateHealth(); return Promise.all([engine.stop().then(() => batching?.closeConnections()), refresh?.release(), server?.usage?.flush(checkpointFlushMs)]) },
    afterRestore: () => { server?.invalidateHealth(); void engine.restart(); config.accessSafety.restored() },
  }
  engine.start()
  server = createServer(config, verify)
  void reportNoEmbeddings(config)
  const stopReporting = startConnectionReporter(config)
  server.on('close', stopReporting)
  server.on('close', () => { void refresh?.close() })
  server.on('close', () => { void batching?.close() })
  // Uploads stream for up to a transfer's timeout after the request deadline.
  server.requestTimeout = (config.storage ? limits.storageTransferMs : limits.queryMs) + 5000
  server.headersTimeout = 10000
  // Report the last unreported usage before the process exits.
  for (const signal of ['SIGTERM', 'SIGINT']) process.once(signal, () => { stopping = true; void server.usage?.flush(); server.close(); void engine.stop() })
  process.on('SIGUSR1', () => {
    if (config.coordinatedRefresh) runtimeFailure('data_api_uncoordinated_reload_rejected')
    else { engine.signal('SIGUSR1'); server.invalidateHealth() }
  })
  server.listen(Number(env.PORT || 8080), '0.0.0.0')
}

// bootCheck runs a startup check, reporting an unsafe configuration apart
// from a database the runtime could not reach.
async function bootCheck(check, unsafeEvent, unsafeMessage) {
  try { await check() } catch (error) {
    const unsafe = error instanceof UnsafeConfiguration
    runtimeFailure(unsafe ? unsafeEvent : 'data_api_database_unavailable', { stage: 'database', error })
    throw Object.assign(new Error(unsafe ? unsafeMessage : 'Database unavailable during startup'), { cause: error, reported: true })
  }
}

// startupStage reports which startup step failed and a safe reason before the
// process exits, so a crash during snapshot_prepare is diagnosable from the
// deployment log (ChronoLake finding 19). The event stays
// data_api_configuration_invalid, as before; stage and reason are added.
async function startupStage(stage, event, step) {
  try { return await step() } catch (error) {
    if (error?.reported !== true) {
      runtimeFailure(event, { stage, error })
      if (error && typeof error === 'object') error.reported = true
    }
    throw error
  }
}

export function tokenVerifier(auth, keys) {
  return async token => (await jwtVerify(token, keys, { issuer: auth.issuer, audience: auth.audience, algorithms: ['RS256', 'ES256'], requiredClaims: ['sub', 'exp'] })).payload
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) main().catch(error => { if (error?.reported !== true) runtimeFailure('data_api_configuration_invalid', { stage: 'startup', error }); process.exitCode = 1 })
