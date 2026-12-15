# Run real-VM lifecycle tests

Run a scenario against fresh microVMs in the warm, cold and restored lifecycle
profiles, repeat resilience runs, try several fault sets in one run, and keep
independent load streams going at once.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Run the lifecycle profiles

Run all three profiles, or select one:

```sh
gregale test --validate
gregale test --scenario customer-export --preflight
gregale test --scenario customer-export --report test-results.json
gregale test --scenario customer-export --profile restored --junit test-results.xml
gregale test --scenario customer-export --profile restored --repeat 3 --report repeated.json
gregale test --scenario customer-export --profile restored --repeat 3 --max-workload-minutes 135
gregale test --scenario customer-export --engine simulated
```

`--validate` checks every declared scenario and source directory without a
platform login or resource provisioning. Add `--scenario NAME` to validate one
scenario. `--preflight` also reads the current account plan, free developer app
slots, consumer-key allowance, async-invocation entitlement, and any required
managed PostgreSQL or object-storage entitlement. It shows how many workloads
must coexist and how many deployments the selected profiles will attempt;
the platform remains authoritative when provisioning begins. `--repeat N` runs
each selected profile in a fresh environment N times (1–20); preflight includes
these runs in its deployment estimate. Use it to reproduce intermittent
lifecycle failures. Preflight also shows the ceiling in workload-minutes:
workload count times per-run timeout times run count, assuming every VM runs
for the entire timeout. `--max-workload-minutes N` stops a real-VM run before
provisioning when that ceiling exceeds N. Actual compute billing follows VM
running time and plan allowances. This is a planning guard, not a billing cap:
cleanup time, lease expiry after an interrupted CLI, storage, and network usage
are outside this estimate.
`--junit PATH` writes one test case per profile and attempt alongside the JSON
report; both formats identify the execution engine and include cleanup failures.
The JSON report also records each run's start, finish, and elapsed time.
When a real-VM run fails, its report also includes up to 20 recent wake rows
and 30 request-telemetry rows per isolated workload. These diagnostics carry
request, trace, wake, and instance IDs, status, route, and timing metadata;
they exclude request bodies, headers, credentials, and app secrets. The real-VM
acceptance workflow uploads both the JSON and JUnit reports even on failure.

`real-vm` is the default engine. `--engine simulated` runs the separate
`simulation` command locally, once per requested attempt, without platform provisioning or login.
It receives `GREGALE_TEST_ENGINE=simulated`,
`GREGALE_TEST_PROFILE=simulated`, and `GREGALE_TEST_SCENARIO`. The report omits
VM wake evidence and labels its engine `simulated`. VM lifecycle profiles only
apply to `real-vm`, and passing `--profile` with `--engine local` or `simulated` is an
error. A simulation can test application logic quickly, while the real-VM runs
prove the platform lifecycle path.
Keep application behavior assertions in a shared module when both engines can
exercise them. The checked-in customer-export fixture uses one contract for
duplicate submission, ownership, unauthorized reads, direct worker access,
and notification delivery in both engines. Its simulation separately checks
the local queue model; the real-VM runner separately checks platform invocation
and wake evidence.

