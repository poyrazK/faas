# Environment promotion

Promote what you tested: move an artifact and its pinned configuration from one environment (such as staging) to the next, with health checks, migrations and queue workers handled together.

## Promote a tested HTTP configuration snapshot

Use the existing environment promotion command to transfer a tested artifact and
its pinned non-secret variables together:

```sh
gregale environment promote my-project --from staging --to production --sync-config --yes --wait
```

Both environments must have complete active HTTP release graphs. The preview
lists changed variable keys and binds the exact configuration versions. Production
keeps its own secrets, secret version pins, authentication credentials, service
bindings and infrastructure assignments. An explicitly empty source variable set
clears the candidate's variables. Promotion reuses the source artifact without a
new build, and protected targets still require source qualification and approval.

A change after preview requires a fresh preview. Once published, verification
checks the graph, artifact and captured configuration identities. Its automatic
rollback restores the previous graph and pinned variables with the previous
configuration document. Later production edits block rollback from overwriting
them. Interrupted requests resume from the stored capture using the same
idempotency key. Secret envelope rotation preserves the approved identity.

Workers, jobs, migrations, sidecars, reload hooks and owned work/queue policies
are not transferred with the snapshot. Generated service URL variables
require the opt-in verified service graph mode described below. Environment-owned
bindings remain at the destination.

### Review PostgreSQL recovery before promotion

```sh
gregale environment preview shop --from staging --to production
gregale environment preview shop --from staging --to production --json
```

If your credential has `postgres:read` or `admin` and your organization role
permits database reads, the preview includes the `postgres_recovery` advisory
where managed PostgreSQL restore drills are available. It groups the destination release's runtime bindings by database and uses
recorded restore drills for each database's current data lineage. The default freshness window is seven days.

`ready` means all applicable bound databases have current passing evidence. `attention`
identifies databases that need review, `unknown` indicates an incomplete lookup,
and `not_applicable` means the destination has no bindings eligible for restore drills.
For each database, the preview shows the affected workload and variable name,
the latest recorded run and last passing check when available, and a read-only
follow-up command if review is needed.

Where portable backups are available, add `--backup-max-age` to review the
latest delivery for each bound destination database. The age is measured from
the archive's original capture. A newly delivered archive stays unverified until
its own check passes and cleanup completes. Any older passing receipt remains
visible. Shared databases get one check and list every destination binding.

```sh
gregale environment preview shop --from staging --to production --backup-max-age 24h
```

Add `--json` to read each verdict at `postgres_recovery.databases[].backup_check`.
The advisory can also be requested with `backup_max_age=24h` on the HTTP preview.
The enclosing recovery status continues to describe restore drills.

This report is advisory. New restore-drill and backup results update the advisory
independently of the promotion hash and approval. Source qualification and
destination health checks still apply.

### Check staged PostgreSQL writer evidence before promotion

Generate a version 1 JSON manifest from the current releases for one
workload, tracked PR, and migration.

```sh
gregale environment writer evidence shop --from staging --to production \
  --app checkout --pr 42 --migration apps/checkout/migrations/add_order_state.sql \
  --out postgres-writer.json
```

The command resolves the destination commit as the base SHA and the source
commit as the head SHA. It saves the manifest to a new file after the exact
retained rehearsal passes. If the pair has changed, the output shows the
current release commits and the retained rehearsal's commits when available.
Add `--json` for the verdict and, after a successful save, the manifest and file
path. Blocked checks exit with code 1 and leave the destination path untouched.
Use `--check` in place of `--out` to check the current releases without
creating a file. A passing `--check --json` includes the verified manifest.

```sh
gregale environment preview shop --from staging --to production \
  --postgres-writer-evidence postgres-writer.json --json

gregale environment check shop --from staging --to production \
  --profile gregale-qualification.yaml --postgres-writer-evidence postgres-writer.json --json
```

Use a personal workspace credential with project environment access and
PostgreSQL read access. Both releases must be GitHub deployments from the
workload's linked repository and source directory. For a release copied by
a previous promotion, Gregale uses its retained promotion history to find
the original build's source directory. An active release set pins the
deployment. A legacy traffic route must have a single deployment
serving all traffic. Gregale looks up the retained rehearsal for the
selected PR and verifies the commits and migration. If squash merging
changes the source commit, the check needs evidence for the new pair.

The `postgres_writer` result shows both deployment identities, the writer
run ID when available, case verdicts, and commit-pinned rerun arguments.
Closing a PR can preserve evidence for its last tracked pair while the
receipt is retained. A moved pair, unavailable evidence, or a failed
writer case blocks the preview or check.

Pass the same manifest to enforce the check during promotion.

```sh
gregale environment promote shop --from staging --to production \
  --postgres-writer-evidence postgres-writer.json --yes --wait
```

The preview binds the reviewed migration, commit pair, and rehearsal run to
the promotion token. Gregale checks that evidence at admission and again
before a queued operation can prepare a candidate or run a migration.
With PostgreSQL read access, `gregale environment status --json` reports
`writer_receipt.admission` and, when checked, `writer_receipt.dispatch`.

Both `environment status --json` and `environment promote --wait --json`
include a `postgres_writer` summary when writer evidence is available. Its
`phase`, `status`, and `code` describe the latest recorded check.

- `poll_promotion` provides the exact status command for the existing
  promotion while its queue deadline is open, including during a temporary
  evidence outage.
- `review_new_plan` directs you to check the current releases with
  `environment writer evidence --check` after the queue deadline elapses or
  the reviewed release or rehearsal changes. Review new evidence before
  approving another promotion.

Use `postgres_writer.follow_up.command_args` as an argument array, with
`gregale` as the first element. A local `promote --wait` timeout exits
with code 3. The wait receipt includes a `resume_command` when following the
same promotion is still the next step.

### Check staged writer evidence in GitHub Actions

Set `postgres-writer-evidence: postgres-writer.json` on the
[Gregale environment preflight Action](../.github/actions/environment-preflight/README.md)
and check the reviewed manifest into the repository. The Action qualifies
staging first and asks for a staged writer verdict on the two live releases
using its existing environment read and qualify scopes. It reports the
writer status, code, and retryability. If production has moved, the job
summary shows the running production commit, the reviewed rehearsal base,
and the next step. Only a passing writer verdict allows the preflight to
succeed.

Pass the same manifest to the promotion job so Gregale enforces the writer
check if either release changes after CI completes.

### Check destination PostgreSQL schema during preflight

Save one approved public-schema snapshot for each managed PostgreSQL database
bound to the named destination environment. Shared databases need one snapshot.
Version 1 accepts up to 36 databases per manifest.
Build a manifest of the reviewed schema digests and commit it with the
promotion workflow for review. The manifest contains database and environment
IDs and SHA-256 digests. Keep the full schema snapshots in private storage.

