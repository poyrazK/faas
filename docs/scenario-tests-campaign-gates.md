# Gate CI on campaign coverage and recovery

Fail CI when a campaign stops exercising its fault choices or recovers worse
than a saved baseline, and chart coverage and recovery across application
versions offline.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Campaign coverage regression checks for CI

Add `campaign_coverage.regression` to compare the current batch with a completed
baseline campaign and detect choices that silently stop matching traffic:

```yaml
resilience:
  runs: 1
  min_pass_rate: 1
  campaign_coverage:
    step: load
    seeds: [42, 43, 44]
    max_runs: 3
    max_workload_minutes: 12
    regression:
      from_report: reports/coverage-baseline.json
      run_id: "BASELINE_ROOT_RUN_ID"
      min_exercised_rate: 0.8
```

Use a JSON `--report` file and an explicit campaign root run ID. The path is
relative to the manifest directory. `gregale test --scenario NAME --validate`
checks the baseline locally and previews its run ID, profile, fingerprint and
minimum rate. Execute with the same profile, such as `--profile cold`.

The baseline must have identical ordered seeds, repetitions per seed, choice
definitions and compatible seed-specific workloads. Gregale applies the existing
guidance evidence checks: complete uniquely identified leaf history, matching
workload fingerprints and any leaf replay descriptors, clean cleanup, and summary
counts that agree with recomputed installed/exercised evidence. Skipped,
interrupted, duplicate, incompatible or corrupt histories fail validation before
provisioning. A baseline whose SLOs failed can still be used when its history
completed and cleanup succeeded. Application code can change between runs;
configuration compatibility remains required.

Each choice's exercised-event rate is `exercised fault windows / planned fault
windows`, across the batch's seeds and repetitions. This measures how often
scheduled faults actually matched dependency traffic, rather than the number of
individual TCP matches or the campaign's SLO pass rate. A choice that had positive
baseline exercise and now has zero fails the regression check. Every planned
choice must also meet `min_exercised_rate`, a finite value from 0 to 1. Equality
passes. The default zero rate still detects complete loss of a previously
exercised choice. Choices with no planned events are reported as `not_planned`.
A partial drop above the configured absolute floor passes unless a per-choice
coverage-drop tolerance is configured as described below.

Regression checks can run without `min_exercised`, or alongside it. A regression
fails the root campaign and CI exit status even if every seed passes its SLOs.
Passing the comparison never clears SLO, cancellation, cleanup or coverage-target
failures. Follow-up guidance usually selects different seeds, so it is suitable
for closing gaps; regression comparisons require a matching campaign schedule.

Terminal, HTML, JSON and JUnit reports retain the baseline run ID and SHA256,
per-choice planned counts, baseline/current exercised counts and rates, complete
coverage-loss flags, and failure reasons. JSON evidence is under
`fault_matrix.campaign_coverage.regression`; JSON validation includes
`campaign_coverage_regression`.

Failed regression campaigns receive a root run ID and a full version-10 campaign
replay descriptor, including when no `min_exercised` gate is configured. Aggregate
replay pins the regression policy and baseline fingerprint and reruns the complete
campaign. Changing or removing the policy or baseline invalidates replay. Keep
the original baseline report with identical bytes. New report outputs cannot
overwrite the baseline file or a hard-link alias. Isolated seed replay remains
available for seed-level failures and does not evaluate the aggregate comparison.

## Per-choice coverage-drop tolerances

Extend a campaign regression policy with `max_drop_percentage_points` and
`min_planned_events` to detect partial deterioration above the absolute rate floor:

```yaml
regression:
  from_report: reports/coverage-baseline.json
  run_id: "BASELINE_ROOT_RUN_ID"
  min_exercised_rate: 0.5
  max_drop_percentage_points:
    0: 20
    1: 10
  min_planned_events: 5
