# Redirect URLs or a whole domain at the edge

A `redirect` edge rule answers matching requests with a redirect at the edge.
Your app is not called and does not wake. Redirect rules are on every plan.

## Redirect one path

```sh
gregale edge rule create --app my-api --kind redirect \
  --match-host @app --match-path /docs --redirect-status 308 --redirect-to https://docs.example.com/
```

`--match-host @app` covers every host the app serves, including its
`<slug>.gregale.app` address and custom domains you add later. Without
`--match-path` the rule matches only the root path `/`.

## Choose the status code

| Status | Use it for |
|---|---|
| 301 | A permanent move, for `GET` links and bookmarks |
| 302 | A temporary move |
| 307 | A temporary move that keeps the method and body |
| 308 | A permanent move that keeps the method and body |

Use 307 or 308 when clients send `POST`, `PUT` or `PATCH` to the old URL.

## Move a whole domain and keep the path

With `--template`, `${name}` in the target expands to a value from the
request, so one rule moves every path:

```sh
gregale edge rule create --app my-api --kind redirect \
  --match-host old.example.com --match-path '/**' \
  --redirect-status 308 --redirect-to 'https://new.example.com${path}' --template
```

The values you can use are `host`, `path`, `method`, `query`, `client_ip`,
`country`, `asn`, `request_id`, `header:<name>`, `query:<name>` and
`cookie:<name>`. `$$` is a literal `$`. A templated target must start with
`/` or `http(s)://`, and only `${host}` may come before the path.

Quote the target in single quotes so your shell does not expand `${path}`
itself.

## Add headers to the redirect

`--redirect-header` adds a header to the redirect response, such as a
`Cache-Control` header that lets browsers keep a permanent redirect:

```sh
gregale edge rule create --app my-api --kind redirect \
  --match-host @app --match-path /pricing-old \
  --redirect-status 301 --redirect-to /pricing --redirect-header 'Cache-Control:max-age=86400'
```

## When a redirect runs

Redirects run early: after routing and maintenance, and before rewrites,
CORS and the access rules. A redirected request is never checked by `ip`,
`geo` or `jwt` rules, because it never reaches the app. See
[Order of kinds](edge-rules.md#order-of-kinds).

## Related

- [Rewrite paths or serve them from another app](edge-rewrites.md)
- [Test edge rules safely and roll them back](edge-rule-testing.md)
- [Edge rules](edge-rules.md#redirect)
