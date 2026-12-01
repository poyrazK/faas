import test from 'node:test'
import assert from 'node:assert/strict'
import http from 'node:http'
import { createHash } from 'node:crypto'
import { runtimeConfig, embeddingsConfig, limits } from '../config.mjs'
import { createServer } from '../server.mjs'
import { createEmbedder, reportNoEmbeddings, embed, vectorHeader, queryKey, queryEmbeddingHeader, EmbeddingError } from '../embeddings.mjs'

// Embeddings (ADR-20261129170000). The SQL side (queue, version guard,
// claim checks, header-bound query vectors, HNSW use) was run on
// PostgreSQL 16 with pgvector 0.8.0.

const baseEnv = { DATABASE_URL: 'postgres://restricted:p@localhost/db', DATA_API_ISSUER: 'https://issuer.example', DATA_API_JWKS_URL: 'https://issuer.example/jwks', DATA_API_AUDIENCE: 'notes' }
const claimsOf = authorization => JSON.parse(Buffer.from(authorization.split(' ')[1].split('.')[1], 'base64url').toString())
const sha = value => createHash('sha256').update(value).digest('hex')
const listen = async (t, handler) => {
  const server = http.createServer(handler)
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => { server.closeAllConnections(); server.close() })
  return server
}
const readJSON = req => new Promise(resolve => {
  let body = ''
  req.on('data', chunk => { body += chunk })
  req.on('end', () => resolve(body ? JSON.parse(body) : null))
})

test('embeddings call the app\'s AI integration, or an explicit OpenAI-format base', () => {
  assert.equal(embeddingsConfig(baseEnv, ['api']), null)
  assert.equal(embeddingsConfig({ GREGALE_AI_BASE_URL: 'http://127.0.0.1:2774/i/abc' }, ['api']).endpoint, 'http://127.0.0.1:2774/i/abc/v1/embeddings')
  assert.equal(embeddingsConfig({ GREGALE_AI_BASE_URL: 'http://127.0.0.1:2774/i/abc', DATA_API_EMBED_BASE_URL: 'http://127.0.0.1:2774/r/route/' }, ['api']).endpoint, 'http://127.0.0.1:2774/r/route/v1/embeddings')
  assert.equal(embeddingsConfig({ GREGALE_AI_BASE_URL: 'http://127.0.0.1:2774/i/abc' }, ['catalog', 'api']).schema, 'catalog')
  for (const bad of ['ftp://x/', 'http://u:p@127.0.0.1/', 'http://127.0.0.1/?a=1', 'not a url']) {
    assert.throws(() => embeddingsConfig({ GREGALE_AI_BASE_URL: bad }, ['api']), /embeddings configuration/, bad)
  }
  assert.equal(runtimeConfig({ ...baseEnv, GREGALE_AI_BASE_URL: 'http://127.0.0.1:2774/i/abc' }).embeddings.schema, 'api')
})

test('a query vector header is bound to the SHA-256 of model and text, as SQL checks it', () => {
  assert.equal(queryKey('m', 'hello'), sha('m\nhello'))
  assert.equal(vectorHeader('m', 'hello', [0.1234567891234, -2e-7, 1]), `${sha('m\nhello')}:0.123456789,-2e-7,1`)
})

