# Restart an app

Restarting replaces an app's running instances without a deploy. There are two
kinds, and they do different things:

| Command | What it does | Configuration afterwards |
|---|---|---|
| `gregale app restart my-api` | parks every live instance, captures a fresh snapshot of it, and wakes one replacement from that snapshot | unchanged: the process memory is kept |
| `gregale app restart my-api --fresh` | discards live instances without keeping their memory, drops cached snapshots, and cold-boots with the latest environment variables and secrets | current |

Changed environment variables and secrets otherwise reach the app on its next
cold wake, unless the app [reloads secrets](secrets-reload.md) itself. A plain
restart restores process memory, so it does not apply them; use `--fresh`.

## Restart to pick up new environment variables and secrets

```bash
gregale app restart my-api --fresh --wait --timeout 5m
```

The command submits one fresh restart and follows it, explaining queued,
running and retrying states, such as waiting for active requests or a quiet
period. It exits nonzero on failure, timeout or an unavailable status, and with
130 if you interrupt it. Interrupting does not cancel the restart; the command
prints how to keep following it. The default timeout is ten minutes and the
default poll interval two seconds (`--poll-interval`).

A finished restart does not mean the app is healthy. Check it afterwards:

```bash
gregale inspect my-api
```

## Follow a restart that is already running

Use the ID the restart printed:

```bash
gregale app restart status my-api --wake-id "$WAKE_ID" --wait --timeout 5m
gregale app restart status my-api --wake-id "$WAKE_ID" --json
```

Status commands never submit another restart. Without `--wait` they read the
status once. `--json` writes the last observed status to stdout; progress and
errors go to stderr. Only fresh restarts can be followed this way; a plain
restart's ID is a wake ID for `gregale app wake-timeline`.

## Restart a whole project

```bash
gregale app restart --project shop --fresh
```

This restarts every app of the project and takes the same flags.

## In the dashboard

Select **view progress** on a restart under Current operations. The page shows
the same status as the CLI, links to logs, instances and current health, and
refreshes every five seconds until the restart finishes or fails.

## Related

- [Apps](apps.md#follow-a-restart)
- [List an app's instances](app-instances.md)
- [Health checks and restarts](health-checks.md)
- [Change environment variables](env.md)
- [Reload secrets without a restart](secrets-reload.md)
