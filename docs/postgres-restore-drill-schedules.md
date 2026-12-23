# Schedule PostgreSQL restore drills with row checks and release policies

A scheduled restore drill restores a recent point of a database on a fixed
cadence and checks it with read-only SQL, so you learn that backups stopped
working before you need one. This guide covers setting a schedule, adding
strict row checks for the data that matters, changing the cadence or row
checks of an active schedule and verifying a reviewed schedule revision. It
then shows how to gate CI on fresh drill evidence, for one database or for
every database a release requires, using a reviewed policy and receipts. For
a single manual drill, see [Run PostgreSQL restore drills](postgres-restore-drills.md).

## Schedule restore drills

```sh
gregale postgres drill schedule set orders --every 24h --expect-table public.orders
gregale postgres drill schedule status orders --json
gregale postgres drill schedule disable orders
```

Each database can have one opt-in schedule with a fixed cadence from
`1h` to `30d`. Use a regular credential with `postgres:manage` to set it.
The first slot is due one cadence after setup. Repeating the same settings
preserves that time. Changing the cadence, expected table, or row checks
starts a new cadence.
A late run catches up with one drill and advances to the next future slot.

Gregale chooses a recent point inside the reported restore bounds or
retention policy. A successful restore and read-only SQL check are the
evidence that point was recoverable. Each copy uses the standard branch
allowance and billing. When the schedule is blocked, status reports a
reason code, a next action and when Gregale will retry. Disabling the
schedule stops new runs and any admitted drill continues through cleanup.

### Plan a first schedule with strict row checks

Use the same JSON manifest as an on-demand drill. Choose stable test
markers whose expected state holds at the recent restore points the
scheduler can choose.

```sh
gregale postgres drill schedule plan orders --every 24h --max-age 48h --checks ./postgres-recovery-checks.json --json
```

The plan validates the file locally and reads the current schedule,
restore readiness, and branch capacity with `postgres:read`. It shows the
proposed check names, a projected first slot, and whether a qualifying
drill can start after setup. A cadence equal to or longer than the
freshness limit produces a warning. Check results come from running the
scheduled drill on the restored copy.

A ready plan returns the individual steps. To run them together, use a
regular credential with `postgres:manage`.

```sh
gregale postgres drill schedule setup orders --every 24h --max-age 48h \
  --checks ./postgres-recovery-checks.json --receipt-out ./orders-drill-setup.json --json
```

Setup checks the plan again, creates the schedule with `--create-only`,
and runs the revision returned by creation. It uses standard branch
allowance and billing. Exit 0 means the drill passed, the copy was cleaned
up, and the strict evidence check passed for that revision.

The JSON receipt records `last_completed_step`, `schedule_revision`,
`request_id`, and the observed verdicts. Use `--receipt-out` with a new
filename to checkpoint before creation and again before admitting the
drill. After a disconnect, run the receipt's `resume_command_args` with
the same profile and credentials. Resuming uses the same request ID to
recover the admitted drill while its run record is retained. When
creation is unconfirmed and the receipt has no revision, use
`inspect_command_args` to reconcile the current schedule before starting
a drill. A verified receipt includes `check_command_args` for checking
freshness in CI with `postgres:read`, pinned to the setup revision.

To apply the steps individually, use `--create-only` and substitute the
`schedule_revision` from the create response in the plan's run command.

```sh
gregale postgres drill schedule set orders --every 24h \
  --checks ./postgres-recovery-checks.json
gregale postgres drill schedule status orders --json
```

Omit `--checks` to preserve the saved row checks when using `set` to edit
the cadence or table check. To review a cadence change or replace saved
checks, use `schedule update`. Status shows `check_names` and
`last_scheduled_attempt` for the current revision and source data, with
the same named verdicts as the on-demand drill.

### Change the cadence of an active schedule

```sh
gregale postgres drill schedule update orders --every 12h --dry-run --json
```

The preview shows the projected next due time, retained check names, and
the effect on strict recovery evidence. Run the arguments in
`update_preview.apply_command_args` with a regular `postgres:manage`
credential to apply the edit. If another operator changed the revision,
refresh the preview before applying.

A cadence update preserves the saved row checks and expected table. Use
`--clear-checks` explicitly to remove the row checks. Strict recovery then
requires row checks to be configured again. An edit that changes the
cadence or clears existing checks starts a new revision and resets the next
slot. The first edit after organization billing adoption also starts a new
revision under the organization's billing identity. Otherwise, an identical
request against the active revision preserves the revision and next slot.

