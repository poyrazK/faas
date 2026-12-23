import assert from 'node:assert/strict'
import test from 'node:test'
import * as sdk from '@gregale/sdk-node/workflows'
import { defineWorkflow, serveWorkflows, WORKFLOW_CODE_PROTOCOL } from '@gregale/sdk-node/workflows'
import entry, { createReviewer, handler } from '../handler.js'
import { head, simulate } from './fixture.js'

test('workflow entry rejects plain requests and missing settings stop before any API call', async () => {
  assert.equal(handler, entry)
  const reviewer = createReviewer({ env: {}, fetch: assert.fail })
  const serve = serveWorkflows([defineWorkflow('review', reviewer)])
  const request = headers => new Request('https://example.invalid/', {
    method: 'POST', headers, body: JSON.stringify({
      protocol: WORKFLOW_CODE_PROTOCOL, run_id: 'review-1', invocation: 1,
      workflow: 'review', input: { pull: 7 }, journal: []
    })
  })
  assert.equal((await serve(request({}))).status, 403)
  const response = await serve(request({ 'x-faas-workflow-mode': 'code', 'x-faas-workflow-run-id': 'review-1' }))
  assert.equal(response.status, 200)
  const { ops } = await response.json()
  assert.equal(ops.length, 1)
  assert.equal(ops[0].name, 'settings')
  assert.equal(ops[0].non_retryable, true)
})

async function outcome(options, expected) {
  const run = await simulate(options)
  assert.equal(run.status, 'succeeded', run.error)
  assert.equal(run.output.state, expected)
  return run
}

test('draft by default, even with a supplied event or caller-supplied settings', async () => {
  const run = await outcome({ input: { publish: true, repository: 'other/repo' }, binary: true,
    decision: { approved: true } }, 'draft')
  assert.equal(run.journal.find(step => step.name === 'tests.wait')?.kind, 'event')
  assert.ok(!run.journal.some(step => step.kind === 'sleep'))
  assert.match(run.output.body, /Partial diff/)
  assert.equal(run.output.job.commit, head)
  assert.equal(run.calls.model, 1)
  assert.deepEqual(run.calls.posts, [])
})

test('lost admission response reuses one stable key across replays', async () => {
  const { calls } = await outcome({ lostSubmit: true }, 'draft')
  assert.equal(calls.submissions.length, 2)
  assert.match(calls.submissions[0], /^[a-f0-9]{64}$/)
  assert.equal(calls.submissions[0], calls.submissions[1])
  assert.equal(calls.polls, 1)
  assert.equal(calls.model, 1)
})

for (const [name, options] of Object.entries({
  'invalid pull number': { input: { pull: -1 } },
  'forked pull request': { fork: true },
  'permission denied': { reject: true },
  'different commit': { receipt: { checkout: { commit_sha: 'd'.repeat(40) } } },
  'different job': { receipt: { id: '00000000-0000-4000-8000-000000000007' } },
  'contradictory exit code': { receipt: { exit_code: 1 } }
})) {
  test('fails closed on ' + name, async () => {
    const run = await simulate(options)
    assert.equal(run.status, 'failed')
    assert.ok(run.calls.submissions.length <= 1)
    assert.equal(run.calls.model, 0)
    assert.deepEqual(run.calls.posts, [])
  })
}

test('a missing completion event falls back to a single job read', async () => {
  const run = await outcome({ lostEvent: true }, 'draft')
  assert.equal(run.journal.find(step => step.name === 'tests.wait').timed_out, true)
  assert.equal(run.calls.polls, 1)
  assert.equal(run.calls.cancels, 0)
})

test('failed tests stop before the model', async () => {
  const run = await outcome({ receipt: { state: 'failed', exit_code: 1 } }, 'checks_incomplete')
  assert.equal(run.output.job.exitCode, 1)
  assert.equal(run.calls.model, 0)
})

test('a bounded wait requests cancellation without claiming completion', async t => {
  t.mock.timers.enable({ apis: ['Date'] })
  const run = await outcome({ timeout: () => t.mock.timers.tick(300_000) }, 'checks_incomplete')
  assert.equal(run.output.job.state, 'cancellation_requested')
  assert.equal(run.calls.cancels, 1)
  assert.equal(run.calls.polls, 1)
  assert.equal(run.calls.model, 0)
})

test('a changed PR stops the review before the model', async () => {
  const run = await outcome({ changedAt: 2 }, 'stale')
  assert.equal(run.calls.model, 0)
})

test('denial, expiry, mismatched digest or a different run cannot authorize publication', async () => {
  const { output } = await outcome({}, 'draft')
  for (const decision of [undefined, { approved: false, digest: output.digest },
    { approved: true, digest: 'wrong' }, { approved: true, digest: output.digest, otherRun: true }]) {
    const run = await outcome({ publish: true, decision, runId: decision?.otherRun ? 'other' : undefined },
      decision ? 'withheld' : 'expired')
    assert.deepEqual(run.calls.posts, [])
  }
})

test('approval binds a comment to the checked commit and draft', async () => {
  const { output } = await outcome({}, 'draft')
  const decision = { approved: true, digest: output.digest }
  const run = await outcome({ publish: true, decision }, 'posted')
  assert.deepEqual(run.calls.posts, [{ event: 'COMMENT', commit_id: head, body: output.body }])
  assert.equal(run.output.reviewId, 101)
  const stale = await outcome({ publish: true, decision, changedAt: 3 }, 'stale')
  assert.deepEqual(stale.calls.posts, [])
})

test('ambiguous delivery requires reconciliation and an existing comment is reused', async () => {
  const { output } = await outcome({}, 'draft')
  const decision = { approved: true, digest: output.digest }
  const lost = await outcome({ publish: true, decision, lostPost: true }, 'requires_reconciliation')
  assert.equal(lost.calls.posts.length, 1)
  const replay = await outcome({ publish: true, decision,
    existing: [{ commit_id: head, body: output.body, id: 101 }] }, 'posted')
  assert.deepEqual(replay.calls.posts, [])
  assert.equal(replay.output.reviewId, 101)
})

test('the model may choose one extra check on a native SDK and still needs publication approval', async () => {
  const run = await outcome({ askForCheck: true }, 'draft')
  const native = typeof sdk.sandboxTool === 'function'
  assert.equal(run.calls.model, native ? 2 : 1)
  assert.equal(new Set(run.calls.submissions).size, native ? 2 : 1)
  assert.deepEqual(run.calls.posts, [])
  if (!native) return
  assert.equal(run.output.budget.used.sandboxJobs, 1)
  assert.equal(run.output.budget.used.tokens, 720)
  assert.equal(run.output.budget.stopReason, 'end_turn')
  const limited = await outcome({ askForCheck: true, repeat: true, publish: true }, 'incomplete_draft')
  assert.equal(limited.output.stopReason, 'max_tool_calls')
  assert.equal(limited.calls.submissions.length, 2)
  assert.deepEqual(limited.calls.posts, [])
})
