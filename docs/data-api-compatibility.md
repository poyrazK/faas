# Supabase client compatibility

Code written for Supabase runs against a Gregale Data API with only a new URL
and key. `supabase-js`, including its auth and storage clients, and
`postgrest-js` work unchanged. The Data API acceptance
job runs pinned versions (2.120.0) of both libraries against the runtime,
PostgREST 14.3 and PostgreSQL on every runtime change, so a release that
breaks them does not ship.

Where Gregale behaves differently from Supabase, it matches Supabase unless
matching would weaken security. Every difference is listed on this page, with
the error a client gets.

## Connect

```sh
gregale data-api keys shop-data
```

```text
URL:             https://shop-data.gregale.app
Publishable key: gpk_…
Auth:            URL/auth/v1 forwards to https://shop-auth.gregale.app/auth/v1
```

```js
import { createClient } from '@supabase/supabase-js'

const supabase = createClient('https://shop-data.gregale.app', 'gpk_…')
```

- **The publishable key** plays the role of Supabase's anon key. It is not a
  secret: it grants exactly what a request without a token gets, which is
  anonymous access under your RLS policies and the API's public read and RPC
  rules. `data-api create` makes one. For an API created earlier, run
  `gregale data-api keys NAME --rotate`. Rotating it replaces the old key.
