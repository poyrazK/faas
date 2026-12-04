# ADR: Data API file storage

Date: 2026-10-21
Status: Accepted
Related: [ADR-650](650-schema-generated-data-api.md), [ADR 20261018170742](20261018170742-data-api-access-modes-and-clients.md), [ADR-1035](1035-developer-managed-object-storage.md), [ADR-1190](1190-application-auth.md), [ADR-20261016151947](20261016151947-live-queries-incremental-engine.md)

## Context

Applications built on a Data API need files as well as rows: avatars,
attachments, exports. Managed object storage (ADR-1035) serves compute, through
bucket-scoped credentials bound to an app. A browser cannot use those
credentials, and managed buckets accept CORS only from origins the platform
configures, so a browser cannot upload to them directly either.

Application Auth (ADR-1190) signs storage URLs for its own users, using
`authorize()` roles and organization-scoped keys. A Data API, though, accepts
tokens from any issuer, and its owner writes access rules as row-level
security in their own database. Files should follow the same rules, decided by
the same engine, so that "users see their own files" is one policy.

## Decision

### Files are rows

- The owner adds a table `storage_objects` to the Data API's first exposed
  schema (normally `api`), with a migration that
  `gregale data-api storage sql` prints. Its columns are `bucket`, `name`,
  `owner`, `size`, `content_type`, `created_at` and `updated_at`, with key
  `(bucket, name)`. RLS is enabled on it.
- **Policies decide access.** The owner writes policies on it like on any
  table: SELECT governs downloads, INSERT and UPDATE govern uploads (`WITH
  CHECK` can bound `size` or `content_type`), and DELETE governs removal.
  `owner` defaults to the caller's `sub`. A guard trigger keeps `owner` and
  `created_at` on update.
- **Writes only through storage endpoints.** The guard trigger
  `storage_objects_guard` refuses every insert, update and delete unless the
  request's claims carry `gregale_storage: "write"`.
  - That claim is gateway-owned. The runtime removes it from every incoming
    token, as it does `gregale_access`, and adds it only to its own storage
    calls.
  - So a REST write cannot make the table disagree with the bucket, while
    REST reads, generated types and live reads of the table work as for any
    table. A file list is a query on `storage_objects`.
- **Startup check.** At startup the runtime checks that the table exists in
  the first schema with RLS enabled, and that the enabled guard trigger fires
  before each row insert, update and delete, with the claim check in its body.
  - If not, it reports `data_api_storage_unsafe` and turns only storage off:
    storage routes answer `503 storage_unavailable` and REST keeps serving.
  - So turning storage on before the migration that adds the table takes
    nothing else down, and a broken table never serves files.

### Buckets

- `gregale data-api storage enable NAME --bucket BUCKET` provisions the bucket
  if needed and binds it to the Data API app with read and write access, as
  `gregale add bucket` does. The binding arrives as `GREGALE_S3_<BUCKET>_*`
  secrets, the same shape Application Auth uses. The command then sets
  `DATA_API_STORAGE=on`.
- With storage on, every bucket bound to the app is a storage bucket, named by
  its binding. The credentials never leave the runtime.

### Endpoints

All routes are under `/storage/v1`, on the Data API's own origin and CORS
policy. They take the same credentials as REST: a user token, a server key, or
no token for anonymous reads.

| Route | Authorization (as the caller, through PostgREST) | Then |
|---|---|---|
| `PUT /object/{bucket}/{name}` | upsert the row with `Prefer: tx=rollback` | stream the body to the bucket, then upsert for real |
| `GET`/`HEAD /object/{bucket}/{name}` | read the row | stream the object, passing `Range` through |
| `POST /sign/{bucket}/{name}` | read the row | return a SigV4 GET URL valid for 60 seconds |
| `DELETE /object/{bucket}/{name}` | delete the row with `Prefer: tx=rollback` | delete the object, then the row |

- **Errors.** A refused write answers `403 storage_forbidden`. A row the caller
  may not see answers `404 storage_not_found`, the same as a missing one. A
  dry run that succeeds but whose commit fails (for example, a policy changed
  meanwhile) answers `503 storage_commit_failed` and leaves the object
  unreachable through the Data API.
- **Signed URLs.** They point at the bucket's endpoint and need no CORS, so
  they serve `<img>`, `<video>` and download links.