test('embed asks text-embedding-3 models for the column length and checks every vector', async () => {
  const calls = []
  const answer = (status, body) => async (url, options) => { calls.push({ url, options, body: JSON.parse(options.body) }); return new Response(JSON.stringify(body), { status }) }
  const settings = { endpoint: 'http://ai.test/v1/embeddings' }
  const vectors = await embed(settings, { table: 'docs', model: 'text-embedding-3-small', dimensions: 2 }, ['a', 'b'], { kind: 'index',
    fetchImpl: answer(200, { data: [{ index: 1, embedding: [0, 1] }, { index: 0, embedding: [1, 0] }] }) })
  assert.deepEqual(vectors, [[1, 0], [0, 1]], 'answers are matched by index')
  assert.deepEqual(calls[0].body, { model: 'text-embedding-3-small', input: ['a', 'b'], encoding_format: 'float', dimensions: 2 })
  assert.equal(calls[0].options.headers['x-gregale-ai-tags'], 'feature=data-api-index,data_api_table=docs', 'usage is tagged with the table')
  await embed(settings, { model: 'text-embedding-004', dimensions: 2 }, ['a'], { kind: 'search', fetchImpl: answer(200, { data: [{ index: 0, embedding: [1, 0] }] }) })
  assert.equal(calls[1].options.headers['x-gregale-ai-tags'], 'feature=data-api-search', 'no table, no table tag')
  assert.equal(calls[1].body.dimensions, undefined, 'other models are not asked to shorten')
  await assert.rejects(embed(settings, { model: 'm', dimensions: 3 }, ['a'], { fetchImpl: answer(200, { data: [{ index: 0, embedding: [1, 0] }] }) }),
    e => e instanceof EmbeddingError && e.code === 'embedding_dimensions_mismatch' && !e.retryable)
  await assert.rejects(embed(settings, { model: 'm', dimensions: 2 }, ['a'], { fetchImpl: answer(429, {}) }), e => e.retryable && e.status === 503)
  await assert.rejects(embed(settings, { model: 'm', dimensions: 2 }, ['a'], { fetchImpl: answer(403, { code: 'outbound_ai_model_not_allowed' }) }),
    e => !e.retryable && e.code === 'outbound_ai_model_not_allowed')
  await assert.rejects(embed(settings, { model: 'm', dimensions: 2 }, ['a'], { fetchImpl: answer(401, { error: { message: 'x' } }) }), e => e.code === 'embedding_refused_401')
  await assert.rejects(embed(settings, { model: 'm', dimensions: 2 }, ['a'], { fetchImpl: async () => { throw new Error('down') } }), e => e.retryable && e.code === 'data_api_embeddings_unreachable')
})

async function harness(t, { sources, ai, storeStatus = 200, env = {}, status = null, platform = () => new Response(null, { status: 204 }) }) {
  const rpc = []
  const upstream = await listen(t, async (req, res) => {
    const body = await readJSON(req)
    const call = { path: req.url, claims: claimsOf(req.headers.authorization), body, profile: req.headers['content-profile'] ?? req.headers['accept-profile'] }
    rpc.push(call)
    res.setHeader('content-type', 'application/json')
    if (req.url.startsWith('/gregale_embed_targets')) return res.end(JSON.stringify([{ relation_name: 'docs', model: 'text-embedding-3-small', dimensions: 2, match_function: 'match_docs', hybrid_function: 'hybrid_search_docs' }]))
    if (req.url === '/rpc/gregale_embed_claim') return res.end(JSON.stringify(sources.map(row => ({ id: row.id, version: row.version }))))
    if (req.url === '/rpc/gregale_embed_source') return res.end(JSON.stringify(sources))
    if (req.url === '/rpc/gregale_embed_store') { res.statusCode = storeStatus; return res.end('1') }
    if (req.url === '/rpc/gregale_embed_status') return res.end(JSON.stringify(status))
    res.statusCode = 204
    res.end()
  })
  const config = runtimeConfig({ ...baseEnv, GREGALE_AI_BASE_URL: 'http://ai.test/i/abc', ...env })
  config.embeddingsInstalled = true
  const fetches = [], reports = []
  const fetchImpl = async (url, options = {}) => {
    if (String(url).startsWith('http://127.0.0.1:9/oidc/token')) return new Response(JSON.stringify({ token_type: 'Bearer', access_token: 'workload.token.sig' }))
    if (String(url).includes('/v1/runtime/data-api/embedding-status')) { reports.push({ url: String(url), headers: options.headers, body: JSON.parse(options.body) }); return platform() }
    fetches.push({ url, body: JSON.parse(options.body) })
    return ai(JSON.parse(options.body))
  }
  let mono = 1000
  const timers = []
  let waiter = null
  const embedder = createEmbedder(config, { upstreamPort: upstream.address().port, tryAcquire: () => () => {}, fetchImpl, monotonic: () => mono,
    setTimer: (work, delay) => { const timer = { work, delay }; timers.push(timer); waiter?.(timer); return timer }, clearTimer: () => {} })
  t.after(() => embedder.stop())
  const step = () => {
    const next = new Promise(resolve => { waiter = resolve })
    timers.at(-1).work()
    return next
  }
  return { embedder, rpc, fetches, reports, timers, step, advance: ms => { mono += ms } }
}

