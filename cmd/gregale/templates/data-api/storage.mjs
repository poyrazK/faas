import http from 'node:http'
import https from 'node:https'
import { closeSync, openSync, readSync } from 'node:fs'
import { createHash, createHmac, randomBytes } from 'node:crypto'
import pg from 'pg'
import { limits, UnsafeConfiguration } from './config.mjs'
import { addResponseBytes } from './usage.mjs'
import { handleUploadSession, uploadSessionRoute } from './storage-sessions.mjs'
import { compatStorageRoute, decodeName, handleCompat, supabaseError } from './storage-compat.mjs'
export { isSignedObjectRequest, serveSignedObject } from './storage-compat.mjs'
export { storageActor } from './storage-sessions.mjs'

// File storage (ADR-20261021101510). Rows in <schema>.storage_objects record
// files; the owner's RLS policies on that table decide every upload, download
// and removal, checked through PostgREST as the caller. Bytes stream between
// the client and a bucket bound to this app; its credentials stay here.
//
// Every upload stores its bytes under a fresh object key that its row points
// to (amendment 1), so an upload never writes bytes another row points to: a
// racing upload the policies refuse at commit loses only its own bytes. A row
// without an object key, such as one the owner inserted, names its bytes by
// its name.

export const storageTable = 'storage_objects'

const objectKeyPattern = /^_gregale\/objects\/[0-9a-f]{32}$/

// newObjectKey reads the kernel's generator, which the restore hook reseeds:
// instances restored from one snapshot share Node's in-process generator
// until it reseeds itself, and must never pick the same key.
export function newObjectKey(read = kernelRandom) {
  return `_gregale/objects/${read(16).toString('hex')}`
}

function kernelRandom(size) {
  const buffer = Buffer.alloc(size)
  let fd
  try {
    fd = openSync('/dev/urandom', 'r')
    if (readSync(fd, buffer, 0, size, null) === size) return buffer
  } catch { /* fall back below */ } finally { if (fd !== undefined) closeSync(fd) }
  return randomBytes(size)
}

// storedKey is where a row's bytes live in the bucket.
export function storedKey(row) {
  return typeof row?.object_key === 'string' && objectKeyPattern.test(row.object_key) ? row.object_key : row.name
}

// Rows answer clients without their object key, which is storage-internal.
const publicRow = ({ object_key: key, ...row }) => ({ ...row, version: key?.slice('_gregale/objects/'.length) ?? null })

function validateName(name) {
  return typeof name === 'string' && Buffer.byteLength(name) <= 1024 && !/[\x00-\x1f\x7f\\]/.test(name) && name.split('/').every(s => s && s !== '.' && s !== '..')
}

const actions = { object: { PUT: 'upload', GET: 'download', HEAD: 'head', DELETE: 'remove' }, sign: { POST: 'sign' } }