- **Uploads.**
  - Uploads need `Content-Length` and at most
    `DATA_API_STORAGE_MAX_OBJECT_BYTES`: 25 MiB by default, 100 MiB at most
    (`DataAPIStorageObject*Bytes`).
  - The body is streamed with a signed `content-length`, so the bucket stores
    exactly the size the policy approved.
- **Downloads.** They carry `Content-Security-Policy: sandbox` and
  `X-Content-Type-Options: nosniff`, so an uploaded HTML file cannot run as
  the Data API's origin.
- **Who may call what.**
  - Anonymous downloads and signing need `storage_objects` in the public-read
    allowlist; RLS still decides which rows. Anonymous uploads and deletes are
    refused.
  - A server key restricted to relations must list `storage_objects`, and a
    read-only key may only download.
  - The Data API's read-only mode refuses uploads and deletes.

### Resources

- **Admission.** Authorization queries run inside the runtime's SQL admission
  and request deadline, like any REST request. Transfers then release the
  admission slot, so a slow upload never holds a database connection. Each
  instance runs at most `DataAPIStorageTransfers` (4) transfers at once and
  answers `503 storage_busy` beyond that. Each transfer must finish within
  `DataAPIStorageTransferTimeout` (120 s).
- **Usage and billing.** Storage requests count in usage reporting like
  REST requests, with download bytes as response bytes. Bucket capacity,
  quotas and billing are object storage's (ADR-1320).
- **Restart only.** As with other Data API settings, storage takes effect on a
  fresh restart.

## Consequences

- Owners keep one authorization model, and file lists are ordinary queries
  that live reads can follow.
- Bytes pass through the Data API's VM. That avoids per-origin bucket CORS
  and keeps credentials server-side, at the cost of the VM's bandwidth and a
  per-object ceiling well below object storage's own.
- A commit that fails after a successful transfer can leave an object without
  a row. Such objects are unreachable through the Data API and visible to the
  owner in the bucket.
- The TypeScript SDK gains `createStorageClient`. Python and Go clients call
  the same routes; typed helpers there come later.

## Rejected alternatives

- **Direct browser uploads to presigned URLs.** They need bucket CORS for every
  application origin, which managed buckets do not expose. They also cannot
  record the upload's metadata in the same step.
- **A separate storage policy language.** It would duplicate RLS and drift
  from the owner's data rules.
- **Reusing Application Auth's signer.** It ties storage to one issuer and to
  organization-scoped keys, while a Data API accepts any issuer.
- **A private `gregale_storage` schema.** The Data API login would need grants
  outside the schema that migration owners already grant to it, and file
  lists would lose REST and live reads.

## Amendment 1 (2026-10-27): every upload writes a new object key

**Context.** Uploads wrote their bytes at the object's name, between an
authorizing dry run and the committed row. Two users could both pass the dry
run for a name nobody had created yet; if the second user's bytes landed after
the first user's commit, they replaced the first user's file, and only then
did the second commit fail the update policy. The row then pointed at bytes
its owner never wrote.

**Decision.**

1. `storage_objects` gains `object_key text`, constrained to
   `_gregale/objects/<32 hex>`. Every upload stores its bytes under a fresh key
   and records it in its row; downloads, signed links and removal follow the
   row's key. A row without one (one the owner inserts, or one written before
   this amendment) names its bytes by its name.
2. Keys are 128 bits read from `/dev/urandom`: the restore hook reseeds the
   kernel generator, while instances restored from one snapshot share Node's
   in-process generator until it reseeds itself.
3. Old bytes go only after the new row commits: an overwrite deletes the
   version it replaced (the one the caller could see before uploading), a
   refused or failed upload deletes only its own bytes, and a removal also
   deletes a version a concurrent upload committed. Deletion is best effort;
   a failure leaves unreferenced bytes, never a row without its bytes.
4. The runtime refuses storage (`503 storage_unavailable`, REST keeps serving)
   for a table without `object_key`. `gregale data-api storage sql --upgrade`
   prints the column for an existing table; new tables get it from
   `data-api storage sql`.
5. Upload responses and the SDK do not expose `object_key`; REST reads of
   `storage_objects` do, as they expose every column.

**Consequences.** Concurrent overwrites by authorized users, or a version the
caller could not see, can leave unreferenced bytes in the bucket; they are
unreachable through the Data API and visible to the owner. Existing storage
tables need the upgrade migration before a runtime with this amendment serves
files.

## Amendment 2 (2026-11-05): an upload rereads what it replaces before committing

