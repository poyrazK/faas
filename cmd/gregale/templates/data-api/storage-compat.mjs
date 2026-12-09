// Supabase Storage routes for storage-js (ADR-20261208120000). They sit on
// the same storage_objects rows, RLS policies and bucket bindings as the
// Gregale routes in storage.mjs, which passes its helpers in, and answer in
// Supabase's shapes: {statusCode, error, message} errors, {Id, Key} uploads,
// FileObject lists and relative signed URLs.
import { Readable } from 'node:stream'
import { limits } from './config.mjs'

const objectKeyPattern = /^_gregale\/objects\/[0-9a-f]{32}$/

// decodeName turns percent-encoded path segments into a stored name: 1–1024
// bytes, no control characters, backslashes, or empty, "." or ".." segments.
export function decodeName(segments) {
  let decoded
  try { decoded = segments.map(decodeURIComponent) } catch { return null }
  const name = decoded.join('/')
  if (Buffer.byteLength(name) > 1024 || decoded.some(s => s === '' || s === '.' || s === '..' || s.includes('/')) || /[\x00-\x1f\x7f\\]/.test(name)) return null
  return name
}

// Supabase's routes under /object/ start with these words. A bucket bound
// under the same name keeps the Gregale meaning of /object/BUCKET/NAME.
const prefixes = new Set(['authenticated', 'public', 'info', 'list', 'sign', 'move', 'copy', 'upload'])

const unsupported = code => ({ status: 501, code })

// compatStorageRoute parses a storage-js path (query already removed). It
// returns null for the paths storage.mjs's own routes serve.
export function compatStorageRoute(req, path, storage) {
  if (path === '/storage/v1/bucket' || path.startsWith('/storage/v1/bucket/')) return bucketRoute(req, path)
  if (path.startsWith('/storage/v1/render/')) return unsupported('storage_transform_unsupported')
  if (!path.startsWith('/storage/v1/object/')) return null
  const segments = path.slice('/storage/v1/object/'.length).split('/')
  const [first] = segments
  const named = (action, bucketIndex, extra = {}) => {
    const bucket = segments[bucketIndex]
    if (!storage.buckets.has(bucket)) return { status: 404, code: 'storage_bucket_not_found', compat: true }
    const name = decodeName(segments.slice(bucketIndex + 1))
    if (name === null) return { status: 400, code: 'storage_invalid_name', compat: true }
    return { action, bucket, name, write: false, compat: true, ...extra }
  }
  const method = req.method
  if (storage.buckets.has(first)) {
    if (segments.length === 1 && method === 'DELETE') return { action: 'compatRemoveMany', bucket: first, write: true, compat: true }
    const multipart = /^multipart\/form-data\s*;/i.test(req.headers?.['content-type'] ?? '')
    if (segments.length > 1 && method === 'POST') return named('upload', 0, { write: true, insertOnly: req.headers?.['x-upsert'] !== 'true', multipart })
    // storage-js update() from a browser sends a form; a raw body keeps the
    // Gregale PUT route, which already replaces the object.
    if (segments.length > 1 && method === 'PUT' && multipart) return named('upload', 0, { write: true, insertOnly: false, multipart })
    return null
  }
  if (!prefixes.has(first)) return null
  const read = method === 'GET' || method === 'HEAD'
  switch (first) {
    case 'authenticated':
    case 'public':
      return read && segments.length > 2 ? named(method === 'HEAD' ? 'head' : 'download', 1) : { status: 405, code: 'method_not_allowed' }
    case 'info': {
      if (method !== 'GET') return { status: 405, code: 'method_not_allowed' }
      const at = segments[1] === 'authenticated' || segments[1] === 'public' ? 2 : 1
      return segments.length > at + 1 ? named('compatInfo', at) : { status: 404, code: 'not_found' }
    }
    case 'list':
      if (method !== 'POST') return { status: 405, code: 'method_not_allowed' }
      return segments.length === 2 ? named('compatList', 1, { name: null }) : { status: 404, code: 'not_found' }
    case 'sign':
      if (method !== 'POST') return { status: 405, code: 'method_not_allowed' }
      if (segments.length === 2) return named('compatSignMany', 1, { name: null })
      return named('compatSign', 1)
    case 'upload': return unsupported('storage_signed_upload_unsupported')
    default: return unsupported('storage_copy_unsupported')
  }
}

