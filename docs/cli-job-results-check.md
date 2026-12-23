# Check Job runs, tasks and attempts

Read a run's summary or check it from a script, list every task and every
attempt, find runs by outcome, show only failed tasks, and see how `latest`
picks a run.

## Check a run

### Run summary

For a one-time run summary:

```sh
gregale job status nightly-report latest
gregale --json jobs status nightly-report RUN_ID
```

`jobs status` shows the recorded aggregate state, task counts, dead-letter
count, parallelism, available timestamps, and source run for a replay. It
validates the Job and selected run/account identities. Latest selection
resolves once; the Job lookup, selection, and run read share a 30-second
deadline. Human output includes an exact-UUID wait command for active runs,
failed-task inspection for failed/dead-letter runs, and a command to inspect
all tasks. It omits environment snapshots and command overrides. JSON returns
the existing run object, including its normal API fields. Reading a failed
run exits 0 when the read succeeds; use `jobs wait` to assess completion for
automation. No run is submitted, retried, or cancelled.

### Success check for scripts

For a one-time success check in scripts:

```sh
gregale job status nightly-report RUN_ID --check
```

`--check` displays the same run summary and exits 0 only when its recorded
aggregate status is `succeeded`. Queued, running, failed, cancelled,
dead-letter, and unknown statuses exit 1 with an explanation on stderr.
JSON still emits the run object on stdout; a failed check emits the normal
JSON error on stderr. API errors retain their usual codes. The command reads
status once without polling, and ordinary status reads retain exit 0 when
the read succeeds. `latest` works too, but explicit UUIDs keep CI checks tied
to the intended run. A successful check describes the run, not app health.

## Inspect tasks and attempts

### Every task

To inspect a complete task list:

```sh
gregale job tasks nightly-report latest --all
```

`--all` reads every task page from the selected starting `--offset` (default
0), using the resolved run UUID throughout. `--limit N` sets page size
(1..200); traversal defaults to 200, while an ordinary one-page read retains
the server default. Each traversal read has a 30-second deadline, Ctrl-C
stops it, and results are buffered so page failures emit no partial list.
Human output retains failure-log commands; a one-page result with more tasks
includes a next-page command containing the UUID and any explicit limit.
JSON retains NDJSON. `--failed-only` still traverses pages automatically and
now also respects the supplied limit and starting offset. Task states may
change during traversal; results are not an atomic snapshot. Without these
options, the request and JSON format remain unchanged.

### Every attempt of one task

To read all retained attempts for one task:

```sh
gregale job attempts nightly-report latest 0 --all
```

Add `--failed-only` to show only retained attempts with status `failed`,
`timeout`, or `oom`, keeping their copyable log commands. Cancelled and
successful attempts are excluded. The filter applies to fetched history:
without `--all`, it filters one page; with `--all`, it filters all pages from
the starting offset. An empty filtered page may still have more history, and
its next-page command retains `--failed-only`. Human output explains when no
matching attempts were found. JSON keeps its wrapper and pagination metadata
while filtering only `attempts`. Page size and offsets describe unfiltered
history, and absent failures do not establish that the task succeeded.

`--limit N` controls history page size (1..200, server default 50), and
`--offset N` selects a non-negative starting offset. `--all` reads subsequent
pages for the same resolved run UUID. Each page has a 30-second read deadline,
and Ctrl-C stops traversal. Results are buffered; a page failure or invalid
continuation emits no partial history. Human output retains per-attempt log
commands; a one-page read shows a next-page command with the exact UUID.
JSON keeps the `attempts`, `limit`, `offset`, and `next_offset` wrapper; with
`--all`, `attempts` contains all fetched rows, `limit` is the page size,
`offset` is the starting offset, and `next_offset` is -1 on completion.
Empty retained history does not mean the task never ran; active or expired
attempts may be absent. The command does not retry tasks. Ordinary reads
without pagination options preserve their JSON request and output formats.

### Output from one attempt

To compare output from a particular retained attempt:

```sh
gregale job logs nightly-report latest 0 --attempt 1 --max-bytes 65536
```

`--attempt N` requires a positive attempt number and reads retained terminal
attempt history instead of the task's current logs. It scans history pages
until it finds the exact run, task index, and attempt; selection and history
reads share a 30-second deadline. Missing history reports an attempts command;
an attempt may still be active or no longer retained. No retry is submitted.

Human stderr identifies the selected attempt; stdout contains its retained
output. JSON contains `task_status`, `log_content`, `truncated`, `max_bytes`,
`run_id`, `task_index`, and `attempt`. `--max-bytes` bounds the displayed tail
(default 64 KiB, maximum 1 MiB), preserving UTF-8 boundaries. Truncation is
reported when either retained history or the local limit omits output;
increasing the local limit cannot recover output the server did not retain.
An empty retained log uses the existing no-output message. These options apply
to the explicit command; ordinary logs without `--attempt` stay unchanged.

## Find runs by outcome

To find runs with a particular outcome:

```sh
gregale job runs nightly-report --status failed --all
```

