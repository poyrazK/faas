# Compare recovery across runs, sweeps and repeated outages

Catch recovery that gets worse over time: compare a run with a saved CI
baseline, sweep a fault across a range of settings, and repeat an outage several
times in one deployment.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Recovery regressions between CI runs

Set a recovery regression budget on a resilience scenario:

```yaml
resilience:
  runs: 10
  min_pass_rate: 0.9
  recovery_regression:
    p95_increase_percent: 20
    min_samples: 5
  # optional fault_matrix cases
```

First record a successful run with this CLI, then compare a later run:

```bash
gregale test --scenario cache-resilience --profile warm --report previous.json
gregale test --scenario cache-resilience --profile warm --recovery-baseline previous.json --report current.json --junit current.xml --html current.html
```

The saved report is selected explicitly; Gregale does not fetch CI artifacts or
automatically choose a historical run. `--recovery-baseline` requires `real-vm`
resilience scenarios declaring `recovery_regression`, and cannot be combined
with `--baseline`, validation, or preflight. For suites, every selected member
must satisfy those requirements. The budget alone permits recording a baseline;
comparison runs only when the flag is supplied.

`p95_increase_percent` allows 0–1000% (zero permits no increase).
`min_samples` must be between 2 and the configured number of resilience runs.
Every recovery phase in every matrix case must have that many confirmed
recovery samples in both reports. Percentiles are recomputed from individual
run evidence, including confirmed recoveries before a later assertion failure;
failed or unconfirmed recovery assertions contribute no samples. Missing,
incomplete, duplicate, or invalid recovery evidence is rejected.

Reports must match scenario, engine, lifecycle profile, CLI repeat number, and
named matrix cases. Each repeated group records a fingerprint of request
assertions, chaos rules, timing, recovery budgets, declared TCP ports and
scenario timeout. Changed experiment settings require a new baseline; application
source code can change. Older reports without this metadata must be recorded
again. Only previously successful groups with successful cleanup are accepted,
and baseline validation happens before deployment. The baseline file is read
only; output files cannot overwrite it.

A recovery p95 above previous p95 × (1 + allowed percent / 100), or insufficient
current samples, fails the scenario and CI. Comparisons are independent per
matrix case, step, and phase. Current runs that fail execution or cleanup are
marked `not_compared` and retain their original failure. JSON, terminal, and
HTML reports show previous/current p95, sample counts, percentage change, limit,
and result, plus the baseline report digest. JUnit failure messages identify
the regressed case and phase and include full evidence in `system-out`.

## Sweeping dependency degradation

Declare `resilience.fault_sweep` to repeat a scenario at a bounded list of settings
for one existing fault rule or the duration of a whole fault phase. For example, add this to a staged scenario with a
fault phase named `fault` in step `load`, immediately followed by aggregate or
endpoint recovery assertions:

```yaml
resilience:
  runs: 2
  min_pass_rate: 1
  fault_sweep:
    step: load
    phase: fault
    rule_index: 0
    mode: latency
    values: ["10ms", "100ms", "500ms", "1s"]
    max_runs: 8
    max_workload_minutes: 180
```

Run and save the results with the existing test command:

```sh
gregale test --manifest gregale-test.yaml --scenario checkout --profile cold \
  --max-workload-minutes 180 --report sweep.json --html sweep.html
```

`--validate` checks the manifest and sources without provisioning. `--preflight`
shows the full deployment and workload-minute estimates. `rule_index` is the
explicit zero-based index in the selected phase's original rule list for severity
modes. Omit it for `duration`.

Supported modes:

| Mode | Selected rule | Values |
| --- | --- | --- |
| `latency` | HTTP `latency` or `tcp_latency` | Whole-millisecond durations from 1ms to 30s |
| `bandwidth` | `tcp_bandwidth` | Integer allowed rates from 1 to 1000000 KiB/s, such as `["100", "10", "1"]` |
| `percent` | Any supported fault rule | Integer selection percentages from 1 to 100, such as `["10", "50", "100"]` |
| `duration` | Whole selected fault phase; omit `rule_index` | Whole-millisecond durations from 1s to 5m |

