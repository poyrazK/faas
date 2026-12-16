# Check stored workflow scenarios from the CLI

Keep a scenario suite next to a stored workflow definition: named sample
inputs, mocks and expected step results. Check it in CI, and attach it to
`publish` so a draft only goes live when every scenario passes. Scenarios are
simulations; they create no runs and don't save or publish anything on their
own.

## Write a scenario suite

```yaml
definition: stored_workflow.yaml
scenarios:
  - name: approved
    input_file: sample-input.json
    mock_outputs_file: mock-approval-outputs.json
    mock_attempts_file: mock-approval-attempts.json
    expect:
      approval:
        state: mocked
        reason: event_received_mocked
        output: {approved_by: reviewer-42}
      fulfill: {state: mocked, when_matched: true}
      expire: {state: skipped}
```

Paths are relative to the suite file. Each scenario needs a unique name and at
least one expectation for a root step. Scenario files are `input_file`,
`mock_outputs_file`, `mock_item_outputs_file`, `mock_attempts_file` and
`mock_item_attempts_file`; the mock formats are described in
[Simulate a stored workflow with sample data and mocks](stored-workflows-simulate.md).

Assertions support `state`, `reason`, `when_matched` and exact JSON `output`,
plus `attempt_count` and `attempts` (below). Fields you leave out aren't
checked.

- `when_matched` checks the recorded guard decision, and `reason` the branch
  or resume reason.
- `output: null` requires a supplied JSON null, not a missing output.
- Objects compare regardless of key order, arrays keep their order, and
  integer precision is kept.
- Expected outputs need string keys and finite numbers, and reject duplicate
  keys, YAML aliases and custom tags, with up to 64 levels of nesting.

Traces must be complete unless a scenario sets `require_complete: false` to
check a partial trace on purpose. Invalid definitions, simulation issues,
request errors, missing steps and mismatches always fail; unused-mock
warnings don't.

## Assert attempts

Root and item assertions accept `attempt_count` (0–25) and `attempts`. An
`attempts` list asserts the complete ordered sequence, length included; each
entry needs an `outcome` (`success`, `failure` or `timeout`) and can check a
failure's `http_status`. `attempts: []` asserts no attempts, and when you give
both fields their counts must agree. Assertions use the attempts observed,
not the configured maximum.

## Assert individual loop items

Add `expect_items`, alongside root `expect` or on its own:

```yaml
scenarios:
  - name: retry-first-contact
    input_file: input.json
    mock_item_attempts_file: item-attempts.json
    expect:
      sync: {state: resolved, output: [{updated: true}, null]}
    expect_items:
      sync:
        "0":
          state: mocked
          when_matched: true
          output: {updated: true}
          attempt_count: 2
          attempts:
            - {outcome: failure, http_status: 503}
            - {outcome: success}
        "1": {state: skipped, when_matched: false, attempt_count: 0, attempts: []}
```

Select items by loop name and zero-based index. Each selected item must appear
exactly once in the trace, and unknown loops, non-loop steps, invalid indexes
and empty expectations are rejected before simulation. A skipped or failed
item's slot in the loop output may be null while its own output is absent, so
assert the collected array on the loop separately. Reports name the failing
loop and item without echoing values.

## Check the suite

```sh
gregale workflow stored check --app billing --scenarios scenarios.yaml
```

The command needs login and simulation read scope for the app, and checks
integration bindings like an ordinary simulation. Suites can be YAML or JSON,
with strict field checking, up to 32 scenarios, 3 MiB of suite text and 24
MiB of simulation requests. Every file and expectation is checked before any
API request. Scenarios run one after another within a two-minute deadline,
and a failure doesn't stop later scenarios from reporting.

The report lists PASS or FAIL per scenario without printing sample values,
followed by [coverage hints](stored-workflows-coverage.md); `--json` returns
a structured report. Exit 0 means every scenario passed; a malformed suite,
failed assertion or request failure exits 1, so the command works as a CI
step.

## Review draft changes before publishing

```sh
gregale workflow stored diff --app billing --name approval-flow
```

This read-only command compares the saved draft with the published
definition: added, removed and modified fields across triggers and schedules,
step dependencies and guards, input mappings, outbound integration targets,
retry policies, waits and failure routes. Steps are matched by name, and
`/step_order` records changes to their order. Paths use JSON Pointer escaping
(`~0` for `~`, `~1` for `/`). Missing fields and explicit `null` stay
distinct.

The report shows both versions and whether automatic starts are on now; that
is the current state, not a prediction of what publishing does (use
`workflow stored pause` or `resume` to change it). A workflow never published
is labeled a first publication, and an unchanged definition reports no
changes. Values are never printed; export the definitions with
`workflow stored get --definition-out` and `--published` to see them.

## Check scenarios when you publish

```sh
gregale workflow stored publish --app billing --name approval-flow \
  --expected-version VERSION --scenarios scenarios.yaml
```

Use the version returned when you applied the definition. The command loads
the suite, fetches that saved draft, and requires the suite's definition to
have the same JSON content (key order and number formatting don't matter). A
different local definition or a stale version blocks publication, so you
can't check one definition and publish another. It shows the draft diff
first.

Scenarios run against the fetched draft with complete traces required, even
where a scenario sets `require_complete: false`. Validation issues, request
errors or failed assertions stop the publish request. After the checks pass,
the command fetches the draft again and compares it, then publishes with the
original expected version; the server rejects changes made after that recheck.
It never moves to a newer version on its own.

With `--json`, one report includes `checked_version`, `definition_hash`,
`checks`, `diff`, `publication_attempted`, `publication_outcome`, `published`
and, on success, a stored workflow summary.

| `publication_outcome` | Meaning |
| --- | --- |
| `not_attempted` | Checks or the draft recheck blocked publication |
| `confirmed` | Published |
| `rejected` | Validation, authorization or a conflict refused it |
| `unknown` | A transport or server failure prevented confirmation; check the stored workflow before retrying |

Exit 0 requires passing checks and confirmed publication. A conflict means
reloading the draft and checking again. Checking and publishing share a
two-minute deadline and need simulation read scope and publish permission.

This check is opt-in: publishing through the API or without `--scenarios`
doesn't run scenarios, unless the app
[requires publishing checks](stored-workflows-coverage.md#require-checks-for-dashboard-publishing).
Simulation doesn't prove real handler side effects or live event and callback
delivery; for that, see
[Verify a stored workflow against real handlers](stored-workflows-live-verification.md).

## Related

- [Find and require scenario coverage](stored-workflows-coverage.md)
- [Simulate a stored workflow with sample data and mocks](stored-workflows-simulate.md)
- [Save and run stored workflow test cases](stored-workflows-test-cases.md)
- [Test stored workflows](stored-workflow-testing.md)
