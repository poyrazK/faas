# Catch PostgreSQL query regressions around a release

A release that adds a slow query or more connections often shows up in the
database before it shows up in errors. Gregale can compare a database's
query statistics from before a verified promotion with the window after it,
save those comparisons with each promotion, notify you when a query regresses
past your thresholds and check a promotion against a query budget from your
release workflow. This
guide also covers comparing two Query Insights reports offline and previewing
whether a rollout's extra instances fit the database's connection budget.

## Compare queries around a promotion

```sh
gregale postgres incident get orders --app checkout --env production \
  --promotion latest --json
```

Use `latest` to find the verified promotion that published the currently
serving release. The lookup is bounded. If it finds no match or cannot
finish, the report includes a reason code and the general incident evidence.
Pass an exact promotion UUID to inspect that promotion directly.
Gregale compares 30 minutes before the previous release retired with
30 minutes after verification completed. Reads use retained Query Insights
statistics, so they leave sleeping databases idle. Both windows must fit
within the last 24 hours.

The `promotion_queries` section reports the cutover, fixed windows, coverage,
and query comparisons ranked by added execution time per minute. Query
statistics cover the whole database, including other apps using it. A
restart, another release, or incomplete samples can make the comparison
inconclusive. The report includes a reason code and next action.
While the follow-up window is open, `retry_at` gives its end time. Retry
with the returned `promotion_id` to check the same release.
Agents can pass the same promotion ID to
[`gregale_get_postgres_incident`](mcp.md#query-postgresql).

## Save comparisons with promotions

With native PostgreSQL operations preview enabled, enable Query Insights
on the selected database. Select its ready binding in the destination
environment. Use the binding ID from `gregale postgres bindings list DATABASE_ID`.

```sh
gregale postgres promotion capture set --project shop --env production --binding BINDING_ID
gregale postgres promotion capture status --project shop --env production --json
```

Gregale schedules a capture when a promotion with distinct release graphs
starts after opt-in and verifies. It reads the retained windows in the
background after the follow-up window closes. Each environment can select
one database.
Enabling capture requires PostgreSQL management access and access to the
destination environment.

Promotion status shows the capture state, query changes and window
coverage. Use the exact promotion UUID to read the saved comparison
after a newer release takes over.

```sh
gregale environment status shop PROMOTION_ID --to production
gregale postgres incident get orders --app checkout --env production --promotion PROMOTION_ID --json
```

The report identifies the database and release graphs, and includes the
capture and expiry timestamps. It keeps the comparison for 30 days from
promotion verification. If the release changes before comparison or the
samples are insufficient, the status records why.

Capture reads aggregate metrics and query IDs from the control plane
without waking the database. Reading a saved comparison requires
account-wide PostgreSQL read access. Use
`gregale postgres promotion capture disable --project shop --env production`
to stop scheduling future captures.

## Review PostgreSQL promotion history

```sh
gregale environment history shop production --postgres --json
```

The PostgreSQL view adds capture status, comparison outcome, reason
codes and any regression notification to each promotion. A comparison
can report slower queries under its evidence thresholds even when
notification thresholds were unmet or notifications were disabled. It uses the existing history filters
and cursors. Pass `postgres=true` to the environment promotions list API
for the same view. It reads the control plane with account-wide
PostgreSQL read access and leaves sleeping databases idle.

Pending captures can include `retry_at`. Retained comparisons include
the exact incident tool arguments when the saved database is still
bound to the app in that environment. Open the incident with access to
the promotion's source and destination environments for query details.

The history also shows each promotion's saved timeline status. For
available timelines, terminal output includes the save time, expiry, and a
copyable command pinned to that promotion. In JSON, read
`postgres_capture.saved_timeline.snapshot` for availability and timestamps.
Pass `postgres_capture.saved_timeline.follow_up.arguments` directly to
`gregale_get_postgres_promotion_timeline` to open the saved per-binding
evidence, even after raw errors expire or a new release goes live.

New terminal promotions record a capture decision. Common skip reasons
include disabled capture, a policy enabled after the promotion began,
an unavailable binding target, an unchanged release, and failed
verification. Older promotions without a recorded decision or retained
comparison show `not_recorded`. The timeline can still show `expired`
after a recorded capture's evidence passes its retention window.

## Check promotion capture readiness

Run the check against the destination environment before the next release.

```sh
gregale postgres promotion capture check --project shop --env production --json
```

The report checks the selected binding and database, whether Query
Insights is enabled, sample freshness and coverage over the last 30
minutes, and whether an opted-in webhook still matches its saved
receiver and event subscription. It reads retained control-plane
evidence and leaves sleeping databases idle. A ready baseline requires
at least 80% coverage from a single database boot and observations
within the last six minutes.

The command exits 0 when `readiness.status` is `ready` and exits 1 for
`blocked` or `waiting_for_samples`. Each check has a stable reason code
and a structured next action when one is available. `retry_at` gives a
suggested retry time when recent collection supports one. A missing
optional webhook is reported as `not_configured` and capture can still
be ready.

`delivery_evidence` reports the latest retained successful delivery for
the selected webhook and policy revision separately. Current receiver
readiness and past delivery confirmation are independent. A ready
baseline still needs a verified promotion and comparable samples in
the follow-up window. SDK clients can request the same report with
`check=true` on the capture policy GET.

## Notify on promotion query regressions

Choose an app webhook on the selected binding's app. Adding the webhook
to the capture policy requires permission to manage that app's webhooks.

```sh
gregale webhook create --app checkout --target-url https://receiver.example.com/gregale \
  --event postgres.promotion.query_regressed
gregale postgres promotion capture set --project shop --env production --binding BINDING_ID \
  --webhook WEBHOOK_ID
gregale environment status shop PROMOTION_ID --to production --json
```

Gregale evaluates promotions started after webhook opt-in. A notification
requires enough evidence to compare a query in both windows and both
thresholds on that same query. The defaults are a 30% increase in mean
execution time and 1,000 additional execution milliseconds per minute.
Set `--min-slowdown-percent` and `--min-added-ms-per-minute` alongside
`--webhook` to adjust them. Traffic growth alone doesn't trigger an event.

The signed JSON or CloudEvents delivery includes a stable `event_id`, the
promotion and database IDs, and `follow_up` with the exact arguments for
`gregale_get_postgres_incident`. Use `event_id` to deduplicate delivery
retries.

When the promotion has a saved timeline at enqueue time, the payload
includes `timeline_expires_at` and `timeline_follow_up`. Pass
`timeline_follow_up.arguments` to `gregale_get_postgres_promotion_timeline`
to open the exact saved evidence with per-binding counts. Use the same
organization connection as the event and the usual PostgreSQL read access
and consent for both promotion environments. The webhook carries the
follow-up and expiry, while the authorized tool read returns the evidence.

Read `postgres_query_capture.regression_notification` on promotion
status to see why an event did not trigger or whether it is pending,
queued, retrying, delivered, skipped, or failed. Use the returned
`delivery_id` to find further details in the app's webhook delivery
history. Run `promotion-capture set` with the same binding and
`--disable-webhook` to stop notifications and keep capturing comparisons.
Gregale skips unsent notifications whose policy or receiver no longer
matches at delivery time.

## Preview regression thresholds

```sh
gregale postgres promotion capture plan --project shop --env production \
  --since 7d --min-slowdown-percent 40 --min-added-ms-per-minute 1500 --json
```

The preview evaluates the same completed, retained comparisons for the
currently selected destination binding under the baseline and proposed
settings. It uses the saved webhook thresholds when configured and
the standard defaults otherwise. Supply at least one proposed threshold.
The other inherits its baseline value.

Lookback uses promotion completion time and defaults to seven days.
Set `--since` to a positive duration up to 30 days. If more than 100
comparisons match, the report evaluates the newest 100 and sets
`truncated`. Each comparison shows its baseline and proposed verdict,
whether eligibility changed, and exact incident tool arguments when
the saved database is still bound.

The preview uses the live rule. Both thresholds must be met by the
same query with comparable evidence. `insufficient_evidence` has its
own count, separate from valid comparisons that fall below threshold.
The report estimates threshold eligibility from retained control-plane
evidence and leaves sleeping databases idle. It requires account-wide
PostgreSQL read access.

## Verify a promotion's PostgreSQL query budget

Pass the exact promotion UUID from the release workflow.

```sh
gregale --json postgres promotion-capture verify "$PROMOTION_ID" \
  --project shop --scope production --wait --timeout 40m
```

Gregale waits for the saved comparison for that promotion, which requires
the 30-minute post-promotion observation window. Omit `--wait` to read the
current verdict once. A wait retries temporary read failures within its
timeout and honors the server's retry timing when available.
Verification uses the live regression rule and
defaults to at least 30% higher mean execution time and 1,000 additional
execution milliseconds per minute on the same query. Override either with
`--min-slowdown-percent` or `--min-added-ms-per-minute`. Verification
thresholds are independent of webhook settings.

The command exits 0 only for `passed`. Pending, regressed, inconclusive,
and timed-out checks exit 1 and emit the report in JSON mode. A timeout
before the first successful status read includes the requested promotion,
project, environment, and thresholds. For an inconclusive result, check `code` to
distinguish insufficient samples, a skipped capture, and expired evidence.
The report identifies the promotion and its release sets and includes `retry_at` and incident
tool arguments when available. The API and MCP return a single snapshot.
Verification leaves sleeping databases idle and requires account-wide
PostgreSQL read access. Query evidence covers the entire database,
including traffic from any other apps that use it.

Add `--explain` to show the database-wide sample coverage and up to five
queries that crossed both thresholds. The report ranks those queries by
added execution time per minute and gives before-and-after mean latency,
calls per minute, and execution time. JSON includes the total matching
query count, the largest increase, and query IDs. The API supports
`explain=true`, and the MCP tool accepts `explain: true`. The explanation
appears with comparable evidence, including a zero count for a passed check.

The repository's
[`postgres-promotion-verify` composite action](../.github/actions/postgres-promotion-verify/action.yml)
takes the promotion UUID and destination release-set UUID from the same
promotion output. Run it after installing the Gregale CLI in a job with
Python 3 and supplying `FAAS_TOKEN` with project environment read and
account-wide PostgreSQL read access. The step reports the exact IDs
in the GitHub job summary, exposes `status` and `code`, and fails when the
query budget is unverified or breached. Set the action's `explain` input
to `'true'` to add the matching query count and largest increase to a
regression summary. The GitHub summary contains aggregate numbers.

Set the action's `include-timeline` input to `'true'` to check saved
timeline availability for the same promotion and target release. The
summary shows the snapshot status, save time and expiry when available,
and a command to open the saved per-binding view. The action exposes
`timeline-status` and, when the snapshot is saved, a JSON
`timeline-follow-up` tool call for `gregale_get_postgres_promotion_timeline`.
Pass its arguments to an MCP connection scoped to the same organization
for organization projects. The lookup uses a CLI that supports
`promotion-capture timeline --saved` and has a 15-second timeout. The
verification verdict still determines the action's exit status.

## Investigate a promotion on a timeline

```sh
gregale postgres promotion capture timeline "$PROMOTION_ID" \
  --project shop --scope production --json
```

The timeline pins the promotion, destination, and captured database. It
combines promotion and verification timestamps, the saved release cutover,
observed database boots, recorded compute starts, and Query Insights
coverage. Events inside the observation window are labeled `before`,
`rollout`, or `after`. The rollout phase covers the gap between the
comparison windows. Events outside those windows can still provide context.
A recorded compute start includes its likely trigger when available.

Each source reports its status and available interval. Pending, expired,
and unavailable comparisons can still show recorded promotion events.
The original windows and observation metadata are used when retained,
including for inconclusive comparisons. Compute starts have up to 30 days
of retention and the report includes at most 200. Use timing overlap to
choose what to investigate next.

The before and after windows also report retained counts for deadlocks
(`40P01`), lock unavailable (`55P03`), and query canceled (`57014`).
These codes may include lock or statement timeouts. Counts cover the retained
records within each window, up to 24 hours, and can be incomplete because
collection is opt-in and bounded. Current collection status describes the
setting at read time.

Add `--by-binding` to see the same retained counts grouped by binding
for both windows. Gregale labels current bindings that resolve to apps in
the selected destination. It keeps unresolved binding IDs and groups
events without a recorded binding under `unattributed`. The groups sum
to the database-wide retained totals for each available window.

The text report prints a drill-down command. JSON includes exact
`follow_up` arguments for each group and window with matching errors.
Use those bounds with `postgres errors --from TIME --until TIME --binding ID`.
Use `unattributed` for events without a binding, or add `--sqlstate 40P01`
to focus on deadlocks. The history view reports the retained interval if
the requested window has aged out in the meantime.

### Reopen the saved timeline

```sh
gregale postgres promotion capture timeline "$PROMOTION_ID" \
  --project shop --scope production --saved --by-binding --json
```

Gregale saves the timeline when it finishes a promotion capture. The
snapshot keeps the original observation windows, source coverage, compute
starts and aggregate error counts by binding under the comparison's
expiry. Use `snapshot.saved_at`, `snapshot.expires_at`, and
`snapshot.schema_version` to cite the evidence. The saved counts remain
available after the underlying pooled error records expire. Use the live
timeline for links into the currently retained raw error history.

`snapshot.status` distinguishes saved, pending, expired, unavailable, and
older captures with no recorded timeline. Use `saved=true` on the API or
`saved: true` in the MCP tool to select the saved evidence.

A successful timeline read exits 0. The API, SDKs, and
[`gregale_get_postgres_promotion_timeline`](mcp.md#query-postgresql) expose
the same evidence. The timeline requires account-wide PostgreSQL read
access and leaves sleeping databases idle.

## Compare PostgreSQL query performance

Save Query Insights JSON before a rollout. After the rollout has supplied
another observation window, save a second report and compare them offline.

```sh
gregale postgres queries orders --since 30m --json > before.json
# Capture the second window after the rollout and at least 30 minutes of traffic.
gregale postgres queries orders --since 30m --json > after.json
gregale postgres queries compare before.json after.json --json
```

Use nonoverlapping windows from the same database and boot. The comparison
shows calls per minute, mean execution time per call, and execution time per
minute. It normalizes rates by observed time. Coverage is measured from
the requested start through the last completed interval. The report uses
an 80% coverage minimum, at least 10 calls per matched query in each window,
and a 20% threshold for a material change.

Query Insights returns the 20 statements with the most execution time in
each window. A query absent from either ranking has insufficient evidence
for a comparison. JSON includes the window coverage, per-query verdicts,
and reason codes. A valid report exits 0, including when the comparison is
inconclusive. Invalid input uses the CLI's usual error format.

## Preview rollout connection capacity

```sh
gregale postgres capacity plan orders --app checkout --extra-instances 4 --pool-max 5 --json
```

Choose a database already bound to the selected app and scope. Count peak
instances above the existing budget baseline, including extra rollout overlap.
`--pool-max` is the maximum connections per additional instance.

The preview adds the scenario's connection demand to the database-wide
modeled peak or reserved connections. It reports the projected headroom,
shortfall, and snapshot expiry. For example, four extra instances with pools
of five add 20 connections. A snapshot with 12 available reports a shortfall
of eight. The preview leaves sleeping databases idle and returns `unknown`
when the snapshot is missing, incomplete, or expired. A successful read exits
0 and reports the verdict in `status`. Agents can use
[`gregale_preview_postgres_capacity`](mcp.md#query-postgresql).

For a replica limit increase, see the [app scale preview](apps.md#preview-app-setting-changes).
It calculates the extra replica count from the proposed change and compares the
projection with the budgets of databases bound in that environment.

To review the extra replica that can start alongside a serving release, use the
[deploy capacity check](deploys.md#check-postgresql-capacity-during-a-rollout).

## Related

- [Managed PostgreSQL](postgres.md)
- [Triage a PostgreSQL incident](postgres-incident-triage.md) when the problem is already in production
- [Connection pooling with managed PostgreSQL](postgres-connection-pooling.md)
- [Environment promotion](environment-promotion.md)
