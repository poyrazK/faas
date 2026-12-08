import test from 'node:test'
import assert from 'node:assert/strict'
import http from 'node:http'
import { publishableKeyConfig, authProxyConfig, limits } from '../config.mjs'
import { normalizeCredentials, normalizeProfile } from '../access.mjs'
import { authProxyTarget, isAuthProxyRequest, proxyAuth, signForwardedClient } from '../auth-proxy.mjs'
import { createHmac } from 'node:crypto'
import { storageRoute, objectURL } from '../storage.mjs'
import { compatStorageRoute, decodeName, handleCompat, isSignedObjectRequest, serveSignedObject, supabaseError } from '../storage-compat.mjs'

// Supabase client compatibility (ADR-20261208120000).

const key = 'gpk_' + 'a'.repeat(43)

test('publishable keys and the Auth URL are validated', () => {
  assert.equal(publishableKeyConfig(undefined), null)
  assert.equal(publishableKeyConfig(''), null)
  assert.equal(publishableKeyConfig(key), key)
  for (const bad of ['gpk_short', 'gdsk_' + 'a'.repeat(43), key + 'x', 'gpk_' + '!'.repeat(43)]) assert.throws(() => publishableKeyConfig(bad), /DATA_API_PUBLISHABLE_KEY/)
  assert.equal(authProxyConfig(undefined), null)
  assert.equal(authProxyConfig('https://auth.example/auth/v1').toString(), 'https://auth.example/auth/v1')
  assert.equal(authProxyConfig('http://127.0.0.1:9999/auth/v1').toString(), 'http://127.0.0.1:9999/auth/v1')
  for (const bad of ['http://auth.example/auth/v1', 'https://u:p@auth.example/auth/v1', 'https://auth.example/auth/v1?x=1', 'https://auth.example/other', 'not a url']) assert.throws(() => authProxyConfig(bad), undefined, bad)
})

test('credentials: the publishable key means anonymous, any other apikey is a bearer token', () => {
  const run = (headers, publishable = key) => { const req = { headers: { ...headers } }; normalizeCredentials(req, publishable); return req.headers }
  assert.deepEqual(run({ apikey: key }), {})
  assert.deepEqual(run({ apikey: key, authorization: `Bearer ${key}` }), {})
  assert.deepEqual(run({ apikey: key, authorization: `bearer ${key}` }), {})
  assert.deepEqual(run({ apikey: key, authorization: 'Bearer user-token' }), { authorization: 'Bearer user-token' })
  assert.deepEqual(run({ apikey: 'gdsk_server' }), { authorization: 'Bearer gdsk_server' })
  assert.deepEqual(run({ apikey: 'other', authorization: 'Bearer user-token' }), { authorization: 'Bearer user-token' })
  // Without a configured key nothing is anonymous by key: it stays a token, and is refused.
  assert.deepEqual(run({ apikey: key }, null), { authorization: `Bearer ${key}` })
  assert.deepEqual(run({ apikey: '' }), {})
})

test('profile: "public" reaches the default schema unless public is exposed', () => {
  const run = (headers, schemas) => { const req = { headers: { ...headers } }; normalizeProfile(req, schemas); return req.headers }
  assert.deepEqual(run({ 'accept-profile': 'public', 'content-profile': 'public' }, ['api']), {})
  assert.deepEqual(run({ 'accept-profile': 'public' }, ['public', 'api']), { 'accept-profile': 'public' })
  assert.deepEqual(run({ 'accept-profile': 'other' }, ['api']), { 'accept-profile': 'other' })
})

test('auth proxy stays under the upstream /auth/v1', () => {
  const base = new URL('https://auth.example/auth/v1')
  assert.equal(authProxyTarget(base, '/auth/v1/token?grant_type=password').toString(), 'https://auth.example/auth/v1/token?grant_type=password')
  assert.equal(authProxyTarget(base, '/auth/v1/user').toString(), 'https://auth.example/auth/v1/user')
  for (const bad of ['/auth/v1/../admin', '/auth/v1/%2e%2e/admin', '/auth/v1//evil.example/x', '/auth/v1/a%00b', '/auth/v1/a\\b', '/auth/v1/%zz']) assert.equal(authProxyTarget(base, bad), null, bad)
  assert.ok(isAuthProxyRequest('/auth/v1') && isAuthProxyRequest('/auth/v1/user') && isAuthProxyRequest('/auth/v1?x'))
  assert.ok(!isAuthProxyRequest('/auth/v10') && !isAuthProxyRequest('/rest/v1/auth'))
})

