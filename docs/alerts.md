# Alerts

Alerts turn platform signals into signed webhook deliveries. Configure them per account or app and keep the receiver idempotent.

Rules are evaluated every minute, each account's on its own, so another
account's slow rules never delay yours. A webhook gets 30 seconds per
delivery, retries included. Rules are kept but stop being evaluated while
your plan no longer includes them (alerts need Hobby or above; custom metric,
SLO and synthetic check alerts need the plans those features need); they
resume when you upgrade. The same holds for rules past your plan's rule
limits after a downgrade: per app and per account, your oldest enabled rules
keep running and the rest wait, so disable the ones you can do without to
choose which run. On an organization's app, the organization's plan and
limits decide, not those of the member who created the rule.

Rules on an error rate, cold-start share or latency percentile fire only
when the window holds at least 10 requests: one failed wake out of three
requests is not a 33% error rate worth a page. With fewer, the rule is
`unknown` for that read.

## Guides

- [Turn on an alert with a preset](alerts-presets.md)
- [Send alerts to Slack, PagerDuty or email](alerts-channels.md)
- [Verify and handle alert webhooks](alerts-webhooks.md)
- [Get alerted when your app runs out of memory](alerts-out-of-memory.md)
- [Get alerted when your app fails to start](alerts-boot-failures.md)
- [Get alerted when a job or cron fails](alerts-job-cron-failures.md)
- [Get alerted when an AI budget is nearly spent](alerts-ai-budget.md)

## Configure an alert

```bash
gregale alert preset list
# Choose one enable command; action defaults to webhook.
printf '%s\n' "$ALERT_SECRET" | gregale alert preset enable availability --app APP_ID --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
# Safe-release actions are available when a preset should trigger a rollout response.
printf '%s\n' "$ALERT_SECRET" | gregale alert preset enable availability --app APP_ID --action rollback --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
gregale alert list --app APP_ID
gregale alert delete --app APP_ID ALERT_ID
```

Useful presets include availability, latency, error rate, out-of-memory, certificate expiry, quota, and spend. Use the preset as a starting point; narrow the threshold and notification window in the generated configuration when needed.

The spend preset (`account_spend_eur`; the name predates USD billing, and the threshold is in your billing currency) compares this month's charges beyond your plan, the overage the billing page shows: compute, egress once you have elected egress overage, and object storage.

For stored workflows, the opt-in `stored_workflow_backlog` preset sends a webhook when
due work has waited at least five minutes. It covers overdue timers, event or
callback timeouts, expired worker leases and concurrency-blocked runs. Future
waits, retry backoff and live execution do not count. Its 30-minute default
cooldown limits repeat notifications; age is current state rather than a
window average. The preset supports webhook notifications only.

```bash
printf '%s\n' "$ALERT_SECRET" | gregale alert preset enable stored_workflow_backlog \
  --app billing --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

Use `workflow_due_age_seconds` for a custom threshold in seconds. Inspect
[stored workflow health](stored-workflow-operations.md#inspect-stored-workflow-health) and run
history to find waiting reasons. The preset does not enable itself for
existing apps; add it to each app that needs it.

For login abuse, `login_target_pressure` is an opt-in security preset for apps that have enabled `observe_targets` on a pre-auth POST route. It sends a webhook when the aggregate target-threshold signal exceeds five events in 15 minutes. The alert includes `observations_path` for the API and `dashboard_path` for the read-only pre-auth protection view. It never includes the login target digest. This preset supports webhook notifications only.

`login_target_signal_health` is a second opt-in, webhook-only preset. It fires
when more than 10% of selected failed responses on any observed route have a
missing or invalid target digest over 15 minutes, provided that route has at
least 20 selected failures. The rule's `observed` value is the highest eligible
route's missing/invalid percentage; the dashboard link shows which route needs
attention. If every route has fewer than 20 failures, the rule is `unknown` and
does not send a webhook. If Gregale cannot evaluate the signal, the rule is
`degraded`, also without firing. Neither state proves the integration is
healthy.

Three more opt-in, webhook-only security presets watch the edge for traffic that
is being rejected or would be:

- `pre_auth_pressure` fires when the [pre-auth source limit](security.md#optional-pre-auth-source-limit)
  blocks, or in observe mode would block, more than 100 requests in 15 minutes.
  The payload includes the same `observations_path` and `dashboard_path` as the
  login-target presets. New apps observe the pre-auth limit by default, so this
  alert can report pressure before you switch the guard to enforce.
- `edge_validation_failures` fires when `kind=validate` edge rules record more
  than 50 mismatched requests in 15 minutes, counting body, path, query, and
  header mismatches in every validate mode. Use the
  `gateway_validate_failures_total` metric or the `edge_rule.validate_failed`
  audit events to find the failing rule and field.
- `edge_rejection_pressure` fires when the other edge gates (JWT, IP, geo,
  ingress allowlist and internal-only, body limits, and throttles) answer more
  than 200 requests with 401, 403, 413, or 429 in 15 minutes. Gate outages
  (503) are not counted. Break the total down by gate with
  `gateway_edge_rejections_total{app="APP_ID"}`, whose `kind` and `status`
  labels name the gate and response. When a flood comes from more sources
  than rules can keep up with, `gregale edge rule attack-mode set on` challenges
  every visitor for a set time ([attack mode](security.md#attack-mode)).
- `edge_waf_detections` (Pro and above) fires when `kind=waf` edge rules detect
  more than 25 likely attacks in 15 minutes, counting sampled detections and
  the in-path verdicts of `warn` and `block` rules. Only `block` rules stop
  requests, and only on headers and URL; those 403s also count toward
  `edge_rejection_pressure`.
  Body detections are a sample: each app's inspections are budgeted and
  requests with bodies are expensive to inspect, so under load only part of
  the matched traffic is inspected (the summary's `not_inspected` count).
  `gregale edge rule summary` lists detections by attack category and the
  CRS rule IDs that scored most; add a rule ID to the rule's
  `exclude_rule_ids` when it fires on legitimate traffic.

```bash
printf '%s\n' "$ALERT_SECRET" | gregale alert preset enable pre_auth_pressure \
  --app APP_ID --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

