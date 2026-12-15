# Limit retries and connection attempts

Check that your app does not hammer a failing dependency: limit dependency
requests and TCP connection attempts per incoming request, assert
circuit-breaker behavior, catch retry outliers, and find leaked or exhausted
connections.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Retry amplification during HTTP faults

A timed HTTP fault phase can limit dependency traffic per named incoming load
request. Add this to the fault phase alongside its `name` and `duration`:

```yaml
rules:
  - from: app
    to: inventory
    kind: http_status
    percent: 100
    status_code: 503
retry_amplification:
  request: checkout
  max_attempts_per_request: 3
  min_requests: 20
```

`checkout` must name exactly one request or check in the load journey. Its request
count includes successful and failed requests started during that phase; other
journey steps do not contribute to the denominator. The numerator is the captured
HTTP fault match count for the selected caller and dependency. Exactly one rule,
100% coverage, and an explicit `from` workload are required. HTTP `latency` and
`http_status` rules are supported. TCP connections and DNS lookups cannot measure
HTTP request retries and are rejected for this assertion.

This is an aggregate traffic ratio, not trace-level attribution. Background calls
from the selected caller also contribute. Requests overlapping phase boundaries
can contribute to different windows at ingress and at the dependency. Use long
enough phases and sufficient samples for the workload. Gateway-internal retries
that bypass fault evaluation are not included. A zero dependency count is allowed;
use the rule's `min_matches` when the dependency must actually be exercised.

Missing fault evidence or too few incoming samples fails the assertion. A ratio
above the budget fails the run and CI. JSON, terminal, HTML, and JUnit reports
retain the counts, ratio, budget, and failure reason independently for every run
and matrix case.

## TCP connection-attempt budgets

A timed TCP fault phase can limit application connection attempts per named
incoming load request:

```yaml
rules:
  - from: app
    to: cache
    kind: tcp_connect_refused
    port: 6379
    percent: 100
connection_attempts:
  request: checkout
  max_attempts_per_request: 3
  min_requests: 20
```

Use exactly one TCP fault rule with an explicit caller, dependency, declared TCP
port, and 100% coverage. All TCP fault kinds support this budget. `request` must
name exactly one request or check in the phase's load journey. Its count includes
successful and failed requests started in that phase; other load steps are
excluded from the denominator.

The gateway counts each authorized application connection reaching the TCP chaos
path before forwarding. Injected connect refusals/timeouts, failed upstream dials,
and idle connections are included. Reads, writes, and policy refreshes on pooled
sockets do not increment this counter. Connections already open when the fault
begins are excluded. The proxy's own retries across backend replicas still belong
to one application connection attempt. Connections rejected before the chaos path
(for example, authorization or session limits) are excluded.

Counts are isolated by fault-plan generation, caller, dependency, and port. They
are separate from fault-match counts: a socket can attempt a connection without
exchanging any payload or experiencing a stream fault. Background connections
from the selected caller also contribute; this is a phase-wide ratio, not
trace-level attribution. Requests and connections overlapping phase boundaries
can land in different windows.

Too few incoming request samples, an exceeded budget, or incomplete attempt
evidence fails the run and CI. The gateway must support connection-attempt
recording. Missing counters, including a phase with no new connections, fail
closed instead of being interpreted as zero. This makes these budgets suitable
for exercises that create new connections; omit the budget when intentionally
reusing an existing pool without reconnecting. JSON, terminal, HTML, and JUnit
reports include the route, port, attempt/request counts, ratio, budget, and result
for every run and fault-matrix case. Recovery-baseline fingerprints include the
budget when configured.

## Circuit-breaker activity assertions

Add `circuit_breaker` to a timed fault phase to verify dependency traffic
suppression, probe limits, and sustained traffic after the fault clears:

```yaml
load:
  duration: 10s
  rate: 40
  vus: 2
  chaos_schedule:
    - name: baseline
      duration: 2s
    - name: dependency-outage
      duration: 4s
      rules:
        - from: app
          to: cache
          kind: tcp_connect_refused
          port: 6379
          percent: 100
      circuit_breaker:
        counter_path: /test/cache-attempts
        # as: tester  # optional declared consumer for the counter endpoint
        request: checkout
        min_requests: 5
        stop_within: 2s
        window: 1s
        max_probes: 1
        resume_within: 2s
        resume_min_attempts: 5
    - name: recovery
      duration: 4s
```

`checkout` must name exactly one incoming request or check in the load journey.
The fault phase requires one 100% rule with an explicit caller, between two
fault-free phases. HTTP, TCP, and DNS faults can use this assertion. Existing
staged-scenario baseline and subsequent recovery-step requirements still apply.

