# Operating code runs

Operator notes for [disposable runs](../executions.md) (ADR-171) and their
[preview extensions](../run-extensions.md).

## Gates

The control-plane and scheduler gates are explicit. Set
`FAAS_EXECUTION_API_ENABLED=1` on apid and `FAAS_EXECUTION_DISPATCH=1` on
schedd only after the host's restore/execute/destroy isolation checks pass.
When dispatch is enabled, schedd uses one worker by default (Ansible sets 16). Set
`FAAS_SCHEDD_EXECUTION_DISPATCH_CONCURRENCY` to a value from 1 to 32 to raise
the bounded worker pool; each account's plan concurrency limit still applies,
and the scheduler rotates claims across accounts so one busy tenant cannot
monopolize the pool.

Exports require guest protocol v2 and rebuilt guest images/runtime snapshots.
Legacy runs retain v1. Older nodes reject export requests; a missing export is
never silently accepted as success. Native KVM isolation and leak checks must
pass before enabling this release's export path.

## Idempotent admission

Operators must apply the additive migration and upgrade every source-admitting
apid replica before relying on atomic replay. Replicas must share the same
host HMAC key; a rotation that removes the original key fails retries closed
until that key is restored or the binding expires. See the
[admission ADR](../adr/20261113010000-atomic-source-run-admission.md) for cutover and
rollback requirements.

## The Free plan

`faas_code_runs_free` (`FAAS_EXECUTION_FREE_PLAN_ENABLED` on apid) opens plain
runs to Free accounts: one unfinished run, 10 s, 256 MB, 200 runs in any 24
hours (ADR-20261224120000). It is off by default. Deploy schedd first, because schedd keeps Free runs behind
paid ones and to 8 live runs across the fleet. Turning it off refuses Free at
once; admitted runs finish.

## A full CPU at the start of small runs

`faas_code_runs_startup_cpu_boost` (`FAAS_EXECUTION_STARTUP_CPU_BOOST` on schedd,
compute nodes) lets runs below one CPU use one full CPU while they start and
shortly after (ADR-171 amendment 14). It is off by default. Release vmmd first;
an older one ignores the request. vmmd logs `startup CPU boost tail complete`
with the run's id when it puts the run's own quota back. Runs that end sooner log
nothing.

## Runs that reach named hosts

`faas_code_runs_network_allowlist` (`FAAS_EXECUTION_NETWORK_ALLOWLIST_ENABLED`
on apid) admits `network.mode: allowlist` on paid plans (ADR-20261224160000). It
is off by default. Before turning it on:

- release vmmd, schedd and gatewayd-internal on every node. An older
  gatewayd-internal forwards lookups of refused names, and nothing reports it;
- each compute node needs the egress route `web` sandboxes use: an egress
  gateway, or `egress.sandbox_node_egress` in the manifest.

These runs cold boot unless `faas_execution_networked_template_shapes`
(compute nodes) captures their shape with a network device. It takes the same
entries as `faas_execution_template_shapes`, is empty by default, and costs one
more memory file of the shape's size per entry and node. Set it only after every
node's schedd and vmmd run a release that has it. A shape removed and added back
within one release stays cold until the next release changes the runtime.

For an abuse report, search vmmd's log for
`execution egress`: one line per run with the account and the domains it was
granted or refused. Turning the switch off refuses new requests at once.

## Stored files and contracts

Operators apply the additive migrations and upgrade schedd, vmmd, guest images,
apid and the public/internal API proxies before setting
`FAAS_EXECUTION_V2_ENABLED=1` on apid. This separate
writer gate defaults off. Disable it before rollback, drain queued extended
Runs and retain compatible file readers, keys, storage and GC until all retained
files expire or are deleted. `extended_admissions` in Runs capabilities reports
the new admission gate. The feature remains preview: only accounts that a rule
on the `run-extensions` platform flag names can reach its routes, and Runs
capabilities offers it to those accounts only.

apid and every compute node need the same object store: apid writes input files
that vmmd reads, and vmmd writes output files that apid serves. Keep
`FAAS_STORAGE_ACCESS=secretd` off on the nodes while files are on;
`pkg/storagegrant` does not know the `execution-files/` keys yet and refuses
them.

## Dependency profiles

Operators must publish and validate the profile image and matching guest
artifacts before use. On imaged, set `FAAS_EXECUTION_PYTHON_DATA_V1_BASE_REF`
to the concrete linux/amd64 OCI manifest reference (`...@sha256:...`). It
opts into the existing verified staging path under
`base/runner-python-data-v1-amd64.ext4`; omission stages no data base. With
`FAAS_EXECUTION_MARKER_LAYERS=1`, imaged also publishes
`layers/run-python-data-v1.ext4`, the execution layer with the profile marker.
schedd then resolves the profile from that base's producer record, as it does
for the plain runtimes; nothing else needs setting.

With Ansible, turn it on in two converges:

