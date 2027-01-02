import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { createHash } from 'node:crypto'

// The migration of `gregale knowledge create` (ADR-20270101112429) on real
// PostgreSQL with pgvector (PGlite), as the Data API's own login role with
// the claims the gateway sets. testdata/knowledge.sql is the CLI's output for
// model "tiny" with 3 dimensions; a Go test keeps it current.
const { PGlite } = await import(process.env.PGLITE_MODULE ?? '@electric-sql/pglite')
const { vector } = await import(process.env.PGLITE_VECTOR_MODULE ?? '@electric-sql/pglite/vector')
const migration = await readFile(process.env.KNOWLEDGE_SQL ?? new URL('./testdata/knowledge.sql', import.meta.url), 'utf8')

const backend = { gregale_access: 'server', gregale_server_key: 'a' }
const user = (sub, org_id, extra = {}) => ({ gregale_access: 'user', sub, ...(org_id ? { org_id } : {}), ...extra })
const tenantKey = (gregale_server_tenant, sub) => ({ ...backend, ...(gregale_server_tenant ? { gregale_server_tenant } : {}), ...(sub ? { sub } : {}) })

async function setup(t) {
  const db = new PGlite({ extensions: { vector } })
  t.after(() => db.close())
  // A managed database takes EXECUTE on its owner's functions from PUBLIC. The
  // extension's functions belong to the platform and keep it.
  await db.exec(`CREATE EXTENSION vector; ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC;
    CREATE SCHEMA api; CREATE ROLE gregale_data_api LOGIN NOINHERIT; GRANT USAGE ON SCHEMA api TO gregale_data_api;
    ALTER DEFAULT PRIVILEGES IN SCHEMA api GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO gregale_data_api;
    ALTER DEFAULT PRIVILEGES IN SCHEMA api GRANT USAGE, SELECT ON SEQUENCES TO gregale_data_api;`)
  await db.exec(`BEGIN; ${migration} COMMIT;`)
  // The release grants EXECUTE on annotated functions only.
  const { rows } = await db.query(`SELECT p.oid::regprocedure::text AS f FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
    WHERE n.nspname='api' AND obj_description(p.oid,'pg_proc')='@gregale:rpc'`)
  for (const { f } of rows) await db.exec(`GRANT EXECUTE ON FUNCTION ${f} TO gregale_data_api`)
  const as = (claims, sql, params = [], headers = {}) => db.transaction(async tx => {
    await tx.query(`SELECT set_config('request.jwt.claims',$1,true), set_config('request.headers',$2,true)`, [JSON.stringify(claims), JSON.stringify(headers)])
    await tx.exec('SET LOCAL ROLE gregale_data_api')
    return (await tx.query(sql, params)).rows
  })
  // Embeds every queued chunk as the runtime does: claim, read, store.
  const embed = async (max = 64, vectorOf = () => [1, 0, 0]) => {
    const [{ jobs }] = await as({ gregale_access: 'embed' }, `SELECT coalesce(json_agg(c.id),'[]') AS jobs FROM api.gregale_embed_claim('r',$1,60000) c`, [max])
    if (!jobs.length) return 0
    const sources = await as({ gregale_access: 'embed' }, `SELECT id::int AS id, version, content FROM api.gregale_embed_source('r',$1::bigint[])`, [jobs])
    await as({ gregale_access: 'embed' }, `SELECT api.gregale_embed_store('r',$1::jsonb)`, [JSON.stringify(sources.map(s => ({ id: s.id, version: s.version, embedding: s.content === null ? null : vectorOf(s.content) })))])
    return sources.length
  }
  const put = async (document, chunks, claims = backend) => (await as(claims, 'SELECT api.knowledge_put_document($1::jsonb,$2::jsonb) AS r',
    [JSON.stringify(document), JSON.stringify(chunks.map(c => typeof c === 'string' ? { content: c } : c))]))[0].r
  const searchAll = async (claims, query = 'refund', count = 10) => (await as(claims, 'SELECT api.knowledge_search($1,$2) AS r', [query, count],
    { 'x-gregale-query-embedding': createHash('sha256').update(`tiny\n${query}`).digest('hex') + ':1,0,0' }))[0].r
  const search = async (claims, query, count) => (await searchAll(claims, query, count)).passages.map(p => p.content).sort()
  const readers = (id, list, claims = backend) => as(claims, 'SELECT api.knowledge_set_readers($1,$2) AS r', [id, list])
  const list = async () => (await as(backend, 'SELECT api.knowledge_list_documents() AS r'))[0].r
  return { db, as, embed, put, search, searchAll, readers, list }
}
const doc = (external_id, rest) => ({ external_id, tenant: 'acme', readers: ['everyone'], ...rest })

