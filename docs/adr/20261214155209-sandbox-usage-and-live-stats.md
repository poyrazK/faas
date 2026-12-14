# ADR-20261214155209 · Sandbox usage and live stats

- **Status:** proposed (owner decisions 2026-12-14)
- **Date:** 2026-12-14
- **Amends:** ADR-20261027090013 step 11 (session usage is measured but not
  shown); ADR-20261027090013 §4 (sandbox data plane).

## Context

Every sandbox session VM is already measured. vmmd's `MeterSandbox` samples
the VM's private memory, and every 60 s it sends a cumulative usage frame.
agentd keeps the latest frame in `sandbox_session_usage`. A persistent
session's pauses and resumes add up in that one row. A customer sees none of
this: no API shows it, and nothing bills it.

A harness also can't see what a running session uses right now: how busy its
CPU is, how much memory it holds, how full its disk is, or how much it sends
and receives. E2B (`getMetrics`), Daytona and Modal all show these. Our E2B
shims refuse `getMetrics`.

vmmd already reads the right host counters for its node-wide `Stats` RPC:
the VM cgroup's `cpu.stat`, the private memory in `memory.stat`, and the
root-side veth byte counters (`pkg/fcvm/netstats`). The disk the guest sees
is drive1's ext4. Only the guest can say how full it is.

## Owner decisions (2026-12-14)

1. Per session, show the measured usage **and an estimated cost**.
2. The estimate uses `OverageMillicentsPerGBHour` ($0.05 per GB of RAM per
   hour, ADR-20261107192333) on the measured billable GB-hours. Paused and
   frozen time cost nothing. The response says it is an estimate and names
   the rate, so it moves with a later sandbox price in one place.
3. Live stats show CPU, memory, disk and network, with a short history.
4. No new caps per session now. Key budgets (ADR-20261209153953) and the
   lifetime limits already bound a session.
5. Surfaces: API, CLI, the SDKs (agents-sandbox TS, the E2B TS and Python
   shims) and an MCP tool.

## Decision

### 1. Usage: `GET /v1/sandboxes/{id}/usage` (control plane)

apid reads the session's row in `sandbox_session_usage`. It needs
`sandboxes:read` and owner access to the session, like `GET /v1/sandbox-jobs`.
It answers for any session the account can still see, ended ones included:

```json
{
  "sandbox_id": "…",
  "measured_seconds": 5400.0,
  "running_seconds": 1800.0,
  "paused_seconds": 3600.0,
  "frozen_seconds": 3000.0,
  "gb_hours": 0.5,
  "peak_memory_mb": 812,
  "final": true,
  "updated_at": "2026-12-14T15:52:09Z",
  "estimate": {
    "amount_millicents": 2500,
    "rate_millicents_per_gb_hour": 5000,
    "basis": "overage_rate",
    "billed": false
  }
}
```

- **The fields.**
  - `gb_hours` is `billable_mb_ms` / 1024 / 3,600,000, the figure ADR-20261027090011 bills.
  - `running_seconds` is measured time minus paused time.
  - `paused_seconds` includes frozen time, and `frozen_seconds` is the frozen part.
  - `final` is true once the session has ended and its last frame is in.
