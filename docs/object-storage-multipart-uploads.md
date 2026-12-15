# Upload large objects with the multipart API

Files too large for one request go up in parts. Gregale's multipart API
plans the parts for you, signs a URL for each one, and keeps the session
for 24 hours so an interrupted upload can resume where it stopped. This page
covers the HTTP API, for clients you write yourself. The `gregale` CLI and
S3 SDKs do all of this on their own; see
[Upload and download large files with the Gregale CLI](object-storage-cli-transfers.md)
and [Use the S3 API](object-storage-s3-api.md).

## When you need it

A single upload is capped by the bucket's `max_single_put_bytes`, and any
request through `s3.gregale.dev` by 64 MiB. Read the limits that apply to
your account with:

```sh
curl https://api.gregale.dev/v1/apps/my-api/buckets -H "Authorization: Bearer $GREGALE_TOKEN"
```

`max_single_put_bytes`, `max_part_bytes` and `max_upload_bytes` are in the
response. An object can have at most 10,000 parts.

These calls need a token with full access. A key limited to
`storage:write` also needs a per-bucket grant, which is not generally
available yet.

## 1. Start the upload

Declare the final key and the exact total size:

```http
POST /v1/apps/my-api/buckets/BUCKET_ID/multipart-uploads

{"key": "exports/2026-12.parquet", "size_bytes": 734003200, "content_type": "application/octet-stream"}
```

The response is the session (values here are an example):

```json
{"id": "UPLOAD_ID", "key": "exports/2026-12.parquet", "size_bytes": 734003200,
 "part_size_bytes": 67108864, "part_count": 11, "state": "active",
 "expires_at": "…", "created_at": "…"}
```

Gregale reserves storage for the whole file and chooses `part_size_bytes`.
Every part has that size except the last, which holds the rest. Part
numbers start at 1.

## 2. Upload each part

Sign a URL for one part, then send exactly that part's bytes to it:

```http
POST /v1/apps/my-api/buckets/BUCKET_ID/multipart-uploads/UPLOAD_ID/parts/1/signed-url

{"expires_in": 300}
```

The response holds `url`, `method` and `headers`. Send the part with exactly
those headers and no Gregale credentials, and keep the `ETag` response
header: completion needs it. Part URLs last five minutes by default and at
most fifteen, so sign each part shortly before sending it.

Send two to four parts at a time. More parallel parts do not go faster: the
storage endpoint runs a few parts per account at once, and a part that waits
too long answers `503 SlowDown` with `Retry-After`. Wait, sign a fresh URL
and send the part again.

## 3. Complete

List every part with its ETag, in order:

```http
POST /v1/apps/my-api/buckets/BUCKET_ID/multipart-uploads/UPLOAD_ID/complete

{"parts": [{"part_number": 1, "etag": "\"…\""}, {"part_number": 2, "etag": "\"…\""}]}
```

The object appears under its key only when completion succeeds. Gregale
records the request before it assembles the parts, so completion is safe to
retry: an identical retry returns the stored result, or the same failure,
without repeating the work.

## Resume after an interruption

A session lives for 24 hours. To continue it:

- `GET .../multipart-uploads/UPLOAD_ID/parts` lists the parts storage has
  confirmed, with their ETags. Upload only the missing ones.
- `GET .../multipart-uploads/UPLOAD_ID` returns the session and its state.
- If you lost the upload ID, `GET .../multipart-uploads` lists your open
  sessions for the bucket.

Starting again with the same key, size and content type returns the
existing session instead of a new one. To make sure it belongs to the same
file, send a `resume_fingerprint` when you start: a lowercase 64-character
hex digest of the file, such as its SHA-256. A different or missing
fingerprint on a session started with one answers
`409 object_multipart_resume_mismatch`; abort the old session to start over.

## Abort

An unfinished session reserves storage for the whole file until it expires.
Abort it when you give up:

```http
DELETE /v1/apps/my-api/buckets/BUCKET_ID/multipart-uploads/UPLOAD_ID
```

From the CLI, `gregale bucket multipart list my-api BUCKET_ID` shows open
sessions.

## Verify with SHA-256

Where the bucket supports it (`multipart_checksum_sha256` in the bucket
list), start with `"checksum_algorithm": "SHA256"`. Then:

1. Send each part's base64 SHA-256 as `checksum_sha256` when you sign it.
2. Send the `x-amz-checksum-sha256` header the signing response returns,
   unchanged, with the part.
3. Include each part's `checksum_sha256` when you complete.

Storage checks every part and the completed object. A completed session
reports the provider-verified composite checksum in `checksum_sha256`.

## Create-only and replace-only uploads

On buckets that support `conditional_multipart`, start the session with
`"if_none_match": "*"` to create the object only if the key is free, or
`"if_match": "\"ETAG\""` to replace it only if it has not changed. The
condition is checked at completion, and a failed one answers `412`. Look at
the current object before you start a new guarded upload.

## Related

- [Object storage](object-storage.md)
- [Share and upload single objects with signed URLs](object-storage-signed-urls.md)
- [Fix common object storage errors](object-storage-troubleshooting.md)