test('each caller finds only the documents it may read', async t => {
  const kb = await setup(t)
  await kb.put(doc('all'), ['refund acme all'])
  await kb.put(doc('alice', { readers: ['user:alice'] }), ['refund acme alice'])
  await kb.put(doc('legal', { readers: ['group:legal'] }), ['refund acme legal'])
  await kb.put(doc('nobody', { readers: [] }), ['refund acme nobody'])
  await kb.put(doc('all', { tenant: 'globex' }), ['refund globex all'])
  await kb.put(doc('g-alice', { tenant: 'globex', readers: ['user:alice', 'group:legal'] }), ['refund globex alice'])
  await kb.put({ external_id: 'public', shared: true, readers: ['everyone'] }, ['refund shared'])
  await kb.put({ external_id: 'hidden', shared: true }, ['refund shared nobody'])
  assert.equal(await kb.embed(), 8)
  await kb.as(backend, `SELECT api.knowledge_set_group('acme','legal',ARRAY['bob'])`)
  for (const [name, claims, want] of [
    ['alice at acme', user('alice', 'acme'), ['refund acme alice', 'refund acme all', 'refund shared']],
    ['bob at acme, in legal', user('bob', 'acme'), ['refund acme all', 'refund acme legal', 'refund shared']],
    ['the same group name in another tenant', user('bob', 'globex'), ['refund globex all', 'refund shared']],
    ['the same subject in another tenant', user('alice', 'globex'), ['refund globex alice', 'refund globex all', 'refund shared']],
    ['a user without a tenant', user('alice'), ['refund shared']],
    ['a user who claims the gateway\'s tenant claim', user('alice', null, { gregale_server_tenant: 'acme' }), ['refund shared']],
    ['a server key that forgot the tenant', tenantKey(), ['refund shared']],
    ['a server key for acme', tenantKey('acme'), ['refund acme all', 'refund shared']],
    ['a server key for alice at acme', tenantKey('acme', 'alice'), ['refund acme alice', 'refund acme all', 'refund shared']],
    ['a server key that sends a user\'s claim name', { ...backend, org_id: 'acme' }, ['refund shared']],
    ['anonymous', { gregale_access: 'anonymous' }, []],
    ['the embedder', { gregale_access: 'embed' }, []],
    ['no claims', {}, []],
  ]) {
    assert.deepEqual(await kb.search(claims), want, name)
    for (const table of ['documents', 'chunks', 'placements', 'members'])
      assert.deepEqual(await kb.as(claims, `SELECT * FROM api.gregale_kb_knowledge_${table}`), [], `${name}, reading ${table}`)
  }
})

test('only a backend acting for itself manages documents', async t => {
  const kb = await setup(t)
  const { id } = await kb.put(doc('a'), ['refund'])
  await kb.embed()
  for (const [name, claims] of Object.entries({
    user: user('alice', 'acme'), 'server key for a user': tenantKey('acme', 'alice'), agent: { ...backend, gregale_agent: 'bot' },
    'MCP key': { ...backend, gregale_server_key: 'm' }, anonymous: { gregale_access: 'anonymous' }, embedder: { gregale_access: 'embed' } })) {
    await assert.rejects(kb.put(doc('b'), ['x'], claims), /server key that names no user/, name)
    await assert.rejects(kb.readers(id, ['everyone'], claims), /server key that names no user/, name)
    for (const call of [`api.knowledge_delete_document('${id}')`, `api.knowledge_set_group('acme','g',ARRAY['x'])`, 'api.knowledge_list_documents()'])
      await assert.rejects(kb.as(claims, `SELECT ${call}`), /server key that names no user/, `${name} ${call}`)
  }
  // Nobody writes the tables directly, a backend included.
  for (const claims of [backend, user('alice', 'acme')]) {
    await kb.as(claims, `UPDATE api.gregale_kb_knowledge_documents SET readers='{everyone}', tenant='globex'`)
    await kb.as(claims, 'DELETE FROM api.gregale_kb_knowledge_documents')
    await assert.rejects(kb.as(claims, `INSERT INTO api.gregale_kb_knowledge_members VALUES ('acme','legal','alice')`), /row-level security/)
    await assert.rejects(kb.as(claims, `INSERT INTO api.gregale_kb_knowledge_documents (source,external_id,tenant) VALUES ('x','y','acme')`), /row-level security/)
  }
  assert.deepEqual(await kb.search(user('alice', 'acme')), ['refund'])
  assert.deepEqual(await kb.search(user('alice', 'globex')), [])
})

