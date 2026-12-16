# Verify a deployed stored workflow from CI

Run saved test cases against real handlers from a CI job with
`gregale workflow stored live`: one case, or an ordered suite that can resume
after a timeout. Each case runs the published stored workflow on the live
default deployment and can perform real actions, so review the synthetic
cases and their integrations first. The dashboard flow is described in
[Verify a stored workflow against real handlers](stored-workflows-live-verification.md).

Authenticate the job with `GREGALE_TOKEN`, and set `GREGALE_API_URL` to use a
different API endpoint.

## Pin the target

Read the current published revision, default deployment and recent
verification IDs:

```sh
gregale workflow stored live list --app billing --name paid-invoice --json
```

Read the saved stored workflow version with `gregale workflow stored get`.
Every start names all three versions, so a change between your review and
the start is refused instead of verifying something else.

## Verify one case

```sh
gregale workflow stored live start --app billing --name paid-invoice \
  --case synthetic --expected-version 7 --expected-published-version 4 \
  --expected-deployment-id 00000000-0000-4000-8000-000000000002 \
  --idempotency-key deploy-42-synthetic --confirm-real-actions \
  --json > verification-start.json
```

`start` succeeds once the run is admitted. Keep its JSON as an artifact before
waiting: `.verification.run_id` is the admitted run, and
`gregale workflow stored live show --app billing --name paid-invoice --run RUN_UUID`
inspects it. To require a current passing verdict in a later step, reconnect
to the same run:

```sh
gregale workflow stored live wait --app billing --name paid-invoice \
  --run RUN_UUID --timeout 10m --poll-interval 3s \
  --json > verification-result.json
```

For a one-step job, add `--wait` (and optional wait settings) to `live start`.
`live check --app billing --name paid-invoice --run RUN_UUID` checks the result
once: a queued, running or waiting run returns a pending result instead of
waiting.

`wait` defaults to 5 minutes and accepts up to 1 hour. It polls every 3 seconds
(1 second to 1 minute) and gives each request 10 seconds. A failed request
stops it; reconnect once the problem is fixed. If `start` couldn't confirm
admission, retry with the **same target flags and idempotency key**. The CLI
never refreshes the target or makes up a new key.

## Read exit codes

`check` and `wait` exit 0 only for a passing report with
`report_current=true` and `outdated=false`. A case that deliberately expects a
failed or dead run can still pass. `start` without `--wait`, `list` and `show`
succeed when their own request does; they aren't assertion gates.

| Exit | Meaning |
| --- | --- |
| 0 | Passing, current report |
| 1 | Failed assertions, pending check, no verdict available, or outdated target |
| 2 / 3 / 4 / 5 / 6 | Authentication / infrastructure (including a request timeout) / missing or expired record / conflict / permission denied |
| 124 | The wait deadline passed |
| 130 | Interrupted by SIGINT or SIGTERM |

A timed-out or interrupted run keeps going. The result keeps its last
observation and a ready-to-run reconnect command.

JSON results use `schema_version: 1` with `app`, `name`, `outcome`,
`exit_code`, `message` and optional `run_id`, `verification` and `reconnect`.
Outcomes are `accepted`, `observed`, `passed`, `failed`, `pending`,
`outdated`, `unavailable`, `error`, `timed_out` or `interrupted`. Standard
error carries RFC 7807 diagnostics for request failures. Reports contain
IDs, states and the names of mismatched fields, never input or output bodies,
expected values or raw errors.

## Run a live verification suite from CI

Run up to 32 saved cases, in the order you list them, against one frozen
target:

```sh
gregale workflow stored live run --app billing --name paid-invoice \
  --case happy --case expected-failure \
  --expected-version 7 --expected-published-version 4 \
  --expected-deployment-id 00000000-0000-4000-8000-000000000002 \
  --idempotency-key deploy-42-suite --journal suite-progress.json \
  --confirm-real-actions --timeout 15m --json > suite-result.json
```

