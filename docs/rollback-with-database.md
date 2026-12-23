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
Roll back <current-id> to <target-id> and switch to orders-before-v42.
The restored copy excludes changes from these release commands
  v42  succeeded  started 2026-10-23T12:03:10.5Z
  v43  succeeded  started 2026-10-23T13:03:10.5Z
The restore point for orders is 2026-10-23T12:03:10Z. Later writes stay only in orders.
my-api stops serving while it switches (usually under a minute, then a cold start).
Type "my-api" to confirm: my-api
restoring orders to 2026-10-23T12:03:10Z as orders-before-v42
staging and verifying credentials for orders-before-v42
fencing my-api until the new bindings are ready
draining my-api: 3 retired, 1 parked, 0 pending
switching my-api to v41 and orders-before-v42
resuming my-api on v41
checking production HTTP health for my-api on v41
completed
✓ Verified production HTTP health on v41.
✓ Rolled back to v41 on orders-before-v42. orders keeps every write and is no longer bound to my-api; delete it when you no longer need it.
```

The database is the one the app's release commands migrate (attached with
`--access migration`). Gregale looks for a copy named
`<name>-before-v<revision>`, at the last whole second before the earliest
affected release command. In this example, v42 migrated the database while
v41 was still serving. Restoring v41 from v43 excludes both migrations.

Gregale normally creates a new database. If a ready, permanent copy already
matches the source and point and has no app bindings, Gregale can reuse it.
Check its contents before approval. Someone may have written to it since
the restore. A different
database with the same name blocks the switch.

The app keeps serving its current release until the copy is ready and its
credentials are verified. Then Gregale stops the app, moves its bindings to
the copy under the same variable names, and makes the target live. The first
request cold-boots it.

## Review the plan before approval

The CLI checks that the plan you confirm by typing the app name still
matches the current plan. It stops if the server cannot provide a review hash.

For scripts, first request a read-only preview. This command checks both
paths and exits nonzero if the database restore cannot be planned.

```bash
gregale rollback check my-api --to v41 --expected-current v43 --restore-databases --json
```

Review `database.restore` before approving a switch.

- For a new copy, `restore_readiness.range` gives the earliest recoverable
  time (inclusive) and the observation time (exclusive). A shorter provider
  history can still cover your point. The check uses both the provider's
  retention policy and its reported oldest recoverable time.
- `databases_used` and `database_limit` show current capacity. A
  `reused_database_id` identifies an existing copy that needs no new
  capacity or fresh provider history.
- `latest_drill_status` and `last_successful_drill_at` describe past checks
  of this source when available. They do not prove this particular restore
  will work. Running the preview never starts a drill.

If provider history or capacity cannot be verified for a new copy, the CLI
reports `unavailable` and omits the approval hash. An explicit switch can
still be attempted when history is unknown. The interactive prompt warns
you in that case. Known retention violations block the switch.

To see the release diff alongside the same plan, run

```bash
gregale release diff v43 --app my-api --against v41 --restore-impact --json
```

The diff puts the plan in `database_restore_impact.restore`. Review the source
database, restored copy, migration list and restore time. Save the plan's
`restore_plan_hash` as
`REVIEWED_HASH` with the approval. Then run the rollback with that same hash.

```bash
gregale rollback my-api --to v41 --restore-databases \
  --acknowledge-releases --restore-plan-hash "$REVIEWED_HASH"
