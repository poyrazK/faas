# Test stored workflows

Check a stored workflow before and after you publish it: save test cases,
run verification suites against real executions, keep baselines, simulate
runs, and require coverage before a release. Building workflows is covered in
[Build stored workflows](stored-workflow-authoring.md); running them in
[Run and monitor stored workflows](stored-workflow-operations.md); recovering
failed runs in [Recover stored workflow runs](stored-workflow-recovery.md).

## Guides

- [Save and run stored workflow test cases](stored-workflows-test-cases.md)
- [Verify a stored workflow against real handlers](stored-workflows-live-verification.md)
- [Verify a deployed stored workflow from CI](stored-workflows-verify-from-ci.md)
- [Run and compare live verification suites](stored-workflows-live-suites.md)
- [Gate CI on stored workflow suite evidence](stored-workflows-ci-gate.md)
- [Promote, use and retire named baselines](stored-workflows-baselines.md)
- [Simulate a stored workflow with sample data and mocks](stored-workflows-simulate.md)
- [Check stored workflow scenarios from the CLI](stored-workflows-scenarios.md)
- [Find and require scenario coverage](stored-workflows-coverage.md)

## Test cases, verification suites and baselines

### Save and rerun reusable test cases

**Guided test cases** on the stored workflow's page saves named cases with the
draft, each with input, mocks and step assertions. **Run saved test cases**
simulates every case against the saved draft and reports each assertion; it
never calls handlers. Use synthetic data, since saved tests are readable by
app readers. The API is `PUT .../workflows/stored/{name}/tests` and
`POST .../tests/run`, with up to 32 cases. See [Save and run stored workflow
test cases](stored-workflows-test-cases.md).

### Verify one saved case against real execution

Live verification runs one saved case as a real run of the published stored
workflow on the live default deployment, then checks it against the case's
live assertions. Starting it freezes the case, revision and deployment, and
only the case's `input` is used. A result counts for the current target when
`outdated` is `false` and `report_current` is `true`. See [Verify a stored
workflow against real handlers](stored-workflows-live-verification.md).

### Verify a deployed stored workflow from CI

`gregale workflow stored live start`, `wait` and `check` run the same
verification from CI with explicit `--expected-version`,
`--expected-published-version` and `--expected-deployment-id` flags and an
idempotency key. `check` and `wait` exit 0 only for a passing, current
report. See [Verify a deployed stored workflow from
CI](stored-workflows-verify-from-ci.md).

### Run a resumable live verification suite from CI