To see the same counts on demand, run `gregale edge rule summary --app APP
--range 24h`, open the app's edge-rules dashboard page (Edge protection panel),
or call `GET /v1/apps/{slug}/edge-protection?range=24h`.

Because outside traffic drives these signals, these alerts can never run a
deployment action such as rollback; the API and the database both reject one.

A direct alert webhook sends a JSON envelope. The delivery ID and original event time are at the top level; rule-specific data is under `payload`. For example, a log-error fire includes these fields (other fields omitted):

```json
{
  "id": "example-delivery-id",
  "occurred_at": "2026-12-05T16:12:00Z",
  "rule": "Report errors",
  "rule_name": "Report errors",
  "payload": {
    "event": "alert.fired",
    "rule_id": "example-rule-id",
    "metric": "log_error_lines",
    "comparison": "gte",
    "threshold": 3,
    "observed": 4,
    "window": "5m"
  }
}
```

`X-Faas-Alert-Signature` is `sha256=` followed by the hex HMAC-SHA256 of `<X-Faas-Alert-Timestamp>.<X-Faas-Alert-Id>.<body>`, keyed with the rule's webhook secret. Verify it against the full raw request body before parsing JSON. The outer `id` matches `X-Faas-Alert-Id`. Deduplicate by that ID; retries keep the original event timestamp (Unix seconds in the header) and delivery ID. Return a 2xx quickly. A 5xx, 408, 429 or network error is retried with backoff for up to 30 seconds; any other status is final. Every fire and its outcome is listed by `gregale alert deliveries`. A failing endpoint is not paused: each new fire is attempted again.

A rule's cool-down (15 minutes by default) limits repeat notices for one incident: while the metric stays in breach, the rule fires again only after the cool-down. Once the rule recovers and its resolve goes out, the next breach is a new incident and fires at once, even inside the old cool-down, so every resolve follows a fire you received.

Add `--notify-resolved` (`notify_resolved` in the API) to also receive a signed `alert.resolved` event, with the same headers, when the rule recovers. Webhook recovery is opt-in. Turn it on once your receiver checks `payload.event`. Notification channels receive resolves without this setting. When a firing rule stops being evaluated because you disable it, its plan or account loses access, or you delete its app, the webhook recovery includes a `payload.reason` of `disabled`, `not_released`, or `app_deleted` and a null `payload.observed`. An already queued anomaly recovery can still reach its webhook after rule deletion, including when the original fire is acknowledged during deletion.

For dashboards and SLOs, use the app metrics endpoint and correlate alert event ids with deployment ids. Never put credentials in an alert URL.

## Alerts in a stage

A stage (a project environment other than production) can have its own
rules: `gregale alert create --env staging ...` and
`gregale alert list --env staging` (`?environment=staging` in the API). A stage's rule
watches only the requests its host served (`request_count`,
`error_rate_pct`, `latency_p50_ms`/`p95`/`p99`, `cold_start_pct`) or its own
`failed_invocations`, with `gt`, `gte`, `lt` or `lte` and a webhook action.
Production's rules leave every stage's traffic out. A stage's deliveries
carry `app_id` and `environment_id`. Stage rules are rolling out and may
answer 501 until they are available on your deployment.

## Notification channels

Channels deliver alerts to Slack, PagerDuty or email without a webhook
receiver of your own. Add a channel once per account, then send a
test:

```bash
# Slack: create an incoming webhook in Slack, then paste its URL.
printf '%s\n' "$SLACK_WEBHOOK_URL" | gregale alert channel create --name ops-slack --kind slack --secret-stdin
# PagerDuty: an Events API v2 integration key from the service's Integrations tab.
printf '%s\n' "$PD_ROUTING_KEY" | gregale alert channel create --name oncall --kind pagerduty --secret-stdin --pagerduty-region eu
# Email: your account's own address.
gregale alert channel create --name me --kind email --email you@example.com

gregale alert channel test CHANNEL_ID
gregale alert channel list
```

