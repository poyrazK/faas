# Deploy a new version without traffic, then promote

A dark deployment builds a new version of your app and waits until it is
ready, but sends it no production traffic: the current release keeps serving.
Try the new version on its own URL, then promote it when you are ready.

## Stage the revision

```bash
gregale deploy --no-traffic
```

```text
✓ Staged v44 with 0% production traffic.
  Preview: https://deploy-44-my-api.gregale.dev
  Production remains on v43. https://my-api.gregale.app
  Promote: gregale release traffic promote --app my-api --release v44 --if-serving v43
```

The command prints the revision's preview URL and the command that promotes
it once readiness succeeds. `--no-wait` returns once the deployment is
queued, before the preview URL is guaranteed to be live.

`--no-traffic` is the same as `--traffic-percent 0`. It cannot be combined
with `--traffic-percent` or the canary flags.

## Give it a stable hostname

The preview URL changes with every revision. To keep one hostname for the
candidate, point a deployment alias at it:

```bash
gregale release alias set --app my-api --name candidate --release v44
```

See [Deployment aliases](deploys.md#deployment-aliases) for the limits.

## Promote it

Run the printed command:

```bash
gregale release traffic promote --app my-api --release v44 --if-serving v43
```

`--if-serving` makes the promotion fail with `traffic_serving_changed` (409)
if another release took over production in the meantime, so you never
replace a release you have not seen. The printed command includes it when one
revision owns all production traffic. If traffic is split, or the CLI cannot
read it, the command is left out: check `gregale release traffic status my-api`
before promoting.

## Or send it a share of traffic

```bash
gregale release traffic set --app my-api --release v44 --percent 10
gregale release traffic status my-api
```

Setting one revision's weight hands the rest to the other live revisions in
proportion to their current weights. A staged revision stays at 0% until you
name it.

Every revision in a split runs its own instance, and an app runs at most its
`max_concurrency` plus one instance during a rollout. With the default
`max_concurrency` of 1, a split can send traffic to two revisions; more fails
with `traffic_split_release_limit` (422).

## In scripts

With `--json`, a waited dark deployment adds `preview_url` (when the
platform's preview zone is enabled) and `promotion_command` to the deployment
receipt. `promotion_command` is missing when traffic is split.

## What it costs

A staged revision runs one instance above your plan's concurrency limit while
its instance runs, so production still wakes beside it. That instance is
billed like any other running instance.

## Related

- [Choose how a release reaches traffic](rollouts-canary-ladders.md)
- [Revisions](deploys.md#revisions)
- [Progressive rollouts](rollouts.md#dark-deployments)
