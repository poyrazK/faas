# Roll back to an earlier revision

Every deploy creates an immutable revision, numbered per app: `v41`, `v42`,
`v43`. Rolling back puts an earlier revision back on traffic. It reuses that
revision's build, so nothing is rebuilt.

## Find and protect a production revision

```bash
gregale release rollback target list my-api
gregale rollback protect my-api --to v43 --ttl 168h
```

`target list` shows the release serving all traffic in the default environment,
recent production revisions and older protected revisions. Each row reports
the latest health observation, code rollback readiness, any blocker, layer
bytes and active protection deadlines. Use `--json` for the deployment IDs
and timestamps. A release can have passed its health checks and still be
blocked by a migration or a missing artifact.

Each page shows up to ten targets. The first includes the last healthy
revision when available. Use the printed `--cursor` command to see older
targets. In JSON, pass `next_cursor` as the next request's `cursor` query
parameter or CLI flag value. The cursor remembers which target the first
page pinned.

`protect` retains the deployment record, root filesystem, sidecars and
signatures for 1 second to 168 hours. The default is 168 hours. Renewing a
hold never shortens it. A manual hold does not certify health, retain a
database backup or guarantee a warm start.

## Return to the last verified production release

```bash
gregale rollback check my-api --last-healthy
gregale rollback my-api --last-healthy --expected-current v44 --wait
```

Gregale automatically protects up to two revisions for seven days from
each successful production observation. Evidence comes from a healthy
route monitor baseline, an attributed production promotion probe, a
verified code rollback or a verified database switch. The revision must be
serving all production traffic at observation time. A later failed check
removes automatic eligibility. Existing releases start with unknown health
until observed.

`--last-healthy` selects the most recently verified previous revision.
Both commands pin the target and the current deployment by ID. The server
checks the selection again when accepting a rollback. Missing or stale
evidence, a traffic change, or a blocked target stops the operation.
Gregale never silently skips to an older release. To review a migration
or restore a database, select the revision explicitly with `--to`.

## Set a cutover deadline

Use `--cutover-within` to limit how long Gregale may wait before switching
traffic. For example, this request gives the server five minutes to
prepare and check the revision.

```bash
gregale rollback my-api --last-healthy --cutover-within 5m --verify --verify-before-cutover --wait
gregale rollback my-api --to v41 --expected-current v44 --cutover-within 5m --no-wait
```

Use a positive duration in whole seconds. The server saves the absolute
`cutover_deadline` when it accepts the rollback. Preparation, binding checks,
blocked time and pre-cutover probes all count toward the deadline. A
disconnect or worker restart doesn't reset it. Omitting the flag keeps
the existing behavior. You can also set it on a `rollback undo` request.
Plain rollbacks and database restores have separate controls.

| Option | What it limits |
| --- | --- |
| `--cutover-within` | How long the server may wait to start routing, including both partial stages for a progressive rollback |
| `--guard-regressions` | Require healthy 5xx and p95 comparisons against the previous deployment during both partial stages. Requires `--progressive`. |
| `--traffic-window 3m` | Allow three-minute observation windows when the regular windows lack samples. Requires `--progressive --guard-regressions`. |
| `--undo-on-latency-failure` | Allow one protected undo after a confirmed p95 breach at full cutover. Requires `--progressive --guard-regressions`. |
| `--timeout` | How long the CLI waits for a result |
| `--health-timeout` | How long production verification runs after routing |

If the deadline passes before routing starts, Gregale prevents the switch
and records `rollback_cutover_expired`. Routing and production checks that
already started continue after full cutover. For a progressive rollback,
the deadline applies until the target reaches 100%. Expiry during a split
stops further increases and triggers a return to the previous revision.
A CLI timeout alone leaves the operation running.

## Cancel a checked app rollback

Use the operation UUID from the rollback receipt. Cancellation applies
while a standalone checked rollback or undo is `preparing`, `ready` or
`blocked`. It requires deploy access.

```bash
gregale rollback cancel my-api --operation 35af7fb2-b40a-4b19-a3ef-03e65ad40f99
gregale rollback status my-api --operation 35af7fb2-b40a-4b19-a3ef-03e65ad40f99 --json
```

