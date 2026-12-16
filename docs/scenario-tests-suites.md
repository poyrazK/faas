# Run named suites in CI

Group scenarios into named suites, generate a GitHub Actions workflow that runs
them, and compare saved reports from two runs without starting anything.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Declare a suite

Declare suites alongside `scenarios` to run a smoke or regression selection in
one command. Members execute sequentially in declaration order. Each member can
choose an engine, a real-VM profile, and a local JSON/CSV dataset:

```yaml
suites:
  smoke:
    scenarios:
      - scenario: api-health
        engine: local
      - scenario: customer-export
        engine: local
        data: test/export-cases.json
  regression:
    scenarios:
      - scenario: customer-export
        engine: real-vm
        profile: all
      - scenario: delivery-retry
        engine: real-vm
        profile: restored
```

These names must also be declared under `scenarios`. A suite contains 1..100
unique scenario names; use `--repeat` or `profile: all` for repeated runs.
Dataset paths resolve relative to the manifest directory. Data remains local
only; use separate suites for local data cases and real-VM lifecycle checks.

```sh
# Validate every selected member and dataset without starting apps or logging in.
gregale test --suite smoke --validate

# With local.command on each member, the CLI manages app startup and shutdown.
gregale test --suite smoke --report results.json --junit results.xml

# Stop after the first failed run and cleanup.
gregale test --suite smoke --fail-fast --junit results.xml

# Override all member engines for a local development run.
gregale test --suite regression --engine local --base-url http://localhost:3000

# Preflight all real-VM members and guard the total estimated VM usage.
gregale test --suite regression --preflight
gregale test --suite regression --max-workload-minutes 180
```

Without a member `engine`, the default is `real-vm`. Explicit `--engine` overrides
every member's engine. Explicit `--profile` overrides the real-VM members'
profiles; local and simulated runs retain their own engine labels and do not
claim lifecycle evidence. `--profile` requires at least one real-VM member.
`--repeat` applies to every member: all attempts and cases/profiles finish before
the next member starts. `--scenario` and `--suite` are mutually exclusive, and
suite datasets must be declared on members rather than passed through `--data`.

The CLI checks every selected member's source, engine requirements, lifecycle
profiles, data fields, and load configuration before starting the suite.
Unsupported engine or profile combinations fail before any member starts.
Simulation validation and CI generation check the simulation command and source
directory. A simulated source can contain just test scripts.
`--load` requires all members to use the local engine and applies each scenario's
load settings plus CLI overrides. `--base-url` supplies the origin for local
members. Each managed local run starts a fresh app; fixtures finish and the app
stops before the next run.
The VM workload-minute guard adds all real-VM members, profiles, and repeats,
rather than granting each member a separate budget. `--preflight` requires all
members to use real VMs and checks capacity for each sequential member.

By default, assertion or cleanup failures do not stop subsequent runs. The
command exits unsuccessfully if any run fails. `--fail-fast` also works with a
single `--scenario`: after the first failure and cleanup, remaining runs are
reported as `skipped`, with a reason. Interruption likewise records remaining
planned runs as skipped. JSON stdout and `--report` contain one combined array,
with a `suite` field on each suite receipt. JUnit contains one suite with distinct
scenario/profile/case/attempt names, failures, and `<skipped>` entries. A partial
suite never exits successfully. Human output ends with passed/failed/skipped
counts. Reports continue to omit dataset values and credentials.

JSON, JUnit, and HTML output paths must be distinct and must not overwrite the
manifest, selected case-data files, or declared fixture and observer files. This
also applies to symlink and hard-link aliases. Suite inputs and report destination
availability are checked before any member runs. If an output becomes unavailable
during execution, the CLI still attempts the other report formats and JSON stdout,
then exits unsuccessfully with the collected output errors.

Add `--html` to write a standalone report that can be opened in a browser or
uploaded as a CI artifact:

```sh
gregale test --suite smoke --report results.json --junit results.xml --html results.html
```

The HTML file has no external assets. It summarizes run outcomes, phases, HTTP
steps, load percentiles, baseline checks, and platform evidence. Expand a run to
inspect its evidence or the complete JSON receipt. Values are HTML-escaped, and
the report omits dataset values and credentials just like the JSON report.

## Generate a GitHub Actions workflow

Create a starter workflow and comparison budget from a declared suite:

```sh
gregale test ci init --manifest gregale-test.yaml --suite smoke
```

