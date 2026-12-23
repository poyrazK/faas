# Download Job artifacts

Download the artifacts of a whole run, one task or a single result, preview the
files first, and resume a download that failed partway.

## A whole run

To download current results across an entire run:

```sh
gregale job artifact download nightly-report latest --all-tasks --out-dir ./results
```

Gregale resolves one run, verifies Job/account
identity, and scans every task page. It validates all recorded manifests and
preflights all managed destinations before transferring anything. Each task's
files go into `task-INDEX/` under the parent; missing task directories are created
only during a real download. Equal artifact names in different tasks therefore
do not collide. Existing task directories must be real directories, never
symlinks. Existing artifact files are never overwritten. Missing manifests and
valid empty manifests are reported per task; invalid manifests abort discovery.
External artifacts are reported but not downloaded. Active tasks may publish
outputs later; this command reads the current recorded manifests once.

Add `--dry-run` to preview paths, conflicts, and bytes without creating
directories, writing files, or requesting signed URLs. Add `--resume` with an
explicit run UUID to verify and skip matching existing files, downloading only
missing ones. `--all-tasks` omits the task index and cannot be combined with
`--all` or `--out`. Receipt JSON includes Job/run, `dry_run`, `ready`, per-task
index/attempt/status/manifest status and artifact results, summary counts,
and planned `download_bytes`. Preview includes `download_command`; incomplete
real downloads include `resume_command`. Commands retain the resolved UUID,
absolute parent directory, and profile. Conflicts prevent all transfers;
failures return nonzero and preserve previously verified files and directories.
Transfers retain size/SHA-256 verification and a five-minute overall deadline.
Historical-attempt downloads remain unsupported.

## Output directory

Bulk downloads (`--all` and `--all-tasks`) create a missing `--out-dir`,
including missing parent directories, after validating the selected run,
manifest(s), and artifact destinations. New directories use permissions 0750
(subject to umask). Existing path components must be real directories, never
files or symlinks; a destination that appears during creation causes failure
rather than being silently adopted. No directory is created for runs/tasks with
no managed artifacts. Invalid metadata and conflicts cause no directory writes.
`--dry-run` prints planned directories and includes `directories_to_create`
in JSON when applicable, without creating them. Preview cannot guarantee write
permissions. Failed transfers may leave created directories and verified files.
Single-artifact `--out` retains its existing parent-directory requirement.

## Preview before writing files

To preview a bulk download before writing files:

```sh
gregale job artifact download nightly-report latest 0 --all --out-dir ./results --dry-run
```

Preview accepts missing destination directories and shows every artifact's size,
managed destination path, and status: `would_download`, `verified_existing`
(with `--resume`), `skipped_external`, or `conflict`. It reports all destination
conflicts rather than stopping at the first. The summary counts each status and
sums bytes for files that would download, excluding conflicts, external files,
and verified existing files. Conflicts return nonzero; an empty valid manifest
returns zero. Preview requests no signed URLs, downloads no bytes, and writes
no files. `--resume --dry-run` reads and verifies existing local files and still
requires an explicit run UUID. Ordinary dry-run can resolve `latest` once.

JSON includes `dry_run`, the selected Job/run/task/attempt, `ready`, `artifacts`,
`summary`, and `download_command`. Human output also prints that POSIX command,
retaining the resolved UUID, absolute directory, profile, and resume option,
with `--dry-run` removed. Storage URIs and signed URLs are omitted. The preview
checks recorded metadata and local destinations; it does not guarantee directory
write permissions or remote availability. Downloads recheck destinations and
checksums, since local files and task outputs may change after the preview.

## One task's artifacts

To download all current managed artifacts into a directory:

```sh
gregale job artifact download nightly-report latest 0 --all --out-dir ./results
```

This resolves the run once and validates the task manifest. All managed
filenames and destinations are checked before transfers; existing files and
symlinks cause the command to stop without downloading anything. Each download
must match the discovered size and SHA-256, so changed metadata fails rather
than silently downloading a newer result. Files are saved sequentially without
overwriting. External artifacts are reported as `skipped_external`.

The receipt identifies the run, task, attempt, and each artifact as `saved`,
`failed`, `skipped_external`, or `not_attempted` after interruption. It omits
storage URIs and signed URLs. Receipts also include a `summary` object counting
`saved`, `verified_existing`, `failed`, `skipped_external`, and `not_attempted`.
When transfers fail or are interrupted, human output prints a copyable POSIX
resume command and JSON includes `resume_command`. It retains the selected run
UUID, task index, absolute destination directory, and active profile. Address
reported failures before resuming; mismatched existing files still fail safely.
Preflight failures do not produce a transfer receipt or resume command.
Successful receipts omit `resume_command`. Failures return nonzero; earlier verified files
remain saved. A valid empty manifest succeeds without downloads; a missing or
invalid manifest fails. The overall deadline is five minutes.

## Resume a failed download

Retry individual failed artifacts into new files, or resume the bulk download:

```sh
gregale job artifact download nightly-report RUN_ID 0 --all --out-dir ./results --resume
```

Resume requires the explicit UUID from the earlier receipt (`latest` is rejected).
Before transfers, every existing managed destination must be a regular file
matching the discovered size and SHA-256. Matching files are rechecked before
being reported as `verified_existing`, without requesting their signed URLs.
Missing files are downloaded normally. Mismatched files, symlinks, directories,
and unreadable files stop preflight without downloading or overwriting anything.
Without `--resume`, existing destinations still cause failure. Verification
uses the current task manifest, so a retry that changes outputs can prevent
resumption even within the same run. Historical downloads are unsupported.

## A single result

To download a managed job result directly:

```sh
gregale job artifact download nightly-report latest 0 report.csv --out report.csv
```

The command resolves `latest` once (explicit UUIDs also work), obtains the
named task artifact's signed GET request, and downloads it without adding
the Gregale API bearer token. It verifies the artifact name, byte size, and
SHA-256 before publishing the local file. `--out` must name a new file in an
existing directory; files and symlinks are never overwritten. Data streams
through a private temporary file in that directory, removed on failure.
The final file appears only after verification succeeds. No file is downloaded
from a redirect. API lookup has a 30-second deadline and the full operation
has a five-minute deadline; Ctrl-C stops it. A failed transfer reports no
signed URL or response body. It does not search older runs for an artifact.

Human output identifies the saved path, selected UUID, task, and size. JSON
returns `job`, `run_id`, `task_index`, `artifact`, `path`, `size_bytes`, and
`sha256`; it omits the signed URL. Existing `artifact-url` output remains
unchanged. The command reads the remote result and writes only the requested
local file; it does not change the Job run.

## Related

- [Job run results and artifacts](cli-job-results.md), the overview
- [Collect Job results as part of a run](cli-job-results-collect.md)
- [Find a Job run's artifacts](cli-job-results-find.md)
- [Check Job runs, tasks and attempts](cli-job-results-check.md)
- [Jobs from the CLI](cli-jobs.md)
- [Recover Job runs](cli-job-recovery.md)
