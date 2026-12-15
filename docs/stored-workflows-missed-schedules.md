# Recover missed and skipped scheduled starts

A scheduled stored workflow skips the starts it missed, for example during
downtime or maintenance. Opt in to recover the latest missed start
automatically, or replay a skipped start yourself from the schedule history.

## Recover the latest missed start

Set `catch_up` on the schedule trigger:

```yaml
trigger:
  type: schedule
  schedule: '0 7 * * *'
  timezone: Europe/Istanbul
  catch_up: latest
  catch_up_window: 2h
```

`catch_up` is `skip` (the default) or `latest`. `catch_up_window` defaults to
one hour and accepts durations from one minute to 24 hours.

With `latest`, a 7:00 start that is noticed at 7:20 starts once, with a
nominal fire time of 7:00. If several starts were missed, only the latest one
inside the window runs, and a start due in the current minute wins over it.
Older missed starts are dropped. Nothing old starts the first time a schedule
is evaluated, or after it is re-armed by a deployment, a trigger change, a
tenant cadence change or resuming the stored workflow.

The recovered start still respects overlap and the shared run quota. If it is
rejected, it's recorded as skipped, together with the older starts it stood
for, and isn't tried again when a slot frees up. History shows `scheduled_for`
and `evaluated_at`, so you see both the original fire time and when it was
evaluated. Dropped and expired starts don't appear in history.

The same policy covers gaps caused by maintenance, runtime gates or an
unavailable tenant link. Tenant schedules use the owner's catch-up policy with
their own saved cadence and timezone; tenants can't change the policy or the
window. `gregale workflow schedules --app reports` and the schedule inspection
APIs show the effective policy and window.

## Replay a skipped start

Pick a skipped occurrence from the
[schedule history](stored-workflow-operations.md#admission-history-and-reliability-alerts),
preview it, then replay it:

```sh
gregale workflow schedule history replay-preview --app reports \
  --occurrence-id 00000000-0000-4000-8000-000000000001
gregale workflow schedule replay --app reports \
  --occurrence-id 00000000-0000-4000-8000-000000000001
```

Repeat `--occurrence-id` for up to 20 occurrences; they're processed in
scheduled order. The preview checks each one against the current live
deployment, definition, tenant settings, overlap state and quota. It reserves
nothing, so the replay checks everything again. A replay uses the original
`scheduled_for` time and the current trigger input.

A replay is blocked when:

- the deployment or the definition changed since the skip;
- the schedule is disabled;
- a tenant link is no longer active;
- overlap is active;
- the app's quota is full.

History shows the run ID a replay started, and replaying the same occurrence
again returns that run instead of starting another. Older history entries
without a definition fingerprint can't be replayed.

## Related

- [Run and monitor stored workflows](stored-workflow-operations.md)
- [Recover many failed stored workflow runs after an outage](stored-workflows-outage-recovery.md)
- [Get alerted when stored workflows fail or back up](stored-workflows-failure-alerts.md)
- [Recover stored workflow runs](stored-workflow-recovery.md)