Cancelling a progressive rollback at 10% or 50% records the stop before
attempting to return traffic to the previous revision. If restoration is
blocked, the operation stays `blocked` with `rollback_cancelled` and retries
only the return. Check `restoration.status` for `applied` to confirm that
the gateways installed the change. Repeating the cancellation returns
the same operation with its latest restoration status.
If full cutover or a service handoff wins the race, cancellation returns a
conflict.
Wait for the result and review `rollback undo` if the release needs to change.

In JSON, cancellation and expiry use the terminal `failed` status once
any required traffic restoration has been committed. Check `code` for
`rollback_cancelled` or `rollback_cutover_expired` and `stopped_at` for
the time Gregale recorded the stop. A cancellation also includes the
actor's account ID in `cancelled_by`. The cancel command succeeds when
the stop is recorded. A waiter on the stopped rollback exits nonzero.
To try again, submit a new checked rollback.

API clients can pass `cutover_within_seconds` on a checked code rollback
or undo, and call `POST /v1/apps/{slug}/rollbacks/{operation}/cancel`
without a request body.

## Verify a code rollback in production

Use `--verify --wait` to require sustained health after switching traffic.
Select the last healthy release or pin both revisions explicitly.

```bash
gregale rollback my-api --last-healthy --verify --stabilize-for 60s --consecutive-successes 5 --wait
gregale rollback my-api --to v41 --expected-current v44 --verify --wait
```

Verification supports public HTTP apps in the default environment.
Gregale saves the app's `release_probe_paths` when it accepts the rollback.
The default path is `/`. HTTP functions require explicit probe paths.
Use paths that are safe to call repeatedly with GET. Gregale rejects
unsupported apps before changing traffic.

### Test the prepared revision before switching traffic

Add `--verify-before-cutover` to a checked code rollback with `--verify`.

```bash
gregale rollback my-api --last-healthy --verify --verify-before-cutover --wait
gregale rollback my-api --to v41 --expected-current v44 --verify --verify-before-cutover --wait
```

Gregale prepares the target at 0% customer traffic. The gateway sends
a GET to each saved path on that specific revision. Every path must
return HTTP 2xx and the gateway must confirm the responding deployment.
A redirect, an unconfirmed response, or a timeout stops the rollback.
If the gateway cannot target prepared revisions, Gregale rejects the
request before preparation.

Gregale saves this check separately in `pre_cutover_health` on the rollback
receipt. Before switching traffic it rechecks the deployment pair, the
app's probe paths and the normal release gates. The prepared check must
still be fresh within 30 seconds of its start. An expired check or a
concurrent deployment stops the switch. Gregale never routes on the
strength of a previous rollback's check.

Use `gregale rollback diagnose my-api --operation <id>` to inspect the result.
If the check stops the rollback before traffic moves, fix the issue and
start a new rollback. The `rollback verify` command is for rechecking a
release that has already taken traffic.

### Confirm health after switching traffic

The verification clock starts when routing completes. Each round must
return HTTP 2xx from the exact target deployment on every saved path.
By default, at least three consecutive successful rounds must span at
least 30 seconds within two minutes. Set `--health-timeout` to change
that window. The separate `--timeout` limits how long the CLI waits.
Checks continue on the server if the CLI disconnects or you omit `--wait`.

With `--verify --wait`, the command succeeds only after verification passes.
If verification fails, the CLI exits nonzero. By default Gregale leaves
traffic in place. Use the operation ID from the rollback receipt to inspect the
latest probes and last failure, then recheck after fixing the problem.

```bash
gregale rollback diagnose my-api --operation 35af7fb2-b40a-4b19-a3ef-03e65ad40f99
gregale rollback verify my-api --operation 35af7fb2-b40a-4b19-a3ef-03e65ad40f99
```

`diagnose` is read-only. In `--json` output, `status: complete` means routing
finished. Check `verification.current.status` for `checking`, `passed` or
`failed`, and `verification_paths` for the saved paths. The receipt records
probe metadata without response bodies.

`verify` retries a failed check with the original policy and paths. It
requires the same release to still serve all traffic. It never repeats
the rollback. Running it again during a recheck follows that attempt.
The receipt retains the original failed attempt and up to two recent
failed retries alongside the current attempt.

### Verify real production requests

The readiness endpoint can return 200 while checkout requests fail. Add
`--verify-live-traffic` to check the restored deployment against the app's
production route 5xx budgets after the GET probes pass.

```bash
gregale api route monitor get my-api
gregale rollback my-api --last-healthy --verify --verify-live-traffic --wait
```

