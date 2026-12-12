import test from 'node:test'
import assert from 'node:assert/strict'
import http from 'node:http'
import { runtimeConfig, jobsConfig, limits } from '../config.mjs'
import { createServer } from '../server.mjs'
import { jobRequest, summarizeResult } from '../jobs.mjs'

// Scheduled jobs (ADR-20261130160000): a platform cron names a job; the
// owner's DATA_API_JOB_<NAME> secret says which function runs, with which
// arguments and subject, as the cron identity.

const baseEnv = { DATABASE_URL: 'postgres://restricted:p@localhost/db', DATA_API_ISSUER: 'https://issuer.example', DATA_API_JWKS_URL: 'https://issuer.example/jwks', DATA_API_AUDIENCE: 'notes' }
const claimsOf = authorization => JSON.parse(Buffer.from(authorization.split(' ')[1].split('.')[1], 'base64url').toString())
const job = definition => JSON.stringify(definition)
const listen = async (t, handler) => {
  const server = http.createServer(handler)
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => { server.closeAllConnections(); server.close() })
  return server
}

test('job definitions are owner secrets naming an exposed schema function', () => {
  assert.equal(jobsConfig(baseEnv, ['api']), null)
  const jobs = jobsConfig({ DATA_API_JOB_CLEANUP: job({ function: 'api.cleanup_sessions', args: { days: 30 } }), DATA_API_JOB_DIGEST: job({ function: 'api.send_digest', subject: 'svc-digest' }) }, ['api'])
  assert.deepEqual(jobs.get('cleanup'), { name: 'cleanup', schema: 'api', function: 'cleanup_sessions', args: { days: 30 }, subject: null })
  assert.equal(jobs.get('digest').subject, 'svc-digest')
  assert.deepEqual(jobs.get('digest').args, {})
  for (const [definition, why] of [
    ['not json', 'Invalid DATA_API_JOB_X'],
    [job({ function: 'cleanup' }), 'function'],
    [job({ function: 'private.cleanup' }), 'function'],
    [job({ function: 'api.a.b' }), 'function'],
    [job({ function: 'api.Cleanup' }), 'function'],
    [job({ function: 'api.cleanup', args: [1] }), 'args'],
    [job({ function: 'api.cleanup', args: { blob: 'x'.repeat(limits.jobArgsBytes) } }), 'args'],
    [job({ function: 'api.cleanup', subject: '' }), 'subject'],
    [job({ function: 'api.cleanup', subject: 'a\nb' }), 'subject'],
  ]) assert.match(jobsConfig({ DATA_API_JOB_X: definition }, ['api']).get('x').invalid, new RegExp(why), definition)
  // A stale job does not keep the API from starting.
  const started = runtimeConfig({ ...baseEnv, DATA_API_SCHEMAS: 'api', DATA_API_JOB_OLD: job({ function: 'reports.nightly' }) })
  assert.match(started.jobs.get('old').invalid, /schema reports, which the API does not expose/)
  assert.equal(runtimeConfig({ ...baseEnv, DATA_API_SCHEMAS: 'api', DATA_API_JOB_CLEANUP: job({ function: 'api.cleanup_sessions' }) }).jobs.size, 1)
})

test('job paths name the job and mirror its call and subject', () => {
  assert.deepEqual(jobRequest('/__gregale/jobs/cleanup?call=api.cleanup_sessions'), { name: 'cleanup', call: 'api.cleanup_sessions', as: null })
  assert.deepEqual(jobRequest('/__gregale/jobs/digest?call=api.send_digest&as=svc%20digest'), { name: 'digest', call: 'api.send_digest', as: 'svc digest' })
  for (const bad of ['/__gregale/jobs/', '/__gregale/jobs/Cleanup', '/__gregale/jobs/a/b', '/__gregale/jobs/' + 'a'.repeat(33)]) assert.equal(jobRequest(bad), null, bad)
})

test('a job result is summarized for the log and the cron', () => {
  assert.deepEqual(summarizeResult([{ id: 1 }, { id: 2 }]), { rows: 2 })
  assert.equal(summarizeResult(42), 42)
  assert.equal(summarizeResult(undefined), null)
  const big = summarizeResult({ text: 'x'.repeat(limits.jobResultBytes) })
  assert.equal(big.truncated, true)
  assert.ok(Buffer.byteLength(big.preview) <= limits.jobResultBytes)
})

