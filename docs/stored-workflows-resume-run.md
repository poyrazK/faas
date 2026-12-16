# Resume or cancel a failed stored workflow run

Resume a failed or dead run once its cause is fixed, for example after a
provider outage or a change to an integration's settings. A resume keeps the
run's results so far and runs only the failed actions again. You can also
cancel a run that is still active.

Check first whether the run can be resumed: see
[Diagnose a failed stored workflow run](stored-workflows-diagnose-run.md).

## How a step retries before it fails

App handler steps retry HTTP 408, 425 and 429 within the step's configured
attempts. A `Retry-After` header (seconds or an HTTP date) lengthens the
normal backoff, up to one hour, and holds across scheduler restarts. Other
4xx responses, such as validation or authorization errors, fail the step
straight away. Every attempt sends the same step idempotency key, so app
handlers must deduplicate their side effects.

## Resume or cancel from the dashboard

Open the run from **Recent runs**. When the **Recovery preview** shows the run
can be resumed, review the steps it would reopen, confirm that those steps may
perform real actions again, and choose **Resume failed run**. The server
checks again that the run can be resumed and admitted, and that its resume
count still matches the preview, so a stale or concurrent request can't start
a second continuation. Submitting the same form again returns its first
result. If the resume fails, refresh the run and confirm again.

To stop an active run, expand **Cancel this run**, confirm, and choose
**Cancel run**. Cancellation applies to the run as it is now, including a
continuation admitted after you opened the page. Actions that already ran
aren't undone, and active work can take time to stop. A finished run is left
as it is.

Resume and cancel need write access, a verified email and a separate
confirmation of the action.

## Resume with the CLI

`gregale workflow status` shows the run's current resume count. Pass that
count to `gregale workflow resume`:

```sh
gregale workflow status 00000000-0000-4000-8000-000000000001
gregale workflow resume 00000000-0000-4000-8000-000000000001 --expected-resume-count 0 --idempotency-key invoice-batch-resume-1
gregale workflow resumes 00000000-0000-4000-8000-000000000001
```

If a request times out, repeat it with the same count and key.
`gregale workflow resumes` lists the run's continuation history.

## Resume with the API

Read `GET /v1/workflows/runs/{id}` and send its current `resume_count`:

```http
POST /v1/workflows/runs/{id}/resume
Idempotency-Key: invoice-batch-resume-1
Content-Type: application/json

{"expected_resume_count":0}
```

The response is the queued run with `resume_count: 1`. Retry a lost response
with the same idempotency key. Each new continuation must send the latest
count, and when two requests send the same count, only one wins.

A run can be resumed up to 16 times, and a resumed run counts against the
normal active-run quota. Resuming needs a live default deployment, an eligible
account and app, valid integration bindings, and the workflow runtime turned
on.

## What a resume keeps

- Successful actions and batch items keep their results.
- Failed actions get a fresh retry budget; attempt numbers keep counting up.
- A failed batch picks up at its failed item and processes the remaining
  items in their saved order.
- The workflow definition, inputs and guard decisions stay as they were.
  Publishing a new definition doesn't change the run.
- App actions keep the handler deployment the run started on, across retries
  and resumes. Older runs that were never pinned keep best-effort routing, and
  diagnostics label them. To run newly deployed code, start a new run.

Each action reuses its idempotency key on every retry and resume, so app
handlers must deduplicate it for the whole retry and resume period. A managed
action that changes something must declare provider idempotency that covers
that period. GET and HEAD actions may be repeated. A mutation that was already
attempted without that support can't be resumed, even if it returned an HTTP
error.

## What can't be resumed

These runs can't be resumed:

- cancelled runs;
- runs with a call or wait still active;
- runs whose failure or timeout handler already ran;
- runs with a failed control step, such as a failed wait or join;
- runs that failed before any attempt was dispatched.

A resume can't change the inputs, replace the definition or start from a step
you pick. Fix the definition and start a new run instead.

## Read the resume history

`GET /v1/workflows/runs/{id}/resumes` returns who resumed the run, the failure
before it, the reopened steps, the time and the resume number. The step
attempts endpoint keeps every earlier attempt, and step inspection shows
`retry_base`, the attempt number at the last continuation; later attempts use
the current retry budget. Resume history is kept for as long as the run.

## Related

- [Diagnose a failed stored workflow run](stored-workflows-diagnose-run.md)
- [Recover many failed stored workflow runs after an outage](stored-workflows-outage-recovery.md)
- [Get alerted when stored workflows fail or back up](stored-workflows-failure-alerts.md)
- [Recover stored workflow runs](stored-workflow-recovery.md)
