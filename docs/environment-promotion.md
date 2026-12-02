# Environment promotion

Promote what you tested: move an artifact and its pinned configuration from one environment (such as staging) to the next, with health checks, migrations and queue workers handled together.

## Promote a tested HTTP configuration snapshot

Use the existing environment promotion command to transfer a tested artifact and
its pinned non-secret variables together:

```sh
gregale environment promote my-project --from staging --to production --sync-config --yes --wait
```

Both environments must have complete active HTTP release graphs. The preview
lists changed variable keys and binds the exact configuration versions. Production
keeps its own secrets, secret version pins, authentication credentials, service
bindings and infrastructure assignments. An explicitly empty source variable set
clears the candidate's variables. Promotion reuses the source artifact without a
new build, and protected targets still require source qualification and approval.

A change after preview requires a fresh preview. Once published, verification
checks the graph, artifact and captured configuration identities. Its automatic
rollback restores the previous graph and pinned variables with the previous
configuration document. Later production edits block rollback from overwriting
them. Interrupted requests resume from the stored capture using the same
idempotency key. Secret envelope rotation preserves the approved identity.

Workers, jobs, migrations, sidecars, reload hooks and owned work/queue policies
are not transferred with the snapshot. Generated service URL variables
require the opt-in verified service graph mode described below. Environment-owned
bindings remain at the destination.

### Review PostgreSQL recovery before promotion

```sh
gregale environment preview shop --from staging --to production
gregale environment preview shop --from staging --to production --json
```

If your credential has `postgres:read` or `admin` and your organization role
permits database reads, the preview includes the `postgres_recovery` advisory
where managed PostgreSQL restore drills are available. It groups the destination release's runtime bindings by database and uses
recorded restore drills for each database's current data lineage. The default freshness window is seven days.

`ready` means all applicable bound databases have current passing evidence. `attention`
identifies databases that need review, `unknown` indicates an incomplete lookup,
and `not_applicable` means the destination has no bindings eligible for restore drills.
For each database, the preview shows the affected workload and variable name,
the latest recorded run and last passing check when available, and a read-only
follow-up command if review is needed.

Where portable backups are available, add `--backup-max-age` to review the
latest delivery for each bound destination database. The age is measured from
the archive's original capture. A newly delivered archive stays unverified until
its own check passes and cleanup completes. Any older passing receipt remains
visible. Shared databases get one check and list every destination binding.

```sh
gregale environment preview shop --from staging --to production --backup-max-age 24h
```

Add `--json` to read each verdict at `postgres_recovery.databases[].backup_check`.
The advisory can also be requested with `backup_max_age=24h` on the HTTP preview.
The enclosing recovery status continues to describe restore drills.

This report is advisory. New restore-drill and backup results update the advisory
independently of the promotion hash and approval. Source qualification and
destination health checks still apply.

### Require verified portable backups for promotions

An administrator can require a passing portable backup check for new
promotions into a protected environment with native PostgreSQL operations.

```sh
gregale environment backup-policy shop production --max-age 24h
gregale environment backup-policy shop production --json
gregale environment preview shop --from staging --to production
```

Choose a positive duration in whole seconds, such as `24h` or `7d`. The
preview includes the policy revision and uses the configured age for the
recovery advisory by default. The explicit preview age flag can evaluate a
different advisory window. Admission uses the saved policy.

At admission, Gregale checks each bound destination database against the
current delivery and verification records. The latest archive must have
passed verification and cleanup, and its original capture must be within
the configured age. Shared databases are checked once. A complete
destination inventory with no PostgreSQL bindings satisfies the policy.

A refusal leaves the approval available for the same promotion. Inspect
`promotion_backup_gate.blockers` or use the reported `postgres backup status`
command to see what is pending. Database details require PostgreSQL read
access. Once the current archive passes, API clients can reuse the original
request, idempotency key, and unexpired approval. MCP agents can retry the same
plan ID. In the CLI, run the promotion command again to review and submit
the release. A policy change requires a fresh preview and approval.

Use `gregale environment backup-policy shop production --max-age off` to
disable the requirement before removing environment protection. API clients
can set `promotion_backup_max_age_seconds` on the environment PATCH route
and read `promotion_backup_policy` in the environment response.

### Inspect the backup evidence used at admission

```sh
gregale environment status shop PROMOTION_ID --to production --json
```

With PostgreSQL read access, `backup_receipt` shows the policy revision,
maximum age, and evidence Gregale used when it admitted the promotion under
an enabled policy. Each database has its passing archive verification, all
affected bindings, and read-only arguments for inspecting that exact run.
The verification includes the original capture time and the time
verification and cleanup finished. A complete destination with zero
bindings records `not_applicable`.