- Slack URLs must be `https://hooks.slack.com/services/…`; PagerDuty
  notifications go only to PagerDuty's Events API. Both destinations are
  sealed at rest and never shown again; `list` shows a short hint instead.
- Email channels can only send to the account's own email address for now,
  and only once that address is verified. They follow the account: after you
  change your email address, alerts go to the new one.
- A PagerDuty routing key cannot be replaced while a rule using the channel
  is firing: its incident was opened with the current key and is closed with
  it. Wait for the rule to recover, or disable it to close the incident,
  then replace the key. Renaming the channel is always allowed.
- `list` shows each channel's last successful delivery or last error, so a
  revoked Slack webhook shows up before an incident does.
- An account can send 10 test messages a minute across its channels; more
  return `429 notification_channel_test_rate_limited` with a `Retry-After`.

Point a rule at channels with `--channel` (repeatable, up to five). A rule
with at least one channel needs no webhook:

```bash
gregale alert create --app shop --name "checkout errors" --metric error_rate_pct \
  --comparison gt --threshold 5 --window-spec 5m --channel OPS_SLACK_ID --channel ONCALL_PD_ID
```

Channels receive the fire and, when the rule recovers, a resolve: PagerDuty
closes the incident the fire opened, and Slack and email get a "Resolved"
message. Each channel is delivered to independently, so a broken Slack
webhook never delays PagerDuty, the rule's webhook, or a rollback action.
A notice a channel refuses with a 5xx or 429, or cannot be reached for, is
retried for a few seconds. After that a fire is retried while the rule is
still firing (30 seconds, doubling, at most five minutes apart) until its
cool-down ends, when the next fire takes over, and a resolve is retried with backoff (a
minute, doubling, at most an hour apart) for up to a day, so a PagerDuty
incident is not left open by a short outage. For an anomaly rule, PagerDuty
must accept the new fire before it replaces a pending resolve. If delivery is
interrupted before Gregale records the outcome, a later recovery can still
close any PagerDuty incident the trigger opened. Other channels replace
pending resolves when the rule fires again. The audit log records each
failed channel notice as `notification_channel.delivery_failed` and each
resolve abandoned after a day as `notification_channel.resolve_abandoned`.

A resolve goes out whenever an incident ends, not only when the metric
recovers on the next read: a recovery after a read Gregale could not make
(the rule showed `degraded` or `unknown` in between), a firing rule you
disable or delete (directly, or by deleting its SLO, synthetic check or app),
and a firing rule your plan or account no longer covers. Those last ones say
why in the message instead of an observed value, and are retried the same
way.

Rename a channel, or replace a leaked Slack URL or PagerDuty key, in place:
its ID and the rules bound to it stay. The kind never changes, and an email
channel can only be renamed.

```bash
printf '%s\n' "$NEW_SLACK_WEBHOOK_URL" | gregale alert channel update CHANNEL_ID --secret-stdin
gregale alert channel update CHANNEL_ID --name ops-alerts
```

A new destination clears the channel's last error; the change is recorded in
the audit log as `notification_channel.updated`.
Presets take channels too: `gregale alert preset enable availability --app
shop --channel OPS_SLACK_ID`.

Deleting a channel removes it from every rule. A channel that is the only
destination of a rule, with no webhook and no other channel, cannot be
deleted: the request fails with `409 notification_channel_in_use`, naming the
rules, until they get a webhook or another channel or are deleted. The app
dashboard's Alerts panel shows where
each rule delivers ("Delivers to") and lists every channel with its last
delivery or error, so a rule delivering nowhere or a revoked Slack webhook is
visible before an incident.

### What the logs show

Where log search is enabled (preview), an app alert that fires also says what
the app's logs show over the alert window (up to 24 hours), so you can tell at
a glance whether something is erroring and whether something just shipped:

```text
Logs in the window: 132 errors, 18 warnings, 87 HTTP 5xx (most errors on /checkout: 91)
deploy traffic changed from 10% to 100% at 14:02 UTC
Search the logs: https://…/dashboard/apps/shop/log-search?since=…&until=…&level=error%2Cfatal
```

Slack, PagerDuty and email show these lines on the fire; webhooks receive the
same data as `log_context` (`errors`, `warnings`, `http_5xx`,
`busiest_error_route`, `recent_deploys` from the window and the hour before
it, and `search_path`). Resolve messages and account-wide rules carry none,
and if the logs cannot be read in time the alert is delivered without them.

## Alert on unusual values

A fixed threshold has to be chosen in advance: 1% errors is an emergency for
one app and a normal day for another. A baseline rule instead compares a metric
with its usual value for that app at the same time of day, so you can alert on
"three times the normal error rate" without picking a number.

