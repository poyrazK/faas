# Diagnose and minimize a recovery failure

When a real-VM run misses a recovery assertion, read the diagnostic bundle,
replay the failed run, and let `gregale test minimize` shrink the fault until
you have the smallest case that still fails.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Automatic recovery failure diagnostics

When a real-VM run misses an aggregate or endpoint recovery assertion, Gregale automatically collects a diagnostic bundle **before destroying the isolated workloads**. No extra YAML is required. Failed assertions reference the bundle by `diagnostics_ref`; HTML reports link directly to it. JSON and JUnit retain the same bundle, and terminal output lists its identifier, workload excerpts, and collection errors.

The bundle identifies the staged step, recovery phase, and endpoint, with request/failure counts and p95 latency for that recovery phase. It includes bounded fault-match evidence from the preceding phase. Log timestamps are restricted to a window around recovery deadlines (five seconds before and after, capped at the phase finish and collection time); multiple failed assertions share a bundle spanning their windows. The metrics summarize requests started in the recovery phase, rather than individual rolling-window requests.

Application logs are fetched as a finite page with follow disabled. Collection shares the existing 15-second diagnostic deadline, allows at most two seconds per workload, and visits at most eight workloads. Each page is limited to 64 KiB of input and 20 excerpts, with 1 KiB per log line and 16 KiB of serialized excerpts per workload. The complete bundle is limited to 256 KiB; truncation, missing retained log history, and unavailable telemetry are reported explicitly. Only retained logs within the requested window can be captured; collection does not enable debug telemetry or log retention.

Known operator, run, fixture, consumer, configured app-secret, and credential-header values are redacted. Credential- or request-body-labelled log lines and opaque credential-like values are redacted; request headers, bodies, and raw API error responses are excluded from the bundle. Redaction is best effort for arbitrary application-written logs, so applications should avoid logging secrets. Platform request metadata remains bounded, strips query strings, and excludes wake-trigger payloads.

Diagnostic failures never replace the original test error, alter pass/fail status, or prevent the normal cleanup path. Healthy recovery assertions do not trigger log collection. Every repeated resilience run collects its own evidence; the bundle stays with that run's receipt.

## Replaying a failed isolated run

New real-VM failures include a versioned `replay` manifest in their JSON receipt.
It identifies the scenario, lifecycle profile, matrix case, and SHA-256 of the
effective configuration, including load streams, fault schedule, and recovery
budgets. It stores no configuration or resolved credential values. Save the
original run with `--report failed.json`, then select the failed leaf's `run_id`
from the report (matrix cases contain resilience `history` entries):

```sh
gregale test replay --from failed.json --run-id RUN_ID --manifest gregale-test.yaml --validate
gregale test replay --from failed.json --run-id RUN_ID --manifest gregale-test.yaml --report replay.json --html replay.html
```

Replay verifies the original manifest's effective configuration before platform
access, selects the original fault-matrix variant, and executes exactly one run
in a fresh isolated environment. Secrets are resolved again by the normal runner;
repetitions, matrix expansion, and historical regression comparisons are omitted.
The replay receipt links to the original through `replay_of`. Normal cleanup and
failure diagnostics still apply. Input reports and manifests cannot be overwritten
by report outputs. Reports from before replay support cannot be replayed.

This reproduces the declared configuration, not timing or external state. Keep
application and service sources at the original revision: source contents,
dependency versions, generated credentials, and platform state are not pinned by this
manifest. Changed literal configuration (including literal secrets) is rejected;
generated `${run.secret}` values, consumer keys, and resource references are recreated at replay time.
Replay is currently available for failed real-VM leaf runs, not local/simulated
runs or group-only regression failures.

## Minimizing a recovery failure's fault rules

`gregale test minimize` searches for fewer fault rules that repeatedly fail one
selected recovery assertion. It accepts an original failed real-VM leaf run saved
with replay support, including a selected fault-matrix case. Select aggregate
recovery as `STEP/PHASE`, or a named endpoint as `STEP/PHASE/REQUEST`. The immediately
preceding fault phase must contain 2–20 rules. Only that phase's rules are reduced;
load streams, timing, thresholds, other phases, and application configuration stay
as declared.

```sh
gregale test minimize --from failed.json --run-id RUN_ID \
  --manifest gregale-test.yaml --assertion load/recovery/checkout \
  --max-runs 10 --max-workload-minutes 180 --validate

gregale test minimize --from failed.json --run-id RUN_ID \
  --manifest gregale-test.yaml --assertion load/recovery/checkout \
  --max-runs 10 --max-workload-minutes 180 \
  --report minimized.json --html minimized.html
```

