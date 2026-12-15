# Serve static files from a public bucket

A public bucket puts its files on your app's hostname, under a path you
choose. Anyone can fetch them with no signed URL, and serving them never
wakes your app. Use it for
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

- Anonymous traffic can spend up to 75% of the requests and egress your plan
  includes each month.
- Per bucket: 100 reads a second, with bursts to 200. Per visitor IP
  address: 10 a second on each bucket, with bursts to 50. Requests over
  either limit get `429`.
- Requests for missing keys get `404` and are not counted.
- Responses the CDN serves from its cache don't use your egress.

## Security

Files in a public bucket go out with their stored content type on your app's
hostname, so an HTML file there behaves as one of your app's pages. A static
site depends on that, and it is the reason only you and your app should
write to the bucket:

- Store what your users upload in a **private** bucket and share it with
  [signed URLs](object-storage-signed-urls.md), which deliver HTML and SVG as
  downloads.
- [Upload routes](object-storage-upload-routes.md) that target a public
  bucket reject HTML, SVG, XML and JavaScript.
- SVG and XML are sent with `Content-Security-Policy: sandbox`, so opening
  one in a browser cannot run script on your hostname.

Public-mount reads never reach your app's edge rules or access control. IP,
JWT, geo and rate-limit rules, and Basic or bearer auth on the app, do not
see them, so keep anything that needs those behind your app.

## Several mounts

An app can have several public buckets. When mount paths overlap, the
longest match wins: `/assets/images/logo.png` comes from the bucket mounted
at `/assets/images`, whatever the order they were created in.

## Related

- [Sync a local directory to a bucket](object-storage-sync.md)
- [Object storage](object-storage.md)