function bucketRoute(req, path) {
  const id = path.slice('/storage/v1/bucket'.length).replace(/^\//, '')
  if (req.method !== 'GET') return { status: 403, code: 'storage_bucket_managed', compat: true }
  if (id.includes('/')) return { status: 404, code: 'not_found' }
  return { action: id ? 'compatBucket' : 'compatBuckets', bucket: id || null, name: null, write: false, compat: true }
}

// isSignedObjectRequest matches the relative URLs compatSign hands out. They
// carry their own authority (an S3 presigned query), so they skip access.
export function isSignedObjectRequest(req, storage) {
  if (!storage || (req.method !== 'GET' && req.method !== 'HEAD') || !req.url.startsWith('/storage/v1/object/sign/')) return false
  return !storage.buckets.has('sign') && /[?&]token=/.test(req.url)
}

// serveSignedObject redirects a signed URL to the bucket's presigned URL.
// The bucket checks the signature and expiry; a token naming another object
// or a changed query fails there.
export function serveSignedObject(req, res, storage, problem, objectURL) {
  const url = new URL(req.url, 'http://data-api')
  const bucket = url.pathname.split('/')[5]
  const binding = storage.buckets.get(bucket)
  let token = null
  try { token = JSON.parse(Buffer.from(url.searchParams.get('token') ?? '', 'base64url').toString('utf8')) } catch { /* refused below */ }
  if (!binding || !token || typeof token.k !== 'string' || !objectKeyPattern.test(token.k) || typeof token.q !== 'string' || !/^[A-Za-z0-9%._~&=-]{1,4096}$/.test(token.q) || !/(^|&)X-Amz-Signature=[0-9a-f]{64}(&|$)/.test(token.q)) {
    return problem(res, 400, 'storage_invalid_signed_url', supabaseError(400, 'storage_invalid_signed_url'))
  }
  res.writeHead(302, { Location: `${objectURL(binding, token.k).toString()}?${token.q}`, 'Cache-Control': 'no-store' })
  res.end()
}

const errors = {
  storage_not_found: ['not_found', 'Object not found', 'NoSuchKey'],
  storage_exists: ['Duplicate', 'The resource already exists'],
  storage_forbidden: ['Unauthorized', 'new row violates row-level security policy'],
  storage_bucket_not_found: ['Bucket not found', 'Bucket not found', 'NoSuchBucket'],
  storage_bucket_managed: ['Forbidden', 'Buckets are bound to the app: add one with `gregale data-api storage enable NAME --bucket BUCKET`'],
  storage_transform_unsupported: ['Not Implemented', 'Image transformations are not supported by the Gregale Data API'],
  storage_signed_upload_unsupported: ['Not Implemented', 'Signed upload URLs are not supported by the Gregale Data API; upload with the user\'s session'],
  storage_copy_unsupported: ['Not Implemented', 'Copying and moving objects are not supported by the Gregale Data API'],
}

// supabaseError adds the fields storage-js reads to a Gregale problem.
// storage-js treats code NoSuchKey as "missing" in exists().
export function supabaseError(status, code) {
  const [error, message, supabaseCode] = errors[code] ?? [code, code.replaceAll('_', ' ')]
  return { statusCode: String(status), error, message, ...(supabaseCode ? { code: supabaseCode } : {}) }
}

// compatProblem answers a refused compat route.
export function compatProblem(problem) {
  return (res, status, code, extra = {}) => problem(res, status, code, { ...supabaseError(status, code), gregale_code: code, ...extra })
}

async function readJSON(ctx) {
  const chunks = []
  let bytes = 0
  try {
    for await (const chunk of ctx.req) {
      bytes += chunk.length
      if (bytes > limits.bodyBytes) { ctx.problem(ctx.res, 413, 'request_too_large', { limit: limits.bodyBytes, observed: bytes }); return undefined }
      chunks.push(chunk)
    }
  } catch { ctx.problem(ctx.res, 400, 'invalid_body'); return undefined }
  try {
    const text = Buffer.concat(chunks).toString('utf8').trim()
    const body = text ? JSON.parse(text) : {}
    if (body !== null && typeof body === 'object' && !Array.isArray(body)) return body
  } catch { /* refused below */ }
  ctx.problem(ctx.res, 400, 'invalid_body')
  return undefined
}

function expiry(ctx, value) {
  if (Number.isSafeInteger(value) && value >= 1 && value <= limits.storageSignMaxSeconds) return value
  ctx.problem(ctx.res, 400, 'storage_invalid_expiry', { limit: limits.storageSignMaxSeconds, observed: value ?? null })
  return null
}

// names validates a body's list of stored names.
function names(ctx, list) {
  if (!Array.isArray(list) || list.length === 0 || list.length > limits.storageBatchNames || list.some(n => typeof n !== 'string' || decodeName(n.split('/').map(encodeURIComponent)) !== n)) {
    ctx.problem(ctx.res, 400, 'storage_invalid_name', { limit: limits.storageBatchNames, observed: Array.isArray(list) ? list.length : null })
    return null
  }
  return [...new Set(list)]
}

// An in.() list quotes each value, so commas and parentheses stay literal.
const inList = values => encodeURIComponent(`(${values.map(v => `"${v.replaceAll('\\', '\\\\').replaceAll('"', '\\"')}"`).join(',')})`)
const chunked = (list, size) => Array.from({ length: Math.ceil(list.length / size) }, (_, i) => list.slice(i * size, (i + 1) * size))
const nameBatch = 50
const columns = 'select=bucket,name,owner,size,content_type,created_at,updated_at,object_key'

// rowsNamed reads the caller's rows among names, in batches that keep URLs short.
async function rowsNamed(ctx, h, bucket, list) {
  const found = new Map()
  for (const batch of chunked(list, nameBatch)) {
    const result = await h.rows(ctx, { method: 'GET', query: `bucket=eq.${encodeURIComponent(bucket)}&name=in.${inList(batch)}&${columns}`, token: await ctx.token(false), signal: ctx.deadline.signal })
    if (!ctx.deadline.check()) return null
    if (result.status !== 200 || !Array.isArray(result.json)) { h.refused(ctx, result); return null }
    for (const row of result.json) found.set(row.name, row)
  }
  return found
}

const version = row => objectKeyPattern.test(row.object_key ?? '') ? row.object_key.slice('_gregale/objects/'.length) : null

// fileObject is Supabase's FileObject for a row.
const fileObject = row => ({
  name: row.name, bucket_id: row.bucket, owner: row.owner, id: version(row), version: version(row),
  created_at: row.created_at, updated_at: row.updated_at, last_accessed_at: row.updated_at,
  metadata: { size: row.size, mimetype: row.content_type, cacheControl: 'no-store', lastModified: row.updated_at, contentLength: row.size, httpStatusCode: 200 },
})

function signedURL(h, ctx, row, expires) {
  const binding = ctx.config.storage.buckets.get(row.bucket)
  const url = h.presign({ method: 'GET', url: h.objectURL(binding, h.storedKey(row)), region: binding.region, accessKeyId: binding.accessKeyId, secretAccessKey: binding.secretAccessKey, expires })
  const token = Buffer.from(JSON.stringify({ k: h.storedKey(row), q: new URL(url).search.slice(1) })).toString('base64url')
  // storage-js runs encodeURI over this path: characters that would end the
  // path or be encoded twice are replaced; the token alone names the object.
  return `/object/sign/${row.bucket}/${row.name.replace(/[?#%]/g, '_')}?token=${token}`
}

async function info(ctx, h) {
  const row = await h.readRow(ctx)
  if (!row) return
  const object = fileObject(row)
  h.sendJSON(ctx.res, 200, { ...object, size: row.size, content_type: row.content_type, cache_control: 'no-store', etag: null, last_modified: row.updated_at })
}

async function sign(ctx, h) {
  const body = await readJSON(ctx)
  if (!body) return
  if (body.transform !== undefined) return ctx.problem(ctx.res, 501, 'storage_transform_unsupported')
  const expires = expiry(ctx, body.expiresIn)
  if (!expires) return
  const row = await h.readRow(ctx)
  if (!row) return
  h.sendJSON(ctx.res, 200, { signedURL: signedURL(h, ctx, row, expires) })
}

async function signMany(ctx, h) {
  const body = await readJSON(ctx)
  if (!body) return
  const expires = expiry(ctx, body.expiresIn)
  if (!expires) return
  const list = names(ctx, body.paths)
  if (!list) return
  const found = await rowsNamed(ctx, h, ctx.route.bucket, list)
  if (!found) return
  h.sendJSON(ctx.res, 200, body.paths.map(path => {
    const row = found.get(path)
    return row ? { error: null, path, signedURL: signedURL(h, ctx, row, expires) } : { error: 'Either the object does not exist or you do not have access to it', path, signedURL: null }
  }))
}

// removeMany deletes the caller's rows among the names, then their bytes.
// Names the caller cannot see or that do not exist are left out of the
// answer, as Supabase leaves them.
async function removeMany(ctx, h) {
  const body = await readJSON(ctx)
  if (!body) return
  const list = names(ctx, body.prefixes)
  if (!list) return
  const binding = ctx.config.storage.buckets.get(ctx.route.bucket)
  return h.transfer(ctx, async signal => {
    const removed = []
    // Each batch commits on its own: when a later one fails, the bytes of
    // rows already deleted still go, so nothing is left unreferenced.
    const discard = async () => { for (const key of new Set(removed.map(h.storedKey))) await h.discard(binding, key) }
    for (const batch of chunked(list, nameBatch)) {
      const result = await h.rows(ctx, { method: 'DELETE', query: `bucket=eq.${encodeURIComponent(ctx.route.bucket)}&name=in.${inList(batch)}&${columns}`, prefer: 'return=representation', token: await ctx.token(true), signal })
      if (result.status === 401 || result.status === 403) {
        await discard()
        return h.refused(ctx, result)
      }
      if (result.status !== 200 || !Array.isArray(result.json)) {
        await discard()
        return ctx.problem(ctx.res, 503, 'storage_commit_unknown')
      }
      removed.push(...result.json)
    }
    await discard()
    h.sendJSON(ctx.res, 200, removed.map(fileObject))
  })
}

// LIKE patterns: a backslash escapes % and _, and PostgREST reads * as %.
// A literal * cannot be escaped, so results are filtered again by prefix.
const likeEscape = value => value.replace(/[%_]/g, c => `\\${c}`)

// list answers Supabase's folder view of the bucket: the files directly under
// prefix, and the folders below it, found among the first limits.rows nested
// names.
async function list(ctx, h) {
  const body = await readJSON(ctx)
  if (!body) return
  const { prefix = '', limit = 100, offset = 0, sortBy = { column: 'name', order: 'asc' }, search = '' } = body
  const column = sortBy?.column ?? 'name', order = sortBy?.order ?? 'asc'
  if (typeof prefix !== 'string' || typeof search !== 'string' || !Number.isSafeInteger(limit) || !Number.isSafeInteger(offset) || limit < 1 || offset < 0 || limit + offset > limits.rows ||
    !['name', 'created_at', 'updated_at'].includes(column) || !['asc', 'desc'].includes(order)) {
    return ctx.problem(ctx.res, 400, 'storage_invalid_list', { limit: limits.rows, observed: Number.isSafeInteger(limit + offset) ? limit + offset : null })
  }
  const folder = prefix.replace(/^\/+|\/+$/g, '')
  const base = folder ? `${folder}/` : ''
  const like = likeEscape(base) + likeEscape(search)
  // The folder matches case-sensitively in SQL, so rows from a folder that
  // differs only by case never use up the limit; only search is ilike.
  const inFolder = base ? `&name=like.${encodeURIComponent(`${likeEscape(base)}*`)}` : ''
  const bucket = `bucket=eq.${encodeURIComponent(ctx.route.bucket)}${inFolder}`
  const token = await ctx.token(false)
  const query = async q => {
    const result = await h.rows(ctx, { method: 'GET', query: q, token, signal: ctx.deadline.signal })
    if (!ctx.deadline.check()) return null
    if (result.status !== 200 || !Array.isArray(result.json)) { h.refused(ctx, result); return null }
    return result.json
  }
  const files = await query(`${bucket}&name=ilike.${encodeURIComponent(`${like}*`)}&name=not.like.${encodeURIComponent(`${likeEscape(base)}*/*`)}&${columns}&order=${column}.${order},name.asc&limit=${limit + offset}`)
  if (!files) return
  const nested = await query(`${bucket}&name=ilike.${encodeURIComponent(`${like}*/*`)}&select=name&order=name.asc&limit=${limits.rows}`)
  if (!nested) return
  const lower = search.toLowerCase()
  const under = name => name.startsWith(base) && name.slice(base.length).toLowerCase().startsWith(lower)
  const folders = [...new Set(nested.filter(r => under(r.name)).map(r => r.name.slice(base.length).split('/')[0]))]
    .map(name => ({ name, id: null, updated_at: null, created_at: null, last_accessed_at: null, metadata: null }))
  const entries = files.filter(r => under(r.name)).map(r => ({ ...fileObject(r), name: r.name.slice(base.length) }))
  const sorted = column === 'name'
    ? [...folders, ...entries].sort((a, b) => (order === 'asc' ? 1 : -1) * (a.name < b.name ? -1 : a.name > b.name ? 1 : 0))
    : [...folders.sort((a, b) => a.name < b.name ? -1 : 1), ...entries]
  h.sendJSON(ctx.res, 200, sorted.slice(offset, offset + limit))
}

function buckets(ctx) {
  const all = [...ctx.config.storage.buckets.keys()].sort()
  const describe = name => ({ id: name, name, owner: '', public: false, type: 'STANDARD', file_size_limit: ctx.config.storage.maxObjectBytes, allowed_mime_types: null, created_at: null, updated_at: null })
  if (ctx.route.action === 'compatBuckets') return ctx.sendJSON(ctx.res, 200, all.map(describe))
  if (!ctx.config.storage.buckets.has(ctx.route.bucket)) return ctx.problem(ctx.res, 404, 'storage_bucket_not_found')
  ctx.sendJSON(ctx.res, 200, describe(ctx.route.bucket))
}

// multipartSource streams the file part of a storage-js FormData upload to
// the bucket without buffering it: storage-js appends the file last, so its
// size is the body's declared length less the parts before it and the
// closing delimiter, which is checked once the body ends.
async function multipartSource(ctx) {
  const { req } = ctx
  const boundary = /;\s*boundary=(?:"([^"]{1,70})"|([^\s;]{1,70}))/i.exec(req.headers['content-type'] ?? '')
  if (!boundary) return null
  const delimiter = `--${boundary[1] ?? boundary[2]}`
  const closing = Buffer.from(`\r\n${delimiter}--\r\n`)
  const declared = Number(req.headers['content-length'])
  const iterator = req[Symbol.asyncIterator]()
  let head = Buffer.alloc(0), start = -1, contentType = null
  while (start < 0) {
    for (let at = head.indexOf(delimiter); at >= 0; at = head.indexOf(delimiter, at + delimiter.length)) {
      const end = head.indexOf('\r\n\r\n', at)
      if (end < 0) break
      const headers = head.subarray(at + delimiter.length, end).toString('utf8')
      if (/content-disposition:[^\r\n]*;\s*filename=/i.test(headers)) {
        start = end + 4
        contentType = /\r\ncontent-type:\s*([^\r\n]+)/i.exec(headers)?.[1]?.trim() ?? 'application/octet-stream'
        break
      }
    }
    if (start >= 0) break
    if (head.length > limits.storageMultipartOverheadBytes) return null
    let next
    try { next = await iterator.next() } catch { return null }
    if (next.done) return null
    head = Buffer.concat([head, next.value])
  }
  const size = declared - start - closing.length
  if (!Number.isSafeInteger(size) || size < 0 || size > ctx.config.storage.maxObjectBytes) return { tooLarge: size }
  // A part after the file (storage-js appends cacheControl and metadata
  // after a caller's own FormData) would end up inside the object: the size
  // above assumes the file is last. A delimiter among the file's bytes
  // therefore fails the upload; the carry spans chunk boundaries.
  const inner = Buffer.from(`\r\n${delimiter}`)
  let tail = Buffer.alloc(0), sent = 0, ended = false, partAfterFile = false, carry = Buffer.alloc(0)
  async function* file() {
    let chunk = head.subarray(start)
    for (;;) {
      const take = Math.min(chunk.length, size - sent)
      if (take > 0) {
        const piece = chunk.subarray(0, take)
        const window = Buffer.concat([carry, piece])
        if (window.includes(inner)) partAfterFile = true
        carry = window.subarray(Math.max(0, window.length - inner.length + 1))
        sent += take
        yield piece
      }
      tail = Buffer.concat([tail, chunk.subarray(Math.max(take, 0))])
      if (tail.length > closing.length) return
      const next = await iterator.next()
      if (next.done) { ended = true; return }
      chunk = next.value
    }
  }
  return { body: Readable.from(file(), { objectMode: false }), size, contentType, complete: () => ended && !partAfterFile && sent === size && tail.equals(closing) }
}

