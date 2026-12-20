# Cache a public API route at the edge

A cache rule lets Gregale's gateway answer a public `GET` or `HEAD` route from
a stored response, so the request never reaches your app. Your pricing page can
fetch `/api/pricing` while the app is parked. Response caching is in beta.

## Create the rule

Inside a linked project:

```sh
gregale edge cache GET /products/:id for 30s \
  --stale-while-revalidate 1m \
  --stale-if-error 5m \
  --vary-on Accept-Language
```

Pass `--app shop` when the current directory is not linked, and `--host
api.example.com` to use a hostname other than the app's canonical one. A named
segment such as `:id` matches one path segment; the command stores the gateway
glob `/products/*`.

The same rule with the lower-level edge rule command:

```sh
gregale edge rule create \
  --app shop \
  --kind cache \
  --match-host api.example.com \
  --match-path '/products/*' \
  --match-method GET \
  --cache-max-age-seconds 30 \
  --cache-stale-while-revalidate-seconds 60 \
  --cache-stale-if-error-seconds 300 \
  --cache-vary-on Accept-Language
```

## What the windows mean

- **Fresh for 30 seconds**: a successful public response is served from the
  gateway.
- **Stale-while-revalidate 60 seconds**: after that, Gregale may return the
  stale copy at once and refresh that exact key in the background. By default
  that refresh can wake a parked app; see [Serve cached responses without
  waking a parked app](cache-keep-app-parked.md).
- **Stale-if-error 300 seconds**: if the app fails, the stale copy can still be
  served for up to 300 seconds after freshness ends.

## What makes two requests share an entry

Cache keys distinguish the app, deployment cohort, rule, method, hostname, path
escaping, the original query string and the `vary_on` header values. Query
order counts: `?id=1&id=2` and `?id=2&id=1` are separate entries, as are
encoded slashes and an explicit empty `?`. You can vary on `Accept-Language`
and `Accept-Encoding`.

## What is never cached

- Requests with an `Authorization` header or any application cookie skip the
  cache, even when the header is empty or repeated.
- Responses with `Set-Cookie`, `Cache-Control: no-store` or
  `Cache-Control: private` are not stored.
- Only the documented safe status codes and bodies up to 1 MiB are stored.

A miss, or a cache that cannot be reached, always goes to your app.

Cloudflare also sits in front of every app, separately from these rules. It
keeps a response out of its cache unless the response sets `Cache-Control`,
`CDN-Cache-Control` or `Cloudflare-CDN-Cache-Control`. To let Cloudflare cache
a public asset, send a header such as `Cache-Control: public, max-age=3600`.

## Test the rule

In your app's **Edge rules** tab, choose **Test this URL** beside an enabled
cache rule and enter an HTTPS URL on the app's Gregale hostname or one of its
verified custom domains. Gregale sends one anonymous request through its
gateway; a miss can reach or wake the app. The result shows the status and the
rule's cache decision, and a hit or stale response shows its age. Run the same
URL again after a miss to see whether the response was stored.

## What it costs

Cached responses count toward monthly egress
([plans](plans.md#what-each-limit-means)). Fresh hits skip your app entirely.
A stale hit can start a background refresh, which uses compute unless the rule
refreshes only while the app is running.

## Related

- [Inspect the cache without waking your app](cache-inspect-without-waking.md)
- [Purge cached responses](cache-purge.md)
- [Create a rule](cache.md#create-a-rule)