const okAI = body => new Response(JSON.stringify({ data: body.input.map((_, index) => ({ index, embedding: [index, 1] })) }))

test('the embedder claims rows, embeds their text and stores the vectors', async t => {
  const { embedder, rpc, fetches, step } = await harness(t, { ai: okAI, sources: [
    { id: 1, version: 2, model: 'text-embedding-3-small', dimensions: 2, content: 'Title\n\nBody' },
    { id: 2, version: 1, model: 'text-embedding-3-small', dimensions: 2, content: '   ' },
    { id: 3, version: 1, model: null, dimensions: null, content: null },
  ] })
  const next = await step()
  assert.equal(next.delay, 0, 'a full cycle may have more behind it')
  const paths = rpc.map(call => call.path)
  assert.deepEqual(paths, ['/gregale_embed_targets?select=relation_name,model,dimensions,match_function,hybrid_function', '/rpc/gregale_embed_claim', '/rpc/gregale_embed_source', '/rpc/gregale_embed_store', '/rpc/gregale_embed_settle'])
  for (const call of rpc) assert.deepEqual([call.claims.gregale_access, call.claims.role, call.profile], ['embed', 'restricted', 'api'])
  const [, claim, source, store, settle] = rpc
  assert.match(claim.body.relay, /^embed\.[0-9a-f-]{36}$/)
  assert.deepEqual([claim.body.max_jobs, claim.body.lease_ms], [limits.embedBatch, limits.embedLeaseMs])
  assert.deepEqual(source.body, { relay: claim.body.relay, job_ids: [1, 2, 3] })
  assert.equal(fetches.length, 1)
  assert.equal(fetches[0].url, 'http://ai.test/i/abc/v1/embeddings')
  assert.deepEqual(fetches[0].body.input, ['Title\n\nBody'], 'only rows with text reach the model')
  assert.deepEqual(store.body, { relay: claim.body.relay, results: [{ id: 2, version: 1, embedding: null }, { id: 1, version: 2, embedding: [0, 1] }] })
  assert.deepEqual(settle.body, { relay: claim.body.relay, done: [3], failed: [], retry_after_ms: 0 })
  assert.deepEqual(embedder.searchTarget({ schema: 'api', name: 'match_docs' }), { table: 'docs', model: 'text-embedding-3-small', dimensions: 2 })
  assert.equal(embedder.searchTarget({ schema: 'other', name: 'match_docs' }), null)
  assert.equal(embedder.searchTarget({ schema: 'api', name: 'save_note' }), null)
  // ADR-20261129190000: hybrid search embeds its query text for the same table.
  assert.deepEqual(embedder.searchTarget({ schema: 'api', name: 'hybrid_search_docs' }), { table: 'docs', model: 'text-embedding-3-small', dimensions: 2 })
})

test('a refused model fails its rows; an unreachable gateway retries them later', async t => {
  const rows = [{ id: 1, version: 1, model: 'text-embedding-3-small', dimensions: 2, content: 'a' }]
  const refused = await harness(t, { sources: rows, ai: () => new Response(JSON.stringify({ code: 'outbound_ai_model_not_allowed' }), { status: 403 }) })
  await refused.step()
  assert.deepEqual(refused.rpc.at(-1).body.failed, [{ id: 1, code: 'outbound_ai_model_not_allowed' }])
  assert.equal(refused.rpc.at(-1).body.retry_after_ms, 0)
  const down = await harness(t, { sources: rows, ai: () => new Response('{}', { status: 503 }) })
  const next = await down.step()
  const settle = down.rpc.at(-1)
  assert.deepEqual([settle.body.failed, settle.body.done], [[], []])
  assert.ok(settle.body.retry_after_ms > 0 && next.delay > 0, 'transient failures back off')
})