// storageRoute parses /storage/v1/(object|sign)/BUCKET/NAME, and the
// storage-js routes storage-compat.mjs serves (ADR-20261208120000). Names are
// percent-encoded path segments: 1–1024 bytes, no control characters,
// backslashes, or empty, "." or ".." segments. A query string is ignored, as
// storage-js adds cache nonces.
export function storageRoute(req, storage) {
  if (req.url.startsWith('/storage/v1/upload/')) return uploadSessionRoute(req, storage)
  const path = req.url.split('?')[0]
  const compat = compatStorageRoute(req, path, storage)
  if (compat) return compat
  const match = /^\/storage\/v1\/(object|sign)\/([^/#]+)\/([^#]+)$/.exec(path)
  if (!match) return { status: 404, code: 'not_found' }
  const action = actions[match[1]][req.method]
  if (!action) return { status: 405, code: 'method_not_allowed' }
  const bucket = match[2]
  if (!storage.buckets.has(bucket)) return { status: 404, code: 'storage_bucket_not_found' }
  const name = decodeName(match[3].split('/'))
  if (name === null) return { status: 400, code: 'storage_invalid_name' }
  return { action, bucket, name, write: action === 'upload' || action === 'remove' }
}

const contentTypePattern = /^[a-z0-9!#$&^_.+-]{1,127}\/[a-z0-9!#$&^_.+-]{1,127}(;[ -~]*)?$/i

// storageContentType accepts a media type up to 255 bytes, defaulting to
// application/octet-stream.
export function storageContentType(value) {
  if (value === undefined) return 'application/octet-stream'
  return typeof value === 'string' && value.length <= 255 && contentTypePattern.test(value) ? value : null
}

function rfc3986(value) {
  return encodeURIComponent(value).replace(/[!'()*]/g, c => `%${c.charCodeAt(0).toString(16).toUpperCase()}`)
}

const hmac = (key, value) => createHmac('sha256', key).update(value).digest()

function signingKey(secretAccessKey, date, region) {
  return hmac(hmac(hmac(hmac(`AWS4${secretAccessKey}`, date), region), 's3'), 'aws4_request')
}

// objectURL addresses a key in a binding's bucket, path-style unless the
// binding asks for virtual-hosted addressing.
export function objectURL(binding, key) {
  const path = key.split('/').map(rfc3986).join('/')
  const url = new URL(binding.endpoint)
  if (binding.virtualHosted) {
    url.hostname = `${binding.bucket}.${url.hostname}`
    url.pathname = `/${path}`
  } else {
    url.pathname = `${url.pathname.replace(/\/$/, '')}/${rfc3986(binding.bucket)}/${path}`
  }
  return url
}

// presign returns a SigV4 query-signed URL for method on url, valid for
// expires seconds and signing only the host header. extra adds signed query
// parameters, such as response-content-disposition.
export function presign({ method, url, region, accessKeyId, secretAccessKey, expires, extra = {}, now = new Date() }) {
  const amzDate = now.toISOString().replace(/[-:]/g, '').replace(/\.\d{3}/, '')
  const date = amzDate.slice(0, 8)
  const scope = `${date}/${region}/s3/aws4_request`
  const params = {
    'X-Amz-Algorithm': 'AWS4-HMAC-SHA256',
    'X-Amz-Credential': `${accessKeyId}/${scope}`,
    'X-Amz-Date': amzDate,
    'X-Amz-Expires': String(expires),
    'X-Amz-SignedHeaders': 'host',
    ...extra,
  }
  const query = Object.keys(params).sort().map(k => `${rfc3986(k)}=${rfc3986(params[k])}`).join('&')
  const canonical = [method, url.pathname, query, `host:${url.host}\n`, 'host', 'UNSIGNED-PAYLOAD'].join('\n')
  const toSign = ['AWS4-HMAC-SHA256', amzDate, scope, createHash('sha256').update(canonical).digest('hex')].join('\n')
  const signature = createHmac('sha256', signingKey(secretAccessKey, date, region)).update(toSign).digest('hex')
  return `${url.origin}${url.pathname}?${query}&X-Amz-Signature=${signature}`
}

// signHeaders signs a request with SigV4 in the Authorization header. Every
// header passed is signed; the payload is unsigned unless payloadHash is set.
export function signHeaders({ method, url, region, accessKeyId, secretAccessKey, headers = {}, payloadHash = 'UNSIGNED-PAYLOAD', now = new Date() }) {
  const amzDate = now.toISOString().replace(/[-:]/g, '').replace(/\.\d{3}/, '')
  const date = amzDate.slice(0, 8)
  const scope = `${date}/${region}/s3/aws4_request`
  const signed = { ...Object.fromEntries(Object.entries(headers).map(([k, v]) => [k.toLowerCase(), String(v).trim()])), host: url.host, 'x-amz-content-sha256': payloadHash, 'x-amz-date': amzDate }
  const names = Object.keys(signed).sort()
  const canonical = [method, url.pathname, url.searchParams.toString(), names.map(n => `${n}:${signed[n]}\n`).join(''), names.join(';'), payloadHash].join('\n')
  const toSign = ['AWS4-HMAC-SHA256', amzDate, scope, createHash('sha256').update(canonical).digest('hex')].join('\n')
  const signature = createHmac('sha256', signingKey(secretAccessKey, date, region)).update(toSign).digest('hex')
  delete signed.host
  return { ...signed, authorization: `AWS4-HMAC-SHA256 Credential=${accessKeyId}/${scope},SignedHeaders=${names.join(';')},Signature=${signature}` }
}

const storageTableQuery = `SELECT c.relkind AS kind, c.relrowsecurity AS rls,
 EXISTS (SELECT 1 FROM pg_trigger t JOIN pg_proc p ON p.oid=t.tgfoid
   WHERE t.tgrelid=c.oid AND t.tgname='storage_objects_guard' AND NOT t.tgisinternal AND t.tgenabled IN ('O','A')
   AND (t.tgtype & 31)=31 AND p.prosrc LIKE '%gregale_storage%') AS guarded,
 EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid=c.oid AND a.attname='object_key' AND a.atttypid='text'::regtype AND NOT a.attisdropped) AS versioned
 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=$1 AND c.relname=$2`

// unsafeStorageTable explains why a catalog row cannot serve storage: the
// table must have RLS enabled, its guard trigger must fire before each row
// insert, update and delete (tgtype ROW|BEFORE|INSERT|DELETE|UPDATE), and it
// needs the object_key column uploads record their bytes in.
export function unsafeStorageTable(row) {
  if (!row) return 'the storage_objects table is missing'
  if (row.kind !== 'r' && row.kind !== 'p') return 'storage_objects is not a table'
  if (row.rls !== true) return 'storage_objects needs row-level security enabled'
  if (row.guarded !== true) return 'storage_objects needs its enabled storage_objects_guard trigger'
  if (row.versioned !== true) return 'storage_objects needs its object_key column; apply gregale data-api storage sql --upgrade'
  return null
}

export async function checkStorageTable(connection, schema) {
  const client = new pg.Client({ connectionString: connection, statement_timeout: limits.queryMs, connectionTimeoutMillis: limits.queryMs })
  await client.connect()
  try {
    const { rows } = await client.query(storageTableQuery, [schema, storageTable])
    const unsafe = unsafeStorageTable(rows[0])
    if (unsafe) throw new UnsafeConfiguration(`File storage is not installed: ${unsafe}`)
    const registration = (await client.query('SELECT to_regprocedure($1)::oid AS oid', [`${schema}.gregale_storage_register_key(text,text)`])).rows[0].oid
    if (!registration) return false
    const allowed = (await client.query("SELECT has_function_privilege(current_user,$1::oid,'EXECUTE') AS allowed",[registration])).rows[0].allowed
    if (!allowed) throw new UnsafeConfiguration('Storage maintenance requires EXECUTE on gregale_storage_register_key(text,text)')
    return true
  } finally { await client.end() }
}


// rows asks PostgREST about storage_objects as the caller.
function rows(ctx, { resource = storageTable, method, query = '', body, prefer, token, signal }) {
  const payload = body === undefined ? null : Buffer.from(JSON.stringify(body))
  const headers = { authorization: `Bearer ${token}`, accept: 'application/json', [method === 'GET' ? 'accept-profile' : 'content-profile']: ctx.config.storage.schema }
  if (prefer) headers.prefer = prefer
  if (payload) { headers['content-type'] = 'application/json'; headers['content-length'] = String(payload.length) }
  return new Promise(resolve => {
    const request = http.request({ hostname: '127.0.0.1', port: ctx.upstreamPort, path: `/${resource}?${query}`, method, headers, signal }, response => {
      const chunks = []
      let bytes = 0
      response.on('data', chunk => {
        bytes += chunk.length
        if (bytes > limits.outputBytes) { response.destroy(); resolve({ status: 0 }) } else chunks.push(chunk)
      })
      response.on('error', () => resolve({ status: 0 }))
      response.on('end', () => {
        let json = null
        try { json = JSON.parse(Buffer.concat(chunks).toString('utf8') || 'null') } catch { /* status decides */ }
        resolve({ status: response.statusCode, json })
      })
    })
    request.on('error', () => resolve({ status: 0 }))
    if (payload) request.end(payload)
    else request.end()
  })
}

// Persist ownership before bytes leave the process, including orphaned PUTs.
async function registerObject(ctx, key, signal) {
  if (!ctx.config.storage.maintenance) return true
  const result = await rows(ctx, { resource: 'rpc/gregale_storage_register_key', method: 'POST', body: { p_bucket: ctx.route.bucket, p_key: key }, token: await ctx.token(true), signal })
  return result.status >= 200 && result.status < 300
}

// An eq filter takes the rest of the parameter as its value, so a percent-
// encoded name needs no quoting (PostgREST would compare the quotes too).
const rowFilter = route => `bucket=eq.${encodeURIComponent(route.bucket)}&name=eq.${encodeURIComponent(route.name)}`
const columns = 'select=bucket,name,owner,size,content_type,created_at,updated_at,object_key'

// conflictRefusal answers a refused insert-only upload. Its unique key
// conflicts before RLS decides visibility, so "already exists" goes only to
// a caller who may read that row; anyone else gets the RLS refusal and
// cannot probe for other users' names.
async function conflictRefusal(ctx, result, signal) {
  if (result.status === 409 && ctx.route.insertOnly) {
    const visible = await rows(ctx, { method: 'GET', query: `${rowFilter(ctx.route)}&select=name`, token: await ctx.token(false), signal })
    if (visible.status !== 200 || !Array.isArray(visible.json) || visible.json.length === 0) return ctx.problem(ctx.res, 403, 'storage_forbidden')
  }
  return refused(ctx, result)
}

// refused answers a PostgREST refusal: RLS and the guard answer 401/403.
function refused(ctx, result) {
  if (result.status === 401 || result.status === 403) return ctx.problem(ctx.res, 403, 'storage_forbidden')
  // An insert-only upload (storage-js without upsert) meets an existing name.
  if (result.status === 409 && ctx.route.insertOnly) return ctx.problem(ctx.res, 409, 'storage_exists')
  if (result.status >= 400 && result.status < 500) return ctx.problem(ctx.res, 400, 'storage_rejected')
  return ctx.problem(ctx.res, 503, 'data_api_unavailable')
}

// transfer runs an object request after the caller is authorized: it releases
// the SQL admission slot and the request deadline, and takes one of the
// instance's transfer slots for at most storageTransferMs.
//
// One client (a signed-in subject or an anonymous visitor, ctx.client) holds
// at most storageTransfersPerClient of them, so a slow client cannot keep the
// instance's storage busy for everyone; server keys (ctx.client null) are
// bounded by the instance total only.
async function transfer(ctx, work) {
  const clients = ctx.transfers.clients ??= new Map()
  const key = ctx.client == null ? null : JSON.stringify(ctx.client)
  if (key !== null && (clients.get(key) ?? 0) >= limits.storageTransfersPerClient) {
    ctx.res.setHeader('Retry-After', '1')
    return ctx.problem(ctx.res, 429, 'storage_client_busy', { limit: limits.storageTransfersPerClient, observed: clients.get(key) })
  }
  if (ctx.transfers.active >= limits.storageTransfers) {
    ctx.res.setHeader('Retry-After', '1')
    return ctx.problem(ctx.res, 503, 'storage_busy')
  }
  ctx.transfers.active++
  if (key !== null) clients.set(key, (clients.get(key) ?? 0) + 1)
  ctx.release()
  ctx.deadline.stop()
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), limits.storageTransferMs)
  timer.unref()
  const abort = () => controller.abort()
  ctx.res.once('close', abort)
  try { return await work(controller.signal) } finally {
    clearTimeout(timer)
    ctx.res.removeListener('close', abort)
    ctx.transfers.active--
    if (key !== null) {
      const held = clients.get(key) - 1
      if (held > 0) clients.set(key, held)
      else clients.delete(key)
    }
  }
}

// discard deletes bytes no row points to any more. It is best effort: a
// failure leaves an unreferenced object, never a row without its bytes.
async function discard(binding, key) {
  try { await drain(await objectRequest(binding, 'DELETE', key, { signal: AbortSignal.timeout(limits.queryMs) })) } catch { /* left unreferenced */ }
}

function objectRequest(binding, method, key, { headers = {}, signal, body } = {}) {
  const url = objectURL(binding, key)
  const signed = signHeaders({ method, url, region: binding.region, accessKeyId: binding.accessKeyId, secretAccessKey: binding.secretAccessKey, headers })
  const client = url.protocol === 'https:' ? https : http
  return new Promise((resolve, reject) => {
    const request = client.request(url, { method, headers: signed, signal }, resolve)
    request.on('error', reject)
    if (body?.pipe) {
      body.once('error', error => request.destroy(error))
      request.once('error', () => body.destroy())
      body.pipe(request)
    } else if (body) request.end(body)
    else request.end()
  })
}

const drain = response => new Promise(resolve => { response.resume(); response.on('end', resolve); response.on('error', resolve) })

function sendJSON(res, status, body) {
  const output = JSON.stringify(body)
  res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' })
  addResponseBytes(res, Buffer.byteLength(output))
  res.end(output)
}

// requestSource streams the request body itself as the file.
function requestSource(req) {
  let sent = 0
  // Counting starts with the transfer: a data listener makes the body flow.
  const start = () => req.on('data', chunk => { sent += chunk.length })
  const size = Number(req.headers['content-length'])
  return { body: req, size, start, contentType: storageContentType(req.headers['content-type']), complete: () => sent === size }
}

// upload stores ctx.source (a storage-js multipart file) or the request body.
// An insert-only route (storage-js without upsert) refuses an existing name.
async function upload(ctx) {
  const { req, res, route, config } = ctx
  const source = ctx.source ?? requestSource(req)
  const { size, contentType } = source
  if (!contentType) return ctx.problem(res, 400, 'storage_invalid_content_type')
  const key = newObjectKey()
  const row = { bucket: route.bucket, name: route.name, size, content_type: contentType, object_key: key }
  const upsert = route.insertOnly ? { method: 'POST', query: columns, body: row } : { method: 'POST', query: `on_conflict=bucket,name&${columns}`, body: row }
  const resolution = route.insertOnly ? '' : 'resolution=merge-duplicates,'
  const dry = await rows(ctx, { ...upsert, prefer: `${resolution}return=representation,tx=rollback`, token: await ctx.token(true), signal: ctx.deadline.signal })
  if (!ctx.deadline.check()) return
  if (dry.status < 200 || dry.status > 299) return conflictRefusal(ctx, dry, ctx.deadline.signal)
  // The version this upload replaces, when the caller may see it; its bytes
  // go once the new row commits. One the caller cannot see stays unreferenced.
  const current = route.insertOnly ? null : await rows(ctx, { method: 'GET', query: `${rowFilter(route)}&${columns}`, token: await ctx.token(false), signal: ctx.deadline.signal })
  if (!ctx.deadline.check()) return
  const previous = current?.status === 200 && Array.isArray(current.json) && current.json.length === 1 ? storedKey(current.json[0]) : null
  const binding = config.storage.buckets.get(route.bucket)
  return transfer(ctx, async signal => {
    if (!await registerObject(ctx,key,signal)) return ctx.problem(res,503,'storage_maintenance_unavailable')
    source.start?.()
    let stored
    try {
      stored = await objectRequest(binding, 'PUT', key, { headers: { 'content-length': size, 'content-type': contentType }, signal, body: source.body })
    } catch { await discard(binding, key); return ctx.problem(res, 502, 'storage_backend_unavailable') }
    await drain(stored)
    if (stored.statusCode < 200 || stored.statusCode > 299 || !source.complete()) {
      await discard(binding, key)
      return ctx.source && !source.complete() ? ctx.problem(res, 400, 'storage_invalid_multipart') : ctx.problem(res, 502, 'storage_backend_unavailable')
    }
    // An upload that committed while these bytes streamed replaced the version
    // read above; read it again just before committing, so its bytes go too
    // and are not left unreferenced (amendment 2). Only the moment between
    // this read and the commit remains a race.
    const latest = route.insertOnly ? null : await rows(ctx, { method: 'GET', query: `${rowFilter(route)}&${columns}`, token: await ctx.token(false), signal })
    const replaced = latest?.status === 200 && Array.isArray(latest.json) && latest.json.length === 1 ? storedKey(latest.json[0]) : null
    let committed = await rows(ctx, { ...upsert, prefer: `${resolution}return=representation`, token: await ctx.token(true), signal })
    if (committed.status < 200 || committed.status > 299 || !Array.isArray(committed.json) || committed.json.length !== 1) {
      // A connection failure can happen after COMMIT. Only a definitive SQL
      // refusal proves these bytes are unreferenced. Even an empty read-back
      // is inconclusive (RLS or a concurrent replacement may hide the row).
      if (committed.status >= 400 && committed.status < 500) {
        await discard(binding, key)
        return conflictRefusal(ctx, committed, signal)
      }
      const recovered = await rows(ctx, { method: 'GET', query: `${rowFilter(route)}&${columns}`, token: await ctx.token(false), signal: AbortSignal.timeout(limits.queryMs) })
      if (recovered.status !== 200 || !Array.isArray(recovered.json) || recovered.json.length !== 1 || recovered.json[0].object_key !== key) return ctx.problem(res, 503, 'storage_commit_unknown')
      committed = recovered
    }
    for (const old of new Set([previous, replaced])) if (old !== null && old !== key) await discard(binding, old)
    // Id and Key are what storage-js reads from an upload's answer.
    const saved = publicRow(committed.json[0])
    sendJSON(res, 200, { ...saved, Id: saved.version, Key: `${saved.bucket}/${saved.name}` })
  })
}

// readRow finds the caller's row for a download, a HEAD or a signed URL. A
// row the caller may not see answers like a missing one.
async function readRow(ctx) {
  const found = await rows(ctx, { method: 'GET', query: `${rowFilter(ctx.route)}&${columns}`, token: await ctx.token(false), signal: ctx.deadline.signal })
  if (!ctx.deadline.check()) return null
  if (found.status !== 200 || !Array.isArray(found.json)) { refused(ctx, found); return null }
  if (found.json.length !== 1) { ctx.problem(ctx.res, 404, 'storage_not_found'); return null }
  return found.json[0]
}

// Served files never run as the Data API's origin.
const servedHeaders = { 'Cache-Control': 'private, no-store', 'Content-Security-Policy': "sandbox; default-src 'none'", 'X-Content-Type-Options': 'nosniff' }

async function download(ctx) {
  const row = await readRow(ctx)
  if (!row) return
  const { req, res, route, config } = ctx
  const versionHeaders = objectKeyPattern.test(row.object_key ?? '') ? { 'X-Gregale-Storage-Version': row.object_key.slice(17) } : {}
  if (route.action === 'head') {
    res.writeHead(200, { ...servedHeaders, ...versionHeaders, 'Content-Type': row.content_type, 'Content-Length': String(row.size), 'Accept-Ranges': 'bytes' })
    return res.end()
  }
  const range = typeof req.headers.range === 'string' && /^bytes=\d*-\d*$/.test(req.headers.range) ? req.headers.range : null
  const binding = config.storage.buckets.get(route.bucket)
  return transfer(ctx, async signal => {
    let object
    try { object = await objectRequest(binding, 'GET', storedKey(row), { headers: range ? { range } : {}, signal }) } catch { return ctx.problem(res, 502, 'storage_backend_unavailable') }
    if (object.statusCode === 404) { await drain(object); return ctx.problem(res, 404, 'storage_not_found') }
    if (object.statusCode === 416) { await drain(object); return ctx.problem(res, 416, 'storage_range_not_satisfiable') }
    if (object.statusCode !== 200 && object.statusCode !== 206) { await drain(object); return ctx.problem(res, 502, 'storage_backend_unavailable') }
    const headers = { ...servedHeaders, ...versionHeaders, 'Content-Type': row.content_type, 'Accept-Ranges': 'bytes' }
    for (const [name, header] of [['content-length', 'Content-Length'], ['content-range', 'Content-Range'], ['etag', 'ETag'], ['last-modified', 'Last-Modified']]) {
      if (object.headers[name]) headers[header] = object.headers[name]
    }
    res.writeHead(object.statusCode, headers)
    await new Promise(resolve => {
      object.on('data', chunk => addResponseBytes(res, chunk.length))
      object.on('end', resolve)
      object.on('error', () => { res.destroy(); resolve() })
      object.pipe(res)
    })
  })
}

// readSignOptions reads a sign request's optional JSON body,
// {"expires_in": seconds, "download": true | "file name"} (amendment 4). It
// answers the problem itself and returns null when the body is invalid.
async function readSignOptions(ctx) {
  const { req, res } = ctx
  const chunks = []
  let bytes = 0
  try {
    for await (const chunk of req) {
      bytes += chunk.length
      if (bytes > limits.storageSignBodyBytes) { ctx.problem(res, 413, 'request_too_large', { limit: limits.storageSignBodyBytes, observed: bytes, docs: signDocs }); return null }
      chunks.push(chunk)
    }
  } catch {
    // A body that broke off mid-stream still gets an answer while the
    // response can carry one, so the request never waits for its deadline.
    if (!res.headersSent && !res.destroyed) ctx.problem(res, 400, 'storage_invalid_sign_options')
    return null
  }
  const text = Buffer.concat(chunks).toString('utf8').trim()
  if (!text) return { expires: limits.storageSignSeconds, download: false }
  let body
  try { body = JSON.parse(text) } catch { body = null }
  if (body === null || typeof body !== 'object' || Array.isArray(body) || Object.keys(body).some(k => k !== 'expires_in' && k !== 'download')) {
    ctx.problem(res, 400, 'storage_invalid_sign_options')
    return null
  }
  const expires = body.expires_in ?? limits.storageSignSeconds
  if (!Number.isSafeInteger(expires) || expires < 1 || expires > limits.storageSignMaxSeconds) {
    ctx.problem(res, 400, 'storage_invalid_expiry', { limit: limits.storageSignMaxSeconds, observed: body.expires_in, docs: signDocs })
    return null
  }
  const download = body.download ?? false
  if (download !== false && download !== true && !downloadName(download)) {
    const observed = typeof download === 'string' ? Buffer.byteLength(download) : null
    ctx.problem(res, 400, 'storage_invalid_download_name', { limit: limits.storageDownloadNameBytes, observed, docs: signDocs })
    return null
  }
  return { expires, download }
}

const signDocs = 'https://gregale.dev/docs/data-api-reference#file-storage'

// downloadName accepts a name a browser may save a file as: 1–255 bytes, no
// control characters, quotes, slashes or backslashes.
function downloadName(name) {
  return typeof name === 'string' && name !== '' && name !== '.' && name !== '..' && Buffer.byteLength(name) <= limits.storageDownloadNameBytes && !/[\x00-\x1f\x7f"/\\]/.test(name)
}

// savedName turns a stored name's last segment into a name downloadName
// accepts: stored names may hold quotes and reach 1024 bytes. Characters a
// download name refuses become "_", and the name is cut, by whole
// characters, to the byte limit.
export function savedName(name) {
  let saved = ''
  for (const char of name.split('/').pop().replace(/[\x00-\x1f\x7f"\\]/g, '_')) {
    if (Buffer.byteLength(saved + char) > limits.storageDownloadNameBytes) break
    saved += char
  }
  return downloadName(saved) ? saved : 'download'
}

// contentDisposition makes an attachment header with an ASCII fallback name
// and the exact UTF-8 name (RFC 6266). The fallback never carries a quote or
// backslash, which would end or escape the quoted string.
export function contentDisposition(name) {
  const fallback = name.replace(/[^\x20-\x7e]|[%;"\\]/g, '_')
  return `attachment; filename="${fallback}"; filename*=UTF-8''${rfc3986(name)}`
}

async function sign(ctx) {
  const options = await readSignOptions(ctx)
  if (!options) return
  const row = await readRow(ctx)
  if (!row) return
  const binding = ctx.config.storage.buckets.get(ctx.route.bucket)
  const now = new Date()
  // download: true saves the file under the last segment of its name.
  const saveAs = options.download === true ? savedName(ctx.route.name) : options.download
  const extra = saveAs ? { 'response-content-disposition': contentDisposition(saveAs) } : {}
  const url = presign({ method: 'GET', url: objectURL(binding, storedKey(row)), region: binding.region, accessKeyId: binding.accessKeyId, secretAccessKey: binding.secretAccessKey, expires: options.expires, extra, now })
  sendJSON(ctx.res, 200, { url, expires_at: new Date(now.getTime() + options.expires * 1000).toISOString() })
}

async function remove(ctx) {
  const { res, route, config } = ctx
  const query = `${rowFilter(route)}&${columns}`
  const dry = await rows(ctx, { method: 'DELETE', query, prefer: 'return=representation,tx=rollback', token: await ctx.token(true), signal: ctx.deadline.signal })
  if (!ctx.deadline.check()) return
  if (dry.status !== 200 || !Array.isArray(dry.json)) return refused(ctx, dry)
  if (dry.json.length !== 1) return ctx.problem(res, 404, 'storage_not_found')
  const binding = config.storage.buckets.get(route.bucket)
  // The row goes first: a removal whose commit fails or is refused leaves the
  // file whole, never a row without its bytes. The bytes the committed
  // removal stopped referencing, including a newer version an upload committed
  // after the dry run, are then deleted best effort; a failed deletion leaves
  // them unreferenced, like a replaced upload's.
  return transfer(ctx, async signal => {
    const committed = await rows(ctx, { method: 'DELETE', query, prefer: 'return=representation', token: await ctx.token(true), signal })
    if (committed.status === 401 || committed.status === 403) return refused(ctx, committed)
    if (committed.status !== 200 || !Array.isArray(committed.json)) return ctx.problem(res, 503, 'storage_commit_unknown')
    if (!committed.json.length) return ctx.problem(res, 404, 'storage_not_found')
    for (const removed of new Set(committed.json.map(storedKey))) await discard(binding, removed)
    res.writeHead(204, { 'Cache-Control': 'no-store' })
    res.end()
  })
}

// handleStorage serves an authorized storage request. ctx carries the
// request, the parsed route, token(write) minting the caller's internal
// token, the deadline, release() for the admission slot and the server's
// transfer counter.
export function handleStorage(ctx) {
  if (ctx.route.action.startsWith('session')) return handleUploadSession(ctx, { rows, transfer, objectRequest, registerObject, discard, drain, sendJSON, publicRow, newObjectKey, validateName, storageContentType })
  if (ctx.route.compat) return handleCompat(ctx, { rows, refused, transfer, discard, readRow, sendJSON, presign, objectURL, storedKey, storageContentType, upload, download })
  // Gregale's routes keep their codes and add the fields storage-js reads,
  // since storage-js downloads and replaces files through them too.
  const problem = ctx.problem
  ctx = { ...ctx, problem: (res, status, code, extra = {}) => { const { code: _, ...fields } = supabaseError(status, code); return problem(res, status, code, { ...fields, ...extra }) } }
  switch (ctx.route.action) {
    case 'upload': return upload(ctx)
    case 'download':
    case 'head': return download(ctx)
    case 'sign': return sign(ctx)
    case 'remove': return remove(ctx)
  }
}

// storageAnonymousTarget lets visitors download and sign only when the
// owner lists storage_objects as public; RLS still decides the rows.
export function storageAnonymousTarget(route, config) {
  if (route.write) return { code: 'token_required' }
  const listed = config.publicRead?.some(r => r.schema === config.storage.schema && r.relation === storageTable)
  if (!listed) return { code: 'public_read_not_allowed' }
  return config.unsafePublicRead?.has(`${config.storage.schema}.${storageTable}`) ? { code: 'data_api_public_read_unsafe' } : {}
}

// storageServerKeyAllows applies a restricted key: its relations must list
// storage_objects, and a read-only key may only download.
export function storageServerKeyAllows(route, permissions, config) {
  if (permissions.access === 'read' && route.write) return false
  if (permissions.relations && !permissions.relations.some(r => r.schema === config.storage.schema && (r.name ?? r.relation) === storageTable)) return false
  return true
}
