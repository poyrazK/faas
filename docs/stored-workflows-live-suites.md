# Run and compare live verification suites

Run several saved cases against real handlers as one suite from the stored
workflow's page, then compare two suites to see what a new deployment broke
or fixed. Suites call your real deployed handlers and connected services.

## Run a suite from the dashboard

After saving cases with live expectations, open **Shared live verification
suites** and choose **Run saved cases as a live suite**. Select cases in the
order shown and review the published revision and deployment displayed above
them. Save any editor changes, confirm real actions and select **Start live
suite**.

The page checks each finished case before starting the next. It stops on a
failed, outdated or unavailable result and waits for pending workflows.
Progress and run IDs are stored on the server, so refreshing or reopening
the suite only reads them. Confirm **Continue suite** to check those same runs
and start the remaining cases. Failed or expired runs are never replaced
behind your back; to resume one failed workflow, use that run's own
[recovery controls](stored-workflow-recovery.md#resume-after-a-terminal-failure).

Keep the page visible while the suite advances. Hiding or leaving the page,
choosing **Stop advancing this suite**, a request error or the 100-request
polling limit stops it; admitted workflows keep running. Reopen the suite and
confirm continuation when you're ready. Without JavaScript, each **Continue
suite** submission checks results and starts at most one more case. The
dashboard never takes over a suite run from the CLI.

## Start and advance suites through the API

`POST .../live-suites/{suite_id}/start` with `expected_version`,
`expected_published_version`, `expected_deployment_id`, the ordered case
names in `cases` and `confirm_real_actions: true` starts a suite. Use a UUIDv7
created within the last ten minutes (up to 30 seconds ahead of server time is
accepted), and resend the same ID and body after a lost response. Repeating
an identical start only reads progress. `POST .../live-suites/{suite_id}/advance`
with `confirm_real_actions: true` continues it. Continuing never recreates a
missing suite. The Go, Node and Python SDKs expose both calls.

Suite history keeps up to 100 suites per stored workflow. Recent dashboard
starts stay protected while they can still be admitted, so new suites wait
rather than push them out when every slot is protected.

## Compare two suites

Open a retained suite under **Shared live verification suites** and use
**Compare live suites** to choose a baseline. The selected suite is the
candidate; **Swap baseline and candidate** reverses them. Each side shows its
saved revision, deployment and the original verification runs. Dashboard
suites and shared CLI suites can be compared.

Cases are matched by name and must have the same frozen definition and saved
case to compare results:

| Result | Meaning |
| --- | --- |
| **regression** | Passed in the baseline, fails in the candidate |
| **recovery** | Failed in the baseline, passes in the candidate |
| **unchanged** | Same passing or failing result |
| **incompatible** | The definition, input, mocks or assertions changed, even under the same name |
| **added** / **removed** | Selected by only the candidate or only the baseline |
| **unknown** | Pending, not started, missing, unchecked or stale |

Older deployments are labelled historical but keep their valid results.
Resuming a run invalidates its old report until it's checked again, and an
expired record keeps its run link but can't establish pass or fail. Zero
regressions alone doesn't mean the candidate passed.

Comparing and refreshing only read retained records: they never run
handlers, check assertions, resume workflows or continue a suite. A
comparison doesn't enforce a CI or release gate; for that, see
[Gate CI on stored workflow suite evidence](stored-workflows-ci-gate.md).

```text
GET /v1/apps/{slug}/workflows/stored/{name}/live-suites/{candidate_id}/compare/{baseline_id}
```

Go `CompareStoredWorkflowLiveSuites`, Node `compareStoredWorkflowLiveSuites`
and Python `compare_stored_workflow_live_suites` expose the same read. Both
suites and their runs are read in one database snapshot. The response holds
per-case results and counts for up to 64 cases, without inputs, outputs,
assertion values or admission keys. A suite removed by retention returns not
found.

## Related

- [Verify a deployed stored workflow from CI](stored-workflows-verify-from-ci.md)
- [Gate CI on stored workflow suite evidence](stored-workflows-ci-gate.md)
- [Promote, use and retire named baselines](stored-workflows-baselines.md)
- [Test stored workflows](stored-workflow-testing.md)
