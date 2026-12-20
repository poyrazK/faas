# Run seeded fault campaigns

Sample a reproducible sequence of TCP outages from a seed, run several seeds,
require each fault choice to be exercised, and let Gregale pick seeds that close
coverage gaps.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Seeded fault campaigns

Use `load.fault_campaign` on a staged load step to sample a reproducible sequence
of TCP outages for one dependency. The healthy/fault/recovery template runs its
healthy baseline once, then repeats a sampled fault followed by the template's
recovery phase. Existing aggregate and endpoint SLOs, recovery, stability, and
fault-match budgets remain active for every phase.

```yaml
load:
  vus: 5
  duration: 3s                 # duration of the single-cycle template
  thresholds:
    error_rate: 1              # allow expected failures during outages
  fault_campaign:
    seed: 42                   # required; explicit zero is also valid
    count: 5                   # 2..9 outages in one isolated run
    max_duration: 30s          # required cap, including baseline and recoveries
    choices:                   # 2..16 bounded alternatives
      - duration: 1s
        rule: {to: cache, port: 6379, kind: tcp_latency, percent: 100, latency: 200ms, min_matches: 1}
      - duration: 2s
        rule: {to: cache, port: 6379, kind: tcp_timeout, percent: 100, min_matches: 1}
      - duration: 1s
        rule: {to: cache, port: 6379, kind: tcp_reset, percent: 100, min_matches: 1}
  chaos_schedule:
    - name: healthy
      duration: 1s
    - name: fault
      duration: 1s
      rules:
        - {to: cache, port: 6379, kind: tcp_latency, percent: 100, latency: 200ms, min_matches: 1}
    - name: recovery
      duration: 1s
      recovery:
        within: 500ms
        sustain: 200ms
        window: 200ms
        thresholds: {error_rate: 0, min_samples: 1}
```

All alternatives must use the template's same `from`, `to`, and TCP port. Supported
kinds are `tcp_latency`, `tcp_bandwidth`, `tcp_timeout`, `tcp_reset`,
`tcp_connect_timeout`, and `tcp_connect_refused`. Each choice must pass the usual
fault validation, even if it is not selected. Fault durations and `max_duration`
use whole milliseconds between 1s and 5m. A generated schedule exceeding the cap
is rejected before execution; it is never truncated. Existing scenario timeout,
request, and workload limits still apply. Campaigns require a fixed-duration
three-phase template with one fault rule and recovery assertions, and cannot be
combined with `outage_cycles` on that load step.

`splitmix64-v1` draws a choice with replacement for each outage, followed by a
separate rule seed for its percentage-based fault decisions. Choices can repeat;
a campaign does not guarantee coverage of every alternative. The generator
replaces any seed on the selected choice rule. The same campaign input recreates
the same ordered faults, durations, and rule seeds. This reproduces the fault
schedule; application timing and responses can still vary across runs.

The outage-cycle summary reports completion and the first failed or incomplete
cycle. Its `campaign` evidence includes the seed, algorithm, and complete planned
schedule, including each rule's severity and seed. JSON and JUnit retain this
schedule; terminal and HTML reports identify the campaign, and HTML lists its
phases. Replay regenerates the schedule from the source manifest and pins both
campaign inputs and the expanded schedule through the configuration fingerprint.
Changing the seed, choices, count, cap, or recovery assertions rejects replay.

To minimize the history leading to a failed later recovery, use the existing
`gregale test minimize --mode rules --assertion load/recovery-cycle-3` flow. For
campaigns it tries removing earlier fault events, retaining the fault immediately
before the selected recovery and all phase timing and assertions. Removed events
become fault-free windows, so replay preserves the original timeline without
redrawing the campaign. Candidates must satisfy validation and reproduce the
selected failure twice; cleanup failures, cancellation, or missing evidence stay
inconclusive. A completed search establishes constrained single-removal
minimality, rather than a globally shortest sequence. Existing duration and
severity minimization can reduce the retained triggering fault, using the same
run and workload-minute limits.

## Campaign coverage across multiple seeds

