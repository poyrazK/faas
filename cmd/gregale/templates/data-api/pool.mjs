import http from 'node:http'
import { limits } from './config.mjs'

const metrics = Object.freeze({
  pgrst_db_pool_max: 'capacity',
  pgrst_db_pool_available: 'available',
  pgrst_db_pool_waiting: 'waiting',
  pgrst_db_pool_timeouts_total: 'timeouts_total',
})

// The pinned engine exports these four unlabelled integer metrics. In particular,
// available counts existing idle connections, not unused capacity in a lazy pool.
// PostgREST 14.3 counts available down for each connection the database drops
// and never back up, so it goes negative after a suspend (a scale-to-zero Neon
// database) and stays there while the API is idle: health then read every such
// API as pool unknown (production journey 2026-12-16). A negative available is
// read as none idle; every other count must still be a non-negative integer.
export function parsePoolMetrics(body, capacity) {
  const counts = {}
  for (const line of body.split('\n').map(line => line.trim())) {
    if (!line || line.startsWith('#')) continue
    const name = line.split(/[\s{]/, 1)[0]
    if (!Object.hasOwn(metrics, name)) continue
    const sample = /^\S+[ \t]+([+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?)$/.exec(line)
    if (!sample || line.includes('{') || Object.hasOwn(counts, metrics[name])) return null
    const value = Number(sample[1])
    if (!Number.isSafeInteger(value) || (value < 0 && metrics[name] !== 'available')) return null
    counts[metrics[name]] = Math.max(value, 0)
  }
  if (Object.keys(counts).length !== Object.keys(metrics).length || counts.capacity !== capacity || counts.available > capacity) return null
  return counts
}

const unknown = reason => ({ state: 'unknown', checked_at: new Date().toISOString(), reason })

// The pinned admin handler checks SQL twice before exporting metrics when its
// listener is disabled. Keep pending work shared after a caller's shorter timeout.
export function createPoolObservation(port, capacity) {
  let pending, cancel
  const observe = () => {
    if (!pending) {
      const work = new Promise(resolve => {
        let settled = false, response, bytes = 0
        const chunks = []
        const finish = (counts, reason) => {
          if (settled) return
          settled = true
          clearTimeout(timer)
          response?.destroy()
          request.destroy()
          resolve(counts ? { state: 'observed', checked_at: new Date().toISOString(), ...counts } : unknown(reason))
        }
        const request = http.get({ hostname: '127.0.0.1', port, path: '/metrics', agent: false, headers: { Accept: 'text/plain' } }, res => {
          response = res
          res.on('error', () => finish(null, 'unavailable'))
          res.on('aborted', () => finish(null, 'unavailable'))
          if (res.statusCode !== 200) return finish(null, res.statusCode === 404 ? 'unsupported' : 'unavailable')
          res.on('data', chunk => {
            bytes += chunk.length
            if (bytes > limits.healthBytes) return finish(null, 'too_large')
            chunks.push(chunk)
          })
          res.on('end', () => {
            const counts = parsePoolMetrics(Buffer.concat(chunks).toString('utf8'), capacity)
            finish(counts, 'invalid_metrics')
          })
        })
        const timer = setTimeout(() => finish(null, 'timeout'), limits.queryMs)
        cancel = () => finish(null, 'unavailable')
        request.on('error', () => finish(null, 'unavailable'))
      }).finally(() => { if (pending === work) { pending = undefined; cancel = undefined } })
      pending = work
    }
    const work = pending
    return new Promise(resolve => {
      const timer = setTimeout(() => resolve(unknown('timeout')), limits.healthProbeMs)
      work.then(value => { clearTimeout(timer); resolve(value) })
    })
  }
  return Object.assign(observe, { invalidate() { cancel?.(); pending = undefined; cancel = undefined } })
}
