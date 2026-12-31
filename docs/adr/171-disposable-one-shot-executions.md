# ADR-171 · Disposable one-shot executions from sanitized runtime snapshots

- **Status:** accepted (amendment 1, 2026-12-10): preview on Hobby, Pro and Scale; amendment 2 (2026-12-11): node-local templates on any artifact backend; amendment 3 (2026-12-14): release evidence split across two vmmd builds; amendment 4 (2026-12-15): the preview is gated on the legacy-producer profile production runs; amendment 5 (2026-12-20): default-shape templates in every runtime; amendment 6 (2026-12-20): a Run records its start path; amendment 10 (2026-12-22): beta on Hobby, Pro and Scale, on nested-KVM evidence plus the production journey; amendment 14 (2026-12-27): small Runs start on a full CPU, off by default; amendment 15 (2026-12-29): a Run gets the disk it asked for
- **Date:** 2026-09-09
- **Decision:** Add a first-class `execution` resource for authenticated, caller-supplied Node.js or Python source. `POST /v1/executions` admits a closed request envelope (`runtime`, single-file `source`, JSON `input`, resource `limits`, and `network.mode=none`), persists encrypted execution intent, and returns a durable execution id. The caller may wait for a terminal response or poll `GET /v1/executions/{id}`; disconnecting does not extend or cancel the admitted deadline. `DELETE /v1/executions/{id}` requests cancellation. The public routes remain disabled until the restore-execute-destroy path and metal isolation suite land.
- **Language contract:** `node22` and `node24` source is an ES module whose default export is `async function main(input, context)`. `python312` and `python313` source defines `def main(input, context)` (an `async def` is also accepted). `input` may be any JSON value and the return value must be JSON-serializable. The initial contract has no dependency install, tenant secrets, environment injection, or multi-file bundle. Go and other compiled languages require the existing builder isolation boundary and are deferred.
- **Snapshot contract:** A runtime snapshot contains only the kernel, guest init, one-shot executor, interpreter, and read-only standard-library image. It is captured before any tenant source, input, identity, environment, or secret enters the VM. Its immutable catalog key includes architecture, kernel digest, guest-executor digest, runtime/base-image digest, memory shape, scratch-disk shape, and snapshot-format version. A missing or corrupt snapshot falls back to a cold boot of the same sanitized image; snapshots remain a cache, never truth.
- **Execution lifecycle:** `schedd` claims durable `queued` intents and is the only component that creates the associated instance row. It asks `vmmd` to restore or cold boot into a fresh jail, network namespace, cgroup, tap, and scratch drive. Source and input cross the authenticated host/guest boundary in a length-prefixed vsock request only after the restore resume hook has refreshed entropy and time. The guest invokes the entrypoint exactly once, streams bounded result/stdout/stderr frames, and exits. The VM is destroyed on success, language error, timeout, OOM, cancellation, protocol failure, or host restart; it is never parked, pooled, or snapshotted after tenant code runs.
- **Guest protocol (PR 6/7):** vmmd's execution stream uses guest AF_VSOCK port `1030`. Firecracker's Unix-vsock proxy is completed with `CONNECT 1030`, then both directions use an 8-byte big-endian frame header (`frame_type`, `body_length`) followed by exactly `body_length` bytes. The host sends one JSON request frame (`version`, execution id, runtime, source, JSON input, remaining timeout, output cap, and `network_mode=none`). The guest marker `/etc/faas/execution.json` selects a one-shot PID-1 branch that accepts exactly one stream, invokes the runtime adapter, emits bounded raw stdout/stderr frames and one terminal JSON result, then powers off on every path. The `guest/executor` adapters dispatch only Node 22/24 and Python 3.12/3.13, stage source/input in a per-request scratch directory, launch as uid 1000 with a fixed environment and private process group, and remove all scratch files before exit. A separate bounded error frame remains reserved for transport/protocol rejection. The shared package `pkg/executionproto` validates runtime/network/JSON/size invariants, enforces one exchange per connection, propagates cancellation by closing the stream, and accounts result plus both output streams against the same cap. `pkg/fcvm` exposes only a post-restore `DialExecution` seam, while `pkg/sched` owns authenticated payload opening and maps guest failures to fixed caller-safe messages. No source or input is logged by the protocol or adapter.
- **Resource boundary:** The deadline begins when apid admits the execution and includes queue and restore time; the guest receives only the remaining duration. A host timer is authoritative and kills the VMM at expiry. Memory and CPU are independently enforced with cgroup v2 (`memory.max`, `memory.events`, `cpu.max`); PID count is capped in host and guest; scratch capacity is a shaped disposable ext4 drive; result, stdout, and stderr share one byte cap enforced on both sides of vsock. Memory and disk use closed shapes because Firecracker restore requires a compatible machine/device configuration. All plan gates, defaults, and maxima live in `pkg/api/limits.go`.
- **Network boundary:** v1 is loopback-only. The disposable VM receives no tenant bridge route, platform DNS, service-discovery endpoint, metadata route, or public egress rules. Enabling any outbound connectivity requires a follow-up ADR and an explicit allowlist contract; it cannot be introduced by changing the meaning of `network.mode=none`.
- **Persistence and retention:** The durable state machine is `queued → restoring → running → {succeeded, failed, timed_out, out_of_memory, cancelled}` with terminal states immutable. Metadata, resolved limits, host-observed usage, and bounded output live in `executions`; source and input live as ciphertext in a separate payload row, are delivered only to the claimed execution, and are erased when the execution becomes terminal. A sweeper removes orphaned payloads and stale terminal output after the documented retention window. API responses never echo source or input, and platform logs record ids, shapes, and byte counts rather than payload content.
- **Durable-intent ownership:** Admission serializes on the owning account row before counting non-terminal executions and inserting metadata plus ciphertext in one transaction. `schedd` claims oldest-first with `FOR UPDATE SKIP LOCKED`; every lifecycle mutation is guarded by an opaque lease token. `restoring` is the pre-dispatch state, so an expired restore lease may safely requeue. `running` is the at-most-once dispatch fence, so an expired running lease becomes terminal and is never replayed. Cancelling `queued` work is immediately terminal; cancelling `restoring` or `running` work records `cancel_requested_at` and becomes terminal only after the scheduler acknowledges teardown. Terminalization and payload deletion share one transaction, with a sweeper repairing any orphaned terminal payload.
- **Why:** Gregale already has strong Firecracker isolation, snapshot restore, cgroups, jailer, and run-to-completion scheduling, but its snapshots currently include deployed application state and its invoke surface accepts data rather than source. Reusing a warm app VM would permit cross-execution state and would turn tenant code into a snapshot input. A sanitized runtime snapshot plus mandatory teardown closes those gaps while preserving the existing cold-boot correctness invariant.
- **Consequences:** This is a new workload class rather than an alias for `/invoke` or Jobs. Jobs continue to run stored images and functions continue to serve repeat requests from deployment snapshots. The implementation must add the durable store and sqlc queries, schedd claim/recovery loop, runtime-snapshot catalog, guest executor protocol, vmmd restore/cold-boot adapter, public handlers/client/OpenAPI surface, metrics, leakcheck, and metal tests before the capability can be advertised. Billing and retention values need product-model approval before the ADR can move to accepted.
- **Rejected alternatives:** Evaluating source inside `apid` or a long-lived worker has no microVM boundary. Reusing a deployed function snapshot captures tenant code and state. Restoring one VM for multiple callers violates disposal and cross-tenant isolation. Encoding source into an existing invocation payload hides a different lifecycle behind `/invoke`. Treating source as a Job image forces callers through a build/publish workflow and cold boot, so it does not satisfy snapshot-restored one-shot execution.

