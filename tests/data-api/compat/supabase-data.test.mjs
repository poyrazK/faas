// supabase-js and postgrest-js against the Data API (ADR-20261208120000):
// the publishable key, sign-in through /auth/v1 and the query builder, with
// each client's default settings, so code moved from Supabase runs unchanged.
import test from 'node:test'
import assert from 'node:assert/strict'
import { createClient } from '@supabase/supabase-js'
import { PostgrestClient } from '@supabase/postgrest-js'
import { enabled, publishableKey, startStack } from './harness.mjs'

const alice = { id: '00000000-0000-4000-8000-00000000a11c', email: 'alice@example.com', password: 'alice-password' }
const bob = { id: '00000000-0000-4000-8000-000000000b0b', email: 'bob@example.com', password: 'bob-password' }

const setupSQL = `
  CREATE TABLE api.posts (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, title text NOT NULL, published boolean NOT NULL DEFAULT true);
  ALTER TABLE api.posts ENABLE ROW LEVEL SECURITY;
  CREATE POLICY read_published ON api.posts FOR SELECT USING (published);
  CREATE TABLE api.notes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner text NOT NULL DEFAULT current_setting('request.jwt.claims', true)::json->>'sub',
    body text NOT NULL, rank int NOT NULL DEFAULT 0, post_id bigint REFERENCES api.posts(id));
  ALTER TABLE api.notes ENABLE ROW LEVEL SECURITY;
  CREATE POLICY own ON api.notes USING (owner = current_setting('request.jwt.claims', true)::json->>'sub');
  CREATE TABLE api.tags (name text PRIMARY KEY, uses int NOT NULL DEFAULT 0, owner text NOT NULL DEFAULT current_setting('request.jwt.claims', true)::json->>'sub');
  ALTER TABLE api.tags ENABLE ROW LEVEL SECURITY;
  CREATE POLICY own ON api.tags USING (owner = current_setting('request.jwt.claims', true)::json->>'sub');
  CREATE FUNCTION api.note_count(min_rank int DEFAULT 0) RETURNS bigint LANGUAGE sql STABLE AS $$ SELECT count(*) FROM api.notes WHERE rank >= min_rank $$;
  CREATE FUNCTION api.whoami() RETURNS text LANGUAGE sql STABLE AS $$ SELECT current_setting('request.jwt.claims', true)::json->>'sub' $$;
  COMMENT ON FUNCTION api.note_count(int) IS '@gregale:rpc'; COMMENT ON FUNCTION api.whoami() IS '@gregale:rpc';
  INSERT INTO api.posts (title, published) VALUES ('hello', true), ('draft', false), ('second', true);
  GRANT SELECT ON api.posts TO {{role}};
  GRANT SELECT, INSERT, UPDATE, DELETE ON api.notes, api.tags TO {{role}};
  GRANT EXECUTE ON FUNCTION api.note_count(int), api.whoami() TO {{role}};
`

const options = { auth: { persistSession: false, autoRefreshToken: false, detectSessionInUrl: false } }