The original configuration must fail the selected assertion in two fresh isolated
runs before reduction starts. Each candidate removes one rule and runs twice. Two
matching failures accept the removal; two passing runs retain the rule. The search
restarts after an accepted removal so earlier retained rules can be reconsidered.
Every run uses the normal provisioning, cleanup, and failure diagnostics paths.

The selected failure must have completed recovery windows and evidence that the
preceding fault matched traffic. Interrupted loads, unavailable evidence, unrelated
failures, mixed outcomes, or a cleanup failure stop the search as `inconclusive`.
A cleanup failure prevents further runs. `--max-runs` includes all confirmations
and is capped at 20. A positive `--max-workload-minutes` is mandatory; it reserves
the normal timeout-based workload estimate before each two-run candidate. If a
complete pair does not fit either remaining budget, the search stops without
starting that pair. These are estimated workload-minutes, not a billing guarantee.

Completed searches report `minimized` or `unchanged` and exit zero. Inconclusive
searches exit nonzero and preserve the last confirmed result, if one exists. This
is a diagnostic command: expected assertion failures in its trials do not make a
completed search fail. `--report` is required for execution; JUnit and HTML outputs
are optional. Reports include the target, original/remaining rule counts, budgets,
all trial receipts, removal indices, and a `best_run_id` for the confirmed replay.

```sh
gregale test replay --from minimized.json --run-id BEST_RUN_ID \
  --manifest gregale-test.yaml --validate

gregale test replay --from minimized.json --run-id BEST_RUN_ID \
  --manifest gregale-test.yaml --report reduced-replay.json
```

Reduced replay manifests use version 2. They reference removed rules by step,
phase, and zero-based index in the original rule list, and verify both the original
and reduced configuration hashes. They contain no rule bodies or secret values.
Use the original manifest; even changes to removed rules are rejected. Older
Gregale versions reject these manifests. A failure from an already reduced replay
cannot be used for another rule-removal search; severity and recovery modes accept reduced replays.

The result is minimal under valid individual removals within the selected phase,
with at least one rule retained. Removing the last rule would change schedule and
recovery semantics, so it is excluded. Invalid candidates are recorded without
provisioning. The result does not establish the globally smallest combination or
prove fault causality; two confirmations cannot eliminate all nondeterminism.
Application sources and external state have the same limits as failure replay.

## Minimizing HTTP or TCP latency

Use `--mode latency` to reduce one `latency` or `tcp_latency` rule in the fault
phase immediately before the selected recovery assertion. That phase may contain
1–20 rules. `--rule-index` is required and refers to the zero-based index in the
original manifest, including when earlier minimization removed other rules.
Other fault settings, rules, load, and recovery budgets are preserved.

```sh
gregale test minimize --from minimized.json --run-id BEST_RUN_ID \
  --manifest gregale-test.yaml --assertion load/recovery/checkout \
  --mode latency --rule-index 1 --resolution 1ms \
  --max-runs 20 --max-workload-minutes 180 --report latency.json --html latency.html
```

The search confirms the starting failure twice, tries 1ms twice, then bisects the
passing/failing interval until its width is at most `--resolution` (default 25ms).
Latency and resolution must be whole milliseconds between 1ms and 30s. Every run
must show that the selected rule matched traffic. The existing confirmation,
cleanup, interruption, and budget limits apply. Mixed outcomes or budget exhaustion
produce `inconclusive`, preserving the best confirmed replay.

Reports include starting and mildest confirmed tested latency, any tested passing
lower bound, resolution, and all candidate receipts. This search assumes latency
severity is useful to bisect; it does not establish monotonic behavior, a global
minimum, or that every smaller latency is safe. Replay manifests with latency
changes and optional removals use version 3; inherited bandwidth changes require
version 4, version 5 when percentage changes are inherited, or version 6 when
recovery deadline changes are inherited. They retain original rule indices and verify both original and reduced
configuration hashes. A replay supports at most
20 latency overrides; replacing an existing override uses no additional slot.
Use the original manifest and `best_run_id` with `gregale test replay`; older binaries reject version 3.

## Minimizing TCP bandwidth restrictions

Use `--mode bandwidth` to increase the allowed rate of one `tcp_bandwidth` rule
until the selected recovery failure no longer reproduces. Select its zero-based
index in the original manifest with `--rule-index`, including after earlier rule
removals. The immediately preceding fault phase may contain 1–20 rules. Other
rules, direction, traffic percentage, timing, load, and recovery budgets remain
unchanged; inherited latency and bandwidth reductions are preserved.