An upload read the version it replaces before streaming its bytes and deleted
those bytes after committing. When another upload of the same name committed
while the bytes streamed, the version actually replaced was that one, and its
bytes stayed in the bucket with nothing pointing to them. The upload now reads
the row again just before its commit and deletes the bytes of both versions it
read, never its own. Only the moment between that read and the commit remains
a race, instead of the whole transfer; deletion stays best effort.

## Amendment 3 (2026-11-07): removals commit before deleting bytes; transfers per client

**Removals commit first.** A removal deleted the object's bytes and then
committed the row deletion. A commit that failed or was refused left a row
pointing at missing bytes. It now commits the row deletion first, then deletes
the bytes the committed row referenced, including a newer version an upload
committed after the dry run. That deletion is best effort: a failure leaves the
bytes unreferenced, never a row without its bytes.

**Transfers per client.** An instance streams at most `DataAPIStorageTransfers`
(4) transfers at once, each for up to two minutes. One slow client (any
signed-in user, or an anonymous visitor when storage is publicly readable)
could hold all of them and keep storage at `503 storage_busy` for everyone.
One signed-in subject or anonymous visitor now holds at most
`DataAPIStorageTransfersPerClient` (2), and is answered
`429 storage_client_busy` with the limit beyond that. Server keys (trusted
backends) are bounded by the instance total only.

## Amendment 4 (2026-12-04): signed links up to 7 days, with a download name

**Context.** A signed link worked for a fixed 60 seconds. That serves
`<img>` and `<video>`, but not a link a person shares, emails or opens later.

**Decision.**

- `POST /storage/v1/sign/{bucket}/{name}` takes an optional JSON body
  (at most `DataAPIStorageSignBodyMaxBytes`, 4 KiB):
  `{"expires_in": seconds, "download": true | "name"}`. Without a body the
  link lasts 60 seconds, as before.
  - `expires_in` is whole seconds from 1 to `DataAPIStorageSignedURLMaxTTL`
    (7 days, SigV4's own limit for query-signed URLs); anything else answers
    `400 storage_invalid_expiry` with the limit.
  - `download` signs `response-content-disposition` into the URL, so the
    bucket serves the file as an attachment. `true` keeps the last segment of
    the file's name, with the characters a download name refuses replaced by
    `_` and cut to the byte limit (stored names may hold quotes and reach
    1024 bytes); a string of 1 to `DataAPIStorageDownloadNameMaxBytes`
    (255) bytes without control characters, quotes, slashes or backslashes
    renames it (`400 storage_invalid_download_name` otherwise). The header
    carries an ASCII fallback and the exact UTF-8 name (RFC 6266).
  - Any other field answers `400 storage_invalid_sign_options`.
- **Who may sign.** Unchanged: whoever may read the row (RLS SELECT) may sign
  it, for any lifetime up to the cap. A link outlives later policy changes for
  its lifetime.
- **No revocation.** Links stay direct bucket URLs, so a view never wakes the
  Data API or counts as a request. They cannot be revoked one by one; since
  amendment 1 every upload stores new bytes, so replacing or removing the file
  ends every link to it. Rotating the bucket binding's credentials ends all of
  them.
- **Surfaces.** The SDK's `signedUrl(name, { expiresIn, download })`;
  `gregale data-api storage link NAME BUCKET/FILE --expires --download
  --download-as`; the MCP tool `gregale_create_data_file_link` (`data:read`,
  toolset `diagnose`, 1 hour by default). The CLI and the tool sign through
  apid's MCP data read route with a new `sign_file` operation, so the
  owner's MCP key and subject decide, as for `history show`.
- **Audit.** MCP reads are not audited, but a signed link is a bearer share of
  the file for up to 7 days: apid records `data_api.mcp_sign_file` (app,
  bucket, file, the sign options and the Data API's status) for every
  `sign_file`, read-only keys included.
- **Skew.** A runtime from before this amendment ignores the body and signs
  for 60 seconds. The CLI and the MCP tool compare the link's
  `X-Amz-Expires` with what they asked for (`api.ParseDataAPISignedLink`)
  and ask for a redeploy instead of returning a shorter link. apid N-1
  refuses the `sign_file` operation, so apid ships before the CLI uses it.

**Rejected.** Links served by the Data API from a links table (revocable, no
7-day cap): every view would wake a parked API and count against its usage,
for a need the delete/replace rule already covers. A smaller cap for signed-in
users than for server keys: RLS already decides who may read the file, and a
user who can read it can download and share it anyway.