```

The map uses zero-based fault-choice indices and finite allowances from 0 to 100.
A drop from 90% exercised to 60% is **30 percentage points**. A choice with a
20-point allowance fails that comparison even though its 60% rate remains above
the 50% absolute floor. Equality with the allowance passes. Zero permits no drop;
improvements have a negative reported drop and pass the tolerance check.
Allowances apply only to explicitly listed choices. Omitting the map preserves the
existing regression policy and replay fingerprints.

`min_planned_events` is required when drop allowances are configured and must be
2..180. Each listed choice must have at least that many planned fault windows in
the baseline and current campaign. Existing compatibility checks require identical
ordered seeds and repetition counts, so planned counts match. Too few events,
including an unplanned listed choice, fails validation before provisioning.
Declaring a sample minimum without any allowances is invalid. This is a minimum
count of scheduled fault windows, not TCP matches, requests, or a statistical
confidence guarantee. Increase the number of seeds or repetitions within the
existing run and workload caps when necessary, and create a compatible baseline.

The drop is calculated directly from event counts as
`100 * (baseline exercised - current exercised) / planned`, which avoids
subtracting two rounded display rates. Complete coverage loss and the absolute
minimum rate still fail independently; a generous drop tolerance cannot disable
those checks. A canceled or incomplete campaign still fails through its existing
execution checks.

Validation previews show per-choice allowances and the sample minimum. Terminal,
HTML, JSON and JUnit evidence show baseline and current rates, signed drop,
allowance and the drop check result. Configured zero allowances remain visible.
JSON choice evidence adds `drop_percentage_points`,
`max_drop_percentage_points` and `drop_status`; the regression summary adds
`min_planned_events`.

A failed tolerance check fails the root campaign and CI exit status even when
seed SLOs and the absolute rate floor pass. Version-10 aggregate replay pins both
the allowance map and sample minimum together with the existing baseline
fingerprint. Changing, removing or relaxing either setting invalidates replay.

## Offline campaign coverage trends

Render exercised-event rates across application versions without logging in or
provisioning workloads:

```sh
gregale test coverage report --manifest gregale-test.yaml --scenario checkout \
  --config coverage-trend.yaml --html coverage-trend.html
```

The configuration explicitly orders two to ten campaign roots. Report paths are
relative to this configuration file. Labels can identify application versions;
Gregale does not infer versions from report timestamps.

```yaml
reports:
  - from_report: reports/v1.json
    run_id: V1_CAMPAIGN_ROOT_ID
    label: v1.0
  - from_report: reports/v2.json
    run_id: V2_CAMPAIGN_ROOT_ID
    label: v1.1
  - from_report: reports/v3.json
    run_id: V3_CAMPAIGN_ROOT_ID
    label: v1.2
min_exercised_rate: 0.5
max_drop_percentage_points:
  0: 20
min_planned_events: 5
```

All points must have the same scenario, profile, workload, fault choices, ordered
seeds, and repetitions. Use the matching campaign manifest. Complete raw history
with clean cleanup is required; skipped, incomplete, overlapping, and inconsistent
history is rejected. Separate executions of the same seeds count independently.
Each report is fingerprinted, and each chart point links to its run ID, report
SHA256, counts, and findings. Labels are escaped when rendered.

Every point compares with the **first point**, so gradual drops stay visible.
Previously exercised choices losing all matches are marked as failures. Optional
minimum rates and per-choice drop allowances follow the campaign regression
rules, including equality passing, zero allowances, and minimum planned-event
counts. An unplanned choice has no rate or chart point. Rates measure exercised
fault events, not application SLO success or statistical confidence.

This command returns zero when it successfully renders a valid trend, even when
points show tolerance breaches. Invalid inputs or output errors return nonzero.
Use campaign regression gates for CI enforcement. The output cannot overwrite
an input report, manifest, or trend configuration, including through hard links.

## Offline recovery performance trends

Compare recovery behavior across application versions using compatible campaign
reports, without logging in or provisioning workloads:

```sh
gregale test recovery report --manifest gregale-test.yaml --scenario checkout \
  --config recovery-trend.yaml --html recovery-trend.html
```

Use the same ordered `reports` entries as coverage trends, with optional recovery
settings:

```yaml
reports:
  - from_report: reports/v1.json
    run_id: V1_CAMPAIGN_ROOT_ID
    label: v1.0
  - from_report: reports/v2.json
    run_id: V2_CAMPAIGN_ROOT_ID
    label: v1.1
recovery:
  min_samples: 10
  max_recovery_increase_percent: 20
  max_p95_increase_percent: 15
  max_error_rate_increase: 0.02
