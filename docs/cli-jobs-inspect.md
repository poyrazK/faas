# Inspect Job runs, tasks and outputs from the CLI

Read a Job's latest status, its tasks, run history, earlier task attempts and
task outputs without copying run IDs between commands.

## Check the latest Job status with fewer arguments

```bash
gregale job status
gregale job status nightly-report
gregale job status --check --json
gregale job status nightly-report RUN_ID --check
```

Without arguments, `jobs status` reads the saved Job name from project-local defaults. With a Job name but no run reference, it selects `latest`. Latest selection happens once; the summary and follow-up commands refer to that exact UUID. Explicit Job/run targets do not read local defaults. Missing or invalid defaults are reported before API requests when no Job is supplied. Status remains read-only and preserves the existing run JSON shape. `--check` exits successfully only for a recorded `succeeded` run, without waiting or submitting anything.

## Inspect tasks without repeating the Job and run

```bash
gregale job tasks
gregale job tasks --failed-only
gregale job tasks --artifacts-only
gregale job tasks nightly-report --all
gregale job tasks nightly-report RUN_ID --failed-only
```

Without positionals, `jobs tasks` uses the saved Job name. An omitted run reference defaults to `latest`, resolved once; pagination, log, and artifact follow-up commands use that exact UUID. Explicit Job/run targets do not read local defaults. Existing pagination, failed-task filtering, artifact-name filters, JSON task records, and interactive behavior remain available. Task inspection uses only the saved Job name, not the saved task count, results preference, or collection filters; pass artifact filters explicitly with `--artifacts-only`. Missing or invalid defaults are reported before API requests when no Job is supplied. This command remains read-only and does not download artifacts or create files.

## Inspect saved Job history

```bash
gregale job runs
gregale job runs --failed-only
gregale job runs --failed-only --all
gregale job runs nightly-report --status succeeded
```

Omitting the Job name uses the project-local saved Job; an explicit name bypasses local defaults. Existing limits, offsets, all-page traversal, and JSON run records retain their behavior. `--failed-only` filters fetched history to `failed` and `dead_letter` runs and cannot be combined with `--status`; cancelled runs are excluded. Filters apply to the fetched pages, so use `--all` to scan subsequent pages. Human follow-up commands retain the selected Job and history filter. This command is read-only and does not resolve `latest`, inspect task logs, submit runs, or collect outputs. Missing or invalid defaults stop an omitted-name command before API requests.

## Collect results directly from successful-run guidance

Successful run guidance from `jobs status`, `jobs wait`, and `jobs runs` (including `--status succeeded`) now offers `jobs results JOB RUN_ID` alongside artifact discovery. Commands preserve the current profile and exact returned run UUID. History guidance remains capped at three unique succeeded runs and indicates how to inspect the remaining runs. No extra requests are made and no outputs are downloaded automatically. Executing the suggested results command uses its existing run-specific destination, matching local collection filters, and verification of existing files. Success does not guarantee recorded artifacts; Jobs with no managed outputs create no result folders. Existing status, waiting, and history JSON shapes remain unchanged.

## Inspect earlier task attempts without copying run IDs

```sh
gregale job attempts --task 2 --failed-only --all
gregale job attempts nightly-report --task 2
gregale job attempts nightly-report RUN_ID --task 2 --limit 20
```

With `--task N`, an omitted Job uses the project-local Job default, and an
omitted run uses `latest`. The newest run is resolved once; all attempt pages
and retained-output guidance use that same UUID. Explicit Job names bypass
local defaults. Saved task counts, result preferences, and artifact filters do
not apply to attempt inspection. A task index is required and must be
nonnegative; do not combine `--task` with a positional task index.

Existing `jobs attempts JOB RUN_ID|latest TASK_INDEX` syntax, JSON output,
`--failed-only`, `--all`, `--limit`, and `--offset` remain available. Attempt
history contains retained terminal outcomes; active or expired attempts may
not appear. This command reads metadata without fetching logs, downloading
artifacts, or retrying tasks.

## List task outputs without copying run IDs

```sh
gregale job artifacts --task 2
gregale job artifacts --task 2 --attempt 1
gregale job artifacts nightly-report RUN_ID --task 2 --include '*.csv'
```

With `--task N`, an omitted Job uses the project-local Job default, and an
omitted run uses `latest`. The CLI resolves the newest run once; metadata reads
and current-output download guidance use that same UUID. Explicit Job names
bypass local defaults. Saved artifact filters do not apply to this inspection;
use explicit `--include` or `--exclude` to filter names. Task indexes must be
nonnegative. Do not combine `--task` with a positional task index.

The existing `jobs artifacts JOB RUN_ID|latest TASK_INDEX` syntax and JSON
output remain available. `--attempt N` inspects retained metadata only; it
does not fall back to current outputs when an attempt is missing. Listing
reads metadata without downloading files or requesting signed download URLs.

## Download a named task output without copying run IDs

```sh
gregale job artifact download --task 2 report.csv --out report.csv
gregale job artifact download nightly-report --task 2 report.csv --out report.csv
gregale job artifact download nightly-report RUN_ID --task 2 report.csv --out report.csv
```

For a single artifact, `--task N` allows an omitted Job to use the project-local
Job default and an omitted run to use `latest`. The newest run is resolved
once and that UUID is used for the artifact request and receipt. Explicit Job
names bypass local defaults. Saved task counts, result preferences, and
artifact filters do not apply. Use `--out NEW_FILE` with an existing parent
directory; existing files and symlinks are not overwritten. Download still
verifies the artifact's name, size, and SHA-256.

`--task` requires a nonnegative index and cannot be combined with a positional
task index, `--all`, or `--all-tasks`. Existing single-artifact and bulk
positional syntax remains available. For an artifact name starting with a
hyphen, place flags first and the artifact after `--`:

```sh
gregale job artifact download --task 2 --out ./saved.csv -- -report.csv
```

## Related

- [Jobs from the CLI](cli-jobs.md), the overview
- [Read failed Job task logs](cli-jobs-failed-logs.md)
- [Retry or replay failed Job tasks from the CLI](cli-jobs-retry.md)
- [Save project-local Job defaults](cli-jobs-defaults.md)
- [Job run results and artifacts](cli-job-results.md)
- [Recover Job runs](cli-job-recovery.md)