By default, Gregale requires an enabled route monitor with at least one 5xx budget.
For example, to monitor a new app, save the following array in `routes.json`.
The budget is 500 basis points, or 5%.

```json
[{"method":"POST","path":"/checkout","max_5xx_rate_bps":500}]
```

```bash
gregale api route monitor set my-api --mode enabled --expected-revision 0 --routes routes.json
```

Revision 0 is for an app with no saved configuration. For an existing
monitor, review its revision and keep any other routes and settings you
need. The rollback uses the monitor revision recorded at admission.

Gregale counts requests only after the gateways acknowledge this cutover.
Each route with a 5xx budget needs at least 20 requests in each of two consecutive
one-minute windows. Gregale allows 30 seconds for telemetry to arrive.
Every selected route must meet its budget in both windows to pass.
One route exceeding its budget with at least two 5xx responses in each
window fails verification. Latency budgets apply only with `--verify-latency`.

The traffic check has up to five minutes after the probes pass. Missing
telemetry or too few requests at the deadline fails verification without
authorizing an undo. A changed monitor or serving revision also prevents
success. A recheck requires the original monitor revision and fresh windows.
Allow enough CLI `--timeout` for preparation, probes and traffic verification.

To allow an automatic undo for a sustained traffic breach, add
`--undo-on-live-traffic-failure`.

```bash
gregale rollback my-api --to v41 --expected-current v44 --verify \
  --verify-live-traffic --undo-on-live-traffic-failure --wait
```

Gregale reads the latest settled windows again. The same route, generation
and budget must still show a breach. The protected undo checks below apply.
The separate `--undo-on-health-failure` option covers probe failures. You
can enable both. They share the same single undo with manual requests.

API clients set `verify` and `verify_live_traffic` to true and optionally
set `undo_on_live_traffic_failure` to true. Inspect `live_traffic.status`
and `live_traffic.reason` with `gregale rollback diagnose my-api --operation
<id> --json`. A passing probe result can precede the traffic decision.
On a breach, `live_traffic` includes the route, budget, window boundaries,
and chronological `requests` and `server_errors` counts. The original
verification fails with `live_traffic_violated` even if an undo starts.

### Detect slow requests that still return HTTP 200

Use `--verify-latency` with `--verify` to check the 95th percentile of
response time on every production route with a `max_p95_ms` budget. This
flag implies `--verify-live-traffic` and keeps any configured 5xx checks.
The enabled monitor must have at least one p95 budget. For example, this
configuration allows 500 ms for checkout and 250 ms for search.

```json
[
  {"method":"POST","path":"/checkout","max_5xx_rate_bps":500,"max_p95_ms":500},
  {"method":"GET","path":"/search","max_p95_ms":250}
]
```

After saving the budgets on the route monitor, run

```bash
gregale rollback my-api --last-healthy --verify --verify-latency --wait
```

Each p95 budget requires **100 eligible requests per minute** for two
consecutive minutes after gateway acknowledgment. Long-lived responses
do not count toward that minimum. Gregale estimates p95 separately for
each route and minute. A value equal to the budget passes.

If the same route exceeds its budget in both windows, verification fails
with `live_latency_violated`. For example, checkout p95 values of 750 and
810 ms both exceed 500 ms even when all requests return 200. A single
spike, missing latency data or too few samples keeps verification pending.
If the five-minute traffic deadline expires, verification fails with
`live_traffic_timeout`.

`--undo-on-latency-failure` opts a guarded progressive rollback into
p95 recovery. `--undo-on-live-traffic-failure` authorizes undo for a
confirmed 5xx budget breach. If both signals breach, the 5xx failure
takes precedence. An automatic undo and a verification retry inherit
the p95 checks and need fresh windows.

API clients set `verify`, `verify_live_traffic` and `verify_latency` to true.
The `live_traffic` receipt records the latency option, the selected route,
its `max_p95_ms` budget, and the two chronological `p95_latency_ms` and
`latency_requests` values. A successful check shows the route closest to
its limit. A latency failure shows a route that exceeded its limit twice.

### Roll back progressively

Use `--progressive` to limit how many requests reach a restored revision
while Gregale checks it. Choose a public, request-mode HTTP app with
enough production traffic for the **10% share** to supply at least
100 eligible requests per minute on each route with a p95 budget.
Enable a production route monitor with both 5xx and p95 budgets first.

