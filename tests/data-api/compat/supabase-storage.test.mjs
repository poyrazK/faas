// storage-js through supabase-js against the Data API's file storage
// (ADR-20261208120000): uploads with and without upsert, FormData uploads,
// downloads, info and exists, folder lists, signed and public URLs, bulk
// removal, and the routes Gregale answers as unsupported.
import test from 'node:test'
import assert from 'node:assert/strict'
import { createClient } from '@supabase/supabase-js'
import { enabled, publishableKey, startStack, bucketServer, storageSQL } from './harness.mjs'

const alice = { id: '00000000-0000-4000-8000-00000000a11c', email: 'alice@example.com', password: 'alice-password' }
const bob = { id: '00000000-0000-4000-8000-000000000b0b', email: 'bob@example.com', password: 'bob-password' }
const options = { auth: { persistSession: false, autoRefreshToken: false, detectSessionInUrl: false } }

const policies = `
  CREATE POLICY own_uploads ON api.storage_objects
    USING (bucket = 'uploads' AND owner = current_setting('request.jwt.claims', true)::jsonb ->> 'sub')
    WITH CHECK (bucket = 'uploads' AND owner = current_setting('request.jwt.claims', true)::jsonb ->> 'sub');
  CREATE POLICY read_avatars ON api.storage_objects FOR SELECT USING (bucket = 'avatars');
  CREATE POLICY write_avatars ON api.storage_objects FOR INSERT WITH CHECK (bucket = 'avatars' AND owner = current_setting('request.jwt.claims', true)::jsonb ->> 'sub');
  GRANT SELECT, INSERT, UPDATE, DELETE ON api.storage_objects TO {{role}};
  GRANT SELECT, INSERT, UPDATE, DELETE ON api.gregale_storage_uploads TO {{role}};
  GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA api TO {{role}};
`

async function signIn(url, user) {
  const client = createClient(url, publishableKey, options)
  const { error } = await client.auth.signInWithPassword({ email: user.email, password: user.password })
  assert.equal(error, null, JSON.stringify(error))
  return client
}

