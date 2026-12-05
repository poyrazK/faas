# Check an app and explain a rollback

Two debugger commands answer the first questions in an incident: is the app
healthy, and if a release was rolled back or is stuck, why.

## Is my app OK?

```sh
gregale debug status
gregale debug status my-api --environment staging
gregale debug status my-api --since 24h
```

Run the first command in a checkout linked to one app. It uses the linked
environment when one is set. Pass a slug or `--app` to select an app explicitly,
and `--environment` to select a registered environment. An explicit app with
no environment flag uses that app's default scope.

The current assessment names the scope, observation time, and serving
releases. When the newest release fails while an earlier release still serves,
the next command opens build logs for the failed release.

```text
my-api (staging) — The latest release failed. An earlier release is still receiving traffic.
  Observed  2026-11-28T12:04:31Z
  Serving   3f2a9c41-0000-4000-8000-000000000001
  Latest    7d1e2f3a-0000-4000-8000-000000000002
  Next      gregale logs my-api --deployment 7d1e2f3a-0000-4000-8000-000000000002
```

When scoped request telemetry shows recurring 5xx responses, the next command
opens an exact retained sample when debugger access and evidence are available.
An idle app can be normal for scale-to-zero. Health calls out stale or missing
observations and does not wake the app.

The console Overview and MCP `gregale_get_health` show the same primary
finding. CLI JSON includes `assessment`, `triage`, and, when available,
`next_command` and the typed MCP `next` action. The existing historical JSON
fields are included for the default scope when available.

### Find a failing route

```sh
gregale debug status checkout --environment staging --routes
```

Route discovery checks the latest closed five-minute window on the serving
releases, even when app-wide health is green. It shows up to ten findings,
with confirmed failures first, ranked by 5xx count. Each confirmed finding
includes a `debug bundle` command with the exact route, original window end,
and serving releases. A named environment command also carries its original
environment ID. Copy the generated command to open that finding after a new
telemetry window closes. The bundle rereads the original window, so late
telemetry can update its counts. Sparse traffic or incomplete telemetry
shows **insufficient evidence**.

Use `--since` on a default-scope app for historical debugger detail. This
includes rollouts, regressions, recent failures, and memory evidence, subject to
debugger access and plan retention.

When the kernel killed one of your app's processes for using more memory
than its plan allows, the status lists the kill with the app's peak memory
and what to change:

```
Out of memory     11:50:02  peak 600 MB, plan 512 MB  deployment 3f2a9c41  (instance replaced)

Memory:
  • raise the app's memory from 512 MB to at least 608 MB, e.g. `gregale app <app> --ram 1024` (your account plan sets the per-app maximum)
  • trim in-memory state (caches, buffers, large request bodies held in memory)
```

`gregale inspect <app>` and `gregale doctor --app <app>` report the same
kills from the last 24 hours on every plan, as the `app_runtime_oom`
recommendation of `GET /v1/apps/{slug}/operational-summary`.

A live release keeps serving after an out-of-memory kill: the instance is
replaced and the next request starts a new one. A deployment that is still
starting or rolling out fails instead (`app_runtime_oom`), and your previous
release keeps serving.

Where Gregale has released memory warnings to your account, the status also
shows when your app ran short of memory in the last day, before any kill, and
the RAM that would have kept 30% of it free, rounded up to 64 MB:

```
Memory pressure   available fell to 40 of 480 MB (8%), 3 episodes in the last day, newest 2026-11-05 10:00 UTC

Memory:
  Raise ram_mb from 512 MB: about 704 MB would have kept 30% free, and the pro plan allows up to 1024 MB.
```

When the suggestion is more than your plan allows, the line names the
smallest plan that allows it. `gregale app health` gives the same suggestion
in its `memory` check, and `--json` returns it as `memory_pressure`.

## Hand off an incident

```sh
gregale debug bundle --output incident.json
gregale debug bundle my-api --environment staging
gregale debug bundle checkout --environment staging --top-route --output incident.json
gregale debug bundle checkout --environment staging --top-route --signal latency --output slowdown.json
gregale debug bundle checkout --environment staging --route 'POST /checkout' --signal latency --output slowdown.json
gregale debug bundle --environment staging --route 'POST /checkout' --output incident.json checkout
gregale debug bundle --report incident.json
```

From a checkout linked to one app, the first command uses its linked
environment. Use a slug or `--app` to choose another app and `--environment`
to select a registered environment. The report uses the same primary finding
as `debug status`. It includes the captured scope, serving releases, and
timestamps for each evidence read.

Use `debug start` to save an incident with one command. It looks for confirmed
recurring 5xx and falls back to a verified p95 latency regression. In a linked
checkout, `gregale debug start` uses the linked app and environment.

```sh
gregale debug start --app checkout --environment staging
gregale debug incidents --app checkout --environment staging
```

Start creates a private incident directory under the current directory and
prints the saved finding and next command. With `--json`, it returns the
absolute `incident_dir`, saved `state`, and structured `next_action`. Use
`--wait` to give pending evidence time to arrive. A quick capture with
pending evidence returns `capture_pending` and can be picked up with
`debug continue` from the same directory.

Set `INCIDENT_DIR` to the directory from the start result to pick up the
incident later.

```sh
gregale debug status --incident-dir "$INCIDENT_DIR"
gregale debug continue --incident-dir "$INCIDENT_DIR" --wait 10m
gregale debug handoff --incident-dir "$INCIDENT_DIR"
```

Capture saves `incident.json` once. Each verification result is saved in a
separate file, including an inconclusive check or a timed-out wait.
`--resume-latest` reuses the latest report by recorded check time when its
verdict is inconclusive. Handoff loads the directory's history offline.

