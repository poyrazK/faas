# Crons

A cron sends an HTTP `POST` to a path on your app on a schedule. The app does
not have to be running: Gregale wakes it for the request, exactly as it does
for visitor traffic, and lets it scale back to zero afterwards.

Every plan includes crons. On Free you get one cron per account, and it runs
at most once an hour.

| Plan | Crons per app | Crons per account | Most frequent schedule |
|---|---|---|---|
| Free | 1 | 1 | Hourly (`0 * * * *`) |
| Hobby | 5 | 10 | Every minute |
| Pro | 20 | 50 | Every minute |
| Scale | 100 | 500 | Every minute |

On Free, a schedule whose minute field selects more than one minute, such as
`*/5 * * * *` or `0,30 * * * *`, is refused with `402 plan_cron_too_frequent`.
It names the limit and how often the schedule would run. If you move to Free
from a paid plan, a cron that runs more often than hourly pauses until you
change its schedule or upgrade.

Disabled crons count toward both limits. A request over a limit gets
`403 plan_cron_quota` with the limit and your current count.

If a plan change leaves you over a limit, your oldest enabled crons keep
running and the rest stop until the plan allows them again. Running one of the
stopped crons with `gregale cron run` also gets `403 plan_cron_quota`, and
`gregale cron status ID` reports it as not ready with reason `plan_limit`.

## Create a cron

```bash
gregale cron create --app my-api --schedule "0 3 * * *" --path /jobs/nightly
gregale cron create --app my-api --schedule "*/15 * * * *" --path /jobs/sync --timezone Europe/Istanbul
gregale cron create --app my-api --interactive   # pick a path, preview run times, confirm
```