The assertion command receives `GREGALE_TEST_URL`,
`GREGALE_TEST_APP_SLUG`, `GREGALE_TEST_RUN_ID`, `GREGALE_TEST_PROFILE`, and
`GREGALE_TEST_ENGINE=real-vm`. Send application requests to
`GREGALE_TEST_URL`; it is a local pass-through proxy for the isolated app.
This lets the CLI record the first request's `X-Faas-Wake` and
`X-Faas-Wake-ID` without changing the application's request or response.
The setup and cleanup commands receive the same variables. Commands are
argument arrays, not shell strings. Additional services receive logical names
such as `http://worker.svc.gregale:10081` inside the platform. Local commands receive
`GREGALE_TEST_SERVICE_WORKER_URL` and
`GREGALE_TEST_SERVICE_WORKER_APP_SLUG`. Each service has its own source directory
and developer session. The base project plus service name must fit in 40
characters; plan developer-session quotas apply to every workload.
The CLI does not pass its `GREGALE_TOKEN` or `FAAS_TOKEN` account credential to scenario commands;
use the run-scoped credentials below for customer requests.
Declared `consumers` are created for the primary app before deployment. Local
commands receive each consumer's ID and key as
`GREGALE_TEST_CONSUMER_CUSTOMER_A_ID` and
`GREGALE_TEST_CONSUMER_CUSTOMER_A_KEY` (using the consumer name in uppercase,
with hyphens changed to underscores). A key has `read` and `write` scopes by
default; `scopes` can narrow or expand them. Send a key as an
`Authorization: Bearer` token. Set `consumer_auth_mode: required` to have
Gregale reject requests without a valid consumer key. Application assertions
can use both credentials to exercise the gateway's authentication and scope
rules. Ownership checks still depend on the application's own identity model.
The keys are never written
to the report. The runner revokes the consumers during cleanup, and their keys
expire one hour after the scenario timeout as a backstop. Consumer key plan
limits apply. Applications with their own authentication scheme can create
test identities in `setup` instead.
Each workload's normal `gregale.yaml` is applied during deployment. A worker
can declare `queue_bindings` and retry policy there; the runner waits for
queues on all test workloads when `wait_for.queue_idle` is enabled. Queue
binding plan gates still apply.
For a worker reached through a public async edge route, declare
`services.NAME.async_routes`. Gregale creates each route on the isolated
workload's actual hostname after deployment and waits for the fleet to apply
it. The worker URL in a sibling secret then reaches a durable HTTP 202 queue
entry before the worker processes the request. Async routes act at the edge,
so `${service.NAME.url}` for a service with `async_routes` is its public
URL; other services get the in-platform `http://NAME.svc.gregale:10081` URL,
where HTTP chaos rules act.
The runner sets per-workload `secrets` on these expiring apps before deploying.
Values can reference `${service.NAME.url}`, `${service.NAME.slug}`,
`${bucket.NAME.name}`, `${run.id}`, or `${run.secret}`. The latter is a fresh
256-bit secret shared only with workloads that declare it, omitted from reports
and local command environments. The example gives the worker a test
notification endpoint. The built-in `delivery-sink` is deployed as another
real workload. `fail_first: 1` makes its first `POST /deliver` return 503 and
later deliveries return 200. The assertion command can inspect the sink's
recorded attempts with `GET /__gregale_test__/attempts` at
`GREGALE_TEST_SERVICE_NOTIFICATIONS_URL`, using
`Authorization: Bearer $GREGALE_TEST_SINK_NOTIFICATIONS_TOKEN`. The token is
only supplied to local commands and the sink. Custom notification services can
still use `source` instead of `fixture`. Secret values are sent to Gregale's
sealed secret API and are not included in the test report.
`wait_for.deliveries` waits for the configured number of attempts and final
status, then records their status sequence in the report. In cold and restored
runs it waits for the sink to wake after the trigger before reading attempts,
so the inspection request cannot create the lifecycle evidence itself.

For example, a Node assertion can check the failed delivery and successful
retry:

```js
import assert from "node:assert/strict";

const response = await fetch(
  `${process.env.GREGALE_TEST_SERVICE_NOTIFICATIONS_URL}/__gregale_test__/attempts`,
  { headers: { Authorization: `Bearer ${process.env.GREGALE_TEST_SINK_NOTIFICATIONS_TOKEN}` } },
);
if (!response.ok) throw new Error(`notification evidence: ${response.status}`);
const { attempts } = await response.json();
assert.deepEqual(attempts.map(({ status }) => status), [503, 200]);
```

`trigger` runs immediately after Gregale prepares the selected lifecycle
profile. It can submit the authenticated export request through
`GREGALE_TEST_URL`. If `wait_for.invocations` is declared, the trigger writes
a JSON object to the path in `GREGALE_TEST_TRIGGER_OUTPUT`, for example
`{"worker_invocation_id":"<id from the async 202 response>"}`. Gregale polls
that invocation by ID, checks that it belongs to the named isolated workload,
and requires its terminal state to be `completed`. Failed, cancelled, and
dead-letter invocations fail the scenario immediately. This ties completion
to the submitted export rather than an unrelated empty queue.
When `wait_for.queue_idle` is enabled, Gregale polls the isolated workloads'
queues until each has zero depth and in-flight work on two consecutive polls.
It also polls declared bucket prefixes until the minimum object count and
total size are present.
`${GREGALE_TEST_RUN_ID}` in an object prefix is replaced with the current run
ID. The assertion `command` then checks application-specific ownership,
authorization, deduplication, and delivery policy. The overall `timeout`
includes deployment, trigger, waiting, and assertions.