async function proxied(handler, request, forwardSecret = null) {
  const seen = []
  const fetchImpl = async (target, init) => { seen.push({ target: target.toString(), init }); return handler(target, init) }
  const server = http.createServer((req, res) => proxyAuth(req, res, new URL('https://auth.example/auth/v1'), (r, status, code) => { r.writeHead(status, { 'content-type': 'application/problem+json' }); r.end(JSON.stringify({ code })) }, fetchImpl, forwardSecret))
  await new Promise(r => server.listen(0, '127.0.0.1', r))
  try {
    const response = await fetch(`http://127.0.0.1:${server.address().port}${request.path}`, request.init)
    return { response, body: await response.text(), seen }
  } finally { server.closeAllConnections(); server.close() }
}

test('auth proxy forwards the request without cookies or hop headers and drops upstream CORS and cookies', async () => {
  const { response, body, seen } = await proxied(() => new Response('{"ok":true}', { status: 200, headers: { 'content-type': 'application/json', 'set-cookie': 'a=b', 'access-control-allow-origin': '*', 'x-request-id': 'up' } }),
    { path: '/auth/v1/token?grant_type=password', init: { method: 'POST', body: '{"email":"a"}', headers: { 'content-type': 'application/json', cookie: 'c=d', 'x-faas-node': 'n', authorization: 'Bearer t' } } })
  assert.equal(response.status, 200)
  assert.equal(body, '{"ok":true}')
  assert.equal(response.headers.get('set-cookie'), null)
  assert.equal(response.headers.get('access-control-allow-origin'), null)
  assert.equal(seen[0].target, 'https://auth.example/auth/v1/token?grant_type=password')
  assert.equal(seen[0].init.redirect, 'manual')
  assert.equal(seen[0].init.headers.cookie, undefined)
  assert.equal(seen[0].init.headers['x-faas-node'], undefined)
  assert.equal(seen[0].init.headers.authorization, 'Bearer t')
  assert.equal(seen[0].init.body.toString(), '{"email":"a"}')
})

test('auth proxy signs the edge-stamped client address for the Auth app and drops a client-sent one', async () => {
  const secret = Buffer.alloc(32, 7)
  const request = { path: '/auth/v1/token?grant_type=password', init: { method: 'POST', body: '{}', headers: { 'x-faas-client-ip': '203.0.113.9', 'x-gregale-forwarded-client': '198.51.100.1 1 ' + 'a'.repeat(64) } } }
  const ok = () => new Response('{}', { status: 200 })
  const signed = await proxied(ok, request, secret)
  const [address, at, signature] = signed.seen[0].init.headers['x-gregale-forwarded-client'].split(' ')
  assert.equal(address, '203.0.113.9')
  assert.ok(Math.abs(Number(at) - Date.now() / 1000) < 5)
  assert.equal(signature, createHmac('sha256', secret).update(`${address} ${at}`).digest('hex'))
  assert.equal(signForwardedClient(secret, '203.0.113.9', 1000).split(' ')[1], '1')
  const unsigned = await proxied(ok, request)
  assert.equal(unsigned.seen[0].init.headers['x-gregale-forwarded-client'], undefined)
})

test('auth proxy refuses large bodies and answers 502 when Auth is unreachable', async () => {
  const large = await proxied(() => new Response('{}'), { path: '/auth/v1/signup', init: { method: 'POST', body: 'x'.repeat(limits.authProxyBodyBytes + 1) } })
  assert.equal(large.response.status, 413)
  assert.equal(large.seen.length, 0)
  const down = await proxied(() => { throw new Error('refused') }, { path: '/auth/v1/user', init: {} })
  assert.equal(down.response.status, 502)
  assert.match(down.body, /auth_unavailable/)
})

const storage = { buckets: new Map([['uploads', {}], ['avatars', {}]]) }
const route = (method, url, headers = {}) => storageRoute({ method, url, headers }, storage)