```sh
gregale test minimize --from failed.json --run-id RUN_ID \
  --manifest gregale-test.yaml --assertion load/recovery/checkout \
  --mode bandwidth --rule-index 1 --max-rate-kib-per-second 1024 \
  --rate-resolution-kib-per-second 16 \
  --max-runs 20 --max-workload-minutes 180 \
  --report bandwidth.json --html bandwidth.html
```

`--max-rate-kib-per-second` is required, must exceed the starting rate, and is
bounded at 1,000,000 KiB/s. `--rate-resolution-kib-per-second` defaults to 1 and
must be between 1 and 1,000,000. These are integer KiB/s (1 KiB = 1024 bytes);
`--resolution` applies only to latency mode. Add `--validate` instead of report
outputs to check configuration and budgets without credentials or provisioning.

The starting failure is confirmed twice. The search then tests the ceiling twice;
if it still fails, that is the highest confirmed tested rate within the requested
range. If it passes, the search bisects the failing/passing interval until its width
is at most the rate resolution. Each candidate requires two agreeing runs and
positive match evidence for the selected rule. The existing run and workload-minute
budgets include all confirmations. Flaky results, unrelated failures, unavailable
evidence, cancellation, cleanup failure, or exhausted budgets produce
`inconclusive` and preserve the best confirmed replay; cleanup failure prevents
further runs.

JSON, HTML, JUnit, and terminal reports include the highest confirmed tested rate,
starting rate, ceiling, resolution, and any tested passing upper bound. This is
bounded tested evidence; the search does not prove monotonic behavior, a global
boundary, or that every higher bandwidth is safe. Replay manifests containing
bandwidth changes use version 4, version 5 when percentage changes are inherited,
or version 6 when recovery deadline changes are inherited, and verify original and reduced hashes. Each
replay supports up to 20 bandwidth overrides alongside up to 20 latency overrides;
replacing an existing override consumes no extra slot. Use the original manifest
and `best_run_id` with `gregale test replay`; older binaries reject version 4.

## Minimizing a fault's selection percentage

Use `--mode percent` to lower one selected fault rule's configured percentage,
while preserving its kind, seed, severity, direction, load, and recovery budgets.
Select the zero-based index in the original manifest with `--rule-index`; for a
fault-matrix failure, use the selected case's rule order. Earlier rule removals and latency, bandwidth, or percentage reductions are preserved.
The immediately preceding fault phase may contain 1–20 rules. All supported HTTP,
TCP, and DNS fault kinds can use percentage minimization.

```sh
gregale test minimize --from failed.json --run-id RUN_ID \
  --manifest gregale-test.yaml --assertion load/recovery/checkout \
  --mode percent --rule-index 1 --percent-resolution 1 \
  --max-runs 20 --max-workload-minutes 180 \
  --report percent.json --html percent.html
```

`--percent-resolution` defaults to 1 and must be an integer from 1 to 100
percentage points. The search confirms the starting failure twice, tests 1% twice,
and then bisects a passing/failing interval until its width is at most the chosen
resolution. A starting rule already at 1% needs only the two confirmations and
reports `unchanged`. Zero percent is excluded because disabling the rule changes
fault participation. Only percentage-specific flags apply in this mode; latency
and bandwidth resolution flags are rejected. Use `--validate` instead of report
outputs for offline validation without provisioning.

Each candidate must complete two agreeing runs and show positive match evidence
for the selected rule. A candidate that matches no events is `inconclusive`, not
evidence that the application tolerates that percentage. The existing run and
workload-minute budgets reserve complete pairs and include the starting
confirmations. Mixed outcomes, unrelated failures, missing evidence, cancellation,
cleanup failure, or exhausted budgets stop the search as `inconclusive`, retaining
the last confirmed result. Cleanup failure prevents further runs.

Reports show starting and mildest confirmed tested percentage, resolution in
percentage points, any tested passing lower bound, and all trial receipts. The
configured percentage governs eligible HTTP requests, TCP connections or connection
attempts, or DNS queries according to the fault kind. It is not a measured fraction
of bytes or all application traffic; finite samples, pooling, and caching affect
observed matches. The selected seed is preserved, but fresh runs can still differ.
The result does not prove monotonic behavior, a global minimum, fault causality, or
that every smaller percentage is safe.