Provide 2–10 distinct values. Equivalent values such as `1s` and `1000ms` count
as duplicates and are rejected. Settings execute in the declared order; latency
and percentage can increase or decrease, and lower bandwidth rates impose
stronger restrictions. For severity modes, the selected rule's other fields, including seed and
match budgets, stay fixed. Other fault rules, traffic, phase durations, recovery
deadlines, sustain and stability intervals, endpoint budgets and relative
baselines stay fixed as well. Sweeps cannot be combined with `fault_matrix`.

To test how long the application tolerates an outage, keep the rules fixed and
sweep the fault phase duration:

```yaml
resilience:
  runs: 2
  min_pass_rate: 1
  fault_sweep:
    step: load
    phase: fault
    mode: duration
    values: ["1s", "5s", "15s", "30s"]
    max_runs: 8
    max_workload_minutes: 180
```

Duration mode changes all rules' exposure time together. It requires a load with
an explicit `duration` and no `stages`. The total load duration increases or
decreases by the change in fault duration; healthy and recovery phase durations,
traffic rate/concurrency, rule severity, seeds, recovery deadlines and budgets
stay fixed. Longer cases therefore generate more traffic. Every resulting load
must fit the existing five-minute load limit, request limits and scenario timeout.
Validation rejects the whole sweep if any case exceeds these limits. Duration
cases support the same recovery/stability evidence, saved-baseline comparisons
and version 8 replay as severity cases. Their JSON sweep metadata identifies the
whole phase using `rule.index: -1`.

Each setting uses `resilience.runs` fresh isolated runs and the same
`min_pass_rate`. The required passing count is rounded up. Every setting must
meet that count for the overall sweep to pass. Ordinary assertion failures do
not stop later settings; cleanup failure or cancellation stops further runs and
records remaining work as skipped. Reports retain the individual failures and
recovery/stability evidence even when the configured pass rate tolerates them.

Both sweep limits are required. `max_runs` must be 2–20 and cover
`number of values × resilience.runs`. `max_workload_minutes` must be positive
and cover the existing conservative estimate based on scenario timeout and all
workloads for the entire sweep. These manifest limits apply to one full sweep
for one lifecycle profile and outer attempt. Additional profiles, `--repeat`, or
suite entries each run another sweep. Use the command's
`--max-workload-minutes` guard to cap the combined command estimate.

Sweeps use the existing matrix report structure. Each generated case includes
`sweep` metadata with the selected rule, mode and normalized value, its pass rate,
recovery summaries and full repeated-run history. The root `fault_matrix.sweep`
records the declared limits and values. Terminal output lists settings and their
results; HTML includes a settings table; JSON and JUnit preserve detailed evidence.
The sweep reports each tested point and does not infer a monotonic or exact
failure boundary between them.

Replay version 8 records the sweep setting and generated case identity. Both
passing and failing isolated sweep runs can be selected by run ID from the saved
report and replayed once against the original manifest. Changing that setting,
its case identity, or the effective scenario configuration rejects replay.
Versions 1–7 remain supported. Existing minimization modes preserve the sweep
identity and can minimize a compatible sweep failure. Replay does not rerun the
whole sweep, and the existing source/environment replay limitations still apply.

## Comparing a sweep with a saved baseline

Add `resilience.sweep_regression` alongside `fault_sweep`:

```yaml
resilience:
  runs: 4
  min_pass_rate: 0.75
  fault_sweep:
    step: load
    phase: fault
    rule_index: 0
    mode: latency
    values: ["10ms", "100ms", "500ms"]
    max_runs: 12
    max_workload_minutes: 180
  sweep_regression:
    max_pass_rate_drop: 0.25
    recovery:
      p95_increase_percent: 20
      min_samples: 2
```

First run the sweep without a baseline flag and save its JSON report. Then
compare a later run with the same workload and settings:

```sh
gregale test --scenario checkout --profile cold --report before.json

gregale test --scenario checkout --profile cold --sweep-baseline before.json \
  --report after.json --html after.html --junit after.xml
```

`max_pass_rate_drop` is a fraction from 0 to 1; `0.25` permits a drop of 25
percentage points. Omit it to permit no drop. Each setting must also retain its
previous passing status under the unchanged `min_pass_rate`: an allowed drop
does not permit a formerly passing setting to become failing. Improvements pass
these comparisons. The overall command still fails when current sweep
assertions fail, even if the comparison finds no regression against a baseline
with failing settings.

