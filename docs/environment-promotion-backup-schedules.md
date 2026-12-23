# Plan PostgreSQL backup schedules for protected environments

A promotion backup policy needs each destination database's latest verified
backup to stay within its maximum age. These commands preview a daily backup
time against that deadline, find a time with enough headroom, apply the change
after review, and follow the first backup under the new schedule, including
email and webhook notices and recovery when it fails.

## Preview a backup schedule time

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

## Compare a schedule across protected environments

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

## Find a backup schedule time in a UTC window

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

## Review and apply a backup schedule change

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

## Send a webhook when a first backup is overdue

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

## Check the first backup after a schedule change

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

## List applied backup schedule changes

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

## Find first-backup issues across a project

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

## Preview recovery for an exact backup schedule issue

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

## Notify CI when a linked recovery finishes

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

## Related

- [Require verified backups for environment promotions](environment-promotion-backups.md)
- [Check PostgreSQL before an environment promotion](environment-promotion-postgres-checks.md)
- [Environment promotion](environment-promotion.md)
- [Managed PostgreSQL](postgres.md)
- [Verify outbound Gregale webhooks](webhook-receiver-verification.md)