```

The command applies the coverage trend compatibility, raw-history, fingerprint,
input ordering, and overwrite protections. It creates three charts per fault
choice and configured recovery target: confirmed recovery time in milliseconds,
recovery-phase p95 latency in milliseconds, and recovery-phase error rate. Each
point shows the **maximum** across all planned events for that choice and target.
Phase p95 values are not combined into a pooled percentile. Aggregate recovery
and named endpoint recovery use their own metrics and confirmation evidence.

Configured tolerances compare each point with the **first point**. Recovery and
p95 tolerances are relative percentages from 0 to 1000; error-rate tolerance is
an absolute increase from 0 to 1 (`0.02` means two percentage points). Equality
passes, improvements pass, and explicit zero permits no increase. A zero baseline
permits no positive increase for relative tolerances. Omitted tolerances disable
that metric's comparison; omitted `recovery` settings default to one minimum
sample and no tolerance comparisons. If `recovery` is supplied, `min_samples`
is required and must be from 1 to Gregale's per-run request limit.

Every planned fault event must be exercised. Missing exercise invalidates that
choice's measurements, rather than silently selecting only exercised events.
Unconfirmed recovery, including failed stability observation, produces a recovery
time gap. Missing or inconsistent sample counts and rates produce metric gaps.
Each recovery phase or endpoint must meet `min_samples`; p95 also requires that
many latency samples. Missing evidence remains a visible failure finding even
without configured tolerances. Unplanned choices have no chart point. These
charts describe reported observations and do not establish statistical confidence.

Chart points link to run IDs, report SHA256 fingerprints, findings, and leaf-run
recovery phases. Rendering a valid report returns zero even when it contains
regressions; malformed history and output errors return nonzero. Use execution
regression gates when CI must fail on a regression. Recovery settings are accepted
by `recovery-trend`; `coverage-trend` rejects them.

## Campaign recovery regression gates for CI

Configure `resilience.campaign_coverage.recovery_regression` to fail campaign
execution when recovery deteriorates against a saved campaign baseline:

```yaml
resilience:
  runs: 1
  min_pass_rate: 1
  campaign_coverage:
    step: load
    seeds: [42, 43, 44]
    max_runs: 3
    max_workload_minutes: 12
    recovery_regression:
      from_report: reports/recovery-baseline.json
      run_id: BASELINE_CAMPAIGN_ROOT_ID
      checks:
        - choice: 0
          limits:
            min_samples: 5
            max_recovery_increase_percent: 20
            max_p95_increase_percent: 15
            max_error_rate_increase: 0.02
        - choice: 1
          request: checkout
          limits:
            min_samples: 5
            max_recovery_increase_percent: 0
```

Choice indices are zero-based. Omit `request` for aggregate recovery, or name an
endpoint with a configured `step_recovery` assertion. Configure one to 32 unique
choice/target checks, each with at least one tolerance and a required
`min_samples` from 1 to Gregale's per-run request limit. Report paths are relative
to the manifest. Baselines must match the scenario, profile, workload, fault
choices, ordered seeds, and repetitions. Baseline history is recomputed and
validated before provisioning, and cannot be overwritten by report outputs.

For every selected choice/target, the baseline must exercise every planned fault
event and provide confirmed recovery (including configured stability), valid
recovery-phase p95 samples, and consistent error-rate samples. Every event must
meet its check's sample minimum. Unplanned choices and unusable baselines are
rejected before execution. Endpoint checks use their own confirmation and
metrics; aggregate metrics cannot replace missing endpoint evidence.

Execution uses the same worst-observed metrics as recovery trends: maximum
confirmed recovery time, maximum recovery-phase p95, and maximum recovery-phase
error rate across all planned events for each selected choice/target. It does
not pool p95 values. Recovery and p95 tolerances allow relative increases from
0 to 1000 percent; error-rate tolerance allows an absolute increase from 0 to 1.
Equality and improvements pass; explicit zero permits no increase. Omitted
metric tolerances disable that metric's increase comparison. Complete confirmed
recovery and valid samples for all three metrics are still required for selected
targets. Missing exercise, confirmation, samples, or complete campaign history
fails the gate instead of being treated as an improvement.

A failed gate makes the campaign root fail and returns a nonzero test exit code,
even when every seed group passes its load SLO. Existing SLO, coverage, cleanup,
and cancellation failures remain independent. JSON, JUnit, terminal, and HTML
reports include baseline identity, SHA256, limits, baseline/current measurements,
findings, and affected leaf-run recovery phases. `--validate` previews the pinned
baseline and checks without provisioning.

Failed aggregate replay retains all seeds and repetitions and pins the complete
gate policy, baseline fingerprint, and validated baseline measurements. Changing
or removing the gate, its limits, sample minima, or baseline report bytes requires
fresh validation and cannot silently change a saved replay. Isolated leaf replay
continues to replay one seed; aggregate gates are evaluated by the aggregate run.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Run seeded fault campaigns](scenario-tests-campaigns.md)
- [Compare recovery across runs, sweeps and repeated outages](scenario-tests-degradation.md)
- [Run named suites in CI](scenario-tests-suites.md)
- [Beta notes](scenario-tests.md#beta-notes)
