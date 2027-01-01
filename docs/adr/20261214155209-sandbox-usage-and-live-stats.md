# ADR-20261214155209 · Sandbox usage and live stats

- **Status:** proposed (owner decisions 2026-12-14; amendment 1, billing, 2026-12-16; amendment 3, agent runs, 2026-12-24)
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

## Amendment 1: billing running sessions (owner decisions 2026-12-16)

§1's estimate becomes the price. A session's running time is billed through
the same usage rows as apps, jobs and code runs, so it draws on the plan's
included GB-hours first and bills as `gb_ram_hour` overage past them. This
answers ADR-20261027090011's open question 1 for sandbox sessions, and
ADR-20261122132055 §8's "prices" open question for running time.

### Owner decisions

1. **`k = 1`.** Billed GB-hours are the measured GB-hours: average private
   memory with the 256 MB floor plus 8 MB per unpaused second
   (`billable_mb_ms`, ADR-20261027090011). Quiet-paused and frozen seconds
   stay free (D15). ADR-20261027090011's evidence put break-even at k ≈ 1.9
   when overage was $0.01/GB-h. At today's $0.05 (ADR-1430,
   ADR-20261107192333) break-even is about k ≈ 0.4, and k = 1 earns about the
   margin that evidence gave k ≈ 5 (≥ 53% per agent node). `AgentUsedRAMConversion = 1`
   goes in `pkg/api/limits.go`. Agent runs share the constant when their own
   billing ships.
2. **Free plan: hard stop.** Free has no included overage. Once an account's
   month allowance is used up, a new session is refused with 402
   `agent_limit`. A running session ends at its next usage report, with close
   reason `allowance_exhausted`. Today Free cannot open sessions at all
   (`AgentRunConcurrentPerAccount[Free] = 0`), so this rule is recorded for
   when it can; nothing is built for it now.

   **As built (2026-12-22).** The stop follows meterd's existing Free
   allowance suspension (`accounts.suspended_reason = 'free_quota'`) rather
   than a second measurement: sandbox use counts in the same month total
   once `sandbox_running_billing_mode` is `live`. meterd parks a suspended
   account's apps; apid's 30 s sandbox pass stops its sessions. A queued
   session is closed and a running one that keeps nothing is asked to close,
   both with `allowance_exhausted`. A running persistent session is asked to
   pause instead, so a downgraded account keeps its disk and memory, and a
   paused one is left alone. A new session is already refused: a suspended
   account's API calls answer 402.
3. **Stored sessions bill too.** Storage billing is already built: amendment 2
   to ADR-20261122132055 §8, $0.03/GiB-month over 10 / 50 / 250 GiB, PRs
   #8765 #8769 #8793 #8795 #8800. Its provider mode
   (`sandbox_storage_billing_mode`) moves to live on the same dates as
   running time (rollout below).
4. **Dark, then announce.** Built off, then shadow with customer notice,
   then live.

### Design

- **Rows.** `usage_minutes` gains `meter_kind 'sandbox'` and a `sandbox_id`
  column (expand migration, like ADR-171 amendment 1's `'execution'`). A
  sandbox row has `sandbox_id` and no `app_id`, `job_id` or `execution_id`.
  Its `instance_id` is the session too, so a session's VM moving (resume,
  adoption) keeps one row per minute. Its `mb_seconds` is
  `k × Δbillable_mb_ms / 1000`.
- **Subject.** The daily rollup and the month totals key a row on
  `coalesce(app_id, job_id, sandbox_id, account_id)`: a session is its own
  subject. Code runs already use the account as theirs, so the two never
  share a rollup key, and statements can show cost per session.
- **Writer: apid's sandbox sweep.** apid already sweeps every 30 s, under
  an advisory lock, to charge agent-key budgets from `sandbox_session_usage`
  (ADR-20261209153953 §3). The same pass meters billing. A per-session
  cursor, `sandbox_session_billing.metered_mb_ms`, records how much of the
  session's cumulative `billable_mb_ms` is metered. Each pass meters the
  difference in whole MB-seconds (the remainder waits) and splits it by
  mode:
  - `off` only advances the cursor;
  - `shadow` adds it to `sandbox_running_shadow_usage` (account, month);
  - `live` adds it to the current minute's `usage_minutes` row.

  The cursor advances under every mode, so use measured under `off` or
  `shadow` is never billed later. Only sessions with a frame in the last
  week are swept, in batches of 1,000.