```sh
gregale postgres schema capture orders --app checkout --env production \
  --out orders-approved.json
gregale postgres schema generate orders-approved.json \
  --out postgres-schema.json
gregale environment preview shop --from staging --to production \
  --postgres-schema-baselines postgres-schema.json --json
```

Pass the same `--postgres-schema-baselines` file to `gregale environment check`
with the source qualification profile, or set the
[`postgres-schema-baselines` Action input](../.github/actions/environment-preflight/README.md).
The preview verifies that the manifest covers exactly the destination's
managed PostgreSQL bindings. It exposes the `postgres_schema` verdict and a
code for each database. Drift, a missing baseline, or an incomplete catalog
blocks preflight. Catalog reads may wake suspended databases. A catalog that
exceeds the snapshot size limit needs review before another promotion is planned.

The CI preflight also verifies that the returned verdict covers the exact
reviewed manifest fingerprint. The Action summary shows the fingerprint and
the recommended next step. Workflows can use `postgres-schema-code` and
`postgres-schema-next-action` to tell a retryable catalog check from drift,
a binding change, or unverified evidence.

To investigate `compare_baseline`, supply the same reviewed manifest and one
approved private snapshot for each database listed in it:

```sh
gregale postgres schema compare --manifest postgres-schema.json \
  approved-schemas/*.json --json
```

The command verifies every snapshot's destination and digest before making
API requests. It then reads the public catalog for each original binding and
reports added, removed, and changed objects by database. Use the same
`--org` selection as the snapshot capture for a company project. The
command requires app and binding read access plus `data:read` for catalog
inspection.

The JSON report includes a code and next action for each database. Exit
status is 0 when all databases match, 1 when checks finish with confirmed
drift, and 2 when any check cannot be verified. An incomplete report keeps
any drift already confirmed. The report contains object names and change
actions. Use the single-database `gregale postgres schema check --baseline`
command to see the before and after definitions.

When drift is expected, ask the same comparison to prepare a review bundle:

```sh
gregale postgres schema compare --manifest postgres-schema.json \
  approved-schemas/*.json --candidate-dir ./schema-candidate --json
```

Choose a new directory under an existing writable parent.
After verifying every database in the manifest and finding drift, Gregale
writes the same catalog observations to `snapshots/`, the change summary to
`review.json`, and the proposed digest manifest to `postgres-schema.json`.
The JSON result reports `candidate.status: review_required`, the approved
and proposed fingerprints, and the affected database IDs. Keep the bundle
private because the snapshots contain catalog definitions.

If every database matches, the candidate status is `unchanged`. An
incomplete check or failed write reports `not_published` and keeps the
available comparison findings. A published candidate exits 1 because the
comparison found drift. An incomplete check or failed write exits 2.

Verify a candidate against the current approved manifest and its snapshots
before adopting it:

```sh
gregale postgres schema review ./schema-candidate --manifest postgres-schema.json \
  approved-schemas/*.json --json
```

The review command works offline. It verifies both sets of snapshots and
recomputes the object changes for each database. When passing a bundle to
another reviewer, pass `candidate.candidate_manifest_sha256` from the
comparison's JSON result to `--expected-candidate-sha256`. A verified bundle
exits 0 with `ready_for_review`. Verification failures exit 2 and include a
code such as `approved_baseline_changed`, `candidate_snapshot_mismatch`, or
`candidate_review_mismatch`.

After reviewing the changes, save a new approved baseline and its private
snapshots together. Use the candidate fingerprint you confirmed during review:

```sh
gregale postgres schema adopt ./schema-candidate --manifest postgres-schema.json \
  approved-schemas/*.json --expected-candidate-sha256 "$REVIEWED_SHA256" \
  --out ./approved-v2 --json
```

Adoption works offline. It rechecks the candidate and the current approved
baseline before publishing `postgres-schema.json`, `snapshots/`, and
`adoption.json` in the new directory. Keep the snapshots private. If the
approved manifest changed, adoption exits 2 with `approved_baseline_changed`
so you can review a fresh candidate. An existing output directory blocks
adoption and preserves its contents.

On success the receipt includes the previous and adopted fingerprints, the
affected database IDs, and `preflight_args`. Replace `PROJECT` and `SOURCE`
with the project and source environment slugs, then run live preflight with
the adopted manifest and create a fresh promotion plan.

Pass the reviewed manifest to promotion to enforce the same check when the
operation is admitted and again before a queued operation starts.

```sh
gregale environment promote shop --from staging --to production \
  --postgres-schema-baselines postgres-schema.json --yes --wait
```

The manifest is opt-in per promotion and its fingerprint is part of the
approval identity. Promotion status includes a `schema_receipt` with the
manifest fingerprint, check time, and verdict for admission and, if queued,
dispatch. Managed PostgreSQL read access adds per-database verdicts. If the
catalog is temporarily unavailable at admission, the API marks the refusal
as retryable and leaves the approval and idempotency key available.

`environment status --json` and `environment promote --wait --json` also
return `postgres_schema` with the latest verdict, the approved manifest
fingerprint, and the next action. `poll_promotion` supplies the exact status
command while a queued promotion can still retry the catalog check. Schema
drift, a changed database inventory, or an elapsed queue deadline returns
`review_new_plan`. Use the approved baseline identified by the fingerprint
to review the destination before approving another promotion.

When both schema and writer evidence are present, `postgres_next_gate`
names the summary to follow first. A schema verdict that requires review
takes priority over a temporary writer outage. The individual summaries
retain their latest observed verdicts.

### Verify a PostgreSQL baseline change in a pull request

For a private CI handoff, export the evidence after reviewing the candidate:

```sh
gregale postgres schema review ./schema-candidate --manifest postgres-schema.json \
  approved-schemas/*.json --expected-candidate-sha256 "$REVIEWED_SHA256" \
  --handoff-out ./schema-handoff --json
```

Keep the new directory in private artifact storage. It contains approved and
candidate snapshots, the candidate manifest, and `handoff.json`. The receipt
records both manifest fingerprints and each evidence file's checksum. Pass
the `.handoff.sha256` from the trusted review output separately from the files.

Commit the adopted digest manifest and use the
[PostgreSQL baseline check Action](../.github/actions/postgres-schema-baseline-check/README.md)
to verify it against the base commit's approved manifest and the privately
reviewed candidate. The Action reads both Git commits and reports the affected
database IDs and a stable reason code. A passing check provides the exact
digest manifest to use as `postgres-schema-baselines` in live preflight.

When the private handoff lives in GitHub Actions artifact storage, prepare
an artifact receipt in the trusted review job after uploading the handoff.
Pass the receipt independently to the check job and retrieve the exact artifact:

```sh
gregale postgres schema handoff fetch --receipt schema-artifact.json \
  --out ./schema-handoff --json
```

