# Collect Job results as part of a run

Collect artifacts when a run finishes, whether you submit it, wait for one
already running, or resume a saved run, and choose which artifact names to keep.

## Collect results as part of a run

### Run or wait, then collect selected results

To run or continue a job while collecting only selected results:

```sh
gregale job run nightly-report --tasks 10 --out-dir ./results --include '*.csv'
gregale job wait nightly-report RUN_ID --out-dir ./results --include '*.csv' --include 'summary.json'
```

Repeatable `--include` requires `--out-dir` and uses the same case-sensitive
artifact-name glob matching as bulk downloads. Any pattern match includes the
artifact. Invalid patterns and missing output-directory options fail before
API calls, including before job submission. Filtering is local and is not sent
in the job request. Unmatched artifacts are reported as `skipped_filter` and do
not cause local conflicts or directory writes; no matches succeeds without
downloading files. All recorded manifests are still validated.

The combined receipt includes `include` even if waiting fails, and the nested
artifact receipt includes the same patterns after collection starts. Commands
to continue waiting or downloading retain every quoted pattern, the resolved
UUID, profile, and directory. `jobs wait --out-dir` continues to verify and skip
matching existing files, only for selected artifacts. Commands without filters
retain their existing JSON shape and behavior.

### Collect a run you already started

To finish waiting and collect an existing run without submitting another:

```sh
gregale job wait nightly-report RUN_ID --out-dir ./results
```

`latest` is also accepted and resolves once before waiting; every subsequent read
and recovery command uses that UUID. The command checks run/Job/account identity,
waits for success, then collects whole-run artifacts using resume verification:
matching existing regular files are verified and skipped, missing files are
downloaded, and mismatches or symlinks fail without overwriting anything. Missing
output directories are created after validation. Failed/cancelled/dead-letter
runs, timeout, or interruption do not start collection. `--timeout` and
`--poll-interval` control waiting; collection has a separate five-minute deadline.
`--out-dir` is available for explicit targets and is not supported with
`--interactive`. Destination validation happens before API requests.

JSON emits the same combined wait/download receipt as `jobs run --out-dir`.
Wait-phase errors preserve the last observed run (or just its selected identity
if no read succeeded) and provide a command including the output directory.
Collection errors provide a download-resume command. `jobs run --out-dir`
recovery commands now also include `jobs wait ... --out-dir`, so an interrupted
wait can finish collection in one step. Plain `jobs wait` output and exit codes
remain unchanged. No submission or retry request is made by this command.

### Submit, wait and collect in one command

To submit once, wait, and collect results with one command:

```sh
gregale job run nightly-report --tasks 10 --out-dir ./results
```

`--out-dir` implies `--wait` and accepts `--wait-timeout` and `--poll-interval`.
The destination path is inspected without creating directories before submission;
invalid paths and wait options fail before any POST. After one accepted submission,
Gregale waits for the exact returned run UUID. Only a succeeded run starts whole-run
artifact collection into `task-INDEX/` directories, using all the usual destination,
manifest, size, and SHA-256 checks. The wait defaults to ten minutes; artifact
collection has a separate five-minute deadline. A valid empty result succeeds
without creating directories. External artifacts are reported but not downloaded.

Job failure, wait timeout/interruption, and collection failure return nonzero.
Receipts preserve the accepted run and offer commands to wait, inspect, or collect
that exact run without submitting again. Failed runs can be collected separately
if their recorded outputs are useful. Download failures preserve verified files
and provide a bulk `--resume` command. JSON emits one combined receipt containing
`run`, `exit_code`, `phase` (`wait` or `download`), `download_command`, an optional
`resume_command`/`error`, and nested `artifacts` when collection produced a receipt.
Ordinary run and `--wait` output without `--out-dir` remains unchanged. The output
path is local and is not included in the job submission request.

## Choose which artifacts to download

### Exclude names

To omit unwanted artifact names:

