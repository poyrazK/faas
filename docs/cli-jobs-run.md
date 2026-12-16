# Run a Job and wait for it from the CLI

Follow a Job run until it finishes, submit a run, retry or replay and wait in
one command, collect results as part of the run, and fix common argument errors.

## Follow a Job run

```sh
gregale job wait --interactive
gregale job wait my-job RUN_ID --timeout 10m
```

Choose a Job and run through paginated pickers, or provide the name and UUID.
The CLI polls that exact run and prints changed status and task counts. Waiting
only reads status; interrupting or timing out does not cancel the run.
`--poll-interval` defaults to 2 seconds and `--timeout` to 10 minutes; both
must be positive. A command to resume waiting is printed before observation.

Exit codes are 0 for succeeded, 1 for failed/cancelled/dead-letter or read errors,
124 for timeout, and 130 for interruption. With `--json`, an explicit target
returns one final receipt containing the last observed run (when available),
exit code, resume command, and any read/wait error. Retried runs can reopen;
waiting stops at the first terminal status it observes.

## Submitting and waiting for a Job run

To retry one task and wait for its run:

```sh
gregale job retry nightly-report RUN_ID 0 --wait --wait-timeout 10m
```

The explicit command submits one task retry, checks that the response identifies
the requested run and task index, and follows that same run with `jobs wait`
logic. Waiting assesses the whole run; another failed task may still make it
unsuccessful. Server retry eligibility and budget checks remain in effect.
`--wait-timeout` defaults to 10m and must be positive; `--poll-interval`
defaults to 2s and must be 1s to 1h. Explicit timing options require `--wait`.
The wait deadline starts after acceptance. JSON uses the job wait receipt;
timeout, interruption, or read failure preserves the last observation or
acceptance and a command to keep watching without retrying again. Success
exits 0, terminal failure/read failure exits 1, timeout exits 124, and Ctrl-C
while waiting exits 130. Mismatched receipts direct you to inspect the exact
run before repeating the retry. Ordinary output without `--wait` stays
unchanged; these options apply to the explicit command.

To submit a recovery run and follow it in one command:

```sh
gregale job replay nightly-report SOURCE_RUN_ID --wait --wait-timeout 10m
```

The explicit command submits one replay request and waits for the newly
accepted recovery run, using the same receipts and exit codes as
`jobs run --wait`. It follows the recovery UUID, not the source run.
`--wait-timeout` defaults to 10m and must be positive; `--poll-interval`
defaults to 2s and must be 1s to 1h. Explicit timing options require `--wait`.
Timeout, interruption, and read failure preserve the accepted recovery run
and a command to continue waiting without replaying again. If the response
identifies the source run or lacks a complete recovery identity, inspect run
history before repeating the replay. Server replay eligibility checks still
apply. Ordinary output without `--wait` remains unchanged; wait options
apply to the explicit command, not interactive selection.

```sh
gregale job run nightly-report --tasks 10 --wait --wait-timeout 10m
```

The explicit command submits once and follows the exact accepted run using
`jobs wait` logic. Existing task, input, environment, and execution overrides
still apply. `--timeout` remains the per-task timeout in seconds;
`--wait-timeout` is the local wait duration after acceptance (default 10m).
Explicit `--wait-timeout` and `--poll-interval` require `--wait`; the wait
timeout must be positive and the interval must be 1s to 1h (default 2s).

Human stderr identifies the accepted run and a command to continue watching.
JSON uses the `jobs wait` receipt shape: `run`, `exit_code`, `resume_command`,
and an optional `error`. If no status read succeeds, `run` retains the
acceptance response; otherwise it contains the last observation. Success
exits 0, failed/cancelled/dead-letter runs or read failures exit 1, timeout
exits 124, and Ctrl-C while waiting exits 130. Stopping the wait does not
cancel or resubmit the run. Reads verify its run, Job, and account IDs against
the acceptance receipt. An incomplete receipt directs you to run history
before submitting again. Without `--wait`, existing output is unchanged.
Wait options apply to the explicit command, not interactive selection.

## Collect Job results with one command