Use `debug incidents` to find saved incidents offline. It searches the
current directory and its immediate subdirectories. Use `--root DIR` to
search another location and `--app` or `--environment` to filter the results.
The newest saved status appears first. Each result shows the directory,
current saved state, next command, and retry time when recorded.
With `--json`, each item in `incidents` includes an absolute `incident_dir`
and the same structured `next_action` as `debug status`. Unreadable incident
directories appear in `skipped` alongside any valid matches.

Use `--actionable` to see unresolved incidents that can be picked up now,
including manual next steps and retries that are due. When other incidents in
the same scope have a future retry time, the list shows how many are waiting
and the earliest retry, even when there are no actionable incidents.

```sh
gregale debug incidents --actionable --app checkout --environment staging
```

With `--json`, read the filtered `incidents` array and, when incidents are
waiting, `waiting_count` and `earliest_retry_at`.

Use `--follow-ups` to find open investigation steps across saved incident
directories, including recovered incidents. The list runs offline and
shows the oldest steps first. Each row shows the app, environment, note ID,
and the latest progress note with its timestamp. Steps without a result
show **No progress recorded**. When the latest progress links to a report,
**Open verification** opens that saved check. Use **Review follow-up** for the full history
and evidence. Use `--root`, `--app`, and `--environment` to scope the search.
Choose either `--actionable` or `--follow-ups`.

```sh
gregale debug incidents --follow-ups --root ./incidents --environment staging
gregale --json debug incidents --follow-ups --root ./incidents
```

With `--json`, read `open_follow_ups` for the rows and `skipped` for
unreadable incident directories. Each row has a `progress_count` and, when
progress exists, a `latest_progress` object with the result's `note_id`,
`text`, and `recorded_at`. A linked report adds `verification_sha256` and
`verification_command` to that object. Use the row's own `note_id` with
`debug incidents note --kind test_result --for-follow-up` to record progress
or `--completes` to finish the step. Use `review_command` to open the focused
view for that ID.

Add `--completed` to review completed follow-ups across incidents. Rows
are ordered by completion time, newest first. Each shows the step and
its latest completion result with **Review follow-up** and, for a linked
verification, **Open verification**.

```sh
gregale debug incidents --follow-ups --completed --environment staging
gregale --json debug incidents --follow-ups --completed --root ./incidents
```

In JSON, read `completed_follow_ups`. Each row's `completion` carries the
result's `note_id`, `text`, and `recorded_at`, plus `from_result` when the
completion reused a saved progress note. For a linked verification, use
`completion.verification_command`.

Add `--activity` to `--follow-ups` to see when steps were opened, updated,
completed, or reopened across saved incidents. Events appear newest first.
Each event includes **Review follow-up** and **Open verification** when it
links to a saved check.

```sh
gregale debug incidents --follow-ups --activity --since 24h --environment staging
gregale --json debug incidents --follow-ups --activity --since "$HANDOFF_TIME"
```

Use a positive lookback such as `24h` or an RFC3339 timestamp for
`--since`. Use an RFC3339 timestamp for `--until`. The window includes
events at the start and excludes events at the end. With `--until`, a
lookback such as `24h` counts back from that end time. JSON returns the
resolved `since` and `until` when supplied, along with an `activity` array.
Each event has a stable `note_id`, a `follow_up_note_id`, and a `kind` of
`opened`, `progress`, `completed`, or `reopened`.

Add `--summary` for a shift handoff with one row per changed follow-up.
Rows show the status at the end of the window, latest change, and number
of changes in the window. The latest change determines the order, newest first.
**Open verification** links to the newest verification attached to a
change within the window.

```sh
gregale debug incidents --follow-ups --activity --summary --since 24h --environment staging
gregale --json debug incidents --follow-ups --activity --summary \
  --since "$SHIFT_START" --until "$SHIFT_END"
```

JSON returns `follow_ups` with `status`, `event_count`, and `latest_event`
for each changed step. Use `latest_event.review_command` for the focused
review and the row's `verification_command` when present. When you set
`--until`, the status and **Review follow-up** link use the same exclusive
end time and include history before `--since`. Omit `--until` to use the
latest saved status.

Use `--export` with `--summary` to create a portable handoff in a new
directory. It contains `summary.md`, `summary.json`, and one saved incident
archive per incident in the summary.

```sh
gregale debug incidents --follow-ups --activity --summary \
  --since "$SHIFT_START" --until "$SHIFT_END" --export ./shift-handoff
```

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

Use `debug status --latest` to read the newest saved incident for the linked
app and environment. It uses the same ordering and selection options as
`debug continue --latest`. Use `--incident-dir DIR` to open a specific incident.

```sh
gregale debug status --latest
gregale --json debug status --latest --app checkout --environment staging --root ./incidents
```

Both forms show the selected directory, the saved finding or latest verdict
for the active baseline, and the next command. They run offline and succeed
for any saved verdict. With `--json`, read the absolute `incident_dir`,
`next_action.kind`, `next_action.reason`, `next_action.command`, and
`next_action.retry_at` when a retry time was saved.

Before the first recovery check, `debug start` and `debug status` show
**Where to look first** when the capture has an investigation lead. For
recurring 5xx, the lead summarizes the sampled failures and can link to
an exact retained request. For a latency regression, it can link to a
retained slow request or the saved comparison of the affected releases.
With `--json`, read `investigation.kind`, `investigation.reason`,
`investigation.summary`, and any `investigation.command`. For sampled
failures, `investigation.samples` gives the selected, examined, and
matching counts when available, plus flags for incomplete or mixed evidence.

Use `debug investigate` to open the exact request or release comparison
recorded in that lead. Use `--latest` for the linked app and environment, or
choose a saved directory directly. The latest selector accepts the same
`--app`, `--environment`, and `--root` options as `debug continue`.

