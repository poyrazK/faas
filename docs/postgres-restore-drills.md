# Run PostgreSQL restore drills

A backup you have never restored is a hope. A restore drill restores a
temporary copy of your database, runs a read-only SQL check on it, and
deletes the copy. The source and its apps are not touched.

## Plan a drill

```sh
gregale postgres drill plan orders --expect-table public.orders --json
```

The plan reports:
- whether a drill can start now (`status`: `ready`, `blocked` or `unknown`);
- the restore point it suggests, when the provider reports its restore
  bounds;
- how many short-lived branch slots are in use, since each drill uses one.

A `ready` plan includes `command_args` to start the drill. A `blocked` or
`unknown` plan includes a `code` and a `next_action`. Planning leaves the
database asleep.

## Run a drill

```sh
gregale postgres drill run orders --point-in-time 2026-12-09T09:00:00Z \
  --expect-table public.orders --wait --json
```

- Without `--expect-table`, the check verifies that the copy accepts SQL.
  With it, the check also reads the named table, which passes even when the
  table is empty. Use an unquoted `schema.table`.
- `--wait` exits 0 when the check passed and cleanup finished.
- Pass your own UUID with `--run-id`, and reuse it with the same point and
  table if a start request times out: the retry returns the existing run.

```text
Restore drill check for orders — passed (restore_drill_fresh)
  The latest restore drill passed its SQL check within the requested age limit. Maximum check age 168h0m0s.
  Latest attempt 2131f340-034c-4915-a451-171e418b0976 — passed (complete) — restore_drill_sql_check_passed
  Restore point 2026-12-09T19:47:40Z
  SQL check age 33s
```

## Follow a drill

```sh
gregale postgres drill status orders RUN_ID --json
gregale postgres drill list orders --json
```

- `step: cleanup` means the result is recorded and the copy is being
  removed. `step: complete` means the run is finished.
- A passing run records `checked_at` and `time_to_check_ms`.
- `drill list` returns every retained attempt, newest first, including
  failed ones. `matches_current_source` tells you whether a run applies to
  the database's current data. Page with `--cursor`.
- `gregale postgres get orders` and `doctor` show the latest attempt and the
  last passing check.

## Gate CI on a fresh drill

```sh
gregale postgres drill check orders --max-age 7d --json
```

The command exits 0 when the latest drill for the current data passed its
SQL check within the age limit, and 1 otherwise. A newer failed or running
drill blocks the gate even when an older one passed. The result codes are:

| Code | Meaning |
|---|---|
| `restore_drill_fresh` | The latest drill passed within the limit. |
| `restore_drill_evidence_missing` | No drill has run for the current data. |
| `restore_drill_evidence_stale` | The last pass is older than the limit. |
| `restore_drill_pending` | A newer drill is still running. |
| `restore_drill_failed` | The latest drill failed. |
| `restore_drill_evidence_unavailable` | The evidence could not be read. |

## Cost and limits

- A drill copy uses one short-lived branch slot (Hobby 2, Pro 5, Scale 20)
  and ordinary branch usage billing, with a two-hour expiry as a cleanup
  backstop.
- You can queue up to your short-lived branch allowance in drills. When the
  queue is full, wait for cleanup.
- Planning and reading need `postgres:read`. Starting a drill needs
  `postgres:manage`.

## Run them on a schedule

See [Monitor PostgreSQL recovery](postgres-recovery-monitoring.md) for
scheduled drills, alert emails and a fleet-wide report.
[Schedule PostgreSQL restore drills with row checks and release policies](postgres-restore-drill-schedules.md)
covers row checks, schedule changes and a CI gate for every database a
release requires. To prove your app recovers on a restored copy, see
[Rehearse app recovery from a PostgreSQL restore](postgres-recovery-rehearsals.md).
