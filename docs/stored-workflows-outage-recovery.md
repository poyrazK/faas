# Recover many failed stored workflow runs after an outage

After an outage, review the failed and dead runs of a stored workflow in one
report, then resume a selection you choose, either directly or from a saved
plan file with a local journal.

If the stored workflow paused itself after repeated failures, resume it with
`gregale workflow stored failure resume`; see
[Automatically pause after repeated failures](stored-workflow-operations.md#automatically-pause-after-repeated-failures).

## Review what can be recovered

```sh
gregale workflow stored recovery-preview --app billing --name paid-invoice \
  --from 2026-10-01T00:00:00Z --until 2026-10-02T00:00:00Z
```

The report changes nothing: it doesn't clear a pause, move schedule cursors or
resume runs. It shows the workflow's current admission state and failure
pause, then separate pages of failed and dead runs. Each run lists its status,
whether it can be resumed, its expected resume count, blocker codes, and the
steps a resume would reopen or keep. Inputs, outputs, errors and tenant
identities are left out.

The run pages cover all retained history, whenever the runs were created.
`--from` and `--until` (default: now) limit only the trigger part of the
report. For a schedule trigger, that part previews the schedule policy over
that time. A failure-pause resume **re-arms without catch-up**, even when the
schedule's policy is `latest`, and the report says so. A disabled schedule can
report `disabled` instead of a count of missed starts.

`--limit` sets the runs per status, 10 by default and at most 25. Use
`--run-offset` for further run pages. The report is built from several reads,
with the time of each recorded; it is not an atomic snapshot, a complete
archive or a reservation. If any read fails, the command fails instead of
printing a partial report.

## Resume a selection

Pass the run IDs and the `expected_resume_count` values from the report:

```sh
gregale workflow stored recover --app billing --name paid-invoice \
  --run aaaaaaaa-0000-4000-8000-000000000001:2 \
  --run bbbbbbbb-0000-4000-8000-000000000001:5 \
  --idempotency-key invoice-outage-batch-1
```

Repeat `--run UUID:COUNT` for up to 25 runs. The count must be the one you
reviewed. The batch key is required; keep it with the selection in case you
need to retry. Each run gets its own request key derived from the batch key,
the app, the stored workflow, the run ID and its count, so reordering the list
doesn't change them.

Before resuming anything, the command checks that every run belongs to this
app and stored workflow. It then reads each run again, checks its count and
its failed or dead state, and resumes only eligible runs through the normal
resume API, which checks admission and safety again. Each run commits on its
own, and the report gives one outcome per run:

- `resumed`: the continuation was accepted with the next resume count.
- `blocked`: a safety, quota, plan or deployment check refused it.
- `changed`: the run's status or count changed, or the count was stale.
- `failed`: a read, scope check or resume request couldn't be confirmed.

The exit status is 0 only when every run reports `resumed`; otherwise it's 1,
after the report is written. A failed scope or read check on the first pass
exits before anything is resumed. Status and count in the report are the last
values seen, not the run's final result.

## Retry after a lost response

`resume_unconfirmed` or `resume_response_unconfirmed` can mean the server
resumed the run but its reply was lost. Retry with the **same run IDs,
original counts and batch key**. The CLI never refreshes a count to make a
retry pass: a run the first attempt already advanced reports `changed` and
isn't resumed again. Someone else may also have resumed it;
`gregale workflow resumes RUN_ID` shows who. For a later, deliberate
continuation, run a fresh report and use its new count with a new batch key.

This command doesn't clear pauses, replay events, move schedule cursors or
replay missed starts.

## Save the selection as a plan

Save a reviewed selection to a file without resuming anything, then run it
with a local journal:

```sh
gregale workflow stored recover --app billing --name paid-invoice \
  --run RUN_UUID:2 --idempotency-key outage-batch-1 --plan-out recovery.json
gregale workflow stored recovery run --plan recovery.json --journal attempt-1.jsonl
```

The plan pins the app, the stored workflow, the run IDs, their original resume
counts and the batch key. Creating it checks the current scope and run state.
It contains no inputs, outputs or errors; review it before running it. Running
it checks every run's scope first, then each run's eligibility and count right
before its request.

Both paths must be new files, and both are written with owner-only
permissions. The journal syncs a start record, an attempt record before each
run, that run's result and a completion record. If a record can't be written,
it stops. An attempt without a result may have gone through. A completion
record means every run was processed, not that every run resumed or finished.

To retry an interrupted run, use the same plan and a **new** journal path.
Counts and keys stay fixed, including after a lost response, and runs that
moved on report `changed`. A plan holds up to 25 runs and 64 KiB, and each
execution times out after two minutes. The journal is your local record, not
a server-side transaction or audit log.

## Related

- [Diagnose a failed stored workflow run](stored-workflows-diagnose-run.md)
- [Resume or cancel a failed stored workflow run](stored-workflows-resume-run.md)
- [Recover missed and skipped scheduled starts](stored-workflows-missed-schedules.md)
- [Recover stored workflow runs](stored-workflow-recovery.md)
