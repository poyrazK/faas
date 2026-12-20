# Use the AWS CLI with Gregale object storage

The AWS CLI's `aws s3` and `aws s3api` commands work with Gregale buckets.
Create a profile with the endpoint's region, path-style addressing and a
lower part concurrency, then pass `--endpoint-url` on each command.

## Get a credential

Create a standalone S3 credential for the bucket; the secret is shown once
(see [Get credentials](object-storage-s3-api.md#get-credentials)):

```sh
gregale bucket list my-api
curl -X POST https://api.gregale.dev/v1/apps/my-api/buckets/BUCKET_ID/s3-credentials \
  -H "Authorization: Bearer $GREGALE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"label": "laptop", "permission": "read_write"}'
```

Use `"permission": "read"` for a machine that only downloads.

## Set up a profile

`aws configure` prompts for the key pair, so the secret stays out of your
shell history. Enter `us-east-1` as the region:

```sh
aws configure --profile gregale
aws configure set profile.gregale.s3.addressing_style path
aws configure set profile.gregale.s3.max_concurrent_requests 4
```

AWS CLI v2.23 and later add a checksum to every upload. If a multipart
upload answers `NotImplemented`, add this line too:

```sh
aws configure set profile.gregale.request_checksum_calculation when_required
```

To skip `--endpoint-url` on every command, set it for the profile's S3
calls:

```sh
aws configure set profile.gregale.endpoint_url https://s3.gregale.dev
```

The examples below keep `--endpoint-url` so they work either way.

## Copy, list and sync

```sh
export AWS_PROFILE=gregale
E=https://s3.gregale.dev

aws --endpoint-url $E s3 ls s3://assets/
aws --endpoint-url $E s3 cp ./report.pdf s3://assets/reports/2026-12.pdf
aws --endpoint-url $E s3 cp s3://assets/reports/2026-12.pdf ./report.pdf
aws --endpoint-url $E s3 sync ./public s3://assets/site/
aws --endpoint-url $E s3 rm s3://assets/reports/2026-12.pdf
```

Large files upload in parts on their own. `max_concurrent_requests 4` keeps
the CLI from starting more parts than the endpoint runs at once; with the
default of 10, some parts wait and can get `503 SlowDown`, which the CLI
retries.

`aws s3 sync` compares sizes and modification times. To check content by
SHA-256 before anything is written, and to resume an interrupted sync from
a saved plan, use `gregale bucket sync`; see
[Sync a local directory to a bucket](object-storage-sync.md).

## Commands that do not work

- `aws s3 mb` and `aws s3 rb` (create and delete bucket) return
  `NotImplemented`. Use `gregale add bucket` and `gregale bucket delete`.
- ACL commands (`put-object-acl`, `--acl public-read`) return
  `NotImplemented`, except that `--acl private` and
  `bucket-owner-full-control` are accepted on uploads. To serve files
  publicly, create a public bucket; see
  [Serve static files from a public bucket](object-storage-public-buckets.md).
- `aws s3 presign` works for downloads. For uploads, sign a PUT URL with an
  SDK or `gregale bucket sign`; see
  [Share and upload single objects with signed URLs](object-storage-signed-urls.md).

## Related

- [Use the S3 API with Gregale object storage](object-storage-s3-api.md)
- [Upload and download large files with the Gregale CLI](object-storage-cli-transfers.md)
- [Fix common object storage errors](object-storage-troubleshooting.md)
