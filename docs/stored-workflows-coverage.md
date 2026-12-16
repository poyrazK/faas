# Find and require scenario coverage

`gregale workflow stored check` reports which paths of a stored workflow your
scenarios never reached: an untried guard outcome, a failure handler, a wait
timeout, a retry. Turn the gaps into starter scenarios, then require coverage
before a release, either per command or for every dashboard publication of the
app.

## Read coverage hints

Hints follow the scenario results in `workflow stored check`. The JSON report
has a `coverage_hints` array with stable `step`, `code` and `message` fields;
checked publishing includes it under `checks.coverage_hints`. By default hints
are advice: they don't change the result or block publishing.

Coverage comes from the root step and loop item traces of passing scenarios;
expectations you declared and unused mocks don't count. Hints point out:

- guards without both a matched and a skipped outcome;
- failure routes whose handler never ran after a final failure;
- event and callback waits without a mocked success;
- wait timeout routes without a mocked timeout;
- retry policies allowing several attempts without an observed second attempt
  (a pending retry alone doesn't count);
- loops without an empty-collection scenario or a multiple-item scenario, and
  loop item actions without both guard outcomes.

Item action hints use `loop-name/action`, since a `for_each` has one unnamed
action, and outcomes are combined across items and scenarios within the same
loop. A passing scenario with `mock_item_attempts_file` that reaches a second
attempt clears a per-item retry hint. Hints describe observed paths, not how
complete your assertions are, and reports leave out input, output and mocked
error values.

## Generate starter scenarios

```sh
gregale workflow stored check --app billing --scenarios scenarios.yaml --suggest
gregale workflow stored check --app billing --scenarios scenarios.yaml \
  --suggest --suggest-out review-scenarios.yaml
```

After checking the suite, `--suggest` writes `scenario-suggestions.yaml` next
to it, or the path in `--suggest-out`. Existing files and symlinks are
refused, and the new file is private (0600). With no hints, no file is
written. Writing suggestions doesn't change the result: a failing suite still
exits unsuccessfully.

The generated YAML points at the original definition by absolute path and
adds root or item expectations for the missing guard outcomes, failure
handlers, wait outcomes, retry attempts and loop cases. Comments give starter
JSON for the mock files. Input and mock paths start with `TODO-`: create those
files, replace the `TODO_REPLACE` outputs, and adapt inputs, mocks and
expectations before running the new scenarios. Suggestions aren't verified
simulations, and existing sample values are never copied. A file holds up to
32 suggestions; the summary and the JSON `suggestions` object report the
destination, count and remaining hints. Run the finished scenarios and check
coverage again.

## Require coverage

```sh
gregale workflow stored check --app billing --scenarios scenarios.yaml --require-coverage
gregale workflow stored publish --app billing --name approval-flow \
  --expected-version 7 --scenarios scenarios.yaml --require-coverage
```

With `--require-coverage`, remaining hints that aren't excluded fail the
check, or stop publishing before the publish request. On `publish` the flag
needs `--scenarios`, and the draft version and complete-trace checks still
apply. Combine it with `--suggest` to write starters even when the gate
fails.

## Exclude a path on purpose

```yaml
coverage_exclusions:
  - step: approval
    code: wait_timeout_missing
    reason: Timeout behavior is covered by the integration suite.
  - step: sync/action
    loop: sync
    code: guard_skip_missing
    reason: This item branch is exercised by an external integration test.
```

Each exclusion must match a configured hint path and give a single-line reason
of up to 512 bytes. Item action exclusions need their `loop`; root exclusions
leave it out. Unknown paths, misspelled codes and duplicates are rejected
before any API call. An exclusion stays valid once the path is covered, but is
rejected if a later definition removes the path.

Reports show exclusion reasons and a separate coverage result. JSON includes
`coverage.required`, `coverage.passed`, `coverage.remaining` and
`coverage.exclusions` (under `checks.coverage` for checked publishing).
Original hints stay visible, while suggestion files skip excluded paths.
Exclusions never hide failed assertions, invalid definitions, simulation
issues or incomplete traces.

## See the checks behind a published revision

Publishing with `--scenarios` saves a server-verified check summary with the
published revision. `gregale workflow stored revisions show` displays its
checked draft version, definition hash, check time, scenario results,
coverage status and exclusions; JSON output includes `check_evidence`. The
server evaluates the assertions and coverage itself and validates them against
the saved draft when it publishes. Older evidence reported by a client stays
marked as unverified.

The summary leaves out sample inputs, mock outputs, mocked errors and failure
messages. Scenario names and exclusion reasons are stored as written, so keep
secrets out of them. Evidence covers up to 32 passing, complete scenarios, 256
exclusions and 128 KiB, and its check time must be within the past day (with
five minutes for clock skew). Restoring a revision copies its definition into
a draft, and publishing that draft needs fresh checks to record new evidence.

## Require checks for dashboard publishing

An app can require checks for every dashboard stored workflow publication:

| Mode | Publishing requires |
| --- | --- |
| `optional` (default) | Nothing; plain publishing works |
| `scenarios` | A server-issued receipt for complete, valid scenarios with passing assertions |
| `coverage` | The same, plus every coverage path observed or excluded with a reason |

```sh
gregale workflow stored policy publish --app billing
gregale workflow stored policy publish --app billing --mode coverage --expected-version 0
gregale workflow stored publish --app billing --name paid-invoice --expected-version 7 --scenarios scenarios.yaml
```

Changing the mode needs an admin credential and the current policy version,
and invalidates existing receipts, even when switching back. Credentials with
`deploy:write` can request checks and publish but can't weaken the policy;
checked CLI publishing also needs `apps:read`. The policy covers dashboard
stored workflows; YAML deployment is a separate release path.

Checked publishing reads the policy and enforces required coverage even
without `--require-coverage`. It reports local failures, then sends the suite
to `POST /v1/apps/{slug}/workflows/stored/{name}/publish-check`. The server
simulates the saved draft again and evaluates root and item assertions and
coverage; every scenario needs at least one assertion. Invalid exclusions,
incomplete traces, failed assertions and mismatched definitions get no
receipt.

A receipt expires after 30 minutes and is bound to the app, the stored
workflow, the draft hash and version, your account or API key, and the policy
version. Changing the draft, publishing, restoring, or deleting and
recreating the workflow makes it stale, and each new check replaces your
previous receipt.

## Related

- [Check stored workflow scenarios from the CLI](stored-workflows-scenarios.md)
- [Simulate a stored workflow with sample data and mocks](stored-workflows-simulate.md)
- [Gate CI on stored workflow suite evidence](stored-workflows-ci-gate.md)
- [Test stored workflows](stored-workflow-testing.md)
