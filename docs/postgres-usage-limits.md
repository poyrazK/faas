# Managed PostgreSQL usage, limits and overage

Each plan includes a monthly amount of PostgreSQL compute, pooled storage,
restore history and egress. This page explains what happens when you reach
each one, and what overage costs if you turn it on.

## See your usage

```sh
gregale postgres usage
```

`usage` shows this month's compute, storage, restore history and egress, how
many databases you have against your plan's limit, and the compute of each
database with its starts and time awake over the last 30 days. It can trail
the databases by up to two hours.

## What each plan includes

| Plan | Databases | Pooled storage | Compute per month | Included restore history |
|---|---:|---:|---:|---:|
| Hobby | 1 | 1 GiB | 25 CU-hours | 1 GiB |
| Pro | 3 | 5 GiB | 75 CU-hours | 5 GiB |
| Scale | 10 | 20 GiB | 200 CU-hours | 20 GiB |

Each database also has its own 500 GB (10^9 bytes) monthly egress allowance.

## Compute

- `compute_cap_state` turns `warning` at 80% of the month's allowance.
- At the allowance, your databases are suspended until the 1st of next month
  or an upgrade, unless compute overage is on. A suspended database keeps its
  data.
- With compute overage on, databases keep running up to twice the allowance,
  and the excess is billed at $0.2331 per CU-hour.

```sh
gregale postgres overage
gregale postgres overage on
gregale postgres overage off
```

Overage is off by default on Hobby and Pro, and on by default on Scale.
Turning it off on Scale is kept.

## Storage

- At the pooled storage limit, writes that would grow a database fail.
  Reads, deletes and `VACUUM` keep working, and nothing is suspended or
  deleted.
- With overage on, the limit is twice the pool, and storage past the pool,
  averaged over the month, is billed at $0.50 per GiB-month.

## Restore history and snapshots

Restore history is what point-in-time restore keeps. It grows with how much
your databases write, not with their size: rewriting 1 GiB a day keeps about
7 GiB with the 7-day window.

- History and snapshots use the included amount first. It equals your
  storage pool. `usage` reports them as `history_byte_seconds`,
  `snapshot_byte_seconds` and `included_history_bytes`.
- With overage on, what passes it, averaged over the month, is billed at
  $0.21 per GB-month for restore history and $0.0945 per GB-month for
  snapshots. A month that billed it keeps the charge if you turn overage off
  later.
- With overage off, history is bounded instead of billed. Once this month's
  history and snapshots pass twice the included amount, `usage` shows
  `history_state: limited`, and your databases keep only the last 24 hours
  of history until the 1st of next month or until you turn overage on
  (`gregale postgres overage set on`). The account is emailed the first time
  that happens in a month.
  Restoring to a point older than 24 hours is refused while limited, and
  history dropped then does not come back. Writes, reads and data are not
  affected.

## Egress

- Each database has its own 500 GB monthly egress allowance, separate from
  your apps' allowance. Data a database sends your app counts as database
  egress. `usage` shows the allowance as `egress_allowance_bytes` and what
  all your databases sent as `egress_bytes`.
- `egress_state` follows the database that sent the most: `warning` at 80%
  and `held` at 100%. That database then refuses connections until the 1st
  of next month. Your other databases and apps keep running, and you get one
  email that month.
- A restore or branch of a database shares its source's 500 GB.
- With egress overage on (`gregale billing egress-overage`), egress past each
  database's allowance is billed at $0.105 per GB, `egress_state` shows
  `overage`, and a database is held only at twice its allowance.

## Spend cap

Database overage counts toward your [spend cap](billing.md#spend-cap) and is
billed only up to it. At the cap your databases are held with
`hold: compute_ceiling`.

## Held databases

When Gregale stops a database that is still `ready`, `get` and `list` say why
in `hold`:

| Hold | Why |
|---|---|
| `compute_ceiling` | The compute allowance, or the spend cap, is reached. |
| `egress` | The database's egress allowance is reached. |
| `inactive` | The account is suspended. |
| `plan_excess` | The plan no longer includes the database. |

A held database keeps its data.

## Lower your usage

- Shorten the suspend timeout, or turn `app-wake` off; see
  [Scale-to-zero settings](postgres-scale-to-zero.md).
- Find what keeps a database awake with
  [`gregale postgres activity`](postgres-why-awake.md).
- Delete branches and restored copies you no longer need. Until a deleted
  database is purged it still counts toward your database limit; see
  [Delete, recover and purge](postgres-delete-recover.md).
