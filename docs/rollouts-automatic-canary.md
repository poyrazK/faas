# How the default canary decides

A production release of an app that already serves traffic rolls out as a
canary even when you name no rollout: 1%, then 10%, then 50%, then 100% of
traffic, and an automatic rollback if the new revision fails. This page
explains what it checks, why it waits, and how to turn it off.

## When it applies

The default canary covers `gregale deploy`, GitHub App pushes,
`gregale project apply`, the API and Terraform, into the default scope or a
project's `production` environment.

It does not apply to an app's first deploy into that scope, pull request
previews, other project environments, atomic project releases (which cut
every app over together), or service, worker and job apps, which keep their
own rollout behavior.

## When a stage moves on

Each stage lasts at least a minute. It moves on as soon as both revisions
have answered at least 20 requests in that stage with no regression, no OOM
kills and no liveness restarts. A typical release reaches 100% in 3 to 5
minutes.

When the evidence is not in after 2 minutes, a stage whose only problem is
too few requests waits up to 5 more minutes, then moves on if the new
revision returned no 5xx responses, had no OOM kills and was never restarted
by its liveness probe.

## Probes for quiet apps

A quiet app may not get enough requests to compare the two revisions, so
during the rollout Gregale sends `GET /` twenty times a minute to both the
new and the previous revision. Probes go through your app's normal routing
and auth and are not counted in your request analytics. If the probes are
clean, each stage moves on after its first minute.

Probes wake both revisions and keep them running while the rollout waits for
evidence. That running time is billed like any other request, about
0.09 GB-h for a quiet rollout of a 256 MB app.

Probe the routes that matter instead of `/`, up to three:

```bash
gregale app my-api --release-probe-paths /healthz,/api/orders
gregale app my-api --release-probe-paths ""   # back to /
```

Probes are always `GET`, and the twenty a minute are split across the paths.
Pick cheap, read-only routes that answer without a login; each path must be
concrete, with no query, wildcard or `{parameter}`. A function is not probed
unless it sets probe paths, because every path of a function runs its
handler.

## When it rolls back

- **More 5xx than the previous revision.** If the new revision answers the
  probes with 5xx more often than the previous one, the rollout is aborted
  and traffic returns to the previous revision.
- **A crash loop.** A new revision that its liveness probe restarts twice,
  and more than twice as often as the release it replaces, is aborted, even
  with no traffic.
- **5xx in the first window.** The window opens when Gregale first sees
  traffic for the completed release and lasts 5 minutes. If at least 5 of the
  release's responses are 5xx, and those are at least half its requests,
  Gregale rolls back to the release it replaced. A 5xx that the replaced
  release also returned in the 24 hours before, for the same method, route
  and status, does not count. The check runs every 15 seconds, and the
  release keeps serving until the previous one is ready again.
- **A regression after 100%.** For 30 minutes after a release reaches 100%,
  Gregale compares it with the previous release's traffic from before the
  rollout. A clear 5xx or p95 latency regression rolls it back. This also
  covers releases deployed with `--rollout immediate`.

An automatic rollback never crosses a release command. When it cannot roll
back for that reason, the release keeps serving and its decision records
`rollback_skipped: "rollback_crosses_release"`; see
[Undo a bad migration](rollback-with-database.md).

## See why a rollout advanced, waits, or stopped

Gregale records the evidence behind every decision: the request, 5xx, probe,
latency, OOM and restart counts for both revisions, and which rule decided.

```bash
gregale release wait DEPLOYMENT_UUID --app my-api --rollout
```

```text
Rollout held at 1% traffic (step 1/4): waiting for enough traffic to compare: this release 3 requests, the current one 41 (20 each needed); probes 4 and 3 so far
Rollout: 10% traffic · step 2/4 · rolling_out · advanced on synthetic probes: this release 0/30 probe 5xx, the current one 0/30
```

`gregale release summary v42 --app my-api` shows the latest decision and the
current hold, for example
`abort_post_release_5xx: first-wake 5xx: 5 of 5 responses failed; rolled back automatically to <previous>`.
The API returns them as `rollout_decision` and `rollout_hold` on
`GET /v1/deployments/{id}`, and the `rollout.completed` and `rollout.aborted`
webhooks carry the decision as `decision`.

## Turn it off

```bash
gregale deploy --rollout immediate             # this deploy only
gregale deploy --rollback-on-5xx=false         # skip the automatic rollback
gregale app my-api --release-policy immediate  # every future deploy
```

`--release-policy immediate` also stops the probes. Releases deployed with
`--rollback-on-5xx=false` are not watched after 100%. An explicit
`--rollout`, `--traffic-percent` or `--rollback-on-5xx` always wins over the
default.

## Related

- [Choose how a release reaches traffic](rollouts-canary-ladders.md)
- [Roll back to an earlier revision](rollback-to-revision.md)
- [Safe by default](rollouts.md#safe-by-default)