Check traffic volume before requesting a progressive rollback.

```bash
gregale rollback check my-api --to v41 --progressive --guard-regressions --json
```

The read-only preview estimates the target and predecessor sample counts
at the 10% and 50% splits. For each budgeted signal it uses the lower
count from the latest two settled minutes on the current production
deployment. For example, 400 p95-eligible requests per minute project to
about 40 on the target at 10%, below the required 100. Add
`--guard-regressions` to check the predecessor's sample requirements too.
Add `--traffic-window 3m` to also project the per-window sample counts for
the three-minute fallback. Those projections use the same conservative
per-minute traffic estimate.

The JSON report includes `progressive_traffic` with the monitor revision,
window bounds, and per-route estimates. A split is `likely_sparse` if any
required estimate falls below its sample minimum, and `likely_sufficient`
if they all meet it. If Gregale cannot obtain a fresh report for the
current deployment, the preview reports `unavailable` with a reason. The
exit code follows the existing code rollback check. The rollback worker
still evaluates fresh traffic after the gateways acknowledge each split.

```bash
gregale rollback my-api --last-healthy --progressive --wait
gregale rollback my-api --to v41 --expected-current v44 --progressive --no-wait
```

The two commands show alternative selectors. Each submits a single
checked code rollback. The server runs every stage even if the CLI exits.
The target and the serving deployment must have the same deployment scope
to share traffic during a progressive rollback.

| Target traffic | What Gregale checks |
| --- | --- |
| 0% | Every configured GET path must return an attributed 2xx from the prepared target. |
| 10%, then 50% | Every eligible gateway confirms the exact split. Gregale then requires sustained healthy probes and two new settled minutes within the pinned 5xx and p95 budgets on the target. |
| 100% | After the final gateway acknowledgement, Gregale runs production health checks and requires fresh traffic evidence. |

Partial stages count only windows starting after the last gateway
acknowledgement. Gregale retries missed routing notifications. A gateway
that joins while a split is being verified must also acknowledge it.
The previous revision serves the remaining traffic until full cutover.
Each partial stage has five minutes to pass, or the configured health
timeout if longer. A stage with too
few requests cannot advance. The default CLI wait is 20 minutes, or
30 minutes with `--wait-for-recovery`. Use `--timeout` to override it.

A failed probe, sustained budget breach, monitor revision change or
timeout during a split stops the rollback. Gregale checks the original
deployment pair, weights and release controls before returning the
previous revision to 100%. Cancellation and failure record the return
as pending until the gateways confirm it. If a release control blocks that return,
the operation stays `blocked` and retries only the withdrawal. If
ownership changed, inspect current traffic.
After full cutover, automatic undo requires explicit consent through
`--undo-on-health-failure`, `--undo-on-live-traffic-failure` or
`--undo-on-latency-failure`.

Use `gregale rollback status my-api --operation UUID --json` to see
`stages`, including the traffic percentage, successful health rounds,
route evidence, deadline and any confirmed `restored_at`. Each stage's
`routing` reports its generation and acknowledged gateway count. The
top-level `routing` and `restoration` report confirmation at 100% and
after a withdrawal, respectively. During a split the operation stays
`ready`. API clients can set
`progressive` to true on an exact checked rollback. This enables all
four verification options. Each traffic shift requires a fresh capability
report from every serving gateway. If a gateway is still on an older build,
the operation reports `rollback_progressive_gateways_unavailable`. An active
split returns to its predecessor through the normal withdrawal checks.
This mode requires PostgreSQL and a public request-mode HTTP app.

At 10% and 50%, `comparison` shows target and predecessor 5xx rates, p95
latency, and sample counts for each monitored route in the same two
settled windows. It reports insufficient evidence when either deployment
lacks samples for a metric.

Add `--guard-regressions` to require a healthy comparison alongside the
absolute budgets and health checks at both partial stages.

```bash
gregale rollback my-api --last-healthy --progressive --guard-regressions --wait
```

Gregale compares each budgeted signal with the previous deployment in
the same two settled windows. Each deployment needs at least 20 requests
per window for 5xx or 100 eligible requests per window for p95. Gregale
withdraws the split when the same route and signal regresses in both
windows. A 5xx regression requires at least two target errors, a target
rate of at least 5%, and a rate at least three times the predecessor's
and five percentage points higher. A p95 regression requires an increase
of both 50% and 100 ms. A single bad window or insufficient samples keeps the
split in place while more evidence arrives. If the stage deadline
expires first, Gregale withdraws the split.