test('the embedder spends at most its rows per minute', async t => {
  const { embedder, rpc, advance } = await harness(t, { ai: okAI, sources: Array.from({ length: limits.embedBatch }, (_, i) => ({ id: i + 1, version: 1, model: 'text-embedding-3-small', dimensions: 2, content: 'x' })) })
  for (let cycle = 0; cycle < Math.ceil(limits.embedRowsPerMinute / limits.embedBatch) + 2; cycle++) await embedder.cycle()
  const claims = rpc.filter(call => call.path === '/rpc/gregale_embed_claim').reduce((sum, call) => sum + call.body.max_jobs, 0)
  assert.ok(claims <= limits.embedRowsPerMinute, `claimed ${claims} rows without time passing`)
  advance(60000)
  const before = rpc.length
  await embedder.cycle()
  assert.ok(rpc.slice(before).some(call => call.path === '/rpc/gregale_embed_claim'), 'tokens refill with time')
})

// One model may embed two tables at different dimensions: a query vector
// cached for one is never sent to the other's match function.
test('the query cache keeps one model\'s dimensions apart', async t => {
  const config = runtimeConfig({ ...baseEnv, GREGALE_AI_BASE_URL: 'http://ai.test/i/abc' })
  config.embeddingsInstalled = true
  const calls = []
  const embedder = createEmbedder(config, { upstreamPort: 9, tryAcquire: () => null,
    fetchImpl: async (_, o) => { const body = JSON.parse(o.body); calls.push(body.dimensions); return new Response(JSON.stringify({ data: [{ index: 0, embedding: Array(body.dimensions).fill(0.5) }] })) },
    setTimer: () => ({}), clearTimer: () => {} })
  t.after(() => embedder.stop())
  const small = await embedder.queryHeader({ model: 'text-embedding-3-small', dimensions: 2 }, 'refund')
  const large = await embedder.queryHeader({ model: 'text-embedding-3-small', dimensions: 3 }, 'refund')
  assert.deepEqual(calls, [2, 3])
  assert.equal(small.split(':')[1].split(',').length, 2)
  assert.equal(large.split(':')[1].split(',').length, 3)
  await embedder.queryHeader({ model: 'text-embedding-3-small', dimensions: 3 }, 'refund')
  assert.deepEqual(calls, [2, 3], 'the same table\'s repeat comes from the cache')
})

test('without an AI integration the embedder waits and searches answer 503', async t => {
  const config = runtimeConfig(baseEnv)
  config.embeddingsInstalled = true
  const timers = []
  const embedder = createEmbedder(config, { upstreamPort: 9, tryAcquire: () => null, setTimer: (work, delay) => { timers.push(delay); return {} }, clearTimer: () => {} })
  t.after(() => embedder.stop())
  await assert.rejects(embedder.queryHeader({ model: 'm', dimensions: 2 }, 'hello'), e => e.status === 503 && e.code === 'data_api_embeddings_unconfigured')
  assert.equal(createEmbedder({ ...config, embeddingsInstalled: false }, {}), null, 'no queue, no embedder')
})