```sh
gregale job artifact download nightly-report latest --all-tasks --include '*.csv' --exclude 'debug-*.csv' --out-dir ./results
gregale job run nightly-report --tasks 10 --out-dir ./results --exclude 'debug-*'
gregale job wait nightly-report RUN_ID --out-dir ./results --exclude 'debug-*'
gregale job tasks nightly-report latest --artifacts-only --exclude 'debug-*'
gregale job artifacts nightly-report RUN_ID 0 --attempt 2 --exclude 'debug-*'
```

Repeatable `--exclude` uses the same case-sensitive artifact-name globs as
`--include`. Inclusion defaults to all names when no include patterns are given;
otherwise any include match selects a name. Any exclude match then removes it,
even if an include pattern also matched. Exclusion patterns are validated before
API calls or submission. Bulk downloads require `--all` or `--all-tasks`, automatic
collection requires `--out-dir`, and task discovery requires `--artifacts-only`.
Single-artifact downloads reject exclusion patterns.

Excluded artifacts are `skipped_filter` in download/preview receipts and are omitted
from listing and task-discovery counts. They are not inspected locally, verified,
or downloaded, do not cause destination conflicts, and do not contribute to byte
totals or directory creation. All considered manifests are still validated. Both
filter lists are preserved in JSON (`include`/`exclude` when provided), listing,
download, wait, and resume commands. Historical listings remain metadata only.
No selected artifacts succeeds with no downloads or directory writes. Without
exclusion patterns, existing output and JSON retain their previous behavior.

### Include names

To collect only selected artifact names across tasks:

```sh
gregale job artifact download nightly-report latest --all-tasks --include '*.csv' --include 'summary.json' --out-dir ./results
```

Repeatable `--include` is available with `--all` and `--all-tasks`, including
`--dry-run` and `--resume`. An artifact is included when its name matches any
pattern; matching is case-sensitive and supports `*`, `?`, and character classes.
Patterns apply to names, not URIs or paths. Quote patterns to prevent shell
expansion. Empty, malformed, slash-containing, or NUL-containing patterns fail
before API requests. Single-artifact downloads reject this option.

Unmatched artifacts are reported as `skipped_filter` and are not inspected,
verified, or downloaded. Matched external artifacts remain `skipped_external`.
All recorded manifests are still validated before guidance/transfers. Only
matching managed artifacts participate in destination conflicts, byte totals,
and directory creation. No matches succeeds with no download or directory
writes. Filtered receipts include the `include` patterns and `skipped_filter`
counts; preview and recovery commands retain every quoted pattern and the
resolved UUID/profile. Downloads without `--include` retain their existing
behavior and JSON shape. `jobs run`/`jobs wait` automatic collection also accepts these filters
when `--out-dir` is provided.

## Collect outputs from an exact saved Job run

`gregale job resume --results` selects the exact recorded run, verifies its
Job/account identity and original API/profile, waits for success, and collects
artifacts through the existing `jobs results` path. When multiple records exist,
pass `--run UUID`; no history lookup chooses a newer run. Workflow resume does
not accept `--results`.

Output defaults to `./results/JOB/RUN_ID` relative to the current directory.
The results receipt shows the absolute destination and exact run. Existing
matching files are verified and skipped; mismatched files are not overwritten.
Saved artifact filters apply under the existing matching-Job rules. For custom
destinations, filters, or a read-only collection preview, use `jobs results JOB
RUN_ID` with its existing options.

`--timeout` and `--poll-interval` control waiting as in normal resume. Failed,
cancelled, interrupted, and timed-out waits do not start collection; existing
exact-run recovery and failed-task log guidance remain available. Records are
retained. The shortcut does not submit or retry remote work. `--results` cannot
be combined with logs, list, overview, or forget modes.

## Related

- [Job run results and artifacts](cli-job-results.md), the overview
- [Download Job artifacts](cli-job-results-download.md)
- [Find a Job run's artifacts](cli-job-results-find.md)
- [Resume a saved Job run](cli-job-recovery-resume.md)
- [Jobs from the CLI](cli-jobs.md)
- [Recover Job runs](cli-job-recovery.md)
