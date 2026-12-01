# FaasRouteWorkers

Severity: warn. ADR-1198, ADR-498, ADR-449, ADR-20261024154324.

apid runs three background route workers. Every replica runs each of them;
they share the work through Postgres claims, so one healthy replica is enough.

| Worker | Cadence | What customers lose when it stops |
|---|---|---|
| Route insights evaluator (`routeinsights`) | every 6 h | new route insights, their webhooks and the "New route insights" alert |
| Production route monitor (`routejobs.MonitorDrain`) | every 30 s, each monitor due every minute | route budget incidents and opt-in automatic rollbacks |
| Automatic route checks | every 2 s | route requirement check results on new deployments |

## FaasRouteInsightsStalled

No replica has finished an insights run without error for 13 hours.

1. `apid_route_insights_runs_total` by `outcome`: runs failing, or no runs at
   all? No runs means the evaluator never started; check that apid uses the
   Postgres store.
2. `journalctl -u faas-apid | grep 'route insights'` for the failing query.
3. A run walks every app on a plan with request telemetry that ran in the last
   day. If runs succeed but take hours, `apid_route_insights_apps_total` grows
   slowly; check Postgres load from `usage_minutes` and `request_telemetry`
   reads.

## FaasRouteInsightsFailing

More than one run failed, or more than a quarter of evaluated apps failed, in
13 hours. A failed run is a failed candidate read, claim or stale resolve; a
failed app is a failed read of its telemetry or a failed insight write. The
warning names the app and the error. Insights of apps that are not evaluated
resolve after a day, so persistent failures also resolve customers' insights.

## FaasRouteMonitorLagging

`apid_route_monitor_lag_seconds` is how long the oldest due monitor had waited
when the latest drain started. A drain evaluates
`RouteMonitorWorkerConcurrency` monitors at a time until none is due or a
minute passes, so lag above five minutes means more monitors are due per
minute than the replicas evaluate.

1. `rate(apid_route_monitor_evaluations_total[5m])` by `outcome`: a high
   `skipped` rate means replicas contend for the same monitors; a high
   `failed` rate also raises `FaasRouteWorkersFailing`.
2. `count(route_monitors WHERE enabled)` in Postgres against the evaluation
   rate.
3. Add an apid replica, or raise `RouteMonitorWorkerConcurrency` in
   `pkg/api/limits.go` if Postgres has headroom.

## 15-minute regression pilot

Set `FAAS_ROUTE_MONITOR_REGRESSION_SHADOW=1` on apid after the regression
shadow migration is applied. Each enabled production monitor with a latency
budget compares settled 15-minute windows on the same serving deployment.
Both windows need at least 100 requests. An incident opens when the lower
bound is at least 10 excess breaches and at least 2 percentage points above
the baseline breach rate. An open incident retains its opening baseline.

The first full window after a new release takes all traffic can use the last
healthy window of the previously observed release. The reference must end
within one hour before the promotion, have complete telemetry, and use the
same saved route and budget. App Metrics links both release windows. When a
release comparison is missing, later windows can establish a same-release
baseline.

App Metrics shows the latest comparison and links to the affected request
timing. Workspace Analytics lists retained incidents, keeping open regressions,
pending rollback checks, and still-regressed routes at the top by estimated
excess requests. App, route, release, and outcome filters apply before
pagination. Recovered and inconclusive incidents link to their saved evidence. Check `route regression shadow transition` in apid logs for openings
and recoveries during the silent pilot. Incomplete coverage or a read limit
preserves prior evidence and prevents a new verdict.

A saved incident link opens the original available comparison from Workspace
Analytics, App Metrics, and Releases. The app keeps up to 50 incidents, prioritizing
pending rollback checks, open incidents, and routes still regressed after
rollback. Each incident keeps the first comparison and the 12 latest material
updates, including recovery when a settled window confirms it. After the monitor evaluates a new serving release or budget
revision, earlier open incidents are marked superseded. The saved comparisons
and any reconciled execution-path counts survive the expiration of individual
requests.

```sh
gregale routes monitor regression APP --incident UUID
```

