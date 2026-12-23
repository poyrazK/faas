# Find routes that got slower or started failing after a deploy

After every deploy, Gregale compares each route of your app with the same
route on the previous deployment. A route that became slower, or started
returning HTTP 5xx more often, is listed as a regression, with the numbers
that tripped it. You don't need to add code or turn anything on: the
comparison uses the request telemetry the gateway already records.

Regression detection, `gregale debug coverage` and `gregale debug running`
are in **beta** on Hobby, Pro and Scale, where the production debugger
records request telemetry. Observations are kept for your plan's debugger
retention: 3 days on Hobby, 7 on Pro and 14 on Scale.

## List regressions

```sh
gregale debug regressions checkout-api
gregale debug regressions checkout-api --since 6h
gregale debug regressions --all
```

`--since` limits the list to regressions detected in that window, and
`--all` lists every app in the account. `--json` returns the same rows.

```text
DEPLOYMENT                            ROUTE          KIND     STATE   FACTOR  P95_MS  P95_BASE_MS  ERRORS    AFFECTED  LAST_DETECTED                SUSPECTED
a6d6f477-212d-494c-81bf-c2e15ef9337b  GET /checkout  errors   active  1.00    10      10           0→37.06%  63        2026-12-17T10:36:29.601248Z  -
a6d6f477-212d-494c-81bf-c2e15ef9337b  GET /work      latency  active  15.03   481     32           -         171       2026-12-17T10:36:29.610382Z  -
```

- `KIND` is `latency`, `errors`, or `latency_and_errors`.
- `FACTOR` is the new p95 divided by the previous deployment's p95
  (`P95_MS` / `P95_BASE_MS`). It stays 1.00 for an `errors` regression unless
  the route also got slower.
- `ERRORS` is the share of 5xx responses before and after the deploy.
- `AFFECTED` counts the slower requests for a latency regression, or the
  failed requests for an errors regression.
- `SUSPECTED` names the database, cache, HTTP, RPC or messaging dependency
  most likely behind the regression, when your app sends spans (see
  [request tracing](tracing.md)).

Error regressions are listed first, then the largest slowdowns.

## How a regression is detected

Every 5 minutes, Gregale looks at the deployments of each app that served
traffic in the last 24 hours and compares each route with the deployment
before it.

- **Latency:** the route's p95 is at least 1.2 times the previous
  deployment's, across at least 100 slower requests.
- **Errors:** the share of HTTP 5xx responses rose by at least 5 percentage
  points and at least doubled, with at least 10 failed requests and at least
  50 requests on each deployment.

