# Restore a PostgreSQL database to a point in time

Every managed PostgreSQL database keeps seven days of restore history. A
restore creates a new database from any moment in that window. The source
database and the apps bound to it are not changed.

## Restore

```sh
gregale postgres restore orders --name orders-before-import --point-in-time 2026-10-30T09:00:00Z
gregale postgres get orders-before-import
```

- `--point-in-time` is an RFC 3339 timestamp, in UTC or with an offset.
- `--name` names the new database. Names are unique in your account.
- The copy holds exactly what the source held at that moment. Writes after
  it stay only in the source.

To read the copy from an app, attach it under its own key:

```sh
gregale postgres attach orders-before-import my-api --env RESTORED_DATABASE_URL
```

To move an app onto the copy instead, use
[Restore and switch an app](postgres-restore-and-switch.md).

## Pick a point you can restore to

```sh
gregale postgres get orders
gregale postgres get orders --json
```

`get` and `doctor` show restore readiness. In JSON it is the
`restore_readiness` object:

| Result | Meaning |
|---|---|
| A confirmed range | The provider reports the oldest recoverable point. Pick a time inside `restore_readiness.range`. |
| `restore_history_bounds_unverified` | The provider reports its retention policy but not the oldest point. Readiness is `unknown`; a [restore drill](postgres-restore-drills.md) can verify a point inside the policy. |
| `restore_history_limited` | A shorter, 24-hour history applies this month; see [Usage, limits and overage](postgres-usage-limits.md). |
| `restore_history_shorter_than_policy` | The recoverable history starts later than the policy allows. |
| `restore_window_unknown` | The policy could not be read. The older `restore_range` field may still show the configured bounds; rely on `restore_readiness.range` for confirmed ones. |

The earliest point is never before the database was created, nor older than
the current retention window. Raising the retention later does not bring back
history that was already dropped. Reading readiness leaves a sleeping
database asleep.

### Has a restore of this database been verified?

`get` and `doctor` also show `latest_restore_verification`:

- `verified`: Gregale has checked a restore of the current data. It shows the
  restore point, when the check was recorded, and the copy's database ID and
  state. A copy cleaned up since then shows `deleted`.
- `no_evidence`: no verified restore is recorded for the current data.
- `unknown`: the history could not be read.

A verification proves the restore worked, not that your rows are right. To
check the data itself, query the copy, or run a drill with `--expect-table`.

## Prove a restore works

A restore drill restores a temporary copy, runs a read-only SQL check on it
and cleans up, so you know a restore works before you need one:

```sh
gregale postgres drill run orders --point-in-time 2026-10-30T09:00:00Z --expect-table public.orders --wait
```

See [Run restore drills](postgres-restore-drills.md).

## The copy and your plan's database limit

The restored database counts toward your plan's database limit. When you are
at the limit, one restore may still go one database past it, on every plan:

- The copy shows `restore_slot_until`, 7 days out, in `get` and `list`.
- Delete or purge another database, or upgrade, before then and the copy
  becomes an ordinary database.
- Otherwise the copy's delete is scheduled at `restore_slot_until`, with the
  usual 7-day undo. Its bindings are removed first; the source is never
  touched. You get an email 48 hours before.
- A second restore past the limit while a copy holds the slot returns
  `403 managed_postgres_restore_slot_in_use`. Purge the copy to restore
  again.

A [rollback that restores the database](releases.md#rollbacks-that-restore-the-database)
never uses this slot: its copy becomes the app's database, so it has to fit
inside your limit.

### Replace a database with its copy on a one-database plan

On Hobby, the plan's single database plus the slot is enough to swap a
database for an earlier copy of itself:

1. Restore the source as a new database.
2. Point your app at the copy, or use
   [restore and switch](postgres-restore-and-switch.md), which does both.
3. Delete the source. A normal delete is enough.

Once the source's delete is scheduled, the copy becomes an ordinary database
and keeps its bindings after `restore_slot_until`. The source keeps its 7-day
undo, but recovering it needs room under your limit again. A purged source
stays, with its name and storage, until the copy is deleted.

## Deleting the source

A source you delete while a database restored from it exists is kept until
that copy is gone. See [Delete, recover and purge](postgres-delete-recover.md).

## Related

- [Branch a database](postgres-branches.md): a restore from the latest point,
  with an expiry
- [Managed PostgreSQL reference](postgres.md#restore-to-a-point-in-time)