## Amendment 1 (2026-12-10): accepted for preview — billing, retention, templates and launch evidence

The owner decided the open product values and the launch gate on 2026-12-10.

**Billing: like jobs and apps.** A code run bills its allocated memory plus
the platform's 8 MB per running second, the same rate as app instances and
job tasks (spec §4.7): `(memory_mb + 8) × ceil(wall_time_ms / 1000)` MB-seconds,
where `wall_time_ms` runs from the start of restore or cold boot to teardown.
Queue time is not billed; a run cancelled or expired while `queued` costs
nothing. Every terminal outcome that reached a VM (succeeded, failed,
timed_out, out_of_memory, cancelled while running) bills the time it used.
The usage counts toward the plan's included GB-hours and the $0.05/GB-h
overage like any other workload; it is not a new price, so the financial model
is unchanged. Sampled peak RSS stays telemetry. The append-only
`execution_usage_ledger` is the billing source; it gains the allocated
`memory_mb` so the bill does not depend on the payload-bearing `executions`
row. Free stays not entitled (`ExecutionConcurrentPerAccount[Free] = 0`).
(ADR-20261224120000 gives Free one plain run behind a switch that starts off.)

**Retention.** Source and input are erased at terminalization (unchanged).
The terminal result, stdout and stderr are kept for the plan's log archive
window (`LogArchiveRetentionDaysMax`: Free 1, Hobby 7, Pro 30, Scale 90 days),
the same window as job logs, then cleared by a sweeper; the execution's
metadata, status and usage stay. The usage ledger is billing data and follows
billing retention, not this window.

**Runtime snapshot templates are in v1.** Launch enables schedd's
pristine template capture (`FAAS_EXECUTION_TEMPLATE_CAPTURE`) for the closed
`FAAS_EXECUTION_TEMPLATE_SHAPES`, so runs restore from a sanitized template
instead of cold booting. Cold boot remains the fallback and the correctness
path (ADR-005): a missing, stale or CPU-incompatible template never blocks a
run.