```sh
gregale debug investigate --latest
gregale --json debug investigate --incident-dir checkout-incident
```

The JSON receipt contains the selected `incident_dir`, any saved
`investigation`, and a `result`. With status `available`, read
`result.request` or `result.release_diff`. The status `evidence_expired`
means the request evidence has aged out, and the saved lead is still
included. When the capture has matching details, the command shows them
under **Saved evidence**. In JSON, `result.saved_evidence` includes
`captured_at`, the route, and any saved request timings or route failure
sample counts. Request details come from the exact request in the lead.
Route failure counts describe the sampled group, including any recorded
gaps. The status `no_action` means the saved capture lacks an exact
action or the scope needed to open it.

Use `--offline` with either incident selector to review a capture without
credentials or API calls.

```sh
gregale debug investigate --latest --offline
gregale --json debug investigate --incident-dir checkout-incident --offline
```

Offline results report `result.status` as `saved_only`.
`result.saved_evidence` always includes the capture time. It can also
include request timings, 5xx sample counts, or the saved release comparison
for the lead. Release details are limited to the changes stored in the
capture. When only a finding or lead was saved, the output shows that
summary and the capture time.

When the latest verification found a replacement still failing, `debug
investigate` opens the exact retained request and the release comparison
from that check. Each read has its own status, so an expired request can
appear alongside an available diff. The JSON result includes
`result.verification_evidence[].request` and
`result.verification_evidence[].release_diff`.

```sh
gregale debug investigate --incident-dir checkout-incident --save
```

Use `--save` to attach the request status and timings and the release diff
summary to the exact verification report. Saved summaries include code,
configuration key, and package changes. Review them with `debug investigate
--offline` or `debug handoff`. The handoff includes saved evidence on its
original check, including when reviewing an exported incident archive.

Use `debug verify --incident-dir DIR --save-on-failure` to collect evidence
as soon as verification finds that an exact replacement still fails. Gregale
saves the verification report first, then gives the evidence reads up to
five seconds in addition to the verification wait budget. The verification's
verdict determines the exit code. JSON output includes `evidence_collection`
with the read statuses and the evidence file when it was saved. Use
`debug status` to see what's available and whether a read can be retried.

For an exact failed replacement, `debug status` and `debug handoff` show
**What the evidence shows**. The summary ties the failed check, retained
request, and recorded release changes to their saved artifacts. It calls
out gaps such as expired requests or unavailable package history, even
when an earlier request summary is still saved.

In JSON, status and the handoff's verification checks expose
`evidence_summary.findings` and any `evidence_summary.gaps`. Each entry's
`source` identifies the artifact by filename and SHA-256 and gives the
JSON Pointer for the supporting field. An empty pointer refers to the
whole artifact. This works offline, including for exported archives.

Copy the `debug evidence` command beside a finding in status or in a
handoff opened from an incident directory or archive. The command
verifies the saved SHA-256, resolves the JSON Pointer, and emits just
the selected value as JSON. Agents can pass the finding's `source`
object directly to `--source`.

```sh
source=$(gregale --json debug status --incident-dir checkout-incident |
  jq -c '.evidence_summary.findings[] | select(.kind == "retained_request") | .source')
gregale debug evidence --incident-dir checkout-incident --source "$source"
gregale debug evidence --archive checkout.incident.json --source "$source"
```

Use `--summary` to open all saved sources behind the latest readable failed
replacement in one offline run, including when a later check recovered.
Supply either `--incident-dir` or `--archive`.

```sh
gregale debug evidence --archive checkout.incident.json --summary
```

The JSON `results` array includes each source and its verified `value` or
an `error` describing why it could not be opened. If the batch finds no
saved request or diff evidence, it reports that gap as an error for that
item. When a listed artifact is missing, unreadable, or has an archive
hash mismatch, the command keeps other verified results and exits 1.
If there is no readable failed replacement report, there is no summary
to open.

In a handoff from an incident directory or archive, **Open this check**
pins the failed check by its verification SHA-256. Use the timeline's
`open_check_command` in JSON or pass the full SHA-256 explicitly.
The fingerprint must match a readable failed replacement in the selected
incident. The command reports an error if that check is unavailable.

```sh
gregale debug evidence --archive checkout.incident.json \
  --summary --verification-sha256 "$CHECK_SHA"
```

For a failed replacement, `debug status` reads investigation evidence for
the latest verification. It suggests collecting evidence with `--save`
or reopening saved results with `--offline`. A temporary read failure
offers `--retry-missing` when that evidence still needs to be saved. The status
shows the latest outcome and any saved result separately, so an expired
request can still have an earlier saved summary.

Use `--retry-missing` to read and save only evidence that is both missing
and marked retryable. The result shows saved evidence alongside fresh reads,
and the retry stays attached to the same verification. When there are no
eligible reads, the command opens the saved results offline. In
`result.verification_evidence[]`, each result has `source: live` for a new
read attempt or `source: saved` for a reused result. A reused result includes
its original `observed_at` timestamp.

In JSON, read `investigation_evidence.state`, `collected_at`, and the
`request` and `release_diff` results. Each result reports its latest
`status`, any `saved_at` timestamp, and a `retryable` flag when a retry can
fill a gap. Follow `next_action.kind` and `next_action.command` for the
suggested step.

In a handoff from an incident directory, the evidence column offers
**Collect evidence** for an uninvestigated failed replacement or
**Retry missing reads** after a retryable failure. In JSON, the same action
is under `timeline[].next_evidence_action`.

```sh
gregale debug investigate --incident-dir checkout-incident \
  --verification-sha256 "$CHECK_SHA" --save
```

