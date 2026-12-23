# Verify that a fix recovered an incident

After you ship a fix, roll back or change configuration, `gregale debug
verify` measures the route and signal the incident captured and reports
**Recovered**, **Still failing** or **Inconclusive**, with an exit code CI
can read. `gregale debug incident advance` runs the next capture or check
for a saved incident, one step at a time.

## Verify a change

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

## When the change took effect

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

## Verify from an incident directory

Run verification from a saved incident directory to use its baseline and
keep each result next to the capture. `--resume-latest` continues the
latest check when its verdict is inconclusive.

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

## Verify a rollback or configuration change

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

## Sparse traffic and wider windows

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

## Wait for a verdict

Use `--wait` to let the CLI recheck until verification finds recovery or
recurring failures. The CLI shows the reason for waiting and the next
eligible check time when known. Access and scope errors surface immediately.
At the deadline the CLI exits 2 with the latest completed result and its
counts, when available. JSON mode emits one final result and marks an
expired wait with `wait_timed_out: true`.

## Save and resume reports

Save a check to a file to share it or resume it later.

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

## Compare two reports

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

## Verdicts and exit codes

Each check ends with one of three verdicts.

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

## Verify a latency fix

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

## Verify from MCP

The check uses passive observations of the scoped request signal. For the
same verdict and reason codes in MCP, pass the bundle's
`verification_baseline` to `gregale_verify_incident_recovery` in `diagnose`.

## Continue an incident step by step

Use `debug incident advance --incident-dir DIR` when you want to run the next
capture or verification. It advances one stage per invocation using the
saved app, scope, and verification options. With no wait budget it checks
once if eligible. If a saved retry time falls outside the budget, it
returns the eligible time immediately. When the next step is manual,
it shows the saved state and the next command using local files.

In a linked checkout, use `--latest` to select the newest readable incident
for the linked app and environment using the same ordering as `debug incidents`.

```sh
gregale debug incident advance --latest --wait 5m
gregale debug incident advance --latest --app checkout --env staging --root ./incidents
```

Use `--app` and `--env` to select the scope explicitly. An explicit
app uses the default environment unless you supply `--env`. The search
starts in the current directory unless you specify `--root`. The result
identifies the selected directory.

Add `--actionable` to `--latest` to choose the newest incident that
appears in the actionable list for the same app and environment.

```sh
gregale debug incident advance --latest --actionable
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

## Collect evidence while continuing

When continuation runs a verification, `--save-on-failure` collects evidence
if the exact replacement still fails. It uses the same five-second evidence
read budget as `debug verify`. The JSON receipt includes
`evidence_collection` when collection was attempted, including partial
results or a failure to save evidence.

```sh
gregale debug incident advance --incident-dir checkout-incident \
  --follow-replacement "$DEPLOYMENT_ID" --wait 10m --save-on-failure
```

## Preview the next step

Use `--dry-run` to preview the next stage offline with the same incident
selection and wait budget. It returns immediately and reads only saved data.
When a stage can run, the preview prints a command with the exact
`--incident-dir` and any supplied change input or wait budget. A verification
preview with conditional collection includes `save_on_failure: true` in JSON
and carries `--save-on-failure` into the guarded command. A manual
step or a retry outside the wait budget shows the saved next action.

```sh
gregale debug incident advance --latest --actionable --dry-run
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

## Supply the change time

If Gregale can't confirm when the fix took effect, set `CHANGE_TIME` to the
recorded completion time in RFC3339 format.

```sh
gregale debug incident advance --incident-dir checkout-incident --after "$CHANGE_TIME" --wait 10m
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

## Follow a replacement deployment

If the tracked deployment stops serving, status shows its ID and any
replacement candidates observed in the same environment. For one candidate,
copy the command from status. For several, set `DEPLOYMENT_ID` to the one
you want to verify.

```sh
gregale debug incident advance --incident-dir checkout-incident --follow-replacement "$DEPLOYMENT_ID" --wait 10m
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

## Related

- [Capture an incident with a debug bundle](debug-capture.md)
- [Open the evidence behind an incident](debug-evidence.md)
- [Write an incident handoff with notes and follow-ups](debug-follow-ups.md)
- [Check an app and explain a rollback](debug-status.md)
