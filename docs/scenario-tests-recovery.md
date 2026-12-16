# Assert recovery during dependency faults

Decide what healthy means while a dependency is impaired and after it recovers:
budgets relative to normal, per-endpoint limits and recovery, stability after
recovery, pending requests, reusable profiles and complete-response deadlines.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Baseline-relative recovery budgets

Recovery assertions can derive their limits from the fault-free phase immediately
before the fault. For example, require p95 to return to within 20% of normal:

```yaml
- name: recovery
  duration: 15s
  recovery:
    within: 10s
    sustain: 5s
    window: 1s
    thresholds: {min_samples: 5, error_rate: 0.01}
    relative:
      baseline_min_samples: 20
      p95_increase_percent: 20
```

`relative` supports `p95_increase_percent`, `p99_increase_percent`,
`error_rate_increase`, and `success_rate_drop`. Percent limits are between 0
and 1000; rate changes are fractions between 0 and 1. Explicit zero requires
no degradation. `baseline_min_samples` must be between 1 and 100000 and at
least one relative metric must be set. `thresholds.min_samples` remains
required for every recovery window. Absolute latency and rate budgets are
optional when relative metrics are present; both sets must pass if configured.

Only requests started in the baseline phase and completed before the fault
begins contribute to its metrics. Requests overlapping the fault are excluded
so injected slowness cannot relax the recovery budget. Too few completed
baseline samples fail recovery. Relative latency budgets also require a
positive baseline percentile. Each repeated run and fault-matrix case measures
its own baseline; no baseline is shared across runs.

Latency limits are baseline percentile × (1 + allowed percent / 100). Error-rate
limits add the allowed fraction (capped at 1); success-rate limits subtract it
(floored at 0). The same rolling-window, recovery deadline, and sustain rules
apply. JSON retains the baseline phase and metrics plus the derived limits,
observed values, and results at the confirming window (or final checked window
on failure). Terminal and HTML reports show those comparisons. Scenario and
JUnit failures identify the recovery phase and failed relative metrics.

## Bulkhead isolation with per-endpoint phase budgets

Use `step_thresholds` in a timed chaos phase to keep unrelated endpoints healthy
while a dependency is impaired:

```yaml
- name: cache-slow
  duration: 20s
  rules:
    - from: app
      to: cache
      kind: tcp_latency
      port: 6379
      percent: 100
      latency: 500ms
      min_matches: 1
  step_thresholds:
    health:
      p95: 200ms
      error_rate: 0.01
      min_samples: 20
    unrelated-search:
      p95: 300ms
      p99: 500ms
      success_rate: 0.99
      min_samples: 20
```

The keys name native HTTP requests or checks in the same staged load journey.
Budgets support `p95`, `p99`, `error_rate`, `success_rate`, and `min_samples`.
Each endpoint budget requires a positive `min_samples` and at least one latency
or rate limit. Unknown names and invalid budgets are rejected before deployment.
Budgets can be attached independently to baseline, fault, and recovery phases.
Use the fault rule's `min_matches` to require evidence that the dependency was
actually exercised under the fault.

Metrics use only requests started in that phase for that named HTTP step, even
when a response completes after the phase boundary. Rates follow existing load
semantics: failed HTTP assertions contribute to `error_rate`, and passed
assertions contribute to `success_rate`. No overall or other-phase budget is
inherited. Aggregate phase, whole-load, whole-load endpoint, and per-phase
endpoint budgets must all pass when configured. Adjust aggregate budgets to allow
the intended degradation of the affected request without relaxing the protected
endpoint's budgets.

A healthy aggregate cannot hide a protected endpoint's latency or errors. Empty
or undersampled endpoints fail their sample floor instead of appearing healthy.
Requests within a journey execute sequentially and stop when a request fails.
Place protected probes before an expected failing request, or give that request
an appropriate response expectation, so probes can still run. Use enough VUs and
suitable sample floors to exercise overlapping traffic. These assertions check observed
endpoint isolation; they do not create independent per-endpoint traffic streams
or identify a particular pool or worker as the cause of a failure.

