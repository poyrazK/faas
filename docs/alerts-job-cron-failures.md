# Get alerted when a job or cron fails

A scheduled task that fails at 3 a.m. should not wait until someone reads the
history. Two metrics count failures: `job_failures` for [jobs](jobs.md) and
`failed_invocations` with `--failure-source cron` for [crons](crons.md).

## Failed job runs

```bash
gregale alert preset enable job_failures --app shop --channel OPS_SLACK_ID
```

The preset fires on any failed run within 60 minutes and waits 60 minutes
before firing again. Jobs belong to the account, not an app, so the rule
counts every job, whichever app you create it on. To watch one job, so a noisy
job does not hide the others, add `--job`:

```bash
gregale alert create --app shop --name "Nightly export failed" \
  --metric job_failures --job nightly-export \
  --comparison gt --threshold 0 --window-spec 24h --channel OPS_SLACK_ID
```

A run counts when it finished `failed` or `dead_letter`. The notice lists up
to 5 of the newest: the job, the run ID, how many tasks failed and the first
failed task's error. Look at the run with `gregale job runs --failed-only
nightly-export`.

## Failed cron runs

```bash
gregale alert create --app shop --name "Cron failures" \
  --metric failed_invocations --failure-source cron \
  --comparison gte --threshold 1 --window-spec 1h --channel OPS_SLACK_ID
```

To watch one cron, add `--cron` with its ID from `gregale cron list --app
shop`:

```bash
gregale alert create --app shop --name "Billing cron failing" \
  --metric failed_invocations --failure-source cron --cron 3f2c9d1e-0b7a-4c55-9f1e-2d6a8b4c7e10 \
  --comparison gte --threshold 2 --window-spec 1h --channel OPS_SLACK_ID
```

The notice lists the path, the cron, the number of attempts and the last
error. Look at the runs with `gregale cron runs CRON_ID`. A run that fails
with `application returned HTTP 404` means the app has no `POST` handler at
the cron's path: crons always send `POST`.

## Keep the filter current

`gregale alert update --app shop --job other-job ALERT_ID` changes the filter,
and `--job=` (or `--cron=`) removes it. Changing a cron's schedule or path in
`gregale.yaml` replaces it with a new ID. When the job or cron a rule names no
longer exists, the rule shows `degraded` in `gregale alert list` instead of
counting zero; point it at the new one.

Errors in notices are cut to one line of 200 bytes and reach every channel
the rule delivers to, so keep secrets out of your error messages.

## A cron that stops running

A cron that stops running (paused after repeated failures, or the app has no
live deployment) produces no failed runs, so these rules stay quiet. Add a
[missed cron runs](alerts.md#missed-cron-runs) rule for that:

```bash
gregale alert preset enable cron_missed --app shop --channel OPS_SLACK_ID
```

## Related

- [Send alerts to Slack, PagerDuty or email](alerts-channels.md)
- [Cron history and alerts](crons.md#history-and-alerts)
- [Alerts reference](alerts.md#boot-job-and-cron-failures)
