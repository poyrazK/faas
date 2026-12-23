# Capture an incident with a debug bundle

A debug bundle saves the evidence for one incident: the finding, the route,
the serving releases, an exact retained request when one exists, and a
baseline that `gregale debug verify` can check after you ship a fix. Capture
one when [`debug status`](debug-status.md#is-my-app-ok) shows recurring 5xx
or a route got slower.

## Save a bundle

Save the evidence for a failing route or app before you change anything, so
you can check the fix against it later.

```sh
gregale debug bundle --output incident.json
gregale debug bundle my-api --env staging
gregale debug bundle checkout --env staging --top-route --output incident.json
gregale debug bundle checkout --env staging --top-route --signal latency --output slowdown.json
gregale debug bundle checkout --env staging --route 'POST /checkout' --signal latency --output slowdown.json
gregale debug bundle --env staging --route 'POST /checkout' --output incident.json checkout
gregale debug bundle --report incident.json
```

From a checkout linked to one app, the first command uses its linked
environment. Use a slug or `--app` to choose another app and `--env`
to select a registered environment. The report uses the same primary finding
as `debug status`. It includes the captured scope, serving releases, and
timestamps for each evidence read.

## Start an incident in one step

Use `debug start` to save an incident with one command. It looks for confirmed
recurring 5xx and falls back to a verified p95 latency regression. In a linked
checkout, `gregale debug start` uses the linked app and environment.

```sh
gregale debug start --app checkout --env staging
gregale debug incidents --app checkout --env staging
```

Start creates a private incident directory under the current directory and
prints the saved finding and next command. With `--json`, it returns the
absolute `incident_dir`, saved `state`, and structured `next_action`. Use
`--wait` to give pending evidence time to arrive. A quick capture with
pending evidence returns `capture_pending` and can be picked up with
`debug incident advance` from the same directory.

Set `INCIDENT_DIR` to the directory from the start result to pick up the
incident later.

```sh
gregale debug status --incident-dir "$INCIDENT_DIR"
gregale debug incident advance --incident-dir "$INCIDENT_DIR" --wait 10m
gregale debug handoff --incident-dir "$INCIDENT_DIR"
```

Capture saves `incident.json` once. Each verification result is saved in a
separate file, including an inconclusive check or a timed-out wait.
`--resume-latest` reuses the latest report by recorded check time when its
verdict is inconclusive. Handoff loads the directory's history offline.

## Capture the route with the most errors

Use `--top-route` to find and capture the confirmed route with the most
observed 5xx, even when app-wide health is green. Capture uses the window
and serving releases from discovery. The bundle reports the selection in
`route_selection` and includes the route evidence and verification baseline
when confirmed. When discovery has no confirmed route, `route_selection`
reports why. Use either `--top-route` or an explicit route or request ID.

```sh
gregale debug bundle checkout --env staging --top-route --signal auto --incident-dir checkout-incident
```

Auto mode first looks for confirmed recurring 5xx. If it finds none, it
looks for a verified p95 regression using the same scoped health result and
closed telemetry window. The selected route keeps the verified window
and serving releases. The bundle and JSON capture receipt record the
selected signal and reason under `route_selection`, with each attempted
signal's result in `route_selection.checks`. If the evidence supports
neither signal, the summary explains the outcome of each check.

```sh
gregale debug bundle checkout --env staging --top-route --signal auto --wait 5m --incident-dir checkout-incident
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
and `debug incident advance` wait if that check fits within the supplied budget.
If a temporary failure delays the first resumed read past the budget, the
saved capture keeps its observation time and records the new retry time.

The directory keeps the original `incident.json` and each subsequent capture.
The first saved capture with a usable verification baseline is
published as `baseline.json`, which `debug verify --incident-dir` picks up
automatically. `debug handoff --incident-dir` shows the capture timeline
and associates verification results with the capture they used.

## Capture a slow route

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

## Capture warm or cold-start requests

Add `--startup-group warm` or `--startup-group cold-start` to capture a
regression for that group on the exact route.

```sh
gregale debug bundle checkout --env staging --route 'POST /checkout' --signal latency --startup-group cold-start --output slowdown.json
```

The selected group needs 100 observed requests in each window and a p95
above 120% of its own baseline. The bundle saves the group as the
verification target even if route-wide p95 stays within range. Both
measurements appear in the capture.

Use `--top-route` with `--signal latency` and a startup group to find the
affected route.

```sh
gregale debug bundle checkout --env staging --top-route --signal latency --startup-group cold-start --output slowdown.json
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

## Capture a known route

Use `--route 'METHOD /path'` to start with a known route in the selected
environment. The bundle reports its observed requests and 5xx counts, links
to a retained failure when available, and saves a verification baseline when
the route meets the recurring 5xx threshold. A route can be failing while
app-wide health is green. Sparse traffic or incomplete telemetry can make
the route assessment inconclusive. Use the exact telemetry path template
for parameterized routes, such as `POST /orders/{id}`.

## Read the failure patterns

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

## What the bundle contains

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

## Review a saved bundle

Use `gregale debug bundle --report PATH` to review a saved scoped or
exact-request bundle offline. The review shows the captured finding, route, serving releases,
and evidence gaps when recorded. It checks whether the saved evidence
contains a baseline for `debug verify` and prints the command when ready.
`gregale --json debug bundle --report incident.json` exposes the same
check as `verification.ready`. The command exits 0 when the file can be
reviewed. Live verification checks current access and post-change evidence.

## Related

- [Open the evidence behind an incident](debug-evidence.md)
- [Verify that a fix recovered an incident](debug-verify.md)
- [Write an incident handoff with notes and follow-ups](debug-follow-ups.md)
- [Check an app and explain a rollback](debug-status.md)
