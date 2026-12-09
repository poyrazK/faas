# Use the AWS SDK for JavaScript with Gregale object storage

The AWS SDK for JavaScript v3 (`@aws-sdk/client-s3`) works with Gregale
buckets in Node.js, Bun and Deno. Point the client at
`https://s3.gregale.dev`, force path-style addressing, and turn off the
default checksums if you hand presigned upload URLs to browsers.

## Install

```sh
npm install @aws-sdk/client-s3 @aws-sdk/s3-request-presigner @aws-sdk/lib-storage
```

The presigner and `lib-storage` are only needed for presigned URLs and large
uploads.

## Create the client on Gregale

Bind the bucket to your app:

```sh
gregale add bucket uploads --app my-api
```

The app receives `GREGALE_S3_UPLOADS_ENDPOINT`, `_REGION`, `_BUCKET`,
`_ACCESS_KEY_ID`, `_SECRET_ACCESS_KEY` and `_ADDRESSING_STYLE`:

```js
import { S3Client } from "@aws-sdk/client-s3";

const env = (name) => process.env[`GREGALE_S3_UPLOADS_${name}`];

export const s3 = new S3Client({
  endpoint: env("ENDPOINT"),
  region: env("REGION"),
  credentials: {
    accessKeyId: env("ACCESS_KEY_ID"),
    secretAccessKey: env("SECRET_ACCESS_KEY"),
  },
  forcePathStyle: true,
  requestChecksumCalculation: "WHEN_REQUIRED",
  responseChecksumValidation: "WHEN_REQUIRED",
});
export const BUCKET = env("BUCKET");
```

## Create the client elsewhere

Outside Gregale, create a standalone credential for the bucket (see
[Get credentials](object-storage-s3-api.md#get-credentials)), export it as
`AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`, and leave `credentials` out:

```js
const s3 = new S3Client({
  endpoint: "https://s3.gregale.dev",
  region: "us-east-1",
  forcePathStyle: true,
  requestChecksumCalculation: "WHEN_REQUIRED",
  responseChecksumValidation: "WHEN_REQUIRED",
});
```

## Settings that matter

- `forcePathStyle: true`. Without it the SDK sends requests to
  `uploads.s3.gregale.dev`, which does not exist, and fails with a DNS error.
- `requestChecksumCalculation: "WHEN_REQUIRED"`. Recent v3 releases sign a
  CRC32 checksum into every presigned PUT and upload-part URL. When you
  presign before you have the file, that is the checksum of an empty body,
  and Gregale refuses the browser's upload of the real file because it
  checks signed checksums. Direct uploads from the SDK work either way.

## Upload and download

```js
import {
  PutObjectCommand, GetObjectCommand, ListObjectsV2Command, DeleteObjectCommand,
} from "@aws-sdk/client-s3";

await s3.send(new PutObjectCommand({
  Bucket: BUCKET, Key: "reports/2026-12.csv", Body: "id,total\n1,42\n", ContentType: "text/csv",
}));

const obj = await s3.send(new GetObjectCommand({ Bucket: BUCKET, Key: "reports/2026-12.csv" }));
const text = await obj.Body.transformToString();

const list = await s3.send(new ListObjectsV2Command({ Bucket: BUCKET, Prefix: "reports/" }));
for (const item of list.Contents ?? []) console.log(item.Key, item.Size);

await s3.send(new DeleteObjectCommand({ Bucket: BUCKET, Key: "reports/2026-12.csv" }));
```

## Large files

A single request can be at most 64 MiB. `Upload` from `@aws-sdk/lib-storage`
splits a file or stream into parts:

```js
import { createReadStream } from "node:fs";
import { Upload } from "@aws-sdk/lib-storage";

await new Upload({
  client: s3,
  params: { Bucket: BUCKET, Key: "backups/2026-12-09.tar.gz", Body: createReadStream("backup.tar.gz") },
  queueSize: 4,
}).done();
```

Keep `queueSize` at 4, its default. The endpoint runs a few uploads per
account at once and answers `503 SlowDown` when more wait too long.

## Presigned URLs

Your backend signs, and a client uploads straight to the bucket without
credentials:

```js
import { getSignedUrl } from "@aws-sdk/s3-request-presigner";

const url = await getSignedUrl(
  s3,
  new PutObjectCommand({ Bucket: BUCKET, Key: "avatars/42.png", ContentType: "image/png" }),
  { expiresIn: 300 },
);
```

```js
// In the client: a mobile app, a desktop app or another service
await fetch(url, { method: "PUT", headers: { "Content-Type": "image/png" }, body: file });
```

Sign with the client that has `requestChecksumCalculation: "WHEN_REQUIRED"`,
or the upload is refused (see above). Presigned POST (`createPresignedPost`)
is not supported; use a PUT URL.

A web page on your own domain is a cross-origin caller of `s3.gregale.dev`,
so the browser checks CORS first. Bucket CORS rules are not generally
available yet, so for uploads from your own site's pages, send the file to
your app and write it from there.

To skip the S3 SDK in your backend, ask Gregale for the URL instead; see
[Share and upload single objects with signed URLs](object-storage-signed-urls.md).
To process each file once it lands, see
[Run code when a file is uploaded to a bucket](object-storage-upload-triggers.md).

## Related

- [Use the S3 API with Gregale object storage](object-storage-s3-api.md)
- [Use boto3 with Gregale object storage](object-storage-boto3.md)
- [Fix common object storage errors](object-storage-troubleshooting.md)
