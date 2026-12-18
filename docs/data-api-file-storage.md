# Store files with a Data API

Files are rows: a table `storage_objects` in your API's schema records every
stored file, and your row-level security policies on it decide who may
upload, download and remove each one. The same tokens, public-read allowlist
and server keys apply as for REST.

1. Add the table with a migration. The printed SQL creates it with RLS and a
   guard trigger, and includes example policies to adapt:

   ```sh
   gregale data-api storage export > migrations/sql/0005_storage.sql
   ```

   ```sql
   -- Signed-in users manage their own files in "uploads", up to 10 MiB each.
   CREATE POLICY own_uploads ON api.storage_objects
     USING (bucket = 'uploads' AND owner = current_setting('request.jwt.claims', true)::jsonb ->> 'sub')
     WITH CHECK (bucket = 'uploads' AND owner = current_setting('request.jwt.claims', true)::jsonb ->> 'sub' AND size <= 10485760);
   ```

2. Bind a bucket and turn storage on:

   ```sh
   gregale data-api storage enable shop-data --bucket uploads
   ```

   This creates the bucket if needed, binds it to the Data API app with read
   and write access, and restarts the API. In storage routes a bucket goes by
   its name in lower case with other characters as `_` (`user-files` becomes
   `user_files`). `storage status` lists them; `storage disable` turns storage
   off and keeps the buckets and their files.

3. Use it from the browser or a backend:

   ```ts
   import { createStorageClient } from '@gregale/data'

   const files = createStorageClient({ url: 'https://shop-data.gregale.app', accessToken: () => session.accessToken }).from('uploads')
   await files.upload(`${userId}/avatar.png`, file)            // a Blob brings its type
   const image = await (await files.download(`${userId}/avatar.png`)).blob()
   const { url } = await files.signedUrl(`${userId}/avatar.png`) // 60 seconds, no token, for <img src>
   const shared = await files.signedUrl(`${userId}/invoice.pdf`, { expiresIn: 7 * 86400, download: true })
   await files.remove(`${userId}/avatar.png`)
   ```

Each route asks PostgreSQL first, as the caller:

| Route | Your policies decide |
|---|---|
| `PUT /storage/v1/object/{bucket}/{name}` | INSERT, or UPDATE when replacing (`WITH CHECK` sees `size` and `content_type`) |
| `GET`/`HEAD /storage/v1/object/{bucket}/{name}` | SELECT |
| `POST /storage/v1/sign/{bucket}/{name}` | SELECT |
| `DELETE /storage/v1/object/{bucket}/{name}` | DELETE |

- **Refusals and missing files.** A refused upload answers
  `403 storage_forbidden`. A file the caller may not see answers
  `404 storage_not_found`, exactly like a missing one.
- **Owners.** `owner` is the caller's `sub`. A server key acting for a user
  (`X-Gregale-Subject`) uploads as that user. Replacing a file keeps its owner
  and creation time.
- **List files with queries.** Query `storage_objects` like any table: REST,
  generated types and [live reads](data-api-live-reads.md) all follow your policies.
  Only the storage routes can change its rows; REST writes to it are refused.
- **Signed links.** A signed link downloads the file straight from the bucket,
  without a token, until it expires. Links last 60 seconds unless the sign
  request's JSON body asks otherwise: `{"expires_in": 86400}` for up to
  604800 seconds (7 days, `storage_invalid_expiry` beyond), and
  `{"download": true}` or `{"download": "Q4 report.pdf"}` to make browsers
  save the file instead of showing it (`storage_invalid_download_name` for a
  name with quotes, slashes or control characters, or over 255 bytes). Anyone
  who can read the file can make a link of any length, and a link keeps
  working after your policies change. Links cannot be revoked one by one:
  replacing or removing the file ends every link to it, because each upload
  stores new bytes. From a terminal, `gregale data-api storage link NAME
  uploads/alice/invoice.pdf --expires 7d --download` signs as the
  [MCP data tools'](data-api-reference.md#agent-access-through-mcp) subject.
- **Visitors.** They can download and sign files when
  `api.storage_objects` is in the [public-read allowlist](data-api-reference.md#public-reads);
  policies still decide which files. Visitors cannot upload or remove files.
- **Sizes.** Uploads need `Content-Length` and are at most 25 MiB by default
  (`--max-object-bytes`, up to 100 MiB). Files stream through the Data API,
  four transfers at a time per instance, each within two minutes. One
  signed-in user or visitor holds at most two of them; another transfer
  answers `429 storage_client_busy` with `Retry-After`, and a busy instance
  `503 storage_busy`. Server keys share the instance's four.
- **Removals.** A removal deletes the row first, then the file's bytes, so a
  removal that fails leaves the file whole.
- **Safe serving.** Downloads are served with `Content-Security-Policy:
  sandbox` and `nosniff`, so an uploaded page cannot run as your API's
  origin.
- **Versions.** Each upload stores its bytes under a new `object_key` and
  replaces the previous version only once its row commits, so two uploads
  racing for one name never mix their bytes; a refused upload leaves the
  existing file untouched. The replaced version's bytes are deleted after the
  commit, including a version another upload committed while this one
  streamed. A row you insert yourself without `object_key`
  names its bytes by `name`.
- **Before the migration.** Until `storage_objects` exists with RLS, its
  guard trigger and `object_key`, storage routes answer
  `503 storage_unavailable` and the rest of the API keeps serving. A table
  created before `object_key` existed needs
  `gregale data-api storage export --upgrade` applied as a migration.

## Related

- [Data API](data-api.md): the everyday tasks.
- [Recovery and background workflows](data-api/workflows.md#resumable-storage-and-upload-receipts):
  resumable uploads and upload receipts.
- [Authorizing a Data API](data-api/authorization.md): write and test the
  policies storage uses.
- [Keep Data API results live](data-api-live-reads.md).