test('removing a reader applies to the next search, also during an update', async t => {
  const kb = await setup(t)
  const { id } = await kb.put(doc('a', { readers: ['user:alice', 'user:bob'] }), ['refund one'])
  await kb.embed()
  assert.deepEqual(await kb.search(user('alice', 'acme')), ['refund one'])
  await kb.put(doc('a', { readers: ['user:alice', 'user:bob'] }), ['refund two'])
  await kb.readers(id, ['user:bob'])
  assert.deepEqual(await kb.search(user('alice', 'acme')), [], 'old text')
  assert.deepEqual(await kb.search(user('bob', 'acme')), ['refund one'])
  await kb.embed()
  assert.deepEqual(await kb.search(user('alice', 'acme')), [], 'new text')
  assert.deepEqual(await kb.search(user('bob', 'acme')), ['refund two'])
  await kb.as(backend, `SELECT api.knowledge_set_group('acme','g',ARRAY['alice'])`)
  await kb.readers(id, ['group:g'])
  assert.deepEqual(await kb.search(user('alice', 'acme')), ['refund two'])
  await kb.as(backend, `SELECT api.knowledge_set_group('acme','g',ARRAY[]::text[])`)
  assert.deepEqual(await kb.search(user('alice', 'acme')), [], 'left the group')
})

test('an update is served whole, and never shows its old text to new readers', async t => {
  const kb = await setup(t)
  const alice = user('alice', 'acme'), bob = user('bob', 'acme')
  const first = await kb.put(doc('a', { readers: ['user:alice'], title: 'v1', source_version: '1' }), ['refund keep', 'refund secret'])
  assert.equal(first.state, 'indexing')
  assert.deepEqual(await kb.search(alice), [], 'not searchable before its vectors')
  await kb.embed(1)
  assert.deepEqual(await kb.search(alice), [], 'half embedded')
  await kb.embed()
  assert.deepEqual(await kb.search(alice), ['refund keep', 'refund secret'])
  const second = await kb.put(doc('a', { readers: ['everyone'], title: 'v2', source_version: '2' }), ['refund keep', 'refund new', 'refund more'])
  assert.deepEqual([second.id, second.state, second.chunks_reused], [first.id, 'indexing', 1])
  assert.deepEqual(await kb.search(bob), [], 'the removed text stays closed')
  let answer = await kb.searchAll(alice)
  assert.equal(answer.updating, true)
  assert.deepEqual(new Set(answer.passages.map(p => `${p.title} ${p.source_version} ${p.content}`)), new Set(['v1 1 refund keep', 'v1 1 refund secret']), 'old text cites the old version')
  await kb.embed(1)
  assert.deepEqual(await kb.search(alice), ['refund keep', 'refund secret'])
  await kb.embed()
  assert.deepEqual(await kb.search(bob), ['refund keep', 'refund more', 'refund new'])
  answer = await kb.searchAll(bob)
  assert.equal(answer.updating, false)
  assert.ok(answer.passages.every(p => p.title === 'v2' && p.source_version === '2' && p.indexed_at))
  assert.equal(Number((await kb.db.query('SELECT count(*) AS n FROM api.gregale_kb_knowledge_chunks')).rows[0].n), 3, 'old chunks are gone')
})