The SHA-256 pins the failed check even after a newer check recovers. Gregale
checks the fingerprint and its association with a saved capture before
reading live evidence, then saves results against that exact report. Use
`--retry-missing` to retry only eligible reads or `--offline` to review the
saved attempts for the pinned check. JSON receipts include
`verification_sha256` when a check is pinned.

Use `debug continue --incident-dir DIR` when you want to run the next
capture or verification. It advances one stage per invocation using the
saved app, scope, and verification options. With no wait budget it checks
once if eligible. If a saved retry time falls outside the budget, it
returns the eligible time immediately. When the next step is manual,
it shows the saved state and the next command using local files.

In a linked checkout, use `--latest` to select the newest readable incident
for the linked app and environment using the same ordering as `debug incidents`.

```sh
gregale debug continue --latest --wait 5m
gregale debug continue --latest --app checkout --environment staging --root ./incidents
```

Use `--app` and `--environment` to select the scope explicitly. An explicit
app uses the default environment unless you supply `--environment`. The search
starts in the current directory unless you specify `--root`. The result
identifies the selected directory.

Add `--actionable` to `--latest` to choose the newest incident that
appears in the actionable list for the same app and environment.

```sh
gregale debug continue --latest --actionable
```

When there is no actionable incident, the command returns immediately
with exit code 0 and shows the earliest retry time, if any. In JSON,
read `state: no_actionable_incident`, `action_taken: none`, and, when
incidents are waiting, `waiting_count` and `earliest_retry_at`.

In JSON mode, `action_taken` is `resume_capture`, `verify`,
`resume_verification`, `follow_replacement`, or `none`. When an incident is selected, the response
includes the resulting `state`, any saved `verdict`, `next_action`, and
the absolute `incident_dir`.
A successful continuation returns exit code 0 for any verdict.

When continuation runs a verification, `--save-on-failure` collects evidence
if the exact replacement still fails. It uses the same five-second evidence
read budget as `debug verify`. The JSON receipt includes
`evidence_collection` when collection was attempted, including partial
results or a failure to save evidence.

```sh
gregale debug continue --incident-dir checkout-incident \
  --follow-replacement "$DEPLOYMENT_ID" --wait 10m --save-on-failure
```

Use `--dry-run` to preview the next stage offline with the same incident
selection and wait budget. It returns immediately and reads only saved data.
When a stage can run, the preview prints a command with the exact
`--incident-dir` and any supplied change input or wait budget. A verification
preview with conditional collection includes `save_on_failure: true` in JSON
and carries `--save-on-failure` into the guarded command. A manual
step or a retry outside the wait budget shows the saved next action.

```sh
gregale debug continue --latest --actionable --dry-run
```

In JSON, the preview sets `action_taken` to `none`. Read `planned_action`
for the stage or `none` if there is no stage to run. Read `planned_command`
when a stage can run and `plan_reason` when a selected incident has no
stage to run.

A runnable preview includes a `plan_fingerprint` and adds `--expect-plan`
to the command for the exact incident directory. The fingerprint covers the
active capture, latest report for that capture, stage, change input, wait
budget, connection selection, conditional evidence collection, and any
follow-up ID. If the plan changes before a live check, the guarded command
exits 1 and returns a fresh preview with `outcome: plan_changed` and
`action_taken: none`.
If the selected follow-up closes while the command waits, the preview
also reports `plan_reason: follow_up_unavailable`.

If Gregale can't confirm when the fix took effect, set `CHANGE_TIME` to the
recorded completion time in RFC3339 format.

```sh
gregale debug continue --incident-dir checkout-incident --after "$CHANGE_TIME" --wait 10m
```

Use either `--after` or `--rollback-operation UUID` to start a new verification
against the saved baseline. Later retries reuse that input. For agents,
`next_action.kind` is `provide_change` when a change must be supplied, and
`next_action.inputs` lists the accepted flags and formats. Supply one input.
The suggested command carries forward an explicit `--for-follow-up` ID.
When a one-shot check shows an ongoing rollout or an unconfirmed gateway
handoff, `next_action.kind` is `inspect_rollout` and the command opens that
deployment with `release get`. After a rollout wait expires,
`resume_verification` points to the saved rollout and its next eligible check.

If the tracked deployment stops serving, status shows its ID and any
replacement candidates observed in the same environment. For one candidate,
copy the command from status. For several, set `DEPLOYMENT_ID` to the one
you want to verify.

```sh
gregale debug continue --incident-dir checkout-incident --follow-replacement "$DEPLOYMENT_ID" --wait 10m
```

This starts a new verification against the same incident baseline and
preserves the earlier report. Gregale rechecks the selected deployment's
scope and serving status. Use `--dry-run` to preview the choice.
`--follow-replacement` is exclusive with `--after` and
`--rollback-operation`. In JSON, `rollout_replacement` carries the previous
deployment ID and candidate IDs. `next_action.kind` is `follow_replacement`
with an exact `next_action.deployment_id`, or `choose_replacement` when
several candidates were observed.

Pass `--for-follow-up "$NOTE_ID"` to record replacement verification on an
open step. If the earlier verification was linked to a follow-up, its
replacement command carries that ID forward.

If the selected replacement still fails verification, status and handoff
show a `release diff` command comparing it with the rollout it replaced.
When a failing request was retained, its inspection command appears alongside
the comparison. These commands are prepared from the saved verification
report. JSON exposes the comparison as `release_diff`, with
`deployment_id`, `against_deployment_id`, and `command`. Handoff JSON
includes it on the relevant timeline check, with `inspect_request` when
available. Status JSON also exposes the direct link as `inspect_request`
alongside the investigation's `next_action`.

