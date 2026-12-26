# Synthetic checks

A synthetic check requests a path on your app on a schedule, from outside
the app, and records whether it succeeded and how long it took. It catches
what traffic-based metrics cannot: an app nobody has called for an hour can
still be broken by a bad deploy, an expired credential, or a DNS change.

Each probe goes the way a user's request does — DNS, TLS, the public edge,
and a wake if the app is parked — to your app's own hostname. Checks are
available on Hobby and above.

## Create a check

```sh
gregale alert check create --app shop --name health --path /healthz
gregale alert check create --app shop --name home --path / \
  --expect-status 200 --every-minutes 15
gregale alert check list --app shop
gregale alert check pause --app shop health
gregale alert check resume --app shop health
gregale alert check delete --app shop health
```

Commands take a check's name or its id.

A probe is always answered by your app. For other clients Gregale answers the
app's health path (`/healthz` by default) and a parked app's `HEAD /` itself,
without waking the app; a check's probe goes through to the app, so the path
must exist there. If the app only allows declared routes, declare the path.

The API equivalent is `POST /v1/apps/{slug}/synthetics`, with `GET`,
`PATCH` (pause or resume) and `DELETE` on `.../{id}`.

| Field | Values |
|---|---|
| `path` | A path on the app, query string allowed: `/healthz`, `/api/ping?deep=1`. The host is always the app's own. |
| `method` | `GET` (default) or `HEAD`. |
| `expected_status` | One exact status, or omit to accept any 2xx. Redirects are not followed, so a 301 is reported as a 301. |
| `timeout_ms` | 1,000 to 30,000 (default 10,000), including any wake. |
| `interval_seconds` | 300, 900 or 3600 — every 5, 15 or 60 minutes. |

An app can have up to 5 checks.

## See results

```sh
gregale alert check status --app shop health
```

```
health — GET https://shop.gregale.app/healthz every 5 minutes, expecting 2xx
  Uptime:   99.65% (24h, 288 runs) · 99.90% (7d)
  Latency:  p95 840 ms over 24h of successful runs, including wakes
  Recent runs:
    2026-10-10T12:05:00Z  ok              200  92 ms
    2026-10-10T12:00:00Z  FAIL status     503  31 ms
```

A run fails with one of: `status` (a response with an unexpected code),
`timeout`, `dns`, `connect`, `tls`, or `other`. Runs are kept for 7 days.
Latency is measured end to end, so a run that woke a parked app includes the
wake. The p95 covers successful runs; a check with none in 24 hours shows `—`. `GET /v1/apps/{slug}/synthetics/{id}` returns the same figures in
`results`.

Checks run from Gregale's control plane. Requests carry the user agent
`Gregale-Synthetics/1`, so you can recognise them in your logs.

Checks run only while your plan includes them (Hobby and above). After a
move to the Free plan your checks are kept but no longer run, so they stop
waking your app; they resume when you upgrade.

Checks need a public app. An internal app is not served on its public
hostname, so a check cannot be created or resumed on one (`409`), and the
checks of an app made internal stop running until it is public again.

Checks send no credentials. When Gregale itself asks callers of your app for a
token or a sign-in, it refuses the probe with `401` before your app sees it,
so a check cannot tell whether that app works. When your own code does the
authentication, check a path that needs none.

Checks use the app's Gregale hostname. They do not test a custom domain's DNS
or certificate.

## Default emails

When a check fails its last 3 runs, Gregale emails the app's owner, at most
once a day per check. An enabled `synthetic_check_consecutive_failures` rule
on the check replaces that email; a latency rule does not, because it says
nothing when the check gets no successful answer.

## Alert on a check

Two alert metrics watch one check, named with `synthetic_check_id`
(`--synthetic-check` in the CLI):

```sh
# Two failed runs in a row, ignoring a single blip.
printf '%s\n' "$ALERT_SECRET" | gregale alert create --app shop --name "health failing" \
  --metric synthetic_check_consecutive_failures --synthetic-check health \
  --comparison gte --threshold 2 --window-spec 1h \
  --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin

# p95 latency of successful runs above 2 s over an hour.
printf '%s\n' "$ALERT_SECRET" | gregale alert create --app shop --name "health slow" \
  --metric synthetic_check_latency_p95_ms --synthetic-check health \
  --comparison gt --threshold 2000 --window-spec 1h \
  --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

- `synthetic_check_consecutive_failures` counts failed runs since the last
  success; the rule's `window_spec` is required but ignored.
- `synthetic_check_latency_p95_ms` covers successful runs in the window and
  includes wakes, so set the threshold above your app's wake time.
- A check with no runs yet leaves the rule `unknown`. So does a paused
  check, and a check whose newest run is more than two intervals old (for
  example because its app was made internal): old failures do not keep
  paging. Deleting the check deletes its rules.

The dashboard's app page lists every check with its uptime, p95 latency and
last result under **Synthetic checks**.

## Probes are traffic

A probe reaches your app through its public hostname like any other request,
with the user agent `Gregale-Synthetics/1`. So probes appear in request
analytics (group by `ua_family` to see them apart), count toward
`request_count`, error-rate and latency alerts, and count in availability and
latency SLOs. On an app with little other traffic, probes can be most of an
SLO's requests; set its objective with that in mind.

## What checks cost

A probe is an ordinary request and is billed like one. If your app is
already running because of real traffic, a probe adds nothing. If the app is
parked, the probe wakes it, and it stays up for your plan's idle timeout
before parking again. For an app with **no other traffic**, one check costs
roughly:

| Plan (RAM, idle timeout) | Every 5 min | Every 15 min | Every 60 min | Included per month |
|---|---|---|---|---|
| Hobby (512 MB, 60 s) | ~73 GB-h | ~24 GB-h | ~6 GB-h | 200 GB-h |
| Pro (1,024 MB, 300 s) | ~726 GB-h (always warm) | ~242 GB-h | ~60 GB-h | 1,000 GB-h |
| Scale (2,048 MB, 600 s) | ~1,446 GB-h (always warm) | ~964 GB-h | ~241 GB-h | 3,000 GB-h |

Figures assume the app uses its plan's full RAM, plus 8 MB, for every running
second over a 30-day month (1 GB = 1,024 MB); an app given less RAM costs
proportionally less.
On Pro and Scale, a check at or below the idle timeout keeps the app warm
continuously, which also removes cold starts for real users. Choose a
longer interval for an app that should park. The shortest interval is
5 minutes, so a check can never keep a Hobby app awake all the time.
