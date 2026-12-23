# Resume a saved Job run

Run the saved Job, resume its most recently recorded run, open its overview,
keep recovery commands on your profile, and check whether a saved run is ready
to recover.

## Explicitly run the saved Job

`jobs run --saved-job --dry-run` explicitly uses the Job name and omitted
settings from `jobs defaults`, just like the existing name-omitted invocation.
Explicit flags override saved settings; explicit inputs suppress the saved
task count. Supply `--tasks N` or inputs when neither is configured.
`--saved-job` cannot be combined with a positional Job name. Missing or invalid
defaults fail before API access. Remove `--dry-run` to submit through the
existing run path; preview never submits a run.

## Resume the most recently recorded saved Job run

Use `gregale job resume --saved-job --latest` to observe the most recently
recorded local run for the Job in `.gregale/jobs.json`, on the current profile
and API. Add `--logs` to inspect failed-task logs, or `--results` to wait for
success and collect that exact run's artifacts. Saved task counts and result
preferences are not inherited by this selector; `--results` retains its existing
artifact-filter behavior.

New accepted-run records include `recorded_at`, a local UTC recording time.
Selection compares timestamps as instants, not UUIDs, file modification times,
or remote execution start times. Runs missing from local records are not
discovered. If any matching older record lacks a timestamp, or the newest
timestamp is tied, selection stops before API access and offers explicit UUID
choices. Existing records remain usable with `--run`; nothing is migrated or
resubmitted. Invalid records still fail full-store validation before filtering.

`--latest` requires `--saved-job` and cannot be combined with `--run`, `--list`,
`--overview`, `--forget`, or `--current-connection`. `--latest=false` keeps the
existing selection behavior. Human output identifies the selected UUID and
recording time. With `--json`, the action's stdout format is retained and a
`latest_recorded_run_selected` event containing the selected record is written
to stderr. The existing remote identity checks still apply before observation,
logs, or result collection. Selection does not submit or replay a run.

Preview that selection with `gregale job resume --saved-job --latest --dry-run`.
Add `--logs` or `--results` to preview those actions instead of waiting.
The report shows the selected UUID, recording time, configured connection,
action, applicable wait timing, and proposed results directory. No API calls,
waiting, downloads, or file writes occur. Remote status, identity, credentials,
destination safety, and artifact-filter rules are not verified by the preview.

The copyable `action_command` uses the exact Job and UUID, omitting automatic
selection and `--dry-run`, so a newly recorded run does not change its target.
It retains the current profile and relies on the API configuration/environment
when invoked; normal recovery still checks the recorded connection and identity.
JSON uses a single stdout report and emits no selected-run stderr event for
successful previews. Existing explicit `--run` (including prefixes), `--job`,
and unique-record selection can also be previewed. Legacy records remain
previewable by explicit UUID. Preview excludes record-maintenance and overview
modes; `--dry-run=false` retains the normal action. Ambiguous selections keep
their exact-run choice commands, including `--dry-run`, for offline review.

### Preview workflow recovery

Workflow recovery supports the same offline review:
`gregale workflow recover --run UUID --dry-run`, or add `--diagnose`
to preview reading diagnostics. `--workflow NAME` filters local records on the
current profile/API; repeated names across apps still require an exact UUID or
unique prefix. The report includes the recorded workflow, available app slug
and app ID, selected run, recording time when present, connection, action, and
applicable wait timing. App fields come only from the record, not linked context.

JSON contains a single preview report with `workflow`, optional `app`/`app_id`,
and the same `dry_run`, `selection`, `run_id`, `action`, `connection`, timing,
`action_command`, and `notes` fields as Job recovery previews. The command pins
the exact workflow name and UUID. Diagnostic previews omit wait timing.
Maintenance/overview options and timing flags with `--diagnose` remain invalid.
No authentication, API reads, waiting, or file writes occur, and remote identity
or diagnostics availability are not verified. Omit `--dry-run` for the normal
action; its existing server identity checks remain in place.

