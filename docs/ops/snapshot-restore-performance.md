# SSD snapshot restore canary — 2026-09-05

> **Current release-gate boundary:** the sub-350 ms p95 target is platform-only:
> gateway capacity-admission/`wake.boot_started` through the first upstream
> byte, with `wake.restore_breakdown.total_ms` reported separately as the VMMD
> corroboration. It includes Gregale's scheduler, restore, and internal proxy.
> Cloudflare, public TLS, Internet transit, client distance, and the remaining
> application response are excluded.

Run the reusable gate against correlated wake NDJSON. Release evidence needs at
least 100 successful, zero-queue SSD restores and every supported runtime class:

```bash
scripts/ops/wake_performance_gate.py evidence.ndjson \
  --node-id "$SSD_NODE_ID" \
  --require-runtime node --require-runtime python --require-runtime go
```

The command reports min, average, p50, p90, p95, p99, and max for the full
platform wake and raw VM restore. It exits non-zero unless full-wake p95 is
strictly below 350 ms.

The deployed `v0.1.18-rc.94` release completed **100/100 distinct snapshot
restores** on the authoritative SSD node. Its historical schedd boot interval
measured **p50 94.795 ms / p95 137.756 ms / p99 148.229 ms / max 149.067 ms**.
That remains useful phase evidence, but does not by itself pass the current
first-upstream-byte release gate. Kernel, base and main artifacts were cache
hits in every sample.

The normal ten-second idle reaper parked the only live instance between
samples; no operator cold eviction was used. This is an idle sequential cohort
and does not replace normal-traffic or concurrent burst gates. See the [raw
events, correlations, analyzer and asserted
summary](evidence/20260909-rc94-ssd-restore/README.md).

The basic Node 22 function met the idle internal-gateway target in this cohort:
20/20 HTTP 200 responses, full-response p95 **281.22 ms**, maximum **324.60 ms**.
Every request began with zero live instances; all 20 created distinct instances
by snapshot restore and returned distinct guest UUIDs. There was no cold-boot
fallback or warm-instance reuse.

| Timed interval | Samples | p50 (ms) | p95 (ms) | Maximum (ms) |
| --- | ---: | ---: | ---: | ---: |
| Snapshot restore through readiness | 20 | 73 | 104 | 126 |
| VMMD wake including network setup | 20 | 74 | 124 | 126 |
| Internal gateway request to first response headers | 20 | 216.66 | 281.20 | 324.57 |
| Internal gateway request to complete response | 20 | 216.69 | 281.22 | 324.60 |

## Measurement boundary

The client ran on the GCP control-plane node and called the SSD compute node's
internal gateway over the VPC. This includes admission, scheduling, forwarding,
restore and the function response. It excludes the public TLS edge. The compute
node was n2-standard-4 (4 vCPU, 16 GB RAM) with a 100 GB pd-ssd, XFS reflinks,
and a tmpfs jail directory. The HDD compute node is excluded.

There was no background traffic. The unused-network cache was set to three
entries: 19 hits and one miss. Those entries contain host network objects only,
with no guest process or resident guest memory. Percentiles use nearest rank;
all attempts are included. Twenty requests are a small acceptance cohort,
not evidence of sustained normal-traffic or burst p95. The latest earlier
30-request burst cohort, before the timer correction, had full-gateway p95
623.25 ms. Burst acceptance must be repeated after the correction.

## Changes exercised

- Snapshot-origin/ready-replica placement and initial snapshot locality.
- Batched network setup, exclusively claimed unused networks, and pinned bridge
  identity with namespace and allocation cleanup.
- A lightweight jail mount helper and lazy OpenAPI conversion to reduce helper
  startup overhead.
- Mandatory host entropy injection and CRNG reseeding; optional hardware entropy
  reads no longer block readiness. Resume accept retries and advisory framework
  readiness avoid additional stalls.
- Gateway orphan-wake recovery, activity flush cadence, stream header batching,
  first-response timing/correlation and scrapeable wake metrics.
- The [Firecracker timer restore correction](../../deploy/firecracker/README.md):
  restore deadline MSRs after clock MSRs, including legacy snapshots.

## Timer failure regression

An idle HTTP 503 was reproduced from retained snapshot inputs without the
scheduler or gateway. The final Firecracker 1.7.0 patch passed three register
ordering/value-preservation unit tests and 30/30 retained-input metal restores
with 30 distinct guest UUIDs and no cold fallback. The private metal run's wake
plus function-response p95 was 314.40 ms; this interval excludes the gateway
and must not be substituted for the gateway result above. Resource leak checks
passed. This was a focused test, not the entire legacy metal suite.