- **Downstream unchanged.** The provider pusher, the financial evidence
  trigger, `usage_daily`, month totals, the allowance view and statements read
  `usage_minutes` by kind. Statements and `gregale usage` gain a
  "Sandbox sessions" line beside apps, jobs and code runs (slice 3).
- **Usage API.** §1's `estimate` is replaced by `charge`:
  `{amount_millicents, rate_millicents_per_gb_hour, basis, billed}`.
  `basis` is `included` while the month's allowance covers the session and
  `overage` after it. `billed` follows the mode. A client that reads
  `estimate` keeps getting it for one release (deprecated). (Slice 3.)

### Rollout

The switch is apid's hot runtime config `sandbox_running_billing_mode`
(`gregalectl config set`):
`off | shadow | live`, `off` by default (ADR "prefer hot config").

1. **`off`** (this release): nothing written beyond today.
2. **`shadow`**: the sweep records use in `sandbox_running_shadow_usage`,
   which nothing bills; statements and `gregale usage` show it as "would
   have been billed". An
   email tells every account with sandbox use in the last 30 days the price
   and the live date, at least 14 days ahead. Storage stays in its provider
   `shadow` mode.
3. **`live`** on the announced date: rows count, and storage's provider mode
   moves to `live` with it. Rolling back to `shadow` stops counting new rows;
   rows already counted stay billed.

### Slices

1. This amendment; `AgentUsedRAMConversion`; the migrations (`meter_kind
   'sandbox'`, `sandbox_id`, the cursor and shadow tables, the subject in
   the month totals); the sweep in apid behind `sandbox_running_billing_mode`;
   the rollup and month-usage subject.
2. Usage API `charge`; statements, `gregale usage` and the dashboard line;
   `docs/plans.md`; the notice email.
3. Journey: a session's use appears as shadow, then counts under `live`
   (test account), and `charge` matches.

### Slice 2 as built

- **`charge`.** apid prices the session's billed MB-seconds (whole
  MB-seconds of `billable_mb_ms` × k) as the month's newest use: the month's
  usage, plus the session while the mode is not `live`, goes through the
  same billed-compute math as the usage summary (plan history,
  ADR-20261101113742), and the part of the session past the allowance is
  `overage` at `OverageMillicentsPerGBHour`. A session spanning two months
  is priced at the current month's position.
- **Usage summary.** `GET /v1/usage/summary` gains `sandboxes`
  (`billing_mode`, `sessions`, `gb_hours` billed and already in
  `used_gb_hours`, `shadow_gb_hours`), omitted while both are zero.
  `GET /v1/usage` rows that are sessions carry `kind: sandbox`, so a list
  names them instead of showing an unnamed app. The dashboard line is the
  console's (not this repo).
- **Notice.** A second hot key, `sandbox_running_billing_live_date`
  (`YYYY-MM-DD`, empty by default), names the live date. While the mode is
  `shadow` and the date is at least `SandboxRunningBillingNoticeDays` (14)
  away, apid's sweep (at most every 10 minutes) mails each account with
  sandbox use in the last `SandboxRunningBillingNoticeRecentDays` (30) days,
  `SandboxRunningBillingNoticeBatch` (50) a pass, through the platform
  mailer: send, then record in `sandbox_running_billing_notices` (one row
  per account and date), the managed Postgres notices' pattern. An account
  with nobody to mail is recorded without an email. Accounts that start
  using sandboxes within the last 14 days are not mailed; the plans page
  and `charge` tell them. Setting the date does not switch billing on.

### Open

- The financial model (`ex44_faas_financial_model.xlsx`) needs a sandbox row
  at k = 1 before `live`; CLAUDE.md says code never contradicts it.

## Amendment 2: the disk read after a call, on idle-ladder nodes (2026-12-17)

**Finding.** On production (rc.408, bhs-3, idle ladder on) a session that
wrote 64 MiB to `/workspace` kept showing the disk use from before the
write. Session VMs quiet-pause between calls (`QuietPauseAfter`,
ADR-20261027090013 §5), and with the idle ladder on vmmd pauses them
`IdleLadderQuietPauseAfterMillis` (1 s) after a call. §2's read after a call
waited a sample interval (5 s) of quiet and skips a quiet-paused VM, so it
never ran; the next interval read found the VM paused too. The journey
`TestSandboxes/usage_and_live_stats` caught it.

