# Scheduler image-to-snapshot handoff diagnostics

Applies to FaasSnapshotPrimeTelemetryUnavailable, FaasSnapshotPrimeWaiting,
FaasSnapshotPrimeEvidenceUnknown and FaasSnapshotPrimeRecoveryQueriesFailing.
All are internal warnings, with no automatic retry, gate bypass or public status
change. Image preparation's handed_off checkpoint does not establish readiness.

## Validate evidence first

Require `up{job="schedd"} == 1` and
`schedd_snapshot_prime_observation_healthy == 1` for the same job/instance.
The observer runs independently of the scheduler work pool, at startup and every
30 seconds, with a three-second read deadline and 120-second freshness ceiling.
Read failures, future/missing/inconsistent data and expired evidence mean unknown,
never an empty backlog. Inspect `sched: snapshot prime handoff observation failed`,
database connectivity, clocks, binary version and scrape configuration.

`schedd_snapshot_prime_observation_enabled == 0` withdraws expectation on loop
cancellation/return. Counts may remain fresh temporarily; zero expectation does
not mean work drained. Failed scrapes belong to target-health diagnostics.

Each fixed class exposes `schedd_snapshot_prime_pending`,
`schedd_snapshot_prime_age_unknown` and
`schedd_snapshot_prime_oldest_attempt_timestamp_seconds`. Unknown age is included
in pending. Oldest covers known times only and is zero if no known ages exist.
The recording `schedd_snapshot_prime_oldest_known_attempt_age_seconds` is zero
for proven empty, absent for unknown-only cohorts or untrusted observations.

| Class | Durable evidence |
| --- | --- |
| waiting | No current snapshot, RAM-holding instance or fresh parked capture; release permits priming |
| release_blocked | Missing, unfinished, failed or incompatible pinned release task |
| active | A post-stage instance holds RAM according to the existing recovery predicate |
| publication_pending | A post-stage parked instance has fresh runtime receipt/config evidence |
| snapshot_recorded | Recovery's selected non-stale snapshot is newer than this stage attempt |
| unknown | Missing/invalid/future stage or activity evidence, or missing artifact key |

Readiness-stage, live/terminal, deleted-app and intentional workload-held rows are
excluded. Owner routing matches the scheduler's explicit owner/default-local
fallback. Legacy empty app owners can overlap scopes: compare instances separately
and never sum replicas. The query covers the whole backlog beyond four recovery
pages, retaining the existing latest-64-instances-per-app lookback.

## Investigate waiting work

FaasSnapshotPrimeWaiting warns when a currently waiting attempt has a known
boundary older than five minutes, held five minutes. Its boundary is no earlier
than current stage start, successful release completion, runtime invalidation and
known instance activity. Release-command execution cannot inflate eligible age.
This is an initial triage threshold, not a continuous idle timer or execution SLO.
A queued or pre-admission prime can lack a durable instance and still be waiting.

Compare recovery list outcomes in `schedd_snapshot_prime_recovery_queries_total`
with `schedd_snapshot_prime_recovery_candidates_total`. A dispatch_requested
decision proves a scheduling request only. Use existing
`schedd_loop_work_total{kind=~"prime|prime_recovery"}` and work duration metrics for
coalescing, overflow, execution and pressure. Recovery keeps its two-minute stage
grace and bounded paging. Logs name candidate inspection/list failures and lost
handoffs; use supported deployment evidence to identify affected rows.

Check release task status and exact artifact, digest, scope, shell and command
pins. A succeeded task with mismatched pins does not permit priming. Check owner
routing, admission pressure and VM/capture logs. Preserve all release, activation,
runtime and ownership fences; do not edit tokens, force phases, delete inputs or
replay a customer release command to quiet a warning.

Fresh parked captures await imaged's snapshot_written processing; they do not
prove artifact publication. Runtime configuration/secret changes can invalidate
that evidence. Old snapshots and parked instances predating rollback's current
stage cannot complete its new attempt. Snapshot selection retains warm-first
preference, including an older warm snapshot over a newer init snapshot.

## Unknown evidence and failures

Missing or invalid stage timing is preserved as unknown; no timestamp is invented
from deployment creation. Waiting rows with missing release/activity times retain
unknown age. FaasSnapshotPrimeEvidenceUnknown warns after 15 minutes of such fresh
evidence. Inspect durable stage/artifact/release/runtime data without rewriting it.
Mixed cohorts still expose oldest KNOWN age, which need not be oldest overall.
Release-blocked unknown ages alone do not trigger this warning.

FaasSnapshotPrimeRecoveryQueriesFailing requires more than 10% errors among
non-canceled listings, at least three errors in every rolling five-minute window,
held five minutes. Independent observer success cannot establish recovery health.
Candidate gates, active captures and caller cancellations cannot trigger it.

See [image preparation](FaasImagePreparation.md),
[build handoffs](FaasBuildImageHandoff.md) and the existing stale-deployment,
work-pool and init-capture diagnostics for adjacent boundaries.

For fresh parked captures or recorded snapshots that still await activation, see
[post-capture publication and activation diagnostics](FaasPostCapture.md).

For release_blocked work, use [app-task runner diagnostics](FaasAppTasks.md) to
distinguish queued commands, restore/execution, cancellation and lease recovery.
A missing or incompatible release task remains a deployment gate finding.

## Measure the path from pending to live

Use the JSON lines from schedd, imaged and vmmd for the same run, with
synchronized clocks. The saved [native qualification logs](../ops/evidence/20261210-operations-native-qualification/README.md)
provide a reproducible example from a nested-KVM test node.

```sh
logs=docs/ops/evidence/20261210-operations-native-qualification
python3 -I scripts/first-hour/deployment_prime_timings.py \
  "$logs/customer-http-operations.log" "$logs/customer-workflow-operations.log"
```

