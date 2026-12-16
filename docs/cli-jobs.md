# Jobs from the CLI

Run Jobs from the terminal: submit a run and wait for it, follow its progress, and save project-local defaults so everyday commands need fewer arguments.

## Guides

- [Run a Job and wait for it from the CLI](cli-jobs-run.md)
- [Save project-local Job defaults](cli-jobs-defaults.md)
- [Check that a Job is ready to run](cli-jobs-readiness.md)
- [Inspect Job runs, tasks and outputs from the CLI](cli-jobs-inspect.md)
- [Read failed Job task logs](cli-jobs-failed-logs.md)
- [Retry or replay failed Job tasks from the CLI](cli-jobs-retry.md)

## Follow a Job run

Pick a Job and run, or name them, and the CLI polls that exact run and prints
status and task count changes. Interrupting or timing out never cancels the
run. See [Follow a Job run](cli-jobs-run.md#follow-a-job-run).

## Wait for a Job image to become ready

Follow image preparation without starting a run: the wait returns when the
image is ready and reports preparation failures. See [Wait for a Job image to
become ready](cli-jobs-readiness.md#wait-for-a-job-image-to-become-ready).

## Submitting and waiting for a Job run

`--wait` on `job run`, `job retry` and `job replay` submits once and follows the
accepted run, with a 10m default wait and the same exit codes as `jobs wait`.
See [Submitting and waiting for a Job
run](cli-jobs-run.md#submitting-and-waiting-for-a-job-run).

### Collect Job results with one command

`jobs results JOB` collects the latest run's outputs into
`./results/JOB/RUN_ID/` unless you pass `--out-dir`. See [Collect Job results
with one command](cli-jobs-run.md#collect-job-results-with-one-command).

### Start a Job and collect its results

`--results` on a run implies waiting and collects artifacts from the run that
one submission returned. See [Start a Job and collect its
results](cli-jobs-run.md#start-a-job-and-collect-its-results).

### Save project-local Job defaults

Save a Job name, task count and other settings in `.gregale/jobs.json` at the
project root so later commands can omit them. See [Save project-local Job
defaults](cli-jobs-defaults.md#save-project-local-job-defaults).

### Remember the outputs you normally collect

Saved `--include` and `--exclude` patterns apply whenever results are collected
for the configured Job. See [Remember the outputs you normally
collect](cli-jobs-defaults.md#remember-the-outputs-you-normally-collect).

### Preview a Job run before submitting

`jobs run --dry-run` shows the effective tasks, overrides, waiting, destination
and filters without logging in or submitting. See [Preview a Job run before
submitting](cli-jobs-defaults.md#preview-a-job-run-before-submitting).

### Change one saved Job setting

`defaults update` changes one saved setting and keeps the rest. See [Change one
saved Job setting](cli-jobs-defaults.md#change-one-saved-job-setting).

### Check the latest Job status with fewer arguments

`jobs status` with no arguments reads the saved Job and its latest run, resolved
once. See [Check the latest Job status with fewer
arguments](cli-jobs-inspect.md#check-the-latest-job-status-with-fewer-arguments).

### Inspect tasks without repeating the Job and run

`jobs tasks` uses the saved Job and the latest run when you omit them. See
[Inspect tasks without repeating the Job and
run](cli-jobs-inspect.md#inspect-tasks-without-repeating-the-job-and-run).

### Read task logs with a shorter command

With `--task`, `jobs logs` defaults to the saved Job and its latest run. See
[Read task logs with a shorter
command](cli-jobs-failed-logs.md#read-task-logs-with-a-shorter-command).

### Inspect saved Job history

`jobs runs` without a Job name lists the saved Job's history, and
`--failed-only` filters it. See [Inspect saved Job
history](cli-jobs-inspect.md#inspect-saved-job-history).

### Inspect the saved Job and check image readiness

`jobs info --check` exits 0 only when the Job is active and its image is
ready. See [Inspect the saved Job and check image
readiness](cli-jobs-readiness.md#inspect-the-saved-job-and-check-image-readiness).

### Wait for image preparation before starting a Job

`--wait-ready` waits for the Job image to be ready before the single run
submission. See [Wait for image preparation before starting a
Job](cli-jobs-readiness.md#wait-for-image-preparation-before-starting-a-job).

### Remember image waiting for a Job

Save `--wait-ready` so runs of the configured Job wait for their image by
default. See [Remember image waiting for a
Job](cli-jobs-defaults.md#remember-image-waiting-for-a-job).

### See Job readiness and the latest run together

`jobs overview` shows the Job's state, image preparation and latest run
together. See [See Job readiness and the latest run
together](cli-jobs-readiness.md#see-job-readiness-and-the-latest-run-together).

### Understand the overview at a glance

The overview adds separate readiness and latest-run assessments, in human
output and JSON. See [Understand the overview at a
glance](cli-jobs-readiness.md#understand-the-overview-at-a-glance).

### Use the overview as a health check

`jobs overview --check` exits 0 only when the Job is active, its image is ready
and the latest run succeeded. See [Use the overview as a health
check](cli-jobs-readiness.md#use-the-overview-as-a-health-check).

### Correct common run argument errors

Run validation errors say how to fix missing defaults, filters without
collection, timing options without waiting and other mistakes. See [Correct
common run argument errors](cli-jobs-run.md#correct-common-run-argument-errors).

### Wait for the saved Job's latest run

`jobs wait` with no arguments follows the saved Job's latest run, resolved
once. See [Wait for the saved Job's latest
run](cli-jobs-run.md#wait-for-the-saved-jobs-latest-run).

### Recover from a failed readiness check

A failed `jobs info --check` or `jobs overview --check` suggests the next
command to run. See [Recover from a failed readiness
check](cli-jobs-readiness.md#recover-from-a-failed-readiness-check).

### Read all failed-task logs in one command

`jobs logs --failed-only` reads the current logs of every failed, timed-out or
out-of-memory task in a run. See [Read all failed-task logs in one
command](cli-jobs-failed-logs.md#read-all-failed-task-logs-in-one-command).

### Scan the failed-log summary

The failed-log output ends with counts of tasks found, logs read, empty or
truncated tails and logs that could not be read. See [Scan the failed-log
summary](cli-jobs-failed-logs.md#scan-the-failed-log-summary).

### Collect the remaining logs after an individual failure

Collection continues past individual read errors and lists the exact command
to read each missing log. See [Collect the remaining logs after an individual
failure](cli-jobs-failed-logs.md#collect-the-remaining-logs-after-an-individual-failure).

### Go directly from a failed run to its logs

Guidance after a failed run includes `jobs logs JOB RUN_ID --failed-only`. See
[Go directly from a failed run to its
logs](cli-jobs-failed-logs.md#go-directly-from-a-failed-run-to-its-logs).

### Collect results directly from successful-run guidance

Guidance after a successful run offers `jobs results JOB RUN_ID`. See [Collect
results directly from successful-run
guidance](cli-jobs-inspect.md#collect-results-directly-from-successful-run-guidance).

### Retry a task without copying the run ID

With a saved Job, `jobs retry --task N` retries a task in the newest run. See
[Retry a task without copying the run
ID](cli-jobs-retry.md#retry-a-task-without-copying-the-run-id).

### Collect results after a task retry

`--results` on a retry waits for the whole run to succeed, then collects its
outputs. See [Collect results after a task
retry](cli-jobs-retry.md#collect-results-after-a-task-retry).

### Replay unsuccessful tasks without copying the source run ID

`jobs replay` with the Job and run omitted replays the saved Job's newest run
as a new recovery run. See [Replay unsuccessful tasks without copying the
source run
ID](cli-jobs-retry.md#replay-unsuccessful-tasks-without-copying-the-source-run-id).

### Collect outputs from a replay recovery run

`--results` on a replay waits for the recovery run to succeed, then collects its
outputs. See [Collect outputs from a replay recovery
run](cli-jobs-retry.md#collect-outputs-from-a-replay-recovery-run).

### Inspect earlier task attempts without copying run IDs

`jobs attempts --task N` lists a task's earlier attempts in the saved Job's latest run. See
[Inspect earlier task attempts without copying run
IDs](cli-jobs-inspect.md#inspect-earlier-task-attempts-without-copying-run-ids).

### List task outputs without copying run IDs

`jobs artifacts --task N` lists a task's outputs in the saved Job's latest run. See [List task
outputs without copying run
IDs](cli-jobs-inspect.md#list-task-outputs-without-copying-run-ids).

### Download a named task output without copying run IDs

`job artifact download --task N` downloads one named output from the saved Job's latest run. See
[Download a named task output without copying run
IDs](cli-jobs-inspect.md#download-a-named-task-output-without-copying-run-ids).
