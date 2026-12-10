# Use boto3 with Gregale object storage

boto3 works with Gregale buckets once the client points at
`https://s3.gregale.dev` with path-style addressing and SigV4 signing. This
page shows a client for code running on Gregale and for code running
elsewhere, then uploads, downloads, presigned URLs and large files. Checked
with boto3 1.44.

## Create the client on Gregale

Bind the bucket to your app:

```sh
gregale add bucket uploads --app my-api
```

The app gets six sealed environment variables named after the bucket:
`GREGALE_S3_UPLOADS_ENDPOINT`, `_REGION`, `_BUCKET`, `_ACCESS_KEY_ID`,
`_SECRET_ACCESS_KEY` and `_ADDRESSING_STYLE`. Pass them to boto3:

```python
import os
import boto3
from botocore.config import Config

P = "GREGALE_S3_UPLOADS"

s3 = boto3.client(
    "s3",
    endpoint_url=os.environ[P + "_ENDPOINT"],
    region_name=os.environ[P + "_REGION"],
    aws_access_key_id=os.environ[P + "_ACCESS_KEY_ID"],
    aws_secret_access_key=os.environ[P + "_SECRET_ACCESS_KEY"],
    config=Config(
        signature_version="s3v4",
        s3={"addressing_style": "path"},
        request_checksum_calculation="when_required",
        response_checksum_validation="when_required",
    ),
)
BUCKET = os.environ[P + "_BUCKET"]
```

`_BUCKET` holds the bucket's name (`uploads`). Rotating the binding's key
keeps the variable names, so this code does not change; see
[Give an app access to a bucket](object-storage-app-access.md).

## Create the client elsewhere

On a laptop or in CI, create a standalone credential for the bucket (see
[Get credentials](object-storage-s3-api.md#get-credentials)) and put it in the
standard AWS variables:

```sh
export AWS_ACCESS_KEY_ID=GRGA...
export AWS_SECRET_ACCESS_KEY=...
```

```python
import boto3
from botocore.config import Config

s3 = boto3.client(
    "s3",
    endpoint_url="https://s3.gregale.dev",
    region_name="us-east-1",
    config=Config(signature_version="s3v4", s3={"addressing_style": "path"}),
)
BUCKET = "uploads"
```

## Settings that matter

- `addressing_style: "path"`. Without it boto3 sends requests to
  `uploads.s3.gregale.dev`, which does not exist.
- `signature_version="s3v4"`. Set it explicitly, or presigned URLs can fail
  with `403 SignatureDoesNotMatch`.
- `request_checksum_calculation="when_required"`. boto3 1.36 and later add a
  checksum to uploads by default. Where a bucket's storage does not support
  a checksum on multipart uploads, the endpoint answers `NotImplemented`;
  this setting sends one only when the operation requires it.

## Upload and download

```python
s3.put_object(Bucket=BUCKET, Key="reports/2026-12.csv", Body=b"id,total\n1,42\n")

obj = s3.get_object(Bucket=BUCKET, Key="reports/2026-12.csv")
data = obj["Body"].read()

for item in s3.list_objects_v2(Bucket=BUCKET, Prefix="reports/").get("Contents", []):
    print(item["Key"], item["Size"])

s3.delete_object(Bucket=BUCKET, Key="reports/2026-12.csv")
```

To write only when the key is free, pass `IfNoneMatch="*"` to `put_object`.

## Large files

`upload_file` and `download_file` split large objects into parts on their
own. Set the transfer manager to four parts at a time: the endpoint runs a
few uploads per account at once and answers `503 SlowDown` when more wait
too long.

```python
from boto3.s3.transfer import TransferConfig

s3.upload_file(
    "backup.tar.gz", BUCKET, "backups/2026-12-09.tar.gz",
    Config=TransferConfig(max_concurrency=4),
)
```

An 80 MiB file uploads as ten 8 MiB parts with boto3's default part size.
Each request or part can be at most 64 MiB, and an object can have at most
10,000 parts, so raise `multipart_chunksize` for very large files.

## Presigned URLs

Presigned URLs let a browser or another service upload or download one
object without credentials:

```python
url = s3.generate_presigned_url(
    "put_object",
    Params={"Bucket": BUCKET, "Key": "avatars/42.png", "ContentType": "image/png"},
    ExpiresIn=300,
)
```

The client must send the same `Content-Type` it was signed with:

```sh
curl -X PUT -H "Content-Type: image/png" --data-binary @avatar.png "$URL"
```

boto3's `generate_presigned_url` does not sign a checksum into the URL, so
the upload works whether or not the file existed when you signed. For a
download, sign `get_object` with the bucket and key. Presigned POST
(`generate_presigned_post`) is not supported.

Mobile apps, desktop apps and other services can use these URLs directly. A
web page on your own domain is a cross-origin caller of `s3.gregale.dev`,
and bucket CORS rules are not generally available yet, so send uploads from
your site's pages to your app and write them from there.

Gregale can also issue the URL for you, with write-once semantics and a
storage reservation; see
[Share and upload single objects with signed URLs](object-storage-signed-urls.md).

## Related

- [Use the S3 API with Gregale object storage](object-storage-s3-api.md)
- [Run code when a file is uploaded to a bucket](object-storage-upload-triggers.md)
- [Fix common object storage errors](object-storage-troubleshooting.md)