Replay manifests containing percentage changes use version 5, or version 6 when
recovery deadline changes are inherited. They retain original rule indices and other
reductions, and verify original and reduced configuration
hashes. Each replay supports up to 20 percentage overrides in addition to the
existing latency and bandwidth limits; replacing an override consumes no extra
slot. Use the original manifest and `best_run_id` with `gregale test replay`.
Older binaries reject version 5.

## Finding a passing recovery deadline

Use `--mode recovery` to find the shortest confirmed tested deadline for one
selected recovery assertion after a reproducible real-VM failure. Select aggregate
recovery with `STEP/PHASE`, or a named endpoint with `STEP/PHASE/REQUEST`. The
immediately preceding fault phase may contain 1–20 rules. All fault settings,
load, phase durations, sustain time, observation window, relative baselines,
thresholds, and other recovery assertions remain fixed. Earlier reductions are
preserved. This mode does not require `--rule-index`.

```sh
gregale test minimize --from failed.json --run-id RUN_ID \
  --manifest gregale-test.yaml --assertion load/recovery/checkout \
  --mode recovery --max-recovery-within 10s --recovery-resolution 100ms \
  --max-runs 20 --max-workload-minutes 180 \
  --report deadline.json --html deadline.html
```

`--max-recovery-within` is required and must exceed the starting failed deadline.
It must be whole milliseconds from 100ms to 5m, and the deadline plus existing
sustain time must fit inside the existing recovery phase. Gregale rejects ceilings
that would require longer load or phase durations. `--recovery-resolution` defaults
to 25ms and must be whole milliseconds from 1ms to 5m. Severity-specific flags are
rejected in this mode. Use `--validate` instead of report outputs to check selection
and budgets offline.

The starting deadline must fail in two fresh runs. Gregale then tests the ceiling
in two runs. If it passes twice, the search bisects the failing/passing interval
until its width is at most the resolution, keeping the shortest deadline that
passes twice. If the ceiling fails twice, no passing deadline has been established
and the search is `inconclusive`. Each run must complete the fault and recovery
phases with match evidence for the fixed fault configuration. Other failures,
mixed outcomes, missing or mismatched deadline evidence, cancellation, cleanup
failure, or exhausted budgets also produce `inconclusive`. Complete confirmation
pairs count toward the existing run and workload-minute limits. A confirmed
passing result survives a later inconclusive stop; cleanup failure prevents
further runs.

Reports include the starting failed deadline, shortest confirmed passing deadline
when found, tested failing bound and run ID, ceiling, resolution, and all trials.
`best_run_id` identifies a passing trial, so replay can verify the successful
recovery budget. Until a passing pair is confirmed, there is no best passing run
or replay descriptor. `recovery.failed_run_id` identifies a confirmed failed trial
that can also be replayed. Passing deadline trials carry replay descriptors;
ordinary passing scenario runs remain outside this replay selection.

```sh
gregale test replay --from deadline.json --run-id BEST_RUN_ID \
  --manifest gregale-test.yaml --validate
```

Deadline replay manifests use version 6, verify original and changed configuration
hashes, and support up to 20 deadline overrides keyed by step, phase, and optional
request. Endpoint edits copy their budget without changing aggregate or other
endpoint budgets. Use the original manifest; older binaries reject version 6.
Successful deadline replays retain their descriptor for subsequent replay.

`within` governs when a sustained healthy interval must begin according to the
configured observation windows; sustain time still has to complete afterward.
The result is a tested budget boundary within the requested range, not an exact
recovery duration or a guarantee for future runs. It does not prove monotonic
behavior or that every longer deadline will pass. Application sources and external
state have the existing replay limitations.

## Minimizing the observation needed to reproduce a relapse

Use `--mode stability` with a saved real-VM stability failure to find a shorter
observation period that still detects the selected relapse:

```sh
gregale test minimize --from failed.json --run-id RUN_ID \
  --manifest gregale-test.yaml --assertion load/recovery \
  --mode stability --stability-resolution 25ms \
  --max-runs 20 --max-workload-minutes 180 \
  --report stability-minimized.json --html stability-minimized.html
```

Use `STEP/PHASE/REQUEST` to select a named endpoint budget. The selected budget
must declare `stability`; the input must show completed initial recovery followed
by an unhealthy stability window. A missed recovery deadline, unavailable
baseline, incomplete observation, or unrelated failure cannot start this search.
`--validate` checks the manifest, saved evidence, sources and budgets without
provisioning. `--stability-resolution` defaults to 25ms and accepts whole
milliseconds from 1ms to 5m. Rule-index and other mode-specific flags are rejected.