test('storage-js routes parse beside the Gregale routes', () => {
  assert.deepEqual(route('POST', '/storage/v1/object/uploads/a/b.txt'), { action: 'upload', bucket: 'uploads', name: 'a/b.txt', write: true, compat: true, insertOnly: true, multipart: false })
  assert.equal(route('POST', '/storage/v1/object/uploads/a.txt', { 'x-upsert': 'true' }).insertOnly, false)
  assert.equal(route('POST', '/storage/v1/object/uploads/a.txt', { 'content-type': 'multipart/form-data; boundary=x' }).multipart, true)
  // update() from a browser: a form PUT replaces the object through the form parser.
  assert.deepEqual(route('PUT', '/storage/v1/object/uploads/a.txt', { 'content-type': 'multipart/form-data; boundary=x' }), { action: 'upload', bucket: 'uploads', name: 'a.txt', write: true, compat: true, insertOnly: false, multipart: true })
  // Gregale's own routes are unchanged, and ignore a query string.
  assert.deepEqual(route('PUT', '/storage/v1/object/uploads/a.txt'), { action: 'upload', bucket: 'uploads', name: 'a.txt', write: true })
  assert.deepEqual(route('GET', '/storage/v1/object/uploads/a%20b.txt?cacheNonce=1'), { action: 'download', bucket: 'uploads', name: 'a b.txt', write: false })
  assert.equal(route('DELETE', '/storage/v1/object/uploads/a.txt').action, 'remove')
  assert.equal(route('POST', '/storage/v1/sign/uploads/a.txt').action, 'sign')
  assert.equal(route('GET', '/storage/v1/object/authenticated/uploads/a.txt').action, 'download')
  assert.equal(route('HEAD', '/storage/v1/object/public/avatars/a.png').action, 'head')
  assert.equal(route('GET', '/storage/v1/object/info/uploads/a.txt').action, 'compatInfo')
  assert.equal(route('GET', '/storage/v1/object/info/public/uploads/a.txt').name, 'a.txt')
  assert.equal(route('POST', '/storage/v1/object/list/uploads').action, 'compatList')
  assert.equal(route('POST', '/storage/v1/object/sign/uploads').action, 'compatSignMany')
  assert.equal(route('POST', '/storage/v1/object/sign/uploads/a.txt').action, 'compatSign')
  assert.equal(route('DELETE', '/storage/v1/object/uploads').action, 'compatRemoveMany')
  assert.equal(route('GET', '/storage/v1/bucket').action, 'compatBuckets')
  assert.deepEqual([route('GET', '/storage/v1/bucket/uploads').action, route('GET', '/storage/v1/bucket/uploads').bucket], ['compatBucket', 'uploads'])
  assert.equal(route('POST', '/storage/v1/bucket').code, 'storage_bucket_managed')
  assert.equal(route('DELETE', '/storage/v1/bucket/uploads').code, 'storage_bucket_managed')
  assert.equal(route('GET', '/storage/v1/render/image/authenticated/uploads/a.png').status, 501)
  assert.equal(route('POST', '/storage/v1/object/move').status, 501)
  assert.equal(route('POST', '/storage/v1/object/copy').status, 501)
  assert.equal(route('POST', '/storage/v1/object/upload/sign/uploads/a.txt').status, 501)
  assert.equal(route('GET', '/storage/v1/object/info/nope/a.txt').code, 'storage_bucket_not_found')
  assert.equal(route('POST', '/storage/v1/object/uploads/a/../b').code, 'storage_invalid_name')
  assert.equal(route('POST', '/storage/v1/object/list/uploads').write, false)
  // A bucket bound under one of Supabase's words keeps the Gregale meaning.
  const named = { buckets: new Map([['public', {}], ['uploads', {}]]) }
  assert.deepEqual(storageRoute({ method: 'GET', url: '/storage/v1/object/public/uploads/a.txt', headers: {} }, named), { action: 'download', bucket: 'public', name: 'uploads/a.txt', write: false })
  assert.equal(compatStorageRoute({ method: 'GET', headers: {} }, '/storage/v1/object/uploads/a.txt', storage), null)
})

