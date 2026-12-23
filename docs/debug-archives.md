# Export, import and merge incident archives

An incident archive is one JSON file that holds a saved incident's captures,
verification history and notes. Send it to a teammate, review it from any
checkout, import it to keep working, or merge a returned copy back into your
own incident. All of these commands run offline.

## Export and review an archive

Export the captures and verification history into one JSON file. Use
`debug handoff --archive` to review that file offline from any checkout.
The handoff validates artifact fingerprints and report associations and
renders directly from the archive. Add `--json` for the structured report.

```sh
gregale debug incidents export --latest --output checkout.incident.json
gregale debug handoff --archive checkout.incident.json
```

Import the archive into a new private directory when you need to continue
working on the incident.

```sh
gregale debug incidents import checkout.incident.json --incident-dir checkout-incident
```

Export and import run offline and require a new output file or destination
directory. Use `--incident-dir` to export a specific incident. The archive
preserves the original artifact bytes, including the fingerprints that
associate verification reports with their captures. Import checks those
associations before writing the private directory. The import receipt shows
the restored incident's saved state and next command. Add `--json` to
export or import for a receipt with the archive path, incident directory,
app, environment, and file count. Each archive supports up to 64 MiB of
saved artifact data across up to 4,096 files.

## Merge a returned archive

Bring a completed baseline and verification results from a returned
archive into your existing incident with `debug incidents merge`.

```sh
gregale --json debug incidents merge checkout-updated.incident.json --incident-dir checkout-incident
```

Merge runs offline. A pending incident can adopt the archive's completed
baseline when both copies have the same original capture fingerprint.
Conflicting completed baselines stop the merge before publication.

Merge preserves artifact bytes. Each new report must name the exact
fingerprint of a saved capture in the destination or of the baseline this
merge adds. Merge skips exact duplicates, including copies under different
filenames. A filename conflict or a missing capture stops the merge before
publication. In JSON, `baseline_added` is true when the merge adds the
completed baseline. `added` and `skipped` list the verification filenames.
The receipt shows the state and next command for the combined incident.

Successful merges and imports include the same status as `debug status`
in JSON under `incident_status`. Use `incident_status.state` and
`incident_status.next_action` to continue. A retryable check also includes
`incident_status.next_action.retry_at` when a retry time was saved.
If reading the saved status fails after the files are saved, the command
still returns a successful receipt and reports `incident_status_error`.
Use `debug handoff --incident-dir DIR` for the full timeline.

## Preview a merge

Add `--dry-run` to preview the merge without writing saved artifacts.

```sh
gregale debug incidents merge checkout-updated.incident.json --incident-dir checkout-incident --dry-run
```

The preview lists a baseline and reports eligible to add, skipped
duplicates, and conflicts. A baseline conflict shows both fingerprints,
capture times, and any recorded observation windows and serving releases.
With `--json`, read `would_add_baseline`, `would_add`, `skipped`, and
`conflicts`. A conflicted preview still prints the plan and exits 1. Apply
runs the checks again against the current destination.

For a plan with eligible changes and no conflicts, copy the command printed
by the preview or read `planned_command` in JSON. It includes `--expect-plan`
with the approved `plan_fingerprint`. The single-archive and package
comparisons include the same guard in their suggested merge commands.

If the archive or the saved inputs used by the merge change, a guarded
merge leaves the incident untouched and exits 1 with the fresh preview.
JSON returns `outcome: "stale_plan"` with the current fingerprint and an
updated command when the new plan is runnable. Review it before retrying.

## Compare with a returned archive

Compare your saved incident with a returned archive when deciding which
investigation to continue.

```sh
gregale debug incidents compare --archive checkout-updated.incident.json
gregale debug incidents compare --archive checkout-updated.incident.json --root ./incidents
gregale debug incidents compare --archive checkout-updated.incident.json --incident-dir checkout-incident
```

Compare searches the current directory and its immediate subdirectories
for a private incident with the archive's original capture fingerprint.
The same incident can match after either side completes its baseline.
Use `--root` to search elsewhere or `--incident-dir` to choose a directory.
A single match opens the comparison. Multiple matches list the candidate
paths. With zero matches, the output suggests an import. Both cases exit 1.

In JSON, `selection.status` reports `matched`, `multiple_matches`, or
`no_match`. Read `selection.candidates` for the matching absolute paths.
When there is no single match, the response uses
`gregale.debug.incident-comparison-selection/v1` and includes the archive,
selection, and suggested next action.

The offline comparison shows each capture's fingerprint and baseline
readiness, the first difference in the verification timelines, and the
latest verdict on each side. The timeline compares saved report fingerprints
in check-time order and counts exact duplicates once. The metric delta is
the archive's latest p95 or 5xx rate minus the directory's value. It uses
the same scope, route, signal, startup group, and measurement checks as
`debug verify --report` with `--against`.

Add `--json` for `directory`, `archive`, the optional `first_difference`,
and either a `delta` or the `reason` the latest measurements cannot be
compared. The command exits 0 when it successfully compares both
incidents, including when the measurements are incompatible or the
merge plan has conflicts.

The merge plan shows whether a completed baseline is eligible to add,
how many reports are eligible to add or would be skipped as duplicates,
and which artifacts block the merge. In JSON, `merge_plan` contains the
same preview as `merge --dry-run`, including the report names and conflict
details.

The next action gives the exact merge command when the archive has
changes ready to add. A conflict suggests importing the archive into a
separate directory. When the copies match, it reports that they are in
sync. In JSON, read `next_action.kind`, `next_action.reason`, and
`next_action.command`. Comparison is read-only.

## Related

- [Find saved incidents and hand off a shift](debug-incidents.md)
- [Write an incident handoff with notes and follow-ups](debug-follow-ups.md)
- [Capture an incident with a debug bundle](debug-capture.md)
- [Check an app and explain a rollback](debug-status.md)
