# Diagnose a failed production check

When a promoted release fails its production check, `gregale release
diagnose` reads the retained request, walks back through earlier promotions
to find the last release that passed, and offers a recheck, a rollback
review or a local reproduction of the failure.

## Find the first failing release

Start from the promotion attempt ID that the failed production check reports.

```sh
gregale release diagnose --app shop-api --from-promotion ATTEMPT_ID
```

The failed check prints this command when it captures the request ID. It
reads retained debugger evidence for the original request and deployment,
including after another release takes production traffic. In hosted MCP,
call `gregale_get_incident_bundle` with `app` and `promotion_attempt_id`
using the app's diagnostic consent. The result distinguishes a promotion
with no captured request ID from one whose evidence is unavailable.

Diagnosis follows up to 20 guarded production predecessors and compares
retained responses for the same GET path. A confirmed boundary shows the
nearest passing and first failing deployments with their HTTP statuses and
an exact `gregale release diff` command. A missing receipt, changed path, or
unavailable history leaves an inconclusive range with the evidence gap and
any known passing and failing bounds. The original failing request stays
attached to the diagnosis. Use `--json` for the `production_regression` object.

## Recheck a release with a missing check

When a promotion is retained and its GET observation is missing or used a
different path, diagnosis can offer a recheck of that exact deployment.

```sh
gregale release diagnose --app shop-api --from-promotion ATTEMPT_ID --recheck DEPLOYMENT_ID --fixture-file test-fixture.json
```

Replay runs the original GET on a private, expiring copy of the retained
single-process HTTP artifact. The copy receives the synthetic fixture JSON
in `GREGALE_API_SANDBOX_SEED`. With no fixture file, the value is `{}`.
Replay supports releases that start without a release command or dependent
workloads. It needs the platform's API sandbox provisioning and response
check services.

The result gives the source and isolated deployment IDs, HTTP status,
check time, and artifact pin. Use `--replay-id RUN_ID` to read a pending
or completed replay. Checked rollback requires an original production
observation. When a retained artifact is missing, the replay reports
`production_replay_artifact_unavailable`.

Hosted MCP returns `replay_check` with the action and exact deployment ID.
Call its returned `lookup` to follow the replay.

## Compare a recheck with the last passing release

When diagnosis identifies a last passing release and a retained release with
a missing check, it offers **Compare with last passing release**.

```sh
gregale release diagnose --app shop-api --from-promotion ATTEMPT_ID --recheck CANDIDATE_ID --compare-with BASELINE_ID --fixture-file test-fixture.json
```

Both sandboxes run the same GET with the same synthetic fixture. The receipt
shows each source and isolated deployment ID, the observed HTTP status or
blocker, and a release diff command. A missing artifact can block one side
while the other side still reports its result. The comparison uses two
developer app slots and the sandboxes expire automatically.

Use `--comparison-id COMPARISON_ID` with the same app and promotion attempt
to read both receipts. To retry an interrupted start, include the original
pair and fixture with the same comparison ID. Checked rollback still uses
the retained production observations.

## Restore the last passing release

When diagnosis confirms a boundary, follow its rollback review to pin the
last passing deployment and the original failed promotion.

```sh
gregale release rollback --app shop-api --from-promotion ATTEMPT_ID --to-last-passing DEPLOYMENT_ID
```

The review shows the exact release pair, the retained passing GET, and the
rollback preflight. After confirmation and any required approval, Gregale
checks the evidence and serving release again before accepting the rollback.
If records are missing or traffic has moved, review the latest diagnosis.
After cutover, the original GET must return 2xx from the exact restored
release. Run the same command with the same reason to resume.

In hosted MCP, use the incident bundle's `rollback_review` call to
`gregale_plan_rollback`, followed by `gregale_apply_rollback` with its
`plan_id`. The operation receipt tracks routing and verification.

## Reproduce the failure locally

For a confirmed production boundary, diagnosis prints a repair command for
the first failing release. It carries that release's promotion attempt,
Git commit, workload directory, and recorded GET. It works after rollback
while the failure receipt and source are retained. The JSON field
`first_failing_repair` contains the same details and `start_repair_command`.
If diagnosis is inconclusive, see the recorded evidence gap.

A completed replay comparison also offers **Start repair** when the baseline
returns 2xx and the candidate returns 5xx on the same GET. Open the candidate
checkout with its comparison ID.

```sh
gregale release repair --app shop-api --from-comparison COMPARISON_ID --path ../shop-repair
gregale release repair --app shop-api --from-comparison COMPARISON_ID --path ../shop-repair --check-fix
```

Gregale retrieves the pinned fixture for both runs and passes it to the local
HTTP app as `GREGALE_API_SANDBOX_SEED`. The first run checks for the
candidate's replayed status. After editing, `--check-fix` records the
Git tree that returned 2xx for the same GET and fixture.

For a historical production failure, use its promotion attempt.

```sh
gregale release repair --app shop-api --from-promotion ATTEMPT_ID --path ../shop-repair
gregale release repair --app shop-api --from-promotion ATTEMPT_ID --path ../shop-repair --check-fix
```

Gregale prepares a separate checkout at the failed release's GitHub commit and
runs the recorded GET against a local server. A successful reproduction returns
the recorded HTTP status, even after a newer release takes production traffic.
Use `--source` to choose a local repository or `--fetch` to retrieve the pinned
commit from GitHub. Supply test values with `--env-file` on each run when needed.

After editing the checkout, use `--check-fix` to require a 2xx response from the
same path. Both repair paths support GitHub-backed HTTP releases with one
workload and report the tested Git tree.

## Related

- [Repair a failed production release](github-production-repair.md)
- [Promote and roll back staged production releases](github-production-promotion.md)
- [Stage production releases from GitHub](github-staged-production.md)
- [PR preview environments](preview-environments.md)