For each declared bucket, Gregale creates an isolated bucket and a compute
binding on the selected `service`, or on the primary app when `service` is
omitted. It exposes the bucket name to local commands
as `GREGALE_TEST_BUCKET_EXPORTS` and the binding's secret key prefix as
`GREGALE_TEST_BUCKET_PREFIX_EXPORTS`. The app receives the binding's sealed
S3 connection settings under that prefix. The runner deletes bucket objects,
the bucket, and then the app during cleanup. Bucket support requires object
storage to be enabled on the target Gregale installation.

The profiles establish these conditions immediately before the assertion
command:

| Profile | Preparation | Required first request |
|---|---|---|
| `warm` | Park and explicitly wake every workload, then wait for running instances. | The primary request has `X-Faas-Wake: hot` with no wake ID; each service has an app-handled hot request and no new wake. |
| `cold` | Drain the preview and invalidate its snapshots. | A wake ID whose completed boot method is `cold_boot`. |
| `restored` | Drain the preview while retaining its deployment snapshot. | A wake ID whose completed boot method is `restore`. |

The report fails a profile when the assertion command fails, sends no request
through the proxy, or when the completed wake method differs from the requested
profile. A restore that falls back to cold boot is recorded as cold boot and
fails the restored profile. Reports include the run ID, app slug, deployment ID,
first response status, wake headers, completed method, correlated invocation
state and attempt count, and cleanup outcome.
For cold and restored profiles, Gregale also compares each declared service's
wake timeline before and after the trigger. Every service must show a new wake
whose completed boot method matches the requested profile; the report records
these in `service_wake`. The warm profile explicitly wakes all workloads before
the trigger, verifies the primary app's first request is hot, and checks each
service's request telemetry against a pre-trigger baseline. A service must
handle a request on a running instance without a new wake; its request and
instance IDs appear in `service_hot`.

The assertion commands own application-specific expectations.
For an export test they should submit and retry the same
export request, inspect the produced object through both customers' credentials,
and check notification delivery. The delivery sink records each attempt's
status and body for retry assertions. Real platform reports label this path
`real-vm`; simulated runs never count as lifecycle proof.

`--profile cold` relies on the preview-only `fresh=true` form of
`POST /v1/apps/{slug}/park`. The API rejects that option for a production app.
This keeps the test's destructive snapshot invalidation inside its expiring
environment.

## Repeated resilience runs

A staged scenario with timed chaos recovery assertions can repeat the entire
scenario and require a minimum pass rate:

```yaml
scenarios:
  cache-resilience:
    project: my-app
    resilience:
      runs: 10
      min_pass_rate: 0.9
    # services, steps and recovery assertions as in the timed chaos example
```

`runs` must be between 2 and 20. `min_pass_rate` is greater than 0 and at most 1;
Gregale rounds the required successful run count up (0.9 requires 9 of 10).
Each run gets a fresh application and service namespace, starts with the first
step's HTTP baseline assertions, executes the complete staged scenario, and
finishes fault and resource cleanup before the next run starts. All existing
assertions, including recovery-time budgets, must pass for a run to count.
Ordinary assertion failures are retained and the remaining runs continue.
Cleanup failures stop the group, mark remaining runs skipped, and fail the
group regardless of pass rate. Interruption and skipped runs also fail the
group. `--fail-fast` applies to groups; `--repeat` repeats the complete group.
The scenario timeout applies separately to each run. Preflight deployment and
workload-minute estimates include every configured run.

The scenario's final status and CI exit code use the required pass rate. JSON
includes `resilience.history` with each run's IDs, timestamps, steps, load,
errors, and cleanup evidence. Terminal and HTML output show pass rate and
recovery-time p50/p95 per step and phase. Percentiles use confirmed successful
recovery assertions, including those from runs that failed a later assertion;
failed recovery assertions are excluded and sample counts are shown. JUnit
has one case per group, with all individual run evidence in `system-out`, so
an allowed failed run does not fail CI independently of the group budget.

## Dependency fault matrices