test('new readers of a waiting update do not get the text it removes', async t => {
  const kb = await setup(t)
  const alice = user('alice', 'acme'), bob = user('bob', 'acme')
  const { id } = await kb.put(doc('a', { readers: ['user:alice'] }), ['refund secret'])
  await kb.embed()
  await kb.put(doc('a', { readers: ['user:alice'] }), ['refund safe'])
  const [{ r }] = await kb.readers(id, ['everyone'])
  assert.deepEqual(r.readers, ['everyone'])
  assert.deepEqual(await kb.search(bob), [])
  assert.deepEqual(await kb.search(alice), ['refund secret'])
  assert.deepEqual((await kb.list()).documents[0].readers, ['everyone'])
  await kb.embed()
  assert.deepEqual(await kb.search(bob), ['refund safe'])
  await kb.readers(id, ['user:bob'])
  assert.deepEqual([await kb.search(alice), await kb.search(bob)], [[], ['refund safe']], 'applies at once without an update')
})

test('an edit keeps the rows of unchanged passages, and repeated passages are cited where they stand', async t => {
  const kb = await setup(t)
  const rows = async () => (await kb.db.query('SELECT id, content FROM api.gregale_kb_knowledge_chunks ORDER BY id')).rows
  await kb.put(doc('a'), ['refund one', 'refund two', 'refund one'].map((content, i) => ({ content, locator: { line_start: i + 1, line_end: i + 1 } })))
  assert.equal(await kb.embed(), 2)
  const before = await rows()
  const second = await kb.put(doc('a'), ['refund zero', 'refund two', 'refund one'].map((content, i) => ({ content, locator: { line_start: i + 11, line_end: i + 11 } })))
  assert.deepEqual([second.chunks, second.chunks_reused], [3, 2])
  const where = async () => Object.fromEntries((await kb.searchAll(user('x', 'acme'))).passages.map(p => [p.content, p.locator.line_start]))
  assert.deepEqual(await where(), { 'refund one': 1, 'refund two': 2 })
  await kb.embed()
  assert.deepEqual(await where(), { 'refund zero': 11, 'refund two': 12, 'refund one': 13 })
  assert.deepEqual((await rows()).slice(0, 2), before)
  await kb.put(doc('a'), ['refund two'])
  assert.deepEqual((await rows()).map(r => r.content), ['refund two'])
})

test('an ID is per tenant, and adding it elsewhere says so', async t => {
  const kb = await setup(t)
  const wrong = await kb.put(doc('contract', { tenant: 'globex' }), ['refund'])
  assert.deepEqual(wrong.same_id_elsewhere, [])
  assert.deepEqual((await kb.put(doc('contract'), ['refund'])).same_id_elsewhere, [{ id: wrong.id, tenant: 'globex', shared: false }])
})

test('adding a failed document again queues it again', async t => {
  const kb = await setup(t)
  const fail = () => kb.db.exec(`UPDATE api.gregale_embed_jobs SET failed_at=now(), failure_code='x', attempts=8 WHERE row_key=(SELECT jsonb_build_object('id',id) FROM api.gregale_kb_knowledge_chunks WHERE content='refund b')`)
  await kb.put(doc('a'), ['refund a', 'refund b'])
  await fail()
  await kb.embed()
  assert.equal((await kb.list()).documents.find(d => d.external_id === 'a').state, 'failed')
  const again = await kb.put(doc('a'), ['refund a', 'refund b'])
  assert.deepEqual([again.state, again.chunks, again.chunks_reused], ['indexing', 2, 1])
  assert.equal((await kb.list()).chunks_failed, 0)
  assert.equal(await kb.embed(), 1)
  assert.deepEqual(await kb.search(user('x', 'acme')), ['refund a', 'refund b'])
})

test('the list shows the waiting version, and no failure of text that is gone', async t => {
  const kb = await setup(t)
  const fail = () => kb.db.exec(`UPDATE api.gregale_embed_jobs SET failed_at=now(), failure_code='x'`)
  const { id } = await kb.put(doc('a', { title: 'one', source_version: 'e1' }), ['refund one'])
  await kb.embed()
  await kb.put(doc('a', { source_version: 'e2' }), ['refund two'])
  await fail()
  let list = await kb.list()
  assert.deepEqual([list.documents[0].title, list.documents[0].source_version, list.chunks_failed], [null, 'e2', 1])
  await kb.put(doc('a', { source_version: 'e3' }), ['refund three'])
  await kb.embed()
  list = await kb.list()
  assert.deepEqual([list.documents[0].source_version, list.documents[0].state, list.chunks_failed], ['e3', 'ready', 0])
  await kb.put(doc('a'), ['refund four'])
  await fail()
  await kb.as(backend, 'SELECT api.knowledge_delete_document($1)', [id])
  assert.equal((await kb.list()).chunks_failed, 0)
})