// handleCompat serves a storage-js route. h carries storage.mjs's helpers.
export async function handleCompat(ctx, h) {
  const compat = { ...ctx, problem: compatProblem(ctx.problem), sendJSON: h.sendJSON }
  switch (ctx.route.action) {
    case 'upload': {
      if (!ctx.route.multipart) return h.upload(compat)
      const source = await multipartSource(compat)
      if (!source) return compat.problem(ctx.res, 400, 'storage_invalid_multipart', { limit: limits.storageMultipartOverheadBytes })
      if (source.tooLarge !== undefined) return compat.problem(ctx.res, 413, 'storage_object_too_large', { limit: ctx.config.storage.maxObjectBytes, observed: source.tooLarge })
      if (!h.storageContentType(source.contentType)) return compat.problem(ctx.res, 400, 'storage_invalid_content_type')
      return h.upload({ ...compat, source: { ...source, contentType: h.storageContentType(source.contentType) } })
    }
    case 'download':
    case 'head': return h.download(compat)
    case 'compatInfo': return info(compat, h)
    case 'compatSign': return sign(compat, h)
    case 'compatSignMany': return signMany(compat, h)
    case 'compatRemoveMany': return removeMany(compat, h)
    case 'compatList': return list(compat, h)
    case 'compatBuckets':
    case 'compatBucket': return buckets(compat)
  }
}