test('supabase-js: publishable key, password sign-in through /auth/v1 and the query builder', { skip: !enabled, timeout: 90000 }, async t => {
  const stack = await startStack(t, { name: 'compat_data', setupSQL, users: [alice, bob], extraEnv: { DATA_API_PUBLIC_READ: 'api.posts' } })

  // Anonymous: the publishable key alone reads what the owner made public.
  const anon = createClient(stack.url, publishableKey, options)
  const posts = await anon.from('posts').select('id, title').order('id')
  assert.equal(posts.error, null, JSON.stringify(posts.error))
  assert.deepEqual(posts.data.map(p => p.title), ['hello', 'second'])
  const hidden = await anon.from('notes').select('*')
  assert.ok(hidden.error || hidden.data.length === 0, 'anonymous must not read notes')

  // Sign in through the API's own /auth/v1, as supabase-js does.
  const client = createClient(stack.url, publishableKey, options)
  const signedIn = await client.auth.signInWithPassword({ email: alice.email, password: alice.password })
  assert.equal(signedIn.error, null, JSON.stringify(signedIn.error))
  assert.equal(signedIn.data.user.id, alice.id)
  const login = stack.auth.seen.find(r => r.url.startsWith('/auth/v1/token'))
  // The publishable key is the gateway's; Auth gets neither it nor cookies.
  assert.deepEqual([login.headers.apikey, login.headers.authorization], [undefined, undefined])
  assert.equal(login.headers.cookie, undefined)
  const wrong = await createClient(stack.url, publishableKey, options).auth.signInWithPassword({ email: alice.email, password: 'nope' })
  assert.equal(wrong.error?.status, 400)
  const me = await client.auth.getUser()
  assert.equal(me.error, null, JSON.stringify(me.error))
  assert.equal(me.data.user.email, alice.email)

  // Writes and reads follow RLS under the user's own token.
  const inserted = await client.from('notes').insert([{ body: 'one', rank: 1, post_id: 1 }, { body: 'two', rank: 2 }, { body: 'three', rank: 3, post_id: 3 }]).select()
  assert.equal(inserted.error, null, JSON.stringify(inserted.error))
  assert.deepEqual(inserted.data.map(n => [n.owner, n.body]), [[alice.id, 'one'], [alice.id, 'two'], [alice.id, 'three']])
  const minimal = await client.from('notes').insert({ body: 'four', rank: 4 })
  assert.equal(minimal.error, null, JSON.stringify(minimal.error))
  assert.equal(minimal.status, 201)
  assert.equal(minimal.data, null)

  const filtered = await client.from('notes').select('body').gte('rank', 2).in('body', ['two', 'three', 'four']).order('rank', { ascending: false }).limit(2)
  assert.deepEqual(filtered.data, [{ body: 'four' }, { body: 'three' }])
  const ranged = await client.from('notes').select('body', { count: 'exact' }).order('rank').range(1, 2)
  assert.equal(ranged.count, 4)
  assert.deepEqual(ranged.data.map(n => n.body), ['two', 'three'])
  const head = await client.from('notes').select('*', { count: 'exact', head: true })
  assert.equal(head.count, 4)
  assert.equal(head.data, null)
  const pattern = await client.from('notes').select('body').ilike('body', 'T%').order('body')
  assert.deepEqual(pattern.data.map(n => n.body), ['three', 'two'])
  const either = await client.from('notes').select('body').or('rank.eq.1,body.eq.four').order('rank')
  assert.deepEqual(either.data.map(n => n.body), ['one', 'four'])

  const single = await client.from('notes').select('body, post:posts(title)').eq('body', 'one').single()
  assert.equal(single.error, null, JSON.stringify(single.error))
  assert.deepEqual(single.data, { body: 'one', post: { title: 'hello' } })
  const none = await client.from('notes').select('*').eq('body', 'missing').maybeSingle()
  assert.deepEqual([none.error, none.data], [null, null])
  const many = await client.from('notes').select('*').single()
  assert.equal(many.error?.code, 'PGRST116')

  const updated = await client.from('notes').update({ rank: 10 }).eq('body', 'one').select('rank')
  assert.deepEqual(updated.data, [{ rank: 10 }])
  const upserted = await client.from('tags').upsert([{ name: 'a', uses: 1 }, { name: 'b', uses: 1 }]).select('name, uses')
  assert.equal(upserted.error, null, JSON.stringify(upserted.error))
  const again = await client.from('tags').upsert({ name: 'a', uses: 5 }).select('name, uses')
  assert.deepEqual(again.data, [{ name: 'a', uses: 5 }])
  const ignored = await client.from('tags').upsert({ name: 'b', uses: 9 }, { ignoreDuplicates: true }).select()
  assert.deepEqual(ignored.data, [])
  const deleted = await client.from('notes').delete().eq('body', 'two').select('body')
  assert.deepEqual(deleted.data, [{ body: 'two' }])

  const count = await client.rpc('note_count', { min_rank: 3 })
  assert.equal(count.error, null, JSON.stringify(count.error))
  assert.equal(count.data, 3)
  const who = await client.rpc('whoami')
  assert.equal(who.data, alice.id)

  // Database errors keep PostgREST's shape.
  const missing = await client.from('nope').select('*')
  assert.equal(missing.error?.code, 'PGRST205')
  const invalid = await client.from('notes').insert({ rank: 1 })
  assert.equal(invalid.error?.code, '23502')

  // Another user sees none of Alice's rows.
  const other = createClient(stack.url, publishableKey, options)
  assert.equal((await other.auth.signInWithPassword({ email: bob.email, password: bob.password })).error, null)
  assert.deepEqual((await other.from('notes').select('*')).data, [])
  assert.equal((await other.rpc('note_count')).data, 0)

  // Sign-out drops back to the publishable key.
  assert.equal((await client.auth.signOut()).error, null)
  const after = await client.from('notes').select('*')
  assert.ok(after.error || after.data.length === 0)

  // An unknown token is refused, never served as anonymous.
  const forged = createClient(stack.url, publishableKey, { ...options, global: { headers: { Authorization: 'Bearer not-a-token' } } })
  const refused = await forged.from('posts').select('*')
  assert.equal(refused.status, 401)
  const unknownKey = createClient(stack.url, 'gpk_' + 'X'.repeat(43), options)
  assert.equal((await unknownKey.from('posts').select('*')).status, 401)
})

test('postgrest-js against /rest/v1 with a bearer token and an explicit schema', { skip: !enabled, timeout: 90000 }, async t => {
  const stack = await startStack(t, { name: 'compat_pgrst', setupSQL, users: [alice], extraEnv: { DATA_API_PUBLIC_READ: 'api.posts' } })
  const token = await stack.sign(alice.id)
  const rest = new PostgrestClient(`${stack.url}/rest/v1`, { headers: { Authorization: `Bearer ${token}` }, schema: 'api' })
  assert.equal((await rest.from('notes').insert({ body: 'x' })).error, null)
  const rows = await rest.from('notes').select('owner, body')
  assert.deepEqual(rows.data, [{ owner: alice.id, body: 'x' }])
  const unknownSchema = await new PostgrestClient(`${stack.url}/rest/v1`, { headers: { Authorization: `Bearer ${token}` }, schema: 'other' }).from('notes').select('*')
  assert.equal(unknownSchema.error?.code, 'PGRST106')
  const anon = new PostgrestClient(`${stack.url}/rest/v1`, { headers: { apikey: publishableKey } })
  assert.deepEqual((await anon.from('posts').select('title').eq('id', 1)).data, [{ title: 'hello' }])
})