The CLI validates every case first, then starts them one at a time: each case
must pass before the next one starts. A failed assertion, or a result that is
unavailable or outdated, stops the suite. Pending runs are followed until the
overall deadline. At the end the CLI reads every run and the target again, so
a run that changed after it passed can't count toward success.

The deadline defaults to 5 minutes and goes up to 1 hour; polling and request
timeouts match `wait`. Stopping on a timeout or interruption doesn't cancel
admitted runs, and the command never retries, continues or cancels a workflow.

With `--json`, the report has `schema_version: 1`, `outcome`, `exit_code`, the
target, a `summary` (`selected`, `passed`, `failed`, `pending`, `not_started`,
`unresolved`), the ordered `cases` and a `resume` command. Gate on the exit
code and top-level outcome: passing rows in a stopped report don't make the
suite a success. Exit 0 means every selected case passed; failed assertions
exit 1, request failures 2–6, the overall timeout 124 and interruption 130.

## Resume a live verification suite

Keep `suite-progress.json` as a private CI artifact, even after a timeout or
failure. It records the selection, each case's admission key, accepted run IDs
and safe observations, and nothing from sample inputs, outputs or
credentials. Restore its permissions to `0600` if your artifact store changes
them. Only one CLI process can use a journal at a time, so keep the journal
and its `.lock` file in place while a command runs.

```sh
gregale workflow stored live run --resume suite-progress.json \
  --confirm-real-actions --timeout 15m --json > suite-result.json
```

Resume checks the recorded runs again and can start the remaining cases. It
needs the original API endpoint, app and target, and accepts no new case or
target flags. A missing accepted run stops the suite instead of being
replaced. An unconfirmed admission is retried with its original request and
key, but not after 24 hours. Replays depend on the server's verification
records, so keep them retained while you recover a suite.

## Share suite results with the team

Add `--share` when you create a CLI suite to keep its selection and run links
in the app dashboard:

```sh
gregale workflow stored live run --app billing --name paid-invoice \
  --case happy --case expected-failure \
  --expected-version 7 --expected-published-version 4 \
  --expected-deployment-id 00000000-0000-4000-8000-000000000002 \
  --idempotency-key deploy-42-suite --journal suite-progress.json \
  --share --confirm-real-actions --json > suite-result.json
```

The suite then appears under **Shared live verification suites** on the
stored workflow's page, and the JSON result includes a stable
`shared_suite_id`. The journal remembers that the suite is shared: resume
with the original `--resume suite-progress.json --confirm-real-actions`
command, without `--share` or new selection flags. Shared history contains no
admission keys, sample inputs, output values or frozen assertions.

The CLI saves the shared selection before starting cases and links each run
after recording it in the journal. If sharing fails, no further cases start;
a run already admitted may continue. Resume once the failure is fixed.

Shared history keeps 100 recent suites per stored workflow and lists the
newest 20; older retained suites stay reachable by ID. A suite doesn't extend
how long its verification records are kept. Clearing saved test data or
deleting the stored workflow removes shared suite history.

Clients can save suite metadata with
`PUT /v1/apps/{slug}/workflows/stored/{name}/live-suites/{suite_id}`, read it
with `GET` on the same path, or list the collection. Send a stable UUID,
`expected_version`, `expected_published_version`, `expected_deployment_id` and
the ordered `cases: [{name, run_id?}]`, up to 32 cases and 16 KiB. A run ID
must be a verification of the same frozen case and target. The selection and
existing run links can't be replaced, and saving never runs anything. The Go,
Node and Python clients expose these calls.

## Related

- [Gate CI on stored workflow suite evidence](stored-workflows-ci-gate.md)
- [Run and compare live verification suites](stored-workflows-live-suites.md)
- [Verify a stored workflow against real handlers](stored-workflows-live-verification.md)
- [Test stored workflows](stored-workflow-testing.md)
