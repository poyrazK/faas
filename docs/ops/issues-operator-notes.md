# Issues: operator notes

Installation, rollout and engineering notes behind the customer
[Issues guide](../issues.md) and [Issues reference](../issues-reference.md).
They moved here so those pages can be published at beta (ADR-20261028200304).

## OTLP partial rejections and ingestion metrics

OTLP partial rejections increment the issue-ingestion outcome counters; `invalid`
counts rejected log records or spans, while quota and conflict outcomes retain
their existing labels.

## HTTP issue pipeline (gateway handoff, retries, upgrade order)

HTTP 5xx observations are a separate source from instrumented exceptions.
They group by status and error class per app (`http-status-v1`, grouping
version 4), across routes and methods: one failing handler or backend is one
issue, titled for example `HTTP 500 Internal Server Error from the app`. The
issue's detail lists its busiest routes (`routes`, at most 20) with their
counts; a split rule on `route` separates a route that fails for a different
reason. A 502, 503 or 504 the app itself returned has the `upstream_5xx`
class and its own issue (`… from the app (a service it calls failed)`): the
app's proxy or client could not reach something it depends on. A 5xx the app
never began to answer is Gregale's (`wake_failed`) and opens no issue.
HTTP issues recorded before this grouping keep their version-1 identity
(route, status and class); new occurrences open version-4 issues.
When the app's SDK reported an exception for the same request ID, the
gateway's 5xx for that request joins the exception's issue and is not counted
again (ingestion outcome `attached_exception`). apid holds each gateway record
until ten seconds after its request so that the app's report, which the SDKs
send at once, usually arrives first; at most 4,096 records (256 per app) wait,
and past that bound a record is recorded without waiting. A report arriving
later than that leaves both issues. Updated gateways assign a
unique ID to each emitted record, independent of a caller-supplied request ID.
Older gateways retain their previous request-ID-based deduplication until they
are upgraded. New gateways keep per-millisecond counts in folded 5xx records,
so issue windows and alerts can count failures on the correct side of a time
boundary. The millisecond buckets cover one UTC second per record. Older gateway
records do not contain that timing evidence, and windows crossing their batch
boundaries remain approximate. Apply the schema and upgrade all apid writers
before upgrading gateways if precise timing is required: an older apid ignores
the new bucket field, and those timestamps cannot be recovered later.
If the gateway's legacy error stream fails or apid reports that its Issue
handoff queue is full, the gateway keeps eligible HTTP
Issues in a separate bounded in-memory queue and retries them using their
stable event IDs. It does not retry the legacy counter, whose commit may have
been ambiguous. The queue holds at most 1,024 records, at most 128 per app,
for up to an hour; overflow, expiry or a gateway restart can lose records.
Up to eight retries run concurrently, with at most one retry per app. An apid
busy with the same app asks the gateway to retry instead of holding a worker.
Deploy apid before gateways: older apid versions do not report handoff overflow
and do not implement the retry RPC, so queued records wait until a compatible
apid is available or expire. Successful handoff is still in memory; a receiver
restart or a later exhausted retry can lose a record after acknowledgement.
If recording an HTTP Issue fails transiently, apid retries the Issue independently
of the legacy error count. Initial attempts allow 128 concurrent records, at most 8 per app. Up to 1,024
additional records can wait for an initial attempt, at most 128 per app. Retries
run at most 128 at a time, at most 8 per app; database attempts for one app
serialize before they enter the four-slot telemetry ingest gate. Another 1,024 failed records can
wait for a retry slot, at most 128 per app. They remain in memory for up to an
hour from the initial attempt; a full queue, expiry, or process restart can
still lose records.
The per-attempt database timeout starts after admission, so time spent waiting
for the app or telemetry gate does not use the database execution budget.
The `retry_recovered`, `retry_dropped`, and `retry_skipped` ingestion outcomes
expose recovery, exhaustion, and events no longer eligible for ingestion.

## Build-time source-map publication rollout

Operators must update both builderd and the builder guest before enabling this
source-file opt-in. An old guest with a new builderd fails closed on the missing
handoff; an old builderd does not understand the opt-in. Native builder acceptance
of the dual-export path remains a rollout requirement.

## Compound alert rollout

Apply the compound-alert migration and upgrade all apid consumers before
customers enable the compound policy or its native Slack event
([ADR-1745](../adr/1745-shared-window-issue-compound-alerts.md)).

## Application error alerting compared with Sentry

