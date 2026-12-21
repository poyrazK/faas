# Require verified backups for environment promotions

An administrator can require every promotion into a protected environment to
have a recent, verified portable backup of each bound PostgreSQL database.
This guide covers setting the policy, checking a destination before you
promote, reading the evidence a promotion was admitted with, and refreshing
stale backups in a batch.

## Require verified portable backups for promotions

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

## Inspect the backup evidence used at admission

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

## Check destination backups before preparing a promotion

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

## Review a backup refresh batch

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
`gregale --org north-team environment backup alerts --json`. Omit `--org` for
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

## Review backup coverage across protected environments

```sh
gregale --org north-team environment backup coverage --json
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

## Follow an admitted backup batch

For an admitted batch, `environment backup refresh status` shows the number of verified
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

## Related

- [Plan PostgreSQL backup schedules for protected environments](environment-promotion-backup-schedules.md)
- [Check PostgreSQL before an environment promotion](environment-promotion-postgres-checks.md)
- [Environment promotion](environment-promotion.md)
- [Managed PostgreSQL](postgres.md)
