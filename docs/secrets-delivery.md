# Check that a new secret value reached your app

Setting a secret saves it; the app gets the new value when an instance starts.
This guide shows when that happens and how to confirm it.

## When a change reaches the app

A running process keeps the environment it started with. The new value arrives
at the next cold wake, or now with `--restart`:

```bash
gregale env set --app my-api DATABASE_URL="$DATABASE_URL" --restart
```

`--restart` starts replacement instances with the current values, routes new
requests to them, waits for in-flight requests to drain, then stops the old
ones. App concurrency stays at or below its ceiling plus one temporary slot, so
a refresh can wait until there is capacity.

## Read the delivery status

```bash
gregale env list --app my-api
```

Each key shows one of:

| Status | Meaning |
| --- | --- |
| `pending` | The current value has not reached a started instance yet. |
| `delivered` | That exact value was given to a running instance. |
| `failed` | An instance tried to start with that value and failed. A later successful wake changes it to `delivered`. |

A key set while the app is parked stays `pending` until the next wake.

Show only some keys or statuses:

```bash
gregale env list --app my-api --delivery-status failed
gregale env list --app my-api --key DATABASE_URL --key API_TOKEN
```

## Watch until it is delivered

```bash
gregale env list --app my-api --key DATABASE_URL --follow --interval 5s --timeout 2m
```

It prints the list, then each change. A timeout exits 124.

## Wait for the app to confirm

An app that [reloads secrets without a restart](secrets-reload.md) can
acknowledge the new value. Wait for that in the same command:

```bash
gregale env set --app my-api --from-stdin --restart --wait-for-ack --timeout 2m < secrets.env
```

The command fails if the value changes again during the wait. On a timeout or
restart failure, the saved values stay saved.

## Snapshots never serve an old value

Gregale captures an app's snapshot after it has started with the values
current at that moment. When a secret changes, existing snapshots are
invalidated: the next wake cold-boots with the new values and a fresh snapshot
is captured from it. An app that reads its secrets once at startup needs no
extra code.

## Related

- [Secrets](secrets.md#check-that-a-secret-was-delivered)
- [Reload secrets without a restart](secrets-reload.md)
- [Fail CI when a required secret is missing](secrets-ci-check.md)