Receipt contents are historical. Later deliveries, binding changes, policy
updates, and retries preserve the recorded evidence. Use the current backup
check to read today's verdict.

### Check destination backups before preparing a promotion

```sh
gregale environment backup-check shop production --json
gregale environment backup-check shop staging --max-age 24h --json
```

The command reads the destination's saved policy by default. Supply
`--max-age` for an explicit read, including when there is no enabled policy.
The report identifies which age it used in `max_age_source`. The saved
policy is used for admission.

Each database appears once with its bindings, current verification,
previous passing receipt, and a read-only follow-up command when needed.
The check works before a source release exists and reads catalog metadata.
It exits 0 for `ready` or a complete `not_applicable` result with no bindings,
and 1 for `blocked`, `incomplete`, or a request error. The API serves the
same verdict from the destination environment's `backup-check` route.
Both surfaces require PostgreSQL read access and native PostgreSQL operations.

A complete passing check reports the earliest captured archive's
`fresh_until`, `seconds_remaining`, and `first_expiring_database_id`.
Configure a warning window with `gregale environment backup-policy shop production --warn-before 2h`.
The saved-policy check then shows `active_alert` and per-database
`schedule_timing` for passing archives within that window.

Schedule timing compares the next scheduled start with the archive deadline.
A negative `seconds_before_expiry` means the schedule starts after expiry.
If the schedule starts at or after expiry, callers with refresh planning
access can use `schedule_timing.follow_up` to preview an early refresh.
An active refresh supplies a follow-up for its exact operation. Use
`--database-id` and `--refresh-id` together to follow it alongside the current
backup verdict. The preview shows the private destination and explains that
delivery can temporarily block promotion until verification and cleanup finish.

### Review a backup refresh batch

Use the environment batch to review multiple stale databases under the
destination's saved policy. Inspect the plan and its private destinations
before applying it. Gregale rechecks authorization and scope as the batch runs.

```sh
gregale environment backup-refresh plan shop production --json
gregale environment backup-refresh apply shop production BATCH_UUID --plan-digest DIGEST --yes --wait --json
gregale environment backup-refresh status shop production BATCH_UUID --json
```

When two or more databases qualify and the caller can plan the batch,
`backup-check` offers the exact command and MCP arguments in `batch_follow_up`.
The batch advances in the background and its status includes the current
backup verdict once available.

### Verify destination health during environment promotion

Health-verified promotion of HTTP configuration snapshots is not enabled for
every account yet; contact support to use it.
Configure read-only GET/HEAD route-health probes for every workload first.
Both environments need active complete HTTP graphs, pinned configuration and
at least 21 minutes of revision retention; at most five project probes apply.

```bash
gregale environment preview shop --from staging --to production --sync-config --verify
gregale environment promote shop --from staging --to production --sync-config --verify --yes --wait --progress --timeout 25m
```

The server returns an accepted running operation. Two complete healthy rounds,
one minute apart, are required while candidates serve no normal traffic. Graph
and configuration then cut over atomically, followed by two new healthy rounds
before success. Probe requests preserve destination scope and pass only Gregale's own auth gates; your app's own auth still applies.
Use a dependency-checking application endpoint to test database access.

Inspect `gregale environment status shop PROMOTION_ID --to production`
for phase, verdict, deadline and bounded probe counts in JSON. Missing results,
authentication failures and unexpected HTTP responses remain unknown health.
Preflight has a ten-minute deadline and leaves the previous release active on
failure. Repeated post-cutover regressions with a healthy retained baseline
restore its graph, configuration and runtime variables. If baseline health cannot
be confirmed, or newer destination intent conflicts, status requires operator
action. A client timeout does not stop server processing; retries and daemon
restarts retain deadlines and checkpoints.

### Promote a complete HTTP service graph

Where complete-graph promotion is enabled for your account, use the same
`--sync-config --verify` command. Every declared destination dependency must belong to the complete project
HTTP graph, and required source binding keys must exist at the destination.
The server regenerates platform service URLs using the destination assignments
and transport; production keeps its own secrets and service caller grants.

Preview reports `destination_config_hash` and changed variable keys. The source
and destination input document diff remains visible separately. The resolved
document and runtime pins publish together. Configure a read-only frontend probe
that actually calls the API and validates its response. Private candidate callers
route to candidate peers before cutover; retained baseline callers keep their
previous peers afterward. A failing candidate API prevents cutover or triggers
the existing health rollback.

### Promote a release with a database expansion

Where migration promotion is enabled for your account, preview and submit
with:

```sh
gregale environment preview shop --from staging --to production --sync-config --verify --migrate
gregale environment promote shop --from staging --to production --sync-config --verify --migrate --yes --wait --timeout 35m
```