**Launch evidence: functional evidence on nested KVM is accepted for the
preview.** No non-production bare-metal host exists. The run-lifecycle cohorts
passed on the nested-KVM AWS test host on 2026-12-10 (baseline, native-recovery
26/27 with the one stale assertion fixed, template-clones 9/9 plus warm/OOM
7/7 after the delta-drive fix #8697;
[evidence](../ops/evidence/20261210-run-lifecycle-functional/README.md)).
For the preview launch only, `vmmd run-release preflight` accepts a reviewed
native-recovery summary with `bare_metal_host=false` when the reviewed plan
names that exception (`evidence_policy: "preview-virtualized"`) and the
capability is `preview`; the check result records the exception. Beta or GA
requires bare-metal evidence (`bare_metal_host=true`) from a production-class
host, for example a drained compute node. (Amendment 10 replaces this for the
code-runs beta; it still holds for GA.)

What nested KVM does not prove, and is therefore a known preview risk: timing
and restore latency on production CPUs, CPU-template compatibility across the
production fleet, userfaultfd and page-fault behaviour of the host kernel
without a hypervisor underneath, and cgroup/OOM accounting under real
memory pressure. Production compute nodes are bare metal, run Firecracker
1.17.0 (the version the evidence used), and keep cold boot as the fallback.

**Release artifacts come from the base catalog.** imaged already stages every
runner base (`base/runner-<runtime>-<arch>.ext4`, with the release's guest
init written in) and records its bytes and guest-init digests in
`base_image_producer_current`. With `FAAS_EXECUTION_KERNEL_DIGEST` set (the
manifest's `release.kernel_digest`), schedd resolves a standard-profile code
run from that row: base key and digest, guest-init digest as the executor
identity, the version kernel key jobs use (execution wake boots the node's own
kernel) and the marker layer `layers/run-<runtime>.ext4`, which imaged
publishes once and never replaces (a captured template restores with that exact
drive attached). A per-runtime `FAAS_EXECUTION_<RUNTIME>_*` pin still wins, and
non-standard profiles stay pinned. Template specs resolve on every capture tick,
so a release that restages a base moves templates to the new identity.

**Templates on remote artifact storage:** see amendment 2.

**Rollout.** (1) billing: ledger `memory_mb`, meterd rolls execution usage into
plan usage; (2) retention sweeper; (3) release plumbing: catalog resolution in
schedd, marker layers in imaged, Ansible `faas_code_runs_enabled` (compute
schedd dispatch + kernel digest, imaged marker layers, control-plane apid
gate) and optional `faas_execution_template_account_id`/`_shapes`; (4) the
preview evidence policy in `pkg/runrelease`; (5) turn on
`faas_code_runs_enabled` with a template account and shapes, then
`TestDisposableCodeRuns` on production replaces its known failure.

## Amendment 2 (2026-12-11): node-local templates on any artifact backend

The owner asked for snapshot templates before launch. Production stores
artifacts in S3 and runs two compute nodes; schedd and vmmd refused template
capture on a remote backend, and the catalog row (ADR 20261113180000) named no
node while its four objects live only in the capturing node's private native
tree. A second node could neither verify nor restore such a row.

**Decision.** Templates stay node-local and the catalog says so.

1. `runtime_snapshots.node_id` (expand, empty default) scopes a row to the
   node whose `native_runtime_snapshot_root` holds it, and the catalog key
   gains a `/node-<id>` segment, so the unique key and insert-only publication
   are unchanged. Each compute node's schedd captures its own templates; its
   claim resolver looks up its own node first, then an unscoped row (the
   original single local-backend node). A row whose objects are elsewhere
   fails the read-only verifier and cold boots, as before.
2. The legacy producer (no native process recovery, production today) writes
   all four objects through the scoped adapter into the private tree and
   never touches the shared backend, so the remote-backend refusal is lifted
   for it. The native producer would publish runtime captures to a remote
   backend, which a node-scoped row cannot describe, so it stays refused there.
   vmmd gains `FAAS_VMMD_NATIVE_RUNTIME_SNAPSHOT_ROOT` (Ansible sets
   `/srv/fc/native-snap`, already `root:faas 2750` on every compute node).
3. Restores read the private tree first (unchanged `snapshotStore`), so a
   template restore never fetches from S3. Nothing leaves the node.
4. **Release retention.** Every release that restages a runner base or guest
   init changes template identities. On each capture tick, once a shape's
   current identity is ready, schedd retires that node's other ready rows for
   the shape, and any row whose shape is no longer configured. imaged's
   catalog-aware collector protects ready rows and rows retired within
   `api.ExecutionTemplateRetiredGrace` (one hour, longer than any run), and
   reclaims older retired rows' objects through vmmd's private-object
   retirement RPC. Rows stay as audit history. This is the release-retention
   policy ADR 20261113180000 §6 left open.

Disk cost per node is the configured shapes' captures (memory file, vm state,
frozen drive) for the current release plus at most one superseded set for an
hour. Cold boot remains the fallback for every miss.

