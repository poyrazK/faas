# Undo bad data: restore and switch an app

When bad data, not bad code, is the problem (a mistaken `DELETE`, a broken
import, a job that ran twice), `gregale postgres restore --switch` restores
the database to a moment before it happened and moves your app to the copy in
one step. The app's code does not change, and nothing is lost: the original
database keeps every write.

## Run it

```sh
gregale postgres restore orders --name orders-0900 --point-in-time 2026-10-30T09:00:00Z --switch my-api
```

```text
orders is restored to 2026-10-30T09:00:00Z as a new database, orders-0900, and my-api moves to it; its code does not change.
Writes to orders after that moment stay only in orders, which keeps every write and is no longer bound to my-api.
my-api stops serving while it switches (usually under a minute, then a cold start).
Type "my-api" to confirm: my-api
restoring orders to 2026-10-30T09:00:00Z as orders-0900
staging and verifying credentials for orders-0900
fencing my-api; it stops serving until the switch ends
draining my-api: 2 retired, 1 parked, 0 pending
switching my-api to orders-0900
resuming my-api on v42
✓ Switched my-api to orders-0900. orders keeps every write and is no longer bound to my-api; delete it when you no longer need it.
```

## What happens

1. Gregale restores `orders` to the point you picked, as `orders-0900`.
2. It stages and verifies credentials for the copy.
3. It fences the app: the app stops serving.
4. It drains running instances and tasks.
5. It moves every binding the app has to `orders` in the scope to the copy,
   in one transaction.
6. It resumes the app on the same release.

Until the bindings move, a failure unwinds the switch and the app keeps
serving on `orders`. You can also cancel it then:

```sh
gregale rollback switches my-api
gregale release rollback status my-api SWITCH_ID --cancel
```

## What to expect

- **Data:** the copy holds exactly what `orders` held at the restore point.
  Writes after it are not copied; `orders` keeps them, so you can compare or
  copy rows back by hand.
- **Downtime:** from the fence until the first request after the switch,
  usually under a minute plus a cold start.
- **Time limits:** the restore has 1 hour, instances have 2 minutes to settle
  after the fence, and the drain has 10 minutes. A step that runs over fails
  the switch, and the app resumes on `orders`.
- **One app per switch.** Other apps bound to `orders` stay on it.
- **Room:** the copy becomes the app's database, so it must fit inside your
  plan's database limit. It cannot use the one restore slot past the limit.

## Options

- `--env SCOPE` picks the scope whose bindings move. It defaults to
  `default`.
- `--yes` skips the prompt. Scripts and `--json` need it.
- `--no-wait` returns once the switch starts.

## After the switch

The original database stays, unbound from the app. Copy any rows you need
from it, then delete it:

```sh
gregale postgres delete orders
```

The delete can be undone for 7 days. See
[Delete, recover and purge](postgres-delete-recover.md).

## Which recovery to use

| Situation | Recovery |
|---|---|
| Bad data or a mistaken write | `gregale postgres restore --switch` |
| A bad migration | `gregale rollback --restore-databases`; see [Rollbacks that restore the database](releases.md#rollbacks-that-restore-the-database) |
| A database deleted by mistake | `gregale postgres recover`, within 7 days |
| You only want to look at old data | `gregale postgres restore` without `--switch`; see [Restore to a point in time](postgres-point-in-time-restore.md) |

The API is `POST /v1/apps/{slug}/database-switches` with `database_id`,
`name`, `point_in_time` and an optional `scope`. It needs the
`postgres:manage` scope and a verified email.