A completed rollback can attach verification to the original saved
incident. The monitor begins with the first full settled production window
after traffic switches to the rollback target. It uses the original route,
method, budget, and breach thresholds. If the route or a retained customer
needs more evidence, it extends the comparison from the same start through
up to four contiguous settled windows, with an hour of measured traffic.
Telemetry gaps stop the follow-up. Confirmed route and customer verdicts
keep the comparison that proved them. Each attempt is saved on the incident. A recovered verdict means the
measured change falls below the regression threshold. Coverage gaps,
insufficient requests, or uncertainty produce an inconclusive verdict.
The measurements stay on the saved link after raw requests expire.

To run a staging drill, establish a healthy reference, slow one route,
keep a control route healthy, then roll back through the normal release
path. Measure detection time from the affected window's end and recovery
verification time from the cutover. Confirm that the control stayed quiet
and that the same incident is discoverable from Workspace Analytics before
cutover, while verification is pending, and after the verdict is saved.

When a monitor has tenant or consumer grouping enabled, new saved
investigations compare the original baseline and affected windows for
each recorded customer using the same minimum requests and breach
thresholds as the route comparison. Coverage uses eligible observed
requests with a valid recorded identity. Workspace history and default
incident reads return counts only. Use the incident's customer breakdown
or the app-scoped `customer_details=true` option to read saved IDs.
Details retain up to 25 affected customers ordered by estimated impact.
Rollback compares that same cohort against the original baseline.
Missing, uncertain, and unretained customers remain unverified at the end
of the observation period. Replay a quiet tenant with 42 requests in the
first window and 118 across two windows, and verify that the route
comparison remains fixed. In a separate drill, add a coverage gap and
confirm that the unresolved outcome ends inconclusive.

A saved rollout decision can include an advisory comparison for its
configured latency budgets. It retains the canary and stable releases,
the settled window and matched minute offsets, comparable request counts,
and estimated excess breaches. A bounded read records an explicit
unavailable outcome when coverage or sampling is insufficient. Retries
reuse the original decision and its comparison. In Saved release evidence,
later regressions link to their own incidents and rollback verdicts.

To validate this on staging, hold a slow canary and pass a healthy check.
Reopen both saved decisions after the stage changes and verify the
comparison windows, request counts, and release links.

### Release efficiency replay

After the slow-canary hold, promote a healthy release that uses more compute
under the same request load. Keep background invocations idle and send the
same mix of routes for 15 minutes before rollout and through the 15-minute
window after promotion. The post-promotion window starts after the cutover
minute and one full minute of propagation time.

Open **Compare with previous release** on the currently serving release.
Verify the window boundaries, the 2xx counts, metered compute per 1,000
successes, wake rate, p95, and 5xx rate. Compute is attributed to the
deployment's instances. The comparison requires 100 successes in both windows
and complete metering and request coverage. A materially different request
rate or route mix, another serving deployment, or background invocations
makes the windows incomparable. Missing execution labels suppress the wake
rate without suppressing validated compute and latency measurements.

### Replay and scorecard

Run the release replay against an isolated migrated test database.

```sh
FAAS_PGTEST_TEMPLATE_DATABASE=1 go test ./pkg/state -run '^TestRouteMonitorRegressionReplayPostgres$' -count=1 -v
```

Once the pilot is running, collect apid logs from all replicas and pipe them
to the scorecard. The script accepts JSON or text logs, including journal JSON.
It deduplicates repeated log delivery and reports distinct openings for the
same route and window. Detection time is measured from the settled window's
end. Add a review CSV after inspecting findings, with columns `incident_id`
and `outcome` (`confirmed` or `false_positive`).

```sh
python3 scripts/ops/route_regression_scorecard.py --reviews reviews.csv < pilot.log
```

## FaasRouteWorkersFailing

A worker could not read its queue more than twice in 15 minutes
(`apid_route_worker_queue_unavailable_total` by `worker`), more than 10% of
monitor evaluations failed, or more than half of route checks were retried.
Queue reads fail when Postgres is unreachable or the pool is starved; check
`FaasDBPoolStarved` for apid. Failed monitor evaluations are deferred and
retried; retried route checks back off up to `RouteCheckRetryMax` and give up
after `RouteCheckMaxAttempts`. The apid warnings name the app but never the
error detail, which can contain private intent.

## Recover

The workers need no manual reset. Once Postgres is healthy, the next drain or
run catches up: overdue monitors are evaluated oldest first, and the insights
evaluator takes the least recently evaluated apps first.
