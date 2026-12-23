# Run code when a file is uploaded to a bucket

A bucket trigger calls your app each time an object lands in the bucket:
resize an image, scan a PDF, import a CSV. The upload can come from
anywhere (a signed URL, an upload route, an S3 SDK, the CLI), and the
client never has to tell your app it finished. Your app sleeps until a file
arrives. Triggers need a paid plan.

## Declare the trigger

Add `triggers` to the bucket's entry in `gregale.yaml`:

```yaml
buckets:
  - bucket: uploads
    permission: read_write
    create: true
    triggers:
      - id: new-image        # stable name; renaming it replaces the rule
        prefix: incoming/    # optional
        suffix: .png         # optional
```

Deploy. On each deploy Gregale makes the bucket's trigger rules match this
list. A trigger always calls the app that owns the bucket.

## What your app receives

Each matching write sends one `POST /` to your app, as an asynchronous
invocation, with an S3-style event body:

```json
{"Records": [{
  "eventVersion": "2.1", "eventSource": "aws:s3", "eventName": "ObjectCreated:Put",
  "eventTime": "2026-12-09T19:18:30.343Z",
  "s3": {
    "bucket": {"name": "uploads", "arn": "…"},
    "object": {"key": "incoming%2Fcat.png", "size": 300000, "eTag": "…"}
  }
}]}
```

The request also carries an `x-gregale-event-id` header. In our test the
call arrived about two seconds after the upload finished.

## Handle it

A FastAPI handler that writes a result next to each uploaded file:

```python
import json, urllib.parse
from fastapi import FastAPI, Request

app = FastAPI()

@app.post("/")
async def on_upload(request: Request):
    event_id = request.headers.get("x-gregale-event-id")
    body = await request.json()
    for record in body.get("Records", []):
        key = urllib.parse.unquote_plus(record["s3"]["object"]["key"])
        if already_processed(event_id):
            continue
        process(key)               # fetch with your S3 client, then do the work
        mark_processed(event_id)
    return {"ok": True}
```

- **Decode the key.** It is URL-encoded, as in AWS S3 events:
  `incoming%2Fcat.png` is `incoming/cat.png`.
- **Expect repeats.** Delivery is at least once. The event ID stays the same
  across retries, so record it and skip events you have already handled.
- **Fail loudly.** A non-2xx response or a timeout is retried under the
  async invocation retry policy.
- **Read the object with the bucket binding.** The app already has the
  bucket's S3 settings; see [boto3](object-storage-boto3.md) or the
  [AWS SDK for JavaScript](object-storage-aws-sdk-js.md).

If your handler writes results into the same bucket, write them outside the
trigger's prefix (here `processed/`, not `incoming/`), or each result
triggers the handler again.

## Filters and events

- `prefix` and `suffix` narrow which keys fire the trigger. Leave both out
  to fire on every new object.
- Triggers fire on created objects only: single uploads, multipart
  completions and copies. They do not fire on deletes.
- Leaving out `triggers` keeps the current rules. `triggers: []` removes the
  ones the manifest created.

## Browser and mobile uploads without a "done" call

1. Your backend issues a [signed upload URL](object-storage-signed-urls.md)
   and returns it to the client.
2. The client uploads straight to `s3.gregale.dev`.
3. The trigger runs your processing code.

Your app is not involved while the bytes move, and nothing breaks if the
client closes before it could report back.

## Send events to another app or a queue

A trigger calls the bucket's own app. To deliver to another app, to a
queue, or on deletes, set the bucket's notification rules with
`gregale bucket notifications set`; see
[Events and notifications](object-storage.md#notification-rules-queues-and-other-apps).
Rules set that way are kept by deploys, and a trigger whose `id` or filter
clashes with one fails the deploy instead of overwriting it.

## Example repository

[gregale-dev/image-thumbnails-python](https://github.com/gregale-dev/image-thumbnails-python)
makes WebP thumbnails of every image uploaded under `incoming/`, with the
trigger in `gregale.yaml`, a handler that is safe to call twice, and image
decoding that fits in 512 MB. In our test a 36-megapixel photo's thumbnails
were ready about three seconds after the upload, with the app parked.

## Related

- [Give an app access to a bucket](object-storage-app-access.md)
- [Accept uploads on your app's hostname with upload routes](object-storage-upload-routes.md)
- [Object storage](object-storage.md)