**Change.** vmmd reads the disk as soon as the last call in flight ends,
no longer a sample interval later. The call's end raises a quiet-pause fence
in vmmd's activity tracker, while the call itself still holds the VM awake,
and wakes the sampler, which reads only if no reading has seen that call
yet and then drops the fence. The quiet pause waits for the fence (a few
milliseconds; at most the read's 2 s timeout). The fence is not a request:
it does not add to the request count schedd scales on, and it moves neither
the last-request time nor the quiet time, so the idle clock still runs from
the call's end. It never brings back the tracker entry of a VM that went,
and a call that ends as its session closes reads nothing. The read still
takes the hold that fences a pause capture, marks no session activity and
thaws nothing. The interval read and the quiet-for-a-sample rule stay for
nodes without the ladder.

**Cost.** One `fs_usage` round trip over vsock per call that leaves the
session quiet. A session with calls in flight back to back is read once its
last one ends, and at the interval.

## Amendment 3: hosted agent runs bill into the same meter (owner decision 2026-12-24)

**Problem.** agentd records a hosted agent run's measured compute in
`agent_run_usage` (ADR-20261027090011), and nothing billed it: the `agent`
meter of that ADR's rollout step 3 was never built. A run drew on neither
the plan's GB-hours nor the spend cap. With the `agents` capability about to
open to every plan (ADR-20261222150000), an account on Hobby or above could
run agents at its full concurrency for free: at the $0.05 rate about $74,
$370 and $2,900 a month on Hobby, Pro and Scale.

**Owner decision (2026-12-24).** Bill agent runs before the beta opens, in
the meter apps and sandbox sessions share.

**Design.**

- A run's VM is a sandbox VM, and its usage record already carries
  `billable_mb_ms` under the same floor and overhead as a session. apid's
  sweep meters each record once, in whole MB-seconds, under
  `sandbox_running_billing_mode`, into the meter amendment 1 built: `live`
  writes a `usage_minutes` row of `meter_kind 'sandbox'` for the minute the
  usage was recorded, keyed by the run's id in `instance_id` and
  `sandbox_id`, at k = `AgentUsedRAMConversion`. `shadow` adds it to the
  account's shadow month, and `off` only records the run as metered.
- No new meter kind. A fifth `meter_kind` means replacing three CHECK
  constraints on the partitioned usage tables and teaching every reader of
  them a new value, for a VM that is priced exactly as a session is. The
  cost: usage lists a run's row under sandbox running time, by its run id.
- `agent_run_billing` is the cursor: one row per metered run, with the mode
  it was metered under and what was billed. A run has one usage record, so
  it is never metered again under another mode. The migration seeds every
  run recorded before it as metered under `off`: nothing measured before
  billing existed is billed. The pass reads the last week of records.
- Everything downstream is unchanged, because the rows are ordinary sandbox
  usage rows: the plan's included GB-hours, the $0.05 overage, the spend
  cap's count, the Free allowance stop and the push to the billing
  provider. Free cannot start an agent run (`AgentsPerAccount` is 0).
- A sandbox session an agent run opens is a session and is billed as one,
  as before. Model tokens are the customer's own provider bill.

**Not in this amendment.** Network egress of sandbox and agent VMs, a stop
at the spend cap, and a stop for non-payment follow in their own changes.

## Amendment 4: the spend cap stops sandboxes and agent runs (owner decision 2026-12-24)

**Finding.** Running sessions bill as compute and count toward the account's
spend cap (amendment 1), but nothing acted on the cap for them. schedd
refuses an app's wake at the cap; a sandbox session is not an app, so it
kept running, and billing, until its own limit (up to 24 hours, or 7 days
for a persistent one), and new sessions and agent runs still started. A
customer who set a $5 cap could be billed well past it.

**Owner decision.** At the cap, refuse new sessions and agent runs, close
ephemeral sessions and pause persistent ones. An account stopped for
non-payment gets the same stop; ADR-20261224160500 already does that for
every suspended account, so this amendment adds only the cap.

**Change.**

1. **meterd still decides.** The cap is reached when meterd writes the
   account's spend cap hold (ADR-20261026120843): it prices every meter the
   cap counts, sandbox running time included. apid and the agents store read
   the hold. It applies for the current UTC month and only while its cap is
   the account's cap in effect (the stored one, or the plan's default), so a
   raised cap lifts the stop at once, without waiting for meterd.
