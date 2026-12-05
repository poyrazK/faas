# ADR-20261205174347 · Sandbox density: memory is the only admission limit on sandbox nodes

- **Status:** proposed.
- **Date:** 2026-12-05
- **Amends (when accepted), for sandbox sessions on sandbox nodes only:**
  - ADR-20261027090013 §7: sessions are admitted like agent runs, at `ram_mb + 8` and with their vCPUs;
  - ADR-20261027090014 §2 and §3: the agent pool's vCPU, CPU and per-node VM count gates;
  - ADR-909 proposals 1–2, and with them spec §6.2 invariant 2, in the agent-node wording ADR-20261027090015 §3 gives it.
- **Extends:** ADR-20261027090015 (agent memory tiering). Its measured charge, measured reservation, compress-on-wait and eviction order are written for agent runs. This ADR applies them to sandbox sessions, with session-specific terms.
- **Builds on:**
  - ADR-907, balloon free page reporting;
  - ADR-906 decision 6, memory-only compressed swap (zswap, writeback off);
  - ADR-20261122132055, session pause and implicit resume;
  - ADR-171 and ADR-481, the snapshot contract and post-restore reseed;
  - ADR-005, cold boot always works.
- **Evidence:** measurements on bhs-3 (production, rc.396, Firecracker 1.17.0, guest kernel 6.18.54), 2026-12-05, below.

## Context

**The owner's goal (2026-12-05).** Fit about 500 sandbox sessions on one node with ~100 GB of admission ceiling. The node runs no customer apps. CPU may be overcommitted without limit; memory is the only resource that may stop admission.

**Today a node stops at about 60 sessions**, long before memory runs out. On bhs-3 (15 vCPUs, `vcpu_budget` 120, `max_concurrency` 75, admission ceiling 100,238 MB):

| Gate | Value | Sessions it allows (default 1 GB session) |
|---|---|---|
| vCPU budget: Pro and Scale sessions book 2 vCPUs, Hobby 1 | 120 | **60** (Pro/Scale), 120 (Hobby) |
| Physical CPU budget, `vcpu × 1000` millicores per session | 120,000 | 60 |
| Node VM count (`max_concurrency`) | 75 | 75 |
| agentd sessions per replica (code default, no setting) | 64 | 64 |
| Memory: `ram_mb + 8` against the ceiling | 100,238 MB | 97 |

None of the discounts apps get reach a session:
- **CPU.** The quiet-pause and measured-CPU discounts read per-instance stats. Session VMs have no `instances` row, so an idle or frozen session holds its full vCPUs.
- **Memory.** The agent measured charge (`FAAS_SCHEDD_AGENT_MEASURED_CHARGE`, ADR-20261027090015 §3) is off in production. It also discounts only runs whose agent version has a recorded peak; a sandbox admission never carries one.

**What a session actually holds** (host side, per Firecracker process, codex preset, 1 GB, cold boot):

| Phase | Firecracker private (anon) | cgroup `memory.current` | Inside the guest |
|---|---|---|---|
| Ready, nothing run | 88 MB | 93 MB | — |
| Idle 60 s, frozen after 30 s | 88 MB (freeze frees nothing) | 93 MB | — |
| After `npm create vite` + `npm install` + `npm run build` (react-ts, 98 MB `node_modules`) | 540–572 MB | 978–995 MB (peak 1,032 of 1,056 max) | used 68–136 MB, page cache ~370 MB |
| After one headless Chromium page | 521 MB | 927 MB | used 109 MB, page cache 290 MB |
| Guest `drop_caches` after the build (guest cache 369 → 32 MB, guest free +360 MB), then 20 s and 60 s | 563 MB, then 556 MB | ~1,000 MB | free 839 MB |

Readings:

1. **An unused session is small: about 90 MB.** About 1,000 of them fit in 100 GB.
2. **A session that did any real work keeps about 550 MB until it ends.** Most of that is guest page cache: files the guest read, such as `node_modules` and the Chromium binary. The guest no longer needs those pages, but the host still holds them. At that size, 100 GB holds about 180 sessions.
3. **Free page reporting did not return freed memory.** The balloon device is attached (virtio device type 5, `virtio_balloon` bound, guest kernel 6.18 with `PAGE_REPORTING` per ADR-907). Yet 360 MB the guest freed was still resident on the host after 60 s. Either reporting doesn't fire for these pages, or Firecracker doesn't discard them. This is a defect to fix before anything here depends on it (§6).
4. **`memory.current` overstates a session by 400–450 MB of host page cache.** That's the `file` pages from the VM's drive I/O, charged to its cgroup. It's reclaimable, so it must not count as the session's memory. It also sits against `memory.max`: the build peaked at 1,032 MB of a 1,056 MB limit.

**Not measured yet** (owed in §6): sharing of clean pages between sessions restored from one warm snapshot (`FAAS_SCHEDD_SANDBOX_SNAPSHOTS` is off in production), and zswap compression of a frozen session. ADR-20261027090015 measured both for agent runs on a nested host: a warm restore cuts Codex's private memory from 335 to 62 MB, and a compressed wait holds 21–36 MB.

## Decision

### 1. Sandbox nodes

A **sandbox node** is an agent-pool node that takes no app placement. The manifest marks it, and it's listed in `FAAS_SCHEDD_AGENT_RUN_NODES` (and `FAAS_SCHEDD_SANDBOX_*` where relevant). Everything below applies only to sessions on sandbox nodes. Agent runs, and sessions on mixed nodes, keep today's rules until a later ADR.

### 2. CPU never gates a session

On a sandbox node, a session books **no vCPU and no CPU millicores** in the node ledger.
- It skips the vCPU budget and the physical CPU budget.
- Each VM keeps its own `cpu.max`, its vCPU count × 100%, so no session takes more than its vCPUs.
- Under contention the kernel shares CPU by cgroup weight: sessions slow down, and none is refused.
- Node CPU pressure becomes a metric and an alert (§8), not an admission gate.

**Why:** the owner's decision. Sessions are mostly idle, and CPU contention degrades latency where memory contention kills processes (the reasoning ADR-909 gives for keeping RAM un-overcommitted).

### 3. No count caps below memory

- **Node VM count.** `compute_nodes.max_concurrency` does not apply to sessions on a sandbox node. The hard limit is the jailer uid range (20000–29999, 10,000 VMs per node).
- **agentd.** The per-replica session cap becomes a setting, `FAAS_AGENTD_SANDBOX_CONCURRENCY` (default 64, max 4,000), rendered by `agentd_service` as `faas_agentd_sandbox_concurrency`. A deployment sizes it to its sandbox nodes.

### 4. Measured charge and reservation for sessions

These terms replace `ram_mb + 8` for a session on a sandbox node. They have the same form as ADR-20261027090015 §3.

**Charge**, the ADR-909 term, with Σ charges ≤ ceiling × (1 − `SandboxThawHeadroomPercent`):

| Session state | Charge |
|---|---|
| running or frozen | max(anon + shmem of its VM cgroup, `SandboxChargeFloorMB`) + 8 MB |
| compressed (§5) | anon + shmem + zswap pool bytes of its cgroup + 8 MB |
| admitted, no sample yet | `SandboxStartChargeMB` + 8 MB |

The charge is capped at `ram_mb` + 8 MB.
- Host page cache (`file`) is excluded: it's reclaimable, and finding 4 shows it overstates a session by up to 450 MB.
- vmmd already samples each VM's `memory.stat` for the agent charge. Session VMs are added to that sample, keyed by `SandboxInstanceID`.

**Reservation**, the ADR-909 overcommit term:

> Σ(reservation + 8) ≤ `MeasuredAdmissionMaxOvercommitPercent` × ceiling

Here reservation = min(`ram_mb`, max(`SandboxReservationFloorMB`, current charge − 8)). A session's reservation follows its charge up, and falls back once reclaim (§5) brings the charge down. With the floor at 256 MB, the bound allows about 950 sessions on a 100,238 MB node.

