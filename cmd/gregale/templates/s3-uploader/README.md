# s3-uploader

A Node.js starter on port 8080. The default mode writes small request bodies
to any S3-compatible store. The optional browser mode demonstrates resumable
multipart uploads to a managed Gregale bucket.

## Managed service

Plug in any S3-compatible provider:

- **AWS S3** — leave `S3_ENDPOINT` unset.
- **Cloudflare R2** — set `S3_ENDPOINT=https://<account>.r2.cloudflarestorage.com`.
- **Backblaze B2** — set `S3_ENDPOINT=https://s3.<region>.backblazeb2.com`.

## First deploy with secrets

Create the file outside this directory so it is not uploaded with the
source, restrict it to your user, and deploy. Gregale creates the app,
seals the secrets, and only then starts the runtime:

```sh
cat > ../s3-uploader.secrets <<'EOF'
S3_BUCKET=my-bucket
S3_REGION=us-east-1
S3_ACCESS_KEY_ID=...
S3_SECRET_ACCESS_KEY=...
# Optional for R2 / B2:
# S3_ENDPOINT=https://<account>.r2.cloudflarestorage.com
EOF
chmod 600 ../s3-uploader.secrets
gregale deploy --name <slug> --secrets-file ../s3-uploader.secrets
```

## Reserve then configure separately

If you prefer to set secrets through the app API, reserve the app first:

```sh
gregale deploy --create-only --template s3-uploader --name <slug>
gregale env set --app <slug> S3_BUCKET=my-bucket S3_REGION=us-east-1 S3_ACCESS_KEY_ID=... S3_SECRET_ACCESS_KEY=...
cd <this-directory> && gregale deploy
```

## Rotate or update secrets

```sh
gregale env set --app <slug> S3_BUCKET=my-bucket S3_REGION=us-east-1 S3_ACCESS_KEY_ID=... S3_SECRET_ACCESS_KEY=...
# For R2 / B2, also:
gregale env set --app <slug> S3_ENDPOINT=https://<account>.r2.cloudflarestorage.com
```

If any of `S3_BUCKET`, `S3_REGION`, `S3_ACCESS_KEY_ID`,
`S3_SECRET_ACCESS_KEY` are missing, the handler exits at startup with
the exact `gregale env set` command — see the `Missing required env
vars` console output.

## Deploy

From this directory:

```sh
gregale deploy
```

## Try it

```sh
gregale open <slug>                  # browser, opens the app
curl -X POST -H 'content-type: text/plain' --data-binary 'hello world' https://<slug>.gregale.app/upload/hello.txt
curl -X POST -H 'content-type: image/png' --data-binary @photo.png https://<slug>.gregale.app/upload/photo.png
```

The response is `{"ok":true,"key":"hello.txt","bucket":"my-bucket"}`. The body is stored
byte-for-byte with the request's `Content-Type`.
Check the bucket in the AWS / R2 / B2 console to confirm the object
landed.

## Browser multipart uploads

Use a dedicated managed Gregale bucket where bucket CORS is enabled. Keep the
four S3 template variables above and add these server-side settings:

| Variable | Value |
| --- | --- |
| `GREGALE_BROWSER_APP` | Slug of the app that owns the bucket |
| `GREGALE_BROWSER_BUCKET_ID` | Bucket UUID |
| `GREGALE_BROWSER_API_KEY` | Gregale API key with storage write access to this bucket |
| `GREGALE_BROWSER_UPLOAD_TOKEN` | Random access token for this demo, at least 32 characters |
| `GREGALE_BROWSER_API_URL` | Optional HTTPS management API origin, defaults to `https://api.gregale.dev` |

Set a CORS rule for the exact HTTPS origin serving the starter. The part URLs
authorize their matching PUT only. The browser needs permission to read the
part's ETag:

```json
{"rules":[{"allowed_origins":["https://uploader.example.com"],"allowed_methods":["PUT"],"allowed_headers":["content-type","x-amz-checksum-crc32","content-md5"],"expose_headers":["ETag"],"max_age_seconds":300}]}
```

Open `/browser-upload/`, enter the demo's upload token, and choose a nonempty
file. The browser fingerprints the file in bounded chunks, uploads the missing
parts, and shows confirmed byte progress. To resume after an interruption,
reload the page, enter the token again, and select the same file. The browser
stores a session UUID locally and reads the committed part list from Gregale.
Signed part URLs and API credentials stay out of browser storage. The raw
`/upload/:filename` route is disabled in browser mode. For a multi-user app,
replace the shared demo token with your app's user authentication and assign
object keys per user.

## Re-deploy after edits

Edit `handler.js`, then `gregale deploy` from this directory.
