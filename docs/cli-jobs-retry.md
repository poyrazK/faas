# Retry or replay failed Job tasks from the CLI

Retry one task in the newest run, or replay a run's unsuccessful tasks as a new
recovery run, and collect the outputs once it succeeds, without copying run IDs.

## Retry a task without copying the run ID

With a Job saved using `jobs defaults set`, retry a task in its newest run:

```sh
gregale job retry --task 2
gregale job retry --task 2 --wait
```

Override the saved Job with `jobs retry nightly-report --task 2`, or pin a run
with `jobs retry nightly-report RUN_ID --task 2`. An omitted run selects the
first run in Job history, including pending or successful runs. The CLI resolves
that selection once, verifies Job/run ownership, and sends one retry request to
that exact UUID. The server enforces task state and retry budget; the CLI does
not search older runs or automatically repeat a retry request. Inspect with
`jobs tasks --failed-only` first when choosing a task. `--wait` assesses the
whole run, including other tasks. Existing `jobs retry JOB RUN_ID TASK_INDEX`
syntax remains available. Saved task counts, result settings, and filters do
not apply to retry.

## Collect results after a task retry

```sh
gregale job retry --task 2 --results
gregale job retry nightly-report RUN_ID 2 --results --include '*.csv'
```

`--results` implies waiting for the whole run to succeed, then collects current
managed outputs into `./results/JOB/RUN_ID/`, with one subdirectory per task.
It uses the same selected UUID throughout and submits one retry request.
Matching saved artifact filters apply; explicit `--include` or `--exclude`
replaces that selection, while `--all-artifacts` ignores saved filters.
These filter options require `--results`. Saved task counts and the saved
run `results` preference do not automatically enable retry collection.

Existing matching files are verified and skipped. Conflicting files are not
overwritten. Failed runs, cancellation, and wait timeouts do not start
collection. Use `--wait-timeout` and `--poll-interval` to control waiting.
If waiting or collection fails after acceptance, follow the exact-run recovery
command in the output; it continues without submitting another retry.

## Replay unsuccessful tasks without copying the source run ID

```sh
gregale job replay
gregale job replay --wait
gregale job replay nightly-report latest --wait
```

An omitted Job uses the project-local Job default. An omitted run, or `latest`,
selects the first run in that Job's history, including pending or successful
runs. The CLI resolves it once and checks Job/run ownership before sending one
replay request for the selected UUID. The server checks replay eligibility;
the CLI does not search older runs or automatically repeat the request.
Replay creates a new linked recovery run. `--wait` follows that new run rather
than the source. `--wait-timeout` and `--poll-interval` control waiting.

Pin a source explicitly with `jobs replay-failed JOB RUN_ID`; explicit Job
names bypass local defaults. Saved task counts, collection preferences, and
artifact filters do not apply to replay. If submission has an uncertain
outcome, inspect run history before submitting again.

## Collect outputs from a replay recovery run

```sh
gregale job replay --results
gregale job replay nightly-report RUN_ID --results --include '*.csv'
```

`--results` implies waiting for the new linked recovery run to succeed, then
collects its current managed outputs into `./results/JOB/NEW_RUN_ID/`, with a
subdirectory per task. It collects from the recovery UUID returned by the one
replay request, rather than the source run or a later `latest` selection.
Matching saved artifact filters apply. Explicit `--include` or `--exclude`
replaces them; `--all-artifacts` ignores them. Filter options require
`--results`. Saved task counts and the run collection preference do not
automatically enable replay collection.

Matching existing files are verified and skipped; conflicts are not
overwritten. A failed recovery run, cancellation, or wait timeout does not
start collection. `--wait-timeout` and `--poll-interval` control waiting.
After acceptance, recovery commands continue waiting or collecting from the
same recovery UUID without submitting another replay. An uncertain submission
or an invalid acceptance response requires inspecting run history first.

## Related

- [Jobs from the CLI](cli-jobs.md), the overview
- [Read failed Job task logs](cli-jobs-failed-logs.md)
- [Run a Job and wait for it from the CLI](cli-jobs-run.md)
- [Inspect Job runs, tasks and outputs from the CLI](cli-jobs-inspect.md)
- [Job run results and artifacts](cli-job-results.md)
- [Recover Job runs](cli-job-recovery.md)