The current application-error alert surface has these boundaries (reviewed
2026-10-15 against Sentry's [issue alert configuration](https://docs.sentry.io/product/alerts/create-alerts/issue-alert-config/)):

| Workflow | Gregale today | Remaining gap |
| --- | --- | --- |
| New issue and release-aware regression | Durable lifecycle webhooks; native Slack environment allowlist and shared per-group cooldown with draft preview | Lifecycle triggers and general trigger/filter/action rules |
| Customer impact | One standalone 24-hour impact policy per app plus compound rules with per-rule impact windows and thresholds | Verified customers differ from Sentry user counts; traffic-relative impact is not supported |
| Event frequency | Up to ten per-issue rules with rolling windows from one minute to one day | Rates relative to traffic, anomaly detection and OR/nested conditions |
| Environment routing | Exact frequency/compound-rule selectors and native lifecycle-alert environment allowlist; groups remain separate | Lifecycle filtering for generic webhook subscriptions |
| Noise control | Frequency/compound-rule cooldowns, shared native new-issue/regression cooldown, ignore and response suppression | General suppression expressions and traffic-relative thresholds |
| Slack | OAuth workspace installation, verified team and per-rule channels, routing preview/history, revocation handling, native threads and retries | Rotating tokens and Enterprise Grid organization grants |
| Response | Native response inbox, dashboard/Slack acknowledgment and snoozing, reminders, backup-team escalation and handling history | Resolve and assign directly in Slack |

Native Slack delivery now connects application alerts to team channels.
Native application issues now have dashboard acknowledgment and snoozing.
Native reminders and backup-team escalation now follow shared response state;
tracker-sync incident policies remain independent. Ending an ignore
period does not retroactively notify about suppressed customer-impact crossings.

## Retained-event counter migration

The first new write per app after the retained-event counter migration initializes
the counter with a one-time scan; subsequent writes use database-maintained
counts and perform bounded expired-event cleanup.

## Weighted HTTP records during rolling upgrades

During a rolling upgrade or rollback, an older apid can still process a folded
HTTP record without preserving its weight. Treat HTTP issue totals and
frequency alerts spanning that interval as lower bounds. For retained windows,
`unknown_http_batches` counts records whose HTTP weight is unknown, and an
occurrence's `occurrence_count_exact` is false when its weight was not saved.
These identify incomplete coverage, not the number of missing failures. Older
writers may also have discarded entire count-only batches; those batches cannot
be detected from retained records, so a zero marker does not prove completeness.
Lifetime totals may remain lower bounds after detailed events expire. Complete the apid
upgrade before relying on weighted counts. The original per-record weights
cannot be reconstructed from retained issue events. Rolling back the schema
is blocked while weighted events remain, to avoid discarding known weights.

## Retention maintenance and attribution review after upgrades

Maintenance runs every minute with bounded batches; while a retention batch is
full, an independent worker drains further bounded batches once per second.
Cleanup skips apps with locked app or usage rows so other apps can make progress.
Expired ingest tokens are also deleted in bounded batches. Detailed occurrences expire
even when traffic stops. Aggregate issue/release totals and activity survive.
Expired tokens are removed; app deletion cascades all issue records. A Free
downgrade gates reporting and removes detailed occurrences on maintenance.
After upgrading the apid writers, a separate bounded review revisits previously
attributed events. Conflicting retained evidence revokes an identity; missing
or expired evidence alone does not. Finish the rolling upgrade before relying
on this review, since older writers do not enforce the newer correlation checks.

## Acceptance and staging smoke test

### Acceptance

`DATABASE_URL=postgres:///postgres make test-issues` creates private test databases
and runs real API, SDK-process, dashboard, attribution, webhook recovery, quota,
and retention checks. The gate refuses missing/disabled/unreachable PostgreSQL.
It does not deploy to production or require KVM because VM lifecycle is unchanged.

### Staging smoke test

`make issues-smoke` starts two minimal instrumented Node sample apps on loopback,
one per deployment token, and triggers an HTTP-handler failure and a worker
failure in each. It checks that each failure type forms one issue across both
releases and that the issue retains its occurrences and release history. Use a
dedicated staging app; the command groups its events into two smoke issues and
adds four retained events on every run. Events expire under the app's normal
Issues retention policy.

Create a short-lived issue token for each of two deployments of the same staging
app. Set the target before token creation so the CLI cannot fall back to its saved
API host, then save each one-time `g_issue_…` value securely:

```sh
export GREGALE_API_URL=https://api.staging.gregale.dev
export GREGALE_ISSUES_SMOKE_TARGET=api.staging.gregale.dev
export GREGALE_APP=issues-smoke
export GREGALE_ISSUES_SMOKE_ENVIRONMENT=staging
export GREGALE_ISSUES_SMOKE_DEPLOYMENT_A=DEPLOYMENT_UUID_A
export GREGALE_ISSUES_SMOKE_DEPLOYMENT_B=DEPLOYMENT_UUID_B
export GREGALE_TOKEN='your-Gregale-API-key-with-issue-read-access'

gregale debug issue token create --app "$GREGALE_APP" \
  --deployment "$GREGALE_ISSUES_SMOKE_DEPLOYMENT_A" \
  --environment "$GREGALE_ISSUES_SMOKE_ENVIRONMENT" --name issues-smoke-a --expires-in 24h
gregale debug issue token create --app "$GREGALE_APP" \
  --deployment "$GREGALE_ISSUES_SMOKE_DEPLOYMENT_B" \
  --environment "$GREGALE_ISSUES_SMOKE_ENVIRONMENT" --name issues-smoke-b --expires-in 24h

# Load the one-time values from your approved local secret store.
export GREGALE_ISSUES_SMOKE_TOKEN_A='g_issue_token_for_deployment_a'
export GREGALE_ISSUES_SMOKE_TOKEN_B='g_issue_token_for_deployment_b'
npm ci --prefix sdk/node --ignore-scripts --no-audit --no-fund
make issues-smoke
```

The hostname confirmation must exactly match `GREGALE_API_URL`; the hostname
must also identify staging, preview, sandbox, dev, or test. The smoke command
rejects the configured production API, requires HTTPS except for loopback, and
has no default API target. The smoke script uses the API token only to list and
read issues; the two issue-ingest tokens can report events only for their bound
deployments.

For a request debugger link check, also set
`GREGALE_ISSUES_SMOKE_REQUEST_ID` to a request ID from deployment A that has
unambiguous retained telemetry within five minutes of the smoke run. For an
invocation link check, set `GREGALE_ISSUES_SMOKE_INVOCATION_ID` to a real worker
invocation UUID belonging to the app. The command reports these checks as skipped
when either ID is absent; it never fabricates platform evidence.

## Evaluate grouping quality

`make issues-grouping-eval` compares the grouping strategies against a labeled
synthetic corpus, reporting false-merge pairs, false-split pairs, and same-family
precision/recall. App/environment namespaces remain separate. See
[the corpus guide](../../pkg/issues/evaluation/testdata/README.md) for input and metric
semantics. The initial 19 fixtures are a regression baseline, not production
accuracy evidence; add reviewed, sanitized real incidents before making rollout
claims. The evaluator uses no network or database and does not output event content.

Preview which cases would merge or split when switching strategies:

```sh
go run ./cmd/issues-grouping-eval -strategy cause-chain-v1 -compare-with failure-site-v1
```

The preview lists affected case IDs, their old/new group representatives and
structural grouping reasons: selected frame indexes, cause index, evidence basis
and discriminator kind. It omits messages, paths, code/override values, namespace
values and family labels. Case IDs are intentionally visible; use non-sensitive
identifiers. Group names are the smallest member case ID, so a fingerprint version
change alone does not appear as a membership change. This evaluates offline
strategy behavior; it does not simulate live manual merge/split rules.

Check future normalizer changes against the checked-in, reviewed synthetic
partition:

```sh
make issues-grouping-check
```

The same baseline is checked by the normalizer and evaluator test suites. A check
fails for **any newly incorrect pair**, even if total false merges/splits stay the
same or another pair improves. Existing incorrect pairs do not fail again unless
they are newly introduced. The JSON report separates new and fixed false merges
and splits. Previews alone return success when their inputs are valid; `-check`
requires a saved baseline and returns nonzero for regressions (exit 2 from the
compiled binary; `go run` wraps that exit).

For an independently reviewed, sanitized incident corpus:

```sh
go run ./cmd/issues-grouping-eval -corpus PATH -strategy cause-chain-v1 -write-baseline review.next.json
# Review the labeled corpus and snapshot before accepting it as a baseline.
go run ./cmd/issues-grouping-eval -corpus PATH -strategy cause-chain-v1 -baseline review.next.json -check
```

Snapshot creation uses a new private file and refuses to overwrite an existing
path. Checks never rewrite baselines. Snapshots bind the complete parsed corpus,
including labels and namespaces, with a SHA-256 digest; reordering cases or JSON
formatting is harmless, while changing fixtures requires an explicit new review.
The tool accepts the existing corpus array format and never infers incident truth
or exports incidents. Review sanitation and labels together, preserving grouping
differences that matter. See the [corpus guide](../../pkg/issues/evaluation/testdata/README.md)
and [ADR-1744](../adr/1744-issue-grouping-previews-and-baselines.md).

## Saved views / routing matcher rollback

The saved-views/routing-matcher migration refuses rollback while saved views or source/tag matchers are in use, so rollback cannot silently discard views or broaden routing policies.

## Slack workspace installation: platform Slack app configuration

Operator configuration (all set or all unset):

- `FAAS_ISSUE_SLACK_CLIENT_ID`
- `FAAS_ISSUE_SLACK_CLIENT_SECRET`
- `FAAS_ISSUE_SLACK_REDIRECT_URI` — exact HTTPS `/oauth/slack/callback` URL
- `FAAS_ISSUE_SLACK_APP_ID`
- `FAAS_ISSUE_SLACK_SIGNING_SECRET`

Register that redirect URL in the Slack app. Request bot scopes `chat:write`,
`channels:read`, and `groups:read`. Disable Slack token rotation: rotating grants
and Enterprise Grid organization installations are not supported yet. Configure
Interactivity at `https://<gregale-host>/integrations/slack/actions`, and Event
Subscriptions at `https://<gregale-host>/integrations/slack/events` with bot events
`app_uninstalled` and `tokens_revoked`. URL verification requires a valid Slack
signature. OAuth never supplies a signing secret; the operator sets it above.
No credentials configured means Connect is unavailable; partial configuration fails
apid startup. Existing manual bot-token setup remains available when disconnected.

## Slack signing-secret rotation

After rotating the platform Slack signing secret, app owners must reconnect Slack.

## Native Slack send-attempt budget during upgrades

Native Slack failures before dispatch (unavailable token key, readiness-check
failure) stop consuming the send-attempt budget only once all apid workers run
the new release.

## Native Slack attempt counting during upgrades

Older apid workers keep their previous attempt counting during a rolling upgrade.

## Linear OAuth: platform application configuration

To enable OAuth, register a Linear OAuth application and configure all three apid
environment variables: `FAAS_LINEAR_OAUTH_CLIENT_ID`,
`FAAS_LINEAR_OAUTH_CLIENT_SECRET` and `FAAS_LINEAR_OAUTH_REDIRECT_URI`. Register the
exact HTTPS callback URL ending in `/oauth/linear/callback`; do not derive it from
request headers. All three unset hides OAuth; partial configuration refuses boot.
Request `read,write` user-actor consent; no admin permission is needed. Webhook
registration remains separate. Supply its signing secret on team confirmation if
callbacks should be enabled; omission disables callbacks on replacement.

## Linear OAuth on production

Gregale's Linear OAuth application is registered in Gregale's own Linear
workspace (ADR-20261218081654). To turn it on:

1. Register the application with `read,write` user-actor consent and the callback
   `https://<public apid host>/oauth/linear/callback`.
2. Add `FAAS_LINEAR_OAUTH_CLIENT_ID`, `FAAS_LINEAR_OAUTH_CLIENT_SECRET` and
   `FAAS_LINEAR_OAUTH_REDIRECT_URI` to `/etc/faas/sealed.env` on every
   control-plane node. The client secret stays in that file only.
3. Reconverge the control plane. The converge counts the keys (never their
   values) and fails before apid restarts when a Linear or Slack OAuth
   application is only partly configured.
4. Check that **Connect Linear** appears on an Issues app's tracker settings.

## Slack is a separate capability

Native Slack (workspace installation, Slack routing, response buttons, team and
application Slack alerts) is the `issue-slack` capability, split from
`issue-trackers` (ADR-20261218081654). While `issue-slack` is off for an account
its Slack settings are hidden, Slack form actions answer
`capability_not_released`, and queued Slack deliveries are canceled with
`destination_unavailable`. Before shipping the split, store the `issue_slack`
platform flag with the same value as `issue_trackers` so no account gains or
loses Slack.

## Team Slack destinations: sealing keys and dashboard origin

Team Slack destinations need the fleet age keys
and the correct HTTPS dashboard origin (`FAAS_CLI_AUTH_URL_BASE`). Retain the sealing
identity through credential replacement; before retiring it, resave destinations
with replacement tokens sealed by the current key.

## Decision records

The customer pages describe behavior; the decisions behind it are:

- [ADR-1467](../adr/1467-native-github-ticket-creation.md)
- [ADR-1468](../adr/1468-automatic-native-github-lifecycle.md)
- [ADR-1470](../adr/1470-durable-linear-issue-connections.md)
- [ADR-1471](../adr/1471-native-linear-ticket-creation.md)
- [ADR-1472](../adr/1472-native-linear-lifecycle-sync.md)
- [ADR-1473](../adr/1473-automatic-native-linear-lifecycle.md)
- [ADR-1474](../adr/1474-dashboard-tracker-sync-controls.md)
- [ADR-1475](../adr/1475-named-linear-workflow-picker.md)
- [ADR-1476](../adr/1476-provider-issue-callback-hints.md)
- [ADR-1497](../adr/1497-native-slack-oauth-installation.md)
- [ADR-1498](../adr/1498-native-slack-channel-routing.md)
- [ADR-1742](../adr/1742-deploy-issue-source-map-publication.md)
