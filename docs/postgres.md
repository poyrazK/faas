# Managed PostgreSQL

Managed PostgreSQL gives an app its own PostgreSQL database. Gregale creates
the database, delivers its connection URL to your app as a secret, keeps a
point-in-time restore window, and stops the compute while the database is idle.

Every plan includes managed PostgreSQL. To see what your plan and a region
support, run:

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
  without activity. Every wake bills at least that long, so a shorter time
  costs less and a longer one avoids more cold starts. Choose it per database
  from 1 minute to 1 hour:

  ```sh
  gregale postgres suspend-timeout set orders-db 5m
  gregale postgres suspend-timeout set orders-db default
  ```

  A suspended database takes the new time at once; a running one takes it
  the next time it suspends, without dropping connections. `gregale postgres
  get` shows the current value. Always-on compute is not part of these plans.
- **Start with your app.** A suspended
  database normally starts on your app's first query after idle, so that
  request waits for the app's wake and then the database's (a few hundred
  milliseconds). Turn on `app-wake` and the database starts as soon as
  an app bound to it starts waking, so the two overlap:

  ```sh
  gregale postgres app-wake set orders-db on
  gregale postgres app-wake set orders-db off
  ```

  It is off by default. Every app wake starts the database, including wakes
  that never query it (a health check, a static page, a cron job), and each
  start bills at least one suspend timeout of compute. A database is started
  at most once a minute this way. `gregale postgres get` shows
  `wake_with_app`.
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

A restore creates a new database from any moment inside the restore window. The
source database and its apps are not changed.

```sh
gregale postgres restore orders --name orders-before-import --point-in-time 2026-10-30T09:00:00Z
gregale postgres attach orders-before-import my-api --env RESTORED_DATABASE_URL
```

`gregale postgres get` and `gregale postgres doctor` show restore readiness.
For automation, read the `restore_readiness` object in JSON. It shows the
configured window, the provider's effective retention policy, and
confirmed bounds when the provider reports the oldest recoverable point.
The earliest bound is clamped to database creation and the current
retention window. A `restore_history_limited` result means a shorter,
24-hour policy applies. `restore_history_shorter_than_policy` means
the provider's recoverable history starts later than the policy permits.

If the provider reports the policy alone, readiness is `unknown` with
`restore_history_bounds_unverified` and no range. This can happen on Neon,
where increasing retention does not recover history already dropped.
If reading the policy fails, readiness uses `restore_window_unknown`.
The legacy `restore_range` field can still show configured bounds in the
latter case. Use `restore_readiness.range` for confirmed bounds.

The observation leaves sleeping databases idle. A restore verifies that
data can be recovered at a specific point.

Both commands also show `latest_restore_verification`. A `verified` result
gives the restore point, when Gregale recorded the provider lineage check,
and the copy's database ID and current state. Copies that have been cleaned
up can still appear with state `deleted`. `no_evidence` means Gregale found
no matching verification for the source's current data resource.
`unknown` means Gregale could not determine the verification history.
To check application data in the copy, run a separate SQL check.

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
When the provider reports a policy without the actual history bounds, an
explicit drill within that policy can verify the chosen point. The plan
still reports known branch capacity and blocks a full queue.
In scripts, read `status` to decide whether to proceed. The command exits
0 when it retrieves a plan.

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
point and table when retrying an uncertain start.

JSON reports the run ID, restore point, status, step, and result code.
A successful check records `checked_at` and `time_to_check_ms`.
`step: cleanup` means the result is recorded and copy removal is pending.
`step: complete` means the run has finished. `cleaned_at` records when
cleanup was confirmed. Database detail and `doctor` show the latest attempt
in `latest_restore_drill_attempt` and the last successful check in
`latest_restore_drill`, both for the current source data identity.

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
preserves that time. Changing the cadence or table starts a new cadence.
A late run catches up with one drill and advances to the next future slot.

Gregale chooses a recent point inside the reported restore bounds or
retention policy. A successful restore and read-only SQL check are the
evidence that point was recoverable. Each copy uses the standard branch
allowance and billing. When the schedule is blocked, status reports a
reason code, a next action and when Gregale will retry. Disabling the
schedule stops new runs and any admitted drill continues through cleanup.

Read status with `postgres:read`. JSON includes `next_due_at`,
`last_run_id` for the latest scheduled attempt, and `last_success` for the
latest passing check on the current source from either a manual or
scheduled drill. Use `restore-drill-status` with that run ID to inspect its
result, or keep using `restore-drill-check` to gate CI.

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