When the manifest has exactly one suite, `--suite` can be omitted. The command
validates the suite and creates `.github/workflows/gregale-test.yml` plus
`gregale-test-budget.yaml`. Inside a Git checkout, workflows are created at the
repository root even when the command runs from a subdirectory. `--workflow` is
relative to that root and must name a file directly inside `.github/workflows`;
GitHub does not discover workflows in nested directories. Manifest and budget
paths are relative to the invoking directory and must stay inside the repository.
Outside a Git checkout, the
invoking directory is used as the root. It refuses to overwrite an existing
workflow and reuses a valid existing budget. The starter workflow runs on pushes
and pull requests for the selected `--branch` (default `main`), and can also be
started manually with **Run workflow**. Successful pushes and manual runs on the
baseline branch publish a 30-day baseline
artifact. Pull requests compare against the latest successful baseline and add
Markdown results to the GitHub job summary, including when the test suite fails
but produces its JSON report. If no report was produced, the comparison step
reports that it cannot run. A pull request can run before the
first baseline exists; comparison is skipped with a job-summary note only while
no successful baseline run exists. Once one exists, the workflow fails if its
artifact is missing or expired, or if its run is older than the configured
baseline age. To create or refresh the baseline without a code change, run the
workflow manually on the baseline branch.

By default, the baseline run can be at most 30 days old, matching the artifact's
retention period. Set `--baseline-max-age-days N` to a value from 0 to 30 when
generating the workflow to choose a shorter age limit. Set it to `0` to disable
the age check; a missing or expired artifact still fails the comparison. This
option applies to local and simulated workflows, which publish and compare
baseline reports. Baseline lookup considers successful pushes and successful
manual workflow runs on the selected branch.

The starter budget checks run outcomes and matching run identities. Add load,
HTTP, or repeat-spread limits to make performance changes gate CI. The workflow
supports local and simulated suites. Local suites must declare `local.command`;
the generator supplies throwaway consumer keys and configures Node.js 22 when it
detects a Node command, including the simulation command. Add other runtime and
dependency installation steps to the generated workflow as needed. These
workflows use read-only `contents` and `actions` permissions.

Local and simulated job timeouts cover the selected scenario timeout limits,
repeats, data rows, cleanup, and time for installation and report processing,
with a minimum of 30 minutes. Plans requiring more than GitHub's 360-minute job
limit are rejected before files are created. Split a large suite or reduce its
repeats, cases, or scenario timeout limits before generating the workflow.

For real-VM suites, generate a manual profile matrix with an explicit workload
limit:

```sh
gregale test ci init --manifest gregale-test.yaml --suite acceptance \
  --engine real-vm --profiles warm,cold,restored --max-workload-minutes 135
```

The generated workflow is started with **Run workflow** in GitHub Actions. Its
profile input runs every configured profile by default, or one selected profile;
each profile gets a separate, serial job and evidence artifact. The repeat input
offers counts from one to three independent attempts that fit the job runtime
limit. The CLI checks `--max-workload-minutes`
for each profile job using the selected repeat count, and each job performs a
capacity preflight before execution. The command requires this limit so a
credentialed workflow cannot be generated without a cost guard. Gregale cleans
up each test environment after its profile; the workflow also retains reports
for 14 days.

VM job timeouts cover the largest offered repeat count for one profile, including
every resilience run, fault-matrix case, and campaign execution. Each execution
reserves its scenario timeout plus six minutes for independent cleanup and
evidence collection, or eight minutes for contained commands. Installation and
report processing receive another ten minutes per job, with a minimum job timeout
of 30 minutes. Profiles run in separate jobs and do not multiply that timeout.
If the requested default repeat count needs more than GitHub's 360-minute job
limit, generation fails before creating files. Larger repeat choices that would
exceed the limit are omitted and rejected if supplied through an API dispatch.
Split the suite or reduce repeats, resilience runs, or scenario timeout limits
when a plan cannot fit.

The generated job uses the `gregale-test` GitHub environment by default. Create
that environment (or pass `--environment NAME`), add the Gregale API URL as the
`GREGALE_TEST_API_URL` variable, and add an API token as the
`GREGALE_TEST_TOKEN` secret. Environment protection rules can require approval
before the workflow receives credentials. Real-VM workflows are manual-only so
pull request code cannot receive those credentials automatically. The API
credentials are scoped to the credential check and Gregale CLI steps. The
workflow sets up Node.js when a scenario's trigger, assertion, setup, cleanup,
or staged command uses a Node executable; add dependency installation and other
runtimes to the generated workflow when needed. Real-VM workflows store
per-profile evidence and do not create a comparison budget.