Add `resilience.fault_matrix` to repeat a staged scenario with different rules
in a selected timed fault phase. This example replaces the `cache-unavailable`
phase in the `continuous-resilience-load` step from [Timed fault phases during
one load run](scenario-tests-staged-faults.md#timed-fault-phases-during-one-load-run):

```yaml
resilience:
  runs: 10
  min_pass_rate: 0.9
  fault_matrix:
    - name: latency
      step: continuous-resilience-load
      phase: cache-unavailable
      rules:
        - {to: cache, kind: tcp_latency, port: 6379, direction: downstream, latency: 250ms, percent: 100, min_matches: 1}
    - name: bandwidth
      step: continuous-resilience-load
      phase: cache-unavailable
      rules:
        - {to: cache, kind: tcp_bandwidth, port: 6379, direction: downstream, rate_kib_per_second: 16, percent: 100, min_matches: 1}
    - name: timeout
      step: continuous-resilience-load
      phase: cache-unavailable
      rules:
        - {to: cache, kind: tcp_connect_timeout, port: 6379, percent: 100, min_matches: 1}
    - name: reset
      step: continuous-resilience-load
      phase: cache-unavailable
      min_pass_rate: 1
      recovery:
        within: 5s
        sustain: 5s
        window: 1s
        thresholds: {p95: 200ms, error_rate: 0.01, min_samples: 5}
      rules:
        - {to: cache, kind: tcp_reset, port: 6379, direction: downstream, reset_after: 100ms, percent: 100, min_matches: 1}
```

Matrices require 2–10 uniquely named cases. Each case names an existing fault
phase immediately followed by a recovery assertion and supplies replacement
`rules`; all other phases, assertions, and
services remain part of that case. The template scenario must also be valid.
Rules use the existing workload, TCP-port, duration, and match-count checks.
A case inherits the resilience run count and minimum pass rate. Optional
`min_pass_rate` replaces that case's pass-rate budget; optional `recovery`
replaces the full recovery assertion immediately after its target phase.
Each variant is validated before any resources are created.

Cases run sequentially. Each case executes the configured number of fresh
scenario runs and produces independent pass-rate and recovery p50/p95 results.
The matrix passes only when every case passes; one case's good results cannot
mask another case's failure. Assertion failures allow later cases to run;
cleanup failure or interruption skips remaining cases and fails the matrix.
`--repeat` repeats the whole matrix and `--fail-fast` applies to its final
result. Resource estimates include cases × runs × profiles × CLI repeats.

Terminal and HTML output show named case results. JSON stores case groups in
`fault_matrix.cases`, with individual receipts under each case's
`resilience.history`. JUnit uses one case for the matrix and includes all
case and run evidence in `system-out`; any failed matrix case fails CI.

## Independent concurrent load streams

Use `load.streams` to keep health probes running while checkout calls wait on a slow dependency:

```yaml
load:
  duration: 30s
  streams:
    - name: checkout-load
      requests: [checkout]
      rate: 20
      vus: 20
    - name: health-probes
      requests: [health]
      rate: 5
      vus: 2
  thresholds:
    steps:
      health:
        p95: 200ms
        error_rate: 0.01
        min_samples: 100
```

`requests` selects named native requests or checks from this load step, in execution order. Request definitions may appear in any order; capture validation follows each stream's `requests` list. Every request must belong to exactly one stream. A stream executes its own sequential journey with private captures and unique iteration IDs; failure stops that journey, while the other streams continue. Captures produced by load requests can only be referenced later in the same stream. Captures supplied by an earlier staged step remain available. Ordinary runs without `--load` follow request and check declaration order.

Each stream has its own arrival rate and VU admission limit. Rate counts journeys per second, so a journey containing multiple requests can generate more HTTP requests. A busy stream drops arrivals instead of borrowing another stream's capacity, and any dropped arrival fails the load run. Reports retain each stream's rate, capacity, scheduled arrivals, and drops, alongside the existing endpoint metrics and budgets.

Streams share one duration, fault schedule, phase clock, and global HTTP-request limit. Existing `thresholds.steps` and phase `step_thresholds` apply to their named endpoints, so health can have independent latency, error, and sample budgets throughout baseline, fault, and recovery. Aggregate recovery budgets continue to include all streams; streams do not change recovery semantics.

Declare 2–20 streams with positive rates and explicit VUs, totaling at most 50 VUs and 1000 journeys/s. The planned HTTP-request total must fit the 100,000 request limit. Streams require `duration`; top-level VUs, rate, iterations, pacing, and stages (and their CLI overrides) cannot be combined with streams. The duration override remains supported and must still agree with any fault schedule.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Inject dependency faults into a scenario](scenario-tests-dependency-faults.md)
- [Assert recovery during dependency faults](scenario-tests-recovery.md)
- [Diagnose and minimize a recovery failure](scenario-tests-minimize.md)
- [Beta notes](scenario-tests.md#beta-notes)