The JSON `action_inputs` provide `handoff-dir` and
`expected-handoff-sha256` for the baseline check. The
[artifact workflow example](../.github/actions/postgres-schema-baseline-check/README.md#fetch-a-review-jobs-artifact)
shows how to prepare and transfer the receipt.

For local CI, extract the digest manifests from the two commits and run:

```sh
gregale postgres schema review --handoff ./schema-handoff \
  --expected-handoff-sha256 "$HANDOFF_SHA256" --manifest base-schema.json \
  --proposed-manifest head-schema.json --json
```

A matching proposal exits 0 with `proposal_verified`. A different proposed
manifest exits 2 with `proposed_manifest_mismatch`. Missing evidence returns
`handoff_unavailable`, changed bytes return `handoff_fingerprint_mismatch`
or `handoff_file_mismatch`, and a changed base returns
`approved_baseline_changed`. The manifest comparison uses the
canonical manifest fingerprint, so equivalent JSON formatting and array
ordering produce the same result.

After merge, a separate release job can pass the baseline check's trusted
`report-file` and exact release commit to the
[environment preflight Action](../.github/actions/environment-preflight/README.md#verify-a-merged-schema-manifest-against-its-pr-report).
It reads the committed manifest and compares the reviewed fingerprint before
contacting Gregale. The live PostgreSQL verdict still determines whether the
database's current schema permits promotion.

### Require verified portable backups for promotions

An administrator can require a passing portable backup check for new
promotions into a protected environment with native PostgreSQL operations.

```sh
gregale environment backup policy shop production --max-age 24h
gregale environment backup policy shop production --json
gregale environment preview shop --from staging --to production
```

Choose a positive duration in whole seconds, such as `24h` or `7d`. The
preview includes the policy revision and uses the configured age for the
recovery advisory by default. The explicit preview age flag can evaluate a
different advisory window. Admission uses the saved policy.

At admission, Gregale checks each bound destination database against the
current delivery and verification records. The latest archive must have
passed verification and cleanup, and its original capture must be within
the configured age. Shared databases are checked once. A complete
destination inventory with no PostgreSQL bindings satisfies the policy.

A refusal leaves the approval available for the same promotion. Inspect
`promotion_backup_gate.blockers` or use the reported `postgres backup status`
command to see what is pending. Database details require PostgreSQL read
access. Once the current archive passes, API clients can reuse the original
request, idempotency key, and unexpired approval. MCP agents can retry the same
plan ID. In the CLI, run the promotion command again to review and submit
the release. A policy change requires a fresh preview and approval.

Use `gregale environment backup policy shop production --max-age off` to
disable the requirement before removing environment protection. API clients
can set `promotion_backup_max_age_seconds` on the environment PATCH route
and read `promotion_backup_policy` in the environment response.

### Inspect the backup evidence used at admission

```sh
gregale environment status shop PROMOTION_ID --to production --json
```

With PostgreSQL read access, `backup_receipt` shows the policy revision,
maximum age, and evidence Gregale used when it admitted the promotion under
an enabled policy. Each database has its passing archive verification, all
affected bindings, and read-only arguments for inspecting that exact run.
The verification includes the original capture time and the time
verification and cleanup finished. A complete destination with zero
bindings records `not_applicable`.

Receipt contents are historical. Later deliveries, binding changes, policy
updates, and retries preserve the recorded evidence. With a visible receipt,
status and `promote --wait --json` include `backup_check_follow_up` with the
exact arguments for a separate readiness check under the destination's current
saved policy. Human-readable status shows the command alongside the receipt.
The same follow-up in MCP includes tool arguments when the backup check is
available in the connection's toolset.

### Check destination backups before preparing a promotion

```sh
gregale environment backup check shop production --json
gregale environment backup check shop staging --max-age 24h --json
```

The command reads the destination's saved policy by default. Supply
`--max-age` for an explicit read, including when there is no enabled policy.
The report identifies which age it used in `max_age_source`. The saved
policy is used for admission.

Each database appears once with its bindings, current verification,
previous passing receipt, and a read-only follow-up command when needed.
The check works before a source release exists and reads catalog metadata.
It exits 0 for `ready` or a complete `not_applicable` result with no bindings,
and 1 for `blocked`, `incomplete`, or a request error. The API serves the
same verdict from the destination environment's `backup-check` route.
Both surfaces require PostgreSQL read access and native PostgreSQL operations.

A complete passing check reports the earliest captured archive's
`fresh_until`, `seconds_remaining`, and `first_expiring_database_id`.
Configure a warning window with `gregale environment backup policy shop production --warn-before 2h`.
The saved-policy check then shows `active_alert` and per-database
`schedule_timing` for passing archives within that window.

Schedule timing compares the next scheduled start with the archive deadline.
A negative `seconds_before_expiry` means the schedule starts after expiry.
If the schedule starts at or after expiry, callers with refresh planning
access can use `schedule_timing.follow_up` to preview an early refresh.
An active refresh supplies a follow-up for its exact operation. Use
`--database-id` and `--refresh-id` together to follow it alongside the current
backup verdict. The preview shows the private destination and explains that
delivery can temporarily block promotion until verification and cleanup finish.

For a passing archive in the warning window, `schedule_timing.completion_forecast`
estimates when its scheduled replacement will finish verification and cleanup.
The range uses up to seven successful automatic runs for the same schedule
configuration in the last 30 days. Each sample starts at the scheduled due
time, so it includes queue time. Three comparable samples are required. The
forecast reports `unknown` with a reason when evidence is insufficient,
verification is manual, or the next start is uncertain.

If a schedule starts before expiry and its estimated range reaches the
freshness deadline, a caller with refresh planning access can use
`completion_forecast.follow_up` to preview a refresh for that database.
Read `status` for the verified backup verdict.

### Preview a backup schedule time

```sh
gregale postgres backup-schedule orders --plan --daily-at 02:00 \
  --project shop --environment production --json
```

Choose a database bound to the named environment and use its name or UUID.
The database needs an enabled backup schedule and the environment needs an
enabled backup policy. The preview uses the existing destination and
verification settings and reads the current schedule without saving changes.

The result shows the current and proposed next run in UTC, the current backup
status, and the archive's freshness deadline when verified evidence is
available. A negative `start_seconds_before_expiry` puts the proposed start
after expiry. `completion_seconds_before_expiry` measures headroom from the
latest projected completion. Zero means the start or completion reaches the
deadline.

`forecast_basis: current_schedule_history` means the range projects the
current schedule's comparable verification times onto the proposed start.
After saving a new daily time, routine forecasts use evidence collected
under the new schedule configuration.

### Compare a schedule across protected environments

```sh
gregale postgres backup-schedule orders --plan --daily-at 02:00 \
  --project shop --all-environments --json
```

The project preview compares one proposed start and completion range against
each protected environment that uses the database. Each row has its own policy
revision, archive deadline when available, and risk reason. The limiting
environment has the smallest known completion headroom.

Read `scope` and `coverage_complete` alongside the overall `status`.
An environment with a disabled policy, missing evidence, or an unknown
completion estimate can leave the impact unknown. A known timing risk is
reported even when some evidence is incomplete. The API can select protected
environments by UUID, and the MCP tool uses this selection for named
environment consent.

### Find a backup schedule time in a UTC window

```sh
gregale postgres backup-schedule orders --plan --project shop \
  --all-environments --window 00:00-06:00 --min-headroom 30m --json
```

The read-only comparison uses one backup evidence snapshot. It considers both
window endpoints and starts every 30 minutes from the opening time. Use a window
such as `23:00-02:00` to cross midnight. Each candidate is evaluated at its next
occurrence, with completion projected from the current schedule history.

The result recommends the fitting time with the most headroom, using the
earliest next start to break ties. `--min-headroom` sets the minimum margin from
the latest estimated completion to expiry. The default is zero, with
completion still required before expiry. Choose a window instead of
`--daily-at`.

Use repeated `--environment-id UUID` flags to compare a window for exact
protected environments. The first-run recovery preview supplies these
selectors for the reviewed scope.

Read `status` and `impact.scope` before using `recommended_daily_at_utc`.
`evidence_incomplete` means at least one candidate could fit but lacks evidence.
`no_matching_time` means each candidate has a known miss or a known shortfall.
The nested `impact` gives the per-environment evidence for the first ranked
candidate, including when no time qualifies.

### Review and apply a backup schedule change

Pick an exact UTC start from the recommendations and prepare a review.

```sh
gregale postgres backup-schedule orders --plan --review --daily-at 02:00 \
  --project shop --all-environments --min-headroom 30m --json
gregale postgres backup-schedule orders --project shop --apply PLAN_ID --json
```

The plan shows the old and proposed start, the existing private bucket and
automatic verification setting, and each affected environment's backup
evidence. A plan expires after ten minutes or when its proposed start arrives,
whichever comes first. Applying a plan requires PostgreSQL management access
and write access to the existing private bucket.

Apply saves the reviewed time and keeps the bucket and verification settings.
It rechecks configuration, bindings, policies, and comparable backup evidence.
A database with protected consumers outside the review returns
`scope_incomplete`. A changed or expired plan returns `plan_stale`. An active
backup or refresh returns `schedule_busy`. Repeat a successful apply with the
same plan UUID to get its original receipt.

Add `--notify-first-run` when applying the plan to email its final result
to the verified account owner or current organization owner.

```sh
gregale postgres backup-schedule orders --project shop \
  --apply PLAN_ID --notify-first-run --json
```

The apply receipt confirms the opt-in with `notify_first_run: true`. The
email includes the verdict, reason, and the limiting environment and measured
headroom when available. Gregale prefers a verified owner who can open the
receipt and includes a recheck command when the recipient has access. Retrying
the apply returns the original receipt and its original email choice.

To resume CI when the backup finishes, configure an app webhook in the same
project for `postgres.backup.first_run.finished`. Apply the plan with that
receiver's ID. The apply also requires permission to manage the app webhook.

```sh
gregale webhook create --app ci-hooks --target-url https://ci.example.com/gregale \
  --event postgres.backup.first_run.finished
gregale postgres backup-schedule orders --project shop \
  --apply PLAN_ID --first-run-webhook ci-hooks/WEBHOOK_ID --json
```

The apply receipt records `first_run_webhook`. Gregale queues one signed
delivery for the selected receiver after a final verdict. The event includes
`event_id`, `plan_id`, `project_id`, `database_id`, `headroom_gate`, `status`,
`error_code` and `completed_at` when available, and an authenticated
`check_path` for the full result. Read these fields in `payload.data` for
JSON deliveries or `data` for CloudEvents. Verify the signature and deduplicate
retries by the stable delivery ID. Changing the receiver URL, moving the
app out of the project, disabling the webhook, or removing its event filter
prevents subsequent sends to that receiver. See [webhook verification](webhook-receiver-verification.md).

### Send a webhook when a first backup is overdue

Subscribe a JSON or CloudEvents webhook in the reviewed project to
`postgres.backup.first_run.overdue`. Choose it when applying the plan.

```sh
gregale webhook create --app ci-hooks --target-url https://ci.example.com/gregale \
  --event postgres.backup.first_run.overdue
gregale postgres backup-schedule orders --project shop \
  --apply PLAN_ID --first-run-overdue-webhook ci-hooks/WEBHOOK_ID --json
```

The receipt records `first_run_overdue_webhook`. Gregale queues one signed
overdue event per opted-in plan when the current reviewed revision is still
pending at its overdue observation. The event carries `event_id`, `plan_id`,
`project_id`, `database_id`, `status`, `headroom_gate: pending`,
`issue_code: first_run_overdue`, `deadline_at`, `observed_at`,
`limiting_environment_id`, and the authenticated `check_path`. Verify the
signature and deduplicate attempts by delivery ID.

Use `--check-plan PLAN_ID --json` to see `overdue_webhook_delivery`, including
the delivery status and attempt count. Dispatch rechecks the reviewed schedule
revision, first-run phase, and receiver. Fetch `check_path` before escalating
an overdue notice to see the latest evidence. Apply retries return the saved
webhook choice.

### Check the first backup after a schedule change

```sh
gregale postgres backup-schedule orders --project shop \
  --check-plan PLAN_ID --wait --timeout 30m --json
```

Use the plan ID from the apply receipt. Without `--wait` the CLI reads the
current result once. With `--wait` it stops when the first backup reaches a
final state or after the timeout, which defaults to 30 minutes. A timeout
returns the latest result. A final status describes the backup outcome in
the response.

The check follows the exact schedule revision and UTC start from apply. It
shows when delivery began, when the archive was delivered, and when
verification finished. For a passing verification it compares actual
completion with each deadline recorded at review. `missed_headroom` means
the backup finished at or after a deadline or left less than the requested
margin. Later backups cannot change the result.

`delivery_failed` and `verification_failed` identify terminal failures.
`verification_unavailable` means the delivery was displaced or verification
was disabled before an automatic check could start. `superseded` means the
schedule changed or was disabled before the first delivery finished.
Changes applied before first-run tracking return `tracking_unavailable`.

For a pending first backup, `pending_diagnostics` provides the recorded reason,
observation time, phase start and age when known, and the last recorded
progress. A matching retry can include `next_retry_at`. During delivery,
the export state can show whether the worker queued the export, is running
it, or has finished the export and is waiting for delivery. During
verification, the evidence can show an occupied slot, a retry, or the
verification's recorded phase. `evidence_unavailable` means Gregale found no
more specific recorded explanation for this plan's pending phase.

Run `pending_diagnostics.follow_up.command_args` or read its `api_path`.
An admitted verification with a run ID points to that run's status. A
recorded delivery retry points to the current schedule. Other pending
results provide an exact recheck of the reviewed plan.

For CI, add `--require-headroom` to pass the step only when the reviewed
headroom was met.

```sh
gregale postgres backup-schedule orders --project shop \
  --check-plan PLAN_ID --require-headroom --wait --timeout 30m --json
```

The gate exits with code 0 for `passed` and code 1 for any other returned
verdict. If the wait times out after a successful status read, the CLI
exits with code 3 and prints the last result. In JSON mode, stderr reports
`backup_schedule_first_run_wait_timeout`. An observational lookup exits with
code 0 after successfully reading a verdict. Read `headroom_gate` for the
automation verdict and `status` and `error_code` for the outcome.

| Gate | First-run result |
| --- | --- |
| `passed` | Verification met the reviewed headroom. |
| `pending` | Delivery or verification can still progress. Poll for a later result. |
| `failed` | The run missed headroom or delivery or verification failed. |
| `unavailable` | The plan was unapplied or superseded, or verification evidence is unavailable. |

A delivered first run has three hours to enter verification. If that window
expires while the source is ready, the receipt reports
`verification_admission_timeout`. Any older verification keeps cleaning up.

Read `follow_up` after a failed or unavailable result. It supplies a stable
action code and exact CLI arguments. A failed verification points to its
recorded run. Delivery errors point to the current schedule and destination,
or offer a fresh backup preview for recognized retryable failures when the
caller has planning access. A missed margin suggests a read-only window
starting six hours before the reviewed UTC start and ending one minute
before it. The preview uses the reviewed minimum margin and the exact
protected environments covered by the review. A superseded plan points to
the current schedule. Any new refresh or schedule change goes through its
existing review and apply steps.

If email was requested, `notification.status` is `waiting` until the backup
reaches a final verdict and `queued` until delivery succeeds or stops.
`sent` includes the recorded acceptance time in `notification.sent_at`.
`failed` means delivery exhausted its retries, and `skipped` means there
was no eligible owner email at delivery time.

When the plan selected a webhook, `webhook_delivery` shows the receiver,
delivery ID, status, and attempt count. `waiting` means that the backup is
still running, and `queued` means that the final result is ready for the
webhook queue. `succeeded` records acknowledgment by the receiver and
includes `delivered_at`. `skipped` means the receiver lost eligibility
before Gregale queued the delivery. `unavailable` means the original
delivery record was removed. The remaining delivery states follow the app
webhook retry policy.

### List applied backup schedule changes

```sh
gregale postgres backup-schedule orders --project shop --history --limit 10 --json
```

History shows applied reviewed plans, newest first. Each entry includes the
previous and new daily UTC times, application timestamp, and recorded first
backup verdict. The revision is `active` when it is still configured,
`replaced` when another revision is configured, `disabled` when the schedule
is absent, or `unknown` when the receipt lacks matching revision tracking.

The default page size is 10 and the maximum is 20. Pass `next_cursor` as
`--cursor` with the same project, organization, and database reference to
read the next page. Use `first_run.command_args` or `first_run.api_path` to
open the evidence for a specific plan. Keep CI checks pinned to the
reviewed plan ID with `--check-plan PLAN_ID --require-headroom`.

The API serves history at
`GET /v1/projects/{slug}/backup-schedule-changes` and
`GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes`.
Both accept `database`, `limit`, and `cursor`.

### Find first-backup issues across a project

```sh
gregale postgres backup schedule issues --project shop --json
```

Each result points to one current reviewed schedule revision with missed
headroom, a delivery or verification failure, or unavailable first-backup
evidence. It includes the reviewed environments, `first_run_status`,
`headroom_gate`, and the exact `first_run.command_args` and `first_run.api_path`.
Use those arguments to see the evidence for the specific plan. Apply the
CI gate with `--check-plan PLAN_ID --require-headroom`.

A current first run also appears as overdue when it is still pending past
the earliest reviewed freshness expiry minus the requested minimum headroom.
At the expiry instant, a run with zero required headroom is already overdue.
The CLI shows the phase, deadline, elapsed time, and limiting environment.
JSON includes `issue_code: first_run_overdue`, `deadline_at`, `observed_at`,
and `limiting_environment_id`. A run with missing reviewed deadlines has
insufficient evidence for an overdue calculation. Use the exact first-run
check to read the recorded gate verdict.

The command evaluates up to 10 current reviewed revisions per page by
default. Set `--limit` from 1 to 20. Keep passing `next_cursor` via
`--cursor` until it is absent, including when a page has zero issues.
The command exits successfully when the read succeeds.

To triage the page in one read, pass `--diagnose`.

```sh
gregale postgres backup schedule issues --project shop --diagnose --json
```

Overdue rows include the same `pending_diagnostics` as the exact plan
check. The result shows the recorded reason, phase age, last progress, and
next retry when available. Keep `--diagnose` on subsequent pages to
continue receiving diagnostics.

For a retryable delivery failure, inspect `recovery` and follow
`recovery_next_step.command_args` or its read-only `api_path`. The exact
first-run lookup exposes the same action when recovery evidence is
available. With the required management scopes, an unstarted issue points
to the preview for that reviewed plan. An active or failed recovery points
to the linked receipt. A verified recovery points to the current promotion
backup recheck.

The personal API path is
`GET /v1/projects/{slug}/backup-schedule-issues`. The organization path is
`GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-issues`.
Both accept `limit`, `cursor`, and `diagnose=true`.

### Preview recovery for an exact backup schedule issue

Use the database and plan ID from schedule issues or history.

```sh
gregale postgres backup schedule recover orders --project shop --plan-id PLAN_ID --json
```

A `ready` preview identifies the existing refresh plan and private bucket.
After review, run `approval.command_args` or POST `approval.request` to
`approval.api_path`. Gregale checks the digest and links the admitted refresh
to the reviewed plan. Reuse the supplied operation ID and digest when retrying.

Read the linked attempt from the original plan ID.

```sh
gregale postgres backup schedule recover orders --project shop --plan-id PLAN_ID --status --json
```

The receipt reports `not_started`, `in_progress`, `verified`, or `failed`.
A verified receipt includes the archive and verification run IDs. The response
also shows the original first-run outcome and links to current environment
backup checks. Diagnosed issue pages include a recovery receipt and its exact
status lookup for retryable delivery failures. Gregale retains one recovery
attempt with each reviewed plan, including after the live schedule changes.

Add `--check-promotion` to evaluate the current saved promotion backup
policies for the reviewed environments in one read.

```sh
gregale postgres backup schedule recover orders --project shop --plan-id PLAN_ID --status --check-promotion --json
```

`promotion_recheck` reports each environment's current backup gate, verified
archives, and database blockers with exact read-only follow-ups. The
`reviewed_database_bound` field reports whether the original database is still
in the destination inventory. A complete check with no bindings satisfies
the backup gate. A missing or replaced environment reports
`reviewed_environment_changed`. With a disabled policy the row reports
`backup_policy_disabled`.

The CLI exits 0 when all reviewed backup gates pass and 1 when the
recheck is blocked or incomplete. The API accepts `check_promotion=true`
on the recovery status GET. Ordinary status reads return the receipt and
links. Promotion admission reevaluates its own destination and policy.

Use `--status --wait` to watch an admitted recovery. Set `--timeout` to bound
the wait, which defaults to 30 minutes. Add `--check-promotion` to check the
saved backup policies once the linked recovery is verified. If a catalog
read leaves the promotion evidence temporarily unavailable, the wait retries
within the same timeout.

```sh
gregale postgres backup schedule recover orders --project shop --plan-id PLAN_ID \
  --status --wait --timeout 15m --check-promotion --json
```

Wait mode returns a single JSON result with `wait.status` and the latest
receipt when available. `verified` exits 0. `not_started`, `failed`,
`promotion_blocked`, and `read_failed` exit 1. `timed_out` exits 3 and
`interrupted` exits 130. Use `wait.resume_command_args` after a timeout,
interruption, or read failure to resume with the same reviewed plan. The
wait reads the linked recovery and its backup policy evidence.

### Notify CI when a linked recovery finishes

Subscribe an app webhook in the reviewed project to
`postgres.backup.schedule_recovery.finished`. Include the receiver when
approving the reviewed recovery operation.

```sh
gregale webhook create --app ci-hooks --target-url https://ci.example.com/gregale \
  --event postgres.backup.schedule_recovery.finished
gregale postgres backup schedule recover orders --project shop --plan-id PLAN_ID \
  --yes --operation-id OPERATION_ID --plan-digest DIGEST \
  --recovery-webhook ci-hooks/WEBHOOK_ID --json
```

The receiver is saved with the admitted operation. Replay the same
operation with the original receiver or omit the receiver to read the
existing receipt. Gregale validates the receiver's project, URL, and event
subscription before dispatch.

The signed event carries `event_id`, `plan_id`, `project_id`, `database_id`,
`operation_id`, `status` (`verified` or `failed`), `finished_at`, and an
authenticated `status_path`. A failure also carries its `error_code` when
available. Verify the signature and deduplicate delivery retries by the
stable delivery ID. On `verified`, read `status_path` with
`check_promotion=true` before retrying a promotion. Use the existing
`--status --json` lookup to inspect `recovery.webhook_delivery` and its
attempt count.

The [Node receiver example](../examples/postgres-recovery-webhook/README.md)
uses `verifyPostgresRecoveryWebhook` and `checkPostgresRecoveryWebhook` from
`@gregale/sdk-node/preview`. It durably queues signed JSON and CloudEvents
deliveries and checks the exact linked recovery with an authenticated
client. Its `handoff` command uses the original promotion plan ID and saved
destination UUID to get a fresh, destination-specific MCP retry decision.
The example also includes a [GitHub release check](../examples/postgres-recovery-webhook/README.md#add-a-github-release-check)
that resolves the exact verified delivery from a saved release record and
reports the destination decision as a summary and JSON artifact.
For [hosted CI](../examples/postgres-recovery-webhook/README.md#run-the-release-check-on-a-hosted-runner),
receipt mode uses the saved record and the original MCP connection for a
fresh status lookup.

Use the same project paths with `/recovery-status?database=DATABASE` for status
and `/recovery/OPERATION_ID?database=DATABASE` for approval.

A `blocked` preview includes `first_run_not_retryable`, `schedule_unavailable`,
`schedule_busy`, `source_unavailable`, `destination_unavailable`, or
`recovery_already_started`.
A `superseded` preview reports `schedule_revision_changed`. Every preview
includes the exact `first_run` lookup. Previewing requires project and
PostgreSQL read access, PostgreSQL management, and storage write access.

The read-only API path is
`GET /v1/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-preview?database=DATABASE`.
For organizations use
`GET /v1/orgs/{organization}/projects/{slug}/backup-schedule-changes/{plan_id}/recovery-preview?database=DATABASE`.

### Review a backup refresh batch

Use the environment batch to review multiple stale databases under the
destination's saved policy. Inspect the plan and its private destinations
before applying it. Gregale rechecks authorization and scope as the batch runs.

```sh
gregale environment backup refresh plan shop production --json
gregale environment backup refresh apply shop production BATCH_UUID --plan-digest DIGEST --yes --wait --json
gregale environment backup refresh status shop production BATCH_UUID --json
```

To plan a batch before backups expire, set a warning window on the saved
policy and opt into at-risk selection. A passing backup qualifies when its
deadline is within the warning window and an idle schedule starts at or after
that deadline. The plan shows the expiry time, the scheduled start, and the
destination. Delivery of a replacement archive can temporarily block
promotion until verification and cleanup finish.

```sh
gregale environment backup refresh plan shop production --include-at-risk --json
gregale environment backup refresh apply shop production BATCH_UUID --plan-digest DIGEST --include-at-risk --yes --wait --json
```

When two or more stale databases qualify and the caller can plan the batch,
`backup-check` offers the exact command and MCP arguments in `batch_follow_up`.
When two or more passing databases qualify for an early refresh, the check
returns `ready` with exit code 0 and offers the opt-in preview in
`proactive_batch_follow_up` to callers who can plan the batch.
The batch advances in the background and its status includes the current
backup verdict once available. If a database acquires qualifying verified
evidence while it waits, the batch records `satisfied_by_verification_id`
for that item and moves on. An at-risk item needs a later verified expiry
than the one in the reviewed plan. In batches that include at-risk backups,
a passing replacement must also fall outside the current warning criteria,
including when the original archive was stale. Progress reports skipped
items in `satisfied_databases`.

The warning email shows the same per-database completion forecast for passing
scheduled backups in the warning window. It includes the expiry, the estimated
verification and cleanup range, and the sample count. When a forecast is
unknown, the email explains why. Gregale rechecks the estimate on each delivery
attempt using the current schedule and backup evidence.

The warning email offers an early batch preview when two or more passing
backups qualify at send time. Warning and expiry emails include the exact
`backup-check` command and commands to inspect the affected archives.

List active backup alerts for the selected organization with
`gregale --org north-team environment backup-alerts --json`. Omit `--org` for
the personal account. Each row includes the current warning or expiry,
earliest freshness deadline, and exact preview or check command. Gregale
rechecks recorded alert candidates in the caller's project scope. Follow
`next_cursor` with `--cursor` even when a page has no items. An incomplete
page returns `coverage_complete: false` and CLI exit code 1. To retry that
page, use the same cursor you sent with its request.

For scheduled backups in the warning window, the alert shows the database
name, freshness deadline, and estimated completion range with its sample
count. In JSON, read `completion_forecasts[].forecast` for the stable reason
and `follow_up` for an available single-database refresh preview. When the
forecast is `unknown`, use the alert's backup check command for current
evidence. If the primary `follow_up` is a batch preview, find that check
command in `backup_check_follow_up`.

### Review backup coverage across protected environments

```sh
gregale --org north-team environment backup-coverage --json
```

Use an organization-bound key for a shared organization. Omit `--org` for
your personal account. The report lists protected environments in your
project scope and counts statuses on each page. Follow `next_cursor` with
`--cursor` to continue.

Coverage uses the last scheduled evaluation for the current backup policy
and warning window. A row can be `healthy`, `warning`, `expired`,
`blocked`, `not_applicable`, `unmonitored`, `overdue`, or `unknown`.
Environments with the backup policy or its warning window off are
`unmonitored`. A changed policy needs a new check. The report includes the
last attempt, the last completed check for the current policy, and the next
scheduled check when available. A completed check can report blocked or
expired evidence. For current verification, run the row's read-only
`follow_up`. Use the per-environment `backup-check` verdict for promotion
readiness.

`coverage_complete` describes the inventory page. Check the individual
statuses for unavailable evidence or overdue evaluations. The CLI exits 1
on an incomplete page or request error.

### Follow an admitted backup batch

For an admitted batch, `backup-refresh status` shows the number of verified
backups, the active phase, and the earliest expiry from the reviewed at-risk
plan. The remaining-work range uses up to seven successful refreshes in the
last 30 days for each remaining database and its reviewed configuration. Gregale
needs at least three samples per database to estimate the serial work through
verification and cleanup. JSON exposes the range and its evaluation time in
`progress`. If the batch is waiting for capacity or the history is insufficient,
`estimate_status` is `unknown` and `estimate_reason` explains why. Use the
current backup verdict to decide whether to retry promotion. A batch that
still has work to start when three hours have passed since creation or the
latest item's completion ends as `blocked`. Its receipt retains the last
blocker in `code`, or reports `batch_admission_timeout` if no blocker was
recorded. The terminal receipt is available for 30 days.

### Verify destination health during environment promotion

Health-verified promotion of HTTP configuration snapshots is not enabled for
every account yet; contact support to use it.
Configure read-only GET/HEAD route-health probes for every workload first.
Both environments need active complete HTTP graphs, pinned configuration and
at least 21 minutes of revision retention; at most five project probes apply.

```bash
gregale environment preview shop --from staging --to production --sync-config --verify
gregale environment promote shop --from staging --to production --sync-config --verify --yes --wait --progress --timeout 25m
```

The server returns an accepted running operation. Two complete healthy rounds,
one minute apart, are required while candidates serve no normal traffic. Graph
and configuration then cut over atomically, followed by two new healthy rounds
before success. Probe requests preserve destination scope and pass only Gregale's own auth gates; your app's own auth still applies.
Use a dependency-checking application endpoint to test database access.

Inspect `gregale environment status shop PROMOTION_ID --to production`
for phase, verdict, deadline and bounded probe counts in JSON. Missing results,
authentication failures and unexpected HTTP responses remain unknown health.
Preflight has a ten-minute deadline and leaves the previous release active on
failure. Repeated post-cutover regressions with a healthy retained baseline
restore its graph, configuration and runtime variables. If baseline health cannot
be confirmed, or newer destination intent conflicts, status requires operator
action. A client timeout does not stop server processing; retries and daemon
restarts retain deadlines and checkpoints.

### Promote a complete HTTP service graph

Where complete-graph promotion is enabled for your account, use the same
`--sync-config --verify` command. Every declared destination dependency must belong to the complete project
HTTP graph, and required source binding keys must exist at the destination.
The server regenerates platform service URLs using the destination assignments
and transport; production keeps its own secrets and service caller grants.

Preview reports `destination_config_hash` and changed variable keys. The source
and destination input document diff remains visible separately. The resolved
document and runtime pins publish together. Configure a read-only frontend probe
that actually calls the API and validates its response. Private candidate callers
route to candidate peers before cutover; retained baseline callers keep their
previous peers afterward. A failing candidate API prevents cutover or triggers
the existing health rollback.

### Promote a release with a database expansion

Where migration promotion is enabled for your account, preview and submit
with:

```sh
gregale environment preview shop --from staging --to production --sync-config --verify --migrate
gregale environment promote shop --from staging --to production --sync-config --verify --migrate --yes --wait --timeout 35m
```

`--migrate` explicitly asserts that the source release's single declared
`release_command` is backward-compatible with the destination's current code.
Both environments must have complete pinned HTTP release graphs. Service graphs
also require the service graph admission switch. The command reuses the approved
source artifact with destination variables, secrets, migration credentials and
bindings. Source migration success does not authorize destination cutover.

The server first prepares dark candidates, then admits one durable release task.
The task has one minute from admission to start and at most ten minutes to run.
It must return an owned zero exit receipt before candidate and previous-version
HTTP checks begin. Existing health checks gate atomic graph/config cutover and
post-cutover success. A process restart resumes the same task; commands dispatched
without a confirmed exit become uncertain and are never replayed automatically.
Status includes the migration task ID, outcome and exit code. A destination input
change invalidates dispatch or cutover; preview again after resolving the change.

Migration commands can commit partial database changes even if they fail.
Rollback restores code and configuration; it leaves the schema expansion in
place. Destructive schema cleanup and multiple migration owners are unsupported.
For an uncertain outcome, inspect task logs and the destination database before
recovering it. New migration promotions are blocked while that outcome is
unresolved.

### Recover an interrupted promotion migration

Inspect the original task and destination database first. Keep private inspection
notes and supply their SHA256; Gregale does not upload those notes or run repair
SQL. Read the current health generation with `projects environments status`.

If the expected expansion is present and compatible with both releases:

```sh
gregale environment migration recover shop PROMOTION_ID --to production \
  --action resume --task-id TASK_ID --generation GENERATION \
  --database-state-checked --schema-compatible --evidence-sha256 EVIDENCE_SHA256 --wait
```

Recovery first requests scheduler teardown of the original VM. After its confirmed
acknowledgement, the server rechecks the original configuration/runtime pins and
starts a fresh health preflight. `--wait` waits for recovery acknowledgement;
`resumed` means promotion health continues, rather than that cutover has finished.
The original migration task remains failed or uncertain and is never replayed.

If repair code/configuration is required, publish a different complete snapshot
release without another migration, then complete a normal verified promotion into
the same destination. Close the old incident against that repair promotion:

```sh
gregale environment migration recover shop PROMOTION_ID --to production \
  --action resolve --replacement-promotion REPAIR_PROMOTION_ID \
  --task-id TASK_ID --generation GENERATION --database-state-checked \
  --evidence-sha256 EVIDENCE_SHA256 --wait
```

The repair promotion must already be succeeded, verified and currently active.
Fresh server-owned probes and runtime/configuration guards run again before
resolution. A repair can include the supported worker using `--workers` without
`--migrate`. The server rechecks current worker startup and consumer configuration,
and compares deliveries by that replacement before and after the recovery request.
Both windows need sufficient complete, healthy attempts; low traffic leaves recovery
verifying until its deadline. The old promotion remains failed, with a separate resolved receipt.
A matching `--request-id` retries the same decision; when omitted, the CLI derives
a stable ID from the request. Changed attestations with the same ID conflict.
Blocked attempts can use a new request and the current health generation.

An unreachable executor or missing runtime registration cannot be acknowledged as
stopped. Recovery waits until teardown is confirmed and expires safely if it
cannot be. There is no force option or automatic SQL retry.

### Promote APIs and queue workers together

Where worker promotion is enabled for your account, promote a complete pinned release containing HTTP services
and existing production push-queue workers:

```sh
gregale environment preview shop --from staging --to production --sync-config --verify --workers
gregale environment promote shop --from staging --to production --sync-config --verify --workers --yes --wait
```

Each production worker keeps its queue binding, consumer policy and credentials.
Its source artifact and non-secret variables follow the tested release. A source
worker without a variable snapshot needs a live runtime proof matching its current
variables and credentials. Each source and previous worker pair needs matching
worker execution settings and stop grace.
Verified environment promotion supports up to eight push workers, each with one
production queue consumer. Account worker-replica quotas still apply to the
retained, candidate and any running staging pools. All workers must pass startup
and baseline checks;
post-cutover delivery health is tracked independently. A healthy subset cannot
complete the release. A qualified regression restores the entire application after
all retained workers are ready. Existing jobs keep their original version pins.
Multiple consumers per worker, pull/job workers and sidecars remain unsupported.
Promoting several workers at once, and combined `--migrate --workers`
promotions, are not available yet.
Migration-incident resolution requires a verified repair promotion without a
migration, with fresh startup and delivery evidence for each replacement worker.

Candidates start without receiving production queue jobs. Cutover requires
every worker's configuration/startup proof, healthy baseline job evidence and the configured
HTTP probes. Graph/configuration and new-job admission switch together. Existing
jobs retain their original release through retries; retained workers remain
available for eligible outstanding pins within the normal retention limits.

After cutover, real worker delivery health and HTTP probes must agree before
success. Low queue traffic remains unknown and does not count as healthy. Status
includes worker readiness, job sample counts, backlog and verdict. A regression
can restore the captured graph/configuration only after every previous worker has
current startup proof. Changed bindings or newer production intent require
operator action. If an explicit rollback is waiting for worker startup, retry
the same rollback request once all retained workers are ready. Completed jobs and
other external effects are never undone.

Worker promotion is not enabled for every account yet; contact support to use
it.

### Abort or recover an environment promotion

Inspect `gregale environment status PROJECT PROMOTION --to ENV` for the
health generation and available operator action. For a health-gated HTTP promotion,
including supported production push workers:

```bash
gregale environment cancel shop PROMOTION_ID --to production --generation 7 --wait
# After a blocked restoration and dependency repair, inspect status again:
gregale environment recover shop PROMOTION_ID --to production --generation 12 --wait
```

Before cutover, abort keeps the destination graph/configuration selected, retires
owned unused candidates, and lets the scheduler drain their instances. After
cutover, abort requests fresh baseline-only checks before restoring the captured
graph/configuration and worker selection together. Two minute-spaced healthy HTTP
rounds and, for workers, current retained-worker startup proof and healthy real
job evidence are required. Unknown health and quiet workers cannot authorize a
switch. Existing jobs retain their first-admission deployment pins.

Each decision has a ten-minute server deadline. A blocked decision may be retried
with `recover` after inspecting status and fixing its cause. Recovery uses the
original baseline and artifacts; it does not extend retention or overwrite newer
destination intent. Migration incidents use `recover-migration` instead.

The CLI derives a stable request ID from the inspected generation, or accepts
`--request-id` with 32 lowercase hexadecimal characters. Replaying the same request
returns its durable receipt. A changed generation/action with that ID conflicts.
A local wait timeout leaves the server decision running. The API exposes POST
`.../promotions/{promotion}/abort` and `/recover`; Go, Node and Python SDKs include
the same request and receipt contract.

Promotion health checks now use durable due-time scheduling. Four reconciliation
slots are shared by updated APID instances, with at most two per account. A slot
prefers rollback and recovery while the others serve the oldest due work. Slow
checks can no longer keep every later promotion behind the same 20-record batch.
APID restarts retain pending work; abandoned claims become eligible after their
one-minute lease expires. Required sample intervals, health deadlines and release
retention remain unchanged. Existing scheduler quotas still govern every VM wake.

## Promotion admission

Verified environment promotions start immediately when capacity is available.
An account can run up to eight active promotions, within a platform-wide limit.
Excess requests wait durably with `status=running` and `health.phase=queued`;
the CLI displays the reason and wait deadline. Waiting lasts at most 15 minutes,
with up to 32 queued requests per account. These limits do not increase your application's resource quotas.

The status endpoint includes `health.admission.queued_at`, `wait_deadline`,
`reason`, and, once dispatched, `started_at`. Before dispatch, the health
checkpoint's timestamps describe waiting. Dispatch starts a fresh health window
only after checking that the approved inputs, including the backup policy,
are still current and the approved releases are still retained. The destination's
current backups must also pass the approved policy. While evidence is stale or
unavailable, the request stays queued with `health.admission.reason=backup_not_ready`.
A fresh verified backup under the same policy lets it start within the original wait
window. Changed inputs finish as conflicted and require a fresh preview and approval.
Expired waiting requests fail without starting workloads.

A full queue returns HTTP 429 with code `project_promotion_queue_full` and
`Retry-After: 5`. No promotion was accepted and the approval remains available.
Retry with the same idempotency key and approval while the preview is still valid.
Previously accepted keys continue to return their original operation.

Use the existing abort command with the current generation to cancel waiting,
including a queued migration. A local CLI wait timeout leaves the durable operation
running; use the printed status command to resume observing it. Rollback and
recovery continue while new starts wait.

### Promote artifacts with production secret changes

For a complete HTTP project, stage a destination-only secret rotation while
promoting the tested artifacts:

```sh
gregale environment promote shop \
  --from staging --to production --sync-config --verify --yes \
  --release-secrets-file production.json --wait
```

`production.json` maps workload names to complete proposed secret maps, for
example `{"api":{"TOKEN":"new-production-credential"}}`. Omitted workloads
inherit production secrets; an empty workload map removes its serving secrets.
Only existing application-owned persistent production secret keys are supported.
Migrations, workers, managed credentials, sidecars, explicit grants and reload
hooks are outside this mode.

Values go only to encrypted secret staging. Preview and approval bind immutable
version references and show secret key changes. Use the printed request ID with
`--release-secrets-request-id ID` to replay staging within 24 hours. Candidates
receive the proposed production versions, and rollback restores the previous
code, configuration and secret versions. Keep old external credentials valid for
the rollback window. Staging credentials are never copied to production.

Promoting with production secret changes is not available yet.