test('unchanged text costs no embedding, and a newer update replaces a waiting one', async t => {
  const kb = await setup(t)
  await kb.put(doc('a'), ['refund one'])
  await kb.embed()
  const again = await kb.put(doc('a', { title: 'renamed' }), ['refund one'])
  assert.deepEqual([again.state, again.chunks_reused], ['ready', 1])
  assert.equal((await kb.searchAll(user('x', 'acme'))).passages[0].title, 'renamed')
  assert.equal(await kb.embed(), 0)
  await kb.put(doc('a'), ['refund two'])
  await kb.put(doc('a'), ['refund three'])
  // The chunk of the replaced update is gone; its job is settled as empty.
  await kb.embed()
  assert.deepEqual(await kb.search(user('x', 'acme')), ['refund three'])
  await kb.put(doc('a'), ['refund four'])
  assert.equal((await kb.put(doc('a'), ['refund three'])).state, 'ready', 'back to the current text')
  await kb.embed()
  assert.deepEqual(await kb.search(user('x', 'acme')), ['refund three'])
})

test('a passage carries its citation', async t => {
  const kb = await setup(t)
  await kb.put(doc('docs/refunds.md', { title: 'Refunds', url: 'https://acme.example/refunds', source_version: 'e1' }), [{ content: 'Card refund takes five days', heading: 'Refunds > Cards', locator: { line_start: 8, line_end: 9 } }])
  await kb.embed()
  const [p] = (await kb.searchAll(user('x', 'acme'))).passages
  assert.deepEqual({ ...p, document_id: 0, indexed_at: 0 }, { document_id: 0, indexed_at: 0, external_id: 'docs/refunds.md', title: 'Refunds', url: 'https://acme.example/refunds', source_version: 'e1', heading: 'Refunds > Cards', locator: { line_start: 8, line_end: 9 }, position: 0, content: 'Card refund takes five days' })
})

test('bad documents are refused and change nothing', async t => {
  const kb = await setup(t)
  for (const [document, chunks, error] of [
    [{ readers: [], tenant: 'acme' }, ['x'], /external_id/],
    [{ external_id: 'a' }, ['x'], /either a tenant or shared/],
    [{ external_id: 'a', tenant: '' }, ['x'], /either a tenant or shared/],
    [{ external_id: 'a', tenant: 'acme', shared: true }, ['x'], /either a tenant or shared/],
    [{ external_id: 'a', shared: true, readers: ['user:alice'] }, ['x'], /shared document/],
    [doc('a', { readers: ['alice'] }), ['x'], /readers are/],
    [doc('a', { readers: ['user:'] }), ['x'], /readers are/],
    [doc('a', { readers: 'everyone' }), ['x'], /array/],
    [doc('a', { readers: Array.from({ length: 201 }, (_, i) => `user:${i}`) }), ['x'], /at most 200/],
    [doc('a'), [], /1 to 5000/],
    [doc('a'), [' \n'], /each chunk/],
    [doc('a'), ['refund', '\u00a0\ufeff'], /each chunk/],
    [doc('a'), ['x'.repeat(7999)], /each chunk/],
    [doc('a'), ['返'.repeat(2667)], /each chunk/],
    [doc('a'), [{ content: 'x'.repeat(7990), heading: 'nine char' }], /each chunk/],
  ]) await assert.rejects(kb.put(document, chunks), error, JSON.stringify(document).slice(0, 80))
  assert.equal((await kb.list()).totals.documents, 0)
})

