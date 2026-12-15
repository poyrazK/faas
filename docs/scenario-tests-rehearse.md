# Rehearse two revisions before you deploy

Compare what two versions of your app do with the same inputs: collect
application-reported outcomes, rehearse two Git revisions, compare their
efficiency under the same load, and capture managed webhooks instead of sending
them to receivers.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## Compare declared application behavior

Opt a scenario into selected outcome collection with `behavior`. This supplements
the normal HTTP/assertion results with application-reported values that
`gregale test compare` can compare across executions:

```yaml
behavior:
  version: 1
  fixtures: [test/input.json]
  observers: [test/observe.mjs]
  observations:
    - key: export.response
      kind: http
    - key: export.report
      kind: object
    - key: notification.successful_deliveries
      kind: delivery
```

Paths are relative to the primary scenario's `source`. Declare 1–32 fixture
files and 1–32 observer files, each a regular file of at most 64 MiB that resolves
inside that source directory. Declare 1–100 uniquely keyed observations. Keys
start with a lowercase letter and contain lowercase letters, digits, `.`, `_`,
`/`, or `-`, up to 128 characters. Supported kind labels are `http`, `delivery`,
`object`, `database`, and `application`; labels describe application-reported
values rather than enabling a database reader or integration adapter.

The runner passes a fresh private `GREGALE_TEST_BEHAVIOR_OUTPUT` path to scenario
commands. An assertion command, staged command, or simulation writes one complete
version 1 JSON document there before it exits:

```js
import { writeFile } from "node:fs/promises";

await writeFile(process.env.GREGALE_TEST_BEHAVIOR_OUTPUT, JSON.stringify({
  version: 1,
  observations: [
    { key: "export.response", value: { status: 202, created: true } },
    { key: "export.report", value: { sha256: reportDigest, bytes: reportBytes } },
    { key: "notification.successful_deliveries", value: successfulDeliveries },
  ],
}), { mode: 0o600 });
```

Every declared key must appear exactly once with an explicit JSON value; `null`
is a value, while an omitted value is invalid. Output may not add observations,
fields, or a provenance claim. The format is bounded to 1 MiB and 64 nested JSON
containers. Unknown versions, duplicate JSON keys, invalid encoding, and malformed
or missing output fail the run. Keep credentials, personal data, and unneeded
payloads out of selected values: these values are deliberately retained in JSON,
HTML, terminal, and Markdown comparison artifacts.

The receipt records the selected values with `provenance: application_reported`.
It fingerprints the declared fixture files, observer files, observation schema,
and operation recipe (setup, trigger, commands, native requests/checks, staged
steps, wait conditions and load settings). Local case data contributes to the
fixture fingerprint. The application source and runtime configuration under
comparison are allowed to differ. Declared files are checked again when evidence
is collected; edits during execution invalidate the evidence. Collection happens
before runner-owned fixture cleanup, including on assertion failures, and private
output files are removed afterward. Failed commands remain failed even if they
produced valid evidence. Simulations retain their `simulated` engine label.

Comparisons match the existing scenario/engine/profile/case/attempt identities.
Object key ordering and equivalent JSON number spellings compare equally without
floating-point precision loss. Arrays preserve ordering and duplicate entries.
Select or normalize volatile IDs, timestamps, and intentionally unordered values
in the declared observer, identically for both runs; changing that observer makes
the comparison inconclusive.

When either report contains behavior evidence, missing evidence, a changed
contract or fixture fingerprint, or failed execution/cleanup produces an
`inconclusive` comparison. Changed selected values produce `failed`; equal values
produce `passed`. Failed and inconclusive behavior comparisons return a nonzero
exit code **even without a performance budget**. Legacy reports without behavior
evidence keep their existing informational comparison behavior. JSON, terminal,
HTML, Markdown, and GitHub job summaries include the behavior results. Displayed
values are bounded; the full selected values remain in JSON evidence.

This version supports ordinary local, simulated, and real-VM runs, including
normal `--repeat`. Resilience/campaign expansion is rejected when `behavior` is
declared until nested run comparison is supported. This collection contract
does not attest that an application used every declared fixture or that all
dependencies or external effects were observed. Observer imports and other input
files are pinned only when explicitly declared. It does not capture production
traffic, clone production data, intercept arbitrary outbound actions, or approve
intentional differences. The `rehearse` command below orchestrates two Git
revisions using this collection contract.

The [behavior comparison acceptance example](../tests/scenario-acceptance/behavior/README.md)
runs the existing export API and worker with in-memory storage and a notification
sink. Both implementations pass the same response and export checks; the
candidate duplicates a successful notification after a retry. Comparison shows
the unchanged response/report and the change from one to two successful
deliveries. This portable example is simulation evidence, not live-fleet VM or
object-provider qualification.

