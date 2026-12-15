# Load test an app with gregale test

Run a scenario's HTTP workflow under concurrent load without a separate
load-testing tool, compare the result with a saved baseline, and shape traffic
with a fixed arrival rate or a ramp.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Run a load test

Run the same HTTP workflow under concurrent load without installing a separate
test tool:

```sh
gregale test --scenario api-smoke --engine local --base-url http://localhost:3000 \
  --load --vus 5 --iterations 100 --report load.json --junit load.xml
gregale test --scenario api-smoke --engine local --base-url http://localhost:3000 \
  --load --vus 5 --duration 30s
```

Each user runs a journey consisting of `requests` followed by `checks`, in order,
then immediately starts the next journey. Users share the total iteration budget;
`--iterations 100 --vus 5` runs 100 journeys in total. This is a closed concurrency
model: throughput depends on the app's response speed. Add `rate` and `duration`
to choose the fixed arrival schedule described below. Captures start empty for
every journey. `${run.id}` becomes
`<run-ID>-<iteration-number>` so requests can create distinct resources. Cleanup
commands receive the parent `GREGALE_TEST_RUN_ID` and can remove resources by
that prefix.

Keep defaults and CI thresholds in the scenario:

```yaml
load:
  vus: 5
  iterations: 100
  thresholds:
    p95: 250ms
    p99: 500ms
    error_rate: 0.01
    success_rate: 0.99
    min_samples: 100
    steps:
      submit: {p95: 200ms, p99: 400ms, error_rate: 0}
      read: {p95: 100ms, p99: 200ms}
```

`thresholds.steps` keys must name declared HTTP requests or checks. Step budgets
add to the aggregate limits; they do not replace them. Only explicitly supplied
step limits apply. A step with a budget and no samples fails, including a check
skipped because an earlier request failed. `min_samples` applies to the total
HTTP request count, while each entry under `thresholds.steps` can set its own
sample minimum for a critical request.
This prevents an aggregate percentile or an allowed error rate from hiding a
problem in a critical step. JSON reports include evaluated budgets under each
step, terminal summaries identify them by step name, and failed budgets fail
the JUnit case and command. Success rate and error rate are calculated from
requests that matched the declared expected status and response assertions.

This optional block configures `--load`; it does not enable load for a normal
test. Replace `iterations` with `duration: 30s` to choose a timed run. CLI flags
override the manifest; selecting `--duration` clears its iteration setting and
stages, and selecting `--iterations` clears its duration, stages, and rate. Without
configuration, `--load`
uses one user and 100 journeys. `--vus`, `--iterations`, `--rate`, and `--duration` require
`--load`. Validate the configuration without contacting the app:

```sh
gregale test --validate --scenario api-smoke --engine local --load
```

`setup` and `trigger` run once before load. The assertion `command` runs once
after successful load and thresholds. `cleanup` runs once after each run,
including a failure or interruption. With `--data`, every row gets a separate
load run and fixture lifecycle; rows run sequentially. `--repeat` repeats those
runs. Commands receive `GREGALE_TEST_LOAD=1`, `GREGALE_TEST_LOAD_MODE`,
`GREGALE_TEST_LOAD_VUS`, `GREGALE_TEST_LOAD_ITERATIONS`, and
`GREGALE_TEST_LOAD_DURATION`. After load, assertions and cleanup can read complete
evidence from the private JSON file named by `GREGALE_TEST_LOAD_FILE`. The file
remains available through cleanup and is removed before the run returns. For
reports up to 64 KiB, `GREGALE_TEST_LOAD_JSON` also contains the same JSON for
existing commands. Larger reports leave that inline variable unset to stay within
OS environment limits; use the file variable for commands that handle any report
size.

## Compare against a performance baseline

Save a successful local load report, then use it as a regression gate:

```sh
gregale test --scenario api-smoke --engine local --load --repeat 3 \
  --report baseline.json
gregale test --scenario api-smoke --engine local --load --repeat 3 \
  --baseline baseline.json --report current.json --junit current.xml
```

These commands use `local.command`; add the same `--base-url` for an app you
start yourself. The same workflow works with `--suite` and member case files.
`--baseline` requires `--load` and test execution. Recording a report does not
require a baseline, and the comparison never updates the baseline file.

By default, the aggregate and **every HTTP step** must have at least 20 samples
in both runs, p95 latency may increase by at most 10%, and the error rate may not
increase. Keep different budgets in the scenario:

```yaml
load:
  workload: exports-small-v1
  vus: 5
  iterations: 100
  thresholds: {p95: 250ms, error_rate: 0.01}
  regression:
    p95_percent: 15
    error_rate_increase: 0.005
    min_samples: 50
    steps:
      submit: {p95_percent: 10}
      read: {p95_percent: 20, error_rate_increase: 0}
```

