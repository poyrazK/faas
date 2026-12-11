# Limit failed login attempts

Password guessing shows up as many failed sign-ins from one client or
against one account. Gregale can limit failed attempts at the edge, before
your app wakes, without slowing down people who sign in successfully.

## Count only failed sign-ins

A `throttle` rule with `--throttle-count-status 401` admits every request
while the bucket has a token, but only 401 responses use one:

```sh
gregale edge rule create --app my-api --kind throttle \
  --match-host @app --match-path /login --match-method POST \
  --throttle-requests-per-second 0.1 --throttle-burst 5 \
  --throttle-key-by composite --throttle-key-field ip --throttle-key-field header:x-username \
  --throttle-count-status 401
```

Each client IP and username pair gets 5 failed attempts at once, then one
every 10 seconds. Successful sign-ins never use the budget. Once it is spent,
requests get 429 `rate_limited`. Throttle rules are on every plan; see
[Rate limit an API without changing code](edge-rate-limits.md) for the other
keys.

Buckets are shared across every gateway serving your app. Gateways admit
against the last shared balance they saw, so a burst of attempts can briefly
go past the limit.

## Limit each source before authentication

Every app also has a pre-auth limit: a per-source rate limit that runs right
after routing, before token checks, body reads or a wake. New apps start it
in `observe` mode at 10 requests a second with a burst of 20 per source,
which records what it would block without refusing anything.

```sh
gregale app my-api --pre-auth enforce                 # prints the 24h check first
gregale app my-api --pre-auth-rps 20 --pre-auth-burst 40
gregale app my-api --pre-auth off
```

Enforced, it answers 429 with `Retry-After: 1` and
`x-faas-rate-limit-scope: pre-auth`.

## Give the login route a failure budget

Up to 16 exact method and path overrides can set stricter limits. A
`failed_responses` budget on the login route counts only application
failures, 401 and 403 by default. Set it with `PATCH /v1/apps/{slug}`:

```json
{"pre_auth_rate_limit":{"mode":"observe","requests_per_second":20,"burst":40,
 "routes":[{"method":"POST","path":"/login","requests_per_second":20,"burst":40,
            "failed_responses":{"failures_per_minute":5,"burst":3,"statuses":[401,403],
                                "coordination":"central"}}]}}
```

- Once a source spends the budget, enforce mode answers 429 before
  authentication, with `x-faas-rate-limit-scope: pre-auth-failures` and a
  calculated `Retry-After`.
- `"coordination": "central"` shares the budget across every gateway.
  Without it, each gateway keeps its own.
- The path is the one your public client sends, matched exactly.

## Check before you enforce

```sh
curl -H "Authorization: Bearer $GREGALE_TOKEN" \
  "https://api.gregale.dev/v1/apps/my-api/pre-auth-observations?range=24h"
```

`would_block` counts requests that crossed a threshold in observe mode, and
the `result_2xx` to `result_5xx` counts say how those requests ended. A 2xx
among them is a possible false positive. The response's `suggestion` is
`ready`, `review` or `insufficient_data`; the dashboard's pre-auth page shows
the same.

Users behind one office or carrier NAT share a source, so pick thresholds
from what you observe.

## Get alerts

The `pre_auth_pressure` alert preset sends a webhook when the guard blocks or
would block a burst of requests. For signals across many addresses aimed at
one account, see the target observation in
[Security](security.md#optional-pre-auth-source-limit).

## Related

- [Rate limit an API without changing code](edge-rate-limits.md)
- [Block bots and scrapers with a browser challenge](browser-challenge.md)
- [Security](security.md#optional-pre-auth-source-limit)