`--migrate` explicitly asserts that the source release's single declared
`release_command` is backward-compatible with the destination's current code.
Both environments must have complete pinned HTTP release graphs. Service graphs
also require the service graph admission switch. The command reuses the approved
source artifact with destination variables, secrets, migration credentials and
bindings. Source migration success does not authorize destination cutover.

The server first prepares dark candidates, then admits one durable release task.
The task has one minute from admission to start and at most ten minutes to run.
It must return an owned zero exit receipt before candidate and previous-version
HTTP checks begin. Existing health checks gate atomic graph/config cutover and
post-cutover success. A process restart resumes the same task; commands dispatched
without a confirmed exit become uncertain and are never replayed automatically.
Status includes the migration task ID, outcome and exit code. A destination input
change invalidates dispatch or cutover; preview again after resolving the change.

Migration commands can commit partial database changes even if they fail.
Rollback restores code and configuration; it leaves the schema expansion in
place. Destructive schema cleanup and multiple migration owners are unsupported.
For an uncertain outcome, inspect task logs and the destination database before
recovering it. New migration promotions are blocked while that outcome is
unresolved.

### Recover an interrupted promotion migration

Inspect the original task and destination database first. Keep private inspection
notes and supply their SHA256; Gregale does not upload those notes or run repair
SQL. Read the current health generation with `projects environments status`.

If the expected expansion is present and compatible with both releases:

```sh
gregale environment migration recover shop PROMOTION_ID --to production \
  --action resume --task-id TASK_ID --generation GENERATION \
  --database-state-checked --schema-compatible --evidence-sha256 EVIDENCE_SHA256 --wait
```

Recovery first requests scheduler teardown of the original VM. After its confirmed
acknowledgement, the server rechecks the original configuration/runtime pins and
starts a fresh health preflight. `--wait` waits for recovery acknowledgement;
`resumed` means promotion health continues, rather than that cutover has finished.
The original migration task remains failed or uncertain and is never replayed.

If repair code/configuration is required, publish a different complete snapshot
release without another migration, then complete a normal verified promotion into
the same destination. Close the old incident against that repair promotion:

```sh
gregale environment migration recover shop PROMOTION_ID --to production \
  --action resolve --replacement-promotion REPAIR_PROMOTION_ID \
  --task-id TASK_ID --generation GENERATION --database-state-checked \
  --evidence-sha256 EVIDENCE_SHA256 --wait
```

The repair promotion must already be succeeded, verified and currently active.
Fresh server-owned probes and runtime/configuration guards run again before
resolution. A repair can include the supported worker using `--workers` without
`--migrate`. The server rechecks current worker startup and consumer configuration,
and compares deliveries by that replacement before and after the recovery request.
Both windows need sufficient complete, healthy attempts; low traffic leaves recovery
verifying until its deadline. The old promotion remains failed, with a separate resolved receipt.
A matching `--request-id` retries the same decision; when omitted, the CLI derives
a stable ID from the request. Changed attestations with the same ID conflict.
Blocked attempts can use a new request and the current health generation.

An unreachable executor or missing runtime registration cannot be acknowledged as
stopped. Recovery waits until teardown is confirmed and expires safely if it
cannot be. There is no force option or automatic SQL retry.

### Promote APIs and queue workers together

Where worker promotion is enabled for your account, promote a complete pinned release containing HTTP services
and existing production push-queue workers:

```sh
gregale environment preview shop --from staging --to production --sync-config --verify --workers
gregale environment promote shop --from staging --to production --sync-config --verify --workers --yes --wait
```

Each production worker keeps its queue binding, consumer policy and credentials.
Its source artifact and non-secret variables follow the tested release. A source
worker without a variable snapshot needs a live runtime proof matching its current
variables and credentials. Each source and previous worker pair needs matching
worker execution settings and stop grace.
Verified environment promotion supports up to eight push workers, each with one
production queue consumer. Account worker-replica quotas still apply to the
retained, candidate and any running staging pools. All workers must pass startup
and baseline checks;
post-cutover delivery health is tracked independently. A healthy subset cannot
complete the release. A qualified regression restores the entire application after
all retained workers are ready. Existing jobs keep their original version pins.
Multiple consumers per worker, pull/job workers and sidecars remain unsupported.
Promoting several workers at once, and combined `--migrate --workers`
promotions, are not available yet.
Migration-incident resolution requires a verified repair promotion without a
migration, with fresh startup and delivery evidence for each replacement worker.

Candidates start without receiving production queue jobs. Cutover requires
every worker's configuration/startup proof, healthy baseline job evidence and the configured
HTTP probes. Graph/configuration and new-job admission switch together. Existing
jobs retain their original release through retries; retained workers remain
available for eligible outstanding pins within the normal retention limits.