The optional `recovery` block compares p95 recovery times for every aggregate
and named endpoint recovery assertion at each setting. The increase limit is
0–1000 percent and `min_samples` must be 2 through `resilience.runs`. Samples are
recomputed from individually confirmed passing recovery evidence, including
stability validation when configured. A shortage in the baseline rejects the
comparison before provisioning; a shortage in the current report fails the
comparison. Omitting `recovery` compares only setting outcomes and pass rates.

`--sweep-baseline` requires real-VM execution and a configured sweep regression
policy. It cannot be combined with `--baseline`, `--recovery-baseline`,
`--validate`, or `--preflight`. Normal validation still checks the policy without
reading a baseline. Suites support the same flag; every selected plan must be a
configured sweep. Repeated outer attempts and lifecycle profiles each require a
matching baseline row. The existing sweep and command workload budgets remain
in force; comparison itself provisions no additional runs.

A completed baseline may contain failing settings. It must have matching
scenario, engine, profile, outer attempt, setting identities, repeated-run count,
pass policy, request templates, fault rules, schedules, recovery budgets, TCP
ports and timeout. Application source changes are permitted. Settings cannot be
added, removed or reordered while comparing this baseline; record a matching
baseline when the workload changes.

The reader uses the existing bounded JSON baseline format (64 MiB maximum) and
rejects duplicate root identities, missing settings, incompatible workload
fingerprints, incomplete histories, duplicate attempts or run IDs, skipped runs,
cleanup failures, and summaries inconsistent with leaf outcomes. A baseline
containing an unsuccessful prior regression comparison is also rejected. Report
outputs cannot overwrite the baseline file.

`sweep_regression` evidence includes the baseline report digest, per-setting
before/after passing counts, drop and allowance, lost passing status, and optional
recovery comparisons with confirmed sample counts. Terminal, HTML, JSON and
JUnit reports expose the results. Failed comparisons produce a failing command
result while retaining current assertion errors and run/replay evidence. Plans
skipped by suite fail-fast carry `not_compared` evidence. These checks compare
observed repeated runs; they do not establish statistical significance or infer
a tolerance boundary between tested values.

## Repeating dependency outages in one run

Add `load.outage_cycles` to a staged load with a three-phase healthy → fault →
recovery schedule. The first healthy phase runs once; the fault and recovery
phases repeat within the same application deployment:

```yaml
# Inside a staged load step with a declared request named checkout:
load:
  vus: 4
  duration: 16s             # duration of the single-cycle template
  pacing: 100ms
  thresholds:
    error_rate: 1           # allow expected errors during injected faults
  outage_cycles:
    count: 5
    max_p95_increase_percent: 20       # optional, compared with cycle 1
    max_error_rate_increase: 0.02      # optional, absolute fraction (2 points)
    max_recovery_increase_percent: 25  # optional, each assertion vs cycle 1
  chaos_schedule:
    - name: healthy
      duration: 1s
    - name: fault
      duration: 5s
      rules:
        - from: app
          to: database
          kind: tcp_timeout
          port: 5432
          percent: 100
          min_matches: 1
    - name: recovery
      duration: 10s
      recovery:
        within: 5s
        sustain: 1s
        window: 1s
        thresholds:
          error_rate: 0
          min_samples: 5
```

This expands to 76 seconds of traffic: 1s healthy, followed by five pairs of
5s fault and 10s recovery. Set the scenario `timeout` to cover the expanded load
and all other staged load windows; for example, `2m` when the other steps fit.
`gregale test --validate` and `--preflight` check the expanded schedule before
provisioning. Existing run and workload-minute guards still apply.

`count` must be 2–9. The template needs an explicit fixed load `duration`, exactly
three phases, and aggregate or endpoint recovery assertions in the final phase.
Load `stages` are unsupported. Expanded schedules have at most 19 phases and must
fit the five-minute load limit, HTTP request limits and scenario timeout. A
malformed single-cycle template is rejected before expansion.