```

If the releases, migration tasks, source, restore point, capacity mode,
grace period, choice of copy or
provider history warning change between review and approval, Gregale
refuses the switch with
`restore_plan_changed` (HTTP 409). Review a fresh preview before trying again.
If the migration tasks change after approval, Gregale stops the switch before
promoting the target. The switch receipt reports `restore_plan_changed`.
If another operation promotes the target during the restore, Gregale keeps
that release in place and leaves the database bindings on the source.
At the database limit a replacement requires the reviewed hash, even when
the script sends `--acknowledge-releases`. Otherwise, scripts that omit the
hash approve the plan calculated at request time.

## Recover at the database limit

The preview is read-only. Review `database.restore.capacity_mode`.

| Mode | What approval does |
|---|---|
| `plan` | Reserves one permanent database within the plan. |
| `replacement` | Reserves one additional billable database at the plan limit. |
| `reuse` | Selects the existing unbound database shown in `reused_database_id`. |

At approval Gregale records the switch and reserves its target together.
The switch ID identifies the reservation. Retries use the same target ID,
even if another database later takes its name. Cancelling before cutover
or failing the switch releases a new, unused copy after compensation.
A reused database stays intact.

A replacement is available at the limit when no temporary restore is
using the extra capacity. It cannot be stacked with another extra database.
The target has no restore-slot expiry. Once the bindings move, the target
takes the original's place in the plan. The original keeps the later writes.
Reconcile those writes and bring usage back within the plan before the
`source_grace_seconds` interval ends. Plan enforcement can then apply to
an unbound original. Gregale protects the original from automatic
retirement while another app still uses it.

At-limit replacements are available when your platform operator enables
them. The approved grace interval stays with each switch.

## What to expect

- **Writes after the restore point are not copied.** The original database
  keeps them, unchanged, so you can compare or copy rows by hand.
- **The app is unavailable** from the moment it stops until the first request
  after the switch is served, usually under a minute plus a cold start.
- **One database per switch.** When the release commands can migrate more
  than one managed database, restore them with `gregale postgres restore` and
  roll back with `--acknowledge-releases`.
- **A new copy needs a ready source.** The restore point must be in the past,
  at or after database creation and within the available restore window.
- **One extra database can be reserved for recovery.** If neither plan
  capacity nor a replacement is available, Gregale returns
  `managed_postgres_quota_exceeded` (403).
- **An account runs at most three switches at once.** A fourth is refused
  with `database_switches_active` (429).

## Follow or cancel the switch

```bash
gregale rollback switches my-api
gregale release rollback status my-api <switch-id> --wait
gregale release rollback status my-api <switch-id> --cancel
```

You can cancel before the switch starts moving the release and bindings.
If the switch fails before activation, Gregale unwinds the change and the
app resumes on the original database. If Gregale cannot identify which
operation published the target, the switch stays in `aborting` with
`release_reconciliation_required`. Gregale keeps the database bindings and
admission fence in place until the pre-switch release is restored. Check
the release history when reconciling the live deployment.

During a control-plane upgrade, the schema migrator waits up to three
minutes for an older worker that already published a rollback target to
activate the switch or restore the previous release. If the wait expires,
the running workers can finish the switch and the migration can be retried.

## Verify the restored app

After the bindings move and the app resumes, `checking_health` means
Gregale is checking the normal production URL. The check can trigger a
cold start. It sends a GET to each path in `release_probe_paths`, or to
`/` for an app without configured paths. For an API that returns 404 on
`/`, configure a readiness path such as `/ready` that checks database access.

Every path must return 2xx from the restored revision in the same round.
The gateway must identify which revision answered. Gregale checks that
the target owns all production traffic before and after each response.
Gregale checks that the migration binding still points at the restored
database before the round and after each probe. If another revision takes
traffic or the binding changes, verification stops.

By default, recovery requires **at least three consecutive passing rounds
spanning 30 seconds** within two minutes. Gregale schedules the next
round five seconds after the previous one finishes. A failed request,
missing evidence or a change to the probe paths resets the streak.
A worker restart preserves the deadline and the recorded progress.

To set different criteria for a coordinated rollback, pass them when
starting it. The same criteria apply to subsequent rechecks.

```sh
gregale rollback my-api --to v41 --restore-databases \
  --health-timeout 3m --stabilize-for 45s --consecutive-successes 4
```

Use whole seconds. The server accepts a timeout of 30–600 seconds, a
stabilization interval of 5–300 seconds and 2–12 successful rounds. Leave
enough time for the first check and all the required rounds. The separate
`--timeout` flag limits how long the CLI waits.

| Phase | `health_status` | What to do |
|---|---|---|
| `checking_health` | `checking` | Keep following the switch. The app has resumed. |
| `completed` | `passed` | Review writes left on the original before retiring it. |
| `completed` | `skipped` | Verify the workload separately. |
| `health_failed` | `failed` | Keep both databases. Check the live revision, production traffic, logs and database connectivity. |

**A health failure happens after the database switch committed.** The CLI
exits nonzero when following the switch, including with `--json`. Gregale
leaves the bindings on the copy because the app may already have written
to it. The previous release and database are not automatically restored.
With `--no-wait`, the initial exit code only reports acceptance.

Automatic checks cover public HTTP apps in the default production scope.
Private apps, previews, workers, jobs, gRPC services and functions without
explicit probe paths report `skipped`. Older switches and operations that
keep the current release omit `health_status`. A missing value provides
no HTTP health evidence.

## Diagnose and recheck a failed verification

```sh
gregale rollback diagnose my-api <switch-id>
gregale rollback verify my-api <switch-id>
gregale rollback diagnose my-api <switch-id> --json
```

`diagnose` reads the switch without sending a production request. Each
attempt records its latest round, the last failed probe if any, and the
current streak. For example, if `/ready` returned 503 from the expected
revision, check application logs and database connectivity. If the
observed revision differs, inspect routing. Missing HTTP or revision
evidence means Gregale could not confirm which response served the app.

After addressing the issue, `verify` starts a fresh observation or joins
one in progress. Only an activated rollback with a failed latest check
is eligible. The restored revision must still receive all production traffic
and its migration binding must still point to the restored database.
Gregale sends the same GET probes. It does not restore a database, change
bindings, or move traffic. Use read-only readiness endpoints.

`verify` exits zero only when that recheck passes. If you disconnect, the
server continues checking. Use `diagnose` to see progress. A recheck
preserves the original `phase: health_failed`, error and completion time.
In JSON read `verification.current.status` for the latest result.
`verification.history` preserves the original failed check and up to four
previous rechecks. Older failed switches may lack per-path evidence.

The API accepts `health_policy` on a rollback with `restore_databases`.
Supply `timeout_seconds`, `stabilize_seconds` and `consecutive_successes`
together. Read the receipt with `GET /v1/apps/{slug}/database-switches/{id}`
or recheck with `POST /v1/apps/{slug}/database-switches/{id}/verify` using
deploy write access. The POST returns 202. Poll the GET for the same
`verification.current.id` until its status leaves `checking`.

## After the switch

Once you have verified recovery, reconciled writes and checked that no
other app uses the original, you can retire it with `gregale postgres delete`.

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