test('a search function\'s query text is embedded once and sent to SQL in a gateway-owned header', async t => {
  const key = 'gdsk_' + 'k'.repeat(43)
  const aiCalls = []
  const ai = await listen(t, async (req, res) => {
    const body = await readJSON(req)
    aiCalls.push(body)
    res.setHeader('content-type', 'application/json')
    res.end(JSON.stringify({ data: [{ index: 0, embedding: [0.5, -0.25] }] }))
  })
  const received = []
  const upstream = await listen(t, async (req, res) => {
    const body = await readJSON(req)
    res.setHeader('content-type', 'application/json')
    if (req.url.startsWith('/gregale_embed_targets')) return res.end(JSON.stringify([{ relation_name: 'docs', model: 'text-embedding-3-small', dimensions: 2, match_function: 'match_docs' }]))
    if (req.url.startsWith('/rpc/gregale_embed_')) return res.end('[]')
    received.push({ method: req.method, url: req.url, header: req.headers[queryEmbeddingHeader], body })
    res.end('[]')
  })
  const config = runtimeConfig({ ...baseEnv, GREGALE_AI_BASE_URL: `http://127.0.0.1:${ai.address().port}/i/abc`, DATA_API_SERVER_KEY_A_SHA256: sha(key) })
  config.functions = [{ schema: 'api', name: 'match_docs' }, { schema: 'api', name: 'save_note' }]
  config.embeddingsInstalled = true
  config.fingerprint = 'f'.repeat(64)
  const server = createServer(config, async token => { if (token !== 'valid') throw Error(); return { sub: 'alice', exp: Math.floor(Date.now() / 1000) + 60 } }, upstream.address().port)
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => { server.closeAllConnections(); server.close() })
  for (let i = 0; i < 100 && !server.embedder.searchTarget({ schema: 'api', name: 'match_docs' }); i++) await new Promise(resolve => setTimeout(resolve, 20))
  const base = `http://127.0.0.1:${server.address().port}/rest/v1`
  const expected = `${sha('text-embedding-3-small\nrefund policy')}:0.5,-0.25`

  const post = await fetch(`${base}/rpc/match_docs`, { method: 'POST', headers: { Authorization: 'Bearer valid', 'Content-Type': 'application/json', [queryEmbeddingHeader]: 'forged:1,1' },
    body: JSON.stringify({ query: 'refund policy', match_count: 3 }) })
  assert.equal(post.status, 200)
  assert.deepEqual(received.at(-1), { method: 'POST', url: '/rpc/match_docs', header: expected, body: { query: 'refund policy', match_count: 3 } }, 'the body is forwarded as sent')
  assert.deepEqual(aiCalls.at(-1).input, ['refund policy'])
  assert.equal(aiCalls.at(-1).dimensions, 2)

  // The MCP read tool calls functions by GET with a server key.
  const get = await fetch(`${base}/rpc/match_docs?query=refund%20policy`, { headers: { Authorization: `Bearer ${key}` } })
  assert.equal(get.status, 200)
  assert.equal(received.at(-1).header, expected)
  assert.equal(aiCalls.length, 1, 'a repeated query comes from the cache')

  const vector = await fetch(`${base}/rpc/match_docs`, { method: 'POST', headers: { Authorization: 'Bearer valid', 'Content-Type': 'application/json' }, body: JSON.stringify({ query_embedding: [1, 0] }) })
  assert.equal(vector.status, 200)
  assert.equal(received.at(-1).header, undefined, 'a vector argument needs no embedding')
  const other = await fetch(`${base}/rpc/save_note`, { method: 'POST', headers: { Authorization: 'Bearer valid', 'Content-Type': 'application/json', [queryEmbeddingHeader]: 'forged:1,1' }, body: JSON.stringify({ query: 'x' }) })
  assert.equal(other.status, 200)
  assert.equal(received.at(-1).header, undefined, 'a client never sets the header')
  const long = await fetch(`${base}/rpc/match_docs`, { method: 'POST', headers: { Authorization: 'Bearer valid', 'Content-Type': 'application/json' }, body: JSON.stringify({ query: 'x'.repeat(limits.embedQueryMaxChars + 1) }) })
  assert.equal(long.status, 422)
  assert.equal((await long.json()).code, 'data_api_query_too_long')
  assert.equal((await fetch(`${base}/rpc/match_docs?query=x`, { headers: { Authorization: 'Bearer valid' } })).status, 405, 'user tokens still call functions by POST')
  for (const table of ['gregale_embed_jobs', 'gregale_embed_targets']) assert.equal((await fetch(`${base}/${table}`, { headers: { Authorization: `Bearer ${key}` } })).status, 404, table)
})