## Compare two saved reports offline

Compare JSON reports from separate runs without starting the application or
contacting Gregale:

```sh
gregale test compare before.json after.json
gregale test compare before.json after.json --html comparison.html
gregale test compare before.json after.json --markdown comparison.md
gregale test compare before.json after.json --json
```

The command pairs runs by scenario, engine, profile, case, and attempt. It shows
added and removed runs, status changes, duration and phase changes, HTTP step
timings, and aggregate, per-step, and arrival-rate load metrics when available.
It also marks a changed load workload signature or label so those metric deltas
are easy to spot.

Comparison and rehearsal commands attempt every requested report output even
if one cannot be written. They still print the result to stdout (`--json` emits
the complete result) and return a nonzero exit code for output failures.

Without `--budget`, run-outcome and performance comparisons are informational.
Opt-in [behavior observations](scenario-tests-rehearse.md#compare-declared-application-behavior) have a
separate gate. Pass a versioned YAML budget file to enforce run outcomes and
optional performance limits:

```sh
gregale test compare before.json after.json \
  --budget ci/test-budget.yaml --html comparison.html
```

```yaml
version: 1
runs:
  require_passing: true       # default: every later run must pass
  require_same_runs: true     # fail if the report adds or removes a run
  max_duration_increase_percent: 20
http:
  max_duration_increase_percent: 25
load:
  max_p95_increase_percent: 10
  max_p99_increase_percent: 15
  max_error_rate_increase_percentage_points: 0.5
  min_samples: 50
repeat:
  min_runs: 3
  max_spread_percent: 25
  max_error_rate_spread_percentage_points: 1
```

Run duration and each HTTP request duration use the configured percentage
limit. HTTP steps must keep the same name, method, and path and query template.
Reports retain a SHA-256 fingerprint of the path template, including literal
query values, rather than the query itself. Hashes are not secret: avoid placing
credentials or sensitive low-entropy values in literal query strings. Use case
inputs or captures for those values. HTTP timing budgets require the fingerprint
in both reports; record new reports when comparing older ones.
Load limits apply
to aggregate and per-step percentiles; error-rate increases are absolute
percentage points (`0.5` allows an increase of half a point). Load budgets
require matching versioned workload signatures and labels, complete load and
per-step evidence with consistent request counts, and
at least 20 samples in each report by default. A workload change, missing
comparison step, or too few samples is reported as inconclusive and fails the
gate so changed traffic cannot silently pass. A zero latency baseline permits
no increase.

Add `repeat` to compare repeated attempts as a group. Performance checks use the
median of each attempt's reported metric; Gregale does not average percentiles
or combine samples from separate runs. The default maximum spread limits are
25% for latency metrics and 1 percentage point for error rates. Latency spread
is reported as `100 * (maximum - minimum) / median`; error-rate spread is the
range in percentage points.
A group below `min_runs`, an undefined zero-median spread, or a group over
either spread limit is inconclusive. `runs.require_passing` still checks
each later attempt, and `runs.require_same_runs` still requires matching
attempt identities.
Explicit `repeat.min_runs` and `load.min_samples` enforce their evidence minima
even when no latency or error-rate regression threshold is configured.

When a budget fails or is inconclusive, the command returns a nonzero exit code
after writing the requested JSON, HTML, or Markdown comparison report. The
Markdown summary shows the gate, metric medians and spreads, run changes, and
inconclusive reasons; it lists up to 100 checks and runs. In GitHub Actions,
`--github-summary` appends the summary to the file named by
`GITHUB_STEP_SUMMARY`. Unknown YAML fields and unsupported budget versions are
rejected. The checked-in
[`scenario test workflow example`](../examples/scenario-tests/README.md#github-actions)
shows how to compare each pull request with a saved `main` artifact and upload
the comparison for review. Use `--baseline` during a load run when you want its
in-run regression limits to gate that execution directly. Inputs are local
JSON report arrays written by `--report` or JSON stdout, capped at 64 MiB each.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Rehearse two revisions before you deploy](scenario-tests-rehearse.md)
- [Write HTTP and gRPC scenario steps](scenario-tests-http-steps.md)
- [Load test an app with gregale test](scenario-tests-load.md)
- [Beta notes](scenario-tests.md#beta-notes)