For low-traffic routes, allow two three-minute windows at each partial split.

```bash
gregale rollback my-api --last-healthy --progressive --guard-regressions --traffic-window 3m --wait
```

Gregale evaluates the one-minute windows first. A sustained breach or
regression there still withdraws the split. Gregale evaluates longer
windows when the one-minute checks are waiting solely for samples and
have no adverse window. It computes p95 from the eligible requests in
each longer window and requires the same absolute budgets, relative
thresholds, and sample minimums. Both windows must be settled, covered by
telemetry, and after the latest gateway acknowledgement.

The option sets a minimum stage deadline of nine minutes from the start
of each partial split. A configured cutover deadline still bounds the
whole operation. The default CLI wait becomes 28 minutes, or 38 minutes
with `--wait-for-recovery`. Status shows the selected fallback, the
observed window length, the deadline, and both deployments' counts when
available. API clients set `traffic_window_seconds` to `180`. Apply the
traffic-window migration and upgrade the rollback workers before using
the option.

`rollback status` shows whether the guard is checking, passed, or failed,
along with the route, signal, and reason when available. The JSON receipt
includes each stage's `regression_guard` and its gateway generation and
observation anchor. The 100% cutover uses the production checks in the
table above. API clients can request the guard with `guard_regressions: true`
and `progressive: true`. Apply the guard migration and upgrade the rollback
workers before enabling it.

### Undo after a sustained p95 breach at full cutover

```bash
gregale rollback my-api --last-healthy --progressive --guard-regressions \
  --undo-on-latency-failure --wait-for-recovery
```

At 100%, the same route must exceed its p95 budget in two settled
production windows. Gregale waits for a newer settled window and checks
that the breach persists. The displaced revision must also have been
within that route's p95 budget with at least 100 eligible requests in
each of the two accepted 50% windows. The deployment pair, gateway
generation and monitor revision must still match when undo starts.
The protected undo probes the displaced revision before switching and
verifies recovery with fresh production traffic after its own gateway
acknowledgment.

`rollback status` shows the last confirmation reason, the next check
time while a decision is pending, and the automatic undo deadline.
Sparse or unsettled samples wait for the next settled window.
Temporary read errors retry after a short delay. All retries share the
original deadline. Gregale closes the decision if the route recovers,
the deployment or monitor changes, or the deadline expires.
API clients set `undo_on_latency_failure: true` alongside
`progressive: true` and `guard_regressions: true`. Apply the latency undo
migrations and upgrade the rollback workers before enabling the option.

### Follow automatic recovery through production traffic verification

Use `--wait-for-recovery` to follow the original rollback and its automatic
undo in one command. For example, to restore the last healthy revision
and allow one automatic undo if production requests keep failing, run

```bash
gregale rollback my-api --last-healthy --verify --verify-live-traffic \
  --undo-on-live-traffic-failure --wait-for-recovery
```

The flag requires live traffic verification and at least one automatic
undo option. It implies `--wait` and cannot be combined with `--no-wait`.
The default timeout is 20 minutes for both operations together. Set
`--timeout` to change it. Disconnecting or timing out only stops the CLI.
Resume with the original ID without submitting another rollback.

```bash
gregale rollback status my-api --operation <original-id> --wait-for-recovery --json
```

When live traffic verification is enabled, an automatic undo inherits the
monitor revision, health policy and any requested p95 checks even if the CLI disconnects. The undo
probes the displaced revision before routing, checks production health,
and uses fresh request windows after its own gateway acknowledgment.
The original rollback's traffic cannot prove recovery. An undo cannot
trigger another undo. A manual undo has its own verification options.

With `--wait-for-recovery --json`, the result includes the original
`rollback` receipt, the linked automatic `undo` receipt when available,
and `recovery_status`.

| Recovery status | Meaning |
| --- | --- |
| `not_needed` | The original rollback passed production verification. |
| `verified` | The original verification failed and the automatic undo passed. `recovery_ms` measures from the failure to the fresh traffic check. |
| `blocked` or `skipped` | No automatic undo started. Check `rollback.auto_undo_code` for the reason. |
| `failed` | The automatic undo or its production checks failed. Inspect the undo receipt. |
| `insufficient_evidence` | The undo could not establish traffic health, for example because the request volume stayed too low. |
| `unconfirmed` | The wait ended early or the receipts could not establish recovery. |

