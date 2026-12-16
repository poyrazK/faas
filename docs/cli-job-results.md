# Job run results and artifacts

After a Job run finishes, read its result, find the tasks that produced artifacts, and collect their outputs without copying run IDs.

## Guides

- [Find a Job run's artifacts](cli-job-results-find.md)
- [Collect Job results as part of a run](cli-job-results-collect.md)
- [Download Job artifacts](cli-job-results-download.md)
- [Check Job runs, tasks and attempts](cli-job-results-check.md)

## Next step after a successful run

When `jobs wait` or a command with `--wait` sees the run succeed, it prints the
next commands to inspect its tasks and artifacts. See [Next step after a
successful run](cli-job-results-find.md#next-step-after-a-successful-run).

## Find tasks that produced artifacts

`job tasks --artifacts-only` scans every task page and lists the tasks that
recorded artifacts. See [Find tasks that produced
artifacts](cli-job-results-find.md#find-tasks-that-produced-artifacts).

## List artifact names

`job artifacts JOB RUN TASK` lists a task's artifact names before you download
anything. See [List artifact names](cli-job-results-find.md#list-artifact-names).

## Inspect one attempt's manifest

`--attempt N` shows the manifest recorded by an earlier attempt. See [Inspect
one attempt's manifest](cli-job-results-find.md#inspect-one-attempts-manifest).

## Collect results as part of a run

### Run or wait, then collect selected results

`job run` or `job wait` with `--out-dir` and `--include` collects only the
selected artifacts when the run succeeds. See [Run or wait, then collect
selected
results](cli-job-results-collect.md#run-or-wait-then-collect-selected-results).

### Collect a run you already started

`job wait RUN_ID --out-dir` finishes waiting for an existing run and collects
it without submitting another. See [Collect a run you already
started](cli-job-results-collect.md#collect-a-run-you-already-started).

### Submit, wait and collect in one command

`--out-dir` on `job run` implies `--wait`: one command submits, waits and
collects. See [Submit, wait and collect in one
command](cli-job-results-collect.md#submit-wait-and-collect-in-one-command).

## Choose which artifacts to download

### Exclude names

Repeatable `--exclude` globs leave out artifact names you don't want. See
[Exclude names](cli-job-results-collect.md#exclude-names).

### Include names

Repeatable `--include` globs collect only the named artifacts across tasks. See
[Include names](cli-job-results-collect.md#include-names).

## Download artifacts

### A whole run

`job artifact download --all-tasks` downloads the current results of every task
in a run. See [A whole run](cli-job-results-download.md#a-whole-run).

### Output directory

Bulk downloads create a missing `--out-dir` after validating the run and its
manifests. See [Output directory](cli-job-results-download.md#output-directory).

### Preview before writing files

`--dry-run` lists every artifact's size, destination and status without writing
files. See [Preview before writing
files](cli-job-results-download.md#preview-before-writing-files).

### One task's artifacts

`--all` downloads every current artifact of one task into a directory. See
[One task's artifacts](cli-job-results-download.md#one-tasks-artifacts).

### Resume a failed download

`--resume` with the run UUID from the earlier receipt continues a bulk download
that failed. See [Resume a failed
download](cli-job-results-download.md#resume-a-failed-download).

### A single result

`job artifact download JOB RUN TASK NAME --out FILE` downloads one result. See
[A single result](cli-job-results-download.md#a-single-result).

## Check a run

### Run summary

`job status` shows a run's aggregate state, task counts and timestamps. See
[Run summary](cli-job-results-check.md#run-summary).

### Success check for scripts

`job status --check` exits 0 only when the run succeeded. See [Success check
for scripts](cli-job-results-check.md#success-check-for-scripts).

## Inspect tasks and attempts

### Every task

`job tasks --all` reads every task page of a run. See [Every
task](cli-job-results-check.md#every-task).

### Every attempt of one task

`job attempts --all` lists every retained attempt of one task, and
`--failed-only` keeps the unsuccessful ones. See [Every attempt of one
task](cli-job-results-check.md#every-attempt-of-one-task).

### Output from one attempt

`job logs --attempt N` reads the output of one retained attempt. See [Output
from one attempt](cli-job-results-check.md#output-from-one-attempt).

## Find runs by outcome

`job runs --status` filters run history by outcome. See [Find runs by
outcome](cli-job-results-check.md#find-runs-by-outcome).

## Show only failed tasks

`job tasks --failed-only` shows only failed, timed-out and out-of-memory
tasks. See [Show only failed
tasks](cli-job-results-check.md#show-only-failed-tasks).

## Using `latest`

`latest` selects the newest run in a Job's history, resolved once per command.
See [Using `latest`](cli-job-results-check.md#using-latest).

## Collect outputs from an exact saved Job run

`job resume --results` waits for an exact saved run to succeed and collects its
artifacts. See [Collect outputs from an exact saved Job
run](cli-job-results-collect.md#collect-outputs-from-an-exact-saved-job-run).