test('names decode like Gregale storage names', () => {
  assert.equal(decodeName(['a', 'b%20c.txt']), 'a/b c.txt')
  for (const bad of [['a', ''], ['..'], ['%2e'], ['a%2Fb'], ['%00'], ['a%5Cb'], ['%zz']]) assert.equal(decodeName(bad), null, bad.join('/'))
  assert.equal(decodeName(['x'.repeat(1025)]), null)
})

test('signed URLs redirect only to the bound bucket with a presigned query', () => {
  const binding = { endpoint: new URL('https://s3.example'), bucket: 'real', region: 'us-east-1', virtualHosted: false }
  const buckets = { buckets: new Map([['uploads', binding]]) }
  const signature = 'a'.repeat(64)
  const token = value => Buffer.from(JSON.stringify(value)).toString('base64url')
  const serve = url => {
    const out = {}
    const res = { writeHead: (status, headers) => Object.assign(out, { status, headers }), end: () => {} }
    serveSignedObject({ method: 'GET', url }, res, buckets, (r, status, code, extra) => Object.assign(out, { status, code, extra }), objectURL)
    return out
  }
  const good = serve(`/storage/v1/object/sign/uploads/a.txt?token=${token({ k: '_gregale/objects/' + '0'.repeat(32), q: `X-Amz-Expires=60&X-Amz-Signature=${signature}` })}`)
  assert.equal(good.status, 302)
  assert.equal(good.headers.Location, `https://s3.example/real/_gregale/objects/${'0'.repeat(32)}?X-Amz-Expires=60&X-Amz-Signature=${signature}`)
  for (const bad of [{ k: '../x', q: `X-Amz-Signature=${signature}` }, { k: '_gregale/objects/' + '0'.repeat(32), q: 'X-Amz-Expires=60' }, { k: '_gregale/objects/' + '0'.repeat(32), q: `a=b c&X-Amz-Signature=${signature}` }]) {
    assert.equal(serve(`/storage/v1/object/sign/uploads/a.txt?token=${token(bad)}`).status, 400)
  }
  assert.equal(serve('/storage/v1/object/sign/uploads/a.txt?token=%%%').status, 400)
  assert.equal(serve(`/storage/v1/object/sign/other/a.txt?token=${token({ k: '_gregale/objects/' + '0'.repeat(32), q: `X-Amz-Signature=${signature}` })}`).status, 400)
  assert.ok(isSignedObjectRequest({ method: 'GET', url: '/storage/v1/object/sign/uploads/a?token=x' }, buckets))
  assert.ok(!isSignedObjectRequest({ method: 'POST', url: '/storage/v1/object/sign/uploads/a?token=x' }, buckets))
  assert.ok(!isSignedObjectRequest({ method: 'GET', url: '/storage/v1/object/sign/uploads/a' }, buckets))
  assert.ok(!isSignedObjectRequest({ method: 'GET', url: '/storage/v1/object/sign/uploads/a?token=x' }, null))
  assert.ok(!isSignedObjectRequest({ method: 'GET', url: '/storage/v1/object/sign/x/a?token=x' }, { buckets: new Map([['sign', binding]]) }))
})

test('compat errors carry the fields storage-js reads', () => {
  assert.deepEqual(supabaseError(404, 'storage_not_found'), { statusCode: '404', error: 'not_found', message: 'Object not found', code: 'NoSuchKey' })
  assert.deepEqual(supabaseError(409, 'storage_exists'), { statusCode: '409', error: 'Duplicate', message: 'The resource already exists' })
  assert.deepEqual(supabaseError(400, 'storage_invalid_name'), { statusCode: '400', error: 'storage_invalid_name', message: 'storage invalid name' })
})

test('a bulk remove that fails part way still discards the bytes of rows it deleted', async () => {
  const list = Array.from({ length: 120 }, (_, i) => `f${i}.txt`)
  let call = 0
  const discarded = [], problems = []
  const ctx = {
    req: [Buffer.from(JSON.stringify({ prefixes: list }))], res: {},
    route: { action: 'compatRemoveMany', bucket: 'uploads' },
    config: { storage: { buckets: new Map([['uploads', 'binding']]) } },
    token: async () => 'token',
    problem: (res, status, code) => problems.push([status, code]),
  }
  const h = {
    transfer: (_ctx, fn) => fn(undefined),
    rows: async () => {
      call++
      if (call === 3) return { status: 500 }
      return { status: 200, json: list.slice((call - 1) * 50, call * 50).map(name => ({ name, bucket: 'uploads', key: `k/${name}` })) }
    },
    storedKey: row => row.key,
    discard: async (binding, key) => discarded.push(`${binding}:${key}`),
    sendJSON: () => assert.fail('a failed remove must not answer 200'),
    refused: () => assert.fail('not refused'),
  }
  await handleCompat(ctx, h)
  assert.equal(problems.length, 1)
  assert.deepEqual(problems[0], [503, 'storage_commit_unknown'])
  assert.equal(discarded.length, 100)
  assert.equal(discarded[0], 'binding:k/f0.txt')
})

