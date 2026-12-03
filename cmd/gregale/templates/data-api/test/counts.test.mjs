import test from 'node:test'
import assert from 'node:assert/strict'
import http from 'node:http'
import { runtimeConfig } from '../config.mjs'
import { createServer } from '../server.mjs'

// Counting rows (docs/data-api.md "Counting rows"): Prefer count=exact,
// planned and estimated reach PostgREST under the caller's RLS, and the
// Content-Range it answers reaches the client, also across origins.

const baseEnv = { DATABASE_URL: 'postgres://restricted:p@localhost/db', DATA_API_ISSUER: 'https://issuer.example', DATA_API_JWKS_URL: 'https://issuer.example/jwks', DATA_API_AUDIENCE: 'notes', DATA_API_ALLOWED_ORIGINS: 'https://app.example' }

test('count preferences reach PostgREST and Content-Range reaches the client', async t => {
  const seen = []
  const upstream = http.createServer((req, res) => {
    seen.push({ url: req.url, prefer: req.headers.prefer, range: req.headers.range })
    res.writeHead(206, { 'content-type': 'application/json', 'content-range': '0-1/42', 'preference-applied': req.headers.prefer ?? '' })
    res.end('[{"id":1},{"id":2}]')
  })
  await new Promise(resolve => upstream.listen(0, '127.0.0.1', resolve))
  t.after(() => { upstream.closeAllConnections(); upstream.close() })
  const config = runtimeConfig(baseEnv)
  const server = createServer(config, async token => { if (token !== 'valid') throw Error(); return { sub: 'alice', exp: Math.floor(Date.now() / 1000) + 60 } }, upstream.address().port)
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => { server.closeAllConnections(); server.close() })
  const base = `http://127.0.0.1:${server.address().port}/rest/v1`
  for (const count of ['exact', 'planned', 'estimated']) {
    const response = await fetch(`${base}/notes?select=id`, { headers: { Authorization: 'Bearer valid', Prefer: `count=${count}`, Range: '0-1', Origin: 'https://app.example' } })
    assert.equal(response.status, 206, count)
    assert.equal(response.headers.get('content-range'), '0-1/42', count)
    assert.match(response.headers.get('access-control-expose-headers') ?? '', /Content-Range/, 'browsers may read the total')
    assert.deepEqual(await response.json(), [{ id: 1 }, { id: 2 }])
    assert.deepEqual([seen.at(-1).prefer, seen.at(-1).range], [`count=${count}`, '0-1'], count)
  }
})
