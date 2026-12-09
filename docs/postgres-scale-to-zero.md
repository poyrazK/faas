# Scale-to-zero settings for managed PostgreSQL

A managed PostgreSQL database stops its compute when it is idle and starts
again on the next connection. You pay for compute only while it is up. Two
settings tune the trade-off between cost and cold starts.

## Suspend timeout

The suspend timeout is how long a database stays up with no activity before
it stops. The default is 2 minutes. Choose from 1 minute to 1 hour:

```sh
gregale postgres suspend-timeout set orders 5m
```

```text
orders: suspends after 5m0s idle; each wake bills at least that much compute
  Saved, not applied yet: the database's compute takes it the next time it is suspended (usually within minutes of going idle).
```

Go back to the default with:

```sh
gregale postgres suspend-timeout set orders default
```

- Every wake bills at least one suspend timeout of compute. A shorter
  timeout costs less; a longer one avoids more cold starts.
- A suspended database takes the new value at once. A running one takes it
  the next time it suspends, without dropping connections.
- `get` shows the current value as `suspend_timeout`.

## Start the database with your app

A suspended database normally starts on your app's first query, so the first
request after idle waits for the app's wake and then the database's, a few
hundred milliseconds more. With `app-wake` on, the database starts as soon as
an app bound to it starts waking, so the two overlap:

```sh
gregale postgres app-wake set orders on
gregale postgres app-wake set orders off
```

- It is off by default. `get` shows it as `wake_with_app`.
- Every app wake starts the database, including wakes that never query it: a
  health check, a static page, a cron. Each start bills at least one suspend
  timeout of compute.
- A database is started this way at most once a minute.

Turn it on when most of your app's requests query the database. Leave it off
when many don't.

## Pick values

| Traffic | Suggestion |
|---|---|
| A few requests a day, every one queries the database | `app-wake on`, suspend timeout 1m |
| Bursts with quiet gaps of a few minutes | Default 2m, or 5m to avoid a cold start between bursts |
| Many requests that never touch the database (static pages, health checks) | `app-wake off` |
| A cron every few minutes | See [Why is my database awake](postgres-why-awake.md) |

## Check the effect

```sh
gregale postgres activity orders --since 7d
gregale postgres usage
```

`activity` shows each start, its likely cause and how long the database
stayed up. When a setting is the fix, it prints the command. See
[Why is my database awake](postgres-why-awake.md) and
[Usage, limits and overage](postgres-usage-limits.md).

Always-on compute is not part of the Hobby, Pro and Scale plans.
