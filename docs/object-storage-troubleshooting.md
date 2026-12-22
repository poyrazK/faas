# Fix common object storage errors

Most object storage failures come from a client setting that works on AWS
S3 but not on `s3.gregale.dev`, or from a limit. Find the error you see
below. S3 API errors arrive as XML with a `<Code>`; Gregale API and CLI
errors carry a `code` field.

## Could not connect to `<bucket>.s3.gregale.dev`

The client uses virtual-hosted addressing and puts the bucket name in the
hostname, which does not exist. Turn on path-style addressing:

- boto3: `Config(s3={"addressing_style": "path"})`
- AWS SDK for JavaScript v3: `forcePathStyle: true`
- AWS CLI: `aws configure set profile.gregale.s3.addressing_style path`

## `403 SignatureDoesNotMatch`

- **boto3 presigned URLs:** set `signature_version="s3v4"` in the client's
  `Config`.
- **Headers differ from the signed ones:** a presigned PUT signed with a
  `ContentType` must be sent with exactly that `Content-Type`. URLs from
  `gregale bucket sign` must be sent with exactly the headers it printed.
- **Region:** sign for `us-east-1`.
- **Your Gregale token in the request:** send signed URLs with a plain HTTP
  client, never one that adds `Authorization`.

## A presigned upload URL is refused, but direct SDK uploads work

Recent AWS SDKs sign a CRC32 checksum into presigned PUT and upload-part
URLs. Signed before the file existed, it is the checksum of an empty body,
and Gregale refuses the real upload because it checks signed checksums. Set
`requestChecksumCalculation: "WHEN_REQUIRED"` (JavaScript) or
`request_checksum_calculation="when_required"` (boto3) on the client that
signs. See [AWS SDK for JavaScript](object-storage-aws-sdk-js.md#settings-that-matter).

## `NotImplemented`

- **Creating or deleting a bucket through S3** (`CreateBucket`,
  `aws s3 mb`): use `gregale add bucket` and `gregale bucket delete`.
- **ACLs and SigV4A:** not supported. `x-amz-acl: private` and
  `bucket-owner-full-control` on uploads are accepted.
- **Storage classes** other than `STANDARD`, such as `STANDARD_IA` or
  `GLACIER`: every object is stored the same way. Leave the class out.
- **A checksum on a multipart upload** where the bucket's storage does not
  support it: set the client to send checksums only when required, for
  example `AWS_REQUEST_CHECKSUM_CALCULATION=when_required`.
- **`response-content-type` and other `response-*` overrides** on a signed
  URL: only `response-content-disposition` is supported.

## `503 SlowDown`

The endpoint runs a few uploads and upload parts per account at once, and
serves 100 requests per second per account (bursts of 200). Requests that
wait longer than 15 seconds for a turn get `SlowDown`. SDKs retry it, but
lower the parallelism so fewer requests wait: four parts at a time
(`max_concurrent_requests 4` in the AWS CLI, `TransferConfig(max_concurrency=4)`
in boto3, `queueSize: 4` in `@aws-sdk/lib-storage`).

## Browser upload blocked by CORS

A page on your own domain uploading to `s3.gregale.dev` is a cross-origin
request, and its preflight is refused unless the bucket allows your origin.
Bucket CORS rules are not generally available yet. Send uploads from your
pages to your app instead. Mobile apps, desktop apps and servers are not
affected.

## `409 object_storage_conflict` when signing an upload URL

An upload URL reserves its key from the moment it is issued until it is used
or expires, up to 15 minutes. Signing the same key again meanwhile is
refused. Use the URL you already have, wait for it to expire, or sign a
different key. Do not retry signing calls automatically. An unfinished
multipart upload to the key holds it the same way; abort it
(`gregale bucket multipart list my-api BUCKET_ID` lists them).

## `409 OperationAborted` on a signed upload URL

A Gregale upload URL writes once. Repeating the same upload returns the
first result, but sending different content to a used URL is refused.
Request a new URL to write the key again.

## `402` with `account_bytes`

The account stores more than its plan's storage ceiling. New writes are
refused, and while the account is over the ceiling, downloads are refused
too. Listing, `HEAD` and deletes keep working: delete objects to get back
under it, or move to a larger plan. A spend cap lowers the ceiling to what
it pays for. See [Object storage limits](object-storage.md#limits).

## Every request refused until the month ends

The account reached its monthly request or egress allowance (egress is ten
times the plan's included storage). Deletes keep working. The allowance
resets at the start of the month; a larger plan raises it.

## `NoSuchKey` on a copy, but the object exists

The copy names the source bucket by name. Cross-bucket copies name the
source by its bucket ID: `x-amz-copy-source: <source-bucket-id>/<key>`. See
[Copy objects between buckets](object-storage-copy-objects.md).

## `403 AccessDenied` from a binding limited to a key prefix

A binding created with `--key-prefix` can only reach keys under that prefix.
Listings must pass a `prefix` under it, and `DeleteObjects` fails if any key
is outside it. See
[Limit an app to one key prefix of a bucket](object-storage-key-prefix.md).

## `409 object_multipart_resume_mismatch`

A multipart upload was started with a `resume_fingerprint`, and the retry
sent a different one or none. Resume with the original file, or abort the
unfinished upload and start again. See
[Upload large objects with the multipart API](object-storage-multipart-uploads.md#resume-after-an-interruption).

## `412 Precondition Failed`

An `If-None-Match: *` upload found an existing object, or an `If-Match`
upload found the object changed. Read the current object before you decide
to overwrite it.

## `429` on a public bucket

A public bucket serves at most 100 reads per second (bursts of 200), and one
client address at most 10 per second per bucket. See
[Serve static files from a public bucket](object-storage-public-buckets.md#limits).

## Deleting a bucket is refused

Only empty buckets can be deleted. Empty it first:

```sh
gregale bucket purge my-api uploads --yes
gregale bucket delete my-api BUCKET_ID
```

An app that still has buckets cannot be deleted either.

## Related

- [Use the S3 API with Gregale object storage](object-storage-s3-api.md)
- [Object storage](object-storage.md)
- [Errors](errors.md)