The application must expose a counter endpoint returning HTTP 200 with a single
JSON object, for example `{"attempts": 123}`. Count all application attempts to
the selected dependency, including failed attempts and background probes. The
counter must increase monotonically and cover the entire isolated run, across
all replicas. It must continue recording after the fault clears. Reading the
endpoint must not call the dependency or increment its counter. A run-scoped
shared counter is appropriate; a different replica's process-local counter can
reset or undercount and is unsuitable. Gregale does not derive this timeline
from aggregate gateway fault-match counts.

`counter_path` is a local absolute path on the application under test. Templates,
fragments, and external URLs are rejected. `as` optionally uses a declared
scenario consumer's credential. Redirects are refused. Responses are bounded to
4 KiB and must contain only a nonnegative int64 `attempts` value. Counter values
are held in memory; reports retain window deltas, not endpoint response bodies or
credentials. Reads run separately from the load journey and are excluded from
its request counts and latency measurements, though they add application traffic.

Gregale samples every one-tenth of `window`, bounded to 100–250 ms. It evaluates
rolling windows at each sample. Baseline windows must reach
`resume_min_attempts`; the first fault window at or below `max_probes` must finish
within `stop_within`. Every later fault window must remain within the probe
budget. After clearing the fault, a window reaching `resume_min_attempts` must
finish within `resume_within`, and every later complete recovery window must
maintain that activity. Both suppression and resumption need confirmation for at
least another complete window. `resume_min_attempts` must exceed `max_probes`.
Choose the recovery activity threshold to represent normal traffic for your
workload; Gregale does not infer it from the baseline.

Every evaluated window must contain at least `min_requests` starts of the named
incoming request, including failures. Paused load cannot appear to be a healthy
open breaker. Baseline must fit a window plus a polling interval; fault and
recovery phases must fit their deadline plus a sustained window. Durations are
whole milliseconds from 1s to 5m, within the existing schedule limits.

This checks observed traffic behavior, not the application's internal breaker
state. Confirmation times are measured at the end of a complete observation
window. Sampled windows can be slightly longer than `window`, and timestamps
reflect receipt of the counter response; use budgets with measurement headroom.
Background dependency attempts count toward probe limits. Request/counter windows
crossing phase boundaries are excluded. Counter errors, resets, excessive sampling
gaps, insufficient incoming traffic, incomplete phases, probe storms, and late or
unstable recovery fail the run and CI.

JSON, terminal, HTML, and JUnit reports show confirmation times, budgets, and
per-window dependency/incoming counts. Existing resilience histories and fault
matrices retain these results independently for each run. Combine these assertions
with existing recovery SLO assertions when using resilience runs or fault matrices;
recovery p95 regression comparisons still apply to the existing SLO recovery
measurements. Workload fingerprints include configured circuit-breaker budgets.

## Reusable dependency-attempt limits

An assertion profile can also limit the average number of dependency attempts
per named incoming request during one fault phase:

```yaml
assertion_profiles:
  payment-retry-limit:
    dependency_attempts:
      request: payment-read
      max_attempts_per_request: 2
      min_requests: 3
  connection-limit:
    connection_attempts:
      request: dependency-probe
      max_attempts_per_request: 2
      min_requests: 3
```

Reference `payment-retry-limit` in a phase's `assertions` alongside its healthy
route profile. HTTP `dependency_attempts` expands into `retry_amplification` and
requires exactly one 100% `latency` or `http_status` rule with an explicit `from`
workload. Its rule-match counter measures all HTTP calls from that workload to
the rule's dependency, including retries. Select a named incoming request that
accounts for that dependency traffic; other incoming routes do not increase its
denominator. Background calls or other routes using the same dependency still
contribute to the dependency counter.

TCP `connection_attempts` requires exactly one 100% TCP rule, an explicit `from`
and a valid declared port. It uses the dedicated connection-attempt counter,
including connections that fail before a data-plane fault matches. Ordinary TCP
fault-match counts cannot substitute for connection attempts. Gateways without
this counter fail the assertion with an evidence-unavailable error.

These are phase-wide ratios, not individually traced per-request retry limits.
`min_requests` must be positive, and `max_attempts_per_request` must be finite,
greater than zero and at most 1000. Empty incoming samples and missing or
incomplete captures fail rather than reporting zero amplification as a pass.
A profile cannot combine HTTP and TCP attempt limits, because they need different
rules. Profiles also cannot overwrite inline `retry_amplification` or
`connection_attempts`, or another profile's attempt budget.

