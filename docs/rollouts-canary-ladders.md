# Choose how a release reaches traffic

A production release does not have to take all traffic at once. Gregale can
shift traffic to it in stages, a canary ladder, and move on only while the new
revision stays healthy. Canary rollouts are available on every plan.

## Pick a rollout for one deploy

```bash
gregale deploy --rollout safe        # 1% -> 10% -> 50% -> 100%, health-gated, waits for 100%
gregale deploy --rollout fast        # 5% -> 50% -> 100%, a minute each
gregale deploy --rollout immediate   # all traffic at once
```

Without `--rollout`, the app's release policy decides. It is `safe` by
default; change it for every future deploy with:

```bash
gregale app my-api --release-policy fast
```

`safe` uses the `adaptive` ladder, which moves on as soon as the evidence is
clean; see [How the default canary decides](rollouts-automatic-canary.md).
`safe` and `fast` also roll back automatically when the new revision returns
5xx responses in its first window.

## The ladders

Each ladder is a list of traffic shares and how long the new revision holds
each one before moving on:

| Ladder | Stages | Used by |
|---|---|---|
| `adaptive` | 1% → 10% → 50% → 100%; each stage moves on after 1 minute once the evidence is clean, else after 2 minutes | `--rollout safe`, and every production release by default |
| `aggressive` | 5% → 50% → 100%, 1 minute each | `--rollout fast` |
| `balanced` (also `1-10-50-100`) | 1% → 10% → 50% → 100%, 2 minutes each | |
| `slow` | 1% → 10% → 100%, 5 minutes each | |
| `custom` | the stages you give, as `percent@duration` | |

`--rollout` takes only `safe`, `fast` and `immediate`. For another ladder,
or your own stages, use the older canary flags, which are otherwise
deprecated:

```bash
gregale deploy --canary-preset slow
gregale deploy --canary-preset custom --canary-stages "5@1m,25@5m,100@0s"
```

An unknown name fails with `invalid_canary_preset`. See how a ladder would
have behaved against your app's recent traffic before you deploy:

```bash
gregale release canary simulate my-api --canary-preset balanced
```

## Follow a rollout

At a terminal, `gregale deploy` follows the rollout live until the release
reaches 100% or is aborted. Ctrl-C stops watching, not the rollout. In CI,
with `--json` or with `--no-wait`, the command returns once the new revision
is live at 1%; `--rollout safe` always waits for 100%.

Pick it up again, or follow it from another script, with the deployment's id
from the receipt:

```bash
gregale release wait DEPLOYMENT_UUID --app my-api --rollout --timeout 10m
gregale release traffic status my-api
```

`release traffic status` lists the live revisions, their weights and the
canary's current step.

## Step it forward or stop it

Advance a canary by one stage without waiting, naming the step you saw so a
stale command does nothing:

```bash
gregale deployment advance v42 --app my-api --expected-step 1
```

Stop the rollout and return its traffic to the release it replaced:

```bash
gregale release traffic rollback my-api
```

While a canary runs, a plain `gregale rollback` is refused because traffic is
split, and setting traffic weights by hand fails with
`traffic_change_during_canary` (409).

## A newer release replaces a running canary

A new release that goes live while an earlier canary is still rolling out
replaces it. The earlier canary's traffic returns to the serving release, its
rollout ends `aborted` with the reason `superseded by deployment <id>`, and
only the newest release rolls out.

## Capacity during a rollout

During a rollout, an app runs one instance above its plan's concurrency limit
so both revisions can serve at once. That extra instance lasts only as long
as the rollout and needs room on the node: without it, the rollout holds at
its current stage instead of moving on.

## Related

- [How the default canary decides](rollouts-automatic-canary.md)
- [Deploy a new version without traffic, then promote](rollouts-dark-deploy.md)
- [Keep one user on one revision](rollouts-sticky-revisions.md)
- [Progressive rollouts](rollouts.md)