### Replace the row checks on an active schedule

To replace the saved row checks after a schema or fixture change, preview
the replacement manifest.

```sh
gregale postgres drill schedule update orders \
  --checks ./postgres-recovery-checks.json --dry-run --json
```

The preview lists added, removed and modified check names and shows any
change to their relative order. A key change under the same name appears
under `modified`. The comparison sends the proposed manifest to the
control plane over HTTPS and returns names and a review digest.

Use `update_preview.apply_command_args` with a regular `postgres:manage`
credential. The apply command checks both the active revision and the
digest of the reviewed database, revision, cadence option and manifest
contents. Whitespace and JSON object property order can change between
review and apply. Replacing the checks preserves the expected table and,
unless supplied, the cadence. With the same billing identity, an identical
replacement preserves the revision, due time and evidence.

A changed replacement starts a new revision and needs fresh evidence.
Use `update_verification.run_now_command_args` to run that revision
immediately. Replace `<MAX_AGE>` in
`update_verification.pinned_check_command_args_template` with your CI
freshness limit, such as `48h`. The template checks the revision created by
the update.

### Verify a reviewed schedule revision

```sh
gregale postgres drill schedule verify orders --schedule-revision "$REVIEWED_REVISION" \
  --max-age 48h --receipt-out ./orders-verification.json --json
```

Use the revision from the setup or update receipt. Verification reuses a
fresh passing attempt with confirmed cleanup, joins a matching attempt
that is still running or cleaning up, or starts an immediate drill when
fresh evidence is needed. Reading and joining use `postgres:read`. A new
drill requires a regular `postgres:manage` credential and uses standard
branch allowance and billing.

With `--receipt-out`, Gregale saves the request ID before admission or the
run ID before waiting on an existing drill. After a disconnect, use the
receipt's `resume_command_args` to continue. Exit 0 confirms fresh strict
evidence and cleanup for the reviewed revision. The JSON receipt includes
the run state, expected and observed revisions under `evidence`, and
`check_command_args` for CI. A completed verification receipt can also
be passed directly to `drill check --verification-receipt`.

To verify a new or edited schedule immediately, run its saved checks with

```sh
gregale postgres drill schedule run orders --wait --json
```

The run uses standard branch allowance and billing and preserves the next
recurring slot. It requires a regular credential with `postgres:manage`.
Automation can read `schedule_revision` from status and pass it as
`--schedule-revision UUID`. If the API response is lost, JSON output includes
the attempted `request_id`, the expected `run_id`, and
`resume_command_args`. Retry with the same request ID to recover the same
run. With `--wait`, the command exits 0 after the check passes and cleanup
finishes.

Read status with `postgres:read`. JSON includes `next_due_at`,
`last_run_id` for the latest scheduled attempt, and `last_success` for the
latest passing check on the current source from either a manual or
scheduled drill. Use `restore-drill-status` with that run ID to inspect its
result, or keep using `restore-drill-check` to gate CI.

## Check restore drill freshness in CI

```sh
gregale postgres drill check orders --max-age 7d --json
```

Choose a positive age limit such as `24h` or `7d`. The command exits 0
when the latest attempt for the current source data has a successful SQL
check within that limit. A newer failed or running attempt blocks the gate
even when an older check passed recently. The result includes the latest
attempt, the last success, their restore points and cleanup steps, and
the ages of any successful checks.

The result codes are `restore_drill_fresh`, `restore_drill_evidence_missing`,
`restore_drill_evidence_stale`, `restore_drill_pending`, `restore_drill_failed`,
and `restore_drill_evidence_unavailable`. Blocked verdicts exit 1.
A successful SQL check can pass while copy cleanup is pending. The gate
uses the server clock and recorded metadata, and leaves the database idle.

When a release requires proof of specific data, use the scheduled row
evidence gate.

```sh
gregale postgres drill check orders --max-age 48h --require-scheduled-checks --json
```

The latest scheduled attempt for the current configuration and source
data must have passed all configured row checks within the age limit.
A schedule edit requires a fresh scheduled attempt. A manual drill
has no effect on this gate. JSON includes the matched `schedule_revision`,
when configured, and the latest scheduled attempt with its row verdicts.
When the current revision lacks evidence, `run_now_command_args` gives an
operator the revision-pinned command to start a qualifying run immediately.

