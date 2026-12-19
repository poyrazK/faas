# Write an incident handoff with notes and follow-ups

`gregale debug handoff` turns a saved incident and its verification checks
into a Markdown summary for a ticket or a teammate. Notes record what to
test, what you found and what to do next, and `next_step` notes stay open as
follow-ups until a test result completes them. Everything runs offline and
travels with exported archives.

## Write a handoff

Use `debug handoff` to turn a saved incident and its verification reports
into a Markdown summary for a ticket or teammate.

```sh
gregale debug handoff --latest
gregale --json debug handoff --incident-dir checkout-incident
gregale debug handoff --archive checkout.incident.json
gregale debug handoff --from incident.json \
  --verification first-check.json --verification retry.json
```

The command runs offline. Use `--latest` for the newest saved incident in
the linked app and environment, or supply `--app`, `--env`, and
`--root` as needed. Use `--incident-dir` or `--from` to select a specific
capture. The handoff includes **Where to look first** when the capture
recorded a lead, with matching saved evidence, capture time, and any
recorded gaps. JSON exposes these as `investigation` and `saved_evidence`
when available.

## Add notes

Record what to test, what you found, or what to do next with
`debug incident note create`. Choose `hypothesis`, `test_result`, or
`next_step` to label the note.

```sh
gregale debug incident note create --incident-dir checkout-incident \
  --kind hypothesis --text 'The upstream timeout may explain the checkout errors.' \
  --verification-sha256 "$CHECK_SHA"
```

Use `--verification-sha256` to link a saved check and `--source JSON`
to link a saved evidence source from the same incident. Both links are
optional and verified when the note is added. The command appends to the
incident offline. Markdown shows the three newest notes near the top,
with commands to open the linked evidence. JSON exposes the full history
under `notes`, newest first, and exported archives carry it with them.

`next_step` notes stay in **Open follow-ups** until a test result
completes them. Copy the follow-up ID from the save receipt or the
handoff. The ID is the SHA-256 of the saved note.

## Record progress or complete a follow-up

Use `--for-follow-up` with a test result to record progress while the step
is open. The focused review includes the result and its evidence links.

```sh
gregale debug incident note create --incident-dir checkout-incident \
  --kind test_result --text 'Too few requests to confirm the timeout hypothesis.' \
  --for-follow-up "$NOTE_ID"
```

Use `--completes` when the result finishes the step.

```sh
gregale debug incident note create --incident-dir checkout-incident \
  --kind test_result --text 'Timeout errors returned to baseline.' \
  --completes "$NOTE_ID"
```

Add a verification or evidence link to either result as needed. In JSON,
`open_follow_ups` lists the remaining steps. Each result's `for_follow_up`
or `completes` points to the original note's `note_id`. The step, all its
results, and their links travel with the incident archive.

## Review one follow-up

Use `debug handoff --follow-up NOTE_ID` to review one step offline, with its
open or completed status, evidence links, and recorded test results.

```sh
gregale debug handoff --incident-dir checkout-incident --follow-up "$NOTE_ID"
gregale --json debug handoff --archive checkout.incident.json --follow-up "$NOTE_ID"
```

In JSON, read `status`, `follow_up`, and `results`. Evidence commands
use the directory or archive you opened.

Add `--until` for a read-only historical review. It shows the status,
notes, and linked evidence before the specified RFC3339 timestamp. JSON
includes the resolved `until`. Bounded activity and summary links pass
their end time automatically.

```sh
gregale debug handoff --archive checkout.incident.json \
  --follow-up "$NOTE_ID" --until "$SHIFT_END"
```

For a current open follow-up in an incident directory, the review offers
**Record progress** and **Complete follow-up** with the directory and
follow-up ID filled in. Set `RESULT` to your test result and use the
corresponding command. Include `--verification-sha256` or `--source` to
link saved evidence when needed.

In JSON, choose `record_progress` or `complete_follow_up` from `actions`
by its `kind`. Append one argument that starts with `--text=` followed by
the result text to that action's `args`, then pass the array to `gregale`.

## Reuse a result or reopen a follow-up

If a saved progress result finishes the step, choose **Complete using this
result** beside it. The command reuses the text and evidence links from that
exact progress note. Gregale checks that it belongs to the open follow-up.

```sh
gregale debug incident note create --incident-dir checkout-incident \
  --completes "$NOTE_ID" --from-result "$RESULT_NOTE_ID"
```

In JSON, run the progress item's `complete_action.args` as provided. The
completion records the original progress note ID in `from_result`.

If the problem returns, choose **Reopen follow-up** from a completed review
in an incident directory. Supply a reason. The command pins the latest
completion and rejects an older completion ID when the step has since been
closed again.

