# Give an app access to a bucket

A binding connects a bucket to an app. The app gets a bucket-scoped S3 key
in sealed environment variables, which Gregale can rotate without a code
change. This is how code running on Gregale should reach object storage.

## Bind from the CLI

```sh
gregale add bucket uploads --app my-api --env production
```

`add bucket` creates the bucket if it does not exist, waits until it is
ready, and binds it to the app with `read_write` access. Running it again
reuses the bucket and the binding. Options:

- `--permission read` or `--permission write` to narrow access.
- `--prefix NAME` to choose the variable prefix.
- `--key-prefix PATH/` to limit the app to keys under one folder; see
  [Limit an app to one key prefix of a bucket](object-storage-key-prefix.md).

Running instances keep their environment. The new variables apply when the
app next starts; `gregale app restart my-api` applies them now.

## Bind in gregale.yaml

Keep the binding next to your code:

```yaml
buckets:
  - bucket: uploads
    permission: read_write
    create: true
```

Each deploy creates or reuses the binding. `create: true` also creates the
bucket when none has that name; without it, the bucket must already exist.
A deploy never changes or deletes an existing bucket. Removing the entry
does not delete the bucket either.

## What the app receives

Six variables, named after the bucket unless you set `--prefix` (or
`prefix:` in `gregale.yaml`):

| Variable | Value |
|---|---|
| `GREGALE_S3_UPLOADS_ENDPOINT` | `https://s3.gregale.dev` |
| `GREGALE_S3_UPLOADS_REGION` | `us-east-1` |
| `GREGALE_S3_UPLOADS_BUCKET` | The bucket name, `uploads` |
| `GREGALE_S3_UPLOADS_ACCESS_KEY_ID` | The binding's key ID |
| `GREGALE_S3_UPLOADS_SECRET_ACCESS_KEY` | The binding's secret |
| `GREGALE_S3_UPLOADS_ADDRESSING_STYLE` | `path` |

The key is sealed: it is never printed and never returned by the API. These
variables do not count toward your plan's per-app secret limit. Pass them to
an S3 SDK:

- [boto3 (Python)](object-storage-boto3.md#create-the-client-on-gregale)
- [AWS SDK for JavaScript](object-storage-aws-sdk-js.md#create-the-client-on-gregale)

Your app must be allowed to reach `s3.gregale.dev` under its egress rules.

## Several buckets

An app can bind several buckets. Each gets its own variables, named after
the bucket:

```yaml
buckets:
  - bucket: uploads
    permission: read_write
  - bucket: exports
    permission: read
```

The app then reads `GREGALE_S3_UPLOADS_*` and `GREGALE_S3_EXPORTS_*`.

## Rotate or revoke a binding's key

```sh
gregale app binding object-storage list my-api uploads
gregale app binding object-storage rotate my-api uploads BINDING_ID --wait
gregale app binding object-storage revoke my-api uploads BINDING_ID
```

Rotation keeps the variable names. Running instances move to the new key
before the old one is retired; `--wait` returns once the old key is gone.
Revoking stops the key at once. Rotate after a suspected leak, or on a
schedule.

## Bindings, standalone credentials and API keys

| You want | Use |
|---|---|
| Code on Gregale reading or writing the bucket | A binding (this page) |
| A laptop, CI job or another cloud using S3 tools | A [standalone S3 credential](object-storage-s3-api.md#get-credentials) |
| The `gregale` CLI or Gregale API | Your login or an API key |
| A client without credentials moving one file | A [signed URL](object-storage-signed-urls.md) |

## Related

- [Run code when a file is uploaded to a bucket](object-storage-upload-triggers.md)
- [Object storage](object-storage.md)