## Rehearse two Git revisions

Run one reviewed behavior scenario against two locally available Git revisions:

```sh
gregale test rehearse \
  --base main --candidate HEAD \
  --manifest gregale-test.yaml --scenario customer-export \
  --engine simulated \
  --report rehearsal.json --html rehearsal.html --markdown rehearsal.md
```

> **Availability.** The contained rehearsal features described in [Application
> scenario tests](scenario-tests.md#contain-serving-vm-outbound-traffic)
> (network containment, command execution, action simulation, PostgreSQL and
> object-storage fixtures, worker, cold-start and suspend/resume rehearsals) are
> not available on Gregale's hosted platform yet. A scenario that declares one is refused when
> the run is registered, before anything is deployed, with a message naming the
> missing capability. Plain `gregale test rehearse` with the simulated or local
> engine needs none of them.

Both refs resolve once to immutable commits before execution. The selected
manifest is read from the invoking checkout, and the declared fixture and
observer files are captured once and overlaid into both committed source trees.
Declare shared harness scripts and observer imports in `behavior.observers` when
they must stay fixed across revisions. All other application files, configuration
and migrations come from the selected commits; dirty application files are
excluded. Git archive attributes apply. The checkout, index and branch remain
untouched; no worktree or remote fetch is created.

`--repo DIR` selects the local checkout (default `.`). `--manifest` is relative to
the invoking directory, even with `--repo`. The manifest and all source directories
must be inside that checkout. Snapshots use the existing source archive bounds:
250 MiB compressed, 625 MiB expanded, 256 MiB per archived file, and 10,000 archive
entries. Symlinks, submodules and non-regular files fail preparation explicitly.
The declared behavior files retain their 64 MiB per-file bound. Both revision
snapshots are validated before application execution or platform provisioning.

Every revision/profile/attempt gets a fresh source directory. Real-VM runs also
get the existing isolated, expiring apps, services and supported data resources.
Use `--repeat N` for 1–20 fresh runs per revision and lifecycle profile. Real-VM
execution is the default, with `--profile warm`; cold, restored and all are also
supported. It requires a workload-minute limit covering **both revisions**:

```sh
gregale test rehearse --base main --candidate HEAD \
  --scenario customer-export --profile restored --repeat 2 \
  --max-workload-minutes 180 --report rehearsal.json
```

Local rehearsals require a managed `local.command` so each revision starts its
own application. A shared `--base-url`, CLI data files, suites, load overrides and
resilience/campaign expansion are outside this first command's scope. Use declared
fixture files and scenario setup to populate fresh state. Simulations own their
fixture startup and cleanup and retain their `simulated` label. Host-side commands
run with the invoking user's permissions and environment; fresh directories do
not sandbox hostile code or automatically block external actions. Supply trusted
recipes and suitable test credentials. Unix command cancellation stops the active
process group; ordinary scenario cleanup and hosted resource expiry still apply.

Real-VM execution runs the applications in microVMs, but recipe commands still
run on the invoking machine unless the recipe uses `command_execution`: `setup`,
`trigger`, `command`, step commands and `cleanup` start inside each extracted
revision, so a candidate's scripts run there with your environment
(`GREGALE_TOKEN` and `FAAS_TOKEN` are removed). The command prints a warning before it starts. Rehearse only
revisions you trust.

When the platform has not enabled a capability the scenario needs, it answers
`501` with code `rehearsal_not_enabled`. Retrying does not help: the command
records the refusal on the first run and skips the remaining runs. An
interrupted run (Ctrl-C, SIGTERM, or the scenario timeout) destroys its
developer sessions first and skips evidence sealing and diagnostics, so CI
cancellation does not leave sessions holding developer-app slots until their
lease expires.

Use `--validate` instead of output flags to prepare both snapshots without running
commands, logging in or provisioning resources. JSON mode prints the resolved
revision and input identities. Execution requires `--report`; all requested output
files must be new and distinct, and are reserved before any application runs.

The version 1 combined JSON receipt includes:

- Baseline/candidate commit and tree IDs, archive digests, and materialized-source
  digests covering the source files after the trusted overlays.
- The original manifest digest, selected recipe digest, and declared trusted file
  paths/digests. Fixture contents and secret values are not copied into metadata.
- `baseline_runs` and `candidate_runs`, including normal lifecycle, deployment,
  assertion, observation and cleanup evidence, plus the behavior comparison.

HTML and Markdown comparisons show the same revision and input identities.
Changed selected behavior returns exit 1. Failed execution, missing or incompatible
evidence, interruption, or failed cleanup prevents equivalence and returns exit 1.
All scheduled slots remain explicit, including those skipped after interruption.
Source digests identify configuration and migration files; they do not establish
that a migration ran or every fixture was applied. External action interception,
production snapshots and intentional-change approval remain separate capabilities.

The [export acceptance example](../tests/scenario-acceptance/behavior/README.md#two-committed-implementations)
compares two real commits and detects successful notifications changing from one
to two while the selected response and generated file stay equal.

## Compare efficiency under the same load

Enable the comparison on a warm real-VM rehearsal for one app. Use a single
synthetic GET or HEAD in the scenario's `requests` list, with its normal
behavior observations and fixtures. Choose a route that reaches the app.

```sh
gregale test rehearse --base main --candidate HEAD --scenario catalog \
  --efficiency --efficiency-idle-gap 75s --max-workload-minutes 30 \
  --report efficiency.json
```

Each revision runs 30 open-loop requests at two per second. The steady pattern
delivers them continuously. The burst pattern inserts the same idle gap between
two groups of 15 requests on both revisions. The runner parks the pinned
deployment before each pattern and waits for the start of a full metering
minute. Use a gap long enough to exercise the application's idle behavior.
Supported gaps range from 5 seconds to 3 minutes.

The report pairs metered compute per 1,000 successful responses, distinct
request-triggered wakes per 1,000 requests, p95 latency and 5xx rate on the same
pattern and attempt. It includes the exact candidate commit, temporary
deployment, and measured window. The runner verifies that both the load driver
and gateway telemetry counted the scheduled requests. A dropped arrival,
background workload or missing metering prevents the compute comparison.
The comparison is advisory and an inconclusive requested measurement exits
nonzero.

Use the same commit for `--base` and `--candidate` with `--repeat 2` and
`--max-workload-minutes 60` to measure normal variation with the default
scenario timeout. Then compare the candidate under the same settings.


### Check a compute regression budget

Add an advisory budget to measure same-build variation before comparing the
candidate. For example, a 10% budget with three paired attempts uses this
command.

```sh
gregale test rehearse --base main --candidate HEAD --scenario catalog \
  --efficiency --repeat 3 --efficiency-compute-budget 10 \
  --max-workload-minutes 180 --report efficiency-budget.json \
  --markdown efficiency-budget.md
```

The runner first executes three baseline-against-baseline pairs. It then
executes three baseline–candidate pairs, alternating which revision runs
first. Every run uses a fresh developer session. With the default 15-minute
scenario timeout, the workload cap covers all twelve runs.

For steady and burst traffic, the receipt reports the median, minimum and
maximum paired changes. Same-build variation is the largest absolute compute
change observed in the calibration pairs. A pattern reports a regression
when every candidate pair exceeds both that variation and the configured
percentage budget. It reports within budget when all candidate pairs are
within the budget. Missing measurements, pairs that disagree about the
budget, and changes within same-build variation above the budget produce
an inconclusive result. The receipt also shows p95, wake-rate and 5xx changes
when those measurements are available.

The budget verdict is advisory. Rehearsal status follows the existing
behavior and measurement checks.


## Capture managed webhook actions

Real-VM scenarios, including `gregale test rehearse`, can capture managed webhook
intents by declaring:

```yaml
actions:
  webhooks: capture
```

The runner requests a durable policy for every isolated workload before deploying
source, and records `actions: {webhooks: capture, policy_version: 1, status:
applied}` only after the server acknowledges it. Registration requires fresh
developer-session apps with no deployments or existing work. Older servers that
ignore the request, omit evidence-version support or return the legacy 204 response cannot satisfy this gate;
the runner stops and cleans up its sessions. Local and simulated engines reject
this option because they cannot enforce the platform dispatcher boundary.

Complete a supported managed HTTP operation or managed workflow step using the
[managed operation effects contract](managed-operation-effects.md). Captured
effects retain their stable identity, receiver ID, event type, bounded payload,
and rehearsal run ID in Gregale's completion transaction. Normal receiver and
customer authorization checks still apply. Inspect through:

```sh
gregale --json operations get OPERATION_ID
gregale --json workflows attempts WORKFLOW_RUN_ID STEP_NAME
```

Captured records have `status: captured`, `rehearsal_run_id`, zero attempts and no
delivery ID. Result completion does not contact the receiver. Expiry, namespace
cleanup and manual delivery retry do not restore outbound authority. Ordinary
webhook events associated with these apps are retained as suppressed `dead`
deliveries with a rehearsal reason. They indicate unsupported event coverage;
they are not successful business effects. Older completion workers can produce
these suppressed rows instead of the new captured-effect status, so upgrade API
and workers for captured intent inspection.

Before fixture cleanup, the runner waits up to ten seconds for managed operations,
workflows and invocations to settle, then seals an account-owned action snapshot.
Sealing closes subsequent managed-effect writes. The receipt includes the sealed
inventory under `actions.evidence`, with provenance
`gregale_captured_managed_webhooks` and scope `managed_operation_webhooks`.
Retries can retrieve that same snapshot after namespace cleanup or soft deletion;
physical purge of its anchor app/account removes retained evidence.
Rehearsal evidence never blocks erasing the account that ran it; only a fixture
still holding a database or bucket does, until its cleanup finishes.

`test rehearse` and `test compare` compare the captured intents independently of
declared `behavior` observations. Each logical workload/source/effect name is
compared by destination configuration fingerprint, event type and exact canonical
JSON payload. Workflow name and step are included. Generated operation/receiver
IDs and completion order do not affect comparison; repeated notifications remain
separate intents. For example, unchanged application observations with one
captured notification before and two afterward produce a failed action comparison
and a nonzero command exit status. Console, JSON, HTML and Markdown show this
separate result. Declare a `behavior` contract to supply the trusted recipe,
observer and fixture hashes; those identities must match. Capture-only runs
still retain their action inventory, but cannot establish comparable input
identity without that contract.

Missing, pending, unsealed, legacy or partial evidence is **inconclusive**.
The version 1 format supports 256 intents, 512 KiB of aggregate stored payload
and a 1 MiB document. Exceeding these bounds seals an incomplete inventory without
a partial intent list. A collection failure fails the run; execution or cleanup
failure prevents a passing comparison. Upgraded completion workers must record
receiver fingerprints. Ordinary suppressed lifecycle events are counted, without
being treated as successful managed business actions.

Servers with event capture (`event_capture_version: 1`) also seal two more kinds
of evidence:
- **Published events.** Every event an enrolled app publishes through the in-guest
  event endpoint is captured into the run and never enters the account's event
  bus, in both capture-only and contained rehearsals. It must pass the same
  envelope and schema validation as a production publish. Events compare as a
  multiset per workload, source and type, by schema version and canonical data.
  A second publish of the same event fails the comparison; event IDs and times
  never count.
- **Suppressed ordinary webhook events.** These compare by count per workload and
  event type. Their payloads contain platform-generated identifiers, so they do
  not compare.

Events published after sealing are refused. More than 256 events, or event data
over 64 KiB, make the evidence incomplete. A comparison between servers with
different event capture versions is inconclusive.

Enrolled apps also never receive the account's events: their event
subscriptions and workflow event triggers are left out of every fan-out, so
production traffic during a run cannot reach candidate code or change its
evidence. Drive event-driven behaviour from the recipe instead.

A repeated publish with the same source and `id` counts once, as in production.
The same content is a duplicate; different content is refused with
`409 Event identity conflict`. Contained apps can also publish through the
public API routes (`/v1/events:publish` and `:publish-batch`) at the run-local
platform API described under containment. Those publishes are validated like
the public API and captured the same way.

This setting covers Gregale-managed webhooks. Direct application HTTP calls,
email/payment SDKs and workload network containment are separate capabilities.
A passing action comparison applies to the declared scope; existing `behavior`
observations remain application-reported.

Platform work done on behalf of an enrolled app stays inside the run as well,
in both capture-only and contained rehearsals:
- Account-wide alert rules do not count the app; app-scoped rules still do.
- Its route-discovery events do not fan out to other apps.
- Workflow outbound steps are refused, so they never use live provider credentials.
- Log drains, deployment-failure mail and Kafka/NATS/Redis Streams/SQS triggers do not run for it.
- Its crons never fire from the clock. To exercise one, send the cron's request or run its command from the recipe, so both revisions see the same work.

Contained enrollment refuses an app that already holds real managed PostgreSQL
or object-storage bindings; declare the [isolated
fixtures](scenario-tests.md#observe-isolated-postgresql-effects) instead. Builds
of the candidate revision keep ordinary builder egress, so a receipt makes no
claim about build-script side effects.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Run named suites in CI](scenario-tests-suites.md)
- [Run real-VM lifecycle tests](scenario-tests-lifecycle.md)
- [Write HTTP and gRPC scenario steps](scenario-tests-http-steps.md)
- [Beta notes](scenario-tests.md#beta-notes)