## Open the saved Job overview directly

The overview also displays the effective profile and API endpoint, including
where each setting came from. This helps distinguish a profile's configured
endpoint from a `GREGALE_API_URL` override without another context command. JSON adds
`connection` with the same source fields and `address_redacted`. Credentials,
query parameters, and fragments are removed from displayed URLs; malformed
addresses are hidden. This is configuration context captured before existing
overview reads, with no separate account/permission check or extra requests.

The overview now guides the next action using the observed run state. Active
runs offer waiting or cancellation preview. Failed/dead-letter/cancelled runs
offer unsuccessful-task inspection, matching logs, and a replay preview.
Succeeded runs retain result collection. All actions pin the effective profile
and resolved run UUID, including sampled failure logs; image/configuration
commands pin the profile too. Preview commands include `--dry-run` and read
current eligibility when executed. Generating actions adds no API requests or
recovery submissions, and the overview receipt shape remains unchanged.

Run `gregale jobs` to open the existing saved-Job overview: readiness, latest
run state, and useful next commands. It behaves like `gregale job overview`,
including JSON output, and performs only the overview's authenticated read
requests. With no saved Job, it reports the defaults path and setup/explicit-Job
examples without API calls or writes. Invalid preference files retain their
errors. Use `gregale jobs --help` for command help or `jobs overview JOB` for an
explicit Job. No interactive flow or new overview format is introduced.

## Keep collection recovery on the selected profile

Result collection already supplies commands to continue waiting or collect
outputs without submitting another run. Those commands now include the effective
`--profile`, including in JSON `resume_command` and `download_command` fields.
They retain the exact run UUID, destination, timeout/poll interval, artifact
filters, and existing resume behavior. Terminal-failure status commands and
incomplete-identity history commands pin the profile too.

The shared behavior covers `jobs results`, `jobs wait --out-dir`, `jobs run
--results`, retry/replay with results, and recorded recovery with results.
Collection requests, receipts, and exits remain unchanged, with no additional
API calls or local writes for guidance generation. API endpoint environment
overrides still apply when copied commands are run.

## Check saved Job recovery readiness

`gregale job defaults show` now reports local recovery readiness for the saved
Job name on the current profile/API, alongside saved task counts, result and
image-wait settings, artifact filters, and existing new-run guidance. JSON keeps
`defaults`, `path`, and `next_step`, and adds `recovery` with `status`, record-store
path, unverified connection details, matching-run count, and `latest_ready`.

Ready reports identify the latest recorded UUID/time and offer
`jobs resume --saved-job --latest --dry-run`. Missing matches show a
current-connection listing command. Missing or tied recording times show the
matching local list and a clearly labeled exact-UUID preview template. These
states are advisory and return zero. Unreadable or incompletely scanned stores
return nonzero with a structured report, omitting unknown counts and selected
UUIDs. Readiness applies to recovery of recorded runs, not admission of a new run.

The shared workflow/Job scanner validates the full store before filtering and
uses pinned regular-file reads bounded to 8 KiB each, 1000 JSON records, and
10000 directory entries. The check is offline and read-only; remote identity,
status, logs, artifacts, credentials, and access are not verified. New-run
guidance retains its existing behavior. Set/update receipts, preference
previews, clear behavior, and the project inventory remain unchanged. With no
saved Job defaults, `show` succeeds, displays the destination path and a setup
example, and skips recovery scanning. JSON returns `saved: false`, `path`,
`setup_command_template`, and `note`, without `defaults` or `recovery`. Replace
the example Job name and task count before saving. Invalid or unreadable Job
defaults still return an error.

## Related

- [Recover Job runs](cli-job-recovery.md), the overview
- [Preview a Job retry, replay or cancellation](cli-job-recovery-preview.md)
- [Preview changes to saved CLI settings](cli-job-recovery-settings.md)
- [Collect Job results as part of a run](cli-job-results-collect.md)
- [Jobs from the CLI](cli-jobs.md)
- [Job run results and artifacts](cli-job-results.md)