```bash
printf '%s\n' "$ALERT_SECRET" | gregale alert create --app my-api --name errors-unusual \
  --metric error_rate_pct --comparison above_baseline --threshold 3 --window-spec 15m \
  --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin

# Traffic dropped to under a third of normal, for example a broken client release.
printf '%s\n' "$ALERT_SECRET" | gregale alert create --app my-api --name traffic-drop \
  --metric request_count --comparison below_baseline --threshold 0.3 --window-spec 1h \
  --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

The usual value is the median of the same metric over the previous seven days.
Each historical window has the same length and ends at the same UTC time of
day as the current window. With
`above_baseline` the threshold is a multiplier from 1.5 to 20; with
`below_baseline` (request count only) it is a fraction from 0.05 to 0.67.
Supported metrics are `error_rate_pct`, `latency_p95_ms`, `latency_p99_ms`,
`cold_start_pct`, and `request_count`.

Current windows with missing, stale, or incomplete request telemetry show as
`degraded`. Historical windows without coverage are skipped. The rule shows
as `unknown` if fewer than five historical windows qualify.

- For error rate, latency, and cold starts, each qualifying window needs at
  least 50 eligible requests. Error rate counts 2xx, 5xx, and capacity refusals.
  Latency counts 2xx responses. Cold starts use the total request count. A
  current window with too few eligible requests shows as `unknown`.
- A spike requires a positive baseline and an absolute minimum of 1% errors,
  50 ms latency, 5% cold starts, or 50 current requests, depending on the metric.
- A traffic drop requires a historical median of at least 50 requests. A
  current window with confirmed zero requests can fire the rule.
- A spike above the impact floor with a zero baseline, or a traffic drop with
  a baseline below 50 requests, is indeterminate. These checks leave open
  incidents open and reset any recovery confirmation in progress.

The rule's **Latest evaluation** explains why a check was skipped or stayed
within the rule's limits. Skipped checks show how many requests or historical
windows qualified when there are too few, or what went wrong with telemetry.
For a completed check that didn't breach, the panel shows the observed value,
the baseline, and the threshold derived from the baseline when available. It
also explains when the metric or baseline was too small for the rule to fire.
While the same incident is still firing, the panel shows when another
notification becomes eligible if the breach continues. At the end of cooldown,
it shows that the rule is awaiting its next evaluation.

Use **Test on recent traffic** while creating or editing a request count,
error rate, or p95 latency baseline rule. It checks one window each hour
over the past seven days using the selected window length
and the same baseline and telemetry checks as the live evaluator. The preview
shows evaluated and skipped windows and the observed value and trigger for
each threshold breach. Several breaches can belong to one incident. The
preview is read-only. Two-hour replay uses checks from before the selected
window to carry in an active incident and its cooldown. Notification counts
cover the selected window. The carry-in is an estimate when the incident
began before the lookback or older telemetry is missing.

Choose **Observe only** on an app-scoped baseline rule to run it on live
traffic with delivery and automated actions off. The rule page keeps the
20 most recent observed incidents and counts when each would have been
eligible for a notification under the rule's cooldown. A recovery closes
the observed incident. Each new incident keeps the observed value, baseline,
trigger, and metric window from its first breach, even after the rule is
edited. Pausing, changing its condition, or switching modes
ends the observation. Choose **Notify** with a configured destination to
start live alerting. The first live breach can notify immediately and starts
its own cooldown.
Notifications or actions already in flight can finish after a mode change.
Switching into **Observe only** also queues a stand-down for any open
live incident's notification channels.

**Evaluation coverage** reports expected, attempted, completed, and missed
live checks over the last 24 hours of the current observation session. Missed
checks include scheduler gaps. Recorded skips include the reason and still
count as attempts. Pausing stops the expected count from growing. Resuming or
changing the condition or environment starts a new session.

App-scoped baseline rules recover after one healthy check by default. Set
**Healthy checks to recover** to **Two consecutive healthy checks** to keep
the incident open after the first healthy check. The latest evaluation shows
the progress.
A breach or skipped check resets the count. This works in both modes, and a
scheduler restart preserves the count.

For an environment-scoped rule, **Notify** keeps the saved environment and
sends to the configured channels and webhook. Switch to **Observe only** to
change the environment of a notifying rule. Channel messages identify the
environment. If an older scoped rule was paused because its original environment could not
be verified, switch to **Observe only** and explicitly select the environment
again before switching back to **Notify**. Scoped webhook fire and resolve
events include
`environment_scope`. Deleting a named environment removes its scoped anomaly
rules. A replacement with the same name builds a baseline from its own
traffic history.

The webhook payload adds `baseline` (the usual value), `baseline_days`, and
`ratio` (observed divided by baseline) to the usual fields. The app's delivery
history shows the observed value, baseline, ratio, and threshold from the time
the alert fired. Baseline rules are a preview and may not be enabled for your
account.

## Log alerts

`log_error_lines` and `log_warn_lines` count the lines your app wrote at
error or warning level during the window, across every instance and node:

```bash
printf '%s\n' "$ALERT_SECRET" | gregale alert create --app shop --name "error log burst" \
  --metric log_error_lines --comparison gt --threshold 50 --window-spec 5m \
  --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