test('the embedder reports progress through usage reporting, at most once an interval', async t => {
  const status = { version: 1, tables: [{ table: 'docs', model: 'text-embedding-3-small', pending: 3, failed: 1, oldest_pending_at: '2026-11-29T10:00:00+00:00', last_failure_code: 'embedding_refused_401' }] }
  const usageEnv = { DATA_API_USAGE_URL: 'https://api.gregale.test/', FAAS_WORKLOAD_IDENTITY_ENDPOINT: 'http://127.0.0.1:9/oidc/token' }
  const { embedder, reports, advance } = await harness(t, { ai: okAI, sources: [], env: usageEnv, status })
  await embedder.cycle()
  assert.equal(reports.length, 1)
  assert.equal(reports[0].url, 'https://api.gregale.test/v1/runtime/data-api/embedding-status')
  assert.equal(reports[0].headers.Authorization, 'Bearer workload.token.sig')
  assert.deepEqual(reports[0].body, { version: 1, tables: [{ table: 'docs', model: 'text-embedding-3-small', pending: 3, failed: 1, oldest_pending_at: '2026-11-29T10:00:00.000Z', last_failure_code: 'embedding_refused_401' }] })
  await embedder.cycle()
  assert.equal(reports.length, 1, 'no second report within the interval')
  advance(limits.embedReportIntervalMs)
  await embedder.cycle()
  assert.equal(reports.length, 1, 'an unchanged report waits for the heartbeat')
  advance(limits.embedReportHeartbeatMs)
  await embedder.cycle()
  assert.equal(reports.length, 2)
  const refused = await harness(t, { ai: okAI, sources: [], env: usageEnv, status, platform: () => new Response(null, { status: 404 }) })
  await refused.embedder.cycle()
  refused.advance(limits.embedReportHeartbeatMs)
  await refused.embedder.cycle()
  assert.equal(refused.reports.length, 1, 'a platform without the route is not asked again')
  const silent = await harness(t, { ai: okAI, sources: [], status })
  await silent.embedder.cycle()
  assert.equal(silent.reports.length, 0, 'no usage reporting, no progress reports')
})

test('a runtime without an embedding queue reports no embedded tables once', async () => {
  const usageEnv = { DATA_API_USAGE_URL: 'https://api.gregale.test/', FAAS_WORKLOAD_IDENTITY_ENDPOINT: 'http://127.0.0.1:9/oidc/token' }
  const sent = []
  const fetchImpl = async (url, options) => {
    if (String(url).includes('/oidc/token')) return Response.json({ token_type: 'Bearer', access_token: 't' })
    sent.push({ url: String(url), body: JSON.parse(options.body) })
    return new Response(null, { status: 204 })
  }
  const config = runtimeConfig({ ...baseEnv, ...usageEnv })
  config.embeddingsInstalled = false
  assert.equal(await reportNoEmbeddings(config, { fetchImpl }), 204)
  assert.deepEqual(sent, [{ url: 'https://api.gregale.test/v1/runtime/data-api/embedding-status', body: { version: 1, tables: [] } }],
    'a report left by an earlier release no longer keeps the drain schedule')
  config.embeddingsInstalled = true
  assert.equal(await reportNoEmbeddings(config, { fetchImpl }), 0, 'the embedder reports for itself')
  assert.equal(await reportNoEmbeddings(runtimeConfig(baseEnv), { fetchImpl }), 0, 'no usage reporting, no report')
  assert.equal(sent.length, 1)
})

// Amendment 1: the drain schedule's cron wakes a parked API to embed.
test('a drain embeds until the queue is empty, then returns its counts', async t => {
  const rows = [{ id: 1, version: 1, model: 'text-embedding-3-small', dimensions: 2, content: 'a' }]
  let claims = 0
  const status = { version: 1, tables: [{ table: 'docs', model: 'text-embedding-3-small', pending: 0, failed: 0 }] }
  const upstream = await listen(t, async (req, res) => {
    await readJSON(req)
    res.setHeader('content-type', 'application/json')
    if (req.url.startsWith('/gregale_embed_targets')) return res.end('[]')
    if (req.url === '/rpc/gregale_embed_claim') return res.end(JSON.stringify(++claims <= 2 ? rows.map(r => ({ id: r.id, version: r.version })) : []))
    if (req.url === '/rpc/gregale_embed_source') return res.end(JSON.stringify(rows))
    if (req.url === '/rpc/gregale_embed_status') return res.end(JSON.stringify(status))
    res.end('1')
  })
  const config = runtimeConfig({ ...baseEnv, GREGALE_AI_BASE_URL: 'http://ai.test/i/abc' })
  config.embeddingsInstalled = true
  const embedder = createEmbedder(config, { upstreamPort: upstream.address().port, tryAcquire: () => () => {}, fetchImpl: async (_, o) => okAI(JSON.parse(o.body)),
    setTimer: (work, delay) => setTimeout(work, delay), clearTimer: clearTimeout })
  t.after(() => embedder.stop())
  const result = await embedder.drain(5000)
  assert.deepEqual(result, status)
  assert.ok(claims >= 3, `claimed ${claims} times: a drain runs until a claim comes back empty`)
  embedder.stop()
  assert.equal(await embedder.drain(5000), null, 'a stopped embedder does not drain')
})

