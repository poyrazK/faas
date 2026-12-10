# Limit an app to one key prefix of a bucket

A binding can reach the whole bucket or only the keys under one prefix.
Limit it when a service needs one folder: a tenant's files, one pipeline
stage, or the thumbnails a worker writes. If its key leaks, only that
folder is exposed.

## Bind with a key prefix

```sh
gregale add bucket segments --app store --permission write --key-prefix v1/L0/ --prefix GREGALE_S3_L0
```

Or in `gregale.yaml`:

```yaml
buckets:
  - bucket: segments
    permission: write
    key_prefix: v1/L0/
    prefix: GREGALE_S3_L0
```

`--prefix` (`prefix:`) names the environment variables; `--key-prefix`
(`key_prefix:`) is the part of the bucket the key can reach.

## How the prefix matches

- It is literal and ends with `/`. `v1/L0/` matches `v1/L0/a.gz` but not
  `v1/L0x/a.gz`.
- A prefix without the trailing slash, such as `tenant1`, is refused, so it
  can never reach `tenant10/`.
- Patterns such as `v1/*/L0/` are refused.

## What the limited key can do

- Read, write and delete objects, and run multipart uploads, only on keys
  under the prefix. Anything else answers `403 AccessDenied`.
- List only with a `prefix` under it. A listing of the whole bucket is
  refused.
- Copy only from the same bucket, under the same prefix.
- `DeleteObjects` fails with `403` if any key is outside the prefix, and
  then deletes nothing.
- Bucket-wide requests are refused: notification rules, listing every
  bucket, and other bucket settings.

The limit stays through key rotation and environment clones.

## In your code

Nothing changes except the keys you use. With boto3:

```python
s3.put_object(Bucket=BUCKET, Key="v1/L0/segment-0001.gz", Body=data)   # allowed
s3.list_objects_v2(Bucket=BUCKET, Prefix="v1/L0/")                      # allowed
s3.list_objects_v2(Bucket=BUCKET)                                       # 403 AccessDenied
```

## Related

- [Give an app access to a bucket](object-storage-app-access.md)
- [Use boto3 with Gregale object storage](object-storage-boto3.md)