A line's level comes from a structured `level` or `severity` field when the
line is JSON (Pino's numeric levels too; `fatal` and `critical` count as
errors), otherwise from markers such as `[ERROR]`, `[FATAL]`, `level=error`
or `[warn]` in the first 512 bytes, or from a line that starts the way a
crash or a default logger does: `ERROR:` and `CRITICAL:` (Python's logging
and uvicorn), `Traceback (most recent call last):`, `panic:` and
`fatal error:` (Go), or `TypeError: …` and other `…Error: ` lines (Node's
uncaught exceptions). This is the same classification as
`gregale logs --level error`, so the command shows the lines an alert
counted. A line that only mentions "error" in prose is not counted. Build
logs are never counted. Log alerts support every alert action, including
rollback, and every window.

## Queue backlog alerts

`queue_backlog` is the number of messages waiting in the app's queues or held
by a worker, and `queue_oldest_age_seconds` is how long the oldest waiting
message has waited. Use them to hear about a [worker](workers.md) that falls
behind:

```bash
printf '%s\n' "$ALERT_SECRET" | gregale alert create --app my-worker --name "jobs backing up" \
  --metric queue_oldest_age_seconds --comparison gt --threshold 600 --window-spec 15m \
  --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

Both compare the latest reading, refreshed every 30 seconds. The backlog
count stops at 100,000, and an empty queue reads 0. These rules are
webhook-only. `queue_depth` is a different signal: requests the gateway holds
while an instance wakes.

### Log search alerts

Where log search is enabled (preview), `log_search_matches` counts the log
events matching a set of [log search](log-search.md) filters during the
window: 5xx responses on one route, runtime errors mentioning the database,
failed builds. Pass the filters as `log_query`, or name a saved search and the
CLI copies its filters into the rule:

```bash
printf '%s\n' "$ALERT_SECRET" | gregale alert create --app shop --name "checkout 5xx" \
  --metric log_search_matches --saved-search checkout-5xx --comparison gt --threshold 20 \
  --window-spec 15m --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin

printf '%s\n' "$ALERT_SECRET" | gregale alert create --app shop --name "database errors" \
  --metric log_search_matches --log-query 'source=runtime&level=error&q=database' \
  --comparison gt --threshold 0 --window-spec 1h \
  --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

The rule keeps its own copy of the filters, so editing or deleting the saved
search later does not change it. Counts include every occurrence of a
deduplicated event. These rules are webhook-only and support windows up to
`24h`. If the search cannot finish in time, the rule is `unknown` for that
evaluation rather than firing or clearing.