```sh
gregale debug incident note create --incident-dir checkout-incident \
  --reopens "$COMPLETION_NOTE_ID" --text="Timeouts returned after the rollout."
```

The step returns to the open queue with its reason under `reopening` in
JSON. The review and exported archives include the reopening, earlier
completion, and saved evidence. To reopen from JSON, choose the
`reopen_follow_up` action and append `--text=<reason>` as one argument to
its `args`.

## Read the verification timeline

The handoff orders verification checks by their recorded time and shows
the latest verdict, observation windows, and serving releases. When a check
targets an exact deployment, the timeline shows that deployment and the
previous deployment if it was explicitly selected as a replacement. JSON
reports this as `verification_target.deployment_id` and, when available,
`verification_target.replacement_of`. These fields carry through retries
and offline archive review. The handoff checks
each report's bundle fingerprint. Older reports can join the timeline when
their scope and saved measurements match the bundle baseline. A mismatch
produces an error identifying the report. Add `--json` for the structured
handoff. Use `--from` on its own for a summary of the capture before any
checks.

Use `debug verify --verification-sha256` to open one exact saved check
offline from a directory or archive. It returns that check's verdict exit code
and reports an error if the check is missing, has changed, or belongs to
a different incident.

```sh
gregale debug verify --incident-dir checkout-incident --verification-sha256 "$CHECK_SHA"
gregale --json debug verify --archive checkout.incident.json --verification-sha256 "$CHECK_SHA"
```

After the first verification, **Since previous check** shows the verdict
change, request counts, and any 5xx rate or p95 delta against the preceding
timeline row. When the measurements cannot be compared, the row shows why.
In JSON, each comparison is under `timeline[].comparison`.

## Compare checks

With a saved incident directory or archive, copy **Compare with previous
check** or read `comparison.command` in JSON to reopen the full comparison
offline. The command pins both reports by SHA-256, so saving more checks
leaves the selected pair intact.

```sh
gregale debug verify --archive checkout.incident.json \
  --verification-sha256 "$CHECK_SHA" --against-sha256 "$PREVIOUS_SHA"
```

Use `--incident-dir DIR` for a private incident directory. The command
reports an error if either pinned report is missing, has changed, or
belongs to a different incident. It returns the current check's verdict
exit code when the comparison is available.

On a recovered row, **Recovered since last failure** shows the difference
from the most recent comparable failed check. The search stops at an
earlier recovery for the same app, environment, route, signal, and startup
group. The handoff shows both request counts, the 5xx rate or p95 delta,
and how many checks in between were inconclusive. Use **Compare with last
failure** to reopen the pair offline. When the failing check is the
preceding row, the same pair opens with **Compare with previous check**.

JSON exposes the exact pair under `timeline[].recovery_comparison`, with
`previous_sha256`, `current_sha256`, `skipped_checks`, and
`skipped_inconclusive_checks`. With an incident directory or archive, the
object includes a `command` to reopen that pair.

## Compare the releases behind a recovery

**What changed before recovery?** offers **Compare serving releases**
when the failed and recovered measurements each identify one exact
serving deployment and the deployments differ. Run the displayed
`gregale release diff` command to read the live code, configuration key,
and package differences for those IDs. When both measurements use the
same release, cover multiple releases, or lack exact attribution, the
handoff explains why a diff is unavailable.

JSON includes the action under `recovery_comparison.release_diff` with any
known `previous_deployment_id` and `current_deployment_id`, plus a
`command` or `reason`. The handoff itself is generated offline from the
saved measurements, including when opened from an archive.

Use **Save recovery diff** from a local incident handoff to keep the code,
configuration key, and package differences for the measured recovery pair.
The command validates both report fingerprints and the measured serving
deployments before saving the diff. Repeating the command opens the
existing saved copy.

```sh
gregale debug investigate --incident-dir checkout-incident \
  --verification-sha256 "$RECOVERED_SHA" --against-sha256 "$FAILED_SHA" --save
```

The saved diff travels with incident exports. The handoff renders it
under **Saved recovery release diffs** and offers **View saved recovery
diff** to open the verified JSON offline. Agents can pass
`recovery_comparison.release_diff.saved_source` to
`debug evidence --source` from the same incident directory or archive.
The handoff's `saved_recovery_diffs` list keeps the original pair and
source available if another saved check changes the displayed comparison.

## Related

- [Find saved incidents and hand off a shift](debug-incidents.md)
- [Export, import and merge incident archives](debug-archives.md)
- [Verify that a fix recovered an incident](debug-verify.md)
- [Check an app and explain a rollback](debug-status.md)
