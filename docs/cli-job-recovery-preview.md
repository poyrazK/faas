# Preview a Job retry, replay or cancellation

Check what a task retry, a replay or a cancellation would do before anything
changes, and follow the guidance when a preview is blocked.

## Preview Job cancellation

Queued/running `jobs runs` and `jobs status` output now offers the exact-run
cancellation preview beside `jobs wait`. This also works in history filtered
with `--status queued` or `--status running`. Commands pin the current profile
and displayed run UUID and include `--dry-run`, so they inspect without
cancelling. Guidance remains bounded to three failed/active groups with an
overflow count, uses already fetched data, and leaves JSON output unchanged.

Run `gregale job cancel nightly-report RUN_UUID --dry-run` with an exact UUID
to inspect a cancellation target before sending a request. The preview verifies
Job/run ownership, displays status and task counts, and explains that cancellation
stops pending work and requests termination of running tasks without undoing
effects they already produced. Queued/running sources offer a profile-pinned
command for that exact run. Terminal sources return a successful nothing-to-cancel
report without a cancellation command. All reports offer exact-run status
inspection; JSON includes `would_cancel` and observed counts.

This requires login and two read-only API requests. No cancellation, record,
directory, or result file is created. A preview is an observation, not a
reservation; the run can change before cancellation is submitted. Missing Job
or UUID arguments, unsafe targets, mismatched identities, unknown statuses,
invalid counts, and read failures return nonzero without a partial preview.
Use the generated cancellation command to act after review. `--dry-run=false`
retains ordinary cancellation behavior; there are no added prompts.

## Preview a single task retry

When a retry or replay preview is blocked, read its next-step guidance instead
of reconstructing another command. Budget/window-blocked retries offer retained
attempts for the selected task and a linked replay preview for all unsuccessful
inputs. The latter may also be blocked and retains effective wait/results/filter
options. Other task states offer exact-run status inspection. Replay blockers
offer source status, Job/image information, or all source task outcomes.

Human output labels these as inspection/preview commands; JSON exposes optional
`next_steps` entries containing `reason` and `command`. Commands pin the current
profile and source UUID wherever applicable, use no moving `latest` selector,
and perform no mutations. Guidance is generated from the existing observations
without extra requests. Eligible reports and non-preview actions are unchanged.

Human `gregale job tasks --failed-only` output now includes exact-run retry
preview commands beside log and retained-attempt commands. The first three
displayed failures get copyable commands with `--task N --dry-run`; a count
explains remaining failures. Commands pin the current profile and resolved UUID,
so a newer run cannot change the preview target. Guidance uses already fetched
tasks and sends no additional API requests. `--json` task rows are unchanged.

Use `gregale job retry --task 2 --dry-run` with saved Job defaults, or
`gregale job retry nightly-report latest --task 2 --dry-run`, to inspect one
task before retrying. The positional form with an exact run UUID also works.
The preview resolves the target once, reads task state, and shows attempts,
remaining retry budget, capped backoff, and any flexible start-window blocker.
The remaining budget counts attempts permitted by the current retry policy;
it does not guarantee eligibility when task state or the start window blocks it.

Add `--wait` or `--results` to preview follow behavior and effective artifact
filters. Eligible observations provide an exact-run retry command; blocked ones
return zero with `observed_eligible: false` and no command. Reads, identity,
pagination, or task lookup failures return nonzero without a partial preview.
This requires login and read-only API access. It sends no retry request and
creates no accepted-run record, result directory, or file. The server rechecks
image readiness, policy, current limits, and task state on execution. Retrying
may repeat input effects; waiting and collection assess the entire run.

## Preview a Job replay without starting it

Human `jobs runs` and `jobs status` output includes a replay-preview command
for failed or dead-letter runs beside task/log inspection guidance. It pins the
current profile and displayed run UUID, so it does not select a newer run later.
Failure-filtered history uses the same bounded guidance: up to three run groups,
with a count for the rest. Generating commands adds no reads or writes and does
not establish replay eligibility. JSON output remains unchanged; running the
`--dry-run` command reads current replay eligibility without creating a run.

Run `gregale job replay nightly-report latest --dry-run` to inspect the
newest remote source run before replaying unsuccessful inputs. Omit the Job to
use saved Job defaults, or provide an exact source UUID. Add `--wait` or
`--results` and their normal options to preview the subsequent follow/collection
behavior. Effective result filters are included in the generated replay command.

The preview reads Job/run identities and all task pages, then reports counts,
source execution settings, and observed eligibility. A terminal source with
unsuccessful tasks and the same ready image digest offers an exact-UUID replay
command; otherwise the report lists blockers. No replay request, accepted-run
record, directory, or result file is created. Invalid or incomplete source data
fails without a partial report. Complete blocked previews return zero with
`observed_eligible: false` in JSON. The preview requires login and read-only API
calls; it is not a reservation, and the server checks current eligibility and
limits when replay is requested. Replayed inputs execute again and may repeat
effects. Results paths use `NEW_RUN_ID` as a clearly labeled placeholder.

## Related

- [Recover Job runs](cli-job-recovery.md), the overview
- [Find unsuccessful Job tasks and their logs](cli-job-recovery-unsuccessful.md)
- [Resume a saved Job run](cli-job-recovery-resume.md)
- [Jobs from the CLI](cli-jobs.md)
- [Job run results and artifacts](cli-job-results.md)