A single slow or failed request never trips it. A deployment that was rolled
back keeps its regressions, so you can still see why the release was bad;
[`gregale debug explain`](debug-status.md#why-was-my-release-rolled-back-or-why-is-it-waiting)
shows why it was rolled back.

## Watch for new regressions

```sh
gregale debug regressions watch checkout-api
gregale debug regressions watch --all
gregale debug regressions watch checkout-api --once
```

`watch` prints the list again whenever a regression appears, changes or
clears. It follows the live event stream; `--poll` polls instead, every
`--interval` (250ms to 1h), and `--once` polls once and exits.

## Triage a regression

Each regression is identified by its deployment and route:

```sh
gregale debug regressions ack checkout-api --release a6d6f477-212d-494c-81bf-c2e15ef9337b --route 'GET /work'
gregale debug regressions dismiss checkout-api --release a6d6f477-212d-494c-81bf-c2e15ef9337b --route 'GET /checkout'
gregale debug regressions resolve checkout-api --release a6d6f477-212d-494c-81bf-c2e15ef9337b --route 'GET /work'
gregale debug regressions reopen checkout-api --release a6d6f477-212d-494c-81bf-c2e15ef9337b --route 'GET /work'
```

| Command | State | In the list |
|---|---|---|
| `ack` (or `acknowledge`) | `acknowledged` | yes, so the team sees someone is on it |
| `dismiss` | `dismissed` | hidden until `--dismissed-until` (RFC 3339, default 24 hours from now, at most 30 days), then `active` again |
| `resolve` | `resolved` | no |
| `reopen` | `active` | yes |

A resolved regression that is detected again becomes `active` again. A
latency regression that later starts failing too reopens as
`latency_and_errors`, even if you had acknowledged or dismissed it.

## Roll back from a regression

```sh
gregale debug regressions rollback checkout-api --yes
gregale debug regressions rollback checkout-api --yes --to <deployment-id>
```

This rolls the app back to the deployment it replaced, or to the superseded
deployment you name with `--to`. Without `--yes` nothing changes. When there
is no superseded deployment to return to, the command says so and changes
nothing.

## Get notified

App webhooks can send `debug.regression.detected` and
`debug.regression.resolved` events to your systems. See
[Route regression webhooks](route-regression-webhooks.md) for the payload
and its fields.

## Check which signals the debugger has

```sh
gregale debug coverage checkout-api --since 30m
```

```text
telemetry rows: 203 · represented requests: 643 · 4xx/5xx responses: 321
SIGNAL          ROWS  REQUESTS  RATE
trace linked    203   643       100.0%
span evidence   0     0         0.0%
wake evidence   1     1         0.2%
guest evidence  0     0         0.0%
```

Coverage shows how much of your app's recent traffic carries each kind of
evidence:

- **trace linked:** requests with a trace ID, which
  [`gregale debug trace`](tracing.md#following-a-request-across-services)
  can open.
- **span evidence:** requests with spans from your app. At 0%, turn on
  [request tracing](tracing.md); without spans, regressions and request
  evidence cannot name a suspected dependency.
- **wake evidence:** requests that woke an instance and carry its wake
  timing.
- **guest evidence:** requests the managed function runtimes timed inside
  the VM, which splits app time from network and queueing.

Telemetry rows are collapsed, so one row can represent several requests.

## Find out why an app is still running

An instance of a scale-to-zero app should pause or park once it is idle.
When one keeps running, and you keep paying for it, ask why:

```sh
gregale debug running checkout-api
gregale debug running checkout-api --since 1h --limit 5
```

```text
Why is checkout-api running?
Observed at 2026-12-17T10:28:06.867311206Z
Current observed causes:
  - request_activity: 1 instance(s) saw successful request activity before the idle deadline.
  - open_connection: 3 active TCP connection(s) keep the instance warm; protocol is not identified.
    flow: instance=919531f5-72a2-47c2-adf2-84e995b1643f tcp 172.66.147.243:443 state=ESTABLISHED direction=outbound count=3
Configuration: idle timeout 600s; configured minimum 0; effective minimum 0
```

The causes it can report:

| Cause | What keeps the instance running |
|---|---|
| `request_activity` | requests are executing, or finished before the idle deadline |
| `open_connection` | open TCP connections, such as an outbound keep-alive pool or a database connection |
| `tail_tasks` | `waitUntil` tasks that are still draining |
| `min_instances` | the app's minimum instances (`gregale app <app> --min N`) |
| `prewarm_floor` | a temporary prewarm floor, for example ahead of a scheduled cron |
| `scale_in_cooldown` | the scale-in cooldown after a scale-out |
| `workload_mode` | the app runs as a worker or service, which never idles out |
| `startup_grace` | the instance started recently and has not reached its idle deadline |
| `activity_unknown` | Gregale has no activity timestamps for the instance, so it keeps it |
| `no_blocker_observed` | nothing was keeping it in that check |

`--limit` sets how many recent observations are listed (1 to 100, default
20). See [How scaling to zero works](cold-wake.md#when-an-instance-parks)
for when an idle instance pauses and parks.

## Dependency latency

`gregale debug dependencies checkout-api` lists the dependencies your app
calls (databases, caches, HTTP hosts) with their call counts, error rate and
latency percentiles, and compares each with the previous deployment. It
needs spans from your app, so turn on [request tracing](tracing.md) first;
[What the debugger does with spans](tracing.md#what-the-debugger-does-with-spans)
explains how calls are grouped.

## API

| Request | Returns |
|---|---|
| `GET /v1/apps/{slug}/debug/regressions?since=` | open regressions |
| `PATCH /v1/apps/{slug}/debug/regressions` | changes one regression's triage state |
| `POST /v1/apps/{slug}/debug/regressions/actions` | applies a checked triage action, such as a rollback |
| `GET /v1/apps/{slug}/debug/coverage?since=` | signal coverage |
| `GET /v1/apps/{slug}/debug/running?since=&limit=` | why the app is still running |
| `GET /v1/apps/{slug}/debug/dependencies?since=` | dependency latency |

## Related

- [Check an app and explain a rollback](debug-status.md)
- [Route regression webhooks](route-regression-webhooks.md)
- [Request tracing](tracing.md)
- [Deploys](deploys.md)