2. **The guard pass stops running sessions.** apid's 30-second sandbox pass
   lists the accounts (and organizations) with a hold and a session queued or
   running, and stops them as it stops a blocked account's: queued sessions
   close, running sessions that keep nothing are asked to close, and running
   persistent sessions are asked to pause. The `outcome_code` is
   `spend_cap_reached`, and each stop is audited as
   `sandbox.spend_cap_stopped` with the cap and the observed spend. The pause
   waits for the calls in flight, as a used-up Free allowance's does: the
   customer set this limit, and a call is not cut for it.
3. **New and resumed sessions are refused.** Creating a session, forking one,
   starting one from a checkpoint and resuming a paused one answer
   `402 admission_refused` with the cap and the observed spend, the answer a
   refused app wake gives. A data-plane call, a preview or a file link to a
   paused session does not resume it; the session stays paused.
4. **New agent runs are refused in the store.** `AdmitRun` checks the hold in
   its admission transaction, so the API, the MCP tool, broker triggers and
   workflow steps are all covered. The API answers the same 402. A trigger's
   record retries, as for a plan limit; a workflow's agent step fails with
   the reason. A request whose dedupe key already holds a run still gets that
   run.

**Not covered.** A hosted agent run that is already running, or was queued
before the cap was reached, ends at its own timeout (60 minutes at most).
The overshoot past the cap is bounded by meterd's pass plus the 30-second
guard pass, and for a running persistent session by its calls in flight.

**Compatibility.** No migration and no new limit. An apid from before this
amendment stops nothing at the cap, as before.

## Amendment 5: sandbox egress is metered (owner decision 2026-12-24)

**Finding.** An app's transmitted bytes count against its plan's monthly
egress. A sandbox session's did not: vmmd reports every VM's cumulative
transmit counters, but schedd joins a tick's rows with `instances` rows,
which sandbox VMs do not have, so their bytes were dropped. A session in
`web` mode could send any amount of data and none of it was counted.

**Owner decision.** Meter it now, bill it later: sandbox bytes join the
account's egress usage. Billing follows egress billing as a whole: an
account that turned on egress overage pays for them once
`FAAS_POLAR_EGRESS_BILLING_MODE` is live (off today), as for its apps.

**Change.**

1. **schedd records.** The stats poller hands each sandbox VM's counters to
   a recorder: when it first sees the VM, every 30 seconds while the counter
   moves, and once more when the VM leaves the node's report.
   `sandbox_session_egress` keeps the last counter and what the session sent
   in total. A counter below the last one, or one from another node, is a
   new VM's (a resume, a vmmd restart) and counts whole. A reading older
   than the stored one is ignored, so a late write cannot pass for a reset.
2. **apid meters.** The sandbox pass moves the bytes not yet metered into
   the session's `usage_minutes` row (`meter_kind 'sandbox'`,
   `net_tx_bytes`) for the minute they were observed, under
   `sandbox_running_billing_mode`: `live` writes them, `off` and `shadow`
   only move the cursor. From there the month totals, the plan's egress
   allowance and, once it is live, egress billing count them as they count
   an app's bytes, with no change.
3. **Gregale's own addresses are not egress.** The bytes vmmd counts as sent
   to internal destinations are subtracted, always. (For apps meterd does so
   only under `FAAS_INTERNAL_EGRESS_UNBILLED`.)
4. **Hosted agent runs have nothing to meter.** Their VMs have no network
   interface (ADR-20261117185346 §2); model calls go through outboundd. A
   sandbox session a run opens is metered as a session.

**Consequences.**

- Sandbox bytes count toward the plan's monthly egress (10 / 100 / 500 /
  2,000 GiB). An account that reaches it is stopped as it is for app egress,
  and that stop now ends its sandboxes too (ADR-20261224160500).
- Counted bytes are interface bytes, as for apps. Up to one poll tick of a
  VM's last bytes can be missed, and bytes sent between a counter reset and
  the next reading are undercounted when the new counter passes the old one
  in that time. The error is always in the customer's favour.
- Bytes sent before this release are not counted, except by sessions still
  running at the release, whose counter is recorded whole once.

**Compatibility.** One expand migration (`sandbox_session_egress`). A schedd
from before it records nothing; an apid from before it meters nothing.
