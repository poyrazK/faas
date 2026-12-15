# Accept uploads on your app's hostname with upload routes

An upload route turns `POST https://<your-app-host>/uploads/<name>` into a
direct write to one of your buckets. Gregale checks the caller's API key,
the size and the content type, then streams the body to the bucket without
waking your app. Use it for clients you issue Gregale API keys to: your own
services, devices, scripts or partners' integrations.

## Create a route

```http
POST https://api.gregale.dev/v1/apps/my-api/upload-routes
Authorization: Bearer $GREGALE_TOKEN
Content-Type: application/json

{"name": "avatar", "bucket_id": "BUCKET_ID", "key_prefix": "avatars",
 "max_bytes": 5242880, "allowed_content_types": ["image/png", "image/jpeg"]}
```

- `name` is the path segment after `/uploads/`: lowercase letters, digits
  and hyphens, starting with a letter.
- `key_prefix` is where uploads land in the bucket.
- `max_bytes` caps each upload. Every upload is one request, so it must also
  fit the bucket's single-upload limit (`max_single_put_bytes` in
  `GET /v1/apps/my-api/buckets`).
- `allowed_content_types` lists the accepted `Content-Type` values;
  wildcards such as `image/*` work. Left empty, any type except active
  content (below) is accepted.

Posting the same `name` again updates the route. `GET` on the same path
lists your routes, and `DELETE .../upload-routes/avatar` removes one.

## Give a client a key

The uploading client needs an API key with the `storage:write` scope. The
route authorizes writes to its bucket, so the key needs no other access:

```sh
gregale key create avatar-uploader --scopes storage:write
```

A key limited to some projects can upload only to apps in those projects,
and a key bound to an organization only to that organization's apps.

## Upload

The client sends the file as the raw request body:

```sh
curl -X POST https://my-api.gregale.app/uploads/avatar \
  -H "Authorization: Bearer $UPLOAD_KEY" \
  -H "Content-Type: image/png" \
  -H "Idempotency-Key: avatar-42-v1" \
  --data-binary @avatar.png
```

A successful upload answers `201` with the stored object:

```json
{"id": "…", "bucket_id": "…", "key": "avatars/<key-id>/<uuid>",
 "bytes": 18231, "content_type": "image/png", "etag": "…", "status": "completed"}
```

Gregale picks the object key: the route's prefix, the ID of the API key that
uploaded, then a random UUID. Each key's uploads stay under its own folder,
and a client cannot overwrite another client's files. Store the returned
`key` in your database to find the file later.

## Retry safely

Send an `Idempotency-Key` header (up to 128 bytes) with every upload. A
retry with the same key returns the first result instead of storing the
file twice. Reusing a key with a different file or content type answers
`409`. If the first attempt is still waiting for storage to confirm it, the
retry also answers `409`; try again with the same key.

To check an upload later, read its receipt:

```sh
curl https://my-api.gregale.app/uploads/avatar/receipts/RECEIPT_ID \
  -H "Authorization: Bearer $UPLOAD_KEY"
```

## Active content is refused by default

HTML, SVG, XML, XSL and JavaScript files are accepted only when the route
lists their exact type. An empty list or a wildcard never admits them, so
`image/*` does not admit `image/svg+xml`. A route that writes to a public
bucket cannot list them at all, because the file would be served as a page
on your app's hostname; such uploads answer `415`.

## Process each upload

The upload never reaches your app. To resize an image or scan a document
once it lands, add a trigger to the bucket; see
[Run code when a file is uploaded to a bucket](object-storage-upload-triggers.md).

## Upload routes or signed URLs

| | Upload route | [Signed URL](object-storage-signed-urls.md) |
|---|---|---|
| Client holds | A Gregale API key with `storage:write` | Nothing; the URL is the permission |
| Object key | Chosen by Gregale, per API key | Chosen by your backend |
| Calls your backend first | No | Yes, to get the URL |
| Host | Your app's hostname | `s3.gregale.dev` |

Do not ship a Gregale API key in a public web page or a mobile app you
distribute. For end users, issue signed URLs from your backend, or receive
the file in your app.

## Related

- [Object storage](object-storage.md)
- [API keys](auth.md#api-keys)
