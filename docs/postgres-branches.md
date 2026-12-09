# Branch a managed PostgreSQL database

A branch is a copy of your database made in seconds: a new database that
shares its source's storage until it is written to. Use one to test a
migration, a destructive job or a bug fix against real data, then throw it
away.

## Create a branch

```sh
gregale postgres branch orders orders-pr-42 --ttl 2h
gregale postgres branch list orders
```

```text
NAME           STATE         FROM                             EXPIRES
orders-pr-42   provisioning  2026-12-09T19:48:16.466234Z      2026-12-09T21:48:18.466859Z
```

The branch moves to `ready` within a minute or two.

- `--from live` (the default) takes the latest point, a couple of seconds
  before the request. `--from 2026-11-06T09:00:00Z` branches from any time
  in the source's restore window.
- `--ttl` purges the branch that long after it is created: `5m` to `30d`,
  for example `90m`, `2h` or `7d`. `get` and `list` show it as `expires_at`.
- A branch's name is a database name, unique in your account. Include the
  source in it, for example `orders-pr-42`.

## Use it from an app

Attach the branch like any database, under the key your app reads:

```sh
gregale postgres attach orders-pr-42 my-api-pr-42 --env DATABASE_URL
gregale postgres attach orders-pr-42 my-api-pr-42 --access migration --env MIGRATION_DATABASE_URL
```

Deploy the branch of your code to that app, let its release task run the
migration, and test. The source database and the apps bound to it are never
changed.

## Delete it

```sh
gregale postgres branch delete orders orders-pr-42 --yes
```

`branch delete` purges the branch at once and refuses a database that is
not a branch of the one you name. At its TTL a branch's bindings are removed
and it is purged too. There is no undo window for a branch.

## Limits and billing

- A branch with a TTL of 7 days or less does not count toward your plan's
  database limit. Each plan includes some short-lived branches at once:
  Hobby 2, Pro 5, Scale 20. Past that, creating one is refused with
  `managed_postgres_branch_limit`; delete a branch or wait for one to
  expire.
- A branch with a longer TTL, or none, is an ordinary restore: it counts
  toward your database limit.
- A branch's compute, and the data written to it, count toward your plan's
  usage like any database. A branch shares its source's 500 GB monthly
  egress allowance.
- A branch that has branches of its own is kept until they are gone. A
  source you delete while it has branches is kept until they are gone.

## Branches in the API

A restore without `point_in_time` is a branch from the latest point, and
`ttl_seconds` sets its expiry.

## Related

- [Run database migrations on deploy](postgres-migrations.md)
- [Restore to a point in time](postgres-point-in-time-restore.md)
- [Run restore drills](postgres-restore-drills.md): each drill uses one
  short-lived branch slot
