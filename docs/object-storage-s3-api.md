# Use the S3 API with Gregale object storage

Every Gregale bucket answers the S3 API at `https://s3.gregale.dev`, so the
AWS SDKs, the AWS CLI and most S3 tools work with it once you change four
settings. This page lists those settings, how to get credentials, and what
the endpoint does differently from AWS S3. Buckets themselves are covered on
[Object storage](object-storage.md).

## Connection settings

| Setting | Value |
|---|---|
| Endpoint | `https://s3.gregale.dev` |
| Region | `us-east-1` |
| Addressing | Path style: `https://s3.gregale.dev/{bucket}/{key}` |
| Signing | Signature Version 4 only |

Path-style addressing matters most. Without it, an SDK sends requests to
`{bucket}.s3.gregale.dev`, a hostname that does not exist, and the request
fails before it reaches Gregale. The SDK pages show the exact option for each
client:

- [boto3 (Python)](object-storage-boto3.md)
- [AWS SDK for JavaScript v3](object-storage-aws-sdk-js.md)
- [AWS CLI](object-storage-aws-cli.md)

## Get credentials

There are two kinds of S3 credentials, both scoped to one bucket:

- **An app binding.** `gregale add bucket assets --app my-api` creates the
  bucket if needed and gives the app six sealed environment variables,
  including an access key pair. Code running on Gregale should use this. See
  [Give an app access to a bucket](object-storage-app-access.md).
- **A standalone credential**, for code that runs elsewhere: a laptop, a CI
  job, another cloud. Create one with the API:

```sh
curl -X POST https://api.gregale.dev/v1/apps/my-api/buckets/BUCKET_ID/s3-credentials \
  -H "Authorization: Bearer $GREGALE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"label": "laptop", "permission": "read_write"}'
```

`permission` is `read`, `write` or `read_write`. The response holds
`access_key_id`, `secret_access_key`, `endpoint`, `region` and
`addressing_style`. The secret is returned only this once, so store it
straight away. `gregale bucket list my-api` prints the bucket IDs.

List a bucket's credentials with `GET` on the same path; the list never
includes secrets. Revoke one with
`DELETE .../s3-credentials/CREDENTIAL_ID`. Revocation applies from the next
request. A bucket can have up to 10 active credentials.

## What works

Object reads and writes, listings, `HEAD`, deletes (including
`DeleteObjects`), multipart uploads, object tags, `CopyObject` and presigned
URLs all work as they do on S3. Conditional writes (`If-None-Match: *` to
create only, `If-Match` to replace only an unchanged object) work on single
uploads.

Presigned PUT URLs can carry object metadata, tags and a checksum in their
signed query parameters. Gregale keeps the metadata and checks the checksum
before it writes; conflicting or duplicate values are refused.

## What is different from AWS S3

- **No bucket management through S3.** `CreateBucket`, `DeleteBucket`, ACL
  calls and SigV4A requests return `NotImplemented`. Create and delete
  buckets with the `gregale` CLI or the API. An upload that sends
  `x-amz-acl: private` or `bucket-owner-full-control`, as many libraries do
  by default, is accepted: objects are always private to the bucket's
  credentials. So is `x-amz-storage-class: STANDARD`; other storage classes
  return `NotImplemented`.
- **64 MiB per request.** A single PUT or upload part can be at most 64 MiB.
  Larger objects need a multipart upload; SDK helpers such as boto3's
  `upload_file` and `@aws-sdk/lib-storage` switch to one on their own.
- **No browser form uploads.** Presigned POST is not supported. Use a
  presigned PUT URL instead.
- **No `/./` or `/../` in keys.** Keys with those segments are refused.
- **Signed checksums are enforced.** Newer SDKs can sign a CRC32 checksum
  into presigned URLs. If you presign before you have the file, that is the
  checksum of an empty body, and the real upload is refused. The SDK pages
  show the setting that turns this off.

## Throughput

Each account can send 100 requests per second through `s3.gregale.dev`,
with bursts of 200. Only a few uploads or upload parts run at once per
account; others wait up to 15 seconds for a turn, then get `503 SlowDown`.
SDKs retry `SlowDown` with backoff, but transfer managers start several
parts at once (the AWS CLI and boto3 send 10), so set them to 4:

- AWS CLI: `aws configure set default.s3.max_concurrent_requests 4`
- boto3: `TransferConfig(max_concurrency=4)`
- `@aws-sdk/lib-storage`: `queueSize: 4`, its default

Monthly request and egress allowances depend on your plan; see the limits on
[Object storage](object-storage.md#limits).

## Related

- [Fix common object storage errors](object-storage-troubleshooting.md)
- [Share and upload single objects with signed URLs](object-storage-signed-urls.md)
- [Copy objects between buckets](object-storage-copy-objects.md)
