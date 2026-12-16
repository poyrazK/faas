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
  "sandbox_id": "…", "state": "running", "vcpus": 2, "memory_limit_mb": 2048, "interval_seconds": 5,
  "current": {"at": "…", "cpu_percent": 37.5, "memory_bytes": 851443712, "rx_bytes": 2048, "tx_bytes": 1024},
  "history": [{"at": "…", "cpu_percent": 12.0, "memory_bytes": 671088640, "rx_bytes": 0, "tx_bytes": 0}],
  "disk": {"used_bytes": 734003200, "total_bytes": 4294967296, "at": "…"}
}
```

- **Sampling.** While RunSandbox keeps a session VM, vmmd samples it every `SandboxStatsSampleSec` (5 s). It keeps `SandboxStatsHistory` (720) samples in memory, which is one hour, oldest first. `current` is the newest sample.
  - `cpu_percent` is the CPU time the VM's cgroup used over the interval (vmmd's cpustats cache), as a share of the session's vCPUs: 100 means every vCPU is busy.
  - `memory_bytes` is private memory (anon + shmem of the VM cgroup) at the interval's end. It is the measure the usage record bills.
  - `rx_bytes` and `tx_bytes` are what the session received and sent in the interval, from the root-side veth counters vmmd's netstats cache already reads.
  - A counter that goes backwards (a recreated cgroup or veth) reads as zero for that interval.
  - All of these are host-side reads: they never touch the guest, thaw a frozen VM or count as activity.
- **Disk.** Disk use comes from the guest, through a new host-only guest op, `fs_usage`. It runs `statfs` on the filesystem holding `/workspace` and returns bytes used and the size an unprivileged writer can fill.
  - vmmd dials the guest itself, every `SandboxStatsDiskSec` (30 s), and once the session has been quiet for a sample interval after a call (no call in flight), and only while the VM is not frozen, quiet-paused or pausing. The read after a call lands before the idle freeze (`SandboxIdleFreezeSec`, 30 s after the last call), so a session that writes and then goes quiet shows what it wrote while it stays frozen. A reading that could not start is retried at the next sample; a failed one waits the full interval. vmmd checks that the guest is awake before it holds the session, so a frozen session is never held off a pause for a reading. That dial is not a call: it marks no activity and thaws nothing. While the dial is open, vmmd holds the session so that no pause capture starts. The hold is not counted in `calls_in_flight`. A freeze that lands mid-dial costs at most the dial's 2 s timeout.
  - `disk` is the last answer, with its time. It is absent until the guest has answered, and on a guest-init from before the op.
  - The host cannot read this itself: drive1 is mounted without `discard`, so its allocated blocks overstate what the guest uses.
- **Only for a running VM.** The samples belong to the VM's run, so a pause, a resume, a move or a vmmd restart starts them again.
  - The route has no call state, so it never resumes a paused session. A token that names no VM, or a node that no longer runs the session, answers `sandbox_not_ready` (409). For a paused session, use `/usage`.
  - `state` is `running` or `frozen`. A quiet-paused VM also reads as `frozen`. A frozen session still shows its samples.
  - A session whose VM is gone or closing answers like one that is not running.
  - The route is admitted and stamped like any data-plane call (ADR-570). Adopting a session after a vmmd restart starts its samples again.
  - The SDKs return an empty result, rather than throwing, when `/stats` answers `sandbox_not_ready` or `sandbox_unsupported` between their read and the call.
- **Older units.** A vmmd without the RPC answers Unimplemented, and the gateway answers `sandbox_unsupported` (422).

### 3. Surfaces

- **CLI.**
  - `gregale sandbox session usage ID` prints the usage and its estimate, with the "not billed" note.
  - `gregale sandbox session stats ID [--watch]` prints the current values and, with `--watch`, refreshes every 5 s; `--json` prints the history too. A session that is not running is refused before any data-plane call.
- **SDKs.**
  - agents-sandbox TS gets `session.usage()` and `session.stats()`. `stats()` resolves `undefined` for a session that is not running.
  - The E2B TS shim implements `getMetrics({ start, end })` and the Python shim `get_metrics(start, end)`. Both map the history to E2B's `SandboxMetrics` (`cpuUsedPct`, `cpuCount`, `memUsed`, `memTotal`, `diskUsed`, `diskTotal`, `timestamp`) and return an empty list for a session that is not running.
- **MCP.** `gregale_sandbox_stats`, a read tool in the `sandbox` toolset, returns the usage with its estimate. While the session runs it also returns the newest live sample and disk; with `history: true`, the last two minutes of samples as well. It never resumes a paused session.

### 4. Limits

`SandboxStatsSampleSec` (5), `SandboxStatsHistory` (720) and `SandboxStatsDiskSec` (30) live in `pkg/api/limits.go`. The estimate rate is `OverageMillicentsPerGBHour`, so this ADR adds no new price.

## Compatibility

- **Usage needs nothing new from older units.** It reads a table every release since `20261110153935721` already writes.
- **Stats needs a new vmmd RPC and a new guest op.** An older vmmd answers `sandbox_unsupported`. An older guest leaves out `disk`. An older edge sends `/stats` to apid, which answers 404 until the edge carries `stats` in `IsSandboxDataPath`.
- **Fields are additive.** The vmmd proto fields are new, and the new pkg/api JSON keys are `omitempty`.

## Consequences

- Customers see a cost before anything bills them. The estimate could then differ from a later real price, so the response and docs say "estimate, not billed" and name the rate.
- vmmd holds 720 small samples per running session, about 30 KB in all, in memory only.
- Live stats sit on the data plane, so they need a session token, like exec and files. The CLI, SDKs and MCP tool already get one.

## Slices

1. **Usage:** the API, estimate and CLI, plus the docs and OpenAPI.
2. **Live stats:** vmmd sampler and RPC, the guest op `fs_usage`, the gateway route and the CLI.
3. **Clients:** the SDKs (`usage`/`stats`, E2B `getMetrics`/`get_metrics`) and the MCP tool, plus a journey.
