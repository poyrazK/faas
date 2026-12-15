# Save and run stored workflow test cases

Save named test cases with a stored workflow's draft, each with its own input,
mock outcomes and step assertions, and rerun them against the saved draft
whenever it changes. Test cases simulate the workflow with mocks; they never
call your handlers or start real runs.

## Write test cases in the dashboard

Open the stored workflow and use **Guided test cases** to add, duplicate,
rename and remove cases. Open a case to edit its input and mocks, choose a
workflow step to assert on, and check its expected state, output or attempt
count. Then choose **Apply case changes**.

- For a loop action, select the item index, starting at zero.
- An output of `null` asserts null; unchecking output skips that check.
- A blank attempt count skips the check, and zero checks that no attempts
  happened.
- A new assertion checks nothing until you choose a check.

Moving between cases applies pending edits locally. **Save test data**
stores the sample and the cases; adding or removing them in the editor alone
writes nothing.

To edit complete scenarios, apply your changes, switch to **Advanced test
JSON** and choose **Apply editor mode**. Advanced condition, reason, detailed
retry assertions and per-item mocks survive later guided edits. Input, mocks
and expected output stay JSON, so structured data stays exact.

## Keep test data synthetic

Edit **Sample and mocks** and the named cases, then choose **Save test data**.
The sample, mock outcomes and expected values are stored with the draft and
can be read by anyone allowed to read the app, so use synthetic data. Keep
credentials in managed integrations. Real run or webhook payloads are never
copied into saved tests.

## Run the saved cases

**Run saved test cases** simulates every saved case against the current saved
draft. It reports each case and assertion, including the observed step state,
and keeps going after a failed case.

- An assertion on an unknown or removed step is reported as
  `invalid_expectations`.
- A failed step result names the fields that didn't match: missing or
  ambiguous step, state, reason, condition result, output, attempt count or
  retry outcomes. Expected and observed values aren't shown.
- Saved result summaries leave out inputs, outputs and raw errors. Rerun an
  older result to see its field details.

Results stay when you reopen the page, and are marked outdated when the
definition, sample, mocks or expectations change. Publishing and pausing
automatic starts don't make unchanged results outdated. Results describe mock
simulations: they don't prove that deployed handlers, integrations or
provider responses work. To check those, see
[Verify a stored workflow against real handlers](stored-workflows-live-verification.md).

## Save in the right order

Save a changed definition first, then save changed test data, before you run
saved tests or publish. Saving test data advances the draft revision, rejects
stale writes and invalidates older publishing receipts. Running tests stores
results without advancing the revision, moving schedule cursors or starting
real actions. **Check and publish** still runs fresh server checks for a new
receipt; a saved report never grants permission to publish.

**Clear saved test data** asks for confirmation, then removes the saved
sample, cases and report. The editor keeps its unsaved text until you leave
the page.

## Use the API

- `PUT /v1/apps/{slug}/workflows/stored/{name}/tests` with
  `{expected_version, suite: {sample, cases}}` saves test data;
  `suite: null` clears it.
- `POST /v1/apps/{slug}/workflows/stored/{name}/tests/run` with
  `{expected_version}` runs the saved cases.
- Stored workflow reads return optional `test_suite` and `test_report`
  fields.

Test data doesn't include the definition: a run always uses the saved draft.

| Limit | Value |
| --- | --- |
| Cases | 32, each with a unique name |
| Sample or one simulation | 3 MiB |
| All cases together | 24 MiB |
| Whole suite | 27 MiB |
| Assertions per case | 4,096 |
| Step summaries kept per case | 1,024, with truncation marked |

## Related

- [Verify a stored workflow against real handlers](stored-workflows-live-verification.md)
- [Simulate a stored workflow with sample data and mocks](stored-workflows-simulate.md)
- [Check stored workflow scenarios from the CLI](stored-workflows-scenarios.md)
- [Test stored workflows](stored-workflow-testing.md)
