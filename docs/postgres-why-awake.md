# Why is my PostgreSQL database awake?

A scale-to-zero database bills compute while it is up. If it is up more than
your traffic explains, `gregale postgres activity` tells you what started it
and what to change.

```sh
gregale postgres activity orders
gregale postgres activity orders --since 7d
```

`activity` lists the database's compute starts with a likely cause for each,
the time it stayed up per cause, and what to do about the largest ones. When
a setting is the fix, the hint prints it ready to run after `fix:`, for
example:

```text
fix: gregale postgres suspend-timeout set orders 1m
fix: gregale postgres app-wake set orders off
```

`--since` takes a duration such as `24h` or `7d`, or an RFC 3339 time. The
default is 24 hours. Reading `activity` never wakes the database.

## Causes

Each start gets the first cause that matches its timing:

| Cause | Meaning | What to do |
|---|---|---|
| `app_wake` | `app-wake` is on and a bound app woke. | Turn `app-wake` off if many wakes don't query the database. |
| `cron` | A cron of a bound app fired just before. The cron's path is shown. | Run it less often, or skip the database when there is nothing to do. |
| `request` | A request woke a bound app. | Nothing: this is your traffic. |
| `platform` | Gregale booted a bound app, for example to refresh its snapshot after maintenance. | Nothing. |
| `app_start` | A bound app started without a request and connected at once. | Connect lazily, on the first query. |
| `running_app` | A bound app was already running, for example holding pool connections. | Close idle pool connections, or set the pool's idle timeout below the suspend timeout. |
| `external` | None of these: a local client, a BI tool, a monitor, or a copied connection string. | Find the client and stop it polling. |

Causes are best guesses from timing, not billing.

## A cron can keep a database up

A cron every 15 minutes keeps a database with a 2-minute suspend timeout up
about 13% of the time, even when the job does nothing. Run it less often, or
check whether there is work before you connect.

## Data freshness

Starts are recorded from the usage sweep, so the latest can lag by up to an
hour. They are kept for 30 days.

## Weekly email

Gregale emails you once a week about a database that was up 6 hours a day or
more over the last week (Monday to Monday, UTC) when one cause other than
requests started at least half of its starts. The email names the cause and
the fix. Requests and platform boots never trigger it.

## API

`GET /v1/postgres/databases/{id}/activity` returns the same data, with the
fixes as `fix_commands`.

## Related

- [Scale-to-zero settings](postgres-scale-to-zero.md)
- [Usage, limits and overage](postgres-usage-limits.md)
