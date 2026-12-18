# ADR-20261208120000: Switching to the Data API from Supabase and other Postgres hosts

- Status: Accepted
- Date: 2026-12-08
- Related: ADR-650 (schema-generated Data API), ADR-1190 (application Auth),
  ADR-20261021101510 (Data API file storage), ADR-20261129120500 (Data API
  easy start path), ADR-20261130090000 (Auth import from providers),
  ADR-20261026140223 (RLS required)

## Context

Most teams that could use the Data API already run on Supabase, Neon or
another Postgres host. Two things keep them there: their code is written
against `supabase-js` or `postgrest-js`, and moving a database, its users and
its files is a project.

The Data API is closer to Supabase than it looks. It runs the pinned
PostgREST 14.3 behind Gregale's gateway, serves `/rest/v1` and `/storage/v1`,
and Gregale Auth is a pinned GoTrue, the server behind Supabase Auth. But
nothing tests that the clients work unchanged, and they do not:

- `supabase-js` sends `Authorization: Bearer <anon key>` on every request
  without a session. The gateway treats any `Authorization` header as a user
  token and refuses it (`token_invalid`); anonymous access needs no header.
- `supabase-js` derives its auth URL from the one project URL
  (`<url>/auth/v1`). Gregale Auth is served from its own app, and the Data API
  answers 404 there.
- Supabase RLS policies use `auth.uid()`, `auth.jwt()`, `auth.role()` and the
  roles `anon`, `authenticated` and `service_role`. The Data API runs every
  request as one login role and puts the caller's claims in
  `request.jwt.claims`, with `gregale_access` set to `user`, `anonymous` or
  `server`. Policies moved verbatim would either fail to apply or, worse,
  apply to no one.