## Amendment 3 (2026-12-14): release evidence split across two vmmd builds

`vmmd run-release preflight` requires the summary to pin the exact release
vmmd and to show every required scenario. Six of them (the five capture
crashes and `schedd_crash_during_capture`) stop a capture at a checkpoint that
exists only in a `metal`-tagged vmmd
(`pkg/fcvm/execution_template_checkpoint_metal.go`). The released vmmd is
built without it and must stay that way, so no single run can satisfy both
rules.

**Decision (owner, 2026-12-14): split evidence.**

1. With `FAAS_RUN_LIFECYCLE_RELEASE_DIR` the Run lifecycle cohort runs on the
   release's own vmmd, jail helper, guest init, kernel and runner base (bytes
   compared, never rebuilt). The checkpoint scenarios skip there, and only
   they may skip.
2. The same cohort then runs `TestSourceNativeRecoveryMetal` in full on a
   `metal`-tagged vmmd built from the same source commit
   (`fault-injection.jsonl`, exit `fault_injection`). Its vmmd hash is recorded.
3. The summary carries a `fault_injection` section: that vmmd hash, its
   passed tests and its own ledger, device receipts and leakchecks. The
   release section counts only the release-binary runs.
4. preflight accepts a checkpoint scenario only from the fault-injection
   section, and every other scenario only from the release section. The
   fault-injection vmmd must differ from the candidate, and both passes need
   one usage entry per run, no retained payload and no template-account runs.

The crash-recovery code under test is the same in both builds; only the
checkpoint hooks differ. Evidence still does not set
`runtime_release_eligibility`.

## Amendment 4 (2026-12-15): the preview gate follows the profile production runs

A read-only rehearsal of `vmmd run-release prepare` and `preflight` on a
production compute node (bhs-2, rc.406) passed the host, reader, artifact
and evidence-policy checks but could not pass the configuration checks.
`run-release` accepts only the native process-recovery profile: native
recovery, launch-owner records and runtime capture on, running-VM adoption
off, `prepared_networks = 0`. Production compute runs native recovery off,
adopts running VMs across vmmd restarts and keeps four prepared networks.
vmmd refuses adoption together with native recovery, and the native template
producer refuses a remote artifact backend, which production uses (S3). Code
runs on production therefore use the legacy template producer of
amendment 2, which `run-release` does not describe.

**Decision (owner, 2026-12-15).** The code-runs preview is gated on the
profile production runs:

1. **Evidence.** The `template-clones` Run lifecycle cohort, which also runs
   the warm-restore/OOM matrix, in release mode (amendment 3) from the
   release's source commit and against that release's vmmd, jail helper,
   guest init, kernel, runner base, Firecracker and jailer. It must exit 0
   with every scenario passing and clean leakchecks, and its
   `artifacts.sha256` must contain the hash of every one of those release
   files as installed on the target nodes. That cohort runs vmmd with native
   recovery off, the producer production uses. It also cold boots one Run in
   each offered runtime (node22, node24, python312, python313) on that
   runtime's own release base, because templates cover node24 only and the
   other runtimes always cold boot.
2. **Production.** `faas_code_runs_enabled` with the template account and
   shapes, then `TestDisposableCodeRuns` on production.

`vmmd run-release preflight` and the native-recovery summary (amendments 1
and 3) remain the gate for turning on native process recovery on compute
nodes, which needs its own change: dropping running-VM adoption, zero
prepared networks, the native roots, and remote-backend support in the native
template producer. Amendment 1's step (4) applies to that profile only.

## Amendment 5 (2026-12-20): default-shape templates in every runtime

A template serves a Run only when runtime, memory and ephemeral disk all
match. Production started with one shape, node24 at 512 MB / 512 MB, so no
Run at the default shape (`api.ExecutionMemoryDefaultMB` 128,
`api.ExecutionEphemeralDiskDefaultMB` 64) restored from a template in any
runtime: every default Run cold booted. On production a node24 template cut
the time from admission to result from about 2.9 s to 1.6 s (p50, 512 MB,
250 millicores, 2026-12-19).

**Decision (owner, 2026-12-20).** Compute nodes capture the default shape for
node22, node24, python312 and python313, beside the node24 512 MB shape.
This replaces amendment 4's "templates cover node24 only".

1. **Evidence.** `TestSourceDefaultShapeTemplatesMetal` joins the release-mode
   `template-clones` cohort: it captures the default shape in every runtime on
   that runtime's own release base, checks each catalog row is sanitized,
   payload-free and node-local, and restores two default Runs from each. The
   cohort verdict requires all of its scenarios whenever it requires the
   per-runtime cold boots.
2. **Cost.** Four more node-local templates per compute node, one 128 MB
   memory file each. Cold boot stays the fallback (ADR-005).
3. **Not covered.** A template is captured before any interpreter starts, so
   it does not shorten interpreter startup, which is billed wall time
   (python312 about 340 ms at 1000 millicores). Other shapes still cold boot.

