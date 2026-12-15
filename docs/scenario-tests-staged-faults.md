# Stage faults and check recovery

Run a scenario in steps that arm and clear faults, restart a workload between
steps, and change faults in timed phases while load keeps running.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Staged fault and recovery checks

For a complete business-level example, use the
[checkout resilience starter](../examples/scenario-checkout/README.md). It
verifies a controlled checkout error within two seconds during a payment
dependency timeout, bounded retries, catalog availability, recovery within ten
seconds, and duplicate-order prevention. It combines existing staged faults,
native JSON assertions, load budgets, and repository-owned assertion commands.
The sample uses a stateful simulated payment fixture and persistent single-writer
ledgers. Portable tests exercise lost acknowledgements and SIGKILL/restart
recovery without duplicate charges or orders. Its README distinguishes process
crash evidence from VM replacement and production payment guarantees.

Its [concurrent customer batch](../examples/scenario-checkout/README.md#concurrent-customer-batch)
adds six distinct payloads, simultaneous retries, per-key order/charge evidence,
and conflict checks for idempotency-key reuse with a different payload. Portable
tests cover an in-flight crash; the batch manifest covers managed native replacement.

Use `steps` when one scenario needs to compare baseline behavior, behavior under
a fault, and recovery in one isolated run. Workloads retain their processes
unless a restart step is declared. The first step establishes
the baseline. A later step can install a chaos plan, and a subsequent step uses
`clear_chaos: true` to remove it before asserting recovery:

```yaml
steps:
  - name: baseline
    requests:
      - {name: baseline-probe, method: GET, path: /dependency-probe, expect: {status: 200}}
    load:
      vus: 5
      iterations: 100
      thresholds:
        p95: 250ms
        p99: 500ms
        error_rate: 0.01
        success_rate: 0.99
        min_samples: 100
  - name: slow-dependency
    chaos:
      duration: 1m
      rules:
        - to: cache
          kind: tcp_latency
          port: 6379
          direction: downstream
          latency: 250ms
          percent: 100
    requests:
      - {name: fault-probe, method: GET, path: /dependency-probe, expect: {status: 200}}
    load:
      vus: 5
      iterations: 100
      thresholds:
        p95: 1s
        p99: 2s
        error_rate: 0.05
        success_rate: 0.95
        min_samples: 100
  - name: clear-fault
    clear_chaos: true
  - name: recovery
    requests:
      - {name: recovery-probe, method: GET, path: /dependency-probe, expect: {status: 200}}
    load:
      vus: 5
      iterations: 100
      thresholds:
        p95: 250ms
        p99: 500ms
        error_rate: 0.01
        success_rate: 0.99
        min_samples: 100
      relative:
        compare_to: baseline
        p95_increase_percent: 20
        success_rate_drop: 0.01
        min_samples: 100
        steps:
          dependency:
            baseline_step: baseline-probe
            current_step: recovery-probe
            p95_increase_percent: 20
            success_rate_drop: 0.01
            min_samples: 100
        retry_until_passes:
          timeout: 30s
          interval: 500ms
          consecutive_passes: 3
```

Each step can run a command and one-time `requests` or `checks`. Adding `load`
repeats that step's HTTP journey instead of issuing it once, then measures
success rate, error rate, p95 and p99 latency. Its thresholds fail the step and
appear beside the measurements in JSON, HTML, and terminal output. `min_samples`
requires enough HTTP samples before the SLO can pass; thresholds use inclusive
limits. Captures from earlier steps are available to every repeated journey.
A step's load settings are independent, so baseline, fault, and recovery can
have different budgets. Staged scenarios require the `real-vm` engine, at
least three steps, and an explicit clear followed by a recovery step. They
cannot combine with top-level `chaos`, `trigger`, `command`, `requests`,
`checks`, `wait_for`, `load`, `local`, or `simulation` fields. Fault leases
still expire on their own as a safety bound if the run stops before the clear
step.

### Restart a staged workload

A standalone `restart` step can cold-replace the primary workload (`app`) or a
declared service after baseline. It uses the existing authenticated fresh app
restart API, submits once, waits for a valid durable completion receipt, then
polls readiness. It never restarts undeclared apps. A processing receipt alone
does not prove application health or persistence.

Declare read-only `GET` probes with successful 2xx expectations. At least one
`storage_checks` probe must assert persisted JSON values; checks run both before
submission and after readiness. Capture a meaningful storage identity and record
from an earlier request rather than relying only on an unchanged zero count:

```yaml
- name: restart-checkout
  restart:
    workload: app
    timeout: 1m
    readiness:
      name: checkout-ready
      method: GET
      path: /catalog
      expect: {status: 200, json: {'/available': true}}
    storage_checks:
      - name: preserved-order-intent
        method: GET
        path: /durability
        expect:
          status: 200
          json:
            '/ledger_id': '${steps.ledger-before-restart.ledger_id}'
            '/orders': 1
            '/outage_state': pending
```

The checkout starter includes the preceding capture and the complete sequence.
Fresh restart destroys live VM state and invalidates snapshots. `/tmp`, the
writable layer, and process memory are not preserved. Use surviving external
storage such as a database; the runner verifies the declared storage contract,
not filesystem durability. The sample keeps its order ledger in the surviving
payment fixture and restarts checkout only.

`timeout` is required, between 1s and 5m, and covers preconditions, submission,
processing, readiness, and storage verification together. Restart budgets and
load scheduling windows must fit the scenario timeout. A restart cannot share a
step with commands, HTTP journeys, load, fault installation, or fault clear.
Restart probes cannot capture new values or mutate application state. Consumer
`as` credentials are supported for primary-app probes; service probes cannot
reuse that app's credentials. Active faults remain until explicit clear or
expiry, including during restart. Failure or cancellation still runs fault and
workload cleanup. Restart may finish after cancellation; an uncertain receipt
never causes automatic resubmission.

JSON, HTML, terminal, and JUnit output include target, wake ID, processing
status, verified cold-boot method, readiness attempt count, duration, and before/after storage results.
Persisted response values are omitted. This is a managed fresh replacement,
not a timed SIGKILL primitive; portable starter tests separately cover SIGKILL
at the ambiguous-charge boundary.

An optional `restart.in_flight` starts one primary-app JSON write (POST, PUT,
or PATCH) before replacement. Declare one to five read-only checkpoints on
`app` or a declared service; each must be a successful GET with JSON assertions
and no captures. Gregale polls until all checkpoints pass and the write remains
pending, runs pre-restart storage checks, and checks again immediately before
submitting the restart. A write that ends before submission fails the step.
Receiving response headers alone does not end the write. Status-only expectations
also wait for the response body, subject to the native HTTP response size limit.
The background write always targets the primary app, including when replacing
a service. Service checkpoints use the service URL without primary consumer
credentials. References can use captures from preceding steps only.

```yaml
    in_flight:
      request:
        name: interrupted-write
        method: POST
        path: /checkout
        headers: {idempotency-key: in-flight}
        json: {customer: customer-one, sku: item-one, quantity: 1}
        expect: {status: 200}
      checkpoints:
        - workload: payment
          request:
            name: provider-pending
            method: GET
            path: /checkpoints/in-flight
            expect: {status: 200, json: {'/pending': true, '/committed': false}}
```

The restart timeout bounds the write, checkpoints, and all replacement probes.
The original write's final response is diagnostic; it is expected to be
interrupted and its declared expectation does not determine step success.
Recovery assertions must replay and reconcile the business result. Gregale
cancels and joins the background request on every return path. Reports record
checkpoint attempts/results, pending-at-submission, verified replacement,
joined cleanup, response status, and `request_ended`, `canceled_after_restart`,
or `canceled_on_failure`. The last two mean Gregale canceled the request; they
do not prove the replacement closed its socket. Raw bodies and payloads are
omitted. Deterministic fixtures must hold the checkpoint until recovery;
independent GET probes alone cannot atomically freeze an application.

A restart-only scenario may use baseline, restart, and recovery without network
chaos. It remains real-VM only. Every installed fault still needs explicit clear,
and recovery must follow the last restart and fault clear. The HTTP write
starter's `gregale-in-flight-test.yaml` provides a complete held-write example.
The same starter's `gregale-restart-matrix-test.yaml` declares the
`http-restart-matrix` suite: before durable acceptance, persisted pending intent,
and committed charge before acknowledgement. Each scenario starts in an isolated
workspace and uses the existing restart, suite, resource guard, and report
contracts. The provider holds the selected checkpoint until matching business
replay; conflicts cannot release it. Reports label the interruption point by
scenario name. Run the complete suite without `--fail-fast` to collect every
case; any failed or skipped case fails the suite. See the starter README for
expected ledger counts, bounds, and portable/native evidence limits.



The lifecycle profile describes the run's initial state. For a restarted service,
only its verified planned restart wake IDs are exempted from the original-profile
wake check. Other wakes still fail. Reports list planned restarts separately and
do not claim `no_new_wake` for a service that was deliberately replaced.

Use the [native checkout restart acceptance gate](scenario-restart-native-acceptance.md)
to qualify this workflow on an actual fleet, including intentional failure,
cancellation, and independent API cleanup verification. Portable harness checks
do not replace that native execution.

Use `load.relative` to compare a step's aggregate measurements with an earlier
staged step that also has `load` configured. The optional `steps` map adds
per-request comparisons: each entry maps a `baseline_step` HTTP name from the
`compare_to` stage to a `current_step` HTTP name in the current stage. In the
example, both the aggregate journey and the named `dependency` request may have
p95 at most 20% above baseline and success rate may drop by at most 1 percentage
point. Per-request `min_samples` overrides the aggregate value; if omitted, it
inherits `load.relative.min_samples`. `p95_increase_percent` and
`p99_increase_percent` are percentages; `error_rate_increase` and
`success_rate_drop` are fractions from 0 to 1. `min_samples` requires both
measurements in each comparison to meet the sample count. Comparison names,
HTTP-step mappings, checks, and measured deltas appear in JSON, HTML, and
terminal reports, and a failed comparison fails the staged step.
`retry_until_passes`
repeats the recovery load and comparison until both the regular load thresholds
and relative budgets pass, or the timeout expires. Set
`consecutive_passes` to require a sustained recovery; it defaults to 1 and must
be between 1 and 100. A failed load or relative comparison resets the streak.
Reports show the current and required streak alongside each attempt. The default
retry interval is 1s; an explicit interval must be between 100ms and 30s. Reports
include the attempt count, elapsed time, and each attempt's measured comparisons.
A retry window must exceed the load scheduling duration and fit within the
scenario timeout; retrying is capped at 100 attempts and 100,000 HTTP steps. A
`clear_chaos` step can stand on its own without a command or probe.

## Timed fault phases during one load run

Use `load.chaos_schedule` inside a staged step's `load` when traffic should
continue while faults change. The phase durations must add up to the load
duration (or the combined duration of its load stages). Start with a no-fault
phase, end with a no-fault recovery phase, and separate fault phases with a
no-fault phase. Each phase lasts at least one second; a schedule can contain at
most 20 phases and run for at most 5 minutes. A later staged step can assert
application recovery after the scheduled load:

```yaml
steps:
  - name: baseline
    requests:
      - {name: baseline-probe, method: GET, path: /dependency-probe, expect: {status: 200}}
  - name: continuous-resilience-load
    requests:
      - {name: dependency-probe, method: GET, path: /dependency-probe, expect: {status: 200}}
    load:
      vus: 5
      duration: 60s
      thresholds: {error_rate: 0.3}
      chaos_schedule:
        - name: baseline
          duration: 10s
          thresholds: {p95: 200ms, error_rate: 0.01, min_samples: 20}
        - name: slow-cache
          duration: 15s
          thresholds: {p95: 1s, success_rate: 0.95, min_samples: 20}
          rules:
            - to: cache
              kind: tcp_latency
              port: 6379
              direction: downstream
              latency: 250ms
              percent: 100
              min_matches: 1
        - name: clear-slow-cache
          duration: 5s
        - name: cache-unavailable
          duration: 15s
          rules:
            - to: cache
              kind: tcp_connect_refused
              port: 6379
              percent: 100
              min_matches: 1
        - name: recovery
          duration: 15s
          thresholds: {p95: 200ms, p99: 400ms, error_rate: 0.01, min_samples: 20}
          recovery:
            within: 10s
            sustain: 5s
            window: 1s
            thresholds: {p95: 200ms, error_rate: 0.01, min_samples: 5}
  - name: recovery-check
    requests:
      - {name: recovery-probe, method: GET, path: /dependency-probe, expect: {status: 200}}
```

Each phase replaces or clears the run-scoped plan while the load journeys keep
running. Gregale clears faults before collecting each phase's match evidence;
`min_matches` is checked independently for that phase. JSON and HTML reports
include phase start and finish times, request counts, success and error rates,
latency percentiles, and the phase's fault matches. Request metrics are assigned
to the phase in which each request started. Control-plane changes and the
gateway's policy refresh can add a small difference between planned and actual
phase boundaries; reports include the actual timestamps. Timed chaos schedules
require staged `real-vm` scenarios and cannot use `retry_until_passes`.

Each phase can declare `thresholds` with `p95`, `p99`, `error_rate`,
`success_rate`, and `min_samples`. These optional budgets apply to all HTTP
requests started in that phase and are evaluated after the load finishes.
Phase thresholds do not inherit the overall load thresholds; both sets must
pass when configured. A phase with no samples fails any configured latency
or rate budget, and `min_samples` can require enough evidence before accepting
recovery. Any phase breach fails the scenario even if the overall load meets
its budgets. JSON, HTML, and terminal output include each threshold's limit,
observed value, and result; JUnit failures identify the phase and metric.

A phase without rules immediately after a fault phase can add `recovery`.
The recovery clock starts when the control API confirms the fault was cleared.
`within` limits the time to the first healthy rolling window; `sustain` requires
all subsequent checked windows to stay healthy for that duration. `window`
defines the trailing request window. Checks run every window/10 (at least
100ms), including the deadline and the end of the sustain interval. Recovery
is measured at this check resolution, and cannot be observed before one full
window has elapsed. Recovery windows count completed requests that started in the recovery phase,
using their completion times and full latency. Pending requests contribute no
healthy samples; their results enter later windows when they complete. Empty
windows fail. Whole-phase budgets continue to group requests by start time.
These recovery budgets are separate from whole-phase thresholds, so an initial
period of slow recovery can be allowed without relaxing the final health budget.

All three durations must be whole milliseconds from 100ms to 5m. `window`
must not exceed `within`, and `within + sustain` must fit the phase duration.
Recovery thresholds require a latency or rate budget and `min_samples >= 1`
for every window. Recovery failures fail the scenario and appear in terminal,
JSON, HTML, and JUnit output; JSON also records window size, check interval,
number of windows checked, and the confirmed recovery time when successful.


The runner clears faults on assertion or transport errors as part of cleanup.
API clients can also clear an active run plan directly with
`DELETE /v1/dev/test-runs/{run_id}/chaos`; the run must still have a live member.
The [TCP example suite](../examples/scenario-tcp/README.md) exercises latency,
bandwidth, application timeout, connection reset, and staged SLO checks through
`gregale test`.

Create `gregale-test.yaml` at the repository root:

```yaml
version: 1
scenarios:
  customer-export:
    project: export-api
    source: ./gateway
    secrets:
      WORKER_URL: ${service.worker.url}
      WORKER_TEST_TOKEN: ${run.secret}
    consumer_auth_mode: required
    consumers:
      - name: customer-a
      - name: customer-b
        scopes: [read]
    services:
      worker:
        source: ./worker
        async_routes:
          - path: /process
            methods: [POST]
        secrets:
          NOTIFICATION_URL: ${service.notifications.url}/deliver
          WORKER_TEST_TOKEN: ${run.secret}
      notifications:
        fixture: delivery-sink
        fail_first: 1
    postgres: true
    buckets:
      - name: exports
        service: worker
        prefix: EXPORT_STORAGE
        permission: read_write
    timeout: 15m
    setup:
      - [node, test/fixtures/seed.mjs]
    trigger: [node, test/submit-export.mjs]
    wait_for:
      invocations:
        - service: worker
          trigger_key: worker_invocation_id
      deliveries:
        - service: notifications
          min_attempts: 2
          last_status: 200
      objects:
        - bucket: exports
          prefix: reports/${GREGALE_TEST_RUN_ID}/
          min_count: 1
          min_total_bytes: 1
    command: [node, --test, test/customer-export.test.mjs]
    simulation: [node, --test, test/customer-export.simulated.test.mjs]
    cleanup:
      - [node, test/fixtures/cleanup.mjs]
```

`postgres: true` gives the workload a fresh development PostgreSQL database
for the run, bound like `gregale dev --postgres`: the serving app gets a
`read_write` login as `DATABASE_URL`, which cannot create tables, and only the
app's release command gets `MIGRATION_DATABASE_URL`. Create the schema in a
release command, for example `release: node migrate.js` in a Procfile. The
runner deploys after both bindings are ready and fails the run if they are
still provisioning after five minutes. If a release command fails, the run's error
includes its last 15 output lines, redacted like other diagnostics, because
the task receipt goes away with the test environment. Local `setup`, `command` and `cleanup`
steps run on your machine and do not receive the database URL; reach the data
through the app.

Private services answer on port 10081 (`http://worker.svc.gregale:10081`).
Do not use the legacy port 10080 with `fetch()`: Node, Deno, Bun and browsers
refuse it as a Fetch "bad port" before connecting.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Inject dependency faults into a scenario](scenario-tests-dependency-faults.md)
- [Assert recovery during dependency faults](scenario-tests-recovery.md)
- [Run real-VM lifecycle tests](scenario-tests-lifecycle.md)
- [Beta notes](scenario-tests.md#beta-notes)
