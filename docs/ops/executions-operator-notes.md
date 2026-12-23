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

## Stored files and contracts

Operators apply the additive migrations and upgrade schedd, vmmd, guest images,
apid and the public/internal API proxies before setting
`FAAS_EXECUTION_V2_ENABLED=1` on apid. This separate
writer gate defaults off. Disable it before rollback, drain queued extended
Runs and retain compatible file readers, keys, storage and GC until all retained
files expire or are deleted. `extended_admissions` in Runs capabilities reports
the new admission gate. The feature remains preview.

## Dependency profiles

Operators must publish and validate the profile image and matching guest
artifacts before use. On imaged, set `FAAS_EXECUTION_PYTHON_DATA_V1_BASE_REF`
to the concrete linux/amd64 OCI manifest reference (`...@sha256:...`). It
opts into the existing verified staging path under
`base/runner-python-data-v1-amd64.ext4`; omission stages no data base. Use the
reported image configuration digest for `BASE_DIGEST` below, and publish a
separate payload-free execution layer preserving the data profile marker.
The scheduler reads all eight artifact fields from
`FAAS_EXECUTION_PYTHON313_PYTHON_DATA_V1_`: `ARCH`, `KERNEL_DIGEST`,
`EXECUTOR_DIGEST`, `BASE_DIGEST`, `KERNEL_KEY`, `BASE_KEY`, `LAYER_KEY`, and
`FC_VERSION`. Digests are lowercase SHA-256 hex without the `sha256:` prefix.
Then set `FAAS_EXECUTION_PYTHON_DATA_V1_ENABLED=1` on apid: until then
`GET /v1/executions/capabilities` omits the profile and requests for it answer
501 `not_implemented`.
This namespace never falls back to plain `FAAS_EXECUTION_PYTHON313_*` values.
Dependency profiles require guest protocol v3 and native KVM/leak acceptance;
see [ADR-383](../adr/383-curated-stateless-execution-profiles.md) for rollout.

## Scheduler observability

The schedd `/metrics` registry exposes payload-free execution signals:

* `schedd_execution_active{runtime}` — claimed runs currently in restore or execution.
* `schedd_execution_total{runtime,status}` — runs durably acknowledged in a terminal state.
* `schedd_execution_phase_duration_seconds{runtime,phase}` — restore, execute, teardown, and finalize latency.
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
