import { createHmac } from 'node:crypto'
import { isIP } from 'node:net'
import { Readable } from 'node:stream'
import { limits } from './config.mjs'

// Gregale Auth on the Data API's URL (ADR-20261208120000). supabase-js derives
// its auth URL from the one project URL, so a Data API created with --auth
// forwards /auth/v1/* to that Auth app's /auth/v1/*. The upstream comes only
// from the API's configuration (config.authProxy), never from the request.
// These requests are not Data API usage and take no engine slot.

export const authProxyPrefix = '/auth/v1'

// Request headers that describe this hop, not the client's request.
const hopHeaders = new Set(['host', 'connection', 'keep-alive', 'proxy-authorization', 'proxy-connection', 'te', 'trailer', 'transfer-encoding', 'upgrade', 'content-length', 'forwarded', 'x-forwarded-for', 'x-forwarded-host', 'x-forwarded-proto', 'x-real-ip', 'cookie', 'x-gregale-forwarded-client'])
// Response headers the gateway sets itself (CORS, request id) or that would
// leak the upstream's connection handling.
const responseDrop = new Set(['connection', 'keep-alive', 'transfer-encoding', 'content-length', 'content-encoding', 'set-cookie', 'access-control-allow-origin', 'access-control-allow-credentials', 'access-control-allow-headers', 'access-control-allow-methods', 'access-control-expose-headers', 'access-control-max-age', 'vary', 'x-request-id'])

export function isAuthProxyRequest(url) {
  return url === authProxyPrefix || url.startsWith(authProxyPrefix + '/') || url.startsWith(authProxyPrefix + '?')
}

// authProxyTarget builds the upstream URL for a request path under
// /auth/v1, refusing any path that would leave the upstream's /auth/v1.
export function authProxyTarget(base, url) {
  const rest = url.slice(authProxyPrefix.length)
  const [path, query = ''] = rest.split(/\?(.*)/s, 2)
  let decoded
  try { decoded = decodeURIComponent(path) } catch { return null }
  if (decoded.split('/').some(segment => segment === '..' || segment === '.') || /[\\\x00-\x1f\x7f]/.test(decoded) || path.includes('//')) return null
  const target = new URL(base)
  target.pathname = authProxyPrefix + path
  target.search = query ? `?${query}` : ''
  return target.pathname.startsWith(authProxyPrefix) ? target : null
}

async function readBody(req, max) {
  const chunks = []
  let size = 0
  for await (const chunk of req) {
    size += chunk.length
    if (size > max) return null
    chunks.push(chunk)
  }
  return Buffer.concat(chunks)
}

// signForwardedClient is the header the Auth app checks (auth/forwarded.mjs):
// the address, the time in seconds, and an HMAC-SHA256 of both under the
// secret the two apps share.
export function signForwardedClient(secret, address, now = Date.now()) {
  const at = Math.floor(now / 1000)
  return `${address} ${at} ${createHmac('sha256', secret).update(`${address} ${at}`).digest('hex')}`
}

// proxyAuth forwards one request and streams the answer back. problem writes
// the gateway's RFC 7807 errors.
export async function proxyAuth(req, res, base, problem, fetchImpl = fetch, forwardSecret = null) {
  if (!['GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE'].includes(req.method)) return problem(res, 405, 'method_not_allowed')
  const target = authProxyTarget(base, req.url)
  if (!target) return problem(res, 400, 'invalid_path')
  // A client that drops the connection mid-body rejects the read; answer it
  // here, or the rejection would go unhandled and end the process.
  let body
  try {
    body = ['GET', 'HEAD'].includes(req.method) ? undefined : await readBody(req, limits.authProxyBodyBytes)
  } catch {
    if (!res.headersSent && !res.destroyed) return problem(res, 400, 'invalid_body')
    return res.destroy()
  }
  if (body === null) return problem(res, 413, 'auth_request_too_large')
  const headers = {}
  for (const [name, value] of Object.entries(req.headers)) {
    if (hopHeaders.has(name) || name.startsWith('x-faas-') || value === undefined) continue
    headers[name] = Array.isArray(value) ? value.join(', ') : value
  }
  // The edge stamps this API's address on what reaches the Auth app, so the
  // client's address (x-faas-client-ip, set by the edge) travels signed.
  const client = req.headers['x-faas-client-ip']
  if (forwardSecret && typeof client === 'string' && isIP(client) !== 0) headers['x-gregale-forwarded-client'] = signForwardedClient(forwardSecret, client)
  let answer
  try {
    answer = await fetchImpl(target, { method: req.method, headers, body, redirect: 'manual', signal: AbortSignal.timeout(limits.authProxyMs) })
  } catch {
    return problem(res, 502, 'auth_unavailable')
  }
  for (const [name, value] of answer.headers) if (!responseDrop.has(name)) res.setHeader(name, value)
  res.writeHead(answer.status)
  if (!answer.body || req.method === 'HEAD') return res.end()
  Readable.fromWeb(answer.body).on('error', () => res.destroy()).pipe(res)
}