## Amendment 6 (2026-12-20): a Run records its start path

Whether a Run restored from a template or cold booted was visible only in
schedd's `schedd_execution_restore_seconds{path}` histogram. The journey
suite is black-box, so it passed either way: amendment 5 found that no
default Run had ever restored from a template, and no test had noticed.

**Decision (owner, 2026-12-20).** The Run receipt says how its VM started.

1. **Field.** `ExecutionResponse.start_path` is `template` or `cold_boot`
   (`api.ExecutionStartPath`), absent until the Run is running and on Runs
   that never started. It is the same value the histogram's `path` label
   counts: the claim resolver attached a template snapshot, or none.
   (2026-12-26: a template vmmd did not use counts as `cold_boot`.)
2. **Storage.** `executions.start_path` (nullable, CHECK), written by schedd
   in the same compare-and-set that marks the Run running
   (`MarkExecutionRunningVia`). Rows started by an older schedd stay null, and
   an older apid ignores the column.
3. **Not a promise.** A template only starts a Run sooner; cold boot stays the
   fallback (ADR-005) and any Run may take it. The field explains start time
   and carries no billing meaning.
4. **Journey.** `TestDisposableCodeRuns` requires a default-shape Run in each
   runtime to report `template`, retrying while a node captures its template,
   and skips the check on a target that predates the field.

## Amendment 7 (2026-12-21): a node's templates follow the base its vmmd boots

schedd keyed template identity, for capture and for every Run's claim, by
the runtime base's fleet-wide current producer
(`base_image_producer_current`). That row names whichever node's imaged
published or reused the base last. Each node's vmmd boots the base its own
release pins (`FAAS_DEPLOY_BASE_REF_<RUNTIME>`, ADR-20261026181418), and the
base embeds that release's guest-init. On production on 2026-12-21, with
bhs-2 on rc.416 and bhs-3 on rc.415, the row named one node's node24 base:
every minute the other node's capture failed vmmd's backing check
(`snapshot backing images changed`), and its default Runs cold booted. The
failing node swapped whenever the other imaged restarted. A phased rollout
leaves the fleet mixed for hours.

**Decision (owner, 2026-12-21).** A node's templates and claims use the base
that node's vmmd boots.

1. **RPC.** vmmd's `DescribeExecutionBase(base_key)` (schedd-only) adopts the
   configured base generation as a code-run boot does, and returns the content
   digest of the base file it attaches and the guest-init digest from the
   base's digest sidecar.
2. **schedd.** The standard-profile artifact catalog asks its own node's vmmd
   and uses that answer for `BaseImageDigest` and `GuestExecutorDigest`; the
   base, layer and kernel keys still come from the catalog. Answers, failures
   included, are cached for 30 s, and one call waits at most 5 s.
3. **Fallback.** When vmmd cannot answer (a release before this amendment, a
   base not adopted yet, a malformed reply), the current producer's identity
   stands, as before: capture may fail the backing check and Runs cold boot.
   A Run never fails because its node could not name its base.
4. **Unchanged.** vmmd's backing check at capture and restore still guards
   every template (ADR-510); this changes only which identity schedd asks for.
   Environment and non-standard-profile Runs keep their own pins.

## Amendment 8 (2026-12-22): node concurrency, billing interrupted runs, unavailable profiles

An end-to-end test of production (rc.416, 2026-12-21) found three gaps that
the journeys did not cover:

- Each compute node ran one code run at a time: schedd's worker pool defaults
  to 1 and nothing set it. Two nodes gave every customer together two slots,
  while Scale is offered 20 concurrent runs. Six 3 s runs submitted together
  queued for 0.2, 3.5 and 6.8 s, and runs with a 4 s timeout expired queued.
- Timed-out runs and runs cancelled while running recorded 0 ms, so they were
  not billed, against amendment 1. The guest reports usage only when it ends
  by itself.
- `GET /v1/executions/capabilities` offered `python-data-v1`, but no node
  stages its base, so every such run failed with `restore_failed`.

**Decision.**

1. **Concurrency.** `faas_code_runs_concurrency` (default 16) sets each
   node's workers, 32 across two nodes. Idle workers take turns polling the
   queue, so the pool size does not multiply the database's idle query rate.
2. **Admission.** A run reserves its memory plus the VM overhead, its vCPUs
   and its CPU quota in the node ledger (`KindExecution`) from before restore
   until teardown, so invariant 2 covers code runs. They have no `instances`
   row, so measured admission (ADR-909) charges the full reservation. A run
   whose node has no memory free waits for it until its deadline.
3. **Billing.** A run ended by its deadline or a cancellation bills from its
   start until the deadline, the cancellation request or its last lease,
   whichever came first. The time between a cancellation request and teardown
   is not billed. A run whose scheduler died (`lease_expired`) bills nothing.
