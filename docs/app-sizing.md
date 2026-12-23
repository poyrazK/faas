# Size an app: RAM, CPU and instances

Every instance of an app gets the same RAM and CPU, and the app runs between
its minimum and maximum number of instances. RAM is what you pay for: compute
is billed by RAM and the time instances run, so start small and raise it when
the app needs more. This page covers how to choose each setting, preview a
change and fix an app that runs out of memory.

## Choose a size

A size sets RAM and CPU together:

| Size | RAM | CPU |
|---|---:|---:|
| `micro` | 128 MB | 250 millicores |
| `small` | 256 MB | 500 millicores |
| `medium` | 512 MB | 1 vCPU |
| `large` | 768 MB | 1 vCPU |
| `xlarge` | 1024 MB | 1 vCPU |

```sh
gregale app scale my-api --size small
```

A size can't be larger than your plan's RAM per app. To pick a RAM value that
isn't in the table, set it directly.

## Set RAM directly

```sh
gregale app scale my-api --ram 384
```

RAM is in MB, from 64 MB (the smallest guest that boots) up to your plan's RAM
per app:

| Plan | RAM per app |
|---|---:|
| Free | 256 MB |
| Hobby | 512 MB |
| Pro | 1024 MB |
| Scale | 2048 MB |

An app created without a size gets your plan's RAM, capped at 512 MB: 256 MB
on Free and 512 MB on every other plan. A service from a
[Compose file](compose-runtime-settings.md#memory-cpu-and-instances) that
declares no memory starts at 128 MB instead.

## CPU

CPU follows RAM: one vCPU per GB, and at least one. A 1024 MB instance has one
vCPU and a 2048 MB instance two. An instance can also use CPU its host has
idle; when the host is busy, CPU is shared in proportion to RAM.

To cap an app below that, set 250 or 500 millicores; 1000, the default, leaves
it uncapped:

```sh
gregale app scale my-api --cpu-millicores 500
```

CPU isn't billed separately, so the cap doesn't change your bill.

## How many instances

```sh
gregale app scale my-api --max-concurrency 3   # at most 3 instances at once
gregale app scale my-api --min 0               # park when idle
```

- **Maximum instances.** One instance takes up to 80 requests at once before
  Gregale starts another, up to this number and never past your plan's: 1 on
  Free, 2 on Hobby, 5 on Pro and 20 on Scale. Past it, requests wait in the
  queue your [scaling policy](scaling-policy.md) sets.
- **Minimum instances** keep instances warm so requests don't wait for a
  wake. Free can't keep any; Hobby can keep 1, Pro 3 and Scale 10. Warm
  instances are billed like any running instance. `0` lets the app park; see
  [scale to zero](cold-wake.md).

To scale on CPU, requests per second or your own metrics, or to stay warm only
during set hours, see [scaling policy](scaling-policy.md).

## Preview a change first

`--plan` shows what would change and what it does to your plan limits, without
applying it:

```sh
gregale app scale my-api --plan --size medium --min 1
```

Save the preview to a file, review it, then apply exactly that change:

```sh
gregale app scale my-api --plan --ram 512 --out scale-change.json
gregale app scale my-api --apply scale-change.json --confirm
```

Without `--plan`, `gregale app scale` applies the change at once. Instances
already running keep their old size until they park or restart. After a RAM
change, the next wake cold-boots at the new size, because the old snapshot no
longer fits, and the app is snapshotted again when it parks. To move to the new
size now, [restart the app](app-restart.md) with `--fresh`.

## Size an app in one environment

In a project with environments, `--env` changes the app in that environment
only:

```sh
gregale app scale my-api --env staging --size small
```

## Compose services and functions

- **Compose:** `deploy.resources.limits.memory`, `cpus` and `replicas` in your
  Compose file set RAM, CPU and maximum instances on every deploy, and replace
  values set with `gregale app scale`. See
  [Memory, CPU and instances](compose-runtime-settings.md#memory-cpu-and-instances).
- **Functions:** each function in `gregale.yaml` takes its own `ram_mb`. See
  [per-function settings](functions-per-function-settings.md).

## When an app runs out of memory

An app that needs more RAM than it has fails to start or restarts after a
deploy:

- A deploy fails with `app_runtime_oom`, and the message gives the peak memory
  the app reached. Set RAM to at least that peak plus 8 MB.
- A boot check reports `boot_oom_killed`. Raise RAM and leave some headroom.

```sh
gregale app scale my-api --ram 768
```

Runtimes with several worker processes, such as gunicorn or a Node cluster,
need RAM for each worker. To hear about memory trouble before your users do,
see [get alerted when your app runs out of memory](alerts-out-of-memory.md).

## What sizing costs

An app's compute cost is its RAM times the time its instances run, counted
from your plan's included GB-RAM-hours. Halving RAM halves the cost of every
running second; parking when idle costs nothing. See
[cost controls](cost-controls.md#keep-each-apps-compute-in-bounds) and
[plans and pricing](plans.md).

## Related

- [Scaling policy](scaling-policy.md)
- [Scale to zero](cold-wake.md)
- [Cost controls](cost-controls.md)
- [Plans and pricing](plans.md)
- [Apps](apps.md)