`--status` accepts `queued`, `running`, `succeeded`, `failed`, `cancelled`, or
`dead_letter`. Gregale filters fetched history locally: without `--all`, it
filters one history page; with `--all`, it scans pages from the given offset.
`--limit` remains the history page size, not a matching-result count. A page
with no matches can still have more history, and its next-page command keeps
the status and limit. JSON retains NDJSON and contains only matching runs.
Human failed/dead-letter results include `jobs tasks JOB RUN --failed-only`
commands with exact run UUIDs. Empty output only means no matches in fetched
history; run states can change. Traversal buffers results, so page failures
emit no partial list. Omitting `--status` preserves the existing history read
and JSON output. Ordinary human history now adds exact-UUID follow-up commands:
failed/dead-letter runs use `jobs tasks JOB RUN_ID --failed-only`, while
queued/running runs use `jobs wait JOB RUN_ID`. Commands retain the active
profile and cover up to three distinct matching runs in returned order, with
a count for additional runs. Successful, cancelled, unknown-status, and
invalid-ID rows receive no guidance. No extra reads or mutations are sent.

## Show only failed tasks

To focus on task failures without interactive browsing:

```sh
gregale job tasks nightly-report latest --failed-only
```

`--failed-only` scans all task pages for the selected run and shows only
`failed`, `timeout`, and `oom` tasks, with the existing scoped log commands.
Human failure guidance includes both current-log and retained-attempt-history
commands for failed, timed-out, and out-of-memory tasks. Commands use the
selected UUID and active profile. Guidance shows at most three task indexes
in ascending order, with a count when more failures are listed. JSON remains
unchanged; successful, active, and cancelled tasks do not receive this guidance.
It excludes cancelled, queued, claimed, and successful tasks. Explicit UUIDs
also work. Human output explains when no matching failures are found; JSON
keeps NDJSON and emits no rows when none match. Results are buffered, so a
failed page emits no partial list. Each page read has a 30-second deadline;
Ctrl-C stops the traversal. This is a read of changing task states, not an
atomic snapshot or a claim that the run succeeded. Without the flag, the
existing one-page read and output remain unchanged.

## Using `latest`

```sh
gregale job tasks nightly-report latest
gregale job logs nightly-report latest 0 --max-bytes 65536
gregale job attempts nightly-report latest 0
gregale job artifact get nightly-report latest 0 report.csv
gregale job wait nightly-report latest --timeout 10m
```

`latest` selects the newest run in the named job's history, including pending
and failed runs. Human output identifies the run and recorded status on stderr.
Each command resolves once and reads that exact ID; a newer run submitted during
the read does not change its target. Separate commands resolve independently.
Use the printed UUID when several commands must inspect the same run.

For tasks, logs, attempts, and artifact URLs, the history lookup and selected read share a
30-second deadline. Empty history
reports a configuration-inspection command before suggesting a new submission.
Task indexes remain explicit and zero-based. Log size limits and ordinary UUID
reads retain their existing behavior; JSON output keeps its existing shape.
`attempts` reads retained outcomes for the explicit task index, including
earlier attempts whose task was subsequently retried. It uses the selected
run UUID and does not retry the task or change the run. Invalid task indexes
or an invalid Job name for `latest` stop before the history lookup.
Attempts with valid recorded manifests containing artifacts also include a
copyable `jobs artifacts JOB RUN_ID TASK_INDEX --attempt N` command. It uses
the resolved run UUID and active profile to inspect metadata from that exact
attempt. Missing, empty, or invalid manifests do not produce artifact guidance.
No extra API requests are made, and JSON output remains unchanged. Historical
artifact downloads remain unsupported.

Each retained attempt in human output includes a copyable
`jobs logs JOB RUN_ID TASK_INDEX --attempt N` command when its run and task
identity match the request. Commands use the resolved UUID and active profile,
so later submissions cannot change which run's output you inspect. JSON
attempt-history output remains unchanged.
`artifact-url` retrieves the named managed artifact's signed download URL for
the explicit task index. It selects the newest run, including unfinished or
failed runs, rather than searching older runs for an available artifact.
The server verifies the object before issuing a link. On installations with
gateway safety accounting, verification counts against storage request limits
but not download bandwidth. The link only serves bytes matching the recorded
size and SHA-256. This path supports artifacts up to 64 MiB. For larger
objects, use a bucket download and verify the file against the manifest.
The command does not save a local file or change the run.
A missing artifact name, invalid task index, or invalid Job name for
`latest` stops before lookup; human URL,
checksum, and size output and the existing JSON response stay unchanged.
Cancellation, retries, and replay continue to require explicit run IDs.

`jobs wait JOB latest` reads the Job configuration and resolves the newest run
once within a shared 30-second selection deadline. It then follows the selected
UUID using the normal wait timeout (default 10m); newer runs do not change its
target. Status reads check the run, Job, and account IDs. The human resume
command and JSON `resume_command` contain the selected UUID, so you can
continue watching the same run after timeout or interruption. Existing wait
exit codes, JSON receipts, and explicit UUID behavior are unchanged. Waiting
does not submit or cancel runs.

## Related

- [Job run results and artifacts](cli-job-results.md), the overview
- [Find a Job run's artifacts](cli-job-results-find.md)
- [Find unsuccessful Job tasks and their logs](cli-job-recovery-unsuccessful.md)
- [Jobs from the CLI](cli-jobs.md)
- [Recover Job runs](cli-job-recovery.md)
