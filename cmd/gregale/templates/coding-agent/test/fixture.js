import assert from 'node:assert/strict'
import { anthropic, defineWorkflow, runWorkflowLocally } from '@gregale/sdk-node/workflows'
import { createReviewer } from '../handler.js'

export const head = 'a'.repeat(40)
const repo = 'example/shop'
const id = 'f08b51fb-551f-4f04-b6ac-78ecc0a17a87'
const extraId = '46251a8d-baf0-42f2-83ef-ee4fc59a1c01'
const env = {
  REVIEW_REPOSITORY: repo,
  REVIEW_GITHUB_TOKEN: 'fake-github-token',
  REVIEW_SANDBOX_KEY: 'fake-sandbox-token',
  REVIEW_MODEL: 'fixture-model'
}

// Exercise the published SDK and the actual API adapters with fake transports.
// The local runner finishes sleeps instantly and consumes supplied decisions.
export async function simulate(options = {}) {
  const runId = options.runId ?? '4185688c-dcab-4e65-9f07-0eccf3a1d495'
  const calls = { submissions: [], polls: 0, cancels: 0, reads: 0, model: 0, posts: [] }
  const json = value => Response.json(value)
  const send = async (url, init) => {
    const path = new URL(url).pathname
    if (url.startsWith('https://api.gregale.dev/')) {
      assert.equal(init.headers.Authorization, 'Bearer ' + env.REVIEW_SANDBOX_KEY)
      const receipt = { id: path.endsWith(extraId) ? extraId : id, workflow_run_id: runId, repository: repo, state: 'running', secrets: ['not-for-the-journal'] }
      if (path === '/v1/sandbox-jobs') {
        assert.equal(init.method, 'POST')
        const request = JSON.parse(init.body)
        assert.equal(request.workflow_run_id, runId)
        assert.equal(request.repository, repo)
        assert.equal(request.ref, head)
        assert.equal(request.network.mode, 'registries')
        const extra = calls.model > 0
        assert.ok(request.command[2].endsWith(extra ? 'npm run typecheck' : 'npm test'))
        if (extra) receipt.id = extraId
        assert.ok(!request.secrets)
        calls.submissions.push(init.headers['Idempotency-Key'])
        if (options.reject) return new Response('private diagnostic', { status: 403 })
        if (options.lostSubmit && calls.submissions.length === 1) throw new Error('reply lost')
        return json(receipt)
      }
      if (path === '/v1/sandbox-jobs/' + id + '/cancel') {
        assert.equal(init.method, 'POST')
        calls.cancels++
        return json({ ...receipt, cancel_requested: true })
      }
      assert.equal(init.method, 'GET')
      assert.equal(path, '/v1/sandbox-jobs/' + (calls.model ? extraId : id))
      calls.polls++
      if (options.timeout) {
        options.timeout()
        return json(receipt)
      }
      return json({ ...receipt, checkout: { commit_sha: head }, state: 'succeeded', exit_code: 0,
        ...options.receipt })
    }
    assert.equal(init.headers.Authorization, 'Bearer ' + env.REVIEW_GITHUB_TOKEN)
    assert.ok(url.startsWith('https://api.github.com/repos/example/shop/pulls/7'))
    if (path.endsWith('/files')) return json([{ filename: 'cart.js',
      patch: options.binary ? undefined : '@@ -2 +2 @@\n-return quantity ?? 1\n+return quantity || 1' }])
    if (path.endsWith('/reviews')) {
      if (init.method === 'GET') return json(options.existing ?? [])
      calls.posts.push(JSON.parse(init.body))
      if (options.lostPost) throw new Error('reply lost')
      return json({ id: 101, commit_id: head })
    }
    calls.reads++
    return json({ number: 7, state: 'open',
      head: { repo: { full_name: options.fork ? 'other/shop' : repo },
        sha: calls.reads === options.changedAt ? 'c'.repeat(40) : head },
      base: { repo: { full_name: repo }, sha: 'b'.repeat(40) } })
  }
  const model = anthropic({
    model: env.REVIEW_MODEL, apiKey: 'fake-model-token', baseUrl: 'https://example.invalid',
    fetch: async (_, init) => {
      calls.model++
      const prompt = JSON.parse(init.body)
      assert.ok(prompt.messages[0].content.includes('cart.js'))
      const usage = { input_tokens: 300, output_tokens: 60 }
      if (prompt.tools) {
        assert.deepEqual(prompt.tools[0].input_schema.properties.command.enum, ['lint', 'typecheck'])
        if (options.askForCheck && (calls.model === 1 || options.repeat)) {
          return json({ usage, stop_reason: 'tool_use', content: [
            { type: 'tool_use', id: 'call_' + calls.model, name: 'sandbox', input: { command: 'typecheck' } }
          ] })
        }
        if (calls.model === 2) {
          const receipt = JSON.parse(prompt.messages.at(-1).content[0].content)
          assert.equal(receipt.id, extraId)
          assert.equal(receipt.commit, head)
        }
      }
      return json({ usage, stop_reason: 'end_turn', content: [{ type: 'text',
        text: 'cart.js treats a quantity of zero as one. Keep ?? and add a test for zero.' }] })
    }
  })
  const handler = createReviewer({ env: { ...env, REVIEW_PUBLISH: options.publish ? '1' : '0' }, model, fetch: send })
  const run = await runWorkflowLocally(defineWorkflow('review', handler), { pull: 7, ...options.input }, {
    runId,
    events: {
      ['sandbox.job.' + id]: options.timeout || options.lostEvent ? [] : [{ job_id: id }],
      ['sandbox.job.' + extraId]: [{ job_id: extraId }],
      'review-decision': options.decision ? [options.decision] : []
    }
  })
  assert.doesNotMatch(JSON.stringify(run), /fake-.*-token|private diagnostic|not-for-the-journal/)
  return { ...run, calls }
}