`--schedule` takes the standard five-field expression (minute, hour, day of
month, month, day of week). The finest granularity is one minute. A schedule
that can never fire, such as `0 0 30 2 *`, is rejected. To read an expression
in plain English and see its next runs in any time zone, paste it into the
[cron expression generator](https://gregale.dev/tools/cron).

`--path` is the request path on your app and defaults to `/`. It starts with a
single `/`, may carry a query string, and is at most 2,048 bytes; whitespace,
control characters, backslashes and `#` are rejected. A cron always calls its
own app, so a path cannot name another host.

An app has one cron per schedule and path; another gets `409 conflict`. To
run the same job on the same schedule in two timezones, give each its own
path, for example `/jobs/report?tz=istanbul` and `/jobs/report?tz=newyork`.

`--timezone` takes an IANA name such as `Europe/Istanbul` and defaults to
`UTC`; `Local` is rejected because it names no place. Schedules follow the
zone's daylight-saving rules: a time that falls in a spring-forward gap fires
once at the first valid minute after it, and a fixed time that repeats when
clocks fall back fires once. Interval schedules such as `*/30 * * * *` keep
following the wall clock.

Preview upcoming run times with `gregale cron next --app my-api`.

Manage crons with `gregale cron list --app my-api`, `gregale cron get ID`,
`gregale cron update ID`, and `gregale cron delete ID`. The same operations are
available on `/v1/crons` in the API and as the `gregale_cron` Terraform
resource.

### Declare crons in gregale.yaml

```yaml
triggers:
  - kind: cron
    app: my-api
    schedule: "0 3 * * *"
    path: /jobs/nightly
    timezone: Europe/Istanbul   # optional
    skip_if_running: true       # optional
```

When `triggers:` names an app, `gregale deploy` makes that app's HTTP crons
match the file exactly: crons missing from the file are removed. An empty
`triggers: []` removes them all. If the file has no `triggers:` key, or none
of its cron triggers name the app, the app's crons are left alone.

On a company app, any member who may deploy it can deploy its crons; the
company's plan sets how many it may have, not the deployer's own plan. The
file's paths and timezones follow the same rules as `gregale cron create`.

A deploy from a GitHub push, or through the source API, only adds the file's
crons the app does not have yet, with their timezone and `skip_if_running`; it
never changes or removes a cron.

Crons are app settings, not part of a release: a rollback leaves them as they
are. `gregale rollback` warns when crons were added after the deployment it
returns to, so you can update or delete any whose path that deployment does
not serve. Declared crons take effect when the
deployment goes live. PR previews, deploys to another environment and releases
staged without traffic leave crons alone.

## What your app receives

Each run is a `POST` to the cron's path with an empty body and these headers:

| Header | Value |
|---|---|
| `X-Faas-Invocation-Source` | `cron` |
| `X-Faas-Invocation-Id` | the run's id, as shown by `gregale cron runs` |

Gregale removes any `X-Faas-*` header a visitor sends, so a request carrying
`X-Faas-Invocation-Source: cron` came from your cron. The cron's path is still
an ordinary route that anyone can call. If running the job twice is harmful,
check that header, or use the invocation id to ignore a run you have already
done.

The handler has 30 seconds to answer, or the app's request timeout when it is
longer and your plan allows it. A run that takes longer is recorded as a
timeout. Work that needs more time belongs in a [job](jobs.md).

## Delivery

Each scheduled time produces one run, and your app receives it at most once. A
run fails when the app answers with an error status or times out. A failed run
is not retried; the next scheduled time is the next attempt. To retry by
status code or outcome, set failure rules (see
[Advanced scheduling](#advanced-scheduling)).

If Gregale cannot hand the request to your app at all, for example because
the app could not be woken or its ingress policy could not be checked, the app
has not seen the run, so Gregale tries again after 5 seconds and then 10
seconds. The run fails if the third attempt is also refused.

Runs are delivered by the same queue as other background work. A run normally
starts within a few seconds of its scheduled minute; it can start later when
your account already has many background invocations in flight, but it is not
dropped.

`--skip-if-running` skips a scheduled time while the previous run of the same
cron is still queued or running.

If Gregale could not reach a scheduled time at all, for example during
maintenance, the cron runs once as soon as it can. It does not replay every
time it missed. The same holds while a strict compute budget holds the app:
its crons queue nothing, and each runs once when the hold lifts.
`gregale cron status` reports such a cron as `budget_held`, and a manual run
is refused with `402 financial_budget_held` instead of waiting for the hold.

### Schedule changes take effect from the next time

Changing a cron's schedule or timezone, enabling a disabled cron, or a
redeploy that lifts a suspension (see below) starts the schedule again from
that moment. The cron next runs at the first scheduled time after the change.
It never runs immediately because of the change, and it does not catch up on
the times it passed while it was off.

Disabling a cron stops it: its runs that have not started, including runs
waiting to retry and manual runs still queued, are cancelled when they come
due, and a run already in progress finishes. A suspended cron's queued runs
are cancelled the same way. Removing a cron, whether you delete it, a deploy's
`gregale.yaml` drops it or its app is deleted, also cancels its runs that have
not started. A run queued before you change the cron's path goes to the new
path.

### Suspension

If an app has no live deployment when its cron is due, the cron is suspended
with `suspended_reason: no_live_deployment` instead of failing on every
schedule. The next successful deploy lifts the suspension; a cron you disabled
yourself stays disabled. Deleting an app suspends its crons with
`app_deleted`, and restoring the app brings them back.

### Automatic pause after repeated failures

Gregale stops an HTTP schedule that keeps failing, so it stops running billed
failures, and sets `suspended_reason: failing`. That happens once it has
failed at least 10 times in a row (every run since its last success) and the
first of those failures is more than a day old. One success in that time
starts the count again. Your account gets an email, and `gregale cron get
CRON_ID` shows the reason.

While paused it does not run or bill. To resume, fix the cause and then edit
it (its schedule, path or `gregale cron update CRON_ID --enable`) or deploy
the app. Only failures after it resumed count toward the next pause. Command
schedules are not paused this way yet.

## Run a cron now

```bash
gregale cron run CRON_ID                         # queue the run, print its request id
gregale cron run CRON_ID --wait                  # follow it; exit 0 only if it succeeds
gregale cron run --app my-api --interactive      # pick a cron and follow the run
gregale cron run get REQUEST_ID --wait          # follow a request you already made
```

A manual run sends the same request as a scheduled run and does not move the
schedule. A suspended cron cannot be run (`409 conflict`); deploy the app to
resume it. The request goes `pending`, then `running` while the run is queued
and delivered, then `succeeded` or `failed` with the run's error. A cron can
have five manual runs waiting or running at once; another request gets
`429 cron_fire_now_busy` until one finishes. A disabled cron cannot be run
(`409 conflict`); enable it first.

If the scheduler restarts while it handles a request, the request fails with
a reason that says so; check `gregale cron runs` before running the cron
again, since the run may already have been queued.

Without `--wait`, `gregale cron run` exits 0 as soon as the run is queued. In
scripts and CI use `--wait`: it exits 1 when the run fails or is cancelled and
3 when `--timeout` (default 2m) passes first. A `deploy:write` key can both
start a run and follow it, so CI needs no `apps:read` key for `--wait`.

Crons are not part of `gregale triggers`, which covers message-broker and
queue triggers; list and edit crons with `gregale cron`.

## History and alerts

```bash
gregale cron runs CRON_ID                 # newest first
gregale cron runs CRON_ID --cursor CURSOR # older runs
```

Each run shows when it started, how long it took, its outcome (`success`,
`failed`, `timeout`) and the error. Runs are kept for the
[invocation history retention](event-driven.md#invocation-history-retention)
period.

Schedule decisions (`gregale cron occurrences CRON_ID`) and manual-run
requests (`gregale cron run get REQUEST_ID`) are kept for 90 days. A
decision that is still waiting or running is kept until it settles.

A run that fails with `application returned HTTP 404` reached your app, but
the app has no handler for `POST` at the cron's path. This is the most common
cron failure. A handler that serves only `GET` answers `405` instead: crons
always send `POST`. `gregale cron runs` points both out; serve `POST` on the
route in the app or change the cron's path with
`gregale cron update ID --path /...`.

To be told when runs fail, add an alert rule on failed cron invocations:

```bash
gregale alert create --app my-api --name "cron failures" --metric failed_invocations \
  --failure-source cron --comparison gte --threshold 1 --window-spec 1h --channel OPS_SLACK_ID
```

## Example repository

[gregale-dev/python-cron-postgres](https://github.com/gregale-dev/python-cron-postgres)
is a FastAPI starter that declares two schedules in its `gregale.yaml`: a
rollup of page views and a prune of old rows. Its job routes check the
invocation headers above, keep a table of invocation ids so no run is done
twice, and recompute recent data each time, so a failed run is filled in by
the next one. One command deploys the app, its database and its schedules:

```bash
git clone https://github.com/gregale-dev/python-cron-postgres
cd python-cron-postgres
gregale deploy --name python-cron-postgres
```

## Billing

A cron run is billed like any other request: the app's plan RAM for every
second it runs, including the wake. A cron that fires every minute keeps a
small app warm most of the time, so prefer the longest interval the job allows.

## Advanced scheduling

`--schedule-policy` and `--failure-rules` take versioned JSON for crons that
need more control:

- **Overlap**: `allow`, `skip` or `replace` a run that is still active.
- **Missed runs**: `skip` or `coalesce_latest` the times a busy or unavailable
  scheduler passed, with the decisions listed by
  `gregale cron occurrences CRON_ID`. After a long gap only the newest 20 due
  times are recorded; `coalesce_latest` always runs the latest one.
- **Start deadline**: give up on a run that cannot start within N seconds.
- **Failure rules**: map HTTP statuses or a reported `outcome_code` to
  `retry` or `fail_partition` (fail without retrying), and choose whether an
  unknown outcome is held or retried. Retries use your plan's retry budget,
  so a cron with failure rules can run more than once for one scheduled time;
  make such handlers idempotent. Without failure rules, a cron with a schedule
  policy is delivered once per scheduled time, like any other cron.

`gregale cron update CRON_ID --clear-schedule-policy` and
`--clear-failure-rules` remove them again (`clear_schedule_policy` and
`clear_failure_rules` in the API). In Terraform, removing `schedule_policy` or
`failure_rules_json` from a `gregale_cron` removes them from the cron.

## Environments

A cron belongs to one environment of its app. Without `--environment` it runs
in production, which is where every existing cron runs. For an app in a
project, `--environment` names one of the project's environments:

```bash
gregale cron create --app APP_ID --environment staging \
  --schedule "0 2 * * *" --command bin/rebuild-index
```

A staging cron, HTTP or command, runs against the staging deployment and
never against production; its requests are staging work, deleted with the
environment. It can repeat a production cron's schedule and command. When the
environment has no live deployment, only that environment's crons are
suspended; the app's other environments keep firing. Deleting the
environment deletes its crons. A cron's environment cannot be changed: create
it again in the other environment.

Manifest crons follow the deploy: `gregale deploy --env staging`
stages the `gregale.yaml` crons into staging. They take effect when the
staging deployment is live with all of staging's traffic, and they replace
only staging's manifest crons; production's are untouched.

## Command crons (preview)

A command cron runs a command from the app's live deployment instead of
sending an HTTP request. Command crons are built on [app tasks](apps.md), which
are in preview and not enabled on every host; where they are off, creating
one returns `501 not_implemented`.

Use a command cron when a recurring task needs the app's deployment
environment without an HTTP endpoint:

```bash
gregale cron create --app APP_ID --schedule "0 2 * * *" \
  --command bin/rebuild-index --arg=--incremental --timezone Europe/Istanbul
gregale cron create --app APP_ID --schedule "0 4 * * 0" \
  --command "bin/cleanup --older-than 30d" --shell
gregale cron runs CRON_ID
```

Command crons create one deployment-attached app task for each scheduled
occurrence and select the app's currently live deployment at fire time, so a
later deployment automatically supplies the new command environment. The
command runs with a 10-minute timeout and 1 MiB output limit by default; use
`--timeout-seconds` and `--max-output-bytes` to adjust them. `--arg` is
repeatable and preserves argument boundaries. `--shell` instead treats the
single `--command` value as a shell string and cannot be combined with `--arg`.
Use `--skip-if-running` to skip a firing while an earlier command task remains
active. By default command failures are not retried. Set `--retry-max` to allow
up to five additional attempts after a command fails or times out; retries use
exponential backoff from `--retry-backoff-seconds` (default 60 seconds, capped
at 24 hours). A cron run remains one logical history row while it waits for a
retry, and its task receipt reports the attempt count and next retry time.
Failure rules can classify an exit code or a structured `outcome_code` written
to `GREGALE_OUTPUT_MANIFEST_PATH`; a mapped code can turn exit 0 into a
permanent failure or a retry. Unmapped successful outcomes remain successful.
Retries are at-least-once: a command may have produced side effects before it
failed, so make retryable commands idempotent. A worker lease lost after
dispatch is not automatically replayed because completion is uncertain.

To report a business outcome independently of the process exit status, write
a version-1 result manifest atomically before the command exits:

```bash
printf '%s\n' '{"version":1,"artifacts":[],"outcome_code":"invalid_record"}' \
  > "$GREGALE_OUTPUT_MANIFEST_PATH.tmp"
mv "$GREGALE_OUTPUT_MANIFEST_PATH.tmp" "$GREGALE_OUTPUT_MANIFEST_PATH"
```

Configure that code explicitly with `--failure-rules`; Gregale does not infer
retry safety from an error message. The command receipt retains the code and
classifier decision for inspection.

Inspect outcomes with `gregale cron runs CRON_ID`. The history includes a run
id; for a command cron, inspect its captured stdout/stderr, exit status, and
retry details on demand with `gregale cron runs CRON_ID --run TASK_ID`. Use
`gregale cron run CRON_ID` to immediately run the cron's saved command on the
current live deployment without moving its schedule cursor.
If `--skip-if-running` is configured and another run is still active, the
manual request fails rather than overlapping it.
Cancel a queued or active command-cron run with
`gregale cron cancel CRON_ID TASK_ID`; an active task reports its cancellation
request while the worker stops it. Disabling a cron only prevents future fires.
`gregale app APP_ID exec ...` remains the surface for an arbitrary one-off
command.