4. **Profile.** `python-data-v1` is offered and admitted only with
   `FAAS_EXECUTION_PYTHON_DATA_V1_ENABLED=1` on apid. Requests for it, for the
   extended class and for custom environments answer 501 `not_implemented`
   while each is off, instead of failing later or reporting full capacity.

## Amendment 9 (2026-12-22): runs report CPU time and peak memory

Every production run recorded `cpu_time_ms` and `peak_memory_mb` as 0. The
fields existed from the guest protocol to the ledger, but the guest executor
filled only the wall time.

**Decision.** The guest executor reports both from the interpreter's `wait4`
resource usage, for every outcome the guest reports: success, program failure,
output limit and out of memory. CPU time sums the interpreter and the
subprocesses it waited for; peak memory is the largest single process.

- They are measurements, not billing inputs. Runs still bill plan memory plus
  overhead for each running second (amendment 1). `usage_minutes.cpu_usec` for
  runs, a measurement on every workload, becomes nonzero.
- A run ended by its deadline or a cancellation has no guest result, so both
  stay 0.
- Linux carries the launching process's peak over `exec`, so guest-init's own
  peak is the least a run can report. A cgroup per run would remove that floor
  and also count subprocesses left running, but `memory.peak` includes page
  cache and the setup would add to every start.

## Amendment 10 (2026-12-22): code runs reach beta; extensions stay preview

**Decision.** `disposable-runs` becomes beta on Hobby, Pro and Scale and covers
only what production serves: `/v1/executions`, artifact grants, `gregale run`
and `gregale runs`. A new child capability, `run-extensions`, stays preview
and owns what production keeps off: v2 admission (stored files, JSON Schema
contracts, the five-minute class), dependency environments, versioned tasks,
pipelines, run controls and history, and durable output delivery. Beta releases
every route a capability owns to every entitled account, so without the split
it would have advertised features that only answer errors.

`docs/executions.md` is published. The extensions move to the unpublished
`docs/run-extensions.md` and operator notes to `docs/ops/executions-operator-notes.md`.

**Beta evidence (owner, 2026-12-22).** Amendment 1 required a bare-metal cohort
for beta. The owner replaced that requirement, for this beta only, with:

1. The `template-clones` cohort on the nested-KVM AWS test host, on source that
   contains #9101, #9122 and #9138. Passed on 2026-12-22
   ([evidence](../ops/evidence/20261222-run-template-clones-beta/README.md)).
2. `TestDisposableCodeRuns` passing 15/15 on production, on a release that
   contains those three changes. **Open.** On rc.417, which lacks #9138, it
   passed 14/15. The owner merged the beta before this run: the first full
   release after the merge carries both #9138 and the beta, and the journey is
   checked on that release. If it does not pass, `disposable-runs` goes back to
   preview until it does.

Why: the acceptance runner refuses to start while any Gregale service or
Firecracker process runs, so a bare-metal cohort means stopping a production
node's services or renting a server. Production nodes are bare metal, so the
journey runs the same path on the target hardware.

**Accepted risk.** The journey is black-box. The cohort's internal checks
(leakchecks, clone isolation, warm restore and OOM accounting) have run only
under nested KVM, so the risks amendment 1 lists for the preview carry over to
the beta. Cold boot stays the fallback.

**Unchanged.** GA still requires `bare_metal_host=true`. Amendment 4's
release-mode cohort still applies to the release that carries this change.
`vmmd run-release preflight` still accepts `preview-virtualized` only for a
preview; it gates native process recovery, which production keeps off.

## Amendment 11 (2026-12-23): dependency profiles resolve from the catalog

ADR-383 had an operator hand-set eight artifact fields for `python-data-v1`
and publish its marker layer by hand, so no release carried the profile and
production never offered it.

**Decision.**

1. imaged publishes `layers/run-python-data-v1.ext4`, with the profile's
   marker, on a node that stages the profile's base.
2. schedd resolves a dependency profile from its own base's producer record,
   as amendment 1 does for the plain runtimes. A missing base makes the profile
   unavailable; the plain `python313` base never stands in for it. An explicit
   `FAAS_EXECUTION_PYTHON313_PYTHON_DATA_V1_*` pin still wins.
3. The deploy roles carry one switch each for the data profile, stored files,
   the five-minute class and dependency environments. All default off, and the
   role refuses combinations apid would not serve.
4. A data run that sets no limits gets 15 s (10 s on Hobby, its maximum) and a full CPU. Importing NumPy and
   pandas used about 2 s of CPU in the VM cohort, which on the standard
   defaults (5 s, a quarter CPU) would end every such run in the import.

**Unchanged.** ADR-383's gates before production: native residency, latency
and peak memory measurements, `make test-metal` and `make leakcheck`. The
extensions stay preview.

## Amendment 12 (2026-12-24): data templates restore with NumPy and pandas loaded

A `python-data-v1` template was captured before any Python process existed, so
every restored Run still spent about 1.7 s of CPU importing NumPy and pandas.

**Decision.**

