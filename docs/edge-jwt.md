# Require a valid JWT before requests reach your API

A `jwt` edge rule checks the bearer token on each matched request at the
edge. A request without a valid token gets 401 and never wakes your app.
JWT rules are on Hobby and above.

## Check tokens from your identity provider

```sh
gregale edge rule create --app my-api --kind jwt \
  --match-host @app --match-path '/api/**' \
  --jwt-issuer https://idp.example.com/ \
  --jwt-jwks-url https://idp.example.com/.well-known/jwks.json \
  --jwt-algorithm RS256 --jwt-audience my-api
```

A request passes when it sends `Authorization: Bearer <token>` and the token:

- is signed by a key from the JWKS URL (HTTPS) with one of the listed
  algorithms: `RS256`, `RS384`, `RS512`, `ES256`, `ES384` or `ES512`;
- has the given issuer;
- has one of the audiences you set, and each required claim;
- has an `exp` claim and has not expired.

Use `--match-host @app` so the rule covers every host the app serves. A rule
that names one host leaves the app's `<slug>.gregale.app` address open.

## Always set an audience or a required claim

A new rule needs `--jwt-audience` or at least one `--jwt-required-claim`.
Without one, every token the issuer signs would pass, and shared issuers such
as GitHub Actions or Google sign tokens for anyone who asks.

```sh
gregale edge rule create --app my-api --kind jwt \
  --match-host @app --match-path '/api/**' \
  --jwt-issuer https://token.actions.githubusercontent.com \
  --jwt-jwks-url https://token.actions.githubusercontent.com/.well-known/jwks \
  --jwt-algorithm RS256 --jwt-audience my-api --jwt-required-claim repository=acme/deployer
```

A required claim must be a string claim with exactly that value.

## Read the caller in your app

The app receives the verified caller in two headers:

- `X-Faas-Edge-Jwt-Subject`: the token's `sub`.
- `X-Faas-Edge-Jwt-Issuer`: the rule's issuer.

Only the gateway sets them. A client's own copies never reach the app, and a
value longer than 1 KiB is not forwarded.

## Leave public paths open

Scope the rule with `--match-path`, or add a condition. This rule checks every
path except those under `/public`:

```sh
gregale edge rule create --app my-api --kind jwt \
  --match-host @app --match-path '/**' \
  --jwt-issuer https://idp.example.com/ \
  --jwt-jwks-url https://idp.example.com/.well-known/jwks.json \
  --jwt-algorithm RS256 --jwt-audience my-api \
  --match '{"not":{"field":"path","op":"prefix","value":"/public"}}'
```

The condition reads the normalized path, so `/public/../admin` is still
checked.

## What callers see

| Case | Answer |
|---|---|
| No token, or an invalid or expired one | 401 `unauthorized` |
| The JWKS URL cannot be loaded | 503, rather than letting the request through |

Responses to requests a `jwt` rule covers are marked private for the CDN, so
one caller's response is never cached for another.

## Related

- [Rate limit an API without changing code](edge-rate-limits.md), which can
  key limits by the token's subject
- [Add CORS headers to an API without changing code](edge-cors.md)
- [Edge rules](edge-rules.md#jwt)
