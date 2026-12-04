import test from 'node:test'
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { options } from '../migrations/rpc-permissions.mjs'
import { releaseFailureCause } from '../migrations/release.mjs'

test('RPC permission setup previews by default and accepts an explicit role without SQL interpolation', () => {
  assert.deepEqual(options([]), { apply: false })
  assert.deepEqual(options(['--role', 'binding-role', '--apply']), { role: 'binding-role', apply: true })
  for (const args of [['--unknown'], ['--role'], ['--apply', '--apply'], ['--role', 'one', '--role', 'two']]) assert.throws(() => options(args))
})

test('permission setup CLI redacts migration connection failures', () => {
  const result = spawnSync(process.execPath, [fileURLToPath(new URL('../migrations/rpc-permissions.mjs', import.meta.url))], {
    env: { ...process.env, MIGRATION_DATABASE_URL: 'postgres://owner:permission-secret-sentinel@127.0.0.1:1/unavailable' }, encoding: 'utf8', timeout: 5000
  })
  assert.equal(result.status, 1)
  assert.match(result.stderr, /RPC permission setup failed/)
  assert.doesNotMatch(result.stdout + result.stderr, /permission-secret-sentinel|postgres:\/\//)
})

test('release CLI redacts connection failures and reports retained migrations', () => {
  const result = spawnSync(process.execPath, [fileURLToPath(new URL('../migrations/release.mjs', import.meta.url))], {
    env: { ...process.env, MIGRATION_DATABASE_URL: 'postgres://owner:release-secret-sentinel@127.0.0.1:1/unavailable' }, encoding: 'utf8', timeout: 5000
  })
  assert.equal(result.status, 1)
  assert.match(result.stderr, /Migration release failed/)
  assert.match(result.stderr, /Committed migrations are retained/)
  assert.doesNotMatch(result.stdout + result.stderr, /release-secret-sentinel|postgres:\/\//)
  assert.match(result.stderr, /Migration release failed: .*ECONNREFUSED/)
})

test('release failure cause keeps the SQLSTATE and drops the connection string and password', () => {
  const url = 'postgres://owner:s%40cret@db.example/app'
  assert.equal(releaseFailureCause(Object.assign(new Error('permission denied to create extension "vector"'), { code: '42501' }), url),
    '42501 permission denied to create extension "vector"')
  assert.equal(releaseFailureCause(new Error(`password s@cret rejected for ${url}`), url), 'password <redacted> rejected for <redacted-url>')
  assert.equal(releaseFailureCause(Object.assign(new Error('x'), { code: 'ECONNREFUSED' }), url), 'x')
})