Step budgets inherit unspecified values from the aggregate regression block.
Limits are inclusive. `p95_percent` is a relative increase: baseline p95 of
100ms and a 15% budget permit at most 115ms. A zero baseline permits only zero
latency. `error_rate_increase` is an absolute fraction: `0.005` allows an increase
of 0.5 percentage points, such as 1% to 1.5%. The allowed ranges are 0–1,000 for
the percent, 0–1 for the error fraction, and 1–100,000 for minimum samples.
Absolute `thresholds` still apply; regression budgets add a separate gate only
when `--baseline` is supplied. Validate the manifest budgets with the usual
`--validate --engine local --load` command.

Before starting any app or fixture, the CLI matches each selected run by
scenario, engine, profile, case, and attempt number. A baseline can contain
additional runs, but missing or duplicate matches fail. Only successful load
runs with successful cleanup qualify. Incomplete runs, dropped arrivals,
insufficient baseline samples, and malformed metrics are rejected. Reports from
older CLI versions without workload metadata must be recorded again.

New load reports include versioned `load.workload` metadata. Its signature checks
the ordered request templates (including query, JSON body, assertions, captures,
and header template dependencies), data field names and scalar types, managed
versus manually started app mode, scenario timeout, VUs, iteration or duration
budget, rate, stages, and pacing. Thresholds, regression budgets, progress,
app source revisions, commands, and loopback ports are excluded. This lets an
application change while keeping its test workload constant.

Resolved consumer credentials, literal header values, environment values, and
case values are excluded from the signature. They are not written into workload
metadata. Set `load.workload` to identify your dataset and environment version,
and change that label when those inputs change. Use equivalent fixture state and
generator resources for the two runs; the CLI cannot certify those conditions.
Literal values declared in request bodies and expectations enter the signature
as part of their templates; the report contains only their hash.

Each repeated attempt and data row is compared separately. Percentiles are not
averaged or reconstructed from report summaries. Use enough journeys and repeats
to measure your application reliably; a regression budget is a deterministic
gate, not a statistical confidence test. A sparse current run fails its sample
gate even when the observed latency and errors would pass.

JSON records comparison status, the baseline report's SHA-256, and per-metric
baseline/current values, deltas, limits, and pass/fail results under `baseline`.
Failed comparisons fail the command and JUnit case. Cleanup completes before
comparison; `--fail-fast` then skips remaining attempts and suite members.
Their comparison status is `not_compared`, as it is for a run that fails its
execution or cleanup. A regression-only failure can have `load.status: passed`
while the receipt and `baseline.status` are failed. Report destinations that
alias the baseline file are rejected, including symlinks and hard links.
Baseline inputs are local JSON report arrays, capped at 64 MiB.

## Schedule a fixed arrival rate

Use `--rate` to schedule journeys independently of response speed. A journey is
the complete ordered workflow, so 20 journeys per second can produce more than
20 HTTP requests per second:

```sh
gregale test --scenario api-smoke --engine local --base-url http://localhost:3000 \
  --load --rate 20 --duration 30s --vus 10 --progress \
  --report arrival-load.json --junit arrival-load.xml
```

Keep the same settings in the manifest to reuse them from a named suite:

```yaml
load:
  rate: 20
  duration: 30s
  vus: 10
  thresholds:
    error_rate: 0
    steps:
      submit: {p95: 200ms}
      read: {p95: 100ms}
```

`vus` caps active journeys in this mode. The CLI starts one arrival at the
beginning of the scheduling window and then spaces arrivals at `1 / rate`
seconds, ending before `duration`. The schedule contains `ceil(rate * duration
in seconds)` arrivals. A busy pool drops the arrival immediately rather than
queuing it. If the generator misses multiple deadlines, it counts the missed
arrivals as late and admits at most the most recent due arrival. It never replays
a backlog in a burst or starts arrivals after the scheduling window ends.
Admitted journeys finish their entire workflow during the 30-second drain
allowance. Their run identity uses the arrival's schedule number; dropped
arrivals can leave gaps in those numbers.

**Any dropped arrival fails the run**, even when HTTP error and latency budgets
pass. This indicates that the requested traffic was not delivered; increase the
VU cap or reduce the rate, and check generator capacity. Drops are reported
separately from failed HTTP steps. The HTTP error-rate metric remains failed
steps divided by attempted steps.

The JSON `load.arrival` object records the target journeys/second, planned and
scheduled arrivals, drops at the VU limit, late drops, total drops, scheduling
duration, and achieved journey starts/second. `scheduled` counts starts plus
drops; a canceled or resource-limited run can leave planned arrivals unscheduled.
Achieved start rate uses the scheduling phase, while HTTP-step throughput uses
the whole load phase including drain. Human summaries and progress also show
the target rate and drops. JUnit embeds the same evidence and marks a dropped
run as failed. A skipped suite member retains its arrival plan as not started.
Commands receive `GREGALE_TEST_LOAD_MODE=arrival-rate` and
`GREGALE_TEST_LOAD_RATE` in addition to the other load variables.

