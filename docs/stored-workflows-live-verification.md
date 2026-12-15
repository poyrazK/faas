# Verify a stored workflow against real handlers

Run one saved test case as a real run of the **published** stored workflow on
the app's current live default deployment, then check the run against the
case's live assertions. Unlike mock test cases, a live verification calls
your handlers and connected services and can perform real actions.

Before you opt in, give the case synthetic input and point its integrations at
test credentials. Live verification is app-scoped for now: apps that need a
platform-tenant identity are blocked.

## Add live assertions to a case

In **Guided test cases**, open **Live expectations for this case** and choose
**Add live assertion**. Select a workflow step and its expected real state,
output or attempt count; a loop action also takes an item index. **Open live
assertion** edits another assertion and **Remove live assertion** removes
one. **Expected live run state** defaults to succeeded and can expect failed
or dead instead. A new assertion checks nothing until you choose a check.

Live assertions are separate from the mock assertions:

- An output of `null` asserts null; unchecking output skips that check.
- A blank attempt count skips the check, and zero asserts no attempts. Counts
  include attempts from resumed execution, up to 425.
- Invalid fields keep the selected assertion and your values so you can fix
  them.
- Editing, duplicating or moving between cases never starts a run.

Apply the case changes and choose **Save test data** to keep the live checks.
**Disable live verification for this case** removes its live expectations
locally; save test data to keep that. It doesn't cancel a run that was
already admitted.

## Edit live assertions as JSON

Apply your changes, switch to **Advanced test JSON** and edit the case's
`live` property:

```json
{
  "expected_run_status": "succeeded",
  "expectations": [
    {"step": "collect", "state": "succeeded", "attempt_count": 1},
    {"step": "deliver", "state": "succeeded", "output": null}
  ]
}
```

Set `live: null`, or leave it out, to turn live checks off. Live step states
are `succeeded`, `failed`, `dead` or `skipped`; `mocked` is invalid.
`expected_run_status` defaults to `succeeded` and can be `failed` or `dead`; a
cancelled run always fails verification. Loop assertions use
`step: "batch/action"`, `loop: "batch"` and a zero-based `item_index`.
Explicit `null` outputs and zero attempt counts are checked; leaving a field
out skips it. Switching back to guided cases keeps this object.

## Start a live verification

Under **Verify a saved case with real handlers**, review the published
revision and deployment, choose a saved case, confirm real actions and select
**Start live verification**. Save test edits first. Starting freezes the case,
its assertions, the published revision and the code deployment together; if
any of them changed since you loaded the page, the request is rejected before
a run is created. Only the case's `input` is used: mock outcomes never
control real execution.

## Follow the run and check the result

While the verification is open, the page updates automatically through the
queued, running and waiting states, and checks the frozen assertions once the
run finishes. Only the result panel changes; unsaved editor text stays, even
if it is invalid JSON.

Automatic updates poll every 3 seconds, time out after 10 seconds and stop
after 100 requests. They pause while the page is hidden, and stop when the run
finishes, when you leave, or on a sign-in, permission or network failure.
**Resume automatic updates** follows the same run again.

**Check live results** refreshes the selected run on demand, and works as a
plain form without JavaScript. A check compares the run's recorded final
outcome with the frozen assertions and saves the result. It never starts a new
run, retries a handler or applies later edits to the expectations. A running
or waiting run has no verdict yet; after a resume, check again once the run
finishes. Reports name the fields that failed without showing expected or
actual output or errors. Use the run inspector for full diagnostics.

## Read the history

Verification history stays when you reopen the page. Changing the case, the
published revision or the live deployment marks results outdated. A result
counts for the current target only when `outdated` is `false` and
`report_current` is `true`; `report_current` means the report still matches
the run's current status, update time and resume count. Draft or
automatic-start changes don't invalidate results for an unchanged published
case.

Clearing saved test data also removes the frozen live expectations and
verification summaries. Runs that were already admitted keep the normal
workflow controls and retention. Live reports are separate from publishing
receipts.

## Use the API

- `GET /v1/apps/{slug}/workflows/stored/{name}/live-verifications` returns the
  current target IDs and up to 20 recent verifications.
- `POST` to the same path with a stable `Idempotency-Key` and
  `{expected_version, expected_published_version, expected_deployment_id, case_name, confirm_real_actions: true}`
  admits one case.
- `GET .../live-verifications/{run_id}` reads a retained record, and
  `POST .../live-verifications/{run_id}/check` checks its result.

Repeating an identical request returns the original run, even after a
publish, a case edit or an outage; a changed request with the same key
conflicts. History and idempotency follow workflow run retention. The Go,
Node and Python SDKs expose all four operations.

| Limit | Value |
| --- | --- |
| Live assertions per case | 128, and 3 MiB |
| Real input, and each expected output | 1 MiB |
| Start request | 4 KiB |
| Report | 128 KiB |

Saved test data limits and real execution quotas still apply.

## Related

- [Verify a deployed stored workflow from CI](stored-workflows-verify-from-ci.md)
- [Run and compare live verification suites](stored-workflows-live-suites.md)
- [Save and run stored workflow test cases](stored-workflows-test-cases.md)
- [Test stored workflows](stored-workflow-testing.md)