Only `not_needed` exits zero. A failed original verification still exits
nonzero after a verified recovery, so CI can flag the failed rollback.

### Automatically undo a rollback after a confirmed probe 5xx

Use `--undo-on-health-failure` with `--verify` if you want Gregale to try
returning to the displaced revision. For example, if v41 fails verification,
this command allows one checked attempt to return to v44.

```bash
gregale rollback my-api --to v41 --expected-current v44 --verify --undo-on-health-failure --wait
```

You can also use `--last-healthy`. API clients set `"verify": true` and
`"undo_on_health_failure": true` alongside `target_deployment_id` and
`expected_current_deployment_id` in `POST /v1/apps/{slug}/rollback`.
The gateway must support probes to a prepared revision.

Gregale waits for the initial production check to fail. The last round must
show HTTP 5xx from v41. Gregale then repeats the failing GET on production
and requires another 5xx from v41. A timeout, 4xx, different revision,
changed probe configuration or recovery on the repeat GET leaves traffic
alone. Manual verification retries cannot trigger undo.

The same protection, release and traffic checks apply as for manual undo.
Gregale never acknowledges a migration or restores a database automatically.
It probes v44 at zero traffic and requires every saved path to pass before
routing. Routing must start within five minutes of the initial verification
failure or its deadline, whichever came first, and before the artifact hold
expires. After switching, Gregale verifies v44 with the original policy,
including live traffic checks if enabled.
That undo cannot trigger another undo.

The original `--wait` follows the automatic decision and exits nonzero for
the failed verification even when Gregale starts an undo. Check
`auto_undo_status` on the original receipt.

| Status | What to do |
| --- | --- |
| `pending` | Wait for confirmation with `gregale rollback status my-api --operation <original-id> --wait`. |
| `started` | Follow the undo with `gregale rollback status my-api --operation <undo_operation_id> --wait`. With live traffic verification, you can also use `--wait-for-recovery` on the original ID. |
| `skipped` or `blocked` | Inspect `auto_undo_code` and the original probes with `gregale rollback diagnose my-api --operation <original-id>`. |

Manual and automatic undo share one slot. If a manual undo wins the race,
the original receipt links to it. A recheck is unavailable while an undo
decision is pending or after an undo is accepted.

## Undo a checked app rollback

Suppose a checked rollback moved production from v44 to v41 and you need
to return to v44. Use the **original rollback operation ID** to preview
the move, then submit it with the health checks you want.

```bash
gregale rollback undo my-api --operation 35af7fb2-b40a-4b19-a3ef-03e65ad40f99 --dry-run
gregale rollback undo my-api --operation 35af7fb2-b40a-4b19-a3ef-03e65ad40f99 --verify --verify-before-cutover --wait
```

The preview shows the deployment pair, protected layer size, deadline,
warnings and any blocker. It exits nonzero when blocked. It never reserves
an undo, runs health probes or moves traffic. With `--json`, check `ready`
and `blocker_code`. API clients send the preview's `audit_id` as
`expected_audit_id` when requesting the undo.

Gregale protects the displaced revision's boot layers and signatures for
24 hours from the original cutover. The receipt shows `undo_until` when
the inventory could be protected. This hold is independent of manual
protection and health history. Extending a manual hold does not extend
the undo deadline. A missing inventory leaves the original rollback
available without promising an undo.

Undo applies to standalone checked app rollbacks in the default production
scope. The original target must still serve all traffic. Gregale checks
the deployment pair, release history, bindings and artifacts again. A
newer rollout or an expired window blocks the move, even if you already
ran the preview. Undo leaves databases and migrations unchanged. If a
release requires explicit acknowledgement, review a new checked rollback.

Each original operation accepts one undo. Check `undo_operation_id` on
the original receipt if the request was interrupted. Follow that ID with
`gregale rollback status my-api --operation <undo-id> --wait`. The new
receipt points back through `undo_of`. If the undo fails or you need to
change traffic again, start a new checked rollback. Verification is
opt-in for each operation.

## Check a rollback before changing traffic

Run a read-only check for a target revision or deployment ID.

```bash
gregale rollback check my-api --to v41
```