To require evidence for the revision reviewed by your release, add
`--schedule-revision` alongside `--require-scheduled-checks`. The gate
evaluates the same evidence read and reports `expected_schedule_revision`
and `observed_schedule_revision`. A different revision, or a missing
schedule with row checks, blocks the gate with
`restore_drill_schedule_revision_changed`. An unreadable revision retains
the evidence unavailable verdict.

```sh
gregale postgres drill check orders --max-age 48h --require-scheduled-checks \
  --schedule-revision "$REVIEWED_REVISION" --json
```

To pass the reviewed revision into CI, save a passing receipt with
`drill schedule verify --receipt-out` and use it directly.

```sh
gregale postgres drill check "$DATABASE_ID" --max-age 48h \
  --verification-receipt ./orders-verification.json --json
```

Select the same database and organization used to verify the schedule.
The receipt supplies the reviewed revision and enables scheduled row
checks. The CI job supplies its own `--max-age`, and the verdict uses
live evidence at that freshness limit. With `--json`, a live verdict goes to
stdout. An invalid receipt or target mismatch exits with code 1 and writes a
JSON problem to stderr with code `restore_drill_verification_receipt_invalid`
or `restore_drill_verification_receipt_target_mismatch`.

Use the [PostgreSQL restore drill check Action](../.github/actions/postgres-restore-drill-check/README.md)
to require a passing verdict before deployment. The
[example workflow](../examples/postgres-restore-drill-gate/github-actions.yml)
downloads the receipt from a verification job in the same trusted release
workflow run, checks it with a `postgres:read` credential, and saves the
JSON report even when the check blocks the release.

For a production acceptance check, use a disposable database with a known
fixture table. Run one manual drill and wait for cleanup, then set a schedule
and verify the first scheduled run through the same check and drill history.
Record the run IDs, SQL check times, and confirmed cleanup. Disable the
trial schedule after it admits a run if ongoing checks are outside the test.

### Check every database required by a release

List the database UUIDs, reviewed receipts, and freshness limits in a
version 1 JSON policy.

```json
{
  "schema_version": 1,
  "databases": [
    {
      "database_id": "51942b2f-7d08-4d07-ac6e-b973fe20dfae",
      "verification_receipt": "receipts/orders.json",
      "max_age": "24h"
    },
    {
      "database_id": "49121775-3a37-445a-9558-63484f0c9852",
      "verification_receipt": "receipts/reporting.json",
      "max_age": "72h"
    }
  ]
}
```

```sh
gregale --org commerce postgres drill check --policy ./recovery-gate.json --json
```

Use one organization or personal context for all 1 to 32 databases. Each UUID
must be unique. Relative receipt paths start at the policy file's directory.
Each database uses the reviewed revision from its own receipt and the age
limit from the policy. The check reads live evidence in parallel and reports
each result in policy order.