Runtime lines are counted as [log search](log-search.md#runtime-lines)
indexes them: at most 120 warning and error lines per app per minute on each
node, and 600 per account per minute. A burst past those budgets counts as
the budget, not the burst, so set thresholds well below them; a minute that
hit a budget has a `system` line saying so.

### Route monitor and canary hold alerts

Production route monitoring and the route health canary guard are a preview
and may not be enabled for your account. Where they are, two app metrics send
route events to notification channels, so they reach you without a webhook
receiver:

- `route_monitor_incidents` counts the app's production route monitor
  incidents open at any time within the window: still open, or closed within
  it.
- `route_health_holds` counts the app's in-flight canaries the enforced route
  health guard holds now, plus the canaries it aborted within the window. A
  guard that still holds a canary when its hold deadline passes aborts it.

```bash
gregale alert create --app shop --name "route incidents" \
  --metric route_monitor_incidents --comparison gt --threshold 0 --window-spec 15m \
  --channel OPS_EMAIL_ID
```

A firing notification lists up to five incidents or holds with their route,
signal and reason. Both rules are notification-only and accept windows `5m`,
`15m`, `1h`, `6h` and `24h`. The presets "Route monitor incident" and "Canary
held by route health" create them with `gt 0` over 15 minutes. Each needs its
feature released for the account: production route monitoring for incidents,
the route health canary guard for holds.

## Out-of-memory kills

`oom_kills` counts the app's instances the kernel killed for running out of
memory within the window: the kills `gregale debug status` lists. One kill now
and then can be a traffic spike; repeated kills mean the app needs more memory
than its plan gives it, and requests fail while instances restart.

```bash
gregale alert create --app shop --name "Out of memory" \
  --metric oom_kills --comparison gt --threshold 0 --window-spec 1h \
  --channel OPS_EMAIL_ID
```

The rule needs an app and accepts every alert window and action.

## Boot, job and cron failures

`boot_failures` counts the times the app's instances failed to start within
the window. An app that crashes on start (a missing secret, a bad config, a
failed migration) can still answer some requests between attempts, so
`api_up` and the error rate may stay quiet while visitors wait on failed
wakes. Boots of a canary's mirrored candidate do not count. The rule needs an
app.

`job_failures` counts the [job](jobs.md) runs in your account that finished
`failed` or `dead_letter` within the window. Jobs belong to the account, not
an app, so the rule counts every job whichever app you create it on. Add
`--job <name>` (`job_name` in the API) to count only one job's runs, so a
noisy job does not hide the others.

Failed [cron](crons.md) runs are counted by `failed_invocations` with
`--failure-source cron`. Add `--cron <id>` (`cron_id`) to count only one
cron of the app; `gregale cron list` shows the ids.

```bash
gregale alert create --app shop --name "Nightly export failed" \
  --metric job_failures --job nightly-export \
  --comparison gt --threshold 0 --window-spec 24h --channel OPS_SLACK_ID

gregale alert create --app shop --name "Billing cron failing" \
  --metric failed_invocations --failure-source cron --cron 3f2c9d1e-0b7a-4c55-9f1e-2d6a8b4c7e10 \
  --comparison gte --threshold 2 --window-spec 1h --channel OPS_SLACK_ID
```

`gregale alert update <id> --job other-job` changes the filter and
`--job=` (or `--cron=`) removes it. The cron must fire in the rule's
environment: a stage's cron needs a rule created with `--env`.

A changed schedule or path in `gregale.yaml` replaces the cron with a new id.
When the job or cron a rule names no longer exists, the rule shows
`degraded` in `gregale alert list` instead of counting zero; point it at the
new one with `--cron <id>` or `--job <name>`.

When one of these rules fires, the notification lists the newest failures
it counted, up to 5:

- `boot_failures`: when each boot failed, the deployment and the node.
- `job_failures`: the job, the run id, how many tasks failed and the first
  failed task's error.
- `failed_invocations`: the source and path, the cron, the number of
  attempts and the last error.

Errors are cut to one line of 200 bytes. They reach every channel the
rule delivers to, so keep secrets out of your error messages.

`job_failures` supports the webhook action only. `boot_failures` also takes
`--action rollback` together with `--post-deploy-rollback-window`: it rolls
back a release that already finished, judged only on that release's own
boots. Its failed boots since the release went live must meet the rule, and
it must not have started once. A failed boot counts only on a node that
started other apps in the same window, so a broken node or a platform
incident never rolls your release back. A release that crashes on start rolls
back. A canary still in flight is never rolled back or demoted on this
metric, and a release rolled back this way is not rolled back again.

```bash
gregale alert create --app shop --name "Crash on start" \
  --metric boot_failures --comparison gte --threshold 3 --window-spec 15m \
  --action rollback --post-deploy-rollback-window 30m --channel OPS_SLACK_ID
```

```bash
gregale alert preset enable boot_failing --app shop --channel OPS_SLACK_ID
gregale alert preset enable job_failures --app shop --channel OPS_SLACK_ID

# Or set your own threshold:
gregale alert create --app shop --name "Boot failures" \
  --metric boot_failures --comparison gte --threshold 5 --window-spec 1h \
  --channel OPS_SLACK_ID
```

## Missed cron runs

`cron_missed_runs` counts a [cron](crons.md)'s scheduled times since its last
successful run. It fires however the cron stopped working: its runs fail,
Gregale paused it after its runs kept failing, the app has no live
deployment, a budget hold stops it, or its runs never start. A failing cron
also shows up in `failed_invocations`; a cron that stopped running does not.

A scheduled time counts as missed 15 minutes after it passed (plus the
command timeout for a command cron) if no run has succeeded since. Changing
the schedule, enabling the cron, or the end of a pause starts the count
again.

Without `--cron`, the rule watches every enabled production cron of the app
and reports the cron that missed the most. Crons you disabled yourself are
not watched. Add `--cron <id>` to watch one cron. The window does not apply;
the comparison is `gt` or `gte` and the threshold is a whole number of
scheduled times. Stage crons are not watched yet, so the rule cannot be
created with `--env`.

```bash
gregale alert preset enable cron_missed --app shop --channel OPS_SLACK_ID

# Or for one cron, after two missed hourly runs:
gregale alert create --app shop --name "Billing cron stopped" \
  --metric cron_missed_runs --cron 3f2c9d1e-0b7a-4c55-9f1e-2d6a8b4c7e10 \
  --comparison gte --threshold 2 --window-spec 1h --channel OPS_SLACK_ID
```

The notification names the late crons, up to 5: what each runs, how many
scheduled times it missed, its last success, and why Gregale paused it, if
it did. The rule supports the webhook action only.

The `boot_failing` preset fires at 3 failed boots in 15 minutes; the
`job_failures` preset fires on any failed run within 60 minutes. Both wait 60
minutes before firing again.

## Hosted agent failures, loops, spend, scores and missed schedules

`agent_run_failures` counts the runs of your
[hosted agents](agents-as-code.md) that failed, timed out or ran out of memory
within the window, whatever started them. Development and test runs do not
count. A rule counts the agents its app declares and the agents of your account
that no app declares. On an app of an organization it counts only the app's.
Add `--agent <name>` (`agent_name` in the API) to watch one agent.

`agent_missed_runs` counts a schedule's times since its last successful run. It
fires however the agent stopped: its runs fail, the app has no live release or
is in maintenance mode, or its times are skipped because the run before was
still going or the app was at its limit of workflow runs. A time counts as
missed 15 minutes plus the agent's timeout after it passed. A run that still
waits, for example for an approval, does not count as missed. Without
`--agent`, the rule reports the schedule of the app that missed the most. A
schedule you remove in a release is no longer watched.

```bash
gregale alert create --app shop --name "Agent runs failing" \
  --metric agent_run_failures --comparison gte --threshold 3 --window-spec 1h \
  --channel OPS_SLACK_ID

gregale alert create --app shop --name "Nightly report stopped" \
  --metric agent_missed_runs --agent nightly-report \
  --comparison gte --threshold 2 --window-spec 24h --channel OPS_SLACK_ID
```

`agent_run_loops` counts the runs that got stuck: they made the same tool
calls 5 times in a row and got the same results (see
[runs that loop](agent-run-tools.md#runs-that-loop)). It counts the same agents
as `agent_run_failures`, without development and test runs, in the window where
the loop was first seen.

`agent_run_spend_usd` is what your agents' runs spent on models, in dollars. It
adds up the whole spend of each run that made a model call within the window,
development and test runs included, so it can be above what was spent in the
window alone.

```bash
gregale alert create --app shop --name "Agent is stuck" \
  --metric agent_run_loops --comparison gte --threshold 1 --window-spec 15m \
  --channel OPS_SLACK_ID

gregale alert create --app shop --name "Agents cost too much" \
  --metric agent_run_spend_usd --comparison gt --threshold 25 --window-spec 24h \
  --channel OPS_SLACK_ID
```

`agent_run_score_avg` is the average [score](agent-run-tools.md#score-runs), from 0
to 1, of the runs that were scored within the window, by you, your end users or a
model. It fires when the average is low, so it uses `lt` or `lte`. A run with
several scores counts once, with their average. Add `--score <name>`
(`agent_score_name` in the API) to average one score only. The rule stays quiet
until 5 runs in the window have a score.

```bash
gregale alert create --app shop --name "Answers got worse" \
  --metric agent_run_score_avg --agent support --score accuracy \
  --comparison lt --threshold 0.7 --window-spec 24h --channel OPS_SLACK_ID
```

The window does not apply to `agent_missed_runs`, whose threshold is a whole
number of scheduled times. The other rules but the score use `gt` or `gte`. All five support the webhook
action only and watch production, so they cannot be created with
`--environment`. The notification names the newest failed runs, the late
schedules, the newest loops, the most expensive runs or the
lowest scores, up to 5. When the agent a rule names no longer exists, the rule shows
`degraded`. The metrics need hosted agents enabled for the account.

You also get an email without any rule when a scheduled agent stops working:
see [agents as code](agents-as-code.md#when-a-scheduled-agent-stops-working).

## Managed cache alerts

`cache_memory_used_pct`, `cache_evicted_keys` and `cache_resets` watch a
[Redis-compatible cache](redis.md#usage-and-alerts). Set them on the cache's
name as the app:

```bash
gregale alert preset enable cache_memory_high --app sessions --channel OPS_SLACK_ID
```

They read the usage samples taken while an app is connected to the cache, so
a cache with no connected app does not fire. They accept the webhook action
only and windows `5m`, `15m`, `1h`, `6h` and `24h`. The `cache_memory_high`
preset fires when memory use reaches 90% of the limit within 15 minutes; the
`cache_reset` preset fires when the cache came back empty within an hour.

## AI budget alerts

`ai_budget_alerts` counts the AI budget thresholds crossed within the window
by the AI gateway integrations bound to the app: 80% and 100% of an
integration's daily token or cost budget or monthly cost budget, and of the
per end user, per tag and app budgets. Another app's own budget is not
counted. Rules on it reach your notification channels (email, Slack and the
rest), so you hear about a spent budget without a webhook receiver; the app's
`outbound.ai_budget.threshold` webhook is still sent.

```bash
gregale alert create --app shop --name "AI budget" \
  --metric ai_budget_alerts --comparison gt --threshold 0 --window-spec 15m \
  --channel OPS_EMAIL_ID
```

A firing notification lists up to five crossings with the integration, the
budget, how much of it was used and, for a per end user or per tag budget,
whose. The rule is notification-only and accepts windows `5m`, `15m`, `1h`,
`6h` and `24h`. The preset "AI budget threshold" creates it with `gt 0` over
15 minutes. It needs the AI gateway enabled for the account.

## Negative margin alerts

`negative_margin_customers` counts your platform tenants (customers) whose
margin for the current month is below zero: what they paid you in USD minus
their estimated cost, as the [customer ranking](platform-tenants.md) computes
it. Customers billed in another currency have no margin and never count.
Gregale ranks the month once an hour for accounts with a rule on the metric,
so use windows `1h`, `6h` or `24h`. Customers belong to the account, so a
rule on any app counts them all.

```bash
gregale alert create --app shop --name "Customer margin" \
  --metric negative_margin_customers --comparison gt --threshold 0 --window-spec 1h \
  --channel OPS_EMAIL_ID
```

A firing notification lists up to five customers, most negative first, with
their margin, cost and revenue. If the hourly ranking could not read every
part (usage, cost, AI spend or statements) or there are more customers than
it ranks, it records nothing; a check older than two hours reads as no data,
so the rule is degraded rather than quiet. The preset "Customer margin
negative" creates the rule with `gt 0` over an hour and a daily cooldown.

## Sandbox refusal alerts

`sandbox_refused_connections` counts the connections your
[sandbox sessions](sandbox-beta.md) tried and were not allowed to make within
the window: a host their rules refuse, a private address, a name the platform
never allows or a request a credential's rules refuse. Connections refused
because a session already had too many open do not count. Sessions belong to
the account, so a rule on any app counts them all.

```bash
gregale alert create --app shop --name "Sandbox refusals" \
  --metric sandbox_refused_connections --comparison gte --threshold 100 --window-spec 1h \
  --channel OPS_SLACK_ID
```

A firing notification lists up to five destinations, most refused first, with
how many sandboxes tried each and why it was refused. The rule is
notification-only and accepts windows `5m`, `15m`, `1h`, `6h` and `24h`. To
hear about one session at a time, use the `sandbox.connections_refused`
[event](events.md) instead.

## When a rollback alert fires

What `--action rollback` does depends on the release:

- **While a release is rolling out** (a canary or a service rollout), the
  alert stops it and returns traffic to the release it was replacing. The
  numbers are the whole app's, not only the new release's: errors from the old
  release can also stop a rollout.
- **After a release finished**, only within the rule's
  `--post-deploy-rollback-window`, and only when the release's own requests
  show the problem. Quiet apps often lack enough requests for that.

Gregale rolls back at most once in a row: a release that is itself the result
of a rollback stays.

`gregale alert actions --app APP` lists every attempt with its reason. When a
rollback fails, or is still blocked after 10 minutes, Gregale emails the
account owner the reason and the commands to finish it by hand. You get no
email when there was nothing to undo: the release had already changed, its own
requests were healthy, or the alert fired after the window.

A failed rollback is not retried on its own. If the alert is still firing when
the rule's cooldown ends, it fires again and tries again; use a short
`--cooldown-minutes` on rollback rules.

## SLO alerts

`slo_budget_burn` and `slo_budget_remaining_pct` watch one of the app's own
SLOs, named with `slo_id`. See [SLOs and error budgets](slos.md#alert-on-an-slo).
## Synthetic check alerts

`synthetic_check_consecutive_failures` and `synthetic_check_latency_p95_ms`
watch one of the app's synthetic checks, named with `synthetic_check_id`. See
[synthetic checks](synthetic-checks.md#alert-on-a-check).

## Event consumer routing alerts

Consumer health rules require an app subscription UUID in the immutable
`event_subscription_id` field (`--event-subscription-id` in the CLI), a window
up to 24h, and webhook action. They observe backlog, retries scheduled, terminal
routing failures, routing latency, continuous pause duration, and drain rate.
Paused consumers suppress all of these except the pause-duration metric.
Compacted history and insufficient terminal samples skip rate evaluation.
Drain-rate rules skip idle consumers. See [consumer health](events.md#consumer-routing-health-and-maintenance-alerts)
for metric names, units, and sample thresholds.

Consumer execution alerts use `--event-subscription-id` with
`event_execution_dead_letters`, `event_execution_dead_letter_rate_per_second`,
`event_handler_failure_pct`, or `event_completion_latency_p95_seconds`. These
webhook-only rules observe retained admitted executions, including handler
replays. Supported windows are `5m`, `15m`, `1h`, `6h`, and `24h`. Unlike routing
alerts, they remain active during subscription pauses. Truncated observations,
missing roots, unknown states, or insufficient samples produce `unknown`.
Failure percentages require 20 retained success/failure attempts, and completion
latency requires one success. See [consumer execution health](events-operations.md#consumer-execution-health)
for retention coverage and the distinction between backlog and formation rate.

## Custom metric alerts

Where custom metric history is enabled (preview), you can alert on a
number you push yourself — orders waiting, failed payments, documents awaiting
OCR. Name the metric with `custom_metric_name` (`--custom-metric` in the CLI):

```bash
printf '%s\n' "$ALERT_SECRET" | gregale alert create --app shop --name "orders backing up" \
  --metric custom_metric --custom-metric orders_pending --comparison gt --threshold 1000 \
  --window-spec 15m --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

A gauge is compared on its average over the window, so `5m` follows the
current value and `1h` asks whether it stayed there. A counter (an
OpenTelemetry cumulative sum) is compared on its per-second rate over the
window. If nothing was pushed in the window, or the metric was deleted, the
rule is `unknown` and does not fire: a stopped pusher never satisfies a "below"
rule by silence. These rules are webhook-only and support windows up to `24h`.

A rule on a labelled metric reads its aggregate (the sum of a counter's
series, the maximum of a gauge's). To watch one series instead, give its exact
labels with `custom_metric_labels` (`--metric-label key=value`, repeatable):

```bash
printf '%s\n' "$ALERT_SECRET" | gregale alert create --app shop --name "email queue backing up" \
  --metric custom_metric --custom-metric queue_depth --metric-label queue=emails \
  --comparison gt --threshold 500 --window-spec 15m \
  --webhook-url https://example.com/hooks/gregale --webhook-secret-stdin
```

A series that stops being pushed leaves the rule `unknown`, as for a whole metric.
See [custom metrics](scaling-policy.md#custom-metrics) for pushing values.
