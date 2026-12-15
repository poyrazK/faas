import { createHmac, timingSafeEqual } from 'node:crypto'
import { isIP } from 'node:net'
import { limits } from './config.mjs'

// A Gregale Data API serves this Auth app at its own /auth/v1 for
// supabase-js (ADR-20261208120000). The edge stamps the Data API's address
// as X-Real-IP on what it forwards, which would put every one of its users
// in one budget. So the Data API signs the client address the edge gave it
// with a secret it shares with this app (AUTH_FORWARDER_SECRET_<API>), and a
// request whose signature checks counts under that address. A header that
// is missing, stale or signed with another secret changes nothing.
export const forwardedClientHeader = 'x-gregale-forwarded-client'
// A signature is good for this long either side of now, which absorbs clock
// skew; replaying one only reuses the address it names.
export const forwardedClientMaxAgeSeconds = limits.forwardedClientSeconds
const secretPrefix = 'AUTH_FORWARDER_SECRET_'

// forwarderSecrets reads one 32-byte hex secret per forwarding Data API.
export function forwarderSecrets(env) {
  const secrets = []
  for (const [name, value] of Object.entries(env)) {
    if (!name.startsWith(secretPrefix)) continue
    if (typeof value !== 'string' || !/^[a-f0-9]{64}$/.test(value)) throw new Error(`Invalid ${name}`)
    secrets.push(Buffer.from(value, 'hex'))
  }
  return secrets
}

// forwardedClient returns the address a valid header names, or null.
export function forwardedClient(value, secrets, now = Date.now()) {
  if (typeof value !== 'string' || secrets.length === 0) return null
  const [address, at, signature, extra] = value.split(' ')
  if (extra !== undefined || !address || isIP(address) === 0 || !/^\d{1,12}$/.test(at ?? '') || !/^[a-f0-9]{64}$/.test(signature ?? '')) return null
  if (Math.abs(now / 1000 - Number(at)) > forwardedClientMaxAgeSeconds) return null
  const given = Buffer.from(signature, 'hex')
  for (const secret of secrets) {
    if (timingSafeEqual(createHmac('sha256', secret).update(`${address} ${at}`).digest(), given)) return address
  }
  return null
}

// trustForwardedClient makes a verified forwarded address the request's
// X-Real-IP, which this front's budgets and GoTrue's rate limits read, and
// always drops the header so GoTrue never sees it.
export function trustForwardedClient(req, secrets, now = Date.now()) {
  const address = forwardedClient(req.headers[forwardedClientHeader], secrets, now)
  delete req.headers[forwardedClientHeader]
  if (address) req.headers['x-real-ip'] = address
}
