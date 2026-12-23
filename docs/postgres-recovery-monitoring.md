# Monitor PostgreSQL recovery

Schedule restore drills, get an email when recovery evidence goes stale, and
see which databases need attention, so a restore is proven before you need
one.

## Schedule drills

```sh
gregale postgres drill schedule set orders --every 24h --expect-table public.orders
gregale postgres drill schedule status orders --json
gregale postgres drill schedule disable orders
```

- One schedule per database, with a fixed cadence from `1h` to `30d`.
- The first drill is due one cadence after you set it. Repeating the same
  settings keeps that time; changing the cadence or the table starts a new
  one.
- Gregale picks a recent point inside the restore bounds or the retention
  policy. A late run catches up with one drill, then moves to the next slot.
- Each drill uses one short-lived branch slot and ordinary branch billing,
  like a [manual drill](postgres-restore-drills.md).
- When a scheduled drill cannot start, `status` reports a reason code, a
  next action and when Gregale will retry.
- Disabling stops new drills. A drill already admitted finishes its cleanup.

`status --json` includes `next_due_at`, `last_run_id` and `last_success`,
the latest passing check from a manual or scheduled drill.
To add row checks or change an active schedule, see
[Schedule PostgreSQL restore drills with row checks and release policies](postgres-restore-drill-schedules.md).

## Get an email when recovery needs attention

```sh
gregale postgres recovery alerts set orders --max-age 7d --blocked-for 30m
gregale postgres recovery alerts status orders --json
gregale postgres recovery alerts disable orders
```

Gregale emails the account's verified owner when:
- the latest drill fails;
- the last passing drill is older than `--max-age` (default 7 days);
- a scheduled drill stays blocked longer than `--blocked-for` (default 30
  minutes).

A database with no passing drill yet gets the `--max-age` window from the
moment you turn alerts on. A passing drill resolves failure and stale
alerts; a schedule that clears its blocker resolves the blocker alert.
Alert history keeps up to ten entries per database, and resolved ones for
30 days.

## Read one database's recovery status

```sh
gregale postgres recovery status orders --max-age 24h --json
```

The brief combines the latest drill, the last passing check, the schedule
and recent alerts. When something needs attention, `action` holds a stable
code, the run ID when it concerns a drill, and `command_args` for a
read-only follow-up. The command exits 0 whenever it reads the status, even
when action is needed.

## Review every database

```sh
gregale postgres recovery status
gregale --org commerce postgres recovery status --max-age 24h --json
```

The report lists the databases your credential can read, with those that
need attention first, against a seven-day freshness limit by default.
Databases scheduled for deletion show `not_applicable`. Omit `--org` for
your personal databases.

## The dashboard

The **Recovery inbox** on the dashboard's PostgreSQL page shows the same
evidence: databases that need attention first, the last passing check, the
next scheduled drill and recent alert delivery. Select a database to see its
recovery brief and copy the suggested command. For an organization's
databases, open **Organizations**, select the organization, and choose
**PostgreSQL recovery inbox**.

## Gate releases in CI

```sh
gregale postgres drill check orders --max-age 7d
```

It exits 1 unless the latest drill for the current data passed within the
limit. Run it as a CI step before a release that changes the schema. See
[Run restore drills](postgres-restore-drills.md#gate-ci-on-a-fresh-drill). To
gate a release on every database it requires, use a
[reviewed policy](postgres-restore-drill-schedules.md#check-every-database-required-by-a-release).

## Permissions

Reading schedules, alerts and status needs `postgres:read`. Setting or
disabling a schedule or alerts needs `postgres:manage`.