Gregale confirms the original relapse in two fresh isolated runs, then tests the
100ms minimum observation in two runs. If the minimum passes twice, it bisects
between that passing interval and the confirmed failing interval until the gap
is within the requested resolution. Every candidate needs two matching outcomes.
A confirmed relapse replaces the best failing result; a confirmed healthy
observation updates the tested passing bound. If the original is already 100ms,
its confirmation completes the search without another candidate.

Fault rules, traffic, seed, deadlines, sustain times, windows, thresholds,
relative baselines and other recovery assertions remain fixed. The phase and
load durations also remain fixed: this minimizes the assertion's observation
period, not VM runtime or billing. Prior rule removals, severity edits and
recovery overrides are preserved. All trials use the existing fresh provisioning,
cleanup and diagnostics workflow and complete-pair run/workload reservations.

Mixed outcomes, interruption, cleanup failure, a different failure, unmatched
faults, inconsistent evidence or exhausted budgets make the search inconclusive.
Cleanup failure stops further runs. The report retains the most recent confirmed
relapse, including the original if no shorter interval was confirmed.
`minimization.stability` records `before_ms`, `best_ms`, `resolution_ms`, and the
optional tested `passed_below_ms`; `best_run_id` points to a confirmed failing
leaf. A completed search has a passing command result even though its reproducer
fails; an inconclusive search has a failing result.

Replay version 7 adds `stability` to target-based `recovery_overrides`; an entry
can preserve a deadline `within` and edit `stability` together. At most 20 distinct
recovery targets can be overridden. The original and reduced configuration
fingerprints are checked. Versions 1–6 remain supported. Failed trials and
passing recovery configuration trials are replayable from the saved report with
the original manifest; the best run identifies the confirmed relapse result.

The result is the shortest confirmed interval among the tested candidates within
this bounded search. It is not a guarantee of a global minimum, repeatability on
every future run, or monotonic behavior. The existing rolling-window cadence
still determines when a relapse is detected.

## Minimizing the outage duration that reproduces a recovery failure

After a scenario or duration sweep fails its recovery deadline, use the isolated
run ID to search for a shorter outage that still reproduces that assertion:

```sh
gregale test minimize --from sweep.json --run-id RUN_ID \
  --manifest gregale-test.yaml --assertion load/recovery \
  --mode duration --duration-resolution 100ms \
  --max-runs 20 --max-workload-minutes 180 \
  --report duration-minimized.json --html duration-minimized.html
```

Use `STEP/RECOVERY_PHASE/REQUEST` for an endpoint recovery assertion. The selected
fault phase is the one immediately before that recovery phase. This mode targets
all its fault rules together and does not accept `--rule-index`. Add `--validate`
and omit report flags to check the selection, sources and budgets without
provisioning.

The load must have an explicit fixed `duration` and no `stages`. The search keeps
rule severity, selection percentages, seeds, other phases, traffic rate and
concurrency, recovery deadlines, sustain/stability intervals and endpoint budgets
fixed. It shortens the total load duration by the same amount as the selected
fault phase, so shorter outages generate less traffic. Candidate loads pass the
normal scenario, scheduling and request-limit validation.

The original failure must reproduce in two fresh isolated runs. The search then
tests the 1s floor and bisects between confirmed passing and failing durations
until their gap fits `--duration-resolution` (default 100ms; whole milliseconds
from 1ms to 5m). Each candidate needs two agreeing runs with completed, matched
fault and recovery evidence. This reports the shortest **confirmed tested**
outage, not a proven global minimum; application behavior can be nonmonotonic.

`--max-runs` includes the original confirmations and all candidate runs. A run
pair starts only if both runs fit the run and conservative workload-minute
budgets. Cleanup failure, cancellation, unrelated/incomplete evidence or disagreeing
runs stops the search. An inconclusive search preserves the best confirmed
failing run and replay configuration found so far.

Reports include `minimization.duration` with the step, fault phase, starting and
best duration, resolution and tested passing bound, plus every confirmation run.
Replay version 9 saves `duration_overrides` and fingerprints the adjusted phase
and load durations. Both passing and failing duration trials can be replayed
once by run ID using the original manifest. Earlier rule removals, severity and
recovery edits, and sweep case identity are preserved. Versions 1–8 remain
supported; existing source/environment replay limitations still apply.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Assert recovery during dependency faults](scenario-tests-recovery.md)
- [Compare recovery across runs, sweeps and repeated outages](scenario-tests-degradation.md)
- [Run real-VM lifecycle tests](scenario-tests-lifecycle.md)
- [Beta notes](scenario-tests.md#beta-notes)
