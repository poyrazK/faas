# Branch a managed PostgreSQL database

Need to try a risky migration on production-shaped data without touching
production? Make a branch. It is a full, writable database that starts as an
exact copy of another one and costs almost no storage until you change it,
because it reads the source's pages until it writes its own.

## When to branch, and when to restore

| You want to | Use |
|---|---|
| Try a migration, an import or a cleanup script, then throw the result away | A branch with a short TTL |
| Give each pull request its own database for an hour or a day | A branch per pull request |
| Look at the data as it was before a mistake | A [restore](postgres-point-in-time-restore.md) without `--switch` |
| Put an app back on the data from before a mistake | [Restore and switch](postgres-restore-and-switch.md) |

## Make one

```sh
gregale postgres branch orders orders-try --ttl 2h
gregale postgres branch list orders
```

```text
NAME         STATE         FROM                             EXPIRES
orders-try   provisioning  2026-12-09T19:48:16.466234Z      2026-12-09T21:48:18.466859Z
```

It is usually `ready` a minute or two later.

What you can choose:

- **The moment it copies.** By default it is the source as it was a few
  seconds before your command. Pass `--from` with an RFC 3339 time to copy
  an earlier moment, as long as it is inside the source's restore window.
- **How long it lives.** `--ttl` takes a duration between `5m` and `30d`,
  such as `45m`, `6h` or `3d`. When it runs out, Gregale removes the
  branch's app bindings and deletes it for good, with no 7-day undo.
  `expires_at` in `get` and `list` shows when.
- **Its name.** A branch is a database, so its name must be unused in your
  account. Pick one that says what the branch is for, such as `orders-try`
  or `pr-42`.

## Try a migration on it

1. Bind the branch to a staging or preview app, with a normal key for the
   app and a migration key for its release task:

   ```sh
   gregale postgres attach orders-try my-api-staging --env DATABASE_URL
   gregale postgres attach orders-try my-api-staging --access migration --env MIGRATION_DATABASE_URL
   ```

2. Deploy the branch of your code that holds the migration to that app. Its
   release task runs the migration against the copy.
3. Check the result: run your tests, compare row counts, time the slow
   statements.
4. Throw the branch away, or let its TTL do it:

   ```sh
   gregale postgres branch delete orders orders-try --yes
   ```

Nothing in this touches `orders` or the apps bound to it.

## One branch per pull request

In CI, name the branch after the pull request, give it a TTL longer than
the review usually takes so a forgotten branch still goes away, and bind it
to the pull request's preview app:

```sh
gregale postgres branch orders pr-42 --ttl 1d
gregale postgres attach pr-42 my-api-pr-42 --env DATABASE_URL
```

Delete it when the pull request closes. If the branch already exists because
the job ran before, the name is taken: reuse it, or delete and recreate it
for fresh data.

## How many you can have

Short-lived branches, with a TTL of 7 days or less, sit outside your plan's
database limit, up to a per-plan number at the same time:

| Plan | Short-lived branches at once |
|---|---:|
| Hobby | 2 |
| Pro | 5 |
| Scale | 20 |

The next one is refused with `managed_postgres_branch_limit` until you delete
one or one expires. [Restore drills](postgres-restore-drills.md) use the same
slots while they run.

A branch with no TTL, or one longer than 7 days, is treated like any restored
database: it counts toward the database limit.

## What a branch costs

The compute a branch uses while it is awake, and the data you write to it,
are billed like any database. Its egress comes out of its source's 500 GB
monthly allowance.

## Deleting the source first

You can delete a database that has branches. Gregale keeps it, and its name,
until its last branch is gone. The same holds for a branch that has branches
of its own.

## From the API

A restore request without `point_in_time` makes a branch from the latest
point. `ttl_seconds` sets when it expires.

## Related

- [Run database migrations on deploy](postgres-migrations.md)
- [Restore to a point in time](postgres-point-in-time-restore.md)
- [Managed PostgreSQL overview](postgres.md)
