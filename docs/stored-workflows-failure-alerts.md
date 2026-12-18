# Get alerted when stored workflows fail or back up

Turn on a ready-made alert to get a signed webhook when stored workflow runs
fail or work waits too long, or build your own rule on the workflow metrics.
Both ready-made alerts need the Hobby plan or higher.

## Alert on failed runs

```sh
printf '%s\n' "$ALERT_SECRET" | gregale alert preset enable stored_workflow_failures \
  --app billing --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

`stored_workflow_failures` sends a signed webhook when at least one run in the
app failed or died in the last five minutes, with a 30-minute default
cooldown. It covers every workflow in the app. Cancellations, successful runs
and intermediate retry attempts don't count.

The alert is checked on the next evaluation, and repeated evaluations during
the cooldown don't send duplicates. A failure leaves the window after five
minutes; a later failure can notify again once the cooldown ends. When the
breach clears, the rule returns to `ok` without a separate recovery webhook.
This is one alert for the app, not one notification per failed run. Change
the threshold, window and cooldown with `gregale alert update` or the alert
rule API.

## Alert on a backlog

```sh
printf '%s\n' "$ALERT_SECRET" | gregale alert preset enable stored_workflow_backlog \
  --app billing --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

`stored_workflow_backlog` sends a signed webhook when a stored workflow in the
app has had work due for at least five minutes, with a 30-minute default
cooldown. It counts work held back by concurrency limits, overdue timers,
event and callback timeouts, and expired worker leases. Intentional future
waits and retry backoff don't count, and the rule's window doesn't average
this age. A backlog that lasts can notify again after the cooldown; a cleared
one returns the rule to `ok` without a recovery webhook.

For a different threshold, create a custom alert on
`workflow_due_age_seconds` with comparison `gte` and a threshold in seconds.

## Workflow metrics for custom alerts

Alert rules accept five workflow metrics:

| Metric | Observation |
| --- | --- |
| `workflow_failures` | Failed or dead runs completed in the selected window; excludes cancellation |
| `workflow_schedule_quota_skips` | Due schedule occurrences skipped for app quota in the selected window |
| `workflow_pending_age_seconds` | Age of the oldest eligible pending run since it became eligible; excludes future retries; zero if none |
| `workflow_waiting_age_seconds` | Age of the oldest currently awaiting step, zero if none |
| `workflow_due_age_seconds` | Age since the oldest pending run, elapsed parked wake or expired lease became due; excludes future waits and live running claims; zero if none |

Scope a rule to one app or to the whole account. Age metrics describe the
current state, not an average over the window. Waiting age includes
intentional timers, callbacks, conditions and event waits, so pick a threshold
that fits the workflow. These metrics send webhook notifications only.

## What a notification contains

App-scoped workflow notifications include `app_id`, `workflow_runs_path` and
`stored_workflows_path`. Failure notifications also include
`workflow_dead_runs_path`, so the two run links select `failed` and `dead`
runs separately. They are authenticated API paths relative to your Gregale
endpoint, not public links. They show the current run lists, not only runs
from the alert window: a long run can finish inside the window although it
started earlier.

Notifications don't copy run inputs, outputs, error messages or tenant
identities. Account-wide rules leave out the app links, and so does a
notification whose app lookup failed; the notification is still sent.

## Follow up on an alert

- Diagnose a run with `GET /v1/workflows/runs/{id}/diagnostics` or the steps
  in [Diagnose a failed stored workflow run](stored-workflows-diagnose-run.md).
- For a backlog, check waiting reasons with
  `gregale workflow stored health --app billing --name NAME` and list the runs
  with `gregale workflow list --app billing`.
- Resume runs once the cause is fixed: see
  [Resume or cancel a failed stored workflow run](stored-workflows-resume-run.md).

## Related

- [Alerts](alerts.md)
- [Run and monitor stored workflows](stored-workflow-operations.md)
- [Recover many failed stored workflow runs after an outage](stored-workflows-outage-recovery.md)
- [Recover stored workflow runs](stored-workflow-recovery.md)