CI gets exit 0 only when every database passes. Blocked policies exit 1
with a JSON verdict on stdout. The `databases` array gives every target's
`status`, `code`, known revisions and evidence age, and a read-only
`follow_up_command_args` for failures. A malformed policy fails before any
live reads and writes a `restore_drill_policy_invalid` JSON problem to stderr.
Supply the same file as the [Action's `policy` input](../.github/actions/postgres-restore-drill-check/README.md#gate-several-databases).

### Draft a policy from a project environment

```sh
gregale --org commerce postgres drill policy plan \
  --project shop --env production --max-age 48h --json > restore-drill-plan.json
jq -e '.policy' restore-drill-plan.json > recovery-gate.json
```

The planner reads the destination's PostgreSQL binding snapshot, including
bindings prepared for workloads in that environment. It reports a shared
database once and lists every binding. Review the draft `policy` and change
individual freshness limits where needed.

Each database row shows the schedule revision and row check names when
available. A ready row includes `verify_command_args` with an exact revision
and a suggested receipt filename. Run verification from the policy file's
directory. Verification may start a billed drill when fresh proof is needed.
When a schedule is disabled, lacks row checks, or cannot be read, the
planner exits 1 and identifies the affected database. Incomplete inventory
or an environment with no applicable databases yields no draft policy.

Add `--pin-bindings` to the planner to have CI check the reviewed
environment identity and binding snapshot before checking receipts and again
before returning a passing verdict.
The policy's `scope` carries that review to the CLI and GitHub Action.
A changed database list or rebound database blocks the gate. Rerun the
planner and review the new scope before updating the policy.

### Generate receipts for a reviewed policy

Preview the work and check the admission budget with a `postgres:read`
credential before generating receipts. A binding-pinned policy also needs
`project_environments:read` or `apps:read` on the reviewed destination.

```sh
gregale --org commerce postgres drill policy verify \
  --plan restore-drill-plan.json --policy recovery-gate.json \
  --max-new-drills 2 --dry-run --json
```

Preflight reads the reviewed binding pin, saved checkpoints, and current
scheduled evidence. It submits zero admissions and writes zero receipts.
Each database gets a decision and a read-only follow-up command.

| Decision | Meaning |
| --- | --- |
| `reuse` | Fresh passing evidence already has confirmed cleanup. |
| `wait` | An existing run or its cleanup is in progress. |
| `start` | Current evidence calls for a new drill. |
| `replay` | Verification would replay an unresolved saved request. |
| `review` | A schedule, reviewed input, or saved result needs attention. |
| `unavailable` | A live evidence or run lookup could not be confirmed. |

`admissions_needed` counts projected starts and replays. Each of those
rows includes `within_admission_limit` in policy order. A ready preview
exits 0. Known blockers and a projected demand above the cap exit 1.
The estimate reflects current evidence. A run can finish or expire before
verification, and admission checks capacity and credentials when submitted.

Run verification to generate receipts for the live gate.

```sh
gregale --org commerce postgres drill policy verify \
  --plan restore-drill-plan.json --policy recovery-gate.json \
  --max-new-drills 2 --json
```

The plan supplies each reviewed schedule revision. The policy supplies the
freshness limits and the receipt paths, relative to the policy file. Use
the same database list and binding pin in both files.

The command verifies databases in policy order, reuses fresh evidence, and
joins available runs. When evidence needs a new drill, admission requires
a credential with `postgres:manage` and uses the normal branch allowance
and billing. `--max-new-drills` limits admission requests for the
invocation, including replays of unresolved starts. Set it to `0` to use
existing evidence and wait for visible runs without submitting an admission
request.

Use `--concurrency 2` to start the next verification while another database
is waiting for its drill or cleanup. The default is 1 and the maximum is 8.
Initial decisions and the final report follow policy order. All workers
share one admission cap, including requests replayed from saved checkpoints.
Choose a limit that fits the available branch capacity.

Rerun the same command after an interruption. It uses the saved request or
run IDs to resume each verification. JSON includes a result for every
database with its receipt path, status, and run identity when available.
Exit 0 means every receipt is ready. Pass the same policy to
`postgres drill check --policy` or to the GitHub Action to check live
release readiness.

CI can supply `--request-key` with a 64-character lowercase SHA-256 key
unique to the workflow run and its reviewed inputs. Use the same key on
the original invocation and on retries. When receipt files are lost,
`--recover --request-key "$REQUEST_KEY"` looks up the matching runs
with zero admissions, waits for cleanup, and recreates passing receipts.
Recovery requires `postgres:read` and reports missing runs separately
from unavailable reads.

Use the [restore drill verification Action](../.github/actions/postgres-restore-drill-verify/README.md)
to generate receipts in GitHub Actions. The
[verify-and-check workflow](../examples/postgres-restore-drill-gate/verify-and-check.yml)
publishes the policy and passing receipts for the gate. Retry a failed
verification job in the same workflow run to resume from its checkpoints
or recover drills when the checkpoint download is unavailable.

A restored copy counts toward your plan's database limit, but one restore may
go one database past it for 7 days (`restore_slot_until`). A source you
delete while a copy of it exists is kept until the copy is gone. See
[the copy and your plan's database limit](postgres-point-in-time-restore.md#the-copy-and-your-plans-database-limit).

## Related

- [Managed PostgreSQL](postgres.md)
- [Run PostgreSQL restore drills](postgres-restore-drills.md)
- [Rehearse app recovery from a PostgreSQL restore](postgres-recovery-rehearsals.md)
- [Monitor PostgreSQL recovery](postgres-recovery-monitoring.md)
- [Restore a PostgreSQL database to a point in time](postgres-point-in-time-restore.md)
