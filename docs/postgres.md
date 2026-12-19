# Managed PostgreSQL

Hobby, Pro and Scale include managed PostgreSQL. The Free plan has no
managed PostgreSQL database. Hobby costs $10 a month and includes one
database with 1 GiB of storage. [Compare plan limits](#plans).

Gregale delivers the database URL to your app as a secret, keeps a
point-in-time restore window and stops compute while the database is idle.

To check availability for your plan and region, run:

```sh
gregale postgres capabilities --region eu-central-1
```

Operators: see the [operator guide](managed-postgres.md).

## Guides

- [Create a managed PostgreSQL database](postgres-create.md)
- [Connect an app to a managed PostgreSQL database](postgres-connect-app.md)
- [Connection pooling with managed PostgreSQL](postgres-connection-pooling.md)
- [Run database migrations on deploy](postgres-migrations.md)
- [Rotate managed PostgreSQL credentials](postgres-rotate-credentials.md)
- [Diagnose a PostgreSQL connection with doctor](postgres-doctor.md)
- [Scale-to-zero settings for managed PostgreSQL](postgres-scale-to-zero.md)
- [Why is my PostgreSQL database awake?](postgres-why-awake.md)
- [Managed PostgreSQL usage, limits and overage](postgres-usage-limits.md)
- [Restore a PostgreSQL database to a point in time](postgres-point-in-time-restore.md)
- [Undo bad data: restore and switch an app](postgres-restore-and-switch.md)
- [Run PostgreSQL restore drills](postgres-restore-drills.md)
- [Monitor PostgreSQL recovery](postgres-recovery-monitoring.md)
- [Branch a managed PostgreSQL database](postgres-branches.md)
- [Change a PostgreSQL database's compute class](postgres-resize.md)
- [Delete, recover and purge a PostgreSQL database](postgres-delete-recover.md)
- [Troubleshoot managed PostgreSQL](postgres-troubleshooting.md)

## Plans

| Plan | Databases | Pooled storage | Compute per month | Included restore history | Restore window | Classes |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| Free | — | — | — | — | — | — |
| Hobby | 1 | 1 GiB | 25 CU-hours | 1 GiB | 7 days | development |
| Pro | 3 | 5 GiB | 75 CU-hours | 5 GiB | 7 days | development, burstable |
| Scale | 10 | 20 GiB | 200 CU-hours | 20 GiB | 7 days | development, burstable, production |

- The Free plan includes no managed PostgreSQL: create, `gregale dev
  --postgres`, a Compose `postgres` service and restores answer
  `403 managed_postgres_not_in_plan` there. Upgrade to Hobby or above for a
  database.
- Storage is pooled across your databases: one database may use the whole
  pool.
- Compute suspends when a database is idle, by default after 2 minutes
  without activity, and every wake bills at least that long. Choose the time
  per database, from 1 minute to 1 hour, with
  `gregale postgres suspend-timeout set`, and let a waking app start its
  database early with `gregale postgres app-wake set`. See
  [Scale-to-zero settings](postgres-scale-to-zero.md).
  Always-on compute is not part of these plans.
- Restore history (what point-in-time restore keeps) and snapshots are
  included up to the size of the storage pool, averaged over the month.
- Without overage, storage is a limit and nothing past the plan is billed.
  Compute, storage, restore history and egress past the plan are billed only
  when you turn on overage; see [Usage and limits](#usage-and-limits).
- A database runs in a single zone. Gregale makes no high-availability
  promise for it; point-in-time restore and the 7-day undo of a delete are the
  recovery paths.
- A plan downgrade waits until your databases fit the new plan: the refusal
  lists the databases to delete and the ones to move to a class the plan
  includes. A database whose delete is scheduled no longer counts.
- A plan can also drop without that check, for example when a subscription
  ends. Databases the new plan no longer includes are then suspended:
  - your oldest databases are kept, up to the plan's database limit;
  - a newer one shows `plan_excess: database_limit`;
  - one in a class the plan does not include shows
    `plan_excess: service_class`.

  `get`, `list` and the dashboard show it, and you get an email. Its data,
  credentials and app bindings are kept, but it does not start until you
  upgrade, delete a database, or resize it to an included class. The next
  usage sweep, within minutes, resumes it.
  - A database still suspended 30 days later is deleted. The email names the
    date, and a reminder follows a week before it. Its app bindings are
    removed, and `gregale postgres recover` brings it back for 7 days after
    that.
- A subscription that ends drops the account to Free, which includes no
  databases, so every database it holds is suspended this way.

## Create a database

```sh
gregale postgres create orders
gregale postgres get orders
```

The database starts in `provisioning` and moves to `ready`. Options:

- `--region REGION`: optional. New databases go to the platform default
  region; `gregale postgres capabilities` shows it.
- `--class development|burstable|production`: the compute class your plan
  allows. The default is `development`.
- `--postgres-major N`: the PostgreSQL major version, 15 to 18. The default is
  16. PostgreSQL 14 reached its end of life in November 2026 and is not
  supported.
- `--storage-bytes N` and `--restore-window-seconds N`: default to your plan's
  allowance.

To create a database and attach it to an app in one step:

```sh
gregale add postgres --app my-api
gregale add postgres --database orders --app my-api --env production
```

`add postgres` reuses a matching database when there is one. Otherwise it
creates one named `<app>-postgres`, waits until it is ready, and binds it to
the app as `DATABASE_URL`. `--database` attaches an existing database by name
or ID. New databases are placed in the platform default region.

Add `--with-migrations` to prepare both `DATABASE_URL` for the app and
`MIGRATION_DATABASE_URL` for its release task. Preview the setup first with
`--dry-run`:

```sh
gregale add postgres --app checkout --scope staging --region eu-central-1 --with-migrations --dry-run --json
gregale add postgres --app checkout --scope staging --region eu-central-1 --with-migrations --json
```

The preview shows which resources Gregale would create or reuse and the
conflicts it found in that scope. The server checks availability and quota
again when applying the setup. If setup is interrupted, rerun the same
command. An incomplete JSON result includes any known database and binding
IDs and their last observed states. After setup, run the app's checked-in
release command through a deployment. The result includes a scoped doctor
command. When the release is serving, doctor can suggest a connection
probe for that release.

Agents can preview and apply the same setup through [MCP provisioning](mcp.md#provision-a-domain-data-and-crons).
Pass `project` and `environment` to select a registered environment, `database`
to reuse an existing database, and `with_migrations: true` to plan both bindings.
The preview's `provision.postgres_setup` reports the proposed actions and
conflicts. Apply with the returned `plan_id` and reuse that ID after a timeout.

## Connect an app

To connect an app to Postgres, attach the database to it. Gregale delivers
the connection URL as an app secret:

```sh
gregale postgres attach orders my-api --env DATABASE_URL
```

- `--scope` picks the environment. It defaults to the linked project's
  environment.
- The app receives the secret once the binding is `ready`. Each binding has
  its own login, so detaching one app never affects another.
- A bound app can reach its database on every plan. Other destinations on port
  5432 stay closed unless the app declares that egress port (Pro and Scale).

> **Schema changes need a second binding.** The default `read_write` access
> can read and write rows in `public` but cannot `CREATE`, `ALTER` or `DROP`
> anything, so a migration run at app startup fails with `permission denied`.
> Attach the database again with `--access migration --env MIGRATION_DATABASE_URL`
> and run your migration tool as a release task pointed at that URL. Serving
> instances never receive it. The access levels are listed under
> [Connect from your laptop](#connect-from-your-laptop).

[Try the migration and runtime roles on a disposable app](https://gregale.dev/docs/postgres-migration-role-vs-app-role).

### Declare the database in gregale.yaml

Instead of `gregale postgres attach`, you can declare the database in
`gregale.yaml`, and `gregale deploy` binds it before it starts the new
compute:

```yaml
databases:
  - database: orders       # name or ID
    scope: production      # defaults to default
    env: DATABASE_URL      # defaults to DATABASE_URL
    access: read_write
```

- A binding that is still provisioning blocks the deploy with an error you can
  retry.
- In a project with several apps, give each entry an `app`.
- All of one deployment's database entries use the same scope.

Add `create` to have the deploy create the database when none with that name
exists, so a new project needs no `gregale postgres create` first:

```yaml
databases:
  - database: chronolake-db
    app: gateway
    create:                # or `create: true` for the defaults
      postgres_major: 17
      class: development   # development (default), burstable or production
      scale_to_zero: true  # default
      region: us-east-1    # defaults to your default region
  - database: chronolake-db
    app: gateway
    env: MIGRATION_DATABASE_URL
    access: migration
```

- `create` applies only when the database is missing: an existing database
  keeps its settings, and the deploy never changes or deletes one.
- Declare `create` once per database; other entries for the same name bind it.
- A project deploy lists the database under **Managed PostgreSQL (provided by
  this deploy)** before you apply. The database counts against your plan's
  limit, and the plan stops before creating anything when it would not fit.
- `gregale deploy` of a single app waits up to three minutes for the new
  database. A project deploy reserves the bindings right away and delivers each
  key once the database is ready, usually before the first build ends.
- Creating a database needs a credential with `postgres:manage`. Deploy
  tokens and `deploy:write` keys can bind existing databases but not create
  them.

## Diagnose an app's database

```sh
gregale postgres doctor orders --app checkout --scope staging
gregale postgres doctor orders --app checkout --scope staging --env ORDERS_DATABASE_URL --json
```

Doctor checks database state and connection holds, credential delivery and
rotation, and the latest attempted deployment's release command. It lists
the deployments currently serving in the selected scope, so you can see when
a failed release leaves an earlier version serving.

When a deploy can identify the affected database and binding, its failure
output includes a doctor command for that target and any releases still
serving in the same scope. Agents can use
[`gregale_diagnose_postgres`](mcp.md#query-postgresql) to diagnose a binding
by key.

The app and scope default to the linked context. Outside a linked checkout
pass `--app`, and the scope defaults to `default`. Use `--env` for an app
that uses a key other than `DATABASE_URL`. For an organization database use
`gregale --org ORGANIZATION postgres doctor`.

Doctor reads metadata and leaves sleeping databases idle. When the database
and runtime binding are ready, it prints a separate
[`app binding verify` command](service-bindings.md#verify-a-binding-with-a-canary) for each
serving deployment and the selected key. Running the probe can wake the
database. It checks a connection from the deployment and runs `SELECT 1`.
Verify the resulting schema separately.

JSON includes the exact target, the latest attempt's `deployment_id`, and
`serving_deployment_ids`. An empty serving list means no release is serving
in that scope. A null list means the serving set is unavailable. When a
connection probe is available, `connectivity_probes` contains its deployment
ID and command arguments. Each entry in `checks` has a stable
`name`, `status` and `code`. A `next_action` identifies the follow-up when
one is needed. Exit status is 0 when every check is `ok` or `na` and 1 for
`fail`, `pending` or `unknown`. Errors resolving the app or database use the
usual CLI error format and exit codes.

## Triage a PostgreSQL incident

```sh
gregale postgres incident get orders --app checkout --since 30m
gregale postgres incident get orders --app checkout --env staging --since 2h --json
```

The report combines serving deployment IDs for the selected scope, cached
provider health, recorded database wakes, the connection budget, and retained
PostgreSQL spans.
It leaves sleeping databases idle. Select a database bound to the app in
that scope. The app and scope can come from the linked checkout. The
lookback defaults to 30 minutes and accepts positive durations up to 30 days.

The span sample covers the whole app. A connection to another database can
contribute to it, and a regression compares the two halves of the effective
sample window. The wake history covers the selected database, can lag, and
lists recorded starts with their timestamps. Each source reports its own
availability and time window. Empty evidence leaves the assessment inconclusive
where it matters. JSON includes stable reason codes, API evidence paths and a
suggested next action. A successful read exits 0 even if the report needs attention.
The `connection_budget` section includes modeled peak demand (reserved
connections for enforced allocations), qualified usable capacity, and the
snapshot expiry. A complete budget includes signed connection headroom.
Zero headroom or a budget overrun suggests reviewing pools and deployment
overlap before adding demand. The snapshot covers the whole database and
represents planning or reservations. Live session occupancy and lock waits
require their own observations. An expired snapshot keeps its timestamps
and removes its numbers from the assessment. See the
[connection budget model](data-api-reference.md#runtime-admission-and-overload).

Agents can use the same report through
[`gregale_get_postgres_incident`](mcp.md#query-postgresql).

Add `--live-pressure` to sample a running native primary during the
incident read.

```sh
gregale postgres incident get orders --app checkout --env production --live-pressure --json
```

`live_pressure` reports the sample time, connections in use against the
primary's ordinary slots, and the selected database's lock waiters,
idle transactions, and oldest idle-in-transaction age. It reports
`observed`, `parked`, or `unavailable`. An observed count of zero means
the source confirmed there were zero at the sample time. The sample
describes current activity and has its own timestamp alongside the
historical spans and modeled connection budget.
The read leaves parked databases asleep and requires account-wide
PostgreSQL read access.

Use `--lock-details` to include live pressure and group the sampled waiters
by blocker, with the blockers affecting the most sampled waiters first.

```sh
gregale postgres incident get orders --app checkout --env production --lock-details --json
```

`live_pressure.lock_details` includes the total and sampled waiter counts,
blocker PIDs and their waiter PIDs, and waiters whose blocker is unknown.
A waiter can appear under several blockers. Prepared transaction waiters
appear in a separate list because PostgreSQL reports a shared placeholder.
The sample sets `truncated` when it covers fewer waiters than the observed
total and `blocker_limit_reached` when any waiter reaches the sample limit
of 20 blocker PIDs. Use `live_pressure.sampled_at` to interpret these
point-in-time relationships.

Each blocker includes a `session` status. An `observed` session includes
the PostgreSQL session state, the age of its open transaction when
available, and whether the blocker was also waiting on a lock. The age
measures time since the transaction started. When session context is
`unavailable`, the report still shows the blocker PID and sampled waiters.
Session context comes from the selected database in the same activity sample.
When available, it includes the client-reported `application_name` and
PostgreSQL's `wait_event_type` and `wait_event`. Use the application name
as a hint when identifying the workload. The CLI also shows the reported
application alongside each root blocker when the sample includes it.

The report traces observed lock chains through blockers that are also
waiting. A root blocker is a session observed at the end of a chain
with no lock wait of its own. Each `root_blockers` entry includes one
example path from waiter to root and the distinct sampled waiters that
reach it directly or indirectly. A waiter can reach several roots.

`unresolved_waiters` records branches that reached a prepared
transaction, a cycle, the blocker list limit, or a point with missing
evidence. A waiter can have both a root and an unresolved branch.
The counts describe the observed sample.

When live pressure observes lock waits, the report includes a
`live_pressure.lock_finding` with code `lock_waits_observed`, the sample
time, and JSON Pointers to the evidence in the report. It becomes the
incident headline ahead of modeled connection pressure or inconclusive
telemetry. Database failures, pending operations, missing serving releases,
and observed app regressions or errors keep priority. The live finding
remains visible alongside those signals.

The finding suggests a read-only follow-up. `collect_lock_details` means
rerunning the incident with `--lock-details`. `inspect_root_blocker` points
to the observed session, which you can look up by PID.
`resample_lock_details` means the
chain evidence is incomplete and a fresh `--lock-details` sample may help
if contention continues.

### Look up a blocker session

```sh
gregale postgres sessions orders --pid 789 --json
```

The targeted read checks the PID directly on the running primary. Pass
`--backend-start TIMESTAMP` with the blocker session's `backend_start`
from the incident when you want to verify that the PID still identifies
the same session. The lookup returns `found`, `gone`, `pid_reused`,
`parked`, or `unavailable`. A matching session includes its state,
transaction age, wait event and reported application when available.
This read requires account-wide PostgreSQL access and leaves parked
databases asleep.

### Watch live lock waits

```sh
gregale postgres incident get orders --app checkout --env production \
  --lock-details --watch --interval 5s --timeout 2m
```

The watch resolves the app binding at startup and polls live diagnostics
for that database. It includes lock details automatically. The interval
defaults to 5 seconds and accepts 1 second to 1 minute. The watch lasts
2 minutes by default and accepts a positive timeout up to 30 minutes.
Use `--since` and `--promotion` with a one-shot incident report.

Add `--json` for one versioned JSON event per line. Each event identifies
the database, app and scope and includes the current `live_pressure`.
The first successful observation emits `snapshot`. Later observations
report `lock_waits_started`, `lock_chain_changed` for changes in counts,
coverage or relationships, and `lock_waits_cleared` after a successful
sample reports zero waiters. Changes in timestamps or transaction ages
alone produce no event.

A missed sample emits `sample_unavailable` with an evidence code.
`sample_recovered` signals fresh evidence when the lock state is the same
as in the last successful sample. Parking emits `database_parked` and
ends the watch with exit code 0. Timeout exits 124 and Ctrl-C exits 130.
The diagnostics read leaves the database's idle deadline untouched.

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

### Save comparisons with promotions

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

### Review PostgreSQL promotion history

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

### Check promotion capture readiness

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

### Notify on promotion query regressions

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

### Preview regression thresholds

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

### Verify a promotion's PostgreSQL query budget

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

### Investigate a promotion on a timeline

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

#### Reopen the saved timeline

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

## Connect from your laptop

> `postgres connect` and `postgres query` run through an interactive session
> in a task VM of the bound app. Where the installation has interactive
> sessions off, they answer "Interactive sessions unavailable". Two paths
> always work there: put schema changes in `release.command` with a
> `--access migration` binding (`MIGRATION_DATABASE_URL`), and run one-off
> SQL with `gregale app exec <app> -- psql "$DATABASE_URL" -c '<sql>'` when
> the app's image has `psql`.

`gregale postgres connect` opens `psql` on your machine against a managed
database, through an app that is bound to it:

```sh
gregale postgres connect orders
gregale postgres connect orders --access read_only -- -c 'select count(*) from segments'
gregale postgres connect orders --proxy --port 5433   # for a GUI client
```

It starts a task VM of a bound app to read that binding and relays a local
port to the database through
[`gregale app port-forward`](apps.md). TLS still verifies the database's own
host name, and the password reaches `psql` in its environment, so it is never
printed or put on the command line. With `--proxy` the tunnel stays open for
another client; take the password from the app's binding.

- It picks a `ready` binding, preferring `read_write`, then `migration`, then
  `read_only`. Choose one with `--app`, `--env` or `--access`.
- It needs [app tasks](apps.md) on your plan and `psql` on your machine (or
  `--proxy`). The app's image needs `printenv`, which Debian, Ubuntu and
  Alpine images include.

Choose the credential with `--access`:

| Access | Use it for |
| --- | --- |
| `read_write` (default) | The app's queries: SELECT, INSERT, UPDATE and DELETE in the `public` schema, with row-level security enforced. |
| `read_only` | Read-only queries, for example `--env READ_DATABASE_URL`. |
| `migration` | Schema changes. Only the release task receives it, never the serving instances. |
| `data_api` | The [Data API](data-api.md). |
| `session` | The same privileges as `read_write` over a direct connection, for serving code that needs session state. |

`read_write` and `data_api` URLs, and `read_only` ones unless they reach a
replica, go through a connection pooler in transaction mode. Session state does not carry from one transaction to the
next, so these don't work through it:
- `SET` outside a transaction (use `SET LOCAL` inside one);
- `LISTEN` and `NOTIFY`;
- session-level advisory locks (use transaction-level ones);
- SQL-level `PREPARE` (driver prepared statements work);
- temporary tables kept across transactions.

A `migration` binding connects directly and supports all of them, but only the
release task receives it. When the serving app itself needs one of them, bind
a `session` credential instead:

```sh
gregale postgres attach orders my-api --access session --env SESSION_DATABASE_URL
```

Each serving instance then holds its own server connections, so keep its pool
small: a `session` login allows at most 42 connections across every instance
of the app (2 per instance at Scale concurrency), and further connections are
refused with "too many connections for role". Keep ordinary query traffic on a
pooled `read_write` binding. `session` is offered only where the database
backend has qualified it (`gregale postgres capabilities` lists it).

An app holds at most 8 managed PostgreSQL bindings on Free, 25 on Hobby, 50 on
Pro and 100 on Scale. A binding's environment key must start with a letter and
may not be `PORT` or start with `GREGALE_` or `FAAS_`, which the platform sets.

Run migrations as a release task, with a Procfile `release: npm run migrate` or
`release.command` in `gregale.yaml`, and point the migration tool at a
`migration` binding (its key defaults to `MIGRATION_DATABASE_URL`, so it never
takes the running app's `DATABASE_URL`):

```sh
gregale postgres attach orders my-api --access migration --env MIGRATION_DATABASE_URL
```

A failed release command leaves the previous deployment serving. A rollback
never undoes a migration; see
[Releases that change the database](releases.md#releases-that-change-the-database).

To rotate a credential, run `gregale postgres bindings list orders`, then
`gregale postgres bindings rotate BINDING_ID --wait`. Rotation returns once
the new credential is active. `--wait` polls until `rotation_pending` clears,
for up to five minutes (`--wait-timeout`).

Rotation recovery queues the runtime refresh even if the original request
fails or the worker restarts. The previous serving credential stays valid
until that refresh is confirmed; retrying rotation reuses its generation.

The `rest-api-postgres` and `rest-api-postgres-python` starters
(`gregale init --template rest-api-postgres`) already use this layout. They
adopt rotated credentials and reconnect after a restore. See the
[pool runtime guide](postgres-pool-runtime.md).

## Run SQL from the CLI

`gregale postgres query` (alias `postgres sql`) runs a query against a managed
database, through the same bound-app tunnel as above, and prints the rows. It needs no `psql`, so scripts and coding agents
can use it:

```sh
gregale postgres sql orders "select status, count(*) from orders group by 1"
gregale postgres sql orders --file audit.sql --json
gregale postgres sql orders --write "update orders set status = 'void' where id = 42"
```

- It is read-only unless you pass `--write`. A read runs as the only statement
  of a `READ ONLY` transaction that is always rolled back, on a `read_only`
  binding when the database has one. A second statement, or one that writes,
  fails with a hint. Without a `read_only` binding it uses the app's
  credential, so functions with side effects that a read-only transaction
  still allows (`pg_terminate_backend`, advisory locks) run with that role's
  rights; attach a `read_only` binding for a hard boundary.
- `--write` runs the text as a script on a `read_write`, `migration` or
  `session` binding and commits it. To try a destructive change first, run it
  on a [branch](#branches): `gregale postgres branch orders pr-42 --ttl 2h`,
  attach the branch to an app, then `gregale postgres sql pr-42 --write …`.
- `--max-rows` (default 500) caps the rows kept per result, and `--timeout`
  (default 30 s) bounds each run: the statement timeout for a read, a cancel
  of the whole script for `--write`.
- With `--json`, numbers, booleans and `json`/`jsonb` stay typed, `NULL` is
  `null`, and every other value is its PostgreSQL text form. Each result also
  lists its column names and types and the command tag (`SELECT 1204`, which
  counts every row, kept or not).

## Restore to a point in time

A restore creates a new database from any moment inside the 7-day restore
window. The source database and its apps are not changed.

```sh
gregale postgres restore orders --name orders-before-import --point-in-time 2026-10-30T09:00:00Z
```

`gregale postgres get` and `doctor` show how far back you can restore
(`restore_readiness` in JSON) and the latest verified restore. How to read
them, and how a restored copy counts toward your plan, is in
[Restore a database to a point in time](postgres-point-in-time-restore.md).

### Plan a restore drill

```sh
gregale postgres drill plan orders --expect-table public.orders --json
```

The plan reports current short-lived branch capacity and any restore
bounds the provider can confirm. When those bounds are available, omit
`--point-in-time` for a suggested point or supply an RFC3339 timestamp
to check. `--expect-table` selects the table the drill will try to read.

A `ready` plan includes `command_args` with the database ID, restore
point and a run ID to reuse if the start request needs a retry. A
`blocked` or `unknown` plan includes a stable `code` and `next_action`.
When the provider reports a policy without actual history bounds, the
plan stays `unknown` with code `restore_history_bounds_unverified`. If
admission and branch capacity are known, `verification_command_args`
offers a drill for the proposed point and pins a reusable run ID. Review
the point and branch usage before starting it. A passing drill verifies
that point for the current source data identity. A full branch allowance
or drill queue blocks both kinds of plan.
In scripts, read `status` and `next_action` to decide whether to proceed.
The command exits 0 when it retrieves a plan.

Planning uses `postgres:read` and leaves the database idle. Starting the
drill requires `postgres:manage` and checks admission again. On backends
that report retention, start verifies the point against the reported
window. An owner can queue up to its short-lived branch allowance in
outstanding drills. If the queue is full, wait for cleanup before starting
a new run. Retrying the same request with the same run ID still returns the
existing run. A drill copy uses one short-lived branch slot, standard
branch usage billing and a two-hour expiry.

### Run a restore drill

```sh
gregale postgres drill run orders --point-in-time "$RECOVERY_POINT" \
  --expect-table public.orders --wait --json
gregale postgres drill status orders "$RUN_ID" --json
gregale postgres drill list orders --json
```

A drill restores a temporary copy and runs a read-only SQL check on it.
By default it verifies that the copy accepts SQL. With `--expect-table`,
it also checks that the named table can be read, including when the table
is empty. Use an unquoted `schema.table` name. The source and its app
bindings stay in place. The copy uses a short-lived branch allowance and
ordinary branch usage billing, with a two-hour expiry as a cleanup backstop.
Drills require a backend that supports point-in-time restore and managed
read-only queries.

With `--wait`, the CLI exits successfully when the check passed and cleanup
finished. Use `restore-drill-status` to read the current step after a timeout
or a disconnect. Supply a UUID with `--run-id` and reuse it with the same
point, table and row checks when retrying an uncertain start.

Use `--checks` to verify which writes made it into the restored copy.
For a recovery point between two commits, require the earlier order to
exist and the later order to be absent. Save the JSON array below as
`postgres-recovery-checks.json`.

```json
[
  {"name":"earlier-order","kind":"row_exists","table":"public.orders","key_column":"id","key_value":"1001"},
  {"name":"later-order","kind":"row_absent","table":"public.orders","key_column":"id","key_value":"1002"}
]
```

```sh
gregale postgres drill run orders --point-in-time "$RECOVERY_POINT" \
  --checks ./postgres-recovery-checks.json --wait --json
```

The file accepts up to four checks and 8 KiB. Use distinct lowercase
names, unquoted `schema.table` and column names, and string key values
even for numeric or UUID columns. Each check compares one column for
equality in a local table. The drill fails if a check disagrees with the
restored data or cannot run, such as when the drill login cannot read the
full table. `check_results` records only the check name, status and stable
code. The receipt is available from status, history and the freshness
check after the copy is removed. With `--wait`, a failed check gives CI
a nonzero exit code after cleanup.

JSON reports the run ID, restore point, status, step, and result code.
A successful check records `checked_at` and `time_to_check_ms`.
`step: cleanup` means the result is recorded and copy removal is pending.
`step: complete` means the run has finished. `cleaned_at` records when
cleanup was confirmed. Database detail and `doctor` show the latest attempt
in `latest_restore_drill_attempt` and the last successful check in
`latest_restore_drill`, both for the current source data identity.
Doctor also returns the recovery verdict and its read-only follow-up in
`recovery`. A database with missing evidence can follow the plan command
from either doctor or its dashboard recovery brief.

`restore-drill-list` returns retained attempts for the database, newest
recorded first. This includes failed and in-progress checks and runs from
previous source data identities. Each item has `matches_current_source`
so you can tell whether it applies to the current data. Pass the response's
`next_cursor` as `--cursor` to read another page. Reading history leaves the
database idle.

### Schedule restore drills

```sh
gregale postgres drill schedule set orders --every 24h --expect-table public.orders
gregale postgres drill schedule status orders --json
gregale postgres drill schedule disable orders
```

Each database can have one opt-in schedule with a fixed cadence from
`1h` to `30d`. Use a regular credential with `postgres:manage` to set it.
The first slot is due one cadence after setup. Repeating the same settings
preserves that time. Changing the cadence, expected table, or row checks
starts a new cadence.
A late run catches up with one drill and advances to the next future slot.

Gregale chooses a recent point inside the reported restore bounds or
retention policy. A successful restore and read-only SQL check are the
evidence that point was recoverable. Each copy uses the standard branch
allowance and billing. When the schedule is blocked, status reports a
reason code, a next action and when Gregale will retry. Disabling the
schedule stops new runs and any admitted drill continues through cleanup.

#### Plan a first schedule with strict row checks

Use the same JSON manifest as an on-demand drill. Choose stable test
markers whose expected state holds at the recent restore points the
scheduler can choose.

```sh
gregale postgres drill schedule plan orders --every 24h --max-age 48h --checks ./postgres-recovery-checks.json --json
```

The plan validates the file locally and reads the current schedule,
restore readiness, and branch capacity with `postgres:read`. It shows the
proposed check names, a projected first slot, and whether a qualifying
drill can start after setup. A cadence equal to or longer than the
freshness limit produces a warning. Check results come from running the
scheduled drill on the restored copy.

A ready plan returns the individual steps. To run them together, use a
regular credential with `postgres:manage`.

```sh
gregale postgres drill schedule setup orders --every 24h --max-age 48h \
  --checks ./postgres-recovery-checks.json --receipt-out ./orders-drill-setup.json --json
```

Setup checks the plan again, creates the schedule with `--create-only`,
and runs the revision returned by creation. It uses standard branch
allowance and billing. Exit 0 means the drill passed, the copy was cleaned
up, and the strict evidence check passed for that revision.

The JSON receipt records `last_completed_step`, `schedule_revision`,
`request_id`, and the observed verdicts. Use `--receipt-out` with a new
filename to checkpoint before creation and again before admitting the
drill. After a disconnect, run the receipt's `resume_command_args` with
the same profile and credentials. Resuming uses the same request ID to
recover the admitted drill while its run record is retained. When
creation is unconfirmed and the receipt has no revision, use
`inspect_command_args` to reconcile the current schedule before starting
a drill. A verified receipt includes `check_command_args` for checking
freshness in CI with `postgres:read`, pinned to the setup revision.

To apply the steps individually, use `--create-only` and substitute the
`schedule_revision` from the create response in the plan's run command.

```sh
gregale postgres drill schedule set orders --every 24h \
  --checks ./postgres-recovery-checks.json
gregale postgres drill schedule status orders --json
```

Omit `--checks` to preserve the saved row checks when using `set` to edit
the cadence or table check. To review a cadence change or replace saved
checks, use `schedule update`. Status shows `check_names` and
`last_scheduled_attempt` for the current revision and source data, with
the same named verdicts as the on-demand drill.

#### Change the cadence of an active schedule

```sh
gregale postgres drill schedule update orders --every 12h --dry-run --json
```

The preview shows the projected next due time, retained check names, and
the effect on strict recovery evidence. Run the arguments in
`update_preview.apply_command_args` with a regular `postgres:manage`
credential to apply the edit. If another operator changed the revision,
refresh the preview before applying.

A cadence update preserves the saved row checks and expected table. Use
`--clear-checks` explicitly to remove the row checks. Strict recovery then
requires row checks to be configured again. An edit that changes the
cadence or clears existing checks starts a new revision and resets the next
slot. The first edit after organization billing adoption also starts a new
revision under the organization's billing identity. Otherwise, an identical
request against the active revision preserves the revision and next slot.

#### Replace the row checks on an active schedule

To replace the saved row checks after a schema or fixture change, preview
the replacement manifest.

```sh
gregale postgres drill schedule update orders \
  --checks ./postgres-recovery-checks.json --dry-run --json
```

The preview lists added, removed and modified check names and shows any
change to their relative order. A key change under the same name appears
under `modified`. The comparison sends the proposed manifest to the
control plane over HTTPS and returns names and a review digest.

Use `update_preview.apply_command_args` with a regular `postgres:manage`
credential. The apply command checks both the active revision and the
digest of the reviewed database, revision, cadence option and manifest
contents. Whitespace and JSON object property order can change between
review and apply. Replacing the checks preserves the expected table and,
unless supplied, the cadence. With the same billing identity, an identical
replacement preserves the revision, due time and evidence.

A changed replacement starts a new revision and needs fresh evidence.
Use `update_verification.run_now_command_args` to run that revision
immediately. Replace `<MAX_AGE>` in
`update_verification.pinned_check_command_args_template` with your CI
freshness limit, such as `48h`. The template checks the revision created by
the update.

#### Verify a reviewed schedule revision

```sh
gregale postgres drill schedule verify orders --schedule-revision "$REVIEWED_REVISION" \
  --max-age 48h --receipt-out ./orders-verification.json --json
```

Use the revision from the setup or update receipt. Verification reuses a
fresh passing attempt with confirmed cleanup, joins a matching attempt
that is still running or cleaning up, or starts an immediate drill when
fresh evidence is needed. Reading and joining use `postgres:read`. A new
drill requires a regular `postgres:manage` credential and uses standard
branch allowance and billing.

With `--receipt-out`, Gregale saves the request ID before admission or the
run ID before waiting on an existing drill. After a disconnect, use the
receipt's `resume_command_args` to continue. Exit 0 confirms fresh strict
evidence and cleanup for the reviewed revision. The JSON receipt includes
the run state, expected and observed revisions under `evidence`, and
`check_command_args` for CI. A completed verification receipt can also
be passed directly to `drill check --verification-receipt`.

To verify a new or edited schedule immediately, run its saved checks with

```sh
gregale postgres drill schedule run orders --wait --json
```

The run uses standard branch allowance and billing and preserves the next
recurring slot. It requires a regular credential with `postgres:manage`.
Automation can read `schedule_revision` from status and pass it as
`--schedule-revision UUID`. If the API response is lost, JSON output includes
the attempted `request_id`, the expected `run_id`, and
`resume_command_args`. Retry with the same request ID to recover the same
run. With `--wait`, the command exits 0 after the check passes and cleanup
finishes.

Read status with `postgres:read`. JSON includes `next_due_at`,
`last_run_id` for the latest scheduled attempt, and `last_success` for the
latest passing check on the current source from either a manual or
scheduled drill. Use `restore-drill-status` with that run ID to inspect its
result, or keep using `restore-drill-check` to gate CI.

### Plan an app recovery rehearsal

Start with a bound database and app. For the first rehearsal, supply a GET
path that reads from the database and a file containing the expected response
body.

```sh
gregale postgres rehearsal plan orders --app checkout \
  --point-in-time latest --path /internal/recovery-proof \
  --expect-body-file testdata/recovery-proof.json --json > rehearsal.json
```

`--expect-body-file` hashes the file locally and saves only the SHA-256 in the
plan. Use a regular UTF-8 file up to 4096 bytes, the hosted response check's
body limit. The digest includes every byte, including a trailing newline.
Provide `--expect-sha256` instead when you already have the digest.

`latest` uses the rehearsal restore preflight and records an exact
timestamp in `point_in_time`. When the provider cannot confirm historical
coverage, the plan evaluates a candidate against the configured retention
window. The isolated restore tests whether history is available at that
point. Supply an exact RFC3339 timestamp to review a particular point.

For repeat rehearsals, `--probe-from last-passing` selects the last completed
passing HTTP check for the same app, bound database and environment.

```sh
gregale postgres rehearsal plan orders --app checkout --env staging \
  --point-in-time latest --probe-from last-passing --json > rehearsal.json
```

`--probe-from` also accepts a specific rehearsal UUID. It supplies the saved GET
path and expected body hash. Choose one source for the probe. The plan
records the resolved UUID in `probe_source_run_id` and reviews the current
release, binding and restore point. The saved probe can come from an older
passing run when a newer attempt failed or is still running. A recreated
environment needs its own passing rehearsal. If no reusable probe is available,
`rehearsal_probe_missing` returns `probe_setup` with the CLI flags and MCP
fields for a first probe. A plan without probe inputs returns the same hint
under `http_check_required`.
Review the new plan before approving a hosted run.

Use `--env staging` or the app's named environment to pin its project and
environment IDs in the plan. For a company database, select its organization
with `gregale --org` when planning. The plan checks a single serving
deployment, one runtime PostgreSQL binding,
and the database's restore eligibility and branch capacity. A release-only migration
binding can coexist with the runtime binding. If the release or binding changes
while planning, request a fresh plan.

The command reads metadata and returns two verdicts. The JSON `status`
describes the release, binding and restore-point preflight. After those checks
pass, `admission` reports whether the hosted runner can accept the proposed
workload. It includes `status`, `code`, `detail` and `next_action`.
Use `execution_status: requires_approval` to identify a plan ready for operator
review. Follow the reason and next action when admission is `blocked` or
`unknown`.

The plan reports observed branch and developer environment capacity when
available. A ready admission includes the runtime configuration fingerprint
of the serving release. Submission rechecks that fingerprint and reserves
resources against the current limits. Save the plan as `rehearsal.json`, review
its inputs and verdicts, then approve the run. Regenerate older plans to start
a new rehearsal with a reviewed fingerprint.

```sh
gregale postgres rehearsal run --plan rehearsal.json --yes \
  --run-id "$RUN_ID" --wait --timeout 25m --json
```

The hosted runner supports personal workspace apps in the default scope or
a named project environment. Choose one retained HTTP workload and one native
PostgreSQL runtime binding. The release must start without a migration command
or other workloads. GitOps-managed releases need separate qualification. The
isolated app uses the restored copy's read-only credential. The copy uses
standard branch capacity and metering. The app receives one private GET
check and the receipt records its status, body hash match, elapsed time and
cleanup. A failed HTTP check still triggers cleanup.

Supply a lowercase UUID for `RUN_ID` that CI can reuse on retries. Gregale
generates one if you omit `--run-id`. The wait budget begins after submission
and defaults to 25 minutes. `run --wait` and `status --wait` exit `0` for a
passing HTTP check with completed cleanup, `2` for a failed or interrupted
check or a changed named source after cleanup, and `3` when the wait deadline
expires.

JSON includes the latest confirmed receipt and sets `wait_status` to
`complete` or `timed_out`. If a status read fails after submission,
`run --wait` keeps that receipt with `wait_status: incomplete`. Use the
returned ID to resume tracking the same run.

```sh
gregale postgres rehearsal status "$RUN_ID" --app checkout --wait --timeout 25m --json
```

If the API reply leaves submission unconfirmed, `run --json` returns the
attempted ID with `wait_status: submission_unconfirmed` and
`next_action: retry_submission`. This includes IDs generated by the CLI.
Repeat the original submission with the same plan and `--run-id`.

Named receipts include `project_id`, `environment_id` and `source_status`.
A changed or recreated environment keeps its original receipt and reports
what changed. Use `failure_phase`, `source_code` and `next_action` to decide
what to do next. Ask your platform operator if hosted rehearsals are
available in your workspace.

### Verify the rehearsal probe on the live deployment

```sh
gregale postgres rehearsal probe verify --plan rehearsal.json --json
```

This optional check sends one owner-authorized GET to the deployment and
environment pinned in the saved plan. It requires deploy access and can wake
the app and execute the handler. The result reports the HTTP status and exact
body hash match without including the response body. It uses no restore branch
capacity and saves no rehearsal receipt.

The result describes the live deployment. Its response can differ from what the
app should return at the selected restore point. Use the isolated rehearsal to
verify recovery. The live check exits `0` for a match, `2` for a hash mismatch,
non-2xx status or truncated body, and `5` when the reviewed deployment changes.
Other request failures use the standard CLI error codes.

### Check app recovery evidence

```sh
gregale postgres rehearsal check orders --app checkout --env staging --max-age 24h --json
```

Use this read-only check in CI to qualify the app's newest rehearsal against
the current environment identity, serving release, configuration and database
binding. It passes when the HTTP check succeeded within the requested age and
cleanup completed. A newer failed, pending or stale attempt blocks the gate.
The command exits zero for a pass and nonzero for all other verdicts.

JSON includes the newest attempt, the last completed passing receipt when
available, and a reason code and next action. A passing verdict contains
`evidence_run_id` and `evidence_age_seconds`. An older passing receipt remains
visible through `last_success` while a newer attempt needs attention. To use a
receipt for an exact restore point, pass its ID to the restore-switch preview.

### Review recovery across databases

```sh
gregale --org commerce postgres recovery status
gregale --org commerce postgres recovery status --max-age 24h --json
```

The report shows the managed PostgreSQL inventory visible to a credential
with `postgres:read`. Omit `--org` for your personal inventory. It puts
databases that need attention first and defaults to a seven-day freshness
limit. It evaluates recorded drill evidence for the current source data
identity and includes the latest attempt, last passing check, and any
configured schedule's next due time and retry blocker.

JSON includes a stable `code`, a `next_action`, and drill run IDs for
follow-up. Pending drills appear with their current step. Preview databases
and databases scheduled for deletion are marked `not_applicable`. The
command exits 0 when it retrieves a report. Use the per-database
`restore-drill-check` command for a CI gate.

Agents can use [`gregale_list_postgres_recovery`](mcp.md#query-postgresql) to
review databases bound to consented workloads in one project environment.

### Read recovery status for one database

```sh
gregale postgres recovery status orders --max-age 24h --json
gregale --org commerce postgres recovery status orders
```

The brief combines the latest drill attempt, last passing check, schedule,
and recent alerts with their delivery and resolution state. It uses the
same recovery verdict as the fleet report and reads recorded metadata.
In JSON, `database` contains the verdict and evidence. When attention is
needed, `action` contains a stable code, the database ID, a run ID when the
action concerns a particular drill, and `command_args` for a read-only
follow-up. A successful read exits 0, including when action is needed.

When the alert policy requires scheduled row checks, the per-database and
fleet verdicts use `scheduled_evidence` from the current schedule revision
and data identity. Its age limit is the smaller of `--max-age` and the alert
policy's age limit. The general drill receipt remains available in `evidence`.
The CLI shows the qualifying run and any failed check names. While a revision
awaits its first result, `scheduled_grace_until` shows when the missing-evidence
alert grace period ends. Missing proof still needs attention during that
period. When now is a suitable time to try again, `scheduled_evidence.run_now_command_args`
contains a revision-pinned command for an operator with `postgres:manage`.

With native PostgreSQL operations enabled, databases with a portable backup
schedule or retained verification history include `portable_backup`. The
recovery inbox and CLI show the delivery and verification state. Use the
database brief to see the current archive ID, delivery time, latest run,
last passing receipt, and a read-only follow-up command.

A delivery that arrived after the last passing verification appears as
`delivered_unverified`. The older receipt remains visible with its archive
ID and SQL check time. Active cleanup appears as `cleanup_pending` and
links to the specific run through its status command. With
[verification after delivery](native-postgres-operations.md#automatically-verify-delivered-backups)
enabled, `verification_pending` shows the latest delivery is queued before it
has a run ID. `verification_blocker` explains why it is waiting. The recovery summary
counts and `--max-age` apply to restore drill evidence.

Add `--app` to include rehearsal evidence for one bound app and environment.

```sh
gregale postgres recovery status orders --app checkout --env staging --rehearsal-max-age 24h --json
```

The `database` verdict covers the restore drill, and `app_rehearsal` covers
the HTTP check, cleanup and current app source. A database can pass while
the app rehearsal is stale, failed or missing. Use `rehearsal_action.command_args`
to inspect the latest receipt or recheck the verdict. When the rehearsal
is stale and a completed passing receipt is available in this environment,
`rehearsal_plan_action.command_args` prepares a fresh plan using its probe.
The rehearsal age defaults to 24 hours. `--max-age` controls the restore drill age separately.
Omitting `--env` uses the linked environment or the default scope. Use
`postgres rehearsal check` for a CI exit code based on the rehearsal verdict.

Agents can read the same brief for a bound database in a consented app and
environment with
[`gregale_get_postgres_recovery_status`](mcp.md#query-postgresql). Supply
`rehearsal_max_age` to include the app rehearsal.

### Get recovery alert email

```sh
gregale postgres recovery alerts set orders --max-age 7d --blocked-for 30m
gregale postgres recovery alerts status orders --json
gregale postgres recovery alerts disable orders
```

Recovery alerts are opt-in per database. Gregale emails the current
verified owner when the latest drill fails, passing evidence exceeds the
maximum age, or a scheduled slot stays blocked beyond the grace period.
The defaults are seven days for evidence and 30 minutes for blockers.
A database without a passing check gets the maximum-age window from the
time monitoring was enabled.

The per-database status and `postgres recovery status --json` show recent
alerts with their reason, run ID when available, next action, and email
delivery status. A passing drill resolves failure and stale-evidence
alerts. A schedule that clears a blocker resolves the blocker alert.
Disabling monitoring records that reason on open alerts. Alert history
shows up to ten entries per database and keeps resolved entries for
30 days. Setting or disabling alerts requires `postgres:manage`.
Reading alert history requires `postgres:read`.

#### Alert on scheduled row checks

Set up a drill schedule with row checks, then require evidence from that
schedule in recovery alerts.

```sh
gregale postgres recovery alerts set orders --max-age 48h --blocked-for 30m --require-scheduled-checks
gregale postgres recovery alerts status orders --json
```

The policy uses the same evidence as `postgres drill check --require-scheduled-checks`.
A failing scheduled drill opens an alert. A passing scheduled drill on
the current revision clears failure and stale-evidence alerts. You can
start a new scheduled drill immediately with `postgres drill schedule run`.
Passing manual drills leave these alerts open.

Gregale gives each new schedule revision a full `--max-age` window to
produce its first result before alerting on missing evidence. A failed
check can alert during that window. Status and email include the revision
and failed check names when available. Use `scheduled_action.command_args`
in JSON output for the exact follow-up command. Use
`--require-scheduled-checks=false` to return to general drill evidence.

#### Alert on portable backup verification

For databases with native PostgreSQL operations enabled, opt into backup
alerts on the same policy.

```sh
gregale postgres recovery alerts set orders --backup-grace 30m
gregale postgres recovery alerts status orders --json
```

A terminal verification failure opens an alert on the next evaluation.
An unverified delivery or stalled cleanup opens an alert after the grace
period, measured from delivery or the start of cleanup. Choose a period
from `1m` to `24h`. The alert identifies the affected archive and run when
available. `action.command_args` provides a read-only status command, scoped
to the database and organization. The recovery brief keeps the last passing
receipt visible while the latest delivery needs attention.

When a current delivery passes verification, its passing receipt resolves
open verification failure and overdue alerts. Cleanup alerts follow the
run until its cleanup finishes. Repeated evaluations reuse the open alert
and its email delivery record. Use `--backup-grace off` on the existing
policy to stop backup alerts. Omitting the option preserves the saved
backup alert setting when changing drill thresholds.

### Check restore drill freshness in CI

```sh
gregale postgres drill check orders --max-age 7d --json
```

Choose a positive age limit such as `24h` or `7d`. The command exits 0
when the latest attempt for the current source data has a successful SQL
check within that limit. A newer failed or running attempt blocks the gate
even when an older check passed recently. The result includes the latest
attempt, the last success, their restore points and cleanup steps, and
the ages of any successful checks.

The result codes are `restore_drill_fresh`, `restore_drill_evidence_missing`,
`restore_drill_evidence_stale`, `restore_drill_pending`, `restore_drill_failed`,
and `restore_drill_evidence_unavailable`. Blocked verdicts exit 1.
A successful SQL check can pass while copy cleanup is pending. The gate
uses the server clock and recorded metadata, and leaves the database idle.

When a release requires proof of specific data, use the scheduled row
evidence gate.

```sh
gregale postgres drill check orders --max-age 48h --require-scheduled-checks --json
```

The latest scheduled attempt for the current configuration and source
data must have passed all configured row checks within the age limit.
A schedule edit requires a fresh scheduled attempt. A manual drill
has no effect on this gate. JSON includes the matched `schedule_revision`,
when configured, and the latest scheduled attempt with its row verdicts.
When the current revision lacks evidence, `run_now_command_args` gives an
operator the revision-pinned command to start a qualifying run immediately.

To require evidence for the revision reviewed by your release, add
`--schedule-revision` alongside `--require-scheduled-checks`. The gate
evaluates the same evidence read and reports `expected_schedule_revision`
and `observed_schedule_revision`. A different revision, or a missing
schedule with row checks, blocks the gate with
`restore_drill_schedule_revision_changed`. An unreadable revision retains
the evidence unavailable verdict.

```sh
gregale postgres drill check orders --max-age 48h --require-scheduled-checks \
  --schedule-revision "$REVIEWED_REVISION" --json
```

To pass the reviewed revision into CI, save a passing receipt with
`drill schedule verify --receipt-out` and use it directly.

```sh
gregale postgres drill check "$DATABASE_ID" --max-age 48h \
  --verification-receipt ./orders-verification.json --json
```

Select the same database and organization used to verify the schedule.
The receipt supplies the reviewed revision and enables scheduled row
checks. The CI job supplies its own `--max-age`, and the verdict uses
live evidence at that freshness limit. With `--json`, a live verdict goes to
stdout. An invalid receipt or target mismatch exits with code 1 and writes a
JSON problem to stderr with code `restore_drill_verification_receipt_invalid`
or `restore_drill_verification_receipt_target_mismatch`.

Use the [PostgreSQL restore drill check Action](../.github/actions/postgres-restore-drill-check/README.md)
to require a passing verdict before deployment. The
[example workflow](../examples/postgres-restore-drill-gate/github-actions.yml)
downloads the receipt from a verification job in the same trusted release
workflow run, checks it with a `postgres:read` credential, and saves the
JSON report even when the check blocks the release.

For a production acceptance check, use a disposable database with a known
fixture table. Run one manual drill and wait for cleanup, then set a schedule
and verify the first scheduled run through the same check and drill history.
Record the run IDs, SQL check times, and confirmed cleanup. Disable the
trial schedule after it admits a run if ongoing checks are outside the test.

#### Check every database required by a release

List the database UUIDs, reviewed receipts, and freshness limits in a
version 1 JSON policy.

```json
{
  "schema_version": 1,
  "databases": [
    {
      "database_id": "51942b2f-7d08-4d07-ac6e-b973fe20dfae",
      "verification_receipt": "receipts/orders.json",
      "max_age": "24h"
    },
    {
      "database_id": "49121775-3a37-445a-9558-63484f0c9852",
      "verification_receipt": "receipts/reporting.json",
      "max_age": "72h"
    }
  ]
}
```

```sh
gregale --org commerce postgres drill check --policy ./recovery-gate.json --json
```

Use one organization or personal context for all 1 to 32 databases. Each UUID
must be unique. Relative receipt paths start at the policy file's directory.
Each database uses the reviewed revision from its own receipt and the age
limit from the policy. The check reads live evidence in parallel and reports
each result in policy order.

CI gets exit 0 only when every database passes. Blocked policies exit 1
with a JSON verdict on stdout. The `databases` array gives every target's
`status`, `code`, known revisions and evidence age, and a read-only
`follow_up_command_args` for failures. A malformed policy fails before any
live reads and writes a `restore_drill_policy_invalid` JSON problem to stderr.
Supply the same file as the [Action's `policy` input](../.github/actions/postgres-restore-drill-check/README.md#gate-several-databases).

#### Draft a policy from a project environment

```sh
gregale --org commerce postgres drill policy plan \
  --project shop --env production --max-age 48h --json > restore-drill-plan.json
jq -e '.policy' restore-drill-plan.json > recovery-gate.json
```

The planner reads the destination's PostgreSQL binding snapshot, including
bindings prepared for workloads in that environment. It reports a shared
database once and lists every binding. Review the draft `policy` and change
individual freshness limits where needed.

Each database row shows the schedule revision and row check names when
available. A ready row includes `verify_command_args` with an exact revision
and a suggested receipt filename. Run verification from the policy file's
directory. Verification may start a billed drill when fresh proof is needed.
When a schedule is disabled, lacks row checks, or cannot be read, the
planner exits 1 and identifies the affected database. Incomplete inventory
or an environment with no applicable databases yields no draft policy.

Add `--pin-bindings` to the planner to have CI check the reviewed
environment identity and binding snapshot before checking receipts and again
before returning a passing verdict.
The policy's `scope` carries that review to the CLI and GitHub Action.
A changed database list or rebound database blocks the gate. Rerun the
planner and review the new scope before updating the policy.

#### Generate receipts for a reviewed policy

Preview the work and check the admission budget with a `postgres:read`
credential before generating receipts. A binding-pinned policy also needs
`project_environments:read` or `apps:read` on the reviewed destination.

```sh
gregale --org commerce postgres drill policy verify \
  --plan restore-drill-plan.json --policy recovery-gate.json \
  --max-new-drills 2 --dry-run --json
```

Preflight reads the reviewed binding pin, saved checkpoints, and current
scheduled evidence. It submits zero admissions and writes zero receipts.
Each database gets a decision and a read-only follow-up command.

| Decision | Meaning |
| --- | --- |
| `reuse` | Fresh passing evidence already has confirmed cleanup. |
| `wait` | An existing run or its cleanup is in progress. |
| `start` | Current evidence calls for a new drill. |
| `replay` | Verification would replay an unresolved saved request. |
| `review` | A schedule, reviewed input, or saved result needs attention. |
| `unavailable` | A live evidence or run lookup could not be confirmed. |

`admissions_needed` counts projected starts and replays. Each of those
rows includes `within_admission_limit` in policy order. A ready preview
exits 0. Known blockers and a projected demand above the cap exit 1.
The estimate reflects current evidence. A run can finish or expire before
verification, and admission checks capacity and credentials when submitted.

Run verification to generate receipts for the live gate.

```sh
gregale --org commerce postgres drill policy verify \
  --plan restore-drill-plan.json --policy recovery-gate.json \
  --max-new-drills 2 --json
```

The plan supplies each reviewed schedule revision. The policy supplies the
freshness limits and the receipt paths, relative to the policy file. Use
the same database list and binding pin in both files.

The command verifies databases in policy order, reuses fresh evidence, and
joins available runs. When evidence needs a new drill, admission requires
a credential with `postgres:manage` and uses the normal branch allowance
and billing. `--max-new-drills` limits admission requests for the
invocation, including replays of unresolved starts. Set it to `0` to use
existing evidence and wait for visible runs without submitting an admission
request.

Use `--concurrency 2` to start the next verification while another database
is waiting for its drill or cleanup. The default is 1 and the maximum is 8.
Initial decisions and the final report follow policy order. All workers
share one admission cap, including requests replayed from saved checkpoints.
Choose a limit that fits the available branch capacity.

Rerun the same command after an interruption. It uses the saved request or
run IDs to resume each verification. JSON includes a result for every
database with its receipt path, status, and run identity when available.
Exit 0 means every receipt is ready. Pass the same policy to
`postgres drill check --policy` or to the GitHub Action to check live
release readiness.

CI can supply `--request-key` with a 64-character lowercase SHA-256 key
unique to the workflow run and its reviewed inputs. Use the same key on
the original invocation and on retries. When receipt files are lost,
`--recover --request-key "$REQUEST_KEY"` looks up the matching runs
with zero admissions, waits for cleanup, and recreates passing receipts.
Recovery requires `postgres:read` and reports missing runs separately
from unavailable reads.

Use the [restore drill verification Action](../.github/actions/postgres-restore-drill-verify/README.md)
to generate receipts in GitHub Actions. The
[verify-and-check workflow](../examples/postgres-restore-drill-gate/verify-and-check.yml)
publishes the policy and passing receipts for the gate. Retry a failed
verification job in the same workflow run to resume from its checkpoints
or recover drills when the checkpoint download is unavailable.

A restored copy counts toward your plan's database limit, but one restore may
go one database past it for 7 days (`restore_slot_until`). A source you
delete while a copy of it exists is kept until the copy is gone. See
[the copy and your plan's database limit](postgres-point-in-time-restore.md#the-copy-and-your-plans-database-limit).

### Restore and switch an app

`--switch` restores the database and moves one app to the copy in one step,
without changing its code. Use it when bad data, not bad code, is the
problem.

Preview the exact switch first:

```sh
gregale postgres restore orders --name orders-0900 --point-in-time 2026-10-30T09:00:00Z --switch my-api --env production --dry-run --json
```

The preview reads the serving release, binding keys that would move, database
capacity, restore evidence, and any blocker. It counts the other apps that stay
on the source and includes names for apps the caller can read. It leaves the database and traffic unchanged. A `ready`
verdict means admission checks passed and the provider reports bounds that
contain the selected point. An `unknown` verdict can include a plan hash
when a reported retention policy allows a reviewed attempt. The restore
itself must still verify that the point is recoverable.

To preview a switch at the exact point recorded in a rehearsal, supply the
run ID and choose a name for the restored database.

```sh
gregale postgres rehearsal switch plan "$RUN_ID" --app checkout \
  --env staging --name orders-recovered --json > switch.json
```

Gregale reads the source database and restore point from the receipt and
checks the selected environment lifetime. The existing switch preview
rechecks the release artifact, configuration, source, runtime binding, HTTP
verdict and cleanup. Its `rehearsal` field reports whether the evidence
matches and what to do when it cannot support the review. A successful
preview read exits zero. A preview with a review hash includes versioned
`saved_plan` metadata. Review the target, restore point, affected bindings,
downtime, and post-restore writes in that file before approval.

```sh
gregale postgres restore --plan switch.json --yes --json
```

Apply uses the saved app, serving release, environment, source database,
restore point, target name, and rehearsal. Select the same API endpoint and
organization you used to preview. A different selection returns
`restore_switch_plan_context_mismatch`. The preview needs `apps:read` and
`postgres:read`. Starting the switch requires the existing deploy and
Postgres management permissions. Add `--no-wait` to return the switch receipt
as soon as Gregale accepts the request.

Review hashes expire after 10 minutes. Handle
`restore_switch_plan_expired` and `restore_switch_plan_changed` by generating
and reviewing a fresh preview. Gregale also checks the reviewed release and
bindings before fencing traffic. The scalar form with `--plan-hash` and
`--rehearsal-run` remains available for an existing workflow.

```sh
gregale postgres restore orders --name orders-0900 --point-in-time 2026-10-30T09:00:00Z --switch my-api
```

The app stops serving for about a minute plus a cold start, and the original
database keeps every write. The steps, time limits and how to cancel are in
[Undo bad data: restore and switch an app](postgres-restore-and-switch.md).
The API is `POST /v1/apps/{slug}/database-switches`.

### Verify the application after a restore switch

Use the switch ID from the apply receipt. Gregale looks up the saved rehearsal,
confirms the serving deployment and its restored binding, and runs the
rehearsal's deployment-specific GET with the original expected response digest.

```sh
gregale postgres switch verify "$SWITCH_ID" --app checkout --json
```

The probe requires deploy access and `postgres:read`. It can wake the app and
execute the handler. The receipt includes the HTTP status and digest verdict.
Gregale rechecks the environment, release configuration, and restored binding
after the request so a target change returns a stale verdict.

Use `switch_phase` for cutover progress and `verification.status` for the
application check. The command exits `0` for a match, `2` for a failed probe,
`5` for a stale target, and `3` when the switch is pending or verification is
unavailable. Read `verification.code` and `verification.next_action` to
decide how to follow up. A switch recorded with a rehearsal reference can be
verified while the rehearsal is retained.

To go from cutover to verification in one command, add `--wait`.

```sh
gregale postgres switch verify "$SWITCH_ID" --app checkout --wait --timeout 20m --json
```

The wait reads the switch status until it completes. It defaults to one hour
and polls every two seconds. Use `--poll-interval` to adjust the delay.
Verification runs once after a completed switch. A failed or cancelled switch
or an elapsed wait exits 3 without sending a probe. Ctrl-C ends the local wait
with exit 130. An interrupted wait includes `switch_id`, `switch_phase` if
observed, a `verification.code`, and a `resume_command` for reading status.

If the verification reply cannot be confirmed, read the saved receipts before
retrying. The interruption receipt reports
`restore_switch_verification_outcome_unknown` and the `previous_attempt_id`
when the wait observed one. This lets another session distinguish that earlier
receipt from a newly recorded attempt.

### Read the verification receipts for a restore switch

Use the app and switch ID from the restore receipt to pick up verification
from another terminal or a CI job.

```sh
gregale postgres switch status "$SWITCH_ID" --app checkout --json
```

`switch.phase` shows current cutover progress. `latest_attempt` shows the
most recent recorded verification, and `last_pass` preserves the most recent
passing receipt across later failures. Each receipt includes an `attempt_id`,
`attempted_at`, and the verdict and follow-up from that attempt.

Status requires app read access and `postgres:read`. It reads stored evidence
from the control plane and exits zero when the read succeeds. Use
`latest_attempt.verification.status` to evaluate the stored verdict.

Agents can read the same receipts and a structured next action with
[`gregale_get_postgres_restore_switch_status`](mcp.md#query-postgresql).

### Check restore-switch verification in CI

```sh
gregale postgres switch check "$SWITCH_ID" --app checkout --max-age 30m --json
```

Use a credential with app read access and `postgres:read`. Gregale evaluates
the completed switch and its latest verification against the control-plane
clock. The check passes when the latest probe passed within the requested age
for the recorded deployment and restored database. A later failure blocks the
gate and the previous pass remains available in `last_pass`.

The command exits 0 for a pass and 1 for a blocked verdict. JSON includes
`check.passed`, `check.code`, `check.next_action`, and
`check.evidence_age_seconds` when a probe completion time is available. Both
verification receipts remain visible when present. The check reads stored
evidence without waking the app. MCP clients can pass `max_age` to
`gregale_get_postgres_restore_switch_status` for the same verdict.

Add `--require-current` when CI needs to confirm that the verified release still
serves in the rehearsed environment and its application binding still points to
the restored database.

```sh
gregale postgres switch check "$SWITCH_ID" --app checkout --max-age 30m --require-current --json
```

The current-target gate uses control-plane metadata and the retained rehearsal.
A changed release, environment, or binding blocks the gate and preserves the
passing receipt. Missing rehearsal or target evidence also blocks it. Read
`check.current_target` for `matched`, `changed`, `unavailable`, or
`not_checked` when the freshness gate already blocks. MCP clients can set
`require_current: true` with `max_age`.

### Recovery objectives

What a recovery gives back, and how long it takes:

| Situation | Recovery | Data | Time to serve again |
| --- | --- | --- | --- |
| Bad data or a mistaken write | `restore --switch` | everything up to the point you pick | minutes: the restore, then under a minute of downtime and a cold start |
| A bad migration | `gregale rollback --restore-databases` | everything up to the start of the release | the same |
| A database deleted by mistake | `gregale postgres recover`, within 7 days | everything | minutes |
| A provider zone outage | none from Gregale | committed writes are kept by the provider | until the provider recovers; no high-availability promise |

Pick a point inside the reported restore bounds. The switch's own steps
are bounded: the restore 1 hour, settling 2 minutes,
draining 10 minutes; a step that runs over fails the switch and the app keeps
serving.

## Branches

A branch copies a database from its latest point, or any time in its restore
window, and shares the source's storage until it is written to. Use one to
try a migration or a destructive job on real data.

```sh
gregale postgres branch orders pr-42 --ttl 2h
gregale postgres branch delete orders pr-42 --yes
```

Branches with a TTL of 7 days or less don't count toward your database limit;
each plan allows a few at once (Hobby 2, Pro 5, Scale 20). See
[Branch a database](postgres-branches.md).

## Change the compute class

Resizing is in beta.

```sh
REQUEST_ID=$(uuidgen | tr A-Z a-z)
gregale postgres resize orders --class burstable --request-id "$REQUEST_ID"
gregale postgres resize status orders "$REQUEST_ID"
```

- Keep the request ID, a lowercase UUID: repeating it returns the same
  resize's progress.
- A confirmed rejection reports `failed` and `last_error_code`, keeps the
  original configuration and permits deletion or a corrected request with a
  new ID. An uncertain outcome stays `pending` until it can be confirmed.
- Clients may be disconnected during the change. They reconnect with the same
  credentials.
- Region, version, storage and the restore window stay as they are.

## Usage and limits

```sh
gregale postgres usage
```

`usage` shows this month's compute, storage, restore history and egress
against your plan, and each database's share of the compute. In short:

- **Compute:** at the month's allowance, databases suspend until the 1st,
  unless compute overage (`gregale postgres overage on`) is on.
- **Storage:** at the pooled limit, writes that grow a database fail; reads
  and deletes keep working.
- **Restore history:** with overage off, a month with heavy writes keeps only
  the last 24 hours.
- **Egress:** each database has 500 GB a month. Past it, that database
  refuses connections until the 1st unless egress overage is on.

A database the platform stops shows the reason in `hold`. Prices, thresholds
and every hold are in
[Usage, limits and overage](postgres-usage-limits.md).

### Why is my database awake

```sh
gregale postgres activity orders-db --since 7d
```

`activity` lists what started the database (an app wake, a cron, a request,
a client outside Gregale), how long each cause kept it up, and the command
that fixes the largest. Reading it never wakes the database. See
[Why is my database awake?](postgres-why-awake.md).

## Delete, recover and purge

```sh
gregale postgres delete orders
gregale postgres recover orders
gregale postgres delete orders --purge
```

`delete` stops the database and keeps it for 7 days, during which `recover`
brings it back with its data. `--purge` removes it and its restore history at
once and cannot be undone. Until it is purged, a deleted database keeps its
name and counts toward your database limit. A database with attached apps
cannot be deleted. See
[Delete, recover and purge](postgres-delete-recover.md).

## Dashboard

The signed-in dashboard's `/dashboard/postgres` page shows your databases,
their bindings and any scheduled delete. It is read-only: create, restore,
delete and bind with the CLI or the API.

The **Recovery inbox** puts personal databases that need attention first.
It shows the last passing check, next scheduled drill, and recent alert
delivery status. Select a database to open its recovery brief, copy the
suggested read-only command, or review alert history. A passing drill clears
the recovery verdict when no other condition needs attention. Resolved
alerts stay visible for their retention period.

For shared databases, open **Organizations**, select your organization, and
choose **PostgreSQL recovery inbox**. Owners, admins, developers, and viewers can
review the same evidence as the organization recovery report. The inbox groups
app bindings by app and scope, shows the latest drill ID, and provides
organization-scoped follow-up commands. Select a database to see the drill
details and alert history.

## API and SDKs

Every command uses the public API under `/v1/postgres/*`, and the SDKs cover
the same operations. Company databases, in beta, use
`/v1/orgs/{organization}/postgres/databases`.
- API keys need `postgres:read` to read databases and usage.
- They need `postgres:manage` to create, restore, resize, delete, undelete or
  bind.
- Responses never contain passwords, connection URLs or provider IDs.
  Credentials reach your app only as app secrets.
- CLI commands accept `--json`. Doctor combines recorded metadata from
  several API responses into a diagnosis.

## Deleting your account

An account with databases cannot be deleted. Purge each database first:

```sh
gregale postgres list
gregale postgres delete orders --purge
```

A database whose delete is only scheduled still blocks account deletion until
its 7 days end.