**Unchanged:**
- `memory.max = ram_mb + 8 + 24` (`api.AppVMMemoryMaxMB`): no session can exceed its configured RAM.
- Billing: plan RAM per running second (§4.7). Admission changes, not what the customer pays.

**Invariant 2 for sandbox nodes:**
- Σ session charges ≤ ceiling × (1 − headroom);
- Σ(reservation + 8) ≤ `MeasuredAdmissionMaxOvercommitPercent` × ceiling;
- the eviction ladder (§5) runs above the ceiling.

Its property tests are amended, not deleted, and CLAUDE.md is updated when this is accepted.

### 5. Reclaim ladder

Finding 2 makes reclaim the condition for density. Without it, a node of sessions that have each done some work holds about 180. vmmd runs these steps on a sandbox node in order; each is behind its own switch.

1. **Drop clean page cache on freeze.** When a session freezes after `SandboxIdleFreezeSec` (30 s), guest-init first drops the guest's clean page cache (`drop_caches=1`), and free page reporting returns the pages. It needs §6's fix to report reliably.
   - **Cost:** the next command after a freeze re-reads its files from the drive. That's local NVMe, and often still in the host's page cache.
   - **Target:** a session that did work falls from ~550 MB to its used memory, plus guest kernel overhead, about 150–200 MB.
2. **Compress frozen sessions.** A session frozen for `SandboxCompressAfterSec` is compressed while the node's measured charge is above `SandboxCompressWatermarkPercent` of the ceiling. Longest-frozen sessions go first.
   - It uses ADR-906 decision 6's memory-only swap (`frozenSwapReady`: zswap on, `memory.zswap.writeback=0`), with `memory.reclaim` and `memory.swap.max` closed before resume.
   - **Tenant memory never reaches a disk through swap.**
   - Expected: tens of MB per session (ADR-20261027090015 §1 measured 21–36 MB for agent runs). §6 confirms it for sessions.
3. **Pause idle sessions to a snapshot.** Above `SandboxPressurePauseWatermarkPercent`, the longest-idle sessions pause to a snapshot and free all their memory.
   - This is ADR-20261122132055's pause capture, extended from persistent sessions to ephemeral ones on sandbox nodes.
   - Their next call resumes them by implicit resume (ADR-20261122132055 §1), and paused seconds are not billed.
   - The snapshot is a session capture under the snapshot contract (ADR-171, ADR-481). It's on disk the way every snapshot is. This is not swap.
4. **Stop admitting.** New sessions queue (`AgentRunQueuedPerAccount`) until reclaim makes room.
5. **Evict only on memory PSI or MemAvailable below the ADR-909 floor.** Before anything is lost, pause the newest running sessions, which have the least state. Evict (end) a session only when its pause capture fails.

### 6. Owed before turning on

Each check runs on bhs-3, or a sandbox node of the same class, with its results recorded here:

| Check | Pass |
|---|---|
| Free page reporting: after a guest `drop_caches`, host anon falls by ≥ 80% of what the guest freed within 30 s | Fix the defect in finding 3 first (Firecracker discard, reporting order or guest config) |
| Warm sandbox snapshot sharing: 20 sessions restored from one warm snapshot | Per-session private memory ≤ 60% of a cold boot's, with `Shared_Clean` covering the snapshot pages |
| Compression of a frozen session that ran the build workload | Charge after compression ≤ 120 MB; resume to the first exec answer ≤ 500 ms p95 |
| Drop-cache cost: first command after a freeze in a session that built | ≤ 1 s added p95 |
| Density soak: 500 sessions, 10% active at once, 30 minutes | No eviction; memory PSI some avg10 < 10%; Σ charges below the ceiling minus the headroom |

### 7. Warm snapshots on sandbox nodes

`FAAS_SCHEDD_SANDBOX_SNAPSHOTS=1` becomes the default on sandbox nodes once §6's sharing check passes. Sessions restore from a warm snapshot of their shape. The snapshot file is bind-mounted into each jail and mapped copy-on-write (`mem_backend` File), so its clean pages are held once per node. Cold boot stays the fallback (ADR-005).