Add `resilience.campaign_coverage` to run an explicit seed list against an existing
staged `load.fault_campaign`. Each seed runs in its own isolated deployment. The
campaign's fault choices, recovery assertions, and workload stay fixed; the seed
changes the ordered fault choices, durations, and rule seeds.

```yaml
# Scenario-level settings, alongside the existing staged steps and services:
timeout: 1m
resilience:
  runs: 1                     # isolated runs per seed; 1..20 for coverage
  min_pass_rate: 1             # every run must pass for each seed
  campaign_coverage:
    step: load                # staged load step declaring fault_campaign
    seeds: [42, 43, 44]        # 2..10 distinct uint64 seeds; zero is valid
    max_runs: 3               # 2..20, covering seeds × runs × profiles × repeat
    max_workload_minutes: 12  # e.g. app + 3 services, 3 runs, 1-minute timeout
```

Run this example with `--profile cold --repeat 1`; its three-run cap would reject
`--profile all`. Both caps cover the selected scenario's profiles and outer
attempts in the command, including when it is a suite member. Workload-minute
estimates use the scenario timeout and app plus service count, rather than only
load duration. A command-level `--max-workload-minutes` can impose an additional
limit, including a combined suite budget. Validation checks every selected seed's
expanded schedule and campaign duration cap before any deployment. Coverage
cannot be combined with `fault_matrix` or `fault_sweep` on the same scenario.
The load's original `fault_campaign.seed` remains required as its template seed;
coverage executes the seeds in the explicit list, in declaration order.

Ordinary assertion failures do not stop later seeds. Cancellation and cleanup
failures stop further execution and mark remaining runs or seeds skipped. Each
seed must independently meet `resilience.min_pass_rate`; successful seeds do not
compensate for a failing seed. With `runs: 2` and `min_pass_rate: 0.5`, a seed can
pass despite one failed run, and that run's failure is still shown in the summary.
Use `min_pass_rate: 1` to require all runs to pass.

The fault-matrix report's `campaign_coverage` summary shows per-choice and
per-seed results in JSON, JUnit, terminal, and HTML output. Choices use zero-based
indices from the source list, so even duplicate alternatives remain distinct.
Coverage counts fault events across the planned isolated runs:

- `planned`: events selected by the deterministic schedules, including skipped
  runs and phases that were never reached.
- `installed`: observed fault windows with start/end timestamps, the expected
  cycle identity, and one installed rule matching the exact generated rule.
- `exercised`: installed events with a positive match count for that same rule.

An installed fault with no traffic matches does not count as exercised. Missing
or mismatched evidence and skipped runs contribute no observed coverage. A failed
or subsequently cancelled run can retain coverage from fault windows already
observed and closed. These counts describe which choices ran against traffic;
they are not a coverage percentage of all possible fault orders and do not imply
that every choice must be exercised for the scenario to pass unless coverage
requirements are declared.

Each seed row includes pass/fail/skip counts and isolated run IDs. Failed runs
show the first failed or incomplete outage cycle and recorded aggregate or
endpoint recovery failures. Full cycle evidence and generated schedules remain
in the nested run receipts.

Replay a failed leaf run with the existing `gregale test replay --from REPORT.json
--run-id RUN_ID --manifest MANIFEST.yaml` command. Replay selects the named
`campaign-seed-N` case, reproduces its exact schedule, and runs that seed once.
Removing that seed or changing the selected campaign configuration rejects
replay. Other seeds' membership, order, and run policy do not affect the isolated
replay fingerprint. Existing minimization modes work on that leaf run; sequence
minimization retains the seed case identity and does not redraw removed faults.


## Requiring fault-choice coverage

Set `resilience.campaign_coverage.min_exercised` to require a minimum number of
exercised fault events for specific choices. Keys are zero-based indices in the
load's `fault_campaign.choices` list; values are positive integer event counts.

```yaml
resilience:
  runs: 1
  min_pass_rate: 1
  campaign_coverage:
    step: load
    seeds: [42, 43, 44]
    max_runs: 3
    max_workload_minutes: 12
    min_exercised:
      0: 2   # choice 0 must match traffic in at least two fault windows
      1: 2   # choice 1 must also match traffic in at least two fault windows
```