The report counts unique image deployments with matching pending and live
scheduler notifications. Source upload and build occur before this interval.
The report joins the VM by deployment and instance using the scheduler's
priming record or vmmd's successful cold boot readiness record. It ignores
duplicate log dumps and omits ambiguous or missing timings. Check the sample
count for each field. Fast successful parks below 10 seconds omit their timing
log, so use the init capture histogram for fleet-wide capture percentiles.

The analyzer also reads vmmd's `vmm: snapshot capture timing` lines in
JSON or Go's default text format. For the same instance and init capture
namespace, compare `snapshot_create_ms` (Firecracker writing memory and
device state), `snapshot_freeze_drive_ms` (freezing the private drive), and
`snapshot_publish_drive_ms` (storing that frozen drive). Concurrent remote
publication reports one `snapshot_publish_mem_drive_ms` interval instead.
Keep the local and remote cohorts separate.

### Measure runtime base preparation

For fresh image preparations, compare `image_layer_ms` with
`image_runtime_base_ms`. The latter measures the time left at the base
gate after layer publication and replication, including the publication
notice and final checks. When `runtime_base_parallel=true`, the worker
also records the entire background operation as `runtime_base_stage_ms`.
The analyzer calls it `image_runtime_base_stage_ms`. It overlaps the
other intervals, so adding it to `image_preparation_ms` would double count.

The report groups fresh deployments under `by_base_preparation.parallel`
and `by_base_preparation.serial`. Older logs lack an explicit mode and
contribute only to the overall intervals. Recovered checkpoints are excluded
from the comparison. Compare the same image, node class, storage backend
and cache state, and track failures separately. Lock contention, signed
images and different base choices can all put work in the serial group.
Check both `image_preparation_ms` and `pending_to_live_ms` before attributing
a shorter wait to an end-to-end improvement.

### Verify sparse first snapshots

Leave `sparse_init_snapshots` off until the native gate passes. The
`FAAS_SPARSE_INIT_SNAPSHOTS` environment variable overrides vmmd's TOML.
The experiment requires a detected Firecracker version of at least 1.14.0.
[Firecracker's snapshot guide](https://github.com/firecracker-microvm/firecracker/blob/v1.17.0/docs/snapshotting/snapshot-support.md)
describes Diff snapshots as a developer preview. Only the first Diff of a
fresh boot can stand alone. A subsequent Diff would need the prior image.

When enabled, vmmd turns on KVM dirty tracking at boot for eligible
request and service VMs. This can add CPU cost even to a cold boot that
serves traffic without an immediate capture. Only a terminal deployment
init capture with a matching v2 memory and state key can use the sparse
path. A warm capture or failed create consumes the opportunity. Adoptions
and restores have no first-boot marker. The separate sandbox merge policy
is unchanged. All three snapshot objects retain their existing formats.

On an isolated native x86_64 Linux KVM host with the usual metal fixtures,
matching Firecracker and jailer binaries, and `FAAS_TEST_FC_VERSION` set
to their version, run the following as part of native qualification.

```sh
RUN_REGEX='^TestMetal(TwoRestoresDistinctUUID|SparseInitRestores)$' \
  FAAS_TEST_FREE_PAGE_REPORTING=1 make test-metal PKGS=./pkg/fcvm RUN_ARGS=-v
make leakcheck
```

Both tests must pass without skips. The sparse test checks a 512 MiB
image, allocated blocks before export, two restores without cold fallback,
HTTP responses and distinct guest identities. Repeat with free page
reporting disabled on nodes where that configuration is used.

For a timing comparison, run matched disposable deployments on isolated
nodes with the flag off and on. Keep the guest, RAM, storage, image and
host type fixed. Compare the analyzer's `by_create_mode` groups for
`snapshot_create_ms`, `cold_boot_ms` and `pending_to_live_ms`. The
`create_allocated_bytes` field measures the jail memory file before
export. `mem_bytes` is its logical length. Neither measures bytes sent
to object storage. Older logs only contribute to the overall timings.

Look for `sparse_init` on the candidate. A `full_retry` includes the
failed attempt and a single Full capture while paused, after a definite
bad-request response or invalid output. A timeout or uncertain response
fails the capture. Review failed deployments separately since the analyzer
only includes completed traces. Disable the flag and restart the canary
vmmd if restores fail, retries recur or end-to-end timings regress.

### Check local drive publication

On a test node with a writable reflink-enabled XFS directory, check the
local drive's shared extents and benchmark publication with the same input
file presented as a stream and as a file. Check that the shared-block test
passes. A skip means this filesystem could not prove sharing.

```sh
TMPDIR=/srv/fc go test ./pkg/storage -run '^TestLocalSnapshotDrive' -v \
  -bench '^BenchmarkLocalSnapshotDrivePublication$' -benchtime=4x -count=2
```

### Check cold boot readiness

`initial_wake_ms` includes `cold_boot_ms`. During cold boot, `pre_ready_ms`
measures VM setup after image resolution and `wait_ready_ms` measures the
application gate, including any required image health check. These intervals
overlap the parent timings. The later interval from capture to live includes
publication and routing work. Older logs lack per-instance readiness times.

For a local check of gRPC reconnect behavior, run the same in-memory health
service with the default client and the startup client. The listener refuses
connections for the first 50 ms. The result measures time to SERVING and the
number of client Check calls, including calls rejected by the transport.

```sh
go test ./pkg/fcvm -run '^$' -bench '^BenchmarkGRPCReadinessDelayedListener$' -benchtime=5x
```

For release measurements, compare first deployment, unchanged redeployment
and a one-line edit on an isolated app with the same resources and probe.
Keep the node type, cache state and source revision with each result. Use
dedicated KVM hardware for latency acceptance.
