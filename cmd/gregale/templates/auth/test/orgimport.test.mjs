import test from 'node:test'
import assert from 'node:assert/strict'
import { importOrgs, orgImportRecord } from '../orgimport.mjs'
import { limits } from '../config.mjs'

const org = '0b0b0b0b-1111-5222-8333-444444444444'
const ann = '11111111-2222-4333-8444-555555555555'
const bob = '11111111-2222-4333-8444-666666666666'

function fakePool(answer) {
  const log = []
  const query = async (sql, args) => { log.push({ sql, args }); return answer(sql, args) }
  return { log, connect: async () => ({ query, release() {} }) }
}

test('validates organizations before writing them', () => {
  assert.deepEqual(orgImportRecord({ id: org, slug: 'acme', name: 'Acme', members: [{ user_id: ann, role: 'admin' }] }), { id: org, slug: 'acme', name: 'Acme', members: [{ user_id: ann, role: 'admin' }] })
  for (const [record, code] of [
    [{ id: 'x', slug: 'acme', name: 'Acme' }, 'invalid_id'],
    [{ id: org, slug: 'Acme Inc', name: 'Acme' }, 'invalid_slug'],
    [{ id: org, slug: 'acme', name: '' }, 'invalid_name'],
    [{ id: org, slug: 'acme', name: 'Acme', members: [{ user_id: 'auth0|1', role: 'admin' }] }, 'invalid_members'],
    [{ id: org, slug: 'acme', name: 'Acme', owner: ann }, 'invalid_record'],
  ]) assert.throws(() => orgImportRecord(record), { code }, JSON.stringify(record))
})

test('creates organizations with their members and counts what it could not place', async () => {
  let exists = false
  const pool = fakePool(sql => {
    if (sql.startsWith('INSERT INTO gregale_auth.organizations')) {
      if (sql && exists === 'slug') throw Object.assign(new Error('dup'), { code: '23505' })
      return { rowCount: exists ? 0 : 1, rows: [] }
    }
    if (sql.startsWith('WITH m AS')) return { rows: [{ given: 3, found: 2, defaulted: 1, added: 2 }] }
    if (sql.includes("role = 'owner'")) return { rows: [{ owned: false }] }
    return { rows: [] }
  })
  const batch = [{ id: org, slug: 'acme', name: 'Acme', members: [{ user_id: ann, role: 'admin' }, { user_id: bob, role: 'billing' }, { user_id: '11111111-2222-4333-8444-777777777777', role: 'member' }] }, { id: org, slug: 'acme', name: 'Again' }]
  assert.deepEqual(await importOrgs(pool, batch), { created: 1, existing: 0, skipped: [{ index: 1, code: 'duplicate_in_batch' }], members: { added: 2, missing: 1, defaulted_role: 1 }, without_owner: [0] })
  assert.deepEqual(JSON.parse(pool.log.find(q => q.sql.startsWith('WITH m AS')).args[1]).map(m => m.role), ['admin', 'billing', 'member'])
  exists = true
  assert.equal((await importOrgs(pool, [batch[0]])).existing, 1)
  exists = 'slug'
  assert.deepEqual((await importOrgs(pool, [batch[0]])).skipped, [{ index: 0, code: 'slug_taken' }])
  await assert.rejects(importOrgs(pool, []), { code: 'invalid_batch' })
  // An id and a slug are different keys: a slug that reads like another
  // organization's id is not a duplicate.
  exists = false
  const other = '11111111-2222-4333-8444-888888888888'
  assert.deepEqual((await importOrgs(pool, [{ id: org, slug: 'acme', name: 'A' }, { id: other, slug: org, name: 'B' }])).skipped, [])
})

test('an organization past the team page member limit is not imported', async () => {
  const statements = []
  const pool = fakePool(sql => {
    statements.push(sql.trim().split(/\s+/)[0])
    if (sql.startsWith('INSERT INTO gregale_auth.organizations')) return { rowCount: 1, rows: [] }
    if (sql.startsWith('WITH m AS')) return { rows: [{ given: 1, found: 1, defaulted: 0, added: 1 }] }
    if (sql.includes("role = 'owner'")) return { rows: [{ owned: true, members: limits.teamMembers + 1 }] }
    return { rows: [] }
  })
  const result = await importOrgs(pool, [{ id: org, slug: 'acme', name: 'Acme', members: [] }])
  assert.deepEqual([result.created, result.skipped], [0, [{ index: 0, code: 'too_many_members' }]])
  assert.equal(statements.includes('COMMIT'), false)
  assert.equal(statements.at(-1), 'ROLLBACK')
})

test('a user listed twice in one organization keeps the higher role', async () => {
  const pool = fakePool(sql => {
    if (sql.startsWith('INSERT INTO gregale_auth.organizations')) return { rowCount: 1, rows: [] }
    if (sql.startsWith('WITH m AS')) return { rows: [{ given: 1, found: 1, defaulted: 0, added: 1 }] }
    if (sql.includes("role = 'owner'")) return { rows: [{ owned: true, members: 1 }] }
    return { rows: [] }
  })
  await importOrgs(pool, [{ id: org, slug: 'acme', name: 'Acme', members: [] }])
  const members = pool.log.find(q => q.sql.startsWith("WITH m AS")).sql
  assert.match(members, /DISTINCT ON \(m\.user_id\)[\s\S]*ORDER BY m\.user_id, CASE .* WHEN 'owner' THEN 0 /)
})