A coverage requirement applies to the complete seed batch for one lifecycle
profile and one outer attempt. It combines that batch's seeds and repeated runs;
another profile or outer attempt cannot compensate for missing coverage. A choice
counts once per isolated run's fault window when the expected rule was installed
and its match evidence confirms traffic. Multiple traffic matches in one window
still count as one event. Missing, mismatched, duplicated, or skipped event
records cannot satisfy a target. Counts can include closed fault windows from a
run whose later SLO or cleanup failed; those failures still fail the scenario
independently.

Equality passes. Choices without an entry remain optional. An installed rule with
zero matches, or a required choice never selected by the seed schedules, fails
its requirement. The campaign fails when any declared target is missed, even if
every seed passes its SLO policy or `min_pass_rate` tolerates individual failures.
The command returns a failing exit status for CI. Requirements do not add runs
or redraw schedules, and existing run and workload caps remain in force.

Validation rejects unknown or negative choice indices, nonpositive minima, and
minima greater than the batch's total fault slots (`count × seeds × runs`). A
minimum can exceed the number of times a particular choice was actually selected;
that produces an explicit coverage failure after execution so the report shows
which targets were missed. Omit `min_exercised`, or use an empty mapping, to retain
count-only coverage and existing replay fingerprints.

Each configured choice records `min_exercised` and `requirement_status` beside
its planned, installed, and exercised counts. The batch adds
`requirements_status` and `requirements_error`. Terminal, HTML, JSON, and JUnit
reports identify every missed choice and its actual and required event counts.
Seed pass/fail counts continue to describe SLO results, so a batch can show all
seeds passed while its coverage requirement and overall status are failed.
Existing SLO, cancellation, and cleanup errors remain in the report.

A failed batch with requirements gets its own campaign run ID and replay manifest
version 10 (`campaign_coverage: true`). Select that campaign ID with the existing
`gregale test replay` command to rerun the whole seed batch once for its original
profile. The replay fingerprints the complete campaign configuration, including
seed order, repeated runs, SLO policy, coverage targets, and resource limits.
Changing or removing a target, altering seeds or run policy, or supplying partial
fault edits rejects this replay. The batch replay descriptor is kept separate
from each isolated run's descriptor.

Failed leaf run IDs remain available for isolated SLO replay and minimization.
Their fingerprints and generated campaign evidence retain the inherited coverage
requirements, so changing the targets also rejects leaf replay. An isolated leaf
replay runs that seed once and does not reevaluate the aggregate coverage gate;
use the campaign ID to reproduce a coverage failure. Existing replay versions
1–9 remain supported for isolated configurations.

## Automatic seed selection for campaign coverage

Replace an explicit `seeds` list with a bounded `seed_search` to select reproducible
campaigns that meet planned choice targets:

```yaml
resilience:
  runs: 1
  min_pass_rate: 1
  campaign_coverage:
    step: load
    seed_search:
      start_seed: 42
      max_candidates: 100
      max_seeds: 4
    min_exercised:
      0: 2
      1: 2
    max_runs: 4
    max_workload_minutes: 16
```

Keep the staged `load.fault_campaign` template and its explicit template seed as
in the examples above. `seed_search` and explicit `seeds` are mutually exclusive;
search requires nonempty `min_exercised`. Candidates are consecutive unsigned
64-bit seeds beginning at `start_seed`. The range must not overflow.
`max_candidates` is 2..10000; `max_seeds` is 2..10. `max_runs` must cover
`max_seeds * runs`, and the existing workload cap applies to the selected batch
across profiles and attempts.

Selection uses the existing SplitMix64 campaign generator. It keeps the first two
valid candidates, then candidates that add coverage for a still unmet target.
Invalid schedules are skipped. Repeated runs contribute to planned event counts.
The search stops when all targets have enough planned events and at least two
seeds are selected. If the candidate or seed limit is reached first, validation
fails before provisioning. This bounded greedy search does not guarantee the
smallest seed list or that another combination within the range would fail.