Reports retain the profile name, named request, dependency source/target, TCP
port when applicable, incoming request count, observed attempts, ratio, limit,
and verdict. Replay fingerprints include the effective attempt budget. The
[HTTP reference](../examples/scenario-http-write/gregale-assertions-test.yaml)
combines retry limits with isolation and recovery checks; the
[TCP reference](../examples/scenario-checkout/gregale-connection-assertions-test.yaml)
uses the existing echo/probe fixture and also checks responsiveness and recovery.

## Per-request retry limits

Opt into strict HTTP attribution when an average can hide retry outliers:

```yaml
assertion_profiles:
  strict-retry-limit:
    dependency_attempts:
      request: dependency-read
      per_request: true
      max_attempts_per_request: 2
      min_requests: 3
```

Nine requests making one attempt and one making eleven have an average of two.
The average budget passes; this strict profile fails with one violating request.
Reports include the attempt distribution, maximum, correlated/request counts,
uncorrelated attempts, overflow and up to 100 violating request IDs.

Each selected request receives `X-Gregale-Test-Request-ID`. Your application must
forward that header on every selected dependency call, including retries, and
return `X-Gregale-Test-Dependency-Attempts` with its final attempt count. Count
attempted calls even if they fail, and settle all selected outgoing work before
sending the completion receipt. For example, in a Node HTTP handler:

```js
const id = request.headers["x-gregale-test-request-id"];
let attempts = 0;
const callDependency = async () => {
  attempts++;
  return fetch(dependencyURL, {
    headers: id ? { "x-gregale-test-request-id": id } : {},
  });
};
// Await calls and retries through callDependency, then finish the response:
if (id) response.setHeader("x-gregale-test-dependency-attempts", String(attempts));
```

The receipt alone cannot pass the assertion: Gregale verifies each count against
independent gateway records and verifies their total against the rule's HTTP
matches. Missing propagation, stale IDs, absent or invalid receipts, missing or
late counters and unexplained calls fail. Requests acknowledging zero attempts
are covered when the phase also has independent gateway correlation evidence;
a wholly inactive dependency phase cannot establish support.

Strict limits are positive integers and apply to one fully counted HTTP
latency/status rule with an explicit source. TCP `connection_attempts` remains
an average assertion. There is a fixed capacity of 1,024 selected incoming
requests per strict phase; overflow fails instead of silently sampling.
Fault-plan changes pause dispatch and drain in-flight requests to preserve
phase attribution. Actual phase timings remain recorded. IDs are run/phase
scoped; production tracing headers and Prometheus labels remain unchanged.

The [complete strict example](../examples/scenario-http-write/gregale-per-request-attempts-test.yaml)
uses the instrumented retry fixture. SDK chaos-rule models also expose the
optional `correlation_scope` wire field. Ordinary manifests do not enable it.
Native execution requires a gateway with correlation-counter support; portable
HTTP tests prove that outliers fail even while the average passes, and that
missing completion or propagation evidence cannot pass.

## Detect retained TCP connections

A staged TCP schedule can add `load.connection_leaks`:

```yaml
connection_leaks:
  path: /connections
  within: 1s
  sustain: 1s
  max_extra: 2
```

The side-effect-free application endpoint must return HTTP 200 and one JSON
object, for example:

```json
{"instance_id":"01234567-89ab-4cde-8fab-0123456789ab","active_connections":0}
```

Report an integer count of client connections in the tested dependency scope,
including retained idle sockets. The UUID identifies the observed application
instance and must change when it is replaced. You may specify `as` to use an
existing declared consumer credential. Gregale does not export credentials or
observation response bodies.

Warm legitimate connection pools before the load step. Gregale uses the minimum
observed count in the initial baseline, then compares every recovery with that
same value. `max_extra` allows expected in-flight connections during recovery;
for example, two dependency VUs can use an allowance of two. Every recovery must
return within budget by `within`, sustain that state for `sustain`, and remain
within budget through the end of the sampled window. A later cycle cannot replace
the original baseline with a higher count.

After load workers and fault-plan cleanup finish, a separate check requires the
original baseline with **no extra allowance**. It also runs after cancellation,
using an independent timeout bounded by `within + sustain + 500ms`. The interrupted
campaign remains failed; reports distinguish its post-drain cleanup result.
Retained sockets fail this check even when they fit the recovery allowance.
Post-drain timing uses completed HTTP observations: the first healthy response
must arrive within `within`, followed by a full `sustain` period of healthy observations.