Rates are whole journeys/second from 1 to 1,000. Duration is required, from 1
second to 5 minutes, and concurrency remains capped at 50 VUs. The CLI rejects
schedules whose planned complete journeys would exceed 100,000 HTTP steps.
Arrival-rate load cannot use iteration counts, VU stages, or nonzero pacing.
Explicit `--rate` selects this mode and clears manifest iteration counts,
stages, and pacing; an accompanying positive `--pacing` remains an error.
`--duration` can override an existing arrival duration, while `--iterations`
selects the concurrency model and clears the manifest rate. Passing both
`--rate` and `--iterations` is an error. `--rate` requires `--load`.

## Ramp traffic, pace users, and follow progress

Declare a stage schedule instead of `iterations` or `duration`:

```yaml
load:
  vus: 1
  pacing: 100ms
  stages:
    - {duration: 10s, target: 5}
    - {duration: 20s, target: 5}
    - {duration: 10s, target: 20}
    - {duration: 20s, target: 20}
    - {duration: 10s, target: 0}
  thresholds:
    error_rate: 0.01
    steps:
      submit: {p95: 200ms, error_rate: 0}
      read: {p95: 100ms}
```

`vus` is the initial user count. Each stage interpolates linearly from the
previous target to its target, rounded to the nearest whole user. Repeating a
target holds that concurrency. A target of zero stops starting journeys for the
affected users; it can also hold an idle period. During a ramp down, running
users finish their entire current journey before becoming inactive. Active
journeys can temporarily exceed the new target while they finish. After the
schedule ends, in-flight journeys get the same 30-second drain allowance as a
timed run.

Schedules may contain up to 20 stages, each at least 1 second, with a combined
duration of at most 5 minutes and targets from 0 to 50 users. The scenario timeout
and HTTP-step budget still apply. Reports label the mode and stop reason as
`stages`, record initial/max/peak users, and include each stage's duration, start
and target user counts, and journeys started in that stage. Journeys are assigned
to the stage in which they start, even if they finish in a later stage.

`pacing` pauses each user after a journey finishes before starting its next one,
including after a failed journey. It applies to concurrency load modes and defaults to
zero. It adds no pause after the final journey and does not count toward HTTP
step latency. The allowed range is 0 seconds to 1 minute; `--pacing 0s` disables
manifest pacing. Stages and pacing use the concurrency model.

```sh
gregale test --scenario customer-export --engine local --base-url http://localhost:3000 \
  --load --progress --report load.json --junit load.xml
```

`--progress` prints a snapshot once per second to stderr: elapsed time, current
stage or draining state, target and active users, completed/started journeys,
HTTP steps, and failures. It also works with `--json`; stdout remains a single
JSON result. `--pacing` and `--progress` require `--load`. Commands additionally
receive `GREGALE_TEST_LOAD_MAX_VUS` and `GREGALE_TEST_LOAD_PACING`.

A failed request or assertion ends that journey; other journeys continue.
`error_rate` is failed HTTP steps divided by all attempted HTTP steps, as a
fraction from 0 to 1. `success_rate` is its complement. An expected 403 passes.
The default error threshold is zero; setting only `success_rate` replaces that
default with the success-rate threshold. There is no default latency threshold.
Configured limits are inclusive. Crossing a threshold fails the receipt and
exits with status 1. No samples, canceled runs, time limits, incomplete runs
caused by the request budget, and failed cleanup also fail, regardless of the
error tolerance.

The terminal summary shows throughput, success and error rates, p95 and p99
latency, threshold results, and the first error for up to ten failed steps. The
JSON `load` object reports started, completed, failed, and interrupted journeys,
peak concurrency, HTTP-step throughput, response status counts, success and
error rates, and min/mean/p50/p95/p99/max latency. Each step gets its own metrics
and up to five distinct error examples. Status `0` means no HTTP response
was received. Latency is client-observed step time, including template expansion,
request encoding, the full bounded response read, and assertions. Percentiles
use the nearest-rank method; they describe these client timings, not isolated
server processing time. Throughput uses the entire load phase, including draining
in-flight work. Receipts contain aggregate evidence rather than one entry per
journey. JUnit names contain `/local/load/` to distinguish load cases; response
bodies, request headers, data values, and captures are not added to reports.

Load currently requires `--engine local` and either `local.command` or an already
running HTTP app on loopback. It uses native Go HTTP requests, with no k6 or
Postman runtime download.
Limits are 50 users, 10,000 journeys for an iteration run, 5 minutes of scheduling,
and 100,000 HTTP-step attempts per case/run. Iteration configurations that could
exceed the HTTP-step budget are rejected before execution. Timed runs fail if
they exhaust it. Timed runs stop starting journeys at the requested duration and
allow up to 30 additional seconds for in-flight work; iteration runs have a
5-minute execution deadline. The scenario timeout covers setup, trigger, load,
and assertions and can shorten these limits. Each request has a 30-second
timeout, responses are capped at 1 MiB, redirects are not followed, and connections
are reused. Cleanup has its own 45-second deadline.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Write HTTP and gRPC scenario steps](scenario-tests-http-steps.md)
- [Test a local app with gregale test](scenario-tests-local.md)
- [Run named suites in CI](scenario-tests-suites.md)
- [Beta notes](scenario-tests.md#beta-notes)
