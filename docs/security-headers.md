# Add security headers like HSTS and X-Frame-Options

Your app controls its own security headers. When a response sets one,
Gregale sends your value unchanged. When it sets none, Gregale adds a
default. An edge rule can set or remove headers on every response without a
code change.

## The defaults

| Header | On `<slug>.gregale.app` | On your custom domain |
|---|---|---|
| `Strict-Transport-Security` | `max-age=31536000; includeSubDomains` | `max-age=31536000` |
| `X-Content-Type-Options` | `nosniff` | `nosniff` |
| `Referrer-Policy` | `strict-origin-when-cross-origin` | `strict-origin-when-cross-origin` |
| `X-Frame-Options` | none | none |
| `Permissions-Policy` | none | none |

On a custom domain, HSTS leaves out subdomains, because Gregale does not
serve your other subdomains. Add `includeSubDomains`, and `preload` if you
want it, once every subdomain serves HTTPS.

## Set headers on every response

```sh
gregale edge rule create --app my-api --kind headers --match-host @app --match-path '/**' \
  --headers-response-set 'X-Frame-Options:DENY' \
  --headers-response-set 'Strict-Transport-Security:max-age=31536000; includeSubDomains' \
  --headers-response-set 'Permissions-Policy:camera=(), microphone=(), geolocation=()'
```

`--match-path '/**'` applies the rule to every path; without it, the rule
matches only `/`. `--match-host @app` covers every host the app serves,
custom domains included.

Set `X-Frame-Options`, or a `Content-Security-Policy` with a
`frame-ancestors` directive, if your pages must not be framed.

## Remove a header

```sh
gregale edge rule create --app my-api --kind headers --match-host @app --match-path '/**' \
  --headers-response-remove Server --headers-response-remove X-Powered-By
```

`--headers-response-add` appends a value instead of replacing it, and the
`--headers-request-*` flags change the request your app receives. Use `set`,
not `add`, for a request header your app relies on, so a client cannot send
its own value alongside it.

## Pass an origin token in a request header

A request header that carries a credential, such as a token your origin
checks, is stored encrypted and never shown again. `Authorization`, `Cookie`
and headers whose names contain `token`, `secret`, `password`, `api-key`,
`apikey`, `signature` or `credential` are kept this way automatically:

```sh
gregale edge rule create --app my-api --kind headers --match-host @app --match-path '/**' \
  --headers-request-set 'X-Origin-Token:<token>'
```

Rules, versions, exports and the dashboard show a `secret_id` instead of the
value.

## Headers you cannot change

`Host`, `Content-Length`, `Transfer-Encoding`, `Connection`,
`X-Forwarded-For`, `Forwarded` and any `X-Faas-` header are reserved; a rule
that names one is rejected. Each side of a rule holds up to 32 changes.

## Related

- [Add CORS headers to an API without changing code](edge-cors.md)
- [Security](security.md#security-headers-on-your-app)
- [Edge rules](edge-rules.md#headers)
