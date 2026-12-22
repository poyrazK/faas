# Verify health during an environment promotion

A health-verified promotion probes the destination's routes before and after
cutover. If health checks keep failing after cutover and the previous release
is still healthy, Gregale rolls back to it automatically. The same command can
promote a complete HTTP service graph, or HTTP services together with their
production push-queue workers. An operator can abort or recover a promotion
while it runs. These modes are not enabled for every account yet; contact
support to use them.

## Verify destination health during environment promotion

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

## Promote a complete HTTP service graph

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

## Promote APIs and queue workers together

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

## Abort or recover an environment promotion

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
destination intent. Migration incidents use `environment migration recover` instead; see
[Recover an interrupted promotion migration](environment-promotion-migrations.md#recover-an-interrupted-promotion-migration).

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

## Related

- [Promote a release with a database migration](environment-promotion-migrations.md)
- [Check PostgreSQL before an environment promotion](environment-promotion-postgres-checks.md)
- [Environment promotion](environment-promotion.md)
