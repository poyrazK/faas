# Undo a bad migration: roll back the app and its database

A rollback restores code, never the database. When a release's migration went
wrong, roll back the code and restore its managed PostgreSQL database in one
step with `--restore-databases`.

## When a plain rollback is enough

Rolling back to the release that was serving when the migration ran needs
nothing extra: that code already ran against the migrated schema.

Rolling back further is different. If a release command ran after the target
last served, the rollback is refused with `rollback_crosses_release`:

```text
This rollback crosses release commands that ran after its target last served:
  v42  succeeded  started 2026-10-15T10:02:13Z
A rollback does not undo them; the target would run against their changes.
To undo database changes first, restore each database to a new one and attach it:
  gregale postgres restore 4b1e… --name orders-before-v42 --point-in-time 2026-10-15T10:02:13Z
Pass --acknowledge-releases to roll back anyway.
```

A failed release counts too: it may have committed part of its changes. You
then have three choices:

- **Ship a fix forward** with a new deploy.
- **Roll back the code only** with `--acknowledge-releases`, when the old code
  works with the new schema. At a terminal you type the app's slug to confirm.
- **Roll back the code and the database** with `--restore-databases`, below.

## Roll back with the database

```bash
gregale rollback my-api --to v41 --restore-databases
```

```text
This rollback undoes the release commands that ran since its target's schema:
  v42  succeeded  started 2026-10-23T12:03:10Z
orders is restored to 2026-10-23T12:03:10Z as a new database; writes to orders after that moment stay only in orders.
my-api stops serving while it switches (usually under a minute, then a cold start).
Type my-api to continue: my-api
restoring orders to 2026-10-23T12:03:10Z as orders-before-v42
staging and verifying credentials for orders-before-v42
fencing my-api; it stops serving until the switch ends
draining my-api: 3 retired, 1 parked, 0 pending
switching my-api to v41 and orders-before-v42
resuming my-api on v41
✓ Rolled back to v41 on orders-before-v42. orders keeps every write and is no longer bound to my-api; delete it when you no longer need it.
```

The database is the one the app's release commands migrate (attached with
`--access migration`). It is restored as a new database named
`<name>-before-v<revision>`, to the start of the earliest release the rollback
undoes. That includes the release that replaced the target, so rolling back
to the previous release undoes that release's migration.

The app keeps serving its current release until the copy is ready and its
credentials are verified. Then Gregale stops the app, moves its bindings to
the copy under the same variable names, and makes the target live. The first
request cold-boots it.

## What to expect

- **Writes after the restore point are not copied.** The original database
  keeps them, unchanged, so you can compare or copy rows by hand.
- **The app is unavailable** from the moment it stops until the first request
  after the switch is served, usually under a minute plus a cold start.
- **One database per switch.** When the release commands can migrate more
  than one managed database, restore them with `gregale postgres restore` and
  roll back with `--acknowledge-releases`.
- **The restore point must be inside the database's restore window**,
  otherwise the request is refused before anything changes.
- **The copy must fit in your plan's database limit**, or the rollback is
  refused with `managed_postgres_quota_exceeded` (403).
- **An account runs at most three switches at once.** A fourth is refused
  with `database_switches_active` (429).

## Follow or cancel the switch

```bash
gregale rollback switches my-api
gregale release rollback status my-api <switch-id> --wait
gregale release rollback status my-api <switch-id> --cancel
```

Until the app moves to the copy, any failure or a cancel unwinds the switch,
and the app keeps serving its current release on the original database.

## After the switch

The original database is no longer bound to the app. Delete it with
`gregale postgres delete` once you no longer need its rows.

Rolling back to a release whose migration the switch undid is refused with
`rollback_target_database_restored`; deploy that code again so its release
command runs.

The API is `"restore_databases": true` with `"acknowledge_releases": true` on
`POST /v1/apps/{slug}/rollback`. It needs the `postgres:manage` scope and a
verified email.

## Related

- [Restore and switch an app](postgres-restore-and-switch.md), when the code
  is fine and the data is not
- [Run database migrations on deploy](postgres-migrations.md)
- [Roll back to an earlier revision](rollback-to-revision.md)
- [Rollbacks that restore the database](releases.md#rollbacks-that-restore-the-database)