Gregale finds the release serving all traffic in the target's environment.
It checks a code rollback and a managed PostgreSQL restore against that same
pair of deployments. The command never changes traffic, creates a database,
or acknowledges a migration.

The default exit code follows the **code rollback** check. A full database
quota can block the restore while a code rollback still passes. To require
a database restore plan in CI and make sure v43 still serves, use

```bash
gregale rollback check my-api --to v41 --expected-current v43 --restore-databases --json
```

This preflight runs before the rollback. A confirmed database rollback also
[checks the restored app](rollback-with-database.md#verify-the-restored-app)
after it resumes. If that check fails, the database switch stays in effect.

The command exits zero only when the selected check passes. The JSON report
includes `mode`, `status`, and separate `code` and `database` results when a
pair can be checked. Review any warnings about checks deferred until the
target is prepared.

| Status | What to do |
|---|---|
| `passed` | Review the result before requesting a rollback. Conditions can still change. |
| `needs_acknowledgement` | Check that the target can run against the changed schema. Later checks are still pending. |
| `blocked` | Read the problem and its suggested action, then resolve the blocker. |
| `stale` | Refresh release history and check the new pair. Gregale discards results for the old pair. |
| `unavailable` | Check permissions, server support and connectivity, then retry. |

For a database restore, review `database.restore`, including the restore time
and the writes that will remain on the original database. A new copy needs
verified provider history covering that time and capacity for a permanent
copy. At the plan limit, `capacity_mode: replacement` means Gregale can
reserve one additional billable database when you approve the switch.
The CLI reports `unavailable` if either check lacks evidence, including on
older servers. If Gregale finds a compatible permanent copy instead, review
the `reused_database_id` and check for changes since it was restored.
The latest drill result is informational. Use a passing plan's
`restore_plan_hash` for [a separate, reviewed rollback](rollback-with-database.md#review-the-plan-before-approval).
The preview reserves nothing. Approval reserves the exact copy before
Gregale returns a switch ID. Gregale verifies credentials during the switch.

## Roll back to the previous release

```bash
gregale rollback my-api
```

```text
✓ Rolled back: 3add53b1-… serves again after 8.3 s
```

Without `--to`, the rollback returns to the deployment that most recently
stopped serving traffic, not the most recently created one. After an earlier
rollback or a completed canary, that is the release that was just replaced.

The command waits until the previous release actually serves again and
reports how long it took. If it cannot restore it, the command exits non-zero
with the reason, and the current release keeps serving.

## Roll back to a specific revision

Find the revision in the app's history, then name it:

```bash
gregale release list --app my-api
gregale rollback my-api --to v41
```

To pick from the history at a terminal instead, run
`gregale rollback my-api --interactive`; see
[guided rollback](cli-inspect.md#guided-rollback).

A rollback acts on production. An app that serves in only one other
environment rolls back that environment; a release of any other environment
needs `--to`.

## Follow a rollback later

`--no-wait` returns as soon as the rollback is requested and prints its id.
Every rollback, including an automatic one, keeps a receipt you can read
later:

```bash
gregale rollback my-api --no-wait
gregale rollback status my-api --operation <id> --wait
```

## When a rollback is not applied

- **The target fails its readiness or hosting check.** The current release
  keeps serving. The target returns to `superseded` with the error recorded,
  so you can try it again.
- **Another release goes live first.** If a release goes live in that
  environment while the target is getting ready, the rollback is not applied
  (`rollback_release_changed`). A rollback whose receipt already reported a
  failure such as `rollback_timeout` never cuts over later.
- **A canary is rolling out.** A plain rollback is refused because traffic is
  split. Stop the rollout and return its traffic to the release it replaced
  with `gregale release traffic rollback my-api`.
- **A release command ran since the target last served.** The rollback is
  refused with `rollback_crosses_release`, because the old code would run
  against the migrated schema. See
  [Undo a bad migration](rollback-with-database.md).

## Cancel a deploy that is not live yet

A deploy that is still pending, building or snapshotting can be cancelled
with `gregale release cancel <id>`. A live deployment cannot be cancelled
(`deployment_cancel_live_forbidden`): roll back instead.

## Related

- [Revisions](deploys.md#revisions)
- [How the default canary decides](rollouts-automatic-canary.md), including
  automatic rollbacks
- [Roll back a Compose project](compose-rollback.md)
- [Safe releases](releases.md)