Run `gregale test --validate --scenario NAME` to preview the selected seeds,
number of candidates examined, and planned event counts by zero-based choice
index. JSON validation includes `campaign_seed_selection`. Execution reports
include the same preview under `fault_matrix.campaign_coverage.seed_selection`,
with terminal and HTML summaries. Planned coverage does not prove traffic matched
any fault: the existing installed/exercised evidence and `min_exercised` gate
still determine the outcome.

Aggregate version-10 replay pins the search configuration, selected seeds and
planned counts along with the rest of the campaign policy. Replay deterministically
recreates the same selection and rejects changed search settings. Isolated seed
replay continues to pin that seed's exact schedule and coverage requirements.

## Selecting additional seeds from a previous campaign report

Add `from_report` and an explicit root `run_id` to `seed_search` to target gaps
observed in one prior campaign batch:

```yaml
resilience:
  runs: 1
  min_pass_rate: 1
  campaign_coverage:
    step: load
    seed_search:
      start_seed: 42
      max_candidates: 100
      max_seeds: 4
      from_report: reports/previous-campaign.json
      run_id: "ROOT_RUN_ID_FROM_PREVIOUS_REPORT"
    min_exercised:
      0: 2
      1: 2
    max_runs: 4
    max_workload_minutes: 16
```

The report path is relative to the manifest directory. Use a JSON report from
`--report` and select a campaign root run ID, rather than an isolated seed run.
Run `gregale test --scenario NAME --validate` to preview prior observed event
counts, remaining targets, excluded prior seeds, and selected additional seeds.
When executing, choose the same profile as the prior run, for example
`--profile cold`. A guided batch applies to that one profile; `--profile all`
is rejected. Suite members must also use the matching profile.

Gregale recomputes observed coverage from the root's complete, uniquely identified
leaf history. The prior load steps, TCP ports and timeout must match the current
seed-specific workload fingerprint; any present leaf replay descriptor must also
match the current configuration. Choices, durations, rules, seed identity and
summary counts are checked. Older passing leaves without replay descriptors can
be used when their group workload fingerprint and seed metadata match. New
campaign reports preserve replay descriptors for passing seed leaves too.
Reports with skipped or missing leaves, duplicate identities, cleanup failures,
changed workloads or inconsistent summaries are rejected before provisioning.
An ordinary SLO failure or a coverage-gate failure may still supply useful
observed coverage if all leaves completed and cleanup succeeded.

For each requested choice, the new batch must exercise
`max(0, requested minimum - prior observed events)` fault windows. Previously
satisfied choices are optional in the new batch. Original targets and prior
counts remain visible in guidance metadata; the new batch's installed/exercised
counts describe only its own runs. This uses one selected prior batch and does
not recursively add observations from earlier reports referenced by that batch.
If every target is already satisfied, validation reports that no additional
coverage is needed and does not provision workloads.

Seeds from the selected prior batch are excluded. Excluded seeds still consume
candidate attempts, so the search remains bounded. Existing candidate, seed,
run and workload limits apply to the additional batch; insufficient search space
or capacity fails validation. Planned coverage still does not guarantee that
traffic reaches the selected dependency faults.

Terminal, JSON, HTML and JUnit evidence retain the guidance run ID, report SHA256,
prior observed counts, original targets and remaining targets. Aggregate replay
pins this guidance and the deterministic selection, and requires the original
report with identical bytes. Changing or removing the report invalidates replay.
New report outputs cannot overwrite the guidance file, including through a
hard-link alias.

## Cumulative coverage across campaign batches

Use `seed_search.reports` to select 2..10 compatible prior campaign roots and
close remaining coverage gaps across their combined observed events:

```yaml
resilience:
  runs: 1
  min_pass_rate: 1
  campaign_coverage:
    step: load
    seed_search:
      start_seed: 42
      max_candidates: 200
      max_seeds: 4
      reports:
        - from_report: reports/batch-1.json
          run_id: "FIRST_ROOT_RUN_ID"
        - from_report: reports/batch-2.json
          run_id: "SECOND_ROOT_RUN_ID"
    min_exercised:
      0: 6
      1: 4
    max_runs: 4
    max_workload_minutes: 16
```