1. A data guest starts its one interpreter and imports the profile before its
   Run arrives. The interpreter then waits on a pipe and runs exactly one Run
   through the unchanged wrapper. vmmd captures the template once the guest
   reports `execution-warm`. No customer byte exists in the guest at that point.
2. Before it reads any customer code, the interpreter reseeds what the imports
   had seeded: `random`, NumPy's global generator and `tempfile`'s names
   (invariant 5). `os.urandom`, `secrets`, `uuid4` and
   `numpy.random.default_rng` read the kernel pool, which the resume hook
   already reseeds.
3. Warming is an optimisation. A cold boot does not wait for it to report
   ready. A guest whose import fails reports `execution-import-failed` first
   and starts a fresh interpreter for the Run; vmmd logs it. A guest that never reports `execution-warm` (a base staged by an older
   release) is captured after 30 s without it.
4. CPU spent before the Run arrived is not reported as the Run's.
5. A warm interpreter leaves without tearing its libraries down. In a restored
   guest each page of them is read back from the template when first touched,
   and teardown touches all of them: 0.6 s of a 0.8 s Run. It still waits for
   the program's threads, runs its exit handlers, writes out the
   regular files left open, finalizes what the program's own module holds and
   flushes its output. It does not run `__del__` on other objects that are
   alive at the end, which Python does not promise either. A program that raises or calls `sys.exit` exits as
   usual.

On the AWS test host a small Run restored from a template now takes 0.2–0.4 s
instead of 1.9–2.7 s
([evidence](../ops/evidence/20261224-run-data-warm-template/README.md)).

**Accepted sharing.** Runs restored from one template also share what Python
fixes at start: the string-hash secret, the address layout and the stack
canary. A customer who learns them from their own Run knows them for other
Runs of that template. They protect a process against its own input, not one
customer from another; the VM boundary does that. Code that must resist
hash-flooding from untrusted input should not rely on this profile's secret.

**Unchanged.** The plain runtimes import nothing and are captured as before.
The profile stays off by default, and ADR-383's gates before production still
apply.

## Amendment 13 (2026-12-26): a claim reuses a recent template check

schedd hashed the whole template (memory file, machine state and frozen drive)
before every restored Run. The Run waited for it, and the time showed in no
metric.

**Decision.**

1. The template loop still reads every template in full each minute. schedd
   remembers which file versions passed: inode, size and modification time of
   all four objects, with the catalog digest.
2. A claim reuses that check for up to five minutes while all four files are
   still those versions. A changed, replaced or missing file, another digest or
   an older check is read in full, as before, and a mismatch still cold boots.
3. A full read that fails forgets the check, so damage the loop finds stops the
   next claim. Damage that leaves the file's size and time alone, such as a bad
   disk block, can now reach Runs until the loop's next pass, about a minute.
   A schedd that captures no templates has no loop; there the limit is the five
   minutes.
4. Only objects opened as plain local files are remembered. Any other backend
   is hashed on every claim.
5. `schedd_execution_phase_duration_seconds` gains the phase `resolve`: the
   time from the claim to the restore request.

**Unchanged.** vmmd still checks the kernel and base a template was captured
with on every restore (ADR-510). A template is written once under its own key,
in a tree only vmmd writes.

## Amendment 14 (2026-12-27): a small Run starts on a full CPU

The default Run has a quarter of a CPU. Its first moments (reading the restored
memory, starting the interpreter, running a short script) are all CPU work, so
the quota stretched a Run that needs 0.2 s of CPU to over a second. Apps already
get a start-up boost; Runs did not, because the boost ended at an app's
readiness check and a Run has none.

**Decision.**

1. A Run below one CPU may use one full CPU while its VM starts and for one
   second after (`ExecutionStartupCPUBoost` in `pkg/api/limits.go`): from the
   end of a restore, or from the start of a cold VM, whose guest boots in that
   time. vmmd then puts the Run's own quota back, and kills the VM if it cannot.
2. schedd decides and asks for it (`startup_cpu_boost` on `RestoreExecution`),
   and books the extra CPU in the node ledger for 5 s. The ledger's CPU count
   steers placement and refuses nothing, as for apps.
3. Off by default: `faas_code_runs_startup_cpu_boost` on compute nodes
   (`FAAS_EXECUTION_STARTUP_CPU_BOOST` on schedd). A vmmd without the field
   ignores it.
4. Only disposable Runs get it. Sandbox sessions, agent runs, data repair and
   template captures keep their quotas.

**Billing is unchanged**: memory times running seconds, with no CPU charge. A
short Run can finish within one billed second instead of two, which lowers its
price.

**Evidence.** AWS nested-KVM test box, 2026-12-27: a one-line node24 Run, 256 MB,
ten runs per row, median admission to finish. The box was shared, so compare the
rows, not the absolute times.