Use `--report PATH` to review a saved scoped or exact-request bundle
offline. The review shows the captured finding, route, serving releases,
and evidence gaps when recorded. It checks whether the saved evidence
contains a baseline for `debug verify` and prints the command when ready.
`gregale --json debug bundle --report incident.json` exposes the same
check as `verification.ready`. The command exits 0 when the file can be
reviewed. Live verification checks current access and post-change evidence.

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
the linked app and environment, or supply `--app`, `--environment`, and
`--root` as needed. Use `--incident-dir` or `--from` to select a specific
capture. The handoff includes **Where to look first** when the capture
recorded a lead, with matching saved evidence, capture time, and any
recorded gaps. JSON exposes these as `investigation` and `saved_evidence`
when available.

Record what to test, what you found, or what to do next with
`debug incidents note`. Choose `hypothesis`, `test_result`, or
`next_step` to label the note.

```sh
gregale debug incidents note --incident-dir checkout-incident \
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

Use `--for-follow-up` with a test result to record progress while the step
is open. The focused review includes the result and its evidence links.

```sh
gregale debug incidents note --incident-dir checkout-incident \
  --kind test_result --text 'Too few requests to confirm the timeout hypothesis.' \
  --for-follow-up "$NOTE_ID"
```

Use `--completes` when the result finishes the step.

```sh
gregale debug incidents note --incident-dir checkout-incident \
  --kind test_result --text 'Timeout errors returned to baseline.' \
  --completes "$NOTE_ID"
```

Add a verification or evidence link to either result as needed. In JSON,
`open_follow_ups` lists the remaining steps. Each result's `for_follow_up`
or `completes` points to the original note's `note_id`. The step, all its
results, and their links travel with the incident archive.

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

If a saved progress result finishes the step, choose **Complete using this
result** beside it. The command reuses the text and evidence links from that
exact progress note. Gregale checks that it belongs to the open follow-up.

```sh
gregale debug incidents note --incident-dir checkout-incident \
  --completes "$NOTE_ID" --from-result "$RESULT_NOTE_ID"
```

In JSON, run the progress item's `complete_action.args` as provided. The
completion records the original progress note ID in `from_result`.

If the problem returns, choose **Reopen follow-up** from a completed review
in an incident directory. Supply a reason. The command pins the latest
completion and rejects an older completion ID when the step has since been
closed again.

```sh
gregale debug incidents note --incident-dir checkout-incident \
  --reopens "$COMPLETION_NOTE_ID" --text="Timeouts returned after the rollout."