Each report path is relative to the manifest directory. The existing single-batch
`from_report` / `run_id` form remains supported; do not combine it with `reports`.
An empty or one-element `reports` list is rejected. You may select distinct root
run IDs from the same JSON file.

Every selected batch must have the same scenario and profile, compatible
seed-specific workloads, complete leaf history and clean cleanup, using the
same evidence checks as single-report guidance. Root and leaf run IDs must be
unique across all selected batches. Repeating a root, including a copied report
under another filename, or overlapping leaf identities fails validation before
provisioning. Separate real executions of the same seed with distinct run IDs
are independent observations and can contribute coverage.

Coverage is recomputed from each selected batch's own leaves and summed by choice.
Nested guidance metadata never contributes additional events. To include earlier
batches, list their roots explicitly. The next batch must exercise
`max(0, requested minimum - cumulative observed events)` windows for each choice.
Its installed and exercised counts still describe only that new batch; prior
observations do not replace its traffic-match gate. If all targets are already
met, validation stops without provisioning.

Previously tried seeds are excluded using a sorted, unique union from every
selected batch. Excluded candidates still consume search attempts. The existing
candidate, seed, run and workload limits bound the follow-up batch. Execute with
the shared profile, such as `--profile cold`; mixed profiles and `--profile all`
are rejected.

`gregale test --scenario NAME --validate` previews cumulative coverage, remaining
targets and each contributing batch's run ID, observed counts, seeds and report
SHA256. JSON validation and execution evidence include these records in
`seed_selection.guidance.contributions`. Terminal, HTML and JUnit reports retain
the same provenance, showing which batch exercised each fault choice.

Aggregate version-10 replay pins the ordered input list, every report fingerprint,
combined observations, remaining targets and selected seeds. Keep every original
report with identical bytes; changing, removing or reordering an input invalidates
aggregate replay. Output reports cannot overwrite any contributing input,
including hard-link aliases.

## TCP faults in declaration order

Use `load.fault_campaign.order: declared` to execute every choice exactly once
in the order listed. Set `count` to the number of choices (2–9); retain an explicit
`seed` and `max_duration`. Omitting `order` keeps seeded choice selection. All
choices target the same source, dependency and declared TCP port.

The [TCP campaign example](../examples/scenario-checkout/gregale-tcp-campaign-test.yaml)
runs latency, bandwidth, timeout and reset in sequence. Its three-phase template
expands into a 26-second campaign: two seconds of baseline, then four cycles of
two-second faults and four-second recovery windows. Each fault applies a reusable
connection-attempt limit and healthy-route budget; each recovery requires the
named dependency probe to recover within one second and remain healthy for one
second. The 16 KiB echo fixture makes a 1 KiB/s bandwidth restriction exceed the
probe's 250 ms deadline.

```sh
gregale test --manifest examples/scenario-checkout/gregale-tcp-campaign-test.yaml \
  --suite tcp-campaign --validate
gregale test --manifest examples/scenario-checkout/gregale-tcp-campaign-test.yaml \
  --suite tcp-campaign --report results.json --junit results.xml --html results.html
```

Reports include `declared-splitmix64-v1`, the expanded schedule, per-cycle
`fault_kind`, connection ratios, health budgets, recovery verdicts, and the first
failed cycle. A connection-budget failure identifies its phase and cause. Missing
gateway attempt counters fail the test. JSON and JUnit preserve measured evidence;
HTML and terminal output show each fault alongside its cycle verdict. Replay binds
the declared order and effective assertions and retains minimized schedules.

These connection limits are phase-wide ratios. Use the same template with your
application and database, Redis or another declared TCP service; the echo fixture
does not certify any database protocol or client library. The platform performs
normal isolated workload cleanup and records its result.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Gate CI on campaign coverage and recovery](scenario-tests-campaign-gates.md)
- [Limit retries and connection attempts](scenario-tests-retry-limits.md)
- [Compare recovery across runs, sweeps and repeated outages](scenario-tests-degradation.md)
- [Beta notes](scenario-tests.md#beta-notes)