The observation interval is 100 ms. Requests time out after 250 ms, responses are
limited to 4 KiB, and at most 4096 observations are retained. `within` and `sustain`
are whole-millisecond durations from 300 ms to five seconds. Baseline must last
at least 500 ms; every recovery must fit both budgets plus two polling intervals.
Live observations use response completion timestamps. Responses that span a
phase transition are discarded instead of being attributed to either phase.
Missing fields, negative/fractional counts, missing observations, sparse windows,
changed instance identities and renewed leaks fail the assertion.

Reports include the application source, stable identity, original baseline,
sampled peak, recovery limits and deadlines, remaining connections, first failed
resource cycle, and post-drain result. These are application-reported samples;
a peak between polls can be missed. Use one stable instance or an observation
endpoint that aggregates all relevant instances under an appropriate stable
identity. The [TCP campaign example](../examples/scenario-checkout/gregale-tcp-campaign-test.yaml)
tracks actual outgoing sockets until their close events and cancels probes when
incoming clients disconnect. Native VM qualification remains a separate gate.

## Exercise connection-pool exhaustion

Use `load.pool_exhaustion` alongside healthy-route and dependency recovery
assertions in a staged TCP fault/recovery schedule:

```yaml
pool_exhaustion:
  path: /pool-status
  capacity: 2
  max_queue: 2
  max_wait: 300ms
  min_queued_requests: 3
  within: 1s
  sustain: 1s
  window: 1s
  min_completions: 5
```

The [pool exhaustion example](../examples/scenario-checkout/gregale-pool-exhaustion-test.yaml)
stalls the dependency while eight caller VUs compete for two permits and two
queued slots. It checks responsive health, bounded connection attempts, socket
release, and successful throughput after recovery. The fixture uses real TCP
connections and returns each permit after an attempt; it does not model idle
connection reuse or a particular database driver.

The side-effect-free observation endpoint must return HTTP 200 and one JSON
object containing these fields:

```json
{
  "instance_id": "01234567-89ab-4cde-8fab-0123456789ab",
  "capacity": 2,
  "active": 0,
  "queued": 0,
  "peak_active": 2,
  "peak_queued": 2,
  "waiters_created": 20,
  "waiters_finished": 20,
  "waiters_cancelled": 2,
  "waiters_timed_out": 10,
  "max_wait_ms": 205,
  "completed": 100
}
```

`active` counts held pool permits; `queued` counts callers waiting for a permit.
All numeric fields are required nonnegative integers. `waiters_finished` includes
acquired, cancelled and timed-out waiters, so `waiters_created - waiters_finished`
must equal `queued`. Peaks, waiter counters, maximum wait and completion counts
are cumulative for the same pool instance and must not reset. `completed` counts
successful dependency operations only. The UUID must change when that observed
instance is replaced. You may specify `as` for a declared consumer credential.
Pool snapshots use response completion timestamps and discard responses spanning
phase transitions, following the connection-monitoring rules above.

Every fault must show at least `min_queued_requests` new waiters between its first
and last observations, and a full-capacity peak. A quiet pool cannot pass as an
exhausted pool. Queue depth and completed wait times must remain within budget;
cumulative high-water marks preserve violations that occur between polls.

Every recovery must restore `min_completions` successful operations per `window`
within the deadline and sustain that throughput, without a later failed window.
Windows slightly wider than requested require proportionally more completions.
Existing named-route recovery assertions independently check HTTP success and
latency. Missing fields, inconsistent accounting, sparse samples, identity changes,
and decreasing counters fail the test.

After load or cancellation, an independent bounded check requires all active
permits and queued waiters to drain. Optional `min_cancelled_waiters` requires
that many additional cancelled waiters compared with the initial baseline. This
is useful when a scenario deliberately cancels queued callers; omit it for runs
that do not arrange that cancellation. The interrupted campaign remains failed,
with its post-drain result reported separately.
The first fully drained response must arrive within `within`; healthy observations
must then span the full `sustain` period. Waiting for that first response does not
count toward the healthy period.

Reports retain the budget, baseline, peaks, maximum wait, actual completion
windows, first failed pool cycle and post-drain waiter accounting. These counts
are application-reported and must describe the same dependency scope. Local
fixture and real-stream tests do not qualify routing on the native VM platform.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Assert recovery during dependency faults](scenario-tests-recovery.md)
- [Inject dependency faults into a scenario](scenario-tests-dependency-faults.md)
- [Run seeded fault campaigns](scenario-tests-campaigns.md)
- [Beta notes](scenario-tests.md#beta-notes)