```

The step returns to the open queue with its reason under `reopening` in
JSON. The review and exported archives include the reopening, earlier
completion, and saved evidence. To reopen from JSON, choose the
`reopen_follow_up` action and append `--text=<reason>` as one argument to
its `args`.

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

### Review or move a saved incident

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

Use `--top-route` to find and capture the confirmed route with the most
observed 5xx, even when app-wide health is green. Capture uses the window
and serving releases from discovery. The bundle reports the selection in
`route_selection` and includes the route evidence and verification baseline
when confirmed. When discovery has no confirmed route, `route_selection`
reports why. Use either `--top-route` or an explicit route or request ID.

```sh
gregale debug bundle checkout --environment staging --top-route --signal auto --incident-dir checkout-incident
```

Auto mode first looks for confirmed recurring 5xx. If it finds none, it
looks for a verified p95 regression using the same scoped health result and
closed telemetry window. The selected route keeps the verified window
and serving releases. The bundle and JSON capture receipt record the
selected signal and reason under `route_selection`, with each attempted
signal's result in `route_selection.checks`. If the evidence supports
neither signal, the summary explains the outcome of each check.

```sh
gregale debug bundle checkout --environment staging --top-route --signal auto --wait 5m --incident-dir checkout-incident
```

Use `--wait` with automatic capture to recheck pending evidence at the
next closed telemetry window, including the ingestion allowance. The CLI
shows why it is waiting and when it will check again. A confirmed
finding, a clear result for both signals, or an access or scope error
ends the wait. At the deadline, the CLI saves the latest completed
capture with `wait_timed_out: true`. If the budget expires before the
first capture completes, the CLI reports an error. JSON mode emits one
final result.

```sh
gregale debug bundle --incident-dir checkout-incident --resume-capture --wait 5m
```

Resume a pending automatic capture with its saved app and environment.
The next eligible check accounts for the closed telemetry window and any
saved server retry time. `debug status` and deferred resume commands show it
as `next_action.retry_at` in JSON mode. Both `debug bundle --resume-capture`
and `debug continue` wait if that check fits within the supplied budget.
If a temporary failure delays the first resumed read past the budget, the
saved capture keeps its observation time and records the new retry time.

The directory keeps the original `incident.json` and each subsequent capture.
The first saved capture with a usable verification baseline is
published as `baseline.json`, which `debug verify --incident-dir` picks up
automatically. `debug handoff --incident-dir` shows the capture timeline
and associates verification results with the capture they used.

Add `--signal latency` to `--top-route` to find a slowdown even when requests succeed. It
selects the largest absolute p95 increase above 20% among routes with at
least 100 observed requests on each side. It compares the latest closed
five-minute window with the preceding window on the same release, or with
the last full window before a recent recorded rollout. The bundle reports
both windows, request counts, and release IDs. When a single retained slow
request is available, it links to that request, preferring HTTP 2xx, and shows
available startup, guest, and dependency timing for the sample. These sample
timings can overlap.

The startup breakdown uses those same two windows. It shows request counts
and total request p95 for warm and cold-start requests, plus the cold-start
share of observed traffic. Each group needs 100 observed requests in a
window for its p95 to be shown. Sparse groups still show their counts and
contribute to the cold-start share.

When the cold-start share rises or cold-start request p95 increases by more
than 20%, the bundle looks for a retained cold-start request with a verified
wake association in the current route and release window. It shows recorded
startup timing when available and an `app wake-timeline` command for that
wake. The timeline read checks its own event retention. The bundle indicates
when a verified association is unavailable.

When a faster retained 2xx is available below the current p95, the bundle
compares it with the slow request from the same method, route, release,
five-minute window, and cold-start status. It links to both requests and
shows total latency, available startup and guest timings, and the longest
calls to a shared dependency group with the largest recorded timing
difference. Missing or truncated timing evidence is identified alongside
the comparison.

For a confirmed latency regression across a recorded rollout, **What
changed?** shows a short preview of changed configuration keys, packages,
and runtime settings for the two measured releases. It identifies missing
configuration or package history and gives the exact `gregale release diff`
command when both releases can be verified, even if the preview is unavailable.

To check a known route, combine `--route 'METHOD /path'` with `--signal latency`.
The bundle reports p95 and request counts for both comparable windows even
when p95 stays at or below 120% of baseline. A confirmed regression saves a
baseline for `debug verify`. Sparse traffic, split releases, and telemetry
gaps return an inconclusive route verdict with a reason.

Add `--startup-group warm` or `--startup-group cold-start` to capture a
regression for that group on the exact route.

```sh
gregale debug bundle checkout --environment staging --route 'POST /checkout' --signal latency --startup-group cold-start --output slowdown.json
```

The selected group needs 100 observed requests in each window and a p95
above 120% of its own baseline. The bundle saves the group as the
verification target even if route-wide p95 stays within range. Both
measurements appear in the capture.

Use `--top-route` with `--signal latency` and a startup group to find the
affected route.

```sh
gregale debug bundle checkout --environment staging --top-route --signal latency --startup-group cold-start --output slowdown.json
```

Discovery ranks eligible routes by the absolute p95 increase in that group.
It captures the largest confirmed regression and saves the group for
`debug verify`. A scan with enough traffic and no regression reports a
different result from a scan with too few group requests to compare.

With a startup group selected, the slow request is at or above that
group's p95. The faster request is a retained 2xx below the same p95 from
the same group, route, release, and window. The bundle shows recorded
timings with inspect commands for both. If only the slow request is
available, it explains why the faster match is unavailable. Cold-start
evidence can include a command for a recorded wake timeline.

For a confirmed startup-group regression, the bundle also looks for an
individual request closest to the group's baseline p95 in the baseline
window. The before-and-during comparison shows both release IDs, recorded
startup and guest timings, and timings for a shared dependency when
available. Both requests have an inspect command. A missing baseline
request leaves the grouped p95 measurements and any verified current
request available.

Use `--route 'METHOD /path'` to start with a known route in the selected
environment. The bundle reports its observed requests and 5xx counts, links
to a retained failure when available, and saves a verification baseline when
the route meets the recurring 5xx threshold. A route can be failing while
app-wide health is green. Sparse traffic or incomplete telemetry can make
the route assessment inconclusive. Use the exact telemetry path template
for parameterized routes, such as `POST /orders/{id}`.

When the selected route meets the failure threshold, `route.failure_patterns`
groups recorded database, dependency, guest execution, and startup failures
across up to five recent retained 5xx requests in that window. Each pattern
shows how many sampled requests recorded its signal and links to one exact
request. One request can record multiple signals. Mixed signals, unavailable
or truncated evidence, and unclassified requests are visible in the report.
Rows that represent multiple requests still count toward the route totals.

**Compare with a successful request** pairs the selected individual 5xx
with a retained 2xx on the same route, environment, and release in that
window. It prefers the same cold-boot flag and then the closest recorded
time. The comparison shows HTTP statuses, guest outcomes, and up to five
dependency differences with two exact request commands. Dependency rows
compare the same recorded group and show the longest retained call when
timing is available. Timing alone appears as a difference at 10 ms or more.
Missing requests and incomplete evidence are visible.

**What changed?** compares the last full five-minute window before a
recorded rollout started with the first full window after it completed.
Both windows must fall within the past hour. The bundle shows observed
request and 5xx counts, the releases they came from, and a command to
inspect the rollout. The failure patterns above describe the current route
window. Rollout timing helps narrow the investigation. Split traffic,
sparse requests, or missing telemetry can leave the comparison inconclusive.

When both windows identify a release, **Compare these releases** shows a
short summary of the recorded changes and a `gregale release diff` command
with both deployment IDs. The command opens the full retained diff. The
bundle reports unavailable package or configuration history and keeps
the exact command available when only the summary read fails.

**Where to look first** suggests one request to inspect when the route meets
the recurring 5xx threshold. It highlights a guest, startup, database, or
dependency signal when at least three failures were selected and that signal
appeared in a unique majority of them. It mentions what the paired successful
request recorded when the comparison supports the same signal. If a verified
release diff shows a recognized PostgreSQL driver change alongside a recorded
PostgreSQL error or timeout, the lead includes both facts and the driver versions.

Mixed signals and gaps in the sample are shown explicitly. When there is no
clear lead, **Where to look first** links to an available retained failure.
The pattern list keeps its representative request commands.

For recurring 5xx, the bundle includes the exact retained request timeline
and its scoped telemetry window when diagnostic access and evidence are
available. For a failed candidate, it includes the recorded failure stage
and a link to that release's build logs. The report excludes raw build and
runtime logs, request bodies, headers, SQL, and raw spans. A partial report
keeps available observations and records unavailable, stale, or denied reads.

The command writes JSON to stdout by default. `--output PATH` writes a private
local file and prints a summary with exact request commands for any patterns
found. `gregale debug bundle <slug> <request-id>` still exports the
exact-request bundle with its lookback and optional deployment comparison.
When a route finding's window has expired or its original scope cannot be
verified, the bundle reports the reason and offers a fresh route scan.
In CLI JSON, the scan is in `next_command`.
MCP clients can call `gregale_get_scoped_incident_bundle` from `diagnose` for
the scoped report.

## Verify recovery after a change

```sh
gregale debug verify --from incident.json
gregale --json debug verify --from incident.json --after 2026-11-30T12:00:00Z
gregale debug verify --from incident.json --wait 10m
gregale debug verify --from incident.json --rollback-operation OPERATION_ID --wait 10m
gregale debug verify --from slowdown.json --wait 10m
gregale debug verify --from slowdown.json --startup-group cold-start --wait 10m
```

Use a scoped bundle with a recurring-5xx or latency observation. Verification
reads the same app and environment. For a 5xx bundle, it reports the counts,
sample times, and serving release IDs before and after the change.

When capture confirms recurring 5xx on a selected route or the route of the
retained request, it saves that route and its measured counts. Verification
then checks that same route and shows it with the before and after counts.
App health bundles use app-wide request counts in the selected environment
when capture finds recurring 5xx and has no confirmed route.

When a route bundle records a failure signal, verification also checks
whether that signal appears in up to five distinct retained 5xx requests
in the post-change window. It shows the matching sample counts before and
after, highlights gaps in the evidence, and links to an exact request when
the signal recurs. If another signal is recorded, verification can show a
request for that signal too. With zero observed 5xx, there is no failure
sample to inspect. The route verdict still comes from the observed 5xx
counts, so read the sampled signal alongside it.

When a new release is the sole serving release and its rollout completion is
recorded, verification uses that timestamp. When automatic detection cannot
confirm completion, the report explains why and records the observed serving
deployment IDs. Common reasons include split traffic, the baseline deployment
still serving, an active rollout, and a missing completion time.
Read `change_detection.reason`, `change_detection.serving_deployment_ids`, and
the optional `change_detection.deployment_id` in JSON. Saved status and
handoff reports carry the same evidence.

A retry command printed without a saved report can include `--release`
and `--after` to keep checking the same rollout. Use the recorded rollout
completion time with those flags.

With `--wait`, verification follows the exact deployment once it identifies
an active rollout, including a canary sharing traffic with the baseline
release. Verification checks post-change traffic after the deployment finishes
its rollout and is the sole serving release. An abort, failure, or replacement
ends the wait with an inconclusive result. If the wait expires, the report
saves the deployment ID and next eligible check time. Resume from the incident
directory to continue tracking the same deployment.
If the first resumed read returns a server retry time beyond the wait budget,
the saved result carries that time into the next resume.

```sh
gregale debug verify --incident-dir incident --wait 10m
gregale debug verify --incident-dir incident --resume-latest --wait 10m
```

Use `--for-follow-up` with `--incident-dir` to save verification as progress
on an open step. Gregale validates the follow-up ID before checking live
telemetry, then records the verdict and a link to the exact saved report.
Recording progress leaves the follow-up open. If the step closes during
`--wait`, verification stops before the next live check and keeps the latest
completed result when available. A resume that shows an earlier result while
waiting for the next eligible check adds no progress note.

```sh
gregale debug verify --incident-dir checkout-incident --for-follow-up "$NOTE_ID" --wait 10m
```

In JSON, read `follow_up_progress.follow_up_note_id`, `result_note_id`, and
`verification_sha256` to identify the step, note, and verification report.
If the report was saved but progress could not be recorded,
`follow_up_progress.error` reports the problem and the exit code reflects
the verification verdict.

For a rollback, pass the operation
UUID from the rollback receipt to `--rollback-operation`. Verification uses
the committed completion time after confirming the operation's app and
environment and that its target is the sole serving release. With `--wait`,
the CLI follows a pending operation and then waits for post-rollback traffic.
A failed rollback or a target that is no longer the sole serving release makes
verification inconclusive.

For a config change or a change without a recorded rollout or rollback, pass
the recorded completion time using `--after`. Choose either `--after` or
`--rollback-operation`. The request observation must fit entirely after the
change. Route verification uses closed telemetry minutes
with a 30-second ingestion allowance.

When the latest five-minute window is sparse, route-level 5xx verification
adds adjacent post-change windows, up to 30 minutes. It uses the shortest
verified interval that meets the request or failure threshold. Each extension
must have continuous telemetry coverage and fit one confirmed serving period
for the same release. The output shows the exact extended interval, counts,
and serving release. If verification stops widening a sparse window, the
CLI shows why. Common reasons include incomplete telemetry, an unconfirmed
serving period, and the 30-minute limit. When a wider window would overlap
the change, the CLI shows when it first becomes eligible. The regular retry
time still applies to checks that can use the shorter window.

Use `--wait` to let the CLI recheck until verification finds recovery or
recurring failures. The CLI shows the reason for waiting and the next
eligible check time when known. Access and scope errors surface immediately.
At the deadline the CLI exits 2 with the latest completed result and its
counts, when available. JSON mode emits one final result and marks an
expired wait with `wait_timed_out: true`.

```sh
gregale debug verify --from incident.json --wait 10m --output recovery.json
gregale debug verify --report recovery.json
gregale --json debug verify --report recovery.json
```

`--output` saves the final result to a new private JSON file, including the
checked time, measured evidence, serving releases, and any wait timeout.
`--report` reviews that file offline and returns the saved verdict's exit
code. Share the report with a teammate or pass the JSON to CI. Run the
follow-up printed by the original verification to reuse your local bundle
path and connection settings. A printed file-based resume uses `--save-next`
to write a new report in the same directory when the check runs or the
server supplies a new retry time. If the check is still waiting on its saved
retry time, the command can be run again once the check is eligible.
In JSON mode, `saved_report` gives the path when the command writes a report.

```sh
gregale debug verify --from incident.json --resume first-check.json --wait 10m --output retry.json
```

Resume an inconclusive check using the original incident bundle and a report
containing resume metadata. The bundle must match the saved SHA-256 digest.
The report supplies the change time, rollback operation, or detected rollout
when recorded, along with the startup group. A saved rollout must still be
the sole serving release with the same confirmed completion time.
Set `--wait` to include the saved retry time in the new wait budget.
If the budget expires before another check completes, the command returns
the last completed result and marks the wait as expired. A resume without
`--wait` returns the saved result if its next check is still pending.
For a report created before resume metadata was available, run a fresh check
with `--from` and save its result using `--output`.

```sh
gregale debug verify --report retry.json --against first-check.json
```

Use `--against` to compare two saved reports offline. The comparison shows
both verdicts, measured windows, request counts, serving releases, and the
observed 5xx rate or p95. A metric delta requires two conclusive checks with
measurements for the same app, environment, route, signal, and startup group.
The delta is the value from `--report` minus the value from `--against`.
With `--json`, read `comparable`, `delta`, and the reason when a delta is
unavailable. The command returns the verdict's exit code from `--report`.

- **Recovered** means at least 50 post-change requests were observed with a
  5xx rate below 5%. The CLI exits 0.
- **Still failing** means at least five 5xx met the health failure criteria.
  An exact request handoff is included when available. The CLI exits 1.
- **Inconclusive** includes sparse traffic on the selected route or app,
  unavailable diagnostic access, incomplete telemetry, and windows that
  overlap the change. The CLI exits 2.

When a follow-up is available, `Next` gives a command and JSON output
includes `next_command`. With sparse traffic, the retry keeps the bundle,
startup group, and change source. Run it at the displayed retry time when
known. A failed rollback links to the exact operation. A replaced rollback
target links to scoped app status. If a startup baseline is missing,
verification offers a pinned recapture when the original windows and serving
release still support the selected group's regression.

For a latency bundle, verification reports p95 before the regression,
during it, and after the change. It starts with a closed five-minute
post-change window and can widen in five-minute steps up to 30 minutes.
The shortest verified interval with at least 100 requests in the selected
route or startup group supplies the post-change p95. Gregale computes it
from the retained request weights across that interval and shows the
interval and count. A p95 at or below 120% of the saved pre-regression
p95 exits 0. A higher p95 exits 1 and identifies any improvement since
the regressed window. If verified windows remain sparse, the result stays
inconclusive and shows why widening stopped.

The startup breakdown shows warm and cold-start request counts, each
group's p95, and cold-start share before the regression, during it, and
after the change. Each group uses its own pre-regression p95 and the same
120% recovery target. A group needs 100 observed requests in each compared
window. If a saved bundle predates startup breakdowns, verification can
show current startup counts and marks the historical comparison unavailable.
The CLI exit code and `--wait` follow the target in the saved bundle,
whether that is the route or a captured startup group. Pass
`--startup-group warm` or `--startup-group cold-start` to select a group
explicitly. The output shows route-wide p95 alongside a group result.
With `--wait`, sparse post-change traffic for the selected group stays
pending through the next eligible check or the deadline. A missing or sparse saved baseline needs
a new capture.

For a selected group with comparable p95 measurements, the CLI shows retained
request timings before the regression, during it, and after the change, including
when the group recovers. Each available request has an inspect command and can
include recorded startup, guest execution, and slowest dependency timings.
The post-change request is the retained individual request closest to the
group's p95. Missing and unverified requests are identified per window.

The result leads with the selected group's p95 change since the regression.
It highlights the largest recorded change in startup, guest execution, or
the longest call to a shared dependency group. If those timings show no
change, it can highlight the difference in total request latency. The inspect
command opens the request with the higher value for the highlighted timing.
Missing or truncated request timings are marked as unavailable for comparison.

When a warm or cold-start group is still above its target, its verdict can
include a `Next` command for an individual slow request in that group. Cold
starts also show an inspect command for the recorded wake timeline when
available. If no eligible request was retained or the sample could not be
verified, the group verdict explains which evidence is missing.

When the route is still above target, verification shows one slow request
from the post-change window, with any recorded startup, guest execution, or
dependency timing and a `Next` command to inspect it. If an individual request
cannot be verified, the output says so and keeps the route-level verdict.

The check uses passive observations of the scoped request signal. For the
same verdict and reason codes in MCP, pass the bundle's
`verification_baseline` to `gregale_verify_incident_recovery` in `diagnose`.

## Why was my release rolled back, or why is it waiting?

```sh
gregale debug rollout my-api
gregale debug rollout my-api --deployment-id 7d1e2f3a-...
```

The command explains your newest canary release, or the one you name.
`gregale debug explain` is the same command. It shows:

- the safe-release decision: rolled back, held, rolling out or complete, with
  the rule and the numbers the decision used;
- your routes on the release compared with the stable release over the same
  window, worst first;
- up to three example requests from the worst route (server errors, or the
  slowest requests when the release was rolled back for latency), each with
  the command that opens its full evidence;
- the release's open regressions and their suspected dependency.

A release rolled back by a route health monitor, an alert or a profile check
shows that reason instead of a decision. The same data is available from
`GET /v1/apps/{slug}/debug/rollout`.

Turn on [request tracing](tracing.md) to see database, cache and HTTP calls and
your app's own log lines on each example request.
