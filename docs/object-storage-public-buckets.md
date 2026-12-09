# Serve static files from a public bucket

A public bucket serves its objects at a path on your app's hostname, to
anyone, without a signed URL and without waking your app. Use it for
images, CSS and JavaScript bundles, downloads, or a whole static site.

## Create one

```sh
gregale add bucket site --app my-api --public --serve-at /assets
```

Objects are then served at `https://<your-app-host>/assets/<key>`. The
mount path cannot change after the bucket is created, and a bucket is
private unless created public. Give a new mount a minute: right after it is
created, requests under the path can still reach your app.

Upload files with the CLI, an S3 SDK or
[`gregale bucket sync`](object-storage-sync.md):

```sh
gregale bucket list my-api
gregale bucket upload my-api BUCKET_ID css/app.3f9c2e.css ./dist/app.3f9c2e.css --content-type text/css
curl -I https://my-api.gregale.app/assets/css/app.3f9c2e.css
```

Set `--content-type` (or `ContentType` in an SDK): objects are served with
the type they were stored with.

## Caching

Responses can be cached for five minutes
(`Cache-Control: public, max-age=300, must-revalidate`), so a replaced or
deleted object can take up to five minutes to disappear everywhere.

Query strings never reach the bucket. A request with one is redirected
(`301`) to the same path without it, so `?v=2` does not bust the cache. Put
the version in the key instead: `/assets/app.3f9c2e.js`, not
`/assets/app.js?v=2`. Bundlers that add content hashes to file names, such
as Vite and webpack, already do this.

Conditional requests answer `304` when unchanged, and ranges and resumed
downloads (`If-Range`) work.

## Limits

- Anonymous reads may use at most 75% of your account's monthly request and
  egress allowances.
- Each bucket serves at most 100 reads per second, bursting to 200, and one
  client address at most 10 per second per bucket, bursting to 50. Past a
  limit, readers get `429`.
- A read of a key that does not exist answers `404` and is not counted.
- Objects served from the CDN's cache do not count toward your egress.

## Security

A public bucket serves each object as its stored type on your app's own
hostname, so an HTML file runs as a page of your app. That is what a static
site needs, and also why only you and your app should write to it:

- Keep files your users upload in a **private** bucket, and hand them out
  with [signed URLs](object-storage-signed-urls.md), which always serve HTML
  and SVG as attachments.
- [Upload routes](object-storage-upload-routes.md) that write to a public
  bucket refuse HTML, SVG, XML and JavaScript.
- SVG and XML objects are served with `Content-Security-Policy: sandbox`,
  so opening one directly cannot run script on your hostname.

Reads of a public mount are served before your app's edge rules and access
control: IP, JWT, geo and rate-limit rules, and Basic or bearer auth on the
app, do not apply to them. Put anything that needs those behind your app.

## Several mounts

An app can have several public buckets. When mount paths overlap, the
longest match wins: `/assets/images/logo.png` comes from the bucket mounted
at `/assets/images`, whatever the order they were created in.

## Related

- [Sync a local directory to a bucket](object-storage-sync.md)
- [Object storage](object-storage.md)