- **Signed-in users.** When an API verifies tokens from a Gregale Auth app
  (`data-api create --auth APP`, or `data-api keys NAME --auth APP` later,
  which also points the API's issuer, JWKS and audience at that app),
  the API forwards `URL/auth/v1/*` to that app. `supabase.auth.signUp`,
  `signInWithPassword`, `getUser` and `signOut` then work as on Supabase, and
  `supabase.from(...)` sends the user's token.
  Sign-in limits count each user's own address: the API passes it to the
  Auth app signed with a secret the two apps share, which those commands set
  up (they restart the Auth app so it reads the secret).
- **Server-side code** uses a server key (`gregale data-api server-key
  create`) in place of Supabase's service-role key:
  `createClient(URL, 'gdsk_…')`. Unlike service_role, a server key does not
  bypass RLS (see [Server keys](data-api-reference.md#server-keys-for-trusted-backends)).
- **Schema.** supabase-js asks for the `public` schema by default. When
  `public` is not exposed, the API serves its default schema (`api` for
  `data-api create`) instead, so no `db.schema` option is needed. Any other
  schema the API does not expose fails with `PGRST106`, as on Supabase.

## Database (`supabase.from`, `rpc`)

Requests go to real PostgREST 14.3, so filters, ordering, ranges, counts,
embedded resources, `single()`/`maybeSingle()`, upserts and error codes
(`PGRST116`, `23505`, …) behave as on Supabase.

| Difference | Why | What a client sees |
|---|---|---|
| A function is callable through `rpc()` only when the owner opts it in with `COMMENT ON FUNCTION … IS '@gregale:rpc'` | PostgreSQL grants `EXECUTE` on new functions to every role by default, so exposing all functions exposes helpers nobody meant to publish | `404 not_found` for a function without the comment |
| Every exposed table and view needs row-level security, unless the owner lists it in `--allow-without-rls` | A table without RLS would be readable and writable by every signed-in user | `403 rls_required` |
| Anonymous requests read only relations listed in `--public-read` and call only functions in `--public-rpc` | The publishable key is public, so anonymous access is opt-in per relation | `403 public_read_not_allowed` (Supabase would answer with the rows RLS lets `anon` see, often `[]`) |
| An unknown `Authorization` token or `apikey` is refused, never served as anonymous | A mistyped or expired credential must not silently lose its identity | `401 token_invalid` |
| SQL policies read the caller from `current_setting('request.jwt.claims', true)::jsonb ->> 'sub'`; there is no `auth` schema with `auth.uid()` unless you create one | The Data API runs as one login role and keeps the identity in claims, not in database roles such as `anon` and `authenticated` | An undefined-function error from policies that call `auth.uid()` |

## Auth (`supabase.auth`)

Gregale Auth is GoTrue, the server behind Supabase Auth, so the auth API is
the same. The Data API forwards `/auth/v1/*` to the Auth app with the request
body (at most 64 KiB) and answers `502 auth_unavailable` when the Auth app does
not answer within 30 seconds. Cookies are not forwarded; supabase-js keeps the
session in its own storage.

## Storage (`supabase.storage`)

Files live in buckets bound to the app (`gregale data-api storage enable
NAME --bucket BUCKET`; see
[Store files with a Data API](data-api-file-storage.md)). The rows in
`storage_objects` and their RLS policies decide every upload, download, list
and removal, as on Supabase.

Supported: `upload` (with and without `upsert`, raw bodies and
`Blob`/`File`), `update`, `download`, `info`, `exists`, `list`
(with `prefix`, `limit`, `offset`, `sortBy`, `search`), `remove`,
`createSignedUrl`, `createSignedUrls`, `getPublicUrl`, `listBuckets` and
`getBucket`. Errors carry `statusCode`, `error` and `message`; a missing
object answers code `NoSuchKey`, so `exists()` returns `false`. Gregale's
stable code for the same error is in `gregale_code`.

| Difference | Why | What a client sees |
|---|---|---|
| Buckets cannot be created, changed, emptied or deleted through the API | Buckets are bound to the app with their own credentials | `403 storage_bucket_managed` from `createBucket`, `updateBucket`, `emptyBucket`, `deleteBucket` |
| Whether a bucket is public is decided by RLS on `storage_objects` (and `--public-read`), not a bucket flag; `listBuckets` reports `public: false` | One rule for every read path | `getPublicUrl` URLs serve what policies let anyone read; others answer `404` |
| Image transformations are not available | Not built yet | `501 storage_transform_unsupported` from `transform` options |
| `move` and `copy` are not available | Not built yet | `501 storage_copy_unsupported` |
| Signed upload URLs (`createSignedUploadUrl`, `uploadToSignedUrl`) are not available | An upload is authorized as the signed-in user when it happens; a URL that carries that authority needs a key the runtime does not keep between restarts | `501 storage_signed_upload_unsupported`; upload with the user's session instead |
| A signed URL redirects (`302`) to the bucket's own presigned URL, and its `download` option is ignored | The bucket checks the signature and expiry; the API holds no signing key between restarts | The file downloads under its stored name |
| Passing your own `FormData` to `upload` or `update` is refused | storage-js adds `cacheControl` after your file in that form; the API streams the file without buffering, so it cannot tell where the file ends | `400 storage_invalid_multipart`; pass the `File` or `Blob` itself |
| `list` returns at most 1,000 entries per call (`limit + offset ≤ 1000`), and finds folders among the first 1,000 nested files | Bounded work per request | `400 storage_invalid_list` above the bound |
| `remove` and `createSignedUrls` take at most 1,000 names | Bounded work per request | `400 storage_invalid_name` with `limit` and `observed` |
| `update` on a name that does not exist creates the file | `PUT` is also Gregale's own replace route | The file is created |
| `cacheControl` and `metadata` are not stored; downloads are served `private, no-store` | Files are served under RLS, so shared caches must not keep them | `Cache-Control: private, no-store` |

## Not covered here

- Realtime (`supabase.channel`) uses its own endpoint; see
  [Keep Data API results live](data-api-live-reads.md).
- Edge Functions run as Gregale functions or apps, not under `/functions/v1`.
- Moving an existing Supabase database, with its policies, is
  `gregale data-api move supabase`; see
  [Move from Supabase or another Postgres](data-api-reference.md#move-from-supabase-or-another-postgres).
  Its Auth users import with `gregale auth import --from supabase`, and its
  Storage files copy with `--storage`.