After cutover, real worker delivery health and HTTP probes must agree before
success. Low queue traffic remains unknown and does not count as healthy. Status
includes worker readiness, job sample counts, backlog and verdict. A regression
can restore the captured graph/configuration only after every previous worker has
current startup proof. Changed bindings or newer production intent require
operator action. If an explicit rollback is waiting for worker startup, retry
the same rollback request once all retained workers are ready. Completed jobs and
other external effects are never undone.

Worker promotion is not enabled for every account yet; contact support to use
it.

### Abort or recover an environment promotion

Inspect `gregale environment status PROJECT PROMOTION --to ENV` for the
health generation and available operator action. For a health-gated HTTP promotion,
including supported production push workers:

```bash
gregale environment cancel shop PROMOTION_ID --to production --generation 7 --wait
# After a blocked restoration and dependency repair, inspect status again:
gregale environment recover shop PROMOTION_ID --to production --generation 12 --wait
```

Before cutover, abort keeps the destination graph/configuration selected, retires
owned unused candidates, and lets the scheduler drain their instances. After
cutover, abort requests fresh baseline-only checks before restoring the captured
graph/configuration and worker selection together. Two minute-spaced healthy HTTP
rounds and, for workers, current retained-worker startup proof and healthy real
job evidence are required. Unknown health and quiet workers cannot authorize a
switch. Existing jobs retain their first-admission deployment pins.

Each decision has a ten-minute server deadline. A blocked decision may be retried
with `recover` after inspecting status and fixing its cause. Recovery uses the
original baseline and artifacts; it does not extend retention or overwrite newer
destination intent. Migration incidents use `recover-migration` instead.

The CLI derives a stable request ID from the inspected generation, or accepts
`--request-id` with 32 lowercase hexadecimal characters. Replaying the same request
returns its durable receipt. A changed generation/action with that ID conflicts.
A local wait timeout leaves the server decision running. The API exposes POST
`.../promotions/{promotion}/abort` and `/recover`; Go, Node and Python SDKs include
the same request and receipt contract.

Promotion health checks now use durable due-time scheduling. Four reconciliation
slots are shared by updated APID instances, with at most two per account. A slot
prefers rollback and recovery while the others serve the oldest due work. Slow
checks can no longer keep every later promotion behind the same 20-record batch.
APID restarts retain pending work; abandoned claims become eligible after their
one-minute lease expires. Required sample intervals, health deadlines and release
retention remain unchanged. Existing scheduler quotas still govern every VM wake.

## Promotion admission

Verified environment promotions start immediately when capacity is available.
An account can run up to eight active promotions, within a platform-wide limit.
Excess requests wait durably with `status=running` and `health.phase=queued`;
the CLI displays the reason and wait deadline. Waiting lasts at most 15 minutes,
with up to 32 queued requests per account. These limits do not increase your application's resource quotas.

The status endpoint includes `health.admission.queued_at`, `wait_deadline`,
`reason`, and, once dispatched, `started_at`. Before dispatch, the health
checkpoint's timestamps describe waiting. Dispatch starts a fresh health window
only after checking that the approved source, destination and configuration are
still current and retained. Changed inputs finish as conflicted; preview and
approve again. Expired waiting requests fail without starting workloads.

A full queue returns HTTP 429 with code `project_promotion_queue_full` and
`Retry-After: 5`. No promotion was accepted and the approval remains available.
Retry with the same idempotency key and approval while the preview is still valid.
Previously accepted keys continue to return their original operation.

Use the existing abort command with the current generation to cancel waiting,
including a queued migration. A local CLI wait timeout leaves the durable operation
running; use the printed status command to resume observing it. Rollback and
recovery continue while new starts wait.

### Promote artifacts with production secret changes

For a complete HTTP project, stage a destination-only secret rotation while
promoting the tested artifacts:

```sh
gregale environment promote shop \
  --from staging --to production --sync-config --verify --yes \
  --release-secrets-file production.json --wait
```

`production.json` maps workload names to complete proposed secret maps, for
example `{"api":{"TOKEN":"new-production-credential"}}`. Omitted workloads
inherit production secrets; an empty workload map removes its serving secrets.
Only existing application-owned persistent production secret keys are supported.
Migrations, workers, managed credentials, sidecars, explicit grants and reload
hooks are outside this mode.

Values go only to encrypted secret staging. Preview and approval bind immutable
version references and show secret key changes. Use the printed request ID with
`--release-secrets-request-id ID` to replay staging within 24 hours. Candidates
receive the proposed production versions, and rollback restores the previous
code, configuration and secret versions. Keep old external credentials valid for
the rollback window. Staging credentials are never copied to production.

Promoting with production secret changes is not available yet.