The artifact was built with pinned Rust 1.76.0 and the original Cargo.lock and
seccomp filters. Only the x86 vCPU source file changed. Source, patch and binary
hashes are recorded in the [canary manifest](../../deploy/firecracker/tsc-canary-manifest.json).
Only the SSD VMMD canary selects this binary; the fleet runtime pin is unchanged.
The [timer ADR](../adr/150-firecracker-tsc-restore-order-canary.md) describes rollback.

These measurements were taken from the isolated canary build based on
`c8a4cfe02fdf4efe035629a43b430380b01ed90c`, before integrating newer main changes
for this PR. The rebased PR itself has not been redeployed or rebenchmarked.

## Evidence

- [Gateway aggregate](evidence/20260905-ssd-restore/single-tsc-fixed-20-measurement-summary.json)
- [All 20 client samples](evidence/20260905-ssd-restore/single-tsc-fixed-20.jsonl)
- [Restore method and instance identity](evidence/20260905-ssd-restore/single-tsc-fixed-20-restores.jsonl)
- [Final retained-input metal summary](evidence/20260905-ssd-restore/tsc-final-summary.json)
- [Firecracker source audit](evidence/20260905-ssd-restore/final-source-audit.json)

Remaining acceptance for the platform restore gate: normal traffic and bursts
within host capacity plus the full x86 metal suite on the integrated release
candidate. Public-edge latency is tracked separately.

## Concurrent cold-wake diagnostics

`cmd/e2e/TestColdWakeBurstPhaseAttributionMetal` runs ten waves of four
independent parked apps through the gateway and records 40 wake timelines.
Each `wake.proxy_first_byte` row includes the request-local
`gateway_phases_ms` breakdown, alongside the correlated scheduler, readiness,
restore and placement events. The test logs one JSON sample per wake and a
summary with first-byte and restore p50/p95 plus node placement counts.

Run it on the metal runner after setting `FAAS_TEST_KERNEL`:

```bash
go test -tags metal ./cmd/e2e \
  -run '^TestColdWakeBurstPhaseAttributionMetal$' -count=1 -timeout=20m
```

This diagnostic currently verifies successful restores and complete
correlation. It records the known burst-latency miss for the follow-up fix;
the serialized and concurrent p95 budgets remain the release acceptance gate.

## Native jail device setup

Identify the path on the node under test using vmmd's `restore timing breakdown`
debug record. Compare samples with the same two flags.

| Field | True | False |
| --- | --- | --- |
| `jail_device_native` | Journaled helper with native process recovery | Legacy setup using nsenter |
| `jail_device_networkless` | KVM only | KVM and TUN |

Missing flags mean the path is unknown. The customer event's `bind_tun_ms`
includes the cgroup fence and cannot identify the path. Only samples with
`jail_device_native=true` exercise native journal reuse. Keep the node's
recovery settings unchanged when collecting a baseline.

Both networked and networkless restores report device timings.
`tun_journal_checks_us` gives the same pre-handoff interval as
`tun_journal_checks_ms` with finer resolution. The namespace and chroot waits
and the cgroup fence remain separate. The following parent-side measurements
subdivide `tun_setup_jail_ms` before rounding. They are zero on the legacy path.

| Field | Interval |
| --- | --- |
| `tun_native_prepare_us` | Pin inputs and prepare the helper, excluding the two jailer waits |
| `tun_native_start_us` | Time inside the parent's `cmd.Start` call |
| `tun_native_gate_us` | Close parent descriptors, persist authorization and release the helper |
| `tun_native_wait_us` | Gate release until the parent observes helper exit and output completion |
| `tun_native_retire_us` | Retire the helper and confirm cgroup cleanup |
| `tun_native_receipt_us` | Recheck ownership, validate and persist the receipt |

Helper initialization can overlap authorization. The wait includes any remaining
startup and scheduling delay. Avoid adding these measurements to their parent
interval or treating the wait as time spent entirely on device syscalls.

Run `go test ./pkg/fcvm -run '^$' -bench '^BenchmarkNativeJailDeviceChecks$' -benchmem`
to compare journal checks on the same filesystem. The benchmark stops before
pinning descriptors and uses fixture kernel state. For the real handoff on a
dedicated native x86_64 KVM test host, run
`sudo make test-metal PKGS=./pkg/fcvm RUN_REGEX=TestMetalNativeJailDeviceHandoff RUN_ARGS=-v`.
This checks the restore dispatcher, native timings and receipt with a real
helper in an already established jail. Require a passing test with
`jail_device_native=true` and compare the same helper binary across runs.

`TestMetalRestoreTimingBench` measures full, networked **legacy** restores.
It checks both flags before reporting and exports them as 0 or 1 per JSON
row. Setting `FAAS_RESTORE_BENCH_JOURNAL_DIR` enables the resource journal
only. For full native wake measurements, correlate the debug record from a
native node with the wake gate above.