test('a drain that ends with every engine slot busy answers with the last counts', async t => {
  const status = { version: 1, tables: [{ table: 'docs', model: 'text-embedding-3-small', pending: 3, failed: 0 }] }
  let statusReads = 0
  const upstream = await listen(t, async (req, res) => {
    await readJSON(req)
    res.setHeader('content-type', 'application/json')
    if (req.url.startsWith('/gregale_embed_targets')) return res.end('[]')
    if (req.url === '/rpc/gregale_embed_status') { statusReads++; return res.end(JSON.stringify(status)) }
    res.end('[]')
  })
  const config = runtimeConfig({ ...baseEnv, GREGALE_AI_BASE_URL: 'http://ai.test/i/abc' })
  config.embeddingsInstalled = true
  let busy = false
  const embedder = createEmbedder(config, { upstreamPort: upstream.address().port, tryAcquire: () => busy ? null : () => {}, fetchImpl: async (_, o) => okAI(JSON.parse(o.body)),
    setTimer: (work, delay) => setTimeout(work, delay), clearTimer: clearTimeout })
  t.after(() => embedder.stop())
  assert.deepEqual(await embedder.drain(1000), status)
  busy = true
  const reads = statusReads
  assert.deepEqual(await embedder.drain(0), status, 'the cron is not failed because the engine is busy')
  assert.equal(statusReads, reads, 'no slot, no read')

  const cold = createEmbedder(config, { upstreamPort: upstream.address().port, tryAcquire: () => null, fetchImpl: async () => { throw new Error('unused') },
    setTimer: (work, delay) => setTimeout(work, delay), clearTimer: clearTimeout })
  t.after(() => cold.stop())
  assert.equal(await cold.drain(0), null, 'with no counts ever read the drain says so')
})

test('the drain route embeds for the platform cron, with or without change hooks', async t => {
  const upstream = await listen(t, async (req, res) => {
    await readJSON(req)
    res.setHeader('content-type', 'application/json')
    if (req.url.startsWith('/gregale_embed_targets') || req.url === '/rpc/gregale_embed_claim') return res.end('[]')
    if (req.url === '/rpc/gregale_embed_status') return res.end(JSON.stringify({ version: 1, tables: [{ table: 'docs', model: 'm', pending: 4, failed: 1, oldest_pending_at: '2026-11-29T10:00:00Z' }] }))
    res.end('[]')
  })
  const boot = async installed => {
    const config = runtimeConfig({ ...baseEnv, GREGALE_AI_BASE_URL: 'http://127.0.0.1:9/i/abc' })
    config.embeddingsInstalled = installed
    const server = createServer(config, async () => { throw Error() }, upstream.address().port)
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
    t.after(() => { server.closeAllConnections(); server.close() })
    return `http://127.0.0.1:${server.address().port}/__gregale/hooks/drain`
  }
  const url = await boot(true)
  const drained = await fetch(url, { method: 'POST', headers: { 'x-faas-cron': 'true' } })
  assert.equal(drained.status, 200)
  assert.deepEqual(await drained.json(), { version: 1, embeddings: { tables: [{ table: 'docs', pending: 4, failed: 1 }] } })
  assert.notEqual((await fetch(url, { method: 'POST' })).status, 200, 'only platform cron invocations drain')
  const none = await fetch(await boot(false), { method: 'POST', headers: { 'x-faas-cron': 'true' } })
  assert.equal(none.status, 409, 'neither hooks nor embeddings: nothing to drain')
})
