# Read failed Job task logs

Read one task's logs with a short command, or the logs of every failed task in a
run at once, and use the summary to see what could not be read.

## Read task logs with a shorter command

```bash
gregale job logs --task 0
gregale job logs nightly-report --task 0
gregale job logs nightly-report RUN_ID --task 0 --max-bytes 4096
gregale job logs --task 0 --attempt 2
```

With `--task`, the Job name defaults to the saved project-local Job and the run reference defaults to `latest`, resolved once. The task index remains explicit and must be nonnegative. `--attempt` and `--max-bytes` retain their current behavior. The original `jobs logs JOB RUN_ID|latest TASK_INDEX` syntax and JSON log response remain available. Explicit Job names bypass local defaults. Duplicate task flags or mixing `--task` with the positional task index are rejected before API requests. This is read-only; it does not guess a task, retry, download artifacts, or create files. Human output identifies the defaults file when it supplies the Job name.

## Read all failed-task logs in one command

```bash
gregale job logs --failed-only
gregale job logs nightly-report --failed-only --max-bytes 4096
gregale job logs nightly-report RUN_ID --failed-only
```

`--failed-only` uses the saved Job if omitted and resolves an omitted/latest run once. It validates Job/run identity, scans all task pages, and reads current logs for tasks recorded as failed, timeout, or oom; cancelled and succeeded tasks are excluded. Each log tail is bounded by `--max-bytes` (default 65536, maximum 1048576), with excess server output also truncated locally at a UTF-8 boundary. Human output labels Job, exact run, task index, discovered attempt/status, and current log status. JSON streams one record per task with those identifiers, followed by a `type: "summary"` record; no matching tasks produces only a zero-count summary and exit 0. Tasks can change between discovery and log reads; this reads current logs, not a pinned retained attempt.

`--failed-only` cannot be combined with a positional task index, `--task`, or `--attempt`; use a single-task command for retained output. It has a five-minute overall deadline and 30-second read deadlines, handles cancellation, and never submits, retries, or writes files. An individual read failure is recorded in the summary and collection continues; the command exits nonzero after reading remaining tasks. Explicit Job names bypass local defaults; saved collection filters do not apply. Legacy single-task log syntax and JSON remain unchanged.

## Scan the failed-log summary

`jobs logs --failed-only` ends with counts of failed tasks found, log reads completed, empty tails, truncated tails, unavailable logs, and remaining tasks not attempted. Empty and truncated counts describe successful reads and may overlap. Reading continues past individual unavailable logs; previously printed logs remain available and the final exit code stays nonzero. Each unavailable task has an exact log-read retry command preserving Job, run UUID, profile, and byte limit. No retry is run automatically.

JSON stdout retains existing task records and appends a final record with `type: "summary"`, `job`, `run_id`, `found`, `read`, `empty`, `truncated`, `not_attempted`, and `unavailable` (task indexes and retry commands). Consumers wanting only task logs should filter out summary records. Once task discovery succeeds, the summary is emitted even if a later log read fails; the stderr problem remains separate. Discovery failures do not claim a complete task count. A broken output stream may prevent the summary from being written. The summary uses existing responses and makes no additional requests.

## Collect the remaining logs after an individual failure

Failed-task log collection continues to later tasks after individual API, transport, or per-read timeout errors, without retrying automatically. The final summary lists every unavailable task, a redacted error, and an exact log-read retry command. Successfully read task records remain streamed in discovery order. A partial collection exits nonzero using the first individual error's classification. Cancellation stops further reads and exits 130; the five-minute overall deadline stops further reads and exits 124. Those stop reasons take precedence over earlier individual failures, and the summary distinguishes already-attempted unavailable logs from remaining tasks not attempted. Discovery and identity failures still stop before log reads. In JSON, unavailable entries add `error`; the summary remains the final stdout record and the terminal problem is on stderr.

## Go directly from a failed run to its logs

Failed/dead-letter run guidance from `jobs status`, `jobs wait`, `jobs runs` (including failure/status filters), and `jobs overview` now includes `jobs logs JOB RUN_ID --failed-only` alongside task inspection. Overview check recovery suggestions also include it. The current profile and exact run UUID are preserved; cancelled-only runs do not suggest failed-task logs. Guidance uses already-fetched metadata and makes no extra API requests. Status, waiting, and history keep their existing JSON shapes; overview adds the command to its action list and failed-check suggestions. No log command runs automatically.

## Related

- [Jobs from the CLI](cli-jobs.md), the overview
- [Inspect Job runs, tasks and outputs from the CLI](cli-jobs-inspect.md)
- [Retry or replay failed Job tasks from the CLI](cli-jobs-retry.md)
- [Run a Job and wait for it from the CLI](cli-jobs-run.md)
- [Job run results and artifacts](cli-job-results.md)
- [Recover Job runs](cli-job-recovery.md)
