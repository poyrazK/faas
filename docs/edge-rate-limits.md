# Rate limit an API without changing code

A `throttle` edge rule limits how often callers may hit a route. Requests
over the limit get 429 at the edge, so they never wake your app. Throttle
rules are on every plan.

## Limit each client IP

```sh
gregale edge rule create --app my-api --kind throttle \
  --match-host @app --match-path '/search/**' \
  --throttle-requests-per-second 5 --throttle-burst 10 --throttle-key-by ip
```

Each client IP gets a token bucket that holds `--throttle-burst` tokens and
refills at `--throttle-requests-per-second`. Fractions work: `0.1` is one
request every 10 seconds. A request that finds the bucket empty gets 429
`rate_limited`.

Without `--throttle-key-by`, every caller shares one bucket for the route.

## Choose who shares a bucket

| `--throttle-key-by` | One bucket per |
|---|---|
| `none` (default) | route: every caller shares it |
| `ip` | client IP (IPv6 by /64) |
| `country` | client country |
| `api_key` | API key |
| `consumer_id` | API consumer, across its rotated keys |
| `jwt_subject` | the JWT's `sub` |
| `jwt_claim` | the value of the claim named by `--throttle-jwt-claim` |
| `composite` | a combination of `--throttle-key-field` values |

A `composite` key takes up to 4 fields from `ip`, `country`, `api_key`,
`consumer_id`, `jwt_subject`, `jwt_claim`, `method`, `path` and
`header:<name>`:

```sh
gregale edge rule create --app my-api --kind throttle \
  --match-host @app --match-path '/api/**' \
  --throttle-requests-per-second 20 --throttle-burst 40 \
  --throttle-key-by composite --throttle-key-field api_key --throttle-key-field path
```

When a request lacks the identity its key needs (no API key, no token), it
goes into one shared bucket. `--throttle-missing-key-policy reject` answers
401 instead.

## Start from a suggestion

Gregale can suggest per-route limits from your recent traffic, and preview a
limit against it before you set one:

```sh
gregale edge rule suggest --app my-api --rate-limits --range 24h
gregale edge rule suggest --app my-api --rate-limits --dry-run --candidate-rps 50
```

The `rate-limit-path` recipe limits one path per client IP, `POST /login` at
10 a minute by default, and starts in log mode:

```sh
gregale edge rule recipe apply rate-limit-path --app my-api --set path=/signup --set per_minute=5
```

## What callers see

Responses on a throttled route carry `X-RouteRateLimit-Limit`,
`X-RouteRateLimit-Remaining`, `X-RouteRateLimit-Reset` and
`X-RouteRateLimit-Policy`, so well-behaved clients can slow down before they
hit 429.

Buckets are counted across every gateway that serves your app, so the limit
holds for the app as a whole.

## Limits

A throttle rule can only tighten your plan's rate limit, never raise it.

| | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| `throttle` rules per app | 1 | 5 | 25 | 100 |
| Rate, requests per second | 5 | 20 | 100 | 500 |
| Burst | 20 | 100 | 500 | 2000 |
| Buckets per rule | 100 | 1000 | 5000 | 10000 |

Past a rule's bucket limit, the remaining callers share one overflow bucket,
which still limits them.

## Related

- [Limit failed login attempts](login-rate-limits.md)
- [Block or allow countries](edge-geo-blocking.md)
- [Edge rules](edge-rules.md#throttle)