## Capacity

The table shows charges on a 100,238 MB ceiling with a 10% headroom (90,214 MB usable). Mix: 10% of sessions active, 40% idle and never used, 50% idle after doing work.

| Session | Charge each | Sessions | Total |
|---|---|---|---|
| Active (build, install, browser) | ~570 MB | 50 | 28,500 MB |
| Idle, never used | ~96 MB | 200 | 19,200 MB |
| Idle after work, cache dropped (§5.1) | ~180 MB | 250 | 45,000 MB |
| **Total, without compression** | | **500** | **92,700 MB** (just over) |
| Idle after work, compressed (§5.2) instead | ~60 MB | 250 | 15,000 MB |
| **Total, with compression** | | **500** | **62,700 MB** |

- Without any reclaim, 500 sessions that each did some work need ~285 GB.
- With §5.1 alone, 500 sessions fit only when few are busy.
- With §5.1 and §5.2, 500 fit with room left. §5.3 covers bursts beyond that.

These are estimates from three measured sessions; §6's soak replaces them.

## Limits (`pkg/api/limits.go`, proposed)

| Name | Value | Meaning |
|---|---|---|
| `SandboxChargeFloorMB` | 64 | least charge for a sampled session |
| `SandboxStartChargeMB` | 256 | charge before the first sample |
| `SandboxReservationFloorMB` | 256 | least reservation in the overcommit bound |
| `SandboxThawHeadroomPercent` | 10 | ceiling share kept for sessions growing back after reclaim |
| `SandboxCompressAfterSec` | 120 | frozen time before compression |
| `SandboxCompressWatermarkPercent` | 60 | measured charge share of the ceiling above which compression runs |
| `SandboxPressurePauseWatermarkPercent` | 85 | above this, idle sessions pause to a snapshot |
| `AgentdSandboxConcurrencyMax` | 4,000 | upper bound for `FAAS_AGENTD_SANDBOX_CONCURRENCY` |

## Metrics (§12 additions)

- `sandbox_node_sessions{state="running|frozen|compressed|paused"}`
- `sandbox_session_charge_mb` (histogram, per node)
- `sandbox_reclaim_total{step="drop_cache|compress|pause|evict",outcome}`
- `sandbox_node_cpu_pressure` (PSI cpu some avg10), alerting only

## Rollout

Each step is a PR behind its own switch, off by default. A step goes on in production only after the check that covers it passes.

1. **Owed checks (§6):** the free page reporting defect, and the warm snapshot sharing and compression measurements.
2. **CPU and count gates (§2, §3):** the sandbox-node marker, ledger exemption, `max_concurrency` exemption, and `FAAS_AGENTD_SANDBOX_CONCURRENCY`.
3. **Measured session charge and reservation (§4):** session VMs join vmmd's memory sample.
4. **Reclaim §5.1 and §5.2:** drop cache on freeze; compress frozen sessions.
5. **Pause on pressure (§5.3)** for ephemeral sessions on sandbox nodes.
6. **Production:** mark bhs-3 as a sandbox node, move its apps off, and turn on steps 2–5 in order, with the soak (§6) at the end.

## Rejected alternatives

- **KSM:** cross-tenant page merging is a side channel and costs CPU continuously (ADR-20261027090015).
- **Swap or zswap writeback to NVMe:** tenant memory would reach a disk through swap. ADR-906 decision 6 and the security rules forbid it.
- **A smaller default session:** builds and browsers need the burst. The build above peaked at the 1 GB limit.
- **Raising the overcommit factor and keeping `ram_mb` reservations:** 500 sessions of 1 GB need a factor of ~5. That makes the bound meaningless and ignores what sessions actually hold.
- **Keeping the vCPU budget with a larger overcommit:** the owner chose memory as the only limit. A CPU budget large enough for 500 sessions isn't a limit.

## Open questions

- Should a sandbox node keep a small app reserve, or none? This ADR assumes none.
- Does pause-on-pressure need a per-account fairness rule, so one account's idle sessions are paused before another's?