```bash
gregale job results nightly-report
gregale job results nightly-report latest --out-dir ./results
gregale job results nightly-report latest --out-dir ./results --include '*.csv' --exclude 'debug-*'
gregale job results nightly-report latest --out-dir ./results --dry-run
```

`jobs results JOB` defaults to `latest`. Without `--out-dir`, it saves under `./results/JOB/RUN_ID/`, keeping different runs separate. Explicit run IDs and destinations remain available; an explicitly empty destination is rejected. The destination is displayed before collection and included as `output_directory` in JSON collection/whole-run receipts. Preview reports it without creating directories.

`jobs results` resolves `latest` once, waits for that exact run to succeed, then collects managed artifacts into `task-N/` directories. It verifies matching existing files and skips them, without overwriting conflicting files or submitting a run. Missing output directories are created only when collection needs them. Failed runs do not start automatic collection. Recovery commands retain the run UUID, destination, profile, and filters.

`--dry-run` previews the artifacts currently recorded, including local conflicts and files that would be downloaded. It does not wait, request download URLs, create directories, or write files; an active run may record more outputs later. `--timeout` (default 10m) and `--poll-interval` (default 2s) control waiting; collection uses its existing separate five-minute deadline. Exclusions take precedence over includes. JSON uses the existing combined wait/collection receipt, or the whole-run preview receipt for `--dry-run`.

## Start a Job and collect its results

```bash
gregale job run nightly-report --tasks 1 --results
gregale job run nightly-report --tasks 1 --results --include '*.csv' --exclude 'debug-*'
gregale job run nightly-report --tasks 1 --results --out-dir ./exports
```

`--results` implies waiting and artifact collection. Without `--out-dir`, the destination is `./results/JOB/RUN_ID/`, using the ID returned by the single submission. It never looks up `latest` or submits again while waiting or collecting. Task count or input bindings remain required as for ordinary `jobs run`. Explicit destinations, filters, `--wait-timeout`, and `--poll-interval` remain available. Matching files in a fresh run's destination are treated as conflicts; recovery commands use `--resume` to verify existing files. Failed runs do not start collection. Human output shows the destination; JSON includes `output_directory` and recovery commands, including when waiting times out. Missing directories are created only if collection needs them; preview existing runs with `jobs results JOB --dry-run`.

## Correct common run argument errors

Run validation errors include correction guidance for missing saved Jobs or task selection, filters without collection, empty destinations, timing options without waiting, conflicting artifact filters, input-manifest combinations, malformed input bindings, and negative retry counts. Run examples use `--dry-run` to let you inspect corrected settings before submitting. Examples are illustrative: choose the task count and input values your Job needs, and retain your other options. Guidance never reprints supplied environment values, argument values, or input references. With `--json`, corrections remain in the stderr problem detail and stdout stays empty for validation failures. Validation still stops before API requests or file writes. Inspect `jobs defaults show` before updating a saved task count, especially when running a different explicit Job.

## Wait for the saved Job's latest run

```bash
gregale job wait
gregale job wait nightly-report
gregale job wait --timeout 5m
gregale job wait --out-dir ./results --include '*.csv'
```

Without positionals, `jobs wait` uses the saved Job name. An omitted run reference defaults to `latest`, resolved once, then all polling and recovery commands use that exact UUID. Explicit Job names bypass local defaults. Existing timeout/polling flags, exit codes, JSON receipts, explicit run IDs, and `--out-dir` collection with explicit filters retain their behavior. Only the saved Job name is used: run task counts, image waiting, results preferences, and saved collection filters do not apply to `jobs wait`. Waiting never submits a run. Missing or invalid defaults stop omitted-name commands before API requests. Existing interactive behavior is unchanged; interactive collection remains unsupported.

## Related

- [Jobs from the CLI](cli-jobs.md), the overview
- [Save project-local Job defaults](cli-jobs-defaults.md)
- [Check that a Job is ready to run](cli-jobs-readiness.md)
- [Retry or replay failed Job tasks from the CLI](cli-jobs-retry.md)
- [Job run results and artifacts](cli-job-results.md)
- [Recover Job runs](cli-job-recovery.md)