| Run | No boost | 1 s | 1.5 s | 2 s | Full-CPU Run |
|---|---|---|---|---|---|
| 250 millicores, restored | 2,323 ms | 1,228 ms | - | - | 1,273 ms |
| 250 millicores, cold boot | 3,546 ms | 1,767 ms | 1,894 ms | 1,799 ms | 1,895 ms |

CPU time stayed at about 0.2 s in every row, and the restored Run went from two
billed seconds to one. `TestSourceNetworkAllowlistMetal` watches `cpu.max` on
the host and shows a Run going back to its quarter while its code still runs,
restored and cold; the leak check was clean. The merged code with the final
one-second boost passed the same test and leak check on 2026-12-28, and the
production switch followed.

## Amendment 15 (2026-12-29): a Run gets the disk it asked for

The first production test of stored files found that every Run had about 10 MB
of writable disk, whatever `ephemeral_disk_mb` said. drive1 is a copy of the
runtime's marker layer, which imaged builds just large enough for the marker,
and nothing made it larger. A 15 MB input failed as
`execution_transport_failed` and a 20 MB output as `guest_error`. The VM tests
missed it because their own marker layer was 64 MB.

**Decision.**

1. schedd sends the admitted size (`ephemeral_disk_mb` on `RestoreExecution`)
   and vmmd extends the Run's copy of drive1 to it, sparsely, before the VM
   starts, as for sandboxes and agent runs. `ExecutionDiskOverheadMB` (24) comes
   on top, because ext4 keeps up to 16 MB of a 2 GB drive for itself.
2. guest-init grows the filesystem at boot. A template is captured at its
   shape's size and holds the grown filesystem, so a restored Run does nothing
   extra.
3. A template captured with a smaller drive is refused and the Run cold boots:
   its guest would not see the added space. A new guest-init changes the
   template's identity, so new templates follow the base; until a node has them
   its Runs start cold.
4. Extending a drive keeps the node's free-disk floor
   (`sandbox_node_min_free_disk_gb`), and vmmd adds the full disk of every live
   Run to that floor, because a sparse drive does not show what its Run may
   still write. The sum also applies to sandboxes and agent runs starting on the
   node. A Run refused by the floor waits for room until its deadline, as it does
   for node memory.
5. A Run that fills its disk fails with `disk_full` and is told to ask for a
   larger `ephemeral_disk_mb`: when its files do not fit, or when the program
   fails with under 64 KB left. A missing or invalid output file stays
   `artifact_invalid`. The guest still reads every input frame, because the host
   reads the result only after it has sent them all.
6. A template is not published when its guest could not grow the disk; the next
   template tick captures again.

The marker layer stays as it is: a published layer is never replaced, and
extending the copy costs only the blocks a Run writes. The number of files does
not grow in step with the size: ext4 adds about 2,500 inodes per 128 MB.

**Release skew.** A vmmd without the field, or a guest-init from before this
amendment, leaves the 10 MB as before. A host from before `disk_full` reports
`guest_error`. A schedd from before it refuses the larger template drive, so
schedd is released first, as always. Between the vmmd and the base release, Runs
start cold. A dependency environment carries the guest-init it was built with, so
one built before this amendment keeps the 10 MB until it is created again;
production had none on 2026-12-30.

## Amendment 16 (2026-12-29): a planned vmmd restart lets runs finish

A stopping vmmd gave open calls two seconds and hands only app VMs to its
successor, so a planned restart cut every longer Run. On 2026-12-29 one on
production lost its name lookup that way: the node's DNS server asks vmmd who
owns a query, vmmd had closed its listener, and the Run was reported as
`guest_error`, a failure of the customer's code.

**Decision.**

1. After it sets the planned-restart notice, a stopping vmmd serves until its
   Runs have ended, for at most the longest standard Run plus 5 s
   (`ExecutionDrainWait`, 35 s). A restored VM counts before its code arrives.
   Meanwhile it takes only a Run whose deadline falls within that wait, and none
   afterwards: it answers `Unavailable` before it starts a VM.
2. Sandbox sessions are served through that wait. One a successor can adopt is
   handed off only after it, as a handed-off session serves nobody until the
   successor does. One that cannot be adopted is asked to leave at the start, so
   its capture runs beside the wait. Together they stay within the 75 s the
   evacuation had, inside systemd's 90 s, and the notice is renewed until the end.
3. schedd claims no Run for a node while its notice is active and another active
   node has none; that node takes the queued Runs. A lone node keeps claiming,
   because a Run's deadline also passes in the queue.
4. A restore refused because vmmd is stopping or down is repeated while the
   notice is active. No customer code has reached the VM by then. A Run whose
   code started is still never replayed.

A crash sets no notice and still ends its Runs. A Run of the extended class
(five minutes, off) can outlast the wait. On a lone node a Run submitted during
the restart can still run out of time. During a rollout from an older release
either half may be missing: an old vmmd stops after two seconds as before, and
an old schedd does not repeat a refused restore, so that Run fails with
`restore_failed`, where it was cut before.
