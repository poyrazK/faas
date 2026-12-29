# ADR-045 — Customer-configurable alert rules (issue #396)

Status: accepted on the ADOPT branch (issue #396 closure).
Deciders: platform owner; reviewed under issue #396.

## Context

Customers today can be alerted about **money** but not about
**breakage**. The existing customer-alerting surfaces cover spend
(#263 spend alerts, #262 quota warnings, #264 MTD projection).
Operator alerting (#275, #278) watches the platform, not the
customer's app. The web console's Alerts page today simply states no
rules can be configured.

The data dependency that blocked this is now closed: #273 shipped
`GET /v1/apps/{slug}/metrics` over a closed `range` vocabulary, and
`/v1/invocations` carries terminal state + `last_error` for cron /
queue / delayed-task runs. What's missing is the rule store, the
evaluator, and delivery.

## Decision

### Delivery channel

Webhook only. Email is deferred behind #246, which is the
sustained-outage ticket for the mail transport (today a fresh deploy
defaults to `LogSender` and silently drops mail, and no caller
retries on `mail.ErrTransient`). Criterion 5 of #396 says "email …
or webhook" — webhook alone satisfies it. A second channel can land
once the mail path is hardened.

### Evaluator location

meterd. Added as a sixth loop modelled on the quota tick. meterd
gains Prometheus reach (`FAAS_PROMETHEUS_URL`); today meterd has
zero outbound HTTP. The shared PromQL builders live in a new
`pkg/appmetrics` so the apid metrics endpoint and the alert
evaluator can't drift.

### Condition model

Two-source, both constrained to the same closed window vocabulary
(`5m,15m,1h,6h,24h,7d,15d` from the metrics endpoint, defined in
migration `00023`):

| `metric`            | Source        | Evaluator path                  |
|---------------------|---------------|---------------------------------|
| `error_rate_pct`    | Prometheus    | `pkg/appmetrics` PromQL         |
| `latency_p50_ms`    | Prometheus    | `pkg/appmetrics` PromQL         |
| `latency_p95_ms`    | Prometheus    | `pkg/appmetrics` PromQL         |
| `latency_p99_ms`    | Prometheus    | `pkg/appmetrics` PromQL         |
| `cold_start_pct`    | Prometheus    | `pkg/appmetrics` PromQL         |
| `request_count`     | Prometheus    | `pkg/appmetrics` PromQL         |
| `failed_invocations`| Postgres      | `CountFailedInvocationsSince`   |

The closed vocabulary is what satisfies criterion 3: the evaluator
cannot ask Prometheus for data outside `prom_retention_days:15`,
because the window itself cannot be set to anything else.

### Account-scoping + nullable `app_id`

Rules are account-scoped on the FK root. `app_id` is NULLABLE on
purpose: NULL means **account-wide**. The CHECK constraint
`alert_rules_failure_source_xor_chk` ties `failure_source` to
`metric='failed_invocations'` so an account-wide rule still pins a
single source dimension when its metric demands one.

### Cool-down (criterion 4)

Two complementary primitives:

1. **State transition** — a rule only fires on `ok → firing`.
   Subsequent breaching ticks do nothing. `firing → ok` happens on a
   healthy evaluation.
2. **Idempotency-key UNIQUE on `alert_deliveries`** — even across a
   flapping `ok → firing → ok → firing` cycle, the
   `idempotency_key` (rule_id + ':' + floor(epoch/cooldown_seconds))
   bucket suppresses a second delivery inside `cooldown_minutes`.

`ClaimAlertFire` is the atomic compare-and-advance primitive. It
mirrors `LoadAndStampLastQuotaWarning` (the CTE captures the OLD
stamp *before* the UPDATE; a naive `returning col = $2` is trivially
true post-update and was the regression CI caught in PR #69 — see
`pkg-state-usage-monthly-tz-compare.md`).

### Degraded-source rule (criterion 7)

Never fire when the metric source is degraded. Zeroed fields on a
degraded read would make `error_rate_pct < 5` trivially true and
fire every "below threshold" rule on the fleet. The gate is a single
string-prefix check (`Source` starts with `"degraded: "`); the
evaluator increments `meterd_alert_skipped_degraded_total` and moves
on.

### SSRF defence

Customer-supplied webhook URLs are reused through `pkg/oci/egress.go`.
It already denies RFC1918, CGN, loopback, link-local (IMDS), ULA,
multicast, and explicitly closes the DNS-rebinding hole by refusing
both hostnames that *resolve* into a denied range and direct IPs in
a denied range. The check runs **twice**: at rule-create validation
(fast 400 with `code: alert_webhook_denied`) and again at dial time
via the `EgressDialContext` transport hook, because DNS can change
in between.

### Secret handling

`webhook_secret` is write-only. Sealed with `secretbox.SealOne`
(age/X25519, existing host key — NOT a new env KEK). Reads return a
masked constant. Never logged (§11). Re-sealing is part of the
`PATCH` surface as an optional pointer field; a `nil` skips the
reseal.

### Scope reuse

Reuse `ScopesReadSurface` / `ScopesDeployWriteSurface` rather than
adding `alerts:read` / `alerts:write`. Scopes are an API-key
back-compat surface; crons set the precedent.

### Limits

`AlertRuleLimitPerApp` / `AlertRuleLimitPerAccount` sit beside the
cron limits in `pkg/api/limits.go`. Fail-closed accessors. Per-plan
defaults: Free **0/0** (gated to 402), Hobby 3/10, Pro 10/30, Scale
25/100.

### Console (criterion 9)

The production console is the separate `faas-frontend` repo (PR #160
deleted `website/`); a tracking issue is filed there. The in-repo Go
dashboard page (`pkg/dashboard/templates/app_alerts.html`) ships in
PR 4 as the operator-visible artifact.

## Consequences

- **PR split**: four PRs (PR 1 stores, PR 2 metrics+webhook lib,
  PR 3 API surface, PR 4 evaluator+console+e2e). The four together
  close #396; the latter three cannot land without PR 1.
- **meterd gains an outbound HTTP dependency** (Prometheus + webhook
  delivery). Operators who run meterd without network egress for
  these paths are out of scope — the metadata URL is a new
  deployment-time knob.
- **Cross-app `failed_invocations` queries** now happen every
  `FAAS_ALERT_INTERVAL` (default 60s). The `invocations_app_pending_idx`
  partial index serves most of them; the cross-app aggregate scan is
  the worst case for a noisy customer and lives only on the
  per-tick sweep.
- **CWE-918 (SSRF) avoided in three layers**: validator fast-fails
  obvious cases, the OCI dialer double-checks DNS at dial time, and
  the meterd retry loop always re-dials against the freshest DNS
  answer.

## Amendment 1 (2026-11-28): failure filters and failure details

- **Filters.** A `job_failures` rule can name one job (`job_name`): it then
  counts only the failed runs of the account's job with that name. A
  `failed_invocations` rule with `failure_source = cron` can name one cron of
  its app (`cron_id`). Jobs are named because the name is unique in the
  account (among live jobs; the filter ignores deleted jobs' runs) and is how
  the CLI addresses a job. Crons have no name and the CLI addresses them by
  id, which a deploy keeps until the cron's schedule or path changes: the
  manifest then replaces the cron with a new id. Neither filter is a foreign
  key, so deleting the target does not delete the rule; the evaluator degrades
  a rule whose job or cron is gone, so it shows as needing a new target
  instead of counting zero. On create, and on an update that changes the
  filter or metric, apid checks that the job is live and that the cron
  belongs to the app and fires in the rule's environment (production, or the
  rule's stage). An update that leaves the filter alone is not re-checked, so
  such a rule can still be renamed, disabled or re-pointed.
  `alert_rules_job_name_chk` and `alert_rules_cron_id_chk` keep the shape.
  A cron-filtered rule needs the store's `FailureAlertDetailer`; on
  a store without it the rule degrades instead of counting every cron.
- **Details.** A firing `boot_failures`, `job_failures` or `failed_invocations`
  notification to a channel lists up to 5 of the newest failures it counted:
  boot time, deployment and node; job, run, failed tasks and the first failed
  task's error; invocation source, path, cron, attempts and last error. An
  `any` rule's details come only from the sources its count sums. Error
  text is collapsed to one line and cut to 200 bytes, and each note to 500
  bytes like route notes. The details go to the customer's own channels only,
  the same as the log lines alerts already carry. A read failure sends the
  notification without them.

## Follow-ups (not this ADR)

- #246 — wire real mail transport + retry; then add email as a
  second channel.
- `faas-frontend` issue for the console Alerts page.
- `POST /v1/alert-rules/{id}/test` — synthetic delivery for
  first-time setup.

## Amendment 2 (2026-11-29): missed cron runs

- **Signal.** `cron_missed_runs` is a dead-man switch for crons: the
  number of a cron's scheduled times since its last successful run. A
  failing cron is already visible through `failed_invocations`; a cron that
  stops running is not. Crons stop silently when schedd pauses them after
  failing runs (`suspended_reason` `failing`), while the app has no live
  deployment, under a strict budget hold, or when runs never start. Counting
  from the last success covers all of these, failures included, so one rule
  answers "did my cron do its job".
- **Counting.** The count starts at the latest of the cron's creation, its
  schedule anchor (a schedule change, an enable or a lifted suspension) and
  the scheduled time of its newest successful run: a completed HTTP
  invocation (`invocations.due_at`) or a succeeded command task
  (`app_tasks.scheduled_for`). A scheduled time counts once
  `CronMissedRunGrace` (15 minutes, plus a command cron's timeout) has
  passed. The count stops at `CronMissedRunsMax` (1,000), which also bounds
  the threshold. Both live in `pkg/api/limits.go`.
- **Scope.** A rule is on an app. `cron_id` (amendment 1's filter, widened
  in `alert_rules_cron_id_chk`) narrows it to one cron; without it the rule
  watches every enabled production cron and reports the maximum, and the
  notification names the late crons. A cron the customer disabled, a
  clone's paused copy and a deleted app's crons are not watched; crons
  Gregale stopped are. Production only for now: stage crons fire in their
  own environment and need the stage rule plumbing
  (`alert_rules_environment_enabled_chk`).
- **Shape.** `alert_rules_cron_missed_runs_chk`: webhook action, an app, no
  environment, `gt` or `gte`. The rule's window is not used. A rollback on
  a cron's misses would undo releases for reasons outside the release.
- **Preset.** `cron_missed`: `gte 3`, 60-minute cooldown, Hobby and up
  (Free has no crons).

## Amendment 3 (2026-12-25): hosted agents

ADR-20261225110748 §5 adds two metrics for hosted agents, both behind the
`agents` capability.

- **`agent_run_failures`** counts agent runs that ended `failed`, `timed_out` or
  `out_of_memory` in the window, whatever started them, except `dev` and `test`
  runs. Agents belong to an account and may have no app, but a rule is on an
  app. So a rule counts the agents its app declares and the account's agents
  that no app declares. On an organization's app it leaves the latter out:
  members read the rule, and those agents are its creator's own.
- **`agent_missed_runs`** counts, per schedule, the times since that schedule's
  last successful run, as `cron_missed_runs` does per cron, and reports the
  worst. It reads `workflow_schedule_cursors`, which outlive a lost release, and
  the runs of the generated workflow. The count starts at `schedule_since`,
  which moves only when the schedule's times change, or at the oldest run kept
  (30 days). A time is missed after `CronMissedRunGrace` plus the version's
  timeout, unless its run is still going.
- **A removed schedule is not watched.** The rule skips a cursor whose schedule
  the live release does not declare, and schedd deletes such a cursor after
  `AgentScheduleCursorIdle`, so adding the schedule again later does not count
  the gap. Without a live release the cursor stays: the app has stopped.
- **`agent_name`** narrows both to one agent (`alert_rules_agent_name_chk`). It
  is a name, not an id, because a deploy may delete an agent and declare it
  again. A rule whose agent is gone degrades.
- **Shape.** `alert_rules_agent_metrics_chk`: webhook action, an app, no
  environment, `gt` or `gte`.
- **No presets.** The preset catalog is the same for every account, and the
  capability is not.
- **The email without a rule** is not an alert rule. meterd keeps one row per
  agent in `agent_schedule_health` and emails the account on a change. It looks
  only at runs a schedule started, so requests from an API or a customer never
  make it flip, and spaces the "stopped" emails of one agent by
  `AgentScheduleEmailSpacing`.
  An organization's app emails the member who created it and, once they have
  left, its owners and admins (`pkg/noticerecipients`, as for agent approvals).
- **Times an account could not run its schedules are not missed.** schedd moves
  `schedule_since` along while the account is suspended or on a hold.

## Amendment 4 (2026-12-28): agents that loop or cost too much

ADR-20261222121500 amendment 5 adds two metrics beside those of amendment 3, with
the same scope, `agent_name` filter, shape and capability.

- **`agent_run_loops`** counts the runs whose first loop was seen in the window,
  except `dev` and `test` runs.
- **`agent_run_spend_usd`** adds up the model spend of the runs whose spend last
  changed in the window, `dev` and `test` runs included, because they cost the
  same. It is the whole spend of each such run, not only the window's part:
  the spend ledger keeps one total per run, and an alert that comes early is
  better than one that misses a long run.
