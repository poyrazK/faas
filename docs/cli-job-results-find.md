# Find a Job run's artifacts

After a run succeeds, see which tasks produced artifacts, list the artifact
names of a task, and read the manifest of an earlier attempt.

## Next step after a successful run

When `jobs wait` or a mutation with `--wait` (`jobs run`, `jobs retry`, or
`jobs replay-failed`) observes the exact run succeed, human output also prints
`jobs tasks JOB RUN_ID --artifacts-only`. The command preserves the resolved
run UUID and profile. No shortcut is shown for failed, cancelled, dead-letter,
active, unknown, or mismatched runs, or when waiting ends with an error.
This guidance requests no additional data and keeps wait receipts and exit
codes unchanged. A successful run may still have no recorded artifacts.

Human `jobs status` and `jobs runs` output for succeeded runs includes a
copyable `jobs tasks JOB RUN_ID --artifacts-only` command. History shows up to
three unique succeeded runs in returned order and counts any additional ones;
this also applies to `jobs runs --status succeeded`. Commands retain the exact
run UUID and active profile. Success alone does not establish that a run has
artifacts; discovery checks its current task manifests. No extra API requests
are made for guidance, and JSON output remains unchanged.

## Find tasks that produced artifacts

To find tasks that produced artifacts without checking indexes individually:

```sh
gregale job tasks nightly-report latest --artifacts-only
```

This pins the run, checks its Job/account identity, and scans all task pages
from `--offset` using `--limit` when supplied. It includes tasks whose current
recorded manifest contains artifacts. Missing/null manifests and valid empty
manifests are omitted; an invalid manifest fails before any results are printed.
With `--failed-only`, both filters apply. Human output shows managed/external
counts, artifact-listing commands, and bulk-download commands for tasks with
managed artifacts, retaining the run UUID and active profile. Suggested task
directories are created when missing and must contain no conflicting filenames. External
artifacts require their storage provider. JSON retains the ordinary task NDJSON
shape, filtered to matching tasks. Discovery downloads nothing, requests no
signed URLs, and does not verify stored bytes. Task outputs may change on retry.

To discover only tasks producing selected artifact names:

```sh
gregale job tasks nightly-report latest --artifacts-only --include '*.csv'
```

Repeatable `--include` requires `--artifacts-only` and uses the same case-sensitive
artifact-name glob matching as downloads: any matching pattern includes an
artifact. Patterns are validated before API calls. All task pages from the
starting offset are scanned; `--limit`, `--offset`, and `--failed-only` continue
to work. A task appears only when its valid recorded manifest has a matching
artifact, including external artifacts. Invalid manifests in considered tasks
still fail before results are printed, even if no artifact name would match.

Human counts reflect only matching managed/external artifacts. Listing and
download commands retain every quoted include pattern, the resolved UUID, and
profile. Listing therefore shows the same matching names counted by discovery.
JSON retains complete, unchanged task records (including the original manifest),
filtered to matching tasks. No matching tasks succeeds with empty
NDJSON or a human message explaining that active tasks may produce outputs later.
Discovery downloads nothing and creates no files or directories. Without filters,
existing discovery output and JSON remain unchanged.

## List artifact names

To discover artifact names before downloading:

```sh
gregale job artifacts nightly-report latest 0
```

The read-only command resolves the run once, checks its Job/account identity,
and locates the explicit task index across task pages. The lookup and reads
share a 30-second deadline. It validates the recorded output manifest, then
lists artifact names, byte sizes, SHA-256 checksums, and managed/external
storage classification. Managed artifacts include copyable download commands
with the resolved UUID and active profile. Suggested destinations are new
files in the current directory; the download command never overwrites files.
External artifacts require access through their storage provider. Listing
does not request signed URLs, download files, or verify stored bytes.

Missing manifests and manifests with no artifacts have distinct human
messages. JSON returns `run_id`, `task_index`, `attempt`, `task_status`,
`has_manifest`, and an `artifacts` array of `name`, `size_bytes`, `sha256`,
and `managed`; URIs and signed URLs are omitted. Invalid manifests fail
before artifact guidance is displayed. Recorded outputs can change after
a task retry; direct download verifies the current managed result.

Artifact listing accepts the same repeatable name filters:

```sh
gregale job artifacts nightly-report latest 0 --include '*.csv' --include 'summary.json'
gregale job artifacts nightly-report RUN_ID 0 --attempt 2 --include '*.csv'
```

Matching uses case-sensitive name globs; any matching pattern includes the
artifact. Patterns are validated before API calls, and the complete recorded
manifest is validated before filtering. JSON includes `include` when filters
are provided and keeps its existing fields with a filtered `artifacts` array;
`has_manifest` describes the original manifest, even when no names match.
Human output distinguishes missing manifests, manifests with no artifacts, and
valid manifests whose names do not match. No matches succeeds without downloads
or file writes. Current managed-artifact commands refer to each exact matching
name, while `--attempt` remains historical metadata only and emits no download
commands. Without filters, existing listing JSON and behavior are unchanged.
Task discovery now preserves filters in both listing and download commands.

## Inspect one attempt's manifest

To inspect the recorded manifest from a specific retained terminal attempt:

```sh
gregale job artifacts nightly-report latest 0 --attempt 2
```

The command pins the run, checks its identity, and searches retained attempt
pages for that exact task and attempt. Missing, active, or expired attempts
fail without falling back to current output. JSON keeps the same shape and
identifies the selected attempt. This mode lists metadata only and omits all
download commands: historical downloads are not supported by the server,
and `artifact-download` always reads the current task output.

## Related

- [Job run results and artifacts](cli-job-results.md), the overview
- [Download Job artifacts](cli-job-results-download.md)
- [Collect Job results as part of a run](cli-job-results-collect.md)
- [Check Job runs, tasks and attempts](cli-job-results-check.md)
- [Jobs from the CLI](cli-jobs.md)
- [Recover Job runs](cli-job-recovery.md)
