import { NonRetryableError } from '@gregale/sdk-node/workflows'

export function githubPR(repository, number, { token, fetch: send = fetch }) {
  const url = 'https://api.github.com/repos/' + repository + '/pulls/' + number
  async function request(path, body) {
    if (!token) throw new NonRetryableError('Set REVIEW_GITHUB_TOKEN')
    const res = await send(url + path, {
      method: body ? 'POST' : 'GET', redirect: 'error', signal: AbortSignal.timeout(10_000),
      headers: {
        Authorization: 'Bearer ' + token, Accept: 'application/vnd.github+json',
        ...(body && { 'Content-Type': 'application/json' })
      },
      ...(body && { body: JSON.stringify(body) })
    })
    if (!res.ok) {
      const message = 'GitHub returned HTTP ' + res.status
      if (res.status >= 500 || res.status === 429) throw new Error(message)
      throw new NonRetryableError(message)
    }
    return res
  }

  async function revision() {
    const pr = await (await request('')).json()
    if (pr.state !== 'open' || pr.number !== number ||
        pr.head?.repo?.full_name !== repository || pr.base?.repo?.full_name !== repository ||
        ![pr.head?.sha, pr.base?.sha].every(sha => /^[0-9a-f]{40}$/.test(sha))) {
      throw new NonRetryableError('Expected an open, same-repository PR with full commit IDs')
    }
    return { head: pr.head.sha, base: pr.base.sha }
  }

  return {
    revision,
    async changes() {
      const res = await request('/files?per_page=10')
      const files = await res.json()
      // Cap prompt size and make partial coverage visible to the reviewer.
      let partial = Boolean(res.headers.get('link')?.includes('rel="next"'))
      const patches = files.map(file => {
        if (!file.patch || file.patch.length > 2000) partial = true
        return { file: file.filename.slice(0, 240), patch: file.patch?.slice(0, 2000) ?? null }
      })
      return { partial, patches }
    },
    async publish(draft) {
      const path = '/reviews'
      // A driver replay can follow a successful write whose response was lost.
      const res = await request(path + '?per_page=100')
      const reviews = await res.json()
      const existing = reviews.find(r => r.commit_id === draft.head && r.body === draft.body)
      if (existing) return { state: 'posted', reviewId: existing.id }
      if (res.headers.get('link')?.includes('rel="next"')) return { state: 'requires_reconciliation' }
      const now = await revision()
      if (now.head !== draft.head || now.base !== draft.base) return { state: 'stale' }
      try {
        const review = await (await request(path, {
          event: 'COMMENT', commit_id: draft.head, body: draft.body
        })).json()
        if (review.commit_id === draft.head && review.id) return { state: 'posted', reviewId: review.id }
      } catch (error) {
        if (error instanceof NonRetryableError) throw error
      }
      // The server might have committed the write. Never blindly POST again.
      return { state: 'requires_reconciliation' }
    }
  }
}