Terminal, JSON, HTML, and JUnit reports include endpoint samples, metrics, budgets,
and outcomes. Failures name both the chaos phase and HTTP step and fail the run
and CI. Resilience histories and fault-matrix cases retain independent results.
Recovery-baseline fingerprints include configured `step_thresholds`; adding or
changing the budgets requires recording a compatible baseline.

## Per-endpoint recovery assertions

Use `step_recovery` on a fault-free phase immediately after a fault to require each named request or check to recover independently. For example, in a 15-second recovery phase:

```yaml
- name: recovery
  duration: 15s
  step_recovery:
    checkout:
      within: 5s
      sustain: 10s
      window: 1s
      thresholds:
        p95: 200ms
        error_rate: 0.01
        min_samples: 10
    health:
      within: 2s
      sustain: 3s
      window: 1s
      thresholds:
        p95: 100ms
        success_rate: 0.99
        min_samples: 5
```

Every endpoint assertion must pass, along with any aggregate `recovery` assertion and other SLO budgets. Each has its own timing and thresholds; it does not inherit budgets from other endpoints or the aggregate. An endpoint needs a positive sample floor in **every rolling window**, plus a latency or rate budget. Healthy traffic from other streams cannot satisfy that floor or dilute endpoint errors. Use independent `load.streams` to keep protected probes running when another journey fails.

The rolling-window semantics match aggregate recovery: only requests started in this recovery phase are eligible, and they contribute upon completion with their full latency. Empty or undersampled windows, pending requests, late recovery, and failures during the sustain period cannot confirm recovery. Recovery time is the end of the first healthy window in the sustained sequence, measured from the actual fault-clear acknowledgement. `window` must fit `within`, and `within + sustain` must fit the phase duration. Timing values must be whole milliseconds between 100ms and 5m.

Each endpoint can also use the existing recovery `relative` budgets. Those compare only that endpoint's completed requests in the healthy phase immediately before the fault; overlapping requests and other endpoints cannot relax its baseline. Endpoint assertions alone qualify a scenario for repeated resilience runs and fault matrices. Existing matrix `recovery` overrides replace the aggregate assertion; endpoint assertions retain their declared budgets.

Terminal, HTML, JSON, and JUnit reports identify each endpoint's result and recovery time. Repeated-run summaries and recovery-regression baselines track each endpoint separately, with their own confirmed-sample requirements. Changing endpoint recovery budgets changes the recovery workload fingerprint, so record a matching baseline.

## Checking that recovery stays stable

Add optional `stability` to an aggregate `recovery` budget or a named
`step_recovery` budget to observe the application after its first sustained
recovery. For example, a clear phase immediately following a fault phase can use:

```yaml
- name: recovery
  duration: 25s
  recovery:
    within: 10s
    sustain: 2s
    stability: 10s
    window: 1s
    thresholds:
      p95: 200ms
      error_rate: 0.01
      min_samples: 10
```

Gregale first finds a healthy rolling window starting by `within` and confirms
that it stays healthy for `sustain`. It then checks the same absolute thresholds,
relative baseline limits, and minimum completed sample count for `stability`.
The first unhealthy window fails the assertion, even if traffic later becomes
healthy again. Named endpoint budgets observe only that endpoint's traffic;
healthy traffic to another endpoint cannot mask a relapse.

`stability` must be a whole-millisecond duration from 100ms to 5m.
`within + sustain + stability` must fit inside the phase duration. Deadline
minimization and replay overrides also enforce this bound. Omitting `stability`
preserves the previous behavior and replay fingerprint. Changing it changes the
configuration fingerprint and requires a matching manifest for replay.