test('storage-js: uploads, downloads, lists, signed URLs and removal follow storage_objects RLS', { skip: !enabled, timeout: 90000 }, async t => {
  const bucket = await bucketServer(t)
  const stack = await startStack(t, { name: 'compat_storage', setupSQL: (await storageSQL()) + ';' + policies, users: [alice, bob],
    extraEnv: { DATA_API_STORAGE: 'on', DATA_API_PUBLIC_READ: 'api.storage_objects', ...bucket.env('UPLOADS'), ...bucket.env('AVATARS') } })
  const client = await signIn(stack.url, alice)
  const files = client.storage.from('uploads')

  // upload() without upsert creates only.
  const created = await files.upload('alice/a.txt', Buffer.from('hello'), { contentType: 'text/plain' })
  assert.equal(created.error, null, JSON.stringify(created.error))
  assert.equal(created.data.path, 'alice/a.txt')
  assert.equal(created.data.fullPath, 'uploads/alice/a.txt')
  assert.match(created.data.id, /^[0-9a-f]{32}$/)
  const duplicate = await files.upload('alice/a.txt', Buffer.from('again'), { contentType: 'text/plain' })
  assert.equal(duplicate.error?.status, 409)
  assert.equal(duplicate.error?.message, 'The resource already exists')
  assert.equal((await (await files.download('alice/a.txt')).data.text()), 'hello')
  const replaced = await files.upload('alice/a.txt', Buffer.from('hello again'), { contentType: 'text/plain', upsert: true })
  assert.equal(replaced.error, null, JSON.stringify(replaced.error))
  assert.notEqual(replaced.data.id, created.data.id)
  assert.equal((await (await files.download('alice/a.txt')).data.text()), 'hello again')
  assert.equal(bucket.objects.size, 1, 'the replaced version is deleted')

  // A Blob goes up as FormData, streamed.
  const bytes = Buffer.from(Array.from({ length: 70000 }, (_, i) => i % 251))
  const blob = await files.upload('alice/photos/b.bin', new Blob([bytes], { type: 'application/octet-stream' }))
  assert.equal(blob.error, null, JSON.stringify(blob.error))
  const downloaded = await files.download('alice/photos/b.bin')
  assert.deepEqual(Buffer.from(await downloaded.data.arrayBuffer()), bytes)
  assert.equal(downloaded.data.type, 'application/octet-stream')

  // update() replaces through PUT.
  assert.equal((await files.update('alice/a.txt', Buffer.from('bye'), { contentType: 'text/plain' })).error, null)
  assert.equal(await (await files.download('alice/a.txt', { cacheNonce: '1' })).data.text(), 'bye')

  const info = await files.info('alice/a.txt')
  assert.equal(info.error, null, JSON.stringify(info.error))
  assert.deepEqual([info.data.name, info.data.size, info.data.contentType, info.data.bucketId], ['alice/a.txt', 3, 'text/plain', 'uploads'])
  assert.deepEqual((await files.exists('alice/a.txt')).data, true)
  assert.deepEqual((await files.exists('alice/missing.txt')).data, false)

  assert.equal((await files.upload('alice/c.txt', Buffer.from('c'), { contentType: 'text/plain' })).error, null)
  const listed = await files.list('alice')
  assert.equal(listed.error, null, JSON.stringify(listed.error))
  assert.deepEqual(listed.data.map(f => [f.name, f.id === null]), [['a.txt', false], ['c.txt', false], ['photos', true]])
  assert.equal(listed.data[0].metadata.size, 3)
  assert.deepEqual((await files.list('alice', { search: 'c' })).data.map(f => f.name), ['c.txt'])
  assert.deepEqual((await files.list('alice', { limit: 1, offset: 1 })).data.map(f => f.name), ['c.txt'])
  assert.deepEqual((await files.list()).data.map(f => f.name), ['alice'])
  assert.deepEqual((await files.list('alice/photos')).data.map(f => f.name), ['b.bin'])

  // Signed URLs redirect to the bucket's presigned URL; anyone may follow them.
  const signed = await files.createSignedUrl('alice/a.txt', 60)
  assert.equal(signed.error, null, JSON.stringify(signed.error))
  assert.ok(signed.data.signedUrl.startsWith(`${stack.url}/storage/v1/object/sign/uploads/alice/a.txt?token=`))
  const followed = await fetch(signed.data.signedUrl)
  assert.equal(followed.status, 200)
  assert.equal(await followed.text(), 'bye')
  const redirect = await fetch(signed.data.signedUrl, { redirect: 'manual' })
  assert.equal(redirect.status, 302)
  assert.ok(redirect.headers.get('location').startsWith(`${bucket.origin}/real-uploads/_gregale/objects/`))
  const tampered = await fetch(`${stack.url}/storage/v1/object/sign/uploads/x?token=${Buffer.from('{"k":"../etc","q":"a=b"}').toString('base64url')}`)
  assert.equal(tampered.status, 400)
  const many = await files.createSignedUrls(['alice/a.txt', 'alice/missing.txt'], 60)
  assert.equal(many.error, null, JSON.stringify(many.error))
  assert.equal(many.data[0].error, null)
  assert.equal(await (await fetch(many.data[0].signedUrl)).text(), 'bye')
  assert.deepEqual([many.data[1].path, many.data[1].signedUrl], ['alice/missing.txt', null])
  assert.equal((await files.createSignedUrl('alice/a.txt', 0)).error?.status, 400)

  // Another user's session sees and changes nothing of Alice's.
  const other = (await signIn(stack.url, bob)).storage.from('uploads')
  assert.equal((await other.download('alice/a.txt')).error?.status, 404)
  assert.deepEqual((await other.exists('alice/a.txt')).data, false)
  assert.deepEqual((await other.list('alice')).data, [])
  assert.equal((await other.upload('alice/a.txt', Buffer.from('x'), { contentType: 'text/plain', upsert: true })).error?.status, 403)
  assert.deepEqual((await other.remove(['alice/a.txt'])).data, [])
  assert.equal((await other.createSignedUrl('alice/a.txt', 60)).error?.status, 404)

  // Public URLs serve what the policies let anyone read.
  const avatars = client.storage.from('avatars')
  assert.equal((await avatars.upload(`${alice.id}.png`, Buffer.from('png'), { contentType: 'image/png' })).error, null)
  const publicURL = avatars.getPublicUrl(`${alice.id}.png`).data.publicUrl
  assert.equal(publicURL, `${stack.url}/storage/v1/object/public/avatars/${alice.id}.png`)
  const anonymous = await fetch(publicURL)
  assert.equal(anonymous.status, 200)
  assert.equal(await anonymous.text(), 'png')
  assert.equal((await fetch(`${stack.url}/storage/v1/object/public/uploads/alice/a.txt`)).status, 404)
  assert.equal((await createClient(stack.url, publishableKey, options).storage.from('avatars').upload('x.png', Buffer.from('x'))).error?.status, 401)

  // remove() deletes rows the caller may delete, then their bytes.
  const removed = await files.remove(['alice/a.txt', 'alice/photos/b.bin', 'alice/never.txt'])
  assert.equal(removed.error, null, JSON.stringify(removed.error))
  assert.deepEqual(removed.data.map(f => f.name).sort(), ['alice/a.txt', 'alice/photos/b.bin'])
  assert.deepEqual((await files.list('alice')).data.map(f => f.name), ['c.txt'])
  assert.equal(bucket.objects.size, 2)

  // Buckets are bound to the app; the bucket API lists them read-only.
  const buckets = await client.storage.listBuckets()
  assert.equal(buckets.error, null, JSON.stringify(buckets.error))
  assert.deepEqual(buckets.data.map(b => b.name), ['avatars', 'uploads'])
  assert.equal((await client.storage.getBucket('uploads')).data.id, 'uploads')
  const create = await client.storage.createBucket('new')
  assert.equal(create.error?.status, 403)
  assert.match(create.error?.message, /gregale data-api storage enable/)

  // Unsupported operations say so.
  assert.equal((await files.download('alice/c.txt', { transform: { width: 10 } })).error?.status, 501)
  assert.equal((await files.move('alice/c.txt', 'alice/d.txt')).error?.status, 501)
  assert.equal((await files.copy('alice/c.txt', 'alice/d.txt')).error?.status, 501)
  assert.equal((await files.createSignedUploadUrl('alice/e.txt')).error?.status, 501)
})