test('a platform cron runs the defined function as the cron identity', async t => {
  const received = []
  const upstream = await listen(t, (req, res) => {
    let body = ''
    req.on('data', chunk => { body += chunk })
    req.on('end', () => {
      received.push({ url: req.url, profile: req.headers['content-profile'], claims: claimsOf(req.headers.authorization), body: JSON.parse(body) })
      res.setHeader('Content-Type', 'application/json')
      if (req.url === '/rpc/broken') { res.statusCode = 400; return res.end(JSON.stringify({ code: 'P0001', message: 'nothing to clean' })) }
      res.end(JSON.stringify([{ id: 1 }, { id: 2 }, { id: 3 }]))
    })
  })
  const config = runtimeConfig({ ...baseEnv, DATA_API_SCHEMAS: 'api',
    DATA_API_JOB_CLEANUP: job({ function: 'api.cleanup_sessions', args: { days: 30 } }),
    DATA_API_JOB_DIGEST: job({ function: 'api.cleanup_sessions', subject: 'svc-digest' }),
    DATA_API_JOB_BROKEN: job({ function: 'api.broken' }),
    DATA_API_JOB_HIDDEN: job({ function: 'api.internal_only' }),
    DATA_API_JOB_STALE: job({ function: 'reports.nightly' }) })
  config.functions = [{ schema: 'api', name: 'cleanup_sessions' }, { schema: 'api', name: 'broken' }]
  const logs = []
  const server = createServer(config, async () => { throw Error() }, upstream.address().port, 3001, record => logs.push(record))
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve))
  t.after(() => { server.closeAllConnections(); server.close() })
  const base = `http://127.0.0.1:${server.address().port}`
  const fire = (path, headers = { 'x-faas-cron': 'true' }) => fetch(base + path, { method: 'POST', headers })

  const ran = await fire('/__gregale/jobs/cleanup?call=api.cleanup_sessions')
  assert.equal(ran.status, 200)
  const body = await ran.json()
  assert.equal(body.job, 'cleanup')
  assert.equal(body.function, 'api.cleanup_sessions')
  assert.deepEqual(body.result, { rows: 3 })
  const call = received.at(-1)
  assert.equal(call.url, '/rpc/cleanup_sessions')
  assert.equal(call.profile, 'api')
  assert.deepEqual(call.body, { days: 30 })
  assert.equal(call.claims.role, 'restricted', 'only the binding login role')
  assert.equal(call.claims.gregale_access, 'cron')
  assert.equal(call.claims.gregale_cron_job, 'cleanup')
  assert.equal(call.claims.sub, undefined, 'no subject unless the job names one')
  assert.equal(call.claims.gregale_request_id, ran.headers.get('x-request-id'), 'row history records the run\'s request')

  assert.equal((await fire('/__gregale/jobs/digest?call=api.cleanup_sessions&as=svc-digest')).status, 200)
  assert.equal(received.at(-1).claims.sub, 'svc-digest')

  // In production the gateway strips x-faas-cron and delivers the platform's
  // x-faas-invocation-source instead; a job fired that way runs.
  const delivered = await fire('/__gregale/jobs/cleanup?call=api.cleanup_sessions', { 'x-faas-invocation-source': 'cron' })
  assert.equal(delivered.status, 200)
  assert.equal(received.at(-1).claims.gregale_cron_job, 'cleanup')
  // An owner's replay of a failed cron run runs the job again.
  const replayOf = { 'x-faas-invocation-source': 'replay', 'x-faas-invocation-replayed-from': '7f0c1b2e-0000-4000-8000-000000000001' }
  const replayed = await fire('/__gregale/jobs/cleanup?call=api.cleanup_sessions', { ...replayOf, 'x-faas-invocation-replay-of': 'cron' })
  assert.equal(replayed.status, 200)
  assert.equal(received.at(-1).claims.gregale_cron_job, 'cleanup')
  // A replay of anything but a cron run (an async invoke aimed at a job
  // path), a replay without its lineage, or another source is not a cron.
  assert.equal((await fire('/__gregale/jobs/cleanup?call=api.cleanup_sessions', replayOf)).status, 404)
  assert.equal((await fire('/__gregale/jobs/cleanup?call=api.cleanup_sessions', { 'x-faas-invocation-source': 'replay', 'x-faas-invocation-replay-of': 'cron' })).status, 404)
  assert.equal((await fire('/__gregale/jobs/cleanup?call=api.cleanup_sessions', { 'x-faas-invocation-source': 'async_invoke' })).status, 404)

  const calls = received.length
  for (const [path, status, code] of [
    ['/__gregale/jobs/digest?call=api.cleanup_sessions&as=someone-else', 409, 'data_api_job_mismatch'],
    ['/__gregale/jobs/cleanup?call=api.other', 409, 'data_api_job_mismatch'],
    ['/__gregale/jobs/missing?call=api.cleanup_sessions', 404, 'data_api_job_unknown'],
    ['/__gregale/jobs/hidden?call=api.internal_only', 404, 'data_api_job_function_unknown'],
    ['/__gregale/jobs/stale?call=reports.nightly', 422, 'data_api_job_invalid'],
  ]) {
    const answer = await fire(path)
    assert.equal(answer.status, status, path)
    assert.equal((await answer.json()).code, code, path)
  }
  assert.equal(received.length, calls, 'refused jobs never reach the database')

  const failed = await fire('/__gregale/jobs/broken?call=api.broken')
  assert.equal(failed.status, 500)
  const problem = await failed.json()
  assert.equal(problem.code, 'data_api_job_failed')
  assert.deepEqual(problem.error, { code: 'P0001', message: 'nothing to clean' })

  // Without the platform's cron header the path is not a route.
  assert.equal((await fire('/__gregale/jobs/cleanup?call=api.cleanup_sessions', {})).status, 404)
  assert.equal(received.length, calls + 1)

  const jobLogs = logs.filter(record => record.route === 'jobs')
  assert.ok(jobLogs.some(record => record.job?.name === 'cleanup' && record.status === 200))
  assert.ok(jobLogs.some(record => record.job?.error === 'P0001' && record.code === 'data_api_job_failed'))
  assert.ok(!JSON.stringify(jobLogs).includes('svc-digest'), 'subjects stay out of logs')
})