`gregale workflow stored live run` runs up to 32 cases in order against one
frozen target, stopping at the first failure, and records progress in a
private `--journal` file that `--resume` continues from. See [Run a live verification suite from
CI](stored-workflows-verify-from-ci.md#run-a-live-verification-suite-from-ci).

### Run a live verification suite from the dashboard

**Run saved cases as a live suite** under **Shared live verification suites**
runs selected cases one after another while the page is open; **Continue
suite** checks the same runs and starts the rest. See [Run and compare live
verification suites](stored-workflows-live-suites.md).

### Compare suites between deployments

**Compare live suites** reports each case as a regression, recovery,
unchanged, incompatible, added, removed or unknown. Comparison only reads
retained records and enforces no gate. See [Compare two
suites](stored-workflows-live-suites.md#compare-two-suites).

### Gate CI on retained suite evidence

`gregale workflow stored live gate` passes (exit 0) only when every candidate
case passed, the candidate matches the pinned target, and nothing regressed
against the baseline; failures exit 1 and inconclusive evidence exits 7. A
policy file can require cases and, in version 2, limit evidence age. See
[Gate CI on stored workflow suite
evidence](stored-workflows-ci-gate.md).

### Promote and use a named baseline

`gregale workflow stored baseline promote` records a checked suite as a named
baseline such as `production`, with a version 2 policy and an expected
revision, and `live gate --baseline-name` compares against it. A stored
workflow can have 20 active names. See [Promote, use and retire named
baselines](stored-workflows-baselines.md).

### Share suite results with your team

`--share` on `gregale workflow stored live run` keeps a CLI suite's selection
and run links under **Shared live verification suites**. See [Share suite
results with the team](stored-workflows-verify-from-ci.md#share-suite-results-with-the-team).

### Retire an unused baseline

**Retire this baseline**, or `gregale workflow stored baseline retire`,
reserves the name permanently and frees an active slot; named gates then exit
4 with `baseline_retired`. See [Retire a
baseline](stored-workflows-baselines.md#retire-a-baseline).

## Check reusable scenarios

`gregale workflow stored check --app billing --scenarios scenarios.yaml`
simulates a suite of named scenarios, each with sample input, mocks and
expected step results, and exits 1 if any fails. It creates no runs. See
[Check stored workflow scenarios from the
CLI](stored-workflows-scenarios.md).

## Check scenarios before publishing

Add `--scenarios scenarios.yaml` to `gregale workflow stored publish` to check
the saved draft first: the suite's definition must match the draft, and any
failure stops the publish request. See [Check scenarios when you
publish](stored-workflows-scenarios.md#check-scenarios-when-you-publish).

New runs capture the app's live default deployment as `deployment_id`. A run
that starts on deployment A continues using A's handler code after deployment B
becomes live, including after a timer, event/callback wait, retry, or manual
resume. Condition checks, failure handlers, and `for_each` items use the same
pin. Internal events and verified webhooks capture and retain code when accepted,
even if run admission waits for capacity. Publishing a stored workflow changes future
definition snapshots; it does not change an existing run's code or definition.

The run API and generated SDKs expose `deployment_id`; CLI run lists and
inspection show the deployment. Historical runs without a recorded pin omit this
field and display `legacy (unpinned)`. Those runs keep best-effort routing.
Pinned code stays retained while its run/event history exists, including the
existing 30-day terminal run retention for resumptions. Unreferenced code becomes
eligible for ordinary cleanup. Retention does not extend public revision access
or keep a VM resident. If pinned code is unavailable, execution fails instead of
switching deployments. Start a new run to use newly deployed handlers.

Pins guarantee this app's deployed handler code. Runtime configuration and
credential revocation follow existing deployment and integration rules. External
provider behavior and downstream project service releases are not pinned. Side
effects still require idempotency.

For example, save an event stored workflow through the API:

```http
PUT /v1/apps/billing/workflows/stored/paid-invoice
Content-Type: application/json

{
  "expected_version": 0,
  "definition": {
    "name": "paid-invoice",
    "trigger": { "type": "event", "source": "billing", "event_type": "invoice.paid" },
    "max_concurrent_runs": 4,
    "max_concurrent_actions": 8,
    "steps": [
      { "name": "record", "path": "/record-payment", "input": { "invoice_id": "{{input.data.invoice_id}}" } },
      { "name": "receipt", "path": "/send-receipt", "depends_on": ["record"], "retry": { "max_attempts": 4, "backoff": "exponential" } }
    ]
  }
}
```

An attempt Gregale refuses before your app receives it (the gateway could not
wake the app or check traffic security) does not end a step. The step retries
after at least 5 seconds, up to two attempts beyond `retry.max_attempts`. The
refused attempt still counts in `X-Faas-Workflow-Attempt`.

Set `max_concurrent_runs` to cap active instances of one stored workflow. Omit it or
set it to `0` to use only the app plan limit; valid explicit caps are 1–200.
Runs waiting in the queue have status `pending` and have not started. Started
runs keep their slot through retries and event/callback waits. Pending queue size
remains bounded by the plan's total active-run quota.

For scheduled stored workflows, `overlap: "allow"` admits each due occurrence and
queues it when the per-stored workflow cap is full. `overlap: "skip"` keeps its
existing behavior and records a skipped occurrence instead. Event and manual
starts queue by default when a workflow's concurrency cap is full, provided
the app still has plan quota. The cap is part of the run's definition snapshot;
publishing a new cap affects newly admitted runs.

Set `max_concurrent_actions` to cap active app-handler, managed outbound, and
condition-check calls across runs of the same stored workflow. Omit it or set it to
`0` to keep the current behavior. Event, callback, and duration waits do not use
an action slot. A run that reaches the cap stays pending and the scheduler
retries it as slots become available; each run keeps the action limit from its
immutable definition snapshot.

Manual run creation accepts an optional `Idempotency-Key`. Reuse the same key
and input after a timeout or lost response to receive the original run, even if
the workflow was published again in the meantime. The request fingerprint
ignores JSON whitespace and object-key order. Reusing a key with different input
returns `409`; use a new key for a new run. The key remains reserved while its
run is retained.

```sh
gregale workflow run --app billing --input '{"invoice_id":"inv_42"}' \
  --idempotency-key invoice-paid-inv_42 paid-invoice
```

The API accepts the same header on `POST /v1/apps/{slug}/workflows/{name}/runs`.
The Go, Node, and Python SDKs expose the optional header; the CLI flag is useful
when a script needs to repeat a start request after an uncertain result.

Use the returned `version` in the publish request:

```http
POST /v1/apps/billing/workflows/stored/paid-invoice/publish
Content-Type: application/json
Idempotency-Key: publish-paid-invoice-1

{ "expected_version": 1 }
```

The revision above is illustrative: always send the revision returned by your
actual save. A version conflict means another editor changed the saved state;
reload it before applying your changes. Revisions are opaque and need not be
consecutive. Read/validation use read scope; writes use deployment write scope.

YAML continues to own a name until you explicitly take it over when publishing
through the API (`take_over_manifest: true`). Later app deployments preserve
the API publication. Deleting it can restore the current YAML definition,
which requires explicit acknowledgement (`restore_manifest: true`). The CLI
delete command also requires the current version and `--yes`; pass
`--restore-manifest` to acknowledge that the YAML definition may take ownership
again. Drafts do not change the published stored workflow. Definition quotas count
YAML and saved draft names together, with the plan's existing workflow limits.

## Simulate before publishing

### Preview managed integration requests

Outbound steps can template their path and query from run input and earlier
outputs. Simulating shows the resolved request, such as
`GET /v1/contacts/contact%2042?email=a%2Bb%40example.com&source=stored workflow`,
and an unresolvable value gives `outbound_target_resolution_failed`. See
[Preview managed integration
requests](stored-workflows-simulate.md#preview-managed-integration-requests).

### Supply sample inputs and mocks

`gregale workflow stored simulate` and
`POST /v1/apps/{slug}/workflows/stored:simulate` trace a definition with
sample input, mocked outputs and ordered attempt outcomes, including retries,
failure handlers, wait timeouts and event payloads. Simulation never invokes
the app or calls integrations; `--require-complete` fails on unresolved steps.
See [Simulate a stored workflow with sample data and
mocks](stored-workflows-simulate.md).

## Coverage and publishing checks

### Review draft changes before publishing

`gregale workflow stored diff` lists added, removed and modified fields
between the saved draft and the published definition, without printing
values. See [Review draft changes before
publishing](stored-workflows-scenarios.md#review-draft-changes-before-publishing).

### Scenario coverage hints

`workflow stored check` reports advisory `coverage_hints` for paths passing
scenarios never reached: guard outcomes, failure handlers, wait outcomes,
retries and loop cases. See [Read coverage
hints](stored-workflows-coverage.md#read-coverage-hints).

### Simulate per-item retries and failures

`--mock-item-attempts-file`, or `mock_item_attempts_file` in a scenario, gives
each loop item its own ordered outcomes. See [Mock individual loop
items](stored-workflows-simulate.md#mock-individual-loop-items).

### Assert individual loop items

`expect_items` asserts a loop item's state, reason, guard result, output and
attempts by loop name and zero-based index. See [Assert individual loop
items](stored-workflows-scenarios.md#assert-individual-loop-items).

### Turn coverage hints into scenario starters

`--suggest` writes a private `scenario-suggestions.yaml` with starter
scenarios for the remaining hints. See [Generate starter
scenarios](stored-workflows-coverage.md#generate-starter-scenarios).

### Require coverage before release

`--require-coverage` on `check` or on `publish --scenarios` fails when hints
remain that `coverage_exclusions` don't explain. See [Require
coverage](stored-workflows-coverage.md#require-coverage).

### Published check evidence

Publishing with `--scenarios` saves a server-verified check summary with the
revision, shown by `gregale workflow stored revisions show`. See [See the
checks behind a published
revision](stored-workflows-coverage.md#see-the-checks-behind-a-published-revision).

### Required publishing checks

`gregale workflow stored policy publish --mode scenarios` or `--mode coverage`
makes every dashboard publication of the app need a server-issued check
receipt. See [Require checks for dashboard
publishing](stored-workflows-coverage.md#require-checks-for-dashboard-publishing).