Agents can read the same brief for a bound database in a consented app and
environment with
[`gregale_get_postgres_recovery_status`](mcp.md#query-postgresql).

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

Attach the restored database under its own environment key when you want an
app to read it. A source you delete while a database restored from it exists
is kept until that copy is gone; see
[Delete, recover and purge](#delete-recover-and-purge).

The restored database counts toward your plan's database limit. When the
account is at its limit, one restore may still go one database past it, on
every plan:

- The copy shows `restore_slot_until`, 7 days out, in `get`, `list` and the
  API.
- If you purge another database or upgrade before then, the copy becomes an
  ordinary database.
- Otherwise its delete is scheduled at `restore_slot_until`, with the usual
  7-day undo. Its bindings are removed first. The source is never touched.
- The account that ran the restore gets an email 48 hours before
  `restore_slot_until` while there is still no room, and another when the
  delete is scheduled. Recording the expiry email and scheduling deletion
  happen together, so a worker restart cannot lose the notice.
- A second restore past the limit while a copy holds the slot returns
  `403 managed_postgres_restore_slot_in_use`. Purge the copy to restore again.
- A copy can replace its source on a one-database plan: point your app at
  the copy, then delete the source. A normal delete is enough; you do not
  have to purge. Once the source's delete is scheduled, the copy becomes an
  ordinary database and keeps its bindings past `restore_slot_until`. The
  source keeps its 7-day undo, but recovering it then needs room under your
  plan's limit (delete or purge the copy, or upgrade). A purged source is
  kept, with its name and storage, until the copy is deleted.
- A [rollback that restores the database](releases.md#rollbacks-that-restore-the-database)
  never uses the slot: its copy becomes the app's database, so the account
  needs room for it inside the limit.

### Restore and switch an app

`--switch` restores the database and moves an app to the copy in one step,
without changing the app's code. Use it when bad data, not bad code, is the
problem: a mistaken `DELETE`, a broken import, a job that ran twice.

```sh
gregale postgres restore orders --name orders-0900 --point-in-time 2026-10-30T09:00:00Z --switch my-api
```

```text
orders is restored to 2026-10-30T09:00:00Z as a new database, orders-0900, and my-api moves to it; its code does not change.
Writes to orders after that moment stay only in orders, which keeps every write and is no longer bound to my-api.
my-api stops serving while it switches (usually under a minute, then a cold start).
Type "my-api" to confirm: my-api
restoring orders to 2026-10-30T09:00:00Z as orders-0900
staging and verifying credentials for orders-0900
fencing my-api; it stops serving until the switch ends
draining my-api: 2 retired, 1 parked, 0 pending
switching my-api to orders-0900
resuming my-api on v42
✓ Switched my-api to orders-0900. orders keeps every write and is no longer bound to my-api; delete it when you no longer need it.
```

It runs the same steps as a
[rollback that restores the database](releases.md#rollbacks-that-restore-the-database),
except that the release stays the same: restore, stage and verify credentials,
fence and drain the app, move every binding the app has to the database in
the scope (`--env`, default `default`) in one transaction, then resume. Until
the bindings move, a failure or `gregale release rollback status my-api <id>
--cancel` unwinds it, and the app keeps serving on `orders`.

- **Data:** the copy holds exactly what `orders` held at the restore point.
  Writes after it are not copied; `orders` keeps them unchanged, so you can
  compare or copy rows by hand. Nothing is lost by switching.
- **Downtime:** the app does not serve from the fence until the first request
  after the switch, usually under a minute plus a cold start. Instances and
  tasks must settle within 2 minutes of the fence and the drain must finish
  within 10, otherwise the switch fails and the app resumes on `orders`.
- **Room:** the copy becomes the app's database, so it must fit inside your
  plan's database limit; it cannot use the restore slot.
- **One app per switch.** Other apps bound to `orders` stay on it.
- `--yes` skips the prompt (scripts and `--json` need it); `--no-wait`
  returns once the switch starts. `gregale rollback switches my-api` lists
  switches. The API is `POST /v1/apps/{slug}/database-switches` with
  `database_id`, `name`, `point_in_time` and an optional `scope`; it needs the
  `postgres:manage` scope and a verified email.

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

A branch is a restore from the database's latest point: a new database that
shares its source's storage until it is written to. Use one to test a
migration or a destructive job against real data, then throw it away.

```sh
gregale postgres branch orders pr-42 --ttl 2h
gregale postgres attach pr-42 my-api-pr-42 --env DATABASE_URL
# run migrations and tests against pr-42
gregale postgres branch delete orders pr-42 --yes
```

- `--from live` (the default) takes the latest point, a couple of seconds
  before the request. `--from 2026-11-06T09:00:00Z` branches from any time in
  the source's `restore_range`.
- `--ttl` (5m to 30d, for example `90m`, `2h` or `7d`) purges the branch that
  long after it is created. `get` and `list` show it as `expires_at`. At that
  time its bindings are removed and it is purged: there is no undo window. A
  branch that has branches of its own is kept until they are gone.
- `gregale postgres branch list orders` lists the branches of `orders`.
  `branch delete` purges a branch at once, and refuses a database that is not
  a branch of the one you name.
- The source and its apps are never changed. A source you delete while it has
  branches is kept until they are gone.
- A branch's name is its database name, so it is unique in your account like
  any database name. With several databases, include the source in it, for
  example `orders-pr-42`.
- A branch with a TTL of 7 days or less does not count toward your plan's
  database limit. Each plan includes short-lived branches at once: Hobby 2,
  Pro 5, Scale 20. Past that, branch creation is refused with
  `managed_postgres_branch_limit`; delete a branch or wait for one to expire.
  The branch's compute and the data written to it count toward your plan's
  usage like any database.
- A branch with a longer TTL, or none, is an ordinary restore: it counts
  toward your plan's database limit and may take the one restore slot past
  it (see [Restore to a point in time](#restore-to-a-point-in-time)).
- In the API, a restore without `point_in_time` is a branch from the latest
  point, and `ttl_seconds` sets its expiry.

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

`usage` shows this month's compute, storage, restore history and egress, and
how many databases you have against your plan's limit. It can trail the
databases by up to two hours.
- Compute: `compute_cap_state` is `warning` at 80% of the month's allowance. At the
  allowance the databases are suspended until the 1st of next month or an
  upgrade, unless compute overage is on. A suspended database keeps its data.
- Compute overage (`gregale postgres overage on|off`) keeps the databases
  running past the allowance, up to twice it, and bills the excess at $0.2331
  per CU-hour. It is off by default on Hobby and Pro and on by default on
  Scale; turning it off on Scale is kept.
- Storage: at the pooled storage limit, writes that would grow a database
  fail. Reads, deletes and `VACUUM` keep working, and nothing is suspended or
  deleted. With overage on, the limit is twice the pool, and storage past the
  pool, averaged over the month, is billed at $0.50 per GiB-month.
- Restore history and snapshots: `usage` shows `history_byte_seconds` (what
  point-in-time restore keeps), `snapshot_byte_seconds` and
  `included_history_bytes`, which equals your storage pool. Restore history
  uses the included amount first. It grows with how much your databases write,
  not with their size: rewriting 1 GiB a day keeps about 7 GiB with a 7-day
  restore window. With overage on, what passes the included amount, averaged
  over the month, is billed at $0.21 per GB-month for restore history and
  $0.0945 per GB-month for snapshots (10^9 bytes). A month that billed it
  keeps the charge if you turn overage off.
- With overage off, restore history is bounded instead of billed. Once this
  month's restore history and snapshots pass twice the included amount,
  `usage` shows `history_state: limited` and your databases keep only the
  last 24 hours of history until the 1st of next month, or until you turn
  overage on. Restoring to a point older than 24 hours is refused while
  limited, and history dropped while limited does not come back. Writes,
  reads and data are not affected.
- Egress: each database has its own 500 GB (10^9 bytes) monthly egress
  allowance, separate from your apps' plan allowance. `usage` shows
  `egress_allowance_bytes` (per database) and what all the databases sent
  (`egress_bytes`). `egress_state` follows the database that sent the most:
  `warning` at 80% of its limit and `held` once it reaches it. That database
  then refuses connections until the 1st of next month; your other databases
  and apps keep running, and the account is emailed once that month. Data a
  database sends your app counts as database egress; private network
  transfer (Private Link) does not. A copy of a database (a restore, a branch
  or a PR preview copy) shares its source's 500 GB: the source and its copies
  are held once together they sent it.
- With egress overage on (`gregale billing egress-overage`), each database's
  egress past its own 500 GB (shared with its copies) is billed at $0.105 per
  GB. `egress_state` is then `overage`, and a database is held only at twice
  its allowance.
- Database overage counts toward your [spend cap](billing.md#spend-cap) and
  is billed only up to it; at the cap your databases are held with
  `hold: compute_ceiling`.

When the platform stops a database that is still `ready`, `get`, `list` and
the API say why in `hold`: `compute_ceiling`, `egress`, `inactive` (the
account is suspended), `plan_excess` or `preview` (a PR preview database once
the account used 80% of its compute). `usage` shows `hold` when every database
of the account is held. A held database keeps its data.

`usage` also splits the month's compute by database, with each one's starts
and awake time over the last 30 days, so you can see which database used it.

### Why is my database awake

A scale-to-zero database bills compute while it is up. If it is up more than
your traffic explains, ask what started it:

```sh
gregale postgres activity orders-db
gregale postgres activity orders-db --since 7d
```

`activity` lists the database's compute starts with a likely cause for each,
the time it stayed awake per cause, and what to do about the largest ones.
When a setting is the fix, the hint prints it ready to run (`fix:`), for
example `gregale postgres suspend-timeout set orders-db 1m` or
`gregale postgres app-wake set orders-db off`; `--json` and the API return
them as `fix_commands`.
The cause is the first of these that matches the start's timing:

| Cause | Meaning |
|---|---|
| `app_wake` | `app-wake` is on and an app bound to the database woke. |
| `cron` | A cron of a bound app fired just before. The cron's path is shown. |
| `request` | A request woke a bound app. |
| `platform` | Gregale booted a bound app, for example to refresh its snapshot after maintenance, and the app connected while it booted. The detail says why (`snapshot_refresh`). There is nothing for you to change. |
| `app_start` | A bound app started without a request and connected at once. |
| `running_app` | A bound app was already running, for example holding pool connections. |
| `external` | None of these: a local client, a BI tool, a monitor, or a copied connection string. |

Causes are best guesses from timing, not billing. A cron every 15 minutes
keeps a database with a 2-minute suspend timeout up about 13% of the time
even when the job does nothing; run it less often, or let it skip the
database when there is nothing to do. Starts are recorded from the usage
sweep, so the latest can lag by up to an hour, and kept 30 days. Reading
`activity` never wakes the database. It is also in the API
(`GET /v1/postgres/databases/{id}/activity`) and the MCP tool
`gregale_get_postgres_activity`.

Gregale also emails you once a week about a database that was awake 6 hours
a day or more over the last week (Monday to Monday, UTC) when one cause
other than requests started at least half of its starts. The email names
the cause and the fix. Requests are your app's real traffic and platform
boots are Gregale's, so neither triggers it.

## Delete, recover and purge

```sh
gregale postgres delete orders
gregale postgres recover orders
gregale postgres delete orders --purge
```

`delete` does not delete a ready database at once.
- The database moves to `deleting`. Its compute stops and it refuses
  connections.
- Its `restorable_until`, 7 days out, shows in `get`, `list` and the API.
- Until then, `recover` (API: `POST /v1/postgres/databases/{id}/undelete`)
  returns it to `ready` with its data and restore history.
- After that, it is deleted for good.
- A database that never became ready is deleted at once.

If a delete request fails while the provider is confirming that compute has
stopped, check the database with `gregale postgres get`. Its delete may already
be scheduled. Retrying delete finishes that step without extending the 7 days;
`recover` can still undo it.

`--purge` (API: `DELETE /v1/postgres/databases/{id}?purge=true`) deletes the
database and its restore history at once, even during the 7 days. It cannot be
undone through Gregale. The provider keeps the deleted data for up to 7 more
days before it erases it.

Until it is purged, a deleted database:
- still counts toward your plan's database limit;
- keeps its name, so creating another database with that name returns 409;
- uses nothing from your compute allowance or storage pool, unless it has a
  restored copy (below).

A database you restored a copy from, for example the original database after
a rollback that restored it, can be deleted while the copy lives. The copy is
stored inside the original, so:
- the 7 days to recover it run as usual, and its usage keeps counting, because
  it includes the copy's;
- after that, or at once with `--purge`, it stays in `deleting`, with
  `last_error_code` `restore_copies_remain`. It no longer counts toward your
  database limit, and can no longer be recovered;
- it is deleted for good once you delete its copies. Until then its name stays
  taken, and the storage it holds stays in your storage pool.

Undelete applies the same plan check as create. A database your current plan
no longer allows, for example after a downgrade, cannot be recovered.

`delete` asks you to type the database's name. Scripts pass `--yes` (or
`--quiet`); JSON and `--non-interactive` mode require it. A database with an
attached app cannot be deleted. Detach the app first with
`gregale postgres bindings delete BINDING_ID`.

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
