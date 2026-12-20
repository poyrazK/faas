# Copy objects between buckets

S3's `CopyObject` copies an object without downloading and re-uploading it.
Within one bucket it works with any credential that can read and write
there. To copy from another of your buckets, the credential needs a
copy-source grant on that bucket first.

## Copy within a bucket

```python
s3.copy_object(
    Bucket="uploads",
    Key="archive/2026/cat.png",
    CopySource="uploads/incoming/cat.png",
)
```

```sh
aws --endpoint-url https://s3.gregale.dev s3 cp s3://uploads/incoming/cat.png s3://uploads/archive/2026/cat.png
```

## Copy from another bucket

### 1. Find the IDs

```sh
gregale bucket list my-api       # destination bucket ID
gregale bucket list other-app    # source bucket ID
```

Copies run with a [standalone S3 credential](object-storage-s3-api.md#get-credentials)
on the destination bucket. List its credentials to get the credential ID:

```sh
curl https://api.gregale.dev/v1/apps/my-api/buckets/DEST_BUCKET_ID/s3-credentials \
  -H "Authorization: Bearer $GREGALE_TOKEN"
```

### 2. Grant the source

```sh
gregale bucket copy-source grant my-api DEST_BUCKET_ID CREDENTIAL_ID SOURCE_BUCKET_ID
```

Add a prefix as the last argument to allow copies from one folder of the
source only:

```sh
gregale bucket copy-source grant my-api DEST_BUCKET_ID CREDENTIAL_ID SOURCE_BUCKET_ID exports/
```

The grant only allows copying from the source. The credential cannot read,
list or write the source bucket directly.

### 3. Copy, naming the source by its ID

```python
s3.copy_object(
    Bucket="uploads",
    Key="imported/report.pdf",
    CopySource=f"{SOURCE_BUCKET_ID}/exports/report.pdf",
)
```

The source is `<source-bucket-id>/<key>` in the `x-amz-copy-source` header.
A source named by its bucket name answers `NoSuchKey`, even when the object
exists.

### Manage grants

```sh
gregale bucket copy-source list my-api DEST_BUCKET_ID CREDENTIAL_ID
gregale bucket copy-source revoke my-api DEST_BUCKET_ID CREDENTIAL_ID SOURCE_BUCKET_ID
```

Revoking stops new copies from that source. A credential can hold grants on
up to 32 source buckets.

## Copy a prefix across storage placements

Use `gregale bucket copy` to migrate a prefix between two distinct Gregale
buckets on the same management API. The CLI reads from the source placement
and uploads to the destination placement. Use an API token with read access
to the source and read and write access to the destination.

```sh
gregale bucket copy plan source-app SOURCE_BUCKET_ID \
  --prefix exports/ --target-app target-app --target-bucket TARGET_BUCKET_ID \
  --out copy.json --json
```

The plan lists up to 10,000 current objects. It reads their bytes to compute
SHA-256 and records source ETags, stored headers, custom metadata, and tags.
Review the object count, total bytes, and destination conflicts. Planning
performs reads only and can incur source transfer charges.

```sh
gregale bucket copy apply copy.json --confirm --plan-sha256 REVIEWED_SHA256 \
  --state ./copy-state --scratch /tmp --json
```

Apply uses create-only writes. It skips keys occupied at review and reports
source changes or competing destination writes as conflicts. A successful
copy is read back to verify its bytes, headers, custom metadata, and tags.
Placements must expose those metadata fields through the API. Large objects
require conditional multipart support on the destination. Allow space for
one staged object in `--scratch`. Multipart uploads read directly from that
staged object. Use `--max-staging-bytes` to set the per-object scratch budget.

To resume on another worker, keep the reviewed plan and the entire private
`--state` directory, then repeat apply with `--resume`. The state includes
multipart checkpoints, so completed parts can be reused. When running apply
in a Job, arrange for its entrypoint to open the same durable state directory
on each attempt. Resume after the original worker has stopped. The command
returns a nonzero exit code if any object conflicts, remains pending, or
fails verification.

## Notes

- A token limited to some projects can grant copy access only when the apps
  owning both buckets are in its projects.
- A copy is a write to the destination bucket and counts toward its
  storage.
- Bucket triggers fire on copies too, as `ObjectCreated:Copy`.

## Related

- [Use the S3 API with Gregale object storage](object-storage-s3-api.md)
- [Limit an app to one key prefix of a bucket](object-storage-key-prefix.md)