JSON and JUnit evidence include `recovery.stability` (or the corresponding
endpoint recovery): requested `duration_ms`, observation `started_ms`,
`observed_ms`, `windows_checked`, `passed`, and optional `relapse_ms`.
Times are relative to the acknowledged start of the clear phase. Terminal and
HTML reports show the observation and relapse; failure diagnostics collect their
bounded log window around the detected relapse. An incomplete observation fails,
and initial recovery can remain recorded while the overall assertion fails.
A stability relapse is distinct from a missed recovery deadline and is not a
valid starting failure for deadline or fault minimization.

Checks use the existing rolling window cadence (window / 10, at least 100ms),
including the exact observation endpoint. This detects unhealthy sampled windows;
it does not guarantee that every brief event between checks will be observed.
Existing phase load and request budgets still apply; increase the clear phase
and overall load duration if the observation needs more time.

## Pending requests during recovery

Aggregate `recovery` and endpoint `step_recovery` assertions accept an optional
`max_pending_age`. For example:

```yaml
recovery:
  within: 5s
  sustain: 2s
  window: 1s
  max_pending_age: 500ms
  thresholds: {p95: 200ms, error_rate: 0.01, min_samples: 5}
```

A rolling window is unhealthy if any HTTP request started in this load
step is still pending longer than this budget, even when other completed
requests meet every latency and error-rate threshold. A completed request
ceases to count as pending; its full latency and result enter the usual
completion window. Endpoint assertions count only that endpoint's requests.
The age budget must be a whole number of milliseconds between 1ms and 5m.
Requests still in flight from earlier phases count against the pending age
budget; their completions do not enter recovery latency or error-rate windows.
This is an HTTP client observation, not a count of background jobs inside the app.

JSON receipts and JUnit system-out include `max_pending_age_ms`,
`overdue_requests`, and the evaluated window's `thresholds`. HTML displays
these measurements. These are the last evaluated window, rather than an
aggregate across the phase; sustained recovery and optional stability still
require every checked window in their intervals to be healthy. Omitting
`max_pending_age` preserves the existing completion-based behavior.


The HTTP write starter also provides `gregale-dependency-restart-test.yaml` and
its `http-dependency-restart` suite. It replaces the payment service with a
Postgres-backed pending or committed write while the primary caller stays alive.
An externally migrated, disposable Postgres runtime connection is required;
VM-local storage is not used for the durable ledger. Its cleanup removes only
the run namespace. See the starter README for role separation, reachability,
reconciliation assertions, and the real Postgres portable acceptance target.

Workload `secrets` may use `${env.NAME}` with an uppercase environment variable
name. `--validate` checks reference syntax without reading the value. Preflight
checks that each required environment reference exists and is nonempty; results
contain only workload/variable names. Execution resolves it from the runner's
environment and uses the existing sealed-secret API. A missing/empty reference
fails rather than falling back to a literal or another credential. Keep runtime
credentials separate from migration credentials and supply them securely.

## Reusable route assertion profiles

Declare `assertion_profiles` at the manifest root and reference their names with
`assertions` on a load chaos phase. Profiles can be reused across phases and
scenarios in the same manifest:

```yaml
version: 1
assertion_profiles:
  inventory-stays-healthy:
    healthy_routes:
      inventory-read: {p95: 750ms, error_rate: 0, min_samples: 3}
  payment-recovers:
    recovery_deadlines:
      payment-read:
        within: 4s
        sustain: 1s
        window: 1s
        thresholds: {p95: 750ms, error_rate: 0, min_samples: 1}
# Within a staged step's load:
# chaos_schedule:
#   - name: payment-outage
#     duration: 4s
#     assertions: [inventory-stays-healthy]
#     rules: [{to: payment, kind: http_status, status_code: 503, percent: 100}]
#   - name: recovery
#     duration: 6s
#     assertions: [inventory-stays-healthy, payment-recovers]
```

