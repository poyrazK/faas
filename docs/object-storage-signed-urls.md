# Share and upload single objects with signed URLs

A signed URL lets someone without Gregale credentials download or upload one
object for a few minutes. Gregale issues it, so your backend needs no S3 SDK,
and an upload URL writes exactly once. Use it to hand a report to a
customer, let a mobile app upload a photo, or pass a file to another
service.

## Sign a download

```sh
gregale bucket list my-api
gregale bucket sign my-api BUCKET_ID reports/2026-12.pdf --expires 15m
```

The command prints the URL and a `curl` line to fetch it. URLs last five
minutes by default and at most fifteen.

## Sign an upload

An upload URL is bound to the exact size and content type of the file:

```sh
gregale bucket sign my-api BUCKET_ID avatars/42.png \
  --method PUT --size-bytes 18231 --content-type image/png
```

It prints the URL, the headers to send, and a ready `curl` command:

```sh
curl -X PUT -H 'Content-Length: 18231' -H 'Content-Type: image/png' \
  --data-binary @avatar.png 'https://s3.gregale.dev/...'
```

Send exactly those headers and a body of exactly `--size-bytes`, with a plain
HTTP client. Never add your Gregale credentials to the request.

## Sign from your backend

Your API asks Gregale for the URL and returns it to the client:

```http
POST https://api.gregale.dev/v1/apps/my-api/buckets/BUCKET_ID/signed-url
Authorization: Bearer $GREGALE_TOKEN
Content-Type: application/json

{"method": "PUT", "key": "avatars/42.png", "size_bytes": 18231, "content_type": "image/png", "expires_in": 300}
```

The response:

```json
{
  "url": "https://s3.gregale.dev/...",
  "method": "PUT",
  "headers": {"Content-Length": "18231", "Content-Type": "image/png"},
  "expires_at": "2026-12-09T19:23:30Z",
  "upload_id": "01a25c3e-..."
}
```

The client sends `method` to `url` with `headers` and the file. For a
download, request `{"method": "GET", "key": "avatars/42.png"}`. `upload_id`
is the write receipt for an upload, which you can check later.

Signing through the API needs a token with full access. A key limited to
`storage:read` or `storage:write` also needs a per-bucket grant, and bucket
grants are not generally available yet. A backend that runs on Gregale can
avoid holding a full-access token: bind the bucket to the app and sign with
an S3 SDK, as shown for [boto3](object-storage-boto3.md#presigned-urls) and
the [AWS SDK for JavaScript](object-storage-aws-sdk-js.md#presigned-urls).
Those URLs are standard S3 presigned URLs, without Gregale's write-once
guarantee and storage reservation.

Treat a URL as a secret until it expires: do not log it or store it.

## How upload URLs behave

- **They write once.** Repeating the same upload after it succeeded returns
  the saved result and does not write again. Sending different content to a
  used URL fails with `409 OperationAborted`; request a new URL to write
  the key again.
- **They hold the key.** From the moment it is issued, an unused upload URL
  reserves its key and the storage for the file, until it is used or
  expires. Signing the same key again meanwhile fails with
  `409 object_storage_conflict`, so do not retry the signing call
  automatically.
- **They stop when access does.** Revoking the API key that signed a URL
  stops URLs that have not been used yet.
- **Each bucket holds up to 1,024 unused URLs** at a time.

## Name the downloaded file

A signed `GET` or `HEAD` can set the download name with a
`response-content-disposition` of `attachment` or `inline`, for example
`attachment; filename="Q4 report.pdf"`. Other `response-*` overrides, such
as `response-content-type`, answer `501 NotImplemented`.

HTML, SVG, XML and JavaScript files are always served as attachments from
`s3.gregale.dev`, with `X-Content-Type-Options: nosniff`, so a file a user
uploaded never runs as a page. To host pages, use a
[public bucket](object-storage-public-buckets.md) on your app's hostname.

## Process the file after upload

The client does not need to call your app when it finishes. Add a trigger to
the bucket and Gregale calls your app for each new object; see
[Run code when a file is uploaded to a bucket](object-storage-upload-triggers.md).

## Browsers on your own site

A page on your own domain that uploads to `s3.gregale.dev` makes a
cross-origin request, which the browser checks against the bucket's CORS
rules. Bucket CORS rules are not generally available yet. Until then, send
uploads from your site's pages to your app, or accept them on your app's
hostname with an [upload route](object-storage-upload-routes.md) from your
own trusted clients.

## Related

- [Upload large objects with the multipart API](object-storage-multipart-uploads.md)
- [Use boto3 with Gregale object storage](object-storage-boto3.md): presigned URLs signed by your own credentials
- [Fix common object storage errors](object-storage-troubleshooting.md)