Every cycle reinstalls the same fault rules and retains phase SLOs, recovery
budgets, stability observations, endpoint assertions, retry amplification,
connection-attempt and circuit-breaker budgets. `min_matches` applies separately
to each fault installation. Seed values stay fixed. Traffic rate/concurrency
stays fixed, so more cycles produce more traffic. Each cycle's recovery time and
stability evidence remain in its recovery phase. Relative recovery uses the
immediately preceding fault-free phase as usual; after cycle 1, that phase is the
previous cycle's recovery phase.

Optional trend limits compare each later fault phase with cycle 1's fault phase,
and each later recovery phase with cycle 1's recovery phase. P95 increase is a
percentage from 0–1000; error-rate increase is an absolute fraction from 0–1.
Equality passes. Comparisons require request samples in both phases and latency
samples for p95. Missing samples fail the comparison. These whole-phase metrics
include the recovery transient and are separate from recovery's healthy-window
assertions. Omit the limits to collect metrics without imposing trend checks.

Ordinary recovery or SLO failures do not stop later cycles. Schedule failure or
cancellation stops execution, clears the active fault through the existing cleanup
path and reports unfinished cycles as incomplete. The load fails if any cycle
budget, trend check or schedule fails; existing whole-load and baseline assertions
also remain independent requirements.

Terminal and HTML reports show a cycle summary and the first failed or incomplete
cycle. JSON and JUnit retain `load.outage_cycles`, all phase metrics, recovery
results and optional trend checks. The first cycle keeps the template phase names;
later phases use names such as `fault-cycle-2` and `recovery-cycle-2`, with a
one-based `cycle` field in phase evidence.

Replay pins the expanded schedule, count, durations, rules and trend budgets and
reruns the complete isolated scenario. Use the failed run ID with the original
manifest; editing cycle settings rejects replay. Existing minimization can target
an assertion such as `load/recovery-cycle-2` while retaining the preceding cycles.
A fault matrix or sweep targeting `fault` edits that named phase in cycle 1;
other cycles retain their rules. Use template changes to vary all cycles together.

## Checking recovery degradation across outage cycles

Set `load.outage_cycles.max_recovery_increase_percent` to require that each
recovery assertion stays within a tolerance of its own cycle 1 recovery time:

```yaml
outage_cycles:
  count: 5
  max_recovery_increase_percent: 25
```

For a cycle 1 recovery of 200ms, a later recovery must complete in at most 250ms.
Equality passes. The tolerance is a finite percentage from 0–1000; `0` allows no
increase. Omit the setting to retain the existing per-cycle assertions without
recovery-time comparisons.

Aggregate recovery and every declared endpoint recovery are compared separately.
An endpoint uses that same endpoint in cycle 1, never the aggregate or another
endpoint. All later cycles keep cycle 1 as the reference; the baseline does not
move after a slower cycle. Comparisons use each isolated run's own measured
recovery times, rather than percentiles across repeated runs.

Cycle 1 must have confirmed recovery evidence. Missing, failed, nonfinite,
nonpositive or out-of-budget recovery times fail the comparison. Evidence must
match the declared deadline, sustain and window, and any configured stability
observation must have completed successfully. Incomplete or cancelled cycles
cannot pass. Existing recovery deadlines and other phase budgets still apply
independently; a tolerance does not relax those assertions.

Each cycle records `recovery_checks` with the endpoint name (empty for aggregate),
cycle 1 and current recovery times, allowed limit, tolerance and result. Unconfirmed
times are omitted and accompanied by an error. Terminal and HTML reports show
these values; JSON and JUnit retain the detailed evidence. The cycle summary's
`first_recovery_failed_cycle` identifies the first failed recovery comparison,
including cycle 1 when its baseline is unconfirmed. This is separate from
`first_failed_cycle`, which may identify a different SLO or fault-budget failure.

Replay preserves the tolerance and complete cycle schedule. Changing the
comparison setting rejects replay through the existing configuration fingerprint.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Assert recovery during dependency faults](scenario-tests-recovery.md)
- [Diagnose and minimize a recovery failure](scenario-tests-minimize.md)
- [Gate CI on campaign coverage and recovery](scenario-tests-campaign-gates.md)
- [Beta notes](scenario-tests.md#beta-notes)
