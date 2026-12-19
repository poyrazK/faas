# Rehearse app recovery from a PostgreSQL restore

A restore drill proves that a point in time can be restored and queried. An
app recovery rehearsal goes one step further: it restores a copy, starts an
isolated instance of your serving release on the copy's read-only credential
and checks that one GET path returns the response body you expect. Hosted
rehearsals are not available in every workspace yet; ask your platform
operator. This guide shows how to plan a rehearsal with an expected response
body, verify that the probe path works on the live deployment first, and read
the app recovery evidence the rehearsal leaves behind. The restore drills it
builds on are described in [Run PostgreSQL restore drills](postgres-restore-drills.md).

## Plan an app recovery rehearsal

Start with a bound database and app. For the first rehearsal, supply a GET
path that reads from the database and a file containing the expected response
body.

```sh
gregale postgres rehearsal plan orders --app checkout \
  --point-in-time latest --path /internal/recovery-proof \
  --expect-body-file testdata/recovery-proof.json --json > rehearsal.json
```

`--expect-body-file` hashes the file locally and saves only the SHA-256 in the
plan. Use a regular UTF-8 file up to 4096 bytes, the hosted response check's
body limit. The digest includes every byte, including a trailing newline.
Provide `--expect-sha256` instead when you already have the digest.

`latest` uses the rehearsal restore preflight and records an exact
timestamp in `point_in_time`. When the provider cannot confirm historical
coverage, the plan evaluates a candidate against the configured retention
window. The isolated restore tests whether history is available at that
point. Supply an exact RFC3339 timestamp to review a particular point.

For repeat rehearsals, `--probe-from last-passing` selects the last completed
passing HTTP check for the same app, bound database and environment.

```sh
gregale postgres rehearsal plan orders --app checkout --env staging \
  --point-in-time latest --probe-from last-passing --json > rehearsal.json
```

`--probe-from` also accepts a specific rehearsal UUID. It supplies the saved GET
path and expected body hash. Choose one source for the probe. The plan
records the resolved UUID in `probe_source_run_id` and reviews the current
release, binding and restore point. The saved probe can come from an older
passing run when a newer attempt failed or is still running. A recreated
environment needs its own passing rehearsal. If no reusable probe is available,
`rehearsal_probe_missing` returns `probe_setup` with the CLI flags and MCP
fields for a first probe. A plan without probe inputs returns the same hint
under `http_check_required`.
Review the new plan before approving a hosted run.

Use `--env staging` or the app's named environment to pin its project and
environment IDs in the plan. For a company database, select its organization
with `gregale --org` when planning. The plan checks a single serving
deployment, one runtime PostgreSQL binding,
and the database's restore eligibility and branch capacity. A release-only migration
binding can coexist with the runtime binding. If the release or binding changes
while planning, request a fresh plan.

The command reads metadata and returns two verdicts. The JSON `status`
describes the release, binding and restore-point preflight. After those checks
pass, `admission` reports whether the hosted runner can accept the proposed
workload. It includes `status`, `code`, `detail` and `next_action`.
Use `execution_status: requires_approval` to identify a plan ready for operator
review. Follow the reason and next action when admission is `blocked` or
`unknown`.

The plan reports observed branch and developer environment capacity when
available. A ready admission includes the runtime configuration fingerprint
of the serving release. Submission rechecks that fingerprint and reserves
resources against the current limits. Save the plan as `rehearsal.json`, review
its inputs and verdicts, then approve the run. Regenerate older plans to start
a new rehearsal with a reviewed fingerprint.

```sh
gregale postgres rehearsal run --plan rehearsal.json --yes \
  --run-id "$RUN_ID" --wait --timeout 25m --json
```

The hosted runner supports personal workspace apps in the default scope or
a named project environment. Choose one retained HTTP workload and one native
PostgreSQL runtime binding. The release must start without a migration command
or other workloads. GitOps-managed releases need separate qualification. The
isolated app uses the restored copy's read-only credential. The copy uses
standard branch capacity and metering. The app receives one private GET
check and the receipt records its status, body hash match, elapsed time and
cleanup. A failed HTTP check still triggers cleanup.

Supply a lowercase UUID for `RUN_ID` that CI can reuse on retries. Gregale
generates one if you omit `--run-id`. The wait budget begins after submission
and defaults to 25 minutes. `run --wait` and `status --wait` exit `0` for a
passing HTTP check with completed cleanup, `2` for a failed or interrupted
check or a changed named source after cleanup, and `3` when the wait deadline
expires.

JSON includes the latest confirmed receipt and sets `wait_status` to
`complete` or `timed_out`. If a status read fails after submission,
`run --wait` keeps that receipt with `wait_status: incomplete`. Use the
returned ID to resume tracking the same run.

```sh
gregale postgres rehearsal status "$RUN_ID" --app checkout --wait --timeout 25m --json
```

If the API reply leaves submission unconfirmed, `run --json` returns the
attempted ID with `wait_status: submission_unconfirmed` and
`next_action: retry_submission`. This includes IDs generated by the CLI.
Repeat the original submission with the same plan and `--run-id`.

Named receipts include `project_id`, `environment_id` and `source_status`.
A changed or recreated environment keeps its original receipt and reports
what changed. Use `failure_phase`, `source_code` and `next_action` to decide
what to do next. Ask your platform operator if hosted rehearsals are
available in your workspace.

## Verify the rehearsal probe on the live deployment

```sh
gregale postgres rehearsal probe verify --plan rehearsal.json --json
```

This optional check sends one owner-authorized GET to the deployment and
environment pinned in the saved plan. It requires deploy access and can wake
the app and execute the handler. The result reports the HTTP status and exact
body hash match without including the response body. It uses no restore branch
capacity and saves no rehearsal receipt.

The result describes the live deployment. Its response can differ from what the
app should return at the selected restore point. Use the isolated rehearsal to
verify recovery. The live check exits `0` for a match, `2` for a hash mismatch,
non-2xx status or truncated body, and `5` when the reviewed deployment changes.
Other request failures use the standard CLI error codes.

## Check app recovery evidence

```sh
gregale postgres rehearsal check orders --app checkout --env staging --max-age 24h --json
```

Use this read-only check in CI to qualify the app's newest rehearsal against
the current environment identity, serving release, configuration and database
binding. It passes when the HTTP check succeeded within the requested age and
cleanup completed. A newer failed, pending or stale attempt blocks the gate.
The command exits zero for a pass and nonzero for all other verdicts.

JSON includes the newest attempt, the last completed passing receipt when
available, and a reason code and next action. A passing verdict contains
`evidence_run_id` and `evidence_age_seconds`. An older passing receipt remains
visible through `last_success` while a newer attempt needs attention. To use a
receipt for an exact restore point, pass its ID to the restore-switch preview.

## Related

- [Managed PostgreSQL](postgres.md)
- [Run PostgreSQL restore drills](postgres-restore-drills.md)
- [Schedule PostgreSQL restore drills with row checks and release policies](postgres-restore-drill-schedules.md)
- [Monitor PostgreSQL recovery](postgres-recovery-monitoring.md)
- [Undo bad data: restore and switch an app](postgres-restore-and-switch.md)
