# Find unsuccessful Job tasks and their logs

List every unsuccessful task in a run, read their logs in one command, inspect
retained attempts, and complete Job names and run IDs with Tab.

## Inspect unsuccessful retained attempts

Retained output/artifact inspection and next-page commands now include the
effective `--profile`, including when the original command selected a profile
explicitly. Unavailable bulk-log task read commands do the same in human output
and JSON summaries. Commands retain exact run/task/attempt identifiers, byte
limits, filters, and pagination. Copying them no longer falls back to another
configured profile. Generation adds no remote reads or writes, and endpoint
environment overrides still apply when the copied command is run.

Use `gregale job attempts --task 2 --unsuccessful-only --all` to inspect failed,
timed-out, out-of-memory, and cancelled retained outcomes for a task, using the
existing saved-Job/latest target behavior. Explicit Job/run/task targets also
work. `--all` controls scanning all pages from the starting offset; without it,
the filter applies only to the fetched page. Next-page commands retain the filter.

JSON retains the existing page receipt and pagination fields. Empty matches
return zero with a fetched-history explanation; active or expired attempts may
not appear. `--failed-only` still selects its original three states. Only one
filter may be enabled; false-valued flags remain inactive. This reads retained
history only and does not retry tasks, replay runs, or create files.

## Read logs for all unsuccessful Job tasks

You can now use `gregale job logs` or `gregale job logs nightly-report`
without a task index. With no explicit filter or task, the command shows current
logs for unsuccessful tasks. The omitted Job uses saved defaults and the omitted
run resolves the latest remote run once. Supplying `JOB RUN_UUID` uses that exact
run. Human output briefly explains the default; JSON keeps the existing bulk
log rows and summary without extra prose.

Explicit task selection (`--task N` or a positional index), retained-attempt
reads, and enabled filters retain their previous behavior. Explicit false-valued
filters opt out of the implicit default and still require a task selection.
Missing defaults, invalid targets/options, and unavailable logs retain existing
errors. This is read-only remote inspection with no prompts or task/run changes.

Use `gregale job logs nightly-report RUN_UUID --unsuccessful-only` to read
current logs for failed, timed-out, out-of-memory, and cancelled tasks, matching
the new unsuccessful task list. Saved-Job/latest target selection is also
supported. Task pages are validated before logs are read; individual unavailable
logs are reported with exact-task read commands while other tasks continue.
Cancelled tasks may have no logs if they never started or retention has expired.

The existing per-task byte limit, UTF-8-safe truncation, overall deadline, and
NDJSON log rows plus summary remain in use. Human output labels the summary as
unsuccessful tasks. `--failed-only` retains its original three states. Use only
one enabled bulk filter; explicit task indexes, `--task`, and retained `--attempt`
are incompatible. False-valued filters leave normal log reading unchanged.
This reads remote state only and creates no run records or files.

## List all unsuccessful Job tasks

Run `gregale job tasks nightly-report latest --unsuccessful-only`, or omit the
Job/run to use existing saved-Job/latest behavior, to scan failed, timed-out,
out-of-memory, and cancelled tasks across all pages from the starting offset.
These are recovery candidates; retry/replay previews still check current budget,
policy, and state. `--failed-only` keeps its existing three-state filter and
cannot be enabled together with the new filter.

Cancelled tasks now get the same bounded log/attempt/retry-preview guidance as
other unsuccessful tasks in human listings. Combine `--unsuccessful-only` with
`--artifacts-only` and `--include`/`--exclude` to inspect selected recorded outputs.
NDJSON remains task rows, empty matches return zero, and false-valued flags do not
enable filtering. Pagination validation still fails the whole scan before output;
the command performs only its existing read requests and writes no local files.

## Complete explicit Job recovery targets

`jobs tasks`, `jobs logs`, and `jobs attempts` also offer offline Job-name and
run-UUID completion for explicit targets. Use Tab after the Job name to choose
one of its locally recorded runs on the current connection. Task-index slots
and values of `--task`, `--attempt`, pagination, filter, and byte-limit options
are kept separate from targets. Existing saved-Job/latest behavior and manually
entered UUIDs remain supported. Completion reads no preferences or API and
does not inspect task status, fetch logs, or alter JSON output.

`jobs status`, `jobs wait`, and `jobs results` also complete explicit Job names
and their recorded run UUIDs offline. Use this to select an exact run for
inspection, following, or result collection without copying its ID. Destination,
filter, and timing options remain separate from target completion. Tab performs
no remote reads or collection, and candidates do not verify current status or
artifact availability. Saved-Job and moving `latest` behavior remain unchanged
when those targets are entered or omitted as supported by the command.

`jobs cancel` uses the same offline Job-name and exact-UUID completion. It never
suggests a moving `latest` selector or assumes that a recorded run remains active.
Use `gregale job cancel JOB RUN_UUID --dry-run` to check current remote state.
Cancellation still requires an explicit Job and exact UUID; completion does not
change target selection or submit a cancellation request.

Use Tab after `gregale job retry` or `gregale job replay` for locally
recorded Job names, and after an explicit Job name for its recorded run UUIDs.
Suggestions use only the current profile/API and are sorted and deduplicated.
Interspersed `--dry-run`, wait/result options, filters, and retry `--task N` are
parsed as options; their values do not become Job selectors. Task-index slots
are not completed from run records. Suggestions work without saved defaults or
login and never use a remote cache. Missing, malformed, unsafe, or over-limit
stores produce no suggestions, with no partial candidates.

Completion only helps enter explicit targets; it does not change default/latest
selection, validate remote existence, or limit manually entered remote UUIDs.
No files or records are changed, and context-only shell probes read no local
preferences or records. Existing Bash/Zsh/Fish/PowerShell helper hooks supply
these candidates when the installed completion script supports local names.

## Related

- [Recover Job runs](cli-job-recovery.md), the overview
- [Preview a Job retry, replay or cancellation](cli-job-recovery-preview.md)
- [Check Job runs, tasks and attempts](cli-job-results-check.md)
- [Jobs from the CLI](cli-jobs.md)
- [Job run results and artifacts](cli-job-results.md)
