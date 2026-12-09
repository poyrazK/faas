import test from 'node:test'
import assert from 'node:assert/strict'
import { createHmac } from 'node:crypto'
import { forwardedClient, forwardedClientHeader, forwarderSecrets, trustForwardedClient } from '../forwarded.mjs'

const secret = Buffer.alloc(32, 7)
const other = Buffer.alloc(32, 9)
const now = 1_800_000_000_000
const sign = (key, address, at = Math.floor(now / 1000)) => `${address} ${at} ${createHmac('sha256', key).update(`${address} ${at}`).digest('hex')}`

test('forwarder secrets come from AUTH_FORWARDER_SECRET_* and must be 32 hex bytes', () => {
  assert.deepEqual(forwarderSecrets({ AUTH_FORWARDER_SECRET_SHOP_DATA: secret.toString('hex'), OTHER: 'x' }), [secret])
  assert.throws(() => forwarderSecrets({ AUTH_FORWARDER_SECRET_SHOP_DATA: 'short' }), /Invalid AUTH_FORWARDER_SECRET_SHOP_DATA/)
})

test('a signed, fresh address is trusted; anything else is not', () => {
  assert.equal(forwardedClient(sign(secret, '203.0.113.9'), [other, secret], now), '203.0.113.9')
  assert.equal(forwardedClient(sign(secret, '2001:db8::1'), [secret], now), '2001:db8::1')
  assert.equal(forwardedClient(sign(other, '203.0.113.9'), [secret], now), null)
  assert.equal(forwardedClient(sign(secret, '203.0.113.9', Math.floor(now / 1000) - 120), [secret], now), null)
  assert.equal(forwardedClient(sign(secret, 'not-an-ip'), [secret], now), null)
  assert.equal(forwardedClient(sign(secret, '203.0.113.9') + ' extra', [secret], now), null)
  assert.equal(forwardedClient('203.0.113.9', [secret], now), null)
  assert.equal(forwardedClient(sign(secret, '203.0.113.9'), [], now), null)
  // The signature covers the address: another address under it fails.
  const [, at, signature] = sign(secret, '203.0.113.9').split(' ')
  assert.equal(forwardedClient(`198.51.100.1 ${at} ${signature}`, [secret], now), null)
})

test('a verified address becomes X-Real-IP and the header never reaches GoTrue', () => {
  const req = { headers: { 'x-real-ip': '192.0.2.50', [forwardedClientHeader]: sign(secret, '203.0.113.9') } }
  trustForwardedClient(req, [secret], now)
  assert.deepEqual(req.headers, { 'x-real-ip': '203.0.113.9' })
  const forged = { headers: { 'x-real-ip': '192.0.2.50', [forwardedClientHeader]: sign(other, '203.0.113.9') } }
  trustForwardedClient(forged, [secret], now)
  assert.deepEqual(forged.headers, { 'x-real-ip': '192.0.2.50' })
})
