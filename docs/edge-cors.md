# Add CORS headers to an API without changing code

A `cors` edge rule lets browser pages on other origins call your API. The
edge answers `OPTIONS` preflights with 204 itself, without waking the app,
and adds the CORS response headers to requests from an allowed origin. CORS
rules are on every plan.

## Allow a frontend origin

```sh
gregale edge rule create --app my-api --kind cors \
  --match-host @app --match-path '/**' \
  --cors-allow-origin https://app.example.com \
  --cors-allow-method GET --cors-allow-method POST \
  --cors-allow-header Authorization --cors-allow-header Content-Type
```

Repeat `--cors-allow-origin` for each origin. `--cors-expose-header` lists
response headers the page's script may read, and `--cors-max-age-seconds`
sets how long browsers cache a preflight (at most 86400).

For a quick rule on one host, `gregale edge cors allow` takes the app and the
origins:

```sh
gregale edge cors allow my-api https://app.example.com --method GET --method POST
```

It matches the app's first verified custom domain unless you pass `--host`.

## Origin patterns

| Origin | Allows |
|---|---|
| `https://app.example.com` | That origin |
| `https://*.example.com` | Every subdomain of `example.com` |
| `https://app.example.com:*` | Any port on that host |
| `*` | Any origin, without credentials |

## Send cookies or credentials

`--cors-allow-credentials` lets the browser send cookies and `Authorization`
on cross-origin calls. With credentials, list your origins explicitly. These
are refused:

- `*`.
- A wildcard under a Gregale domain (`https://*.<your apps domain>`): other
  customers' apps are served there.
- A wildcard directly under a public suffix, such as `https://*.com`,
  `https://*.co.uk`, `https://*.github.io` or `https://*.vercel.app`, because
  anyone can register a name there. Use a wildcard under your own domain.

## Share one CORS setup between rules

A CORS preset holds the allowed origins, methods and headers once, and
several rules can name it (`cors_preset_id`, managed at `/v1/cors-presets`).
Editing a preset updates every rule that uses it, and a preset in use cannot
be deleted.

## Check it works

From a page on the allowed origin, the browser's network panel shows the
preflight answered with 204 and the `Access-Control-Allow-Origin` header on
the response. A trace shows which rule answers, without sending a request:

```sh
gregale edge rule trace --app my-api --path /users --method OPTIONS \
  --header 'Origin:https://app.example.com' --header 'Access-Control-Request-Method:POST'
```

## Related

- [Require a valid JWT before requests reach your API](edge-jwt.md)
- [Test edge rules safely and roll them back](edge-rule-testing.md)
- [Edge rules](edge-rules.md#cors)
