# Find saved incidents and hand off a shift

`gregale debug incidents` searches the incident directories that `debug
start` and `debug bundle --incident-dir` save on disk. It runs offline. Use
it to pick up incidents that are due, list open follow-ups across incidents,
and package a shift handoff for the next person on call.

## Find saved incidents

Use `debug incidents` to find saved incidents offline. It searches the
current directory and its immediate subdirectories. Use `--root DIR` to
search another location and `--app` or `--env` to filter the results.
The newest saved status appears first. Each result shows the directory,
current saved state, next command, and retry time when recorded.
With `--json`, each item in `incidents` includes an absolute `incident_dir`
and the same structured `next_action` as `debug status`. Unreadable incident
directories appear in `skipped` alongside any valid matches.

## Pick up incidents that are due

Use `--actionable` to see unresolved incidents that can be picked up now,
including manual next steps and retries that are due. When other incidents in
the same scope have a future retry time, the list shows how many are waiting
and the earliest retry, even when there are no actionable incidents.

```sh
gregale debug incidents --actionable --app checkout --env staging
```

With `--json`, read the filtered `incidents` array and, when incidents are
waiting, `waiting_count` and `earliest_retry_at`.

## List open follow-ups

Use `--follow-ups` to find open investigation steps across saved incident
directories, including recovered incidents. The list runs offline and
shows the oldest steps first. Each row shows the app, environment, note ID,
and the latest progress note with its timestamp. Steps without a result
show **No progress recorded**. When the latest progress links to a report,
**Open verification** opens that saved check. Use **Review follow-up** for the full history
and evidence. Use `--root`, `--app`, and `--env` to scope the search.
Choose either `--actionable` or `--follow-ups`.

```sh
gregale debug incidents --follow-ups --root ./incidents --env staging
gregale --json debug incidents --follow-ups --root ./incidents
```

With `--json`, read `open_follow_ups` for the rows and `skipped` for
unreadable incident directories. Each row has a `progress_count` and, when
progress exists, a `latest_progress` object with the result's `note_id`,
`text`, and `recorded_at`. A linked report adds `verification_sha256` and
`verification_command` to that object. Use the row's own `note_id` with
`debug incident note create --kind test_result --for-follow-up` to record progress
or `--completes` to finish the step. Use `review_command` to open the focused
view for that ID.

Add `--completed` to review completed follow-ups across incidents. Rows
are ordered by completion time, newest first. Each shows the step and
its latest completion result with **Review follow-up** and, for a linked
verification, **Open verification**.

```sh
gregale debug incidents --follow-ups --completed --env staging
gregale --json debug incidents --follow-ups --completed --root ./incidents
```

In JSON, read `completed_follow_ups`. Each row's `completion` carries the
result's `note_id`, `text`, and `recorded_at`, plus `from_result` when the
completion reused a saved progress note. For a linked verification, use
`completion.verification_command`.

## See follow-up activity

Add `--activity` to `--follow-ups` to see when steps were opened, updated,
completed, or reopened across saved incidents. Events appear newest first.
Each event includes **Review follow-up** and **Open verification** when it
links to a saved check.

```sh
gregale debug incidents --follow-ups --activity --since 24h --env staging
gregale --json debug incidents --follow-ups --activity --since "$HANDOFF_TIME"
```

Use a positive lookback such as `24h` or an RFC3339 timestamp for
`--since`. Use an RFC3339 timestamp for `--until`. The window includes
events at the start and excludes events at the end. With `--until`, a
lookback such as `24h` counts back from that end time. JSON returns the
resolved `since` and `until` when supplied, along with an `activity` array.
Each event has a stable `note_id`, a `follow_up_note_id`, and a `kind` of
`opened`, `progress`, `completed`, or `reopened`.

## Summarize a shift

Add `--summary` for a shift handoff with one row per changed follow-up.
Rows show the status at the end of the window, latest change, and number
of changes in the window. The latest change determines the order, newest first.
**Open verification** links to the newest verification attached to a
change within the window.

```sh
gregale debug incidents --follow-ups --activity --summary --since 24h --env staging
gregale --json debug incidents --follow-ups --activity --summary \
  --since "$SHIFT_START" --until "$SHIFT_END"
```

JSON returns `follow_ups` with `status`, `event_count`, and `latest_event`
for each changed step. Use `latest_event.review_command` for the focused
review and the row's `verification_command` when present. When you set
`--until`, the status and **Review follow-up** link use the same exclusive
end time and include history before `--since`. Omit `--until` to use the
latest saved status.

## Export a shift handoff

Use `--export` with `--summary` to create a portable handoff in a new
directory. It contains `summary.md`, `summary.json`, and one saved incident
archive per incident in the summary.

```sh
gregale debug incidents --follow-ups --activity --summary \
  --since "$SHIFT_START" --until "$SHIFT_END" --export ./shift-handoff
```

## Open a received handoff

Open a received handoff directory offline, even after it has been moved.

```sh
gregale debug handoff --package ./shift-handoff
gregale --json debug handoff --package ./shift-handoff
```

The command checks the referenced archives and rebuilds the follow-up
summary using the saved time window. Its review and verification commands
use absolute archive paths, so they work from any directory. A missing,
damaged, or mismatched archive produces an issue and exit code 1 while
leaving the usable rows available. JSON includes `follow_ups` and
`archive_issues`; each issue gives the archive filename and reason.

You can also read `summary.md` and run its relative commands from the
exported directory. The export command's JSON receipt gives the summary
file paths and the number of follow-ups and incident archives.

## Compare a handoff with your incidents

Compare all archives in a received handoff with your local incidents in
one offline, read-only command.

```sh
gregale debug incidents compare --package ./shift-handoff --root ./incidents
gregale --json debug incidents compare --package ./shift-handoff --root ./incidents
```

Each archive is matched by its original capture fingerprint in the search
directory and its immediate subdirectories. The search defaults to the
current directory. The result shows which incidents are up to date, which
archives have changes to merge, and which can be imported as new incidents.
For a matched incident, the merge preview shows eligible artifacts and any
conflicts across the full archive. The saved time window still controls
which follow-ups appear in the handoff summary.

JSON lists one entry per referenced archive in `archives`. Each entry
includes `status` and, where available, `incident_dir`, `selection.candidates`,
`merge_plan`, and `next_action`. A missing local match provides an import
command. Conflicts, multiple matches, invalid archives, and errors reading
a matched incident return exit code 1 while keeping the other results
available.

## Open the latest incident

Use `debug status --latest` to read the newest saved incident for the linked
app and environment. It uses the same ordering and selection options as
[`debug incident advance --latest`](debug-verify.md#continue-an-incident-step-by-step). Use `--incident-dir DIR` to open a specific incident.

```sh
gregale debug status --latest
gregale --json debug status --latest --app checkout --env staging --root ./incidents
```

Both forms show the selected directory, the saved finding or latest verdict
for the active baseline, and the next command. They run offline and succeed
for any saved verdict. With `--json`, read the absolute `incident_dir`,
`next_action.kind`, `next_action.reason`, `next_action.command`, and
`next_action.retry_at` when a retry time was saved.

## Related

- [Write an incident handoff with notes and follow-ups](debug-follow-ups.md)
- [Export, import and merge incident archives](debug-archives.md)
- [Capture an incident with a debug bundle](debug-capture.md)
- [Check an app and explain a rollback](debug-status.md)