- **The estimate.** `amount_millicents` is `billable_mb_ms × rate / (1024 × 3,600,000)`, rounded down, in integer millicents. That is the sum an agent key's budget is charged for the session (ADR-20261209153953 §3), at the same rate.
  - `billed: false` says nothing bills it, so it is not a charge.
  - When sandboxes get their own price (the financial model's `k`, ADR-20261027090011 rollout step 3), the estimate moves to it, and `basis` says which price it used.
- **A session with no frame yet** (still queued, or less than 60 s old) answers 200 with zeros and `final: false`.
- **What is behind.** Usage lags by at most one report interval (`SandboxUsageReportSec`, 60 s).

### 2. Live stats: `GET /v1/sandboxes/{id}/stats` (data plane)

The gateway's sandbox data plane takes the session token, like every data-plane route. It calls a new vmmd RPC, `SandboxStats(instance, sandbox_id)`, on the session's node. apid never calls vmmd (CLAUDE.md, component ownership).

```json
{
  "state": "running",
  "vcpus": 2, "memory_limit_mb": 2048,
  "current": {"at": "…", "cpu_percent": 37.5, "memory_mb": 812, "rx_bytes": 1048576, "tx_bytes": 65536,
              "disk_used_bytes": 734003200, "disk_total_bytes": 4294967296},
  "history": [{"at": "…", "cpu_percent": 12.0, "memory_mb": 640, "rx_bytes": 0, "tx_bytes": 0}],
  "interval_seconds": 5
}
```

- **Sampling.** While a session VM runs, vmmd samples it every `SandboxStatsSampleSec` (5 s). It keeps `SandboxStatsHistory` (720) samples in memory, which is one hour.
  - `cpu_percent` is the cgroup's `usage_usec` delta over wall time, as a share of the session's vCPUs: 100% means every vCPU is busy.
  - `memory_mb` is private memory (anon + shmem), the measure billing uses.
  - `rx_bytes` and `tx_bytes` are the session's network bytes in that interval, from the veth counters `netstats` already reads.
  - All three are host-side reads. They never touch the guest, so sampling neither thaws a frozen session nor counts as activity.
- **Disk.** Disk use comes from the guest: a new guest op, `fs_usage`, which is `statfs` on the overlay upper that holds `/workspace`. vmmd asks the guest only while the session runs and is not frozen, at most once per sample, and keeps the last answer.
  - A frozen session reports its last value, and a guest without the op leaves the disk fields out.
  - Disk is not kept in history. It changes slowly, and asking the guest every 5 s for an hour costs more than it tells.
- **Lifetime of the history.** The history belongs to the VM run, so a pause, a resume, a move or a vmmd restart starts it again. A paused session answers `state: "paused"` with no `current` and no history.
- **Calls do not count as activity.** A stats call is not activity: it never thaws a frozen session and never keeps one from freezing or idling out. `state` says `frozen` when the session is frozen.
- **Old nodes.** A vmmd without the RPC answers Unimplemented, and the gateway answers `sandbox_unsupported` (501), like files watch.

### 3. Surfaces

- **CLI:**
  - `gregale sandbox session usage ID` prints the usage and its estimate, with the "estimate, not billed" note.
  - `gregale sandbox session stats ID [--watch]` prints current values and, with `--watch`, refreshes every 5 s.
- **SDKs:**
  - agents-sandbox TS gets `sandbox.usage()` and `sandbox.stats()`.
  - The E2B TS shim implements `getMetrics()` and the Python shim `get_metrics()`, mapping the history to E2B's `SandboxMetrics` entries (`cpuUsedPct`, `cpuCount`, `memUsed`, `memTotal`, `diskUsed`, `diskTotal`, `timestamp`). They no longer refuse those calls.
- **MCP:** a `gregale_sandbox_stats` tool in the `sandbox` toolset returns usage, the estimate and current stats, so an agent can see what its session costs and uses.

### 4. Limits

`SandboxStatsSampleSec` (5) and `SandboxStatsHistory` (720) live in `pkg/api/limits.go`. The estimate rate is `OverageMillicentsPerGBHour`, so this ADR adds no new price.

## Compatibility

- **Usage needs nothing new from older units.** It reads a table every release since `20261110153935721` already writes.
- **Stats needs a new vmmd RPC and a new guest op.** An older vmmd answers `sandbox_unsupported`. An older guest leaves out the disk fields.
- **Fields are additive.** The vmmd proto fields are new, and the new pkg/api JSON keys are `omitempty`.

## Consequences

- Customers see a cost before anything bills them. The estimate could then differ from a later real price, so the response and docs say "estimate, not billed" and name the rate.
- vmmd holds 720 small samples per running session, under 50 KB each, in memory only.
- Live stats sit on the data plane, so they need a session token, like exec and files. The CLI, SDKs and MCP tool already get one.

## Slices

1. **Usage:** the API, estimate and CLI, plus the docs and OpenAPI.
2. **Live stats:** vmmd sampler and RPC, the guest op `fs_usage`, the gateway route and the CLI.
3. **Clients:** the SDKs (`usage`/`stats`, E2B `getMetrics`/`get_metrics`) and the MCP tool, plus a journey.