- Imports are capped at 1 MiB and 1,000 rows (the starter's CSV importer).

## Decision

Owner decisions (2026-12-08), all three parts:

### 1. Clients work unchanged, proven in CI

- `supabase-js` (data, auth and storage calls) and `postgrest-js` must work
  against a Data API without code changes beyond the URL and key. A suite
  under `tests/data-api/compat` runs the real, version-pinned clients against
  the runtime, PostgREST 14.3 and PostgreSQL in the Data API acceptance job.
  A client upgrade is a deliberate bump of that pin.
- Where the gateway differs from Supabase, it matches Supabase by default.
  A difference stays only when matching would weaken security, and each one
  is listed on one page (`docs/data-api-compatibility.md`) with the error a
  client sees.
- **Error codes on storage-js routes.** Those routes answer Supabase's error
  body, so `code` is Supabase's (`NoSuchKey`, `NoSuchBucket`, ...): storage-js
  and the code built on it match on it. The stable Gregale code is in
  `gregale_code` on the same body. Gregale's own routes keep their `code`.
- **Publishable key.** Each Data API gets a publishable key (`gpk_` + 43
  characters, shown by `data-api keys`). It is not a secret: it names the API
  and grants exactly what a request with no `Authorization` header gets
  (anonymous access under RLS and the public read/RPC rules). The gateway
  accepts it as `apikey` and as `Authorization: Bearer gpk_…`; a user token in
  `Authorization` wins over an `apikey`. Any other unrecognized bearer token is
  still refused, never downgraded to anonymous.
- **Auth on the same URL.** A Data API created with `--auth APP` forwards
  `/auth/v1/*` to that Auth app's `/auth/v1/*`. The upstream comes from the
  API's configuration, never from the request, so the route cannot reach any
  other host. The Data API's own budgets and usage do not count these
  requests.
  The edge stamps the Data API's address on what it sends the Auth app, so
  the Data API signs the edge-verified client address with a secret it
  shares with that app (`x-gregale-forwarded-client`: address, time and
  HMAC-SHA256; good for 60 s). The Auth app makes a valid one its
  `X-Real-IP`, so its per-address budgets and GoTrue's rate limits count
  each user, not the Data API. `create --auth` and `keys --auth` set the
  secret on both apps (`DATA_API_AUTH_FORWARD_SECRET`,
  `AUTH_FORWARDER_SECRET_<API>`) and restart the Auth app fresh.
- Realtime stays on its own endpoint (out of scope here).

### 2. Bulk import

`gregale data-api import NAME TABLE FILE` reads CSV, JSON (an array of
objects) or NDJSON. Parquet is later. Two write paths:

- **Owner path (default for owners).** The CLI streams rows into PostgreSQL
  with `COPY` through the database tunnel `postgres connect` uses, with the
  `migration` binding. Any size; RLS is not applied, as for any owner action.
  `--dry-run` loads into a temporary table in a transaction that rolls back
  and reports every row that fails a type, constraint or foreign key, with its
  line number. `--upsert-on COLS` merges on a unique key; without it rows are
  inserted and a duplicate fails the import. Batches commit separately, and
  `--resume` continues from the last committed line recorded in a local
  progress file (CSV and NDJSON; a JSON array is one value and is not
  resumable).
- **RLS path (`--as SUBJECT`).** Rows go through the Data API with a server
  key and `x-gregale-subject`, so the table's policies decide what is
  accepted, exactly as for that user. Batches follow the Data API's request
  and row limits.
- Limits (file size, batch rows and bytes, reported errors) live in
  `pkg/api/limits.go`.

### 3. Moving from Supabase or any Postgres

`gregale data-api move supabase --project REF --db-url URL` and
`gregale data-api move postgres --db-url URL` copy a source into a new
or existing Data API.

- **Runs on the user's machine.** The CLI reads the source and writes to
  Gregale; source credentials never reach Gregale servers.
- **Supabase brings everything:** user schemas (tables, views, functions,
  triggers, extensions Gregale offers), RLS policies, grants, data, Auth users
  (through Auth import from providers, ADR-20261130090000) and Storage
  buckets and objects. **Any other Postgres** brings the database only.
  Supabase-managed schemas (`auth`, `storage`, `realtime`, `graphql`,
  `supabase_*`, `extensions` internals) are never copied as schema.
- **Policy translation.** The target gets a small `auth` compatibility schema:
  `auth.uid()`, `auth.jwt()` and `auth.role()` read `request.jwt.claims`, and
  `auth.role()` maps `gregale_access` (`user` → `authenticated`,
  `anonymous` → `anon`, `server` → `service_role`). Policies written `TO
  authenticated`, `TO anon` or `TO service_role` are rewritten to the Data
  API's login role with the matching `auth.role()` condition added. Any
  policy, grant or function the translator cannot map exactly is reported
  and not applied; the move stops before cutover until the owner resolves it.
- **Copy, then verify.** One consistent snapshot copy (a repeatable-read
  export of the source). Then `move … --verify` compares row counts and
  per-table checksums and replays a sample of read requests against both
  APIs. Writes made to the source after the snapshot are reported by table;
  `--since SNAPSHOT` copies them as a final top-up before the owner switches
  traffic. No logical replication.

## Consequences

- Teams can point existing `supabase-js` and `postgrest-js` code at Gregale,
  and CI catches any regression before a release.
- The publishable key is new public surface; it carries no more power than an
  anonymous request, and rotating it only breaks clients that embed it.
- The `/auth/v1` route makes the Data API app a hop on sign-in requests; when
  the Data API is parked, a sign-in wakes it.
- Owner-path imports bypass RLS by design; `--as` exists for imports that must
  obey policies.
- The move covers Supabase's common shapes. Anything exotic is reported
  rather than guessed, so some moves need a manual step before cutover.

## Alternatives considered

- **A per-API "Supabase mode" flag** keeping today's behavior by default:
  rejected. The differences that matter (the anon key, `/auth/v1`) are safe to
  match, and a flag doubles the behavior to test.
- **Redirecting `/auth/v1` to the Auth app:** browsers lose the request body
  or hit CORS on cross-origin redirects of `POST`; a fixed-upstream proxy works
  for every client.
- **Server-side moves with stored source credentials:** faster on slow links,
  but Gregale would hold third-party database secrets.
- **Logical replication for near-zero downtime:** needs replication rights on
  the source and much more machinery; copy, verify and top-up covers most
  moves.

## Amendment 1 (2026-12-08): how the database move is built

- **Command shape.** `gregale data-api move supabase|postgres NAME` (the CLI
  tree takes no hyphenated verbs, so not `move-from`). The
  source URL is read from an environment variable (`--db-url-env`, default
  `GREGALE_MOVE_SOURCE_URL`) instead of a `--db-url` flag, so it stays out of
  shell history and process lists. `--since` takes the state file the copy
  wrote (`gregale-move-NAME-SCOPE.json`), which records each table and its
  change counter; it holds no credentials.
- **One target transaction.** Schema, rows, sequences, policies and the
  schema move commit together, so a failed move leaves nothing to clean up.
  The DDL comes from `pg_dump --schema-only --snapshot`, split into pre-data
  and post-data, with policies, grants, publications and objects that depend
  on uncopied schemas filtered out of the archive's table of contents by OID.
- **`public` becomes `api`.** The Data API serves `api` and excludes
  `public` from its login's grants. Objects are created where the dump names
  them, then moved with `ALTER … SET SCHEMA` (references by OID follow), and
  the moved objects get the `api` schema's default grants explicitly.
- **Translated policies apply to every role**, as `data-api policy add`
  writes them, with the `auth.role()` condition doing the role check, rather
  than naming the Data API's login.
- **`service_role` keeps Supabase's meaning.** It bypasses RLS on Supabase, so
  every table with RLS gets a `gregale_service_role` policy granting
  server-key requests full access. This matches Supabase by default; owners
  who want server keys under their other policies remove it.
- **Changes since the copy** come from `pg_stat_user_tables` counters read
  before the snapshot is exported (a racing write is reported, never missed).
  The top-up merges every changed table on its primary or first all-NOT-NULL
  unique key: deletes children first, then upserts parents first.
- **Auth users** are written from the same snapshot to a local 0600 JSON
  Lines file (no tokens) and imported with `auth import --from supabase`,
  keeping IDs and bcrypt hashes; deleted, anonymous and banned users stay
  behind (a ban has no Gregale equivalent, so importing would unban).
- **Storage** (`--storage --project REF`) downloads each file with the
  service-role key and uploads it through the Data API with a server key
  acting as the owner. A temporary server-only policy on `storage_objects`
  covers the copy and is dropped after; storage policies and public buckets
  are listed, not translated.
- **`--verify --project REF`** also replays an anonymous read of each moved
  table against both APIs (anon key vs publishable key).

## Amendment 2 (2026-12-16): anonymous reads survive the move

The 2026-12-15 production journey moved a table with an `anon` SELECT policy
and its publishable-key read then answered 401 `token_required`: the Data API
serves tokenless requests only for relations on `DATA_API_PUBLIC_READ`, and
the move never put any there. Owner decision: the move adds them itself.

- A moved `api` table with row-level security and a permissive `SELECT` or
  `ALL` policy for `anon` or `PUBLIC` (one the move applied) goes on the
  allowlist; the move then restarts the API (fresh restart, waited on) after
  the migration tunnel closes. Policies still decide the rows.
- Settings are sealed, so an allowlist already stored cannot be merged: the
  move keeps it and lists the tables to add as a manual step. More tables than
  the allowlist holds (`DataAPIPublicReadMaxRelations`) are listed the same way.
- The receipt names the tables it added (`public_read`).