test('list() matches the folder case-sensitively in SQL, so other-case folders do not use up the limit', async () => {
  const queries = []
  const ctx = {
    req: [Buffer.from(JSON.stringify({ prefix: 'photos', limit: 10 }))], res: {},
    route: { action: 'compatList', bucket: 'uploads' }, config: { storage: { buckets: new Map([['uploads', 'binding']]) } },
    token: async () => 'token', deadline: { signal: undefined, check: () => true }, problem: () => assert.fail('no problem expected'),
  }
  let sent
  const h = { rows: async (_ctx, q) => { queries.push(q.query); return { status: 200, json: [] } }, refused: () => assert.fail('not refused'), sendJSON: (_res, status, body) => { sent = [status, body] } }
  await handleCompat(ctx, h)
  assert.deepEqual(sent, [200, []])
  assert.equal(queries.length, 2)
  for (const q of queries) assert.match(q, /&name=like\.photos%2F\*/)
})

test('a multipart upload is complete only when the file is the last part', async () => {
  const { Readable } = await import('node:stream')
  const run = async chunks => {
    const body = Buffer.concat(chunks)
    const req = Readable.from(chunks)
    req.headers = { 'content-type': 'multipart/form-data; boundary=B', 'content-length': String(body.length) }
    let result
    const ctx = { req, res: {}, route: { action: 'upload', bucket: 'uploads', name: 'a.png', multipart: true }, config: { storage: { maxObjectBytes: 1 << 20, buckets: new Map([['uploads', 'binding']]) } }, problem: (_res, status, code) => { result = { status, code } } }
    const h = { sendJSON: () => {}, storageContentType: type => type, upload: async c => { const bytes = []; for await (const b of c.source.body) bytes.push(b); result = { bytes: Buffer.concat(bytes).toString(), complete: c.source.complete() } } }
    await handleCompat(ctx, h)
    return result
  }
  const fileLast = [Buffer.from('--B\r\nContent-Disposition: form-data; name="cacheControl"\r\n\r\n3600\r\n--B\r\nContent-Disposition: form-data; name=""; filename="a.png"\r\nContent-Type: image/png\r\n\r\nPNGDATA\r\n--B--\r\n')]
  assert.deepEqual(await run(fileLast), { bytes: 'PNGDATA', complete: true })
  const fileFirst = Buffer.from('--B\r\nContent-Disposition: form-data; name=""; filename="a.png"\r\nContent-Type: image/png\r\n\r\nPNGDATA\r\n--B\r\nContent-Disposition: form-data; name="cacheControl"\r\n\r\n3600\r\n--B--\r\n')
  assert.equal((await run([fileFirst])).complete, false)
  // The delimiter split across chunks is still found.
  const at = fileFirst.indexOf('\r\n--B\r\nContent-Disposition: form-data; name="cacheControl"') + 3
  assert.equal((await run([fileFirst.subarray(0, at), fileFirst.subarray(at)])).complete, false)
})

test('auth proxy answers a body the client aborted instead of rejecting', async () => {
  const req = { method: 'POST', url: '/auth/v1/token', headers: {}, async *[Symbol.asyncIterator]() { yield Buffer.from('{'); throw new Error('aborted') } }
  const res = { headersSent: false, destroyed: false, destroy: () => assert.fail('the response is still open') }
  let answered
  await proxyAuth(req, res, new URL('https://auth.example/auth/v1'), (_res, status, code) => { answered = [status, code] }, () => assert.fail('nothing reaches Auth'))
  assert.deepEqual(answered, [400, 'invalid_body'])
})