Route keys are the names of HTTP requests declared in that load step, rather
than URL paths. A healthy-route profile requires a latency limit (`p95` or
`p99`), an explicit success/error rate budget, and positive `min_samples`.
These budgets apply independently to each route in each referenced phase;
healthy traffic cannot hide behind aggregate measurements of other routes.

Recovery profiles use the existing endpoint recovery evaluator. They require a
fault-free phase immediately following a fault, and `within + sustain + stability`
(if supplied) must fit its duration. `min_samples` is evaluated per recovery
window. Recovery must meet the request expectations and configured window
budgets; an empty window cannot pass. Existing `relative`, `max_pending_age`,
and `stability` settings remain available in each recovery budget.

Unknown or repeated profile references, undeclared request names, and overlapping
budgets from inline `step_thresholds`/`step_recovery` or another profile fail
validation. Profiles do not silently override one another. Up to 100 profiles
may be declared, with up to 100 route budgets of each kind per profile.

JSON and JUnit's embedded receipt retain each phase's `assertions` names alongside
per-route measured samples, percentiles, threshold verdicts and recovery timing.
HTML and terminal reports show the profile names and existing measured results.
Replay fingerprints bind the expanded limits of profiles used by the scenario.
The [complete reference manifest](../examples/scenario-http-write/gregale-assertions-test.yaml)
uses the two-dependency fixture; the same profile syntax works with your own
application and HTTP request names.

## Bound the complete application response

Declare `request_deadlines` in a timed phase or reusable assertion profile:

```yaml
assertion_profiles:
  application-timeout:
    request_deadlines:
      dependency-probe:
        within: 750ms
        min_samples: 3
        expect:
          status: 504
          content_type: application/json
          json: {'/error': deadline_exceeded, '/retryable': true}
```

Each name must select exactly one HTTP request in that staged load. `within` is a
whole-millisecond duration from 1 ms to 30 seconds. It covers request preparation,
HTTP dispatch and complete response-body consumption, including network overhead.
Every selected response must meet the deadline and its response contract; a good
p95 cannot hide an outlier. Requests aborted by Gregale's client fail the contract,
even if they received the expected status before their body stalled.

An optional phase-local `expect` replaces that request's status/content-type/JSON
contract only in that phase. Omit it to retain the original success expectation.
JSON assertions can reference captures available before that request, including
captures from earlier stages or earlier requests in the same load stream.
Deadline profiles cannot overwrite another profile or inline budget for the same
route. Referenced profiles and effective budgets are retained in replay evidence.
Profile expansion preserves exact numeric values in JSON expectations, including
large integers and decimal or exponent literals.

With request-deadline assertions enabled, the runner drains admitted load HTTP
requests before transitioning phases. This prevents clearing a dependency fault
while its expected timeout response is still in flight. The bounded drain can
shorten the following scheduled recovery window; actual boundaries are reported.
Allow enough time for the deadline, recovery and sustained healthy observations.

The [application deadline example](../examples/scenario-checkout/gregale-request-deadlines-test.yaml)
uses a single 500 ms application timer across connection acquisition and dependency
I/O, with a 750 ms client-observed budget. It verifies a complete HTTP 504 timeout
response during a TCP stall, responsive health, successful responses after recovery,
and a return to the original socket baseline after workers finish. Client
cancellation closes that request's dependency socket and retires its timers.

Reports include the measured maximum, deadline, named request sample count,
response failures, expected status and verdict. Use the existing connection-leak
or pool-drain checks to independently observe downstream resources after load or
cancellation. These checks use application-reported counters and do not replace
native VM qualification or certify arbitrary multi-service workflow deadlines.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Limit retries and connection attempts](scenario-tests-retry-limits.md)
- [Stage faults and check recovery](scenario-tests-staged-faults.md)
- [Diagnose and minimize a recovery failure](scenario-tests-minimize.md)
- [Beta notes](scenario-tests.md#beta-notes)
