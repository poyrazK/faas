# Gate CI on stored workflow suite evidence

Fail a CI job unless a candidate live verification suite passed and didn't
regress against a baseline suite. The gate only reads retained results: run
and check the suites first, from the
[dashboard](stored-workflows-live-suites.md) or the
[CLI](stored-workflows-verify-from-ci.md).

## Fail CI when a suite fails or regresses

Pin the candidate's complete target:

```sh
gregale --non-interactive workflow stored live gate --app billing --name paid-invoice \
  --baseline 00000000-0000-4000-8000-000000000010 \
  --candidate 00000000-0000-4000-8000-000000000011 \
  --expected-version 7 --expected-published-version 4 \
  --expected-deployment-id 00000000-0000-4000-8000-000000000002 \
  --json > stored-workflow-gate.json
```

To gate against a named baseline such as `production` instead of a suite ID,
see [Promote, use and retire named baselines](stored-workflows-baselines.md).

The `strict_v1` policy passes only when:

- every candidate case passed;
- the candidate is still current and matches the expected saved version,
  published revision and deployment;
- the comparison has no regressions, no unknown or incompatible matches, and
  no removed baseline cases.

Recoveries and passing added cases are allowed. The baseline's original
reports still count while they describe their runs.

| Exit | Meaning |
| --- | --- |
| 0 | The evidence satisfies the policy. |
| 1 | The current candidate has failed assertions, including unchanged failures; also invalid local options. |
| 7 | Inconclusive: wrong or outdated candidate target, incomplete or incompatible evidence, or removed baseline coverage. |
| 2 / 3 / 4 / 5 / 6 | Authentication / infrastructure or protocol / unavailable records / conflict / permission denied. |
| 130 | Interrupted. |

A wrong or outdated candidate target takes precedence over its old verdict.
For a current target, a known failure takes precedence over other gaps, and
every reason stays visible. A pending added case also blocks a pass. The gate
reads the comparison once, with a ten-second deadline, and never starts cases,
checks assertions, resumes workflows or advances suites.

JSON reports use `schema_version: 1` and include `policy`, `app`, `name`,
`baseline_id`, `candidate_id`, `expected_target`, `outcome`, `exit_code`,
`message`, `reasons`, `candidate_passed`, `candidate_failed` and the
`comparison`. Outcomes are `passed`, `failed`, `inconclusive`, `error` or
`interrupted`. Once options parse, request errors also produce this report,
with an RFC 7807 diagnostic on standard error. Reports contain no private
inputs, outputs or assertion values.

## Use the GitHub Actions example

The [GitHub Actions example](../examples/stored-workflow-ci/README.md)
installs a pinned CLI, reads existing suite evidence with an app-read token,
keeps nonzero exit codes and uploads the JSON report even when the gate fails.
It doesn't run real actions. The gate doesn't enforce publishing or
deployment, set a maximum evidence age by default, or certify cases that were
never selected, and retention still applies to suites and their runs.

## Require cases with a policy file

To require coverage even when both suites leave out the same saved case,
commit a policy and pass `--policy stored-workflow-gate-policy.json`:

```json
{"version":1,"required_cases":["paid-invoice","declined-payment"]}
```

Required names must match the candidate's selection exactly. A missing case
adds `required_cases_missing` and the gate is inconclusive (7); failed
assertions in the current candidate still exit 1 first. A policy lists 1–32
unique case names in at most 16 KiB. Invalid policies, unknown or duplicate
fields and trailing JSON fail locally before any API request.

The report adds `coverage_policy`, `policy_hash` (SHA-256 of the canonical
JSON with sorted names; whitespace and list order don't change it) and
`missing_required_cases` when any are missing. Without `--policy`, the gate
requires nothing beyond the selected suites.

## Limit evidence age

Policy version 2 adds a maximum candidate age:

```json
{"version":2,"required_cases":["paid-invoice","declined-payment"],"max_candidate_age_seconds":3600}
```

`max_candidate_age_seconds` is a positive integer and is part of the policy
hash; version 1 rejects it. Age runs from the oldest candidate run's
`created_at` to the CLI's own clock, so it covers the whole suite. Checking
assertions or reading a fresh comparison doesn't reset it. The baseline has no
age limit.

| Reason | When | Result |
| --- | --- | --- |
| `candidate_evidence_stale` | Age is greater than the limit (exactly the limit passes) | Inconclusive (7), even if the candidate also failed |
| `candidate_evidence_future` | A run was created in the future | Inconclusive (7) |
| `candidate_evidence_age_unavailable` | A run timestamp is missing | Inconclusive (7) |

Version 2 reports include `evidence_age` with `evaluated_at`,
`oldest_run_created_at`, `age_seconds` and `max_age_seconds` when at least one
timestamp is known. Keep the CI host's clock in sync: future timestamps fail
with no allowance for skew. A long suite may need a larger age budget or a
fresh run.

## Related

- [Promote, use and retire named baselines](stored-workflows-baselines.md)
- [Run and compare live verification suites](stored-workflows-live-suites.md)
- [Verify a deployed stored workflow from CI](stored-workflows-verify-from-ci.md)
- [Test stored workflows](stored-workflow-testing.md)