test('the owner sees state, readers and failures; delete removes everything', async t => {
  const kb = await setup(t)
  const { id } = await kb.put(doc('a', { readers: [] }), ['refund'])
  await kb.put(doc('b'), ['other'])
  await kb.db.exec(`UPDATE api.gregale_embed_jobs SET failed_at=now(), failure_code='x' WHERE row_key=(SELECT jsonb_build_object('id',id) FROM api.gregale_kb_knowledge_chunks WHERE content='refund')`)
  let list = await kb.list()
  assert.deepEqual([list.totals, list.chunks_failed], [{ documents: 2, indexing: 2, without_readers: 1 }, 1])
  assert.deepEqual(Object.fromEntries(list.documents.map(d => [d.external_id, d.state])), { a: 'failed', b: 'indexing' })
  await kb.embed()
  assert.equal((await kb.list()).documents.find(d => d.external_id === 'b').state, 'ready')
  const del = async () => (await kb.as(backend, 'SELECT api.knowledge_delete_document($1) AS r', [id]))[0].r
  assert.deepEqual(await del(), { deleted: true })
  assert.deepEqual(await del(), { deleted: false })
  assert.equal((await kb.db.query(`SELECT 1 FROM api.gregale_kb_knowledge_chunks WHERE content='refund'`)).rows.length, 0)
})

test('a small tenant in a large index still gets its passages', async t => {
  const kb = await setup(t)
  const big = Array.from({ length: 3000 }, (_, i) => `refund filler ${i}`)
  await kb.put(doc('big', { tenant: 'globex' }), big)
  await kb.put(doc('small'), Array.from({ length: 5 }, (_, i) => `rare passage ${i}`))
  // Every vector of the large tenant is nearer to the query.
  await kb.db.exec(`UPDATE api.gregale_kb_knowledge_chunks SET embedding = CASE WHEN content LIKE 'rare%' THEN '[0,1,0]' ELSE ('[1,'||(id%100)/10000.0||',0]') END::vector; ANALYZE`)
  const found = await kb.search(user('x', 'acme'), 'nothing matches these keywords', 5)
  assert.equal(found.length, 5, JSON.stringify(found))
})

test('a reader of more chunks than are compared one by one uses the index', async t => {
  const kb = await setup(t)
  for (const part of ['one', 'two']) await kb.put(doc(part), Array.from({ length: 2600 }, (_, i) => `filler ${part} ${i}`))
  await kb.db.exec(`ALTER TABLE api.gregale_kb_knowledge_chunks DISABLE TRIGGER gregale_kb_embedded;
    UPDATE api.gregale_kb_knowledge_chunks SET embedding = ('['||cos(id/900.0)||','||sin(id/900.0)||',0]')::vector;
    ALTER TABLE api.gregale_kb_knowledge_chunks ENABLE TRIGGER gregale_kb_embedded;
    UPDATE api.gregale_kb_knowledge_chunks SET embedding = embedding WHERE content LIKE '% 0'; ANALYZE`)
  const exact = (await kb.db.query(`SELECT content FROM api.gregale_kb_knowledge_chunks ORDER BY embedding <=> '[1,0,0]' LIMIT 10`)).rows.map(r => r.content)
  const found = await kb.search(user('x', 'acme'), 'unmatched words', 10)
  assert.equal(found.length, 10)
  assert.ok(found.filter(c => exact.includes(c)).length >= 8, JSON.stringify({ found, exact }))
  assert.deepEqual(await kb.search(user('x', 'globex'), 'unmatched words', 10), [])
})

test('the gateway serves exactly the knowledge base\'s functions and none of its tables', { skip: !process.env.DATA_API_RUNTIME_DIR }, async t => {
  const { inspectClient } = await import(`${process.env.DATA_API_RUNTIME_DIR}/types.mjs`)
  const kb = await setup(t)
  const snapshot = await inspectClient(kb.db, ['api'], { privilegeRole: 'gregale_data_api' })
  assert.deepEqual(snapshot.functions.map(f => f.name).sort(), ['delete_document', 'list_documents', 'put_document', 'search', 'set_group', 'set_readers'].map(f => `knowledge_${f}`))
  assert.deepEqual(snapshot.tables.map(t => t.name), [])
})

test('the migration can run again and refuses another model', async t => {
  const kb = await setup(t)
  await kb.put(doc('a'), ['refund'])
  await kb.embed()
  await kb.db.exec(`BEGIN; ${migration} COMMIT;`)
  assert.deepEqual(await kb.search(user('x', 'acme')), ['refund'])
  await assert.rejects(kb.db.exec(`BEGIN; ${migration.replaceAll("'tiny'", "'other'")} COMMIT;`), /another embedding model/)
})
