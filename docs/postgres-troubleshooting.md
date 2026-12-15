# Troubleshoot managed PostgreSQL

Start with doctor. It checks the database, the credential and the latest
release without waking the database:

```sh
gregale postgres doctor orders --app my-api
```

Then find your error below.

## `permission denied for schema public`

The app's `read_write` login cannot `CREATE`, `ALTER` or `DROP`. Run
migrations as a release task with a `migration` binding:

```sh
gregale postgres attach orders my-api --access migration --env MIGRATION_DATABASE_URL
```

See [Run database migrations on deploy](postgres-migrations.md).

## `permission denied to create temporary tables`

A `read_write` login cannot create temporary tables. Use a real table, or do
the work in the release task with the `migration` login.

## A `SET`, `LISTEN` or advisory lock stops working under load

The app's URL goes through a transaction-mode pooler, where session state
does not last past a transaction. Use `SET LOCAL`, transaction-level
advisory locks and driver prepared statements. See
[Connection pooling](postgres-connection-pooling.md).

## `too many connections for role`

A `session` login allows at most 42 connections across every instance of the
app. Shrink the pool of the code that uses it, and send ordinary queries
through the pooled `read_write` binding.

## `403 managed_postgres_not_in_plan`

The Free plan includes no managed PostgreSQL. Upgrade to Hobby or above.

## `managed_postgres_branch_limit`

All your short-lived branch slots are in use (Hobby 2, Pro 5, Scale 20),
including drills that are still cleaning up. Delete a branch or wait for one
to expire:

```sh
gregale postgres branch list orders
gregale postgres branch delete orders orders-pr-42 --yes
```

## `403 managed_postgres_restore_slot_in_use`

A restored copy already holds the one slot past your database limit. Purge
the copy, or another database, then restore again. See
[Restore to a point in time](postgres-point-in-time-restore.md#the-copy-and-your-plans-database-limit).

## `409` when creating a database

The name is taken, possibly by a database that is deleted but not purged.
Recover it, purge it, or pick another name:

```sh
gregale postgres list
gregale postgres delete orders --purge --yes
```

## `the database still has bindings; delete them first`

A database with attached apps cannot be deleted. Remove the bindings first:

```sh
gregale postgres bindings list orders
gregale postgres bindings delete BINDING_ID
```

## The database refuses connections

Check `hold` in `gregale postgres get orders`:

| Hold | Fix |
|---|---|
| `compute_ceiling` | The month's compute is used up. Turn compute overage on, upgrade, or wait for the 1st. |
| `egress` | The database's 500 GB egress allowance is used up. Turn egress overage on or wait for the 1st. |
| `plan_excess` | Your plan no longer includes the database. Upgrade, delete another database, or resize it to an included class. |
| `inactive` | The account is suspended. |

See [Usage, limits and overage](postgres-usage-limits.md).

## Writes fail but reads work

The pooled storage is full. Reads, deletes and `VACUUM` still work. Delete
data, upgrade, or turn overage on.

## A restore to an older point is refused

Your databases may be limited to 24 hours of history this month
(`history_state: limited` in `gregale postgres usage`). Pick a point inside
the reported restore range, or turn overage on to keep the full window from
then on.

## The first request after idle is slow

The app and the database both start from zero. Turn on `app-wake` so the
database starts while the app wakes, or raise the suspend timeout. See
[Scale-to-zero settings](postgres-scale-to-zero.md).

## The database is awake more than expected

```sh
gregale postgres activity orders --since 7d
```

See [Why is my database awake](postgres-why-awake.md).

## A command reports an error but the change happened

If `branch`, `restore` or `delete` reports an error, check before you retry:
the operation may already be in progress.

```sh
gregale postgres branch list orders
gregale postgres get orders
```

## A different PostgreSQL version than expected

Pin the version when you create a database: `--postgres-major 17` on the
command line, or `postgres_major: 17` under `create` in `gregale.yaml`.
`gregale postgres get` shows `postgres_major`.