1. `faas_code_runs_python_data_image` in `group_vars/compute_nodes/code_runs.yml`
   (the linux/amd64 child manifest). Wait until every compute node logs
   `imaged: run profile ready` on the serving release: the base, the layer and
   a clean scan are then in place. Until then imaged retries in the background
   and keeps preparing customer images.
2. `faas_code_runs_python_data: true` in
   `group_vars/control_plane/code_runs.yml`. Add a `python-data-v1` template
   shape only after step 1.

A data template is captured with NumPy and pandas already imported (ADR-171
amendment 12). vmmd logs `execution template captured without its profile
imported` when the import failed or did not finish within 30 s (`err` says
which); Runs still work, but
each one imports the libraries itself.

No release moves this digest. The nightly CVE monitor scans it as
`execution-python-data-v1-pinned`; when it reports a fixable CRITICAL, pin the
current image within 72 h, or vmmd refuses data runs.

An operator can still pin the profile by hand. Any one of the eight fields
below switches the profile to the pinned path, which needs all of them, from
`FAAS_EXECUTION_PYTHON313_PYTHON_DATA_V1_`: `ARCH`, `KERNEL_DIGEST`,
`EXECUTOR_DIGEST`, `BASE_DIGEST`, `KERNEL_KEY`, `BASE_KEY`, `LAYER_KEY`, and
`FC_VERSION`. Digests are lowercase SHA-256 hex without the `sha256:` prefix.
Then set `FAAS_EXECUTION_PYTHON_DATA_V1_ENABLED=1` on apid: until then
`GET /v1/executions/capabilities` omits the profile and requests for it answer
501 `not_implemented`.
This namespace never falls back to plain `FAAS_EXECUTION_PYTHON313_*` values.
Dependency profiles require guest protocol v3 and native KVM/leak acceptance;
see [ADR-383](../adr/383-curated-stateless-execution-profiles.md) for rollout.

## Run extension switches

All are off by default and set in `group_vars/*/code_runs.yml`. apid refuses
new work for a feature while its switch is off and keeps existing records
readable, so turning one off is the rollback.

| Variable | Where | Feature |
| --- | --- | --- |
| `faas_code_runs_files` | control plane | Stored files and JSON Schema contracts |
| `faas_code_runs_extended` | control plane | Five-minute runs; needs `files` |
| `faas_code_runs_environments` | compute nodes first, then control plane | Customers' own locked packages; needs `files` |
| `faas_code_runs_environment_bases` | control plane | Digest-pinned installer image per runtime |

The installer images (`images/execution-environment-*.Dockerfile`) are not
published by CI; build, scan and push them before turning environments on.

## Scheduler observability

The schedd `/metrics` registry exposes payload-free execution signals:

* `schedd_execution_active{runtime}` — claimed runs currently in restore or execution.
* `schedd_execution_total{runtime,status}` — runs durably acknowledged in a terminal state.
* `schedd_execution_phase_duration_seconds{runtime,phase}` — resolve, restore, execute, teardown, and finalize latency. `resolve` is the time schedd spends choosing the template or cold boot before it asks vmmd for the VM.
* `schedd_execution_failures_total{runtime,reason}` — bounded restore, transport, teardown, finalization, lease, protocol, and output-limit failures.
* `schedd_execution_output_bytes_total{runtime}` — result/stdout/stderr byte volume, without output content.
* `schedd_execution_sweeps_total{outcome}` — recovery-sweep success and error counts.
* `schedd_execution_queue_depth` — eligible queued runs awaiting dispatch.
* `schedd_execution_queue_oldest_wait_seconds` — age of the oldest eligible queued run.
* `schedd_execution_workers` — configured bounded dispatch-worker count.

Runtime, status, phase, and reason labels are closed sets. Execution IDs,
account IDs, source, input, guest output, and raw backend errors are not
exported in metrics or scheduler logs.

## Production smoke

After a release, run the operator smoke with an eligible account token:

```sh
FAAS_TOKEN=... make disposable-execution-release-smoke
```

The check first reads `GET /v1/capabilities`. When `disposable-runs` is
disabled, it verifies that admission fails closed with the documented 501
problem. When enabled, it submits a bounded Node 24 run and polls its receipt
until stdout contains the smoke marker. Set `GREGALE_API_URL` for a non-default
origin and `FAAS_EXECUTION_SMOKE_TIMEOUT_SECONDS` to change the polling limit.

## Run disks (ADR-171 amendment 15)

vmmd extends each Run's own disk to its `ephemeral_disk_mb` plus 24 MB before
the VM starts; blocks are used only as the Run writes them. Right after a node
gets this release, vmmd logs `restore failed, falling back to cold boot` with
`captured with a smaller run disk` until the new base's templates are captured.
A lasting stream of that line means the node's templates are not being
recaptured. schedd logs `execution waits for node disk` while a node is
below `sandbox_node_min_free_disk_gb` plus the disk promised to its live Runs.
A dependency environment built before this release keeps the 10 MB; create it
again to fix that.
