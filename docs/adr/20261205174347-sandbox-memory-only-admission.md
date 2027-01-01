# ADR-20261205174347 · Sandbox density: memory is the only admission limit on sandbox nodes

- **Status:** proposed.
- **Date:** 2026-12-05
- **Amends (when accepted), for sandbox sessions only:**
  - ADR-20261027090013 §7: sessions are admitted like agent runs, at `ram_mb + 8`;
  - ADR-909 proposals 1–2, and with them spec §6.2 invariant 2, in the agent-node wording ADR-20261027090015 §3 gives it.
- **Confirms, without change:** ADR-20261027090014 §2 and §3 as the code runs them. The vCPU and CPU budgets already only steer placement (ADR-20261109172421), and no per-node VM count is enforced (§2, §3).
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
3. **Free page reporting returns little of what the guest frees.** The balloon device is attached (virtio device type 5, `virtio_balloon` bound, guest kernel 6.18 with `PAGE_REPORTING` per ADR-907, `page_reporting_order=5`). Across four follow-up runs it returned between 0 and 30% of the memory a guest `drop_caches` freed. Free memory merged into large blocks after the drop, yet host memory didn't move for 40 s. Compacting guest memory and lowering the reporting order to 0 returned more, but not all. Reporting is not a mechanism to build on; the balloon itself is (finding 5).
4. **`memory.current` overstates a session by 400–450 MB of host page cache.** That's the `file` pages from the VM's drive I/O, charged to its cgroup. It's reclaimable, so it must not count as the session's memory. It also sits against `memory.max`: the build peaked at 1,032 MB of a 1,056 MB limit.
5. **Inflating the balloon returns the guest's page cache in about a second.** A session after the Vite build held 551 MB. Inflating its balloon to 850 MiB took about a second; deflating it to 0 afterwards left the host at 142 MB. Deflated pages stay unbacked until the guest touches them, and a rebuild afterwards worked. A balloon on a paused guest doesn't inflate: the squeeze must run before the freeze's pause.
6. **zswap compresses a frozen session about 2.4× (lz4).**
   - Without a squeeze first: 572 MB → 239 MB.
   - After a squeeze: 142 MB → **58 MB** for the whole cgroup, in 0.4 s.
   - Resume: the first command answered in about 1 s, and a full rebuild took 950 ms. That command pulled 283 MB back out of zswap.
   - bhs-3 already has memory-only zswap on `faas-tenant.slice` (`memory.zswap.writeback=0`); ADR-906's `Freeze{Reclaim}` uses it.
7. **Restored VMs are mostly clean snapshot pages.** On bhs-3, restored app VMs hold 70% of their resident memory as clean pages of the snapshot memory file (102 of 152 MB, 57 of 83, 44 of 55). Sessions restored from one warm snapshot would hold those pages once per node.
8. **A third of an active session is base image files.** An active session with a Vite build and a Chromium page held 885 MB. A `mincore` survey of the guest's page cache showed where it came from:
   - Chromium: 212 MB.
   - Node: 65 MB.
   - init, fonts and libraries: about 30 MB.
   - The rest was the session's own writes: npm cache 151 MB, `/work` 101 MB.
   - With the base on pmem with DAX (ADR-908, `rootflags=dax`), those ~310 MB would be read from one host copy per account, not copied into each guest.
9. **zstd compresses squeezed sessions 30% smaller than lz4.** Two squeezed sessions that each ran the build:
   - lz4: 157 MB compressed to 71 MB, 76 MB for the whole cgroup, in 0.41 s.
   - zstd: 153 MB compressed to 50 MB, 54 MB for the whole cgroup, in 0.86 s.
   - The first build after wake took 882 ms with lz4 and 939 ms with zstd.
   - Without a squeeze, zstd needed 5.3 s, past `ReclaimVMMemory`'s 2 s budget. The squeeze must come first.
10. **Squeezing a running session works too.** Right after a build, with no idle time, a squeeze took a session from 547 to 163 MB in about a second. The next build ran 787 ms against ~630 ms without the squeeze, and grew the session back to 344 MB, not 574 MB. This matters because agentd never freezes a session with a call in flight (`inFlight > 0` holds its idle at 0). A long build, a test run or a dev server therefore keeps a session at full size for as long as it runs.
11. **An unused session's floor is ~86 MB, and the squeeze can't lower it.**
    - Inside the guest, ~74 MB is in use: 18 MB page cache, 9 MB slab, 7 MB anon, and 40 MB of the 1 GB reserved for the kernel image and page metadata.
    - The remaining ~12 MB is pages the kernel touched at boot, plus Firecracker itself.
    - Compressing an unused session takes it to **26 MB** with lz4.
    - Sharing a warm snapshot's clean pages (finding 7) is the lever for this floor.

Findings 3–11 come from throwaway sessions on bhs-3 on 2026-12-05. The balloon was driven through each VM's Firecracker API by hand; production goes through vmmd (#8481). Warm sandbox snapshots (`FAAS_SCHEDD_SANDBOX_SNAPSHOTS`) are off in production, so finding 7 uses app VMs. ADR-20261027090015 measured a warm restore cutting Codex's private memory from 335 to 62 MB on a nested host.

## Decision

### 1. Sandbox nodes

A **sandbox node** is an agent-pool node that takes no app placement. It's listed in `FAAS_SCHEDD_AGENT_RUN_NODES` (and `FAAS_SCHEDD_SANDBOX_*` where relevant), and its host settings (zswap sizing, §5.2; pmem, §8) come from the manifest. Admission needs no separate marker: sessions are admitted only on the agent pool already, and §4 applies to every session (`Request.Sandbox`). Other agent runs keep today's rules until a later ADR.

### 2. CPU never gates a session

Already true; no change is needed. Since ADR-20261109172421 the vCPU and physical CPU budgets decide where, never whether: placement prefers a node within them and retries without them (`ignoreCPUBudgets`), and `ledger.Admit` only counts an admission past them in `schedd_cpu_admission_would_refuse_total`.
- Each VM keeps its own `cpu.max`, its vCPU count × 100%, so no session takes more than its vCPUs.
- Under contention the kernel shares CPU by cgroup weight: sessions slow down, and none is refused.
- Node CPU pressure stays a metric and an alert, not an admission gate.

**Why:** the owner's decision. Sessions are mostly idle, and CPU contention degrades latency where memory contention kills processes (the reasoning ADR-909 gives for keeping RAM un-overcommitted).

### 3. No count caps below memory

- **Node VM count.** Already none: placement does not enforce `compute_nodes.max_concurrency`, and vmmd's `MaxSlots` is 10,000, the jailer uid range (20000–29999).
- **agentd.** The per-replica session cap, 64 and hard-coded, was the only count cap. It becomes a setting, `FAAS_AGENTD_SANDBOX_CONCURRENCY` (default 64, max 1,000), rendered by `agentd_service` as `faas_agentd_sandbox_concurrency` when set (#8487). A deployment sizes it to its sandbox nodes. The max is what agentd's 4-connection Postgres pool carries for lease renewals (~100 UPDATEs a second at 1,000); more sessions per replica need a `DaemonMaxConnections` budget for agentd first, or more replicas.

### 4. Measured charge and reservation for sessions

These terms replace `ram_mb + 8` for a session, behind schedd `FAAS_SCHEDD_SANDBOX_MEASURED_CHARGE=1` with measured admission on (#8490). They have the same form as ADR-20261027090015 §3, and are independent of its switch: other agent runs keep it, and with only it on, sessions are charged as before.

**Charge**, the ADR-909 term, with Σ charges ≤ ceiling × (1 − `SandboxThawHeadroomPercent`):

| Session state | Charge |
|---|---|
| sampled (running, frozen or compressed) | max(anon + shmem + file_mapped + zswap pool bytes of its VM cgroup, `SandboxChargeFloorMB`) + 8 MB; amendment 4 also counts unmapped swap cache. file_mapped is the guest memory a VM restored from a snapshot has read but not written: the restore maps the snapshot file privately. |
| admitted, no sample yet | `SandboxStartChargeMB` + 8 MB |

The charge is capped at `ram_mb` + 8 MB.
- Host page cache (`file`) is excluded: it's reclaimable, and finding 4 shows it overstates a session by up to 450 MB.
- vmmd reports the figure as `InstanceStats.charge_bytes` from each VM's `memory.stat`, forwarded on the capacity stream (#8488). schedd keeps it per VM for every VM, VMs without an instances row included (`Reader.VMCharge`), and uses `memory.current` for a VM whose vmmd predates the field.
- The start charge covers a session only while its VM may still be booting: admitted after the latest sample, or within `SandboxStartChargeGraceSec` (30 s) before it. A session the samples still miss after that, and every session while the samples are stale, is charged `ram_mb` + 8 MB, because the node measurement never includes it.
- vmmd streams to its own schedd only, so samples reach the schedd local to the session's node. Production admits sessions on the control-plane schedd, which places them on the pool node, so the pool node's schedd publishes each VM's charge in its node memory report (ADR 20261101091815) and the admitting schedd reads them (amendment 1). Without fresh published charges the admitting schedd has none of the node's VMs, and charges them `ram_mb` + 8 MB once their start grace ends.
- The placement chooser uses the same terms (start charge, ceiling less the headroom), so it never picks a node Admit then refuses.
- Without a fresh node measurement, the node falls back to reservations and every session counts at `ram_mb` + 8 MB again.

**Reservation**, the ADR-909 overcommit term:

> Σ(reservation + 8) ≤ `MeasuredAdmissionMaxOvercommitPercent` × ceiling

Here reservation = min(`ram_mb`, `SandboxReservationFloorMB`), fixed at admission. With the floor at 256 MB, the bound allows about 950 sessions on a 100,238 MB node. A reservation that follows the charge is left for later: the ledger books a reservation once, and the charge already holds Σ charges under the ceiling.

**Thaw headroom.** A frozen or squeezed session grows back when it resumes, with no admission. A new session is admitted only while the node's measured figure plus its start charge stays within ceiling × (1 − `SandboxThawHeadroomPercent`).
- 10% of a 100,238 MB ceiling is ~10 GB. A resumed session grows by ~300–500 MB (findings 6 and 10), so the headroom covers 20–35 sessions resuming at once: 2–4% of a full node.
- More simultaneous resumes than that push the node past its ceiling, into §5.3 (pause to snapshot) and §5.5. The headroom is a guess until §6's soak measures peak concurrent resume growth. If the soak fails, the headroom is sized from that measurement (concurrent resumes × growth per resume), not raised blindly.
- The headroom binds new sessions only. A sandbox node runs no apps (§1), so the other admissions that could take it are agent runs on the same pool and prewarm captures. Agent runs are not placed on sandbox nodes in the target deployment, and a capture runs only below `SandboxPrewarmMaxResidencyPct` (50%) of the ceiling. A node that mixes agent runs and sessions needs the headroom node-wide; that is left to the ADR that opens mixed nodes.
- Prewarm captures stay charged at `ram_mb` + 8 MB: they are short, and charging them in full errs safe.

**Unchanged:**
- `memory.max = ram_mb + 8 + max(24, ram_mb/32)` (`api.AppVMMemoryMaxMB`): no session can exceed its configured RAM.
- Billing: plan RAM per running second (§4.7). Admission changes, not what the customer pays.

**Invariant 2 for sandbox nodes:**
- Σ session charges ≤ ceiling × (1 − headroom);
- Σ(reservation + 8) ≤ `MeasuredAdmissionMaxOvercommitPercent` × ceiling;
- the eviction ladder (§5) runs above the ceiling.

Its property tests are amended, not deleted, and CLAUDE.md is updated when this is accepted.

### 5. Reclaim ladder

Finding 2 makes reclaim the condition for density. Without it, a node of sessions that have each done some work holds about 180. vmmd runs these steps on a sandbox node in order; each is behind its own switch.

1. **Squeeze the balloon before the freeze** (finding 5; #8481, `FAAS_SANDBOX_FREEZE_RECLAIM`). When a session freezes after `SandboxIdleFreezeSec` (30 s), vmmd first inflates its balloon and then deflates it.
   - Sandbox session balloons boot with statistics every 5 s, so vmmd knows the guest's free memory and page cache.
   - **Target:** the guest's available memory (`available_memory`, its MemAvailable) − 64 MiB. Page cache in the balloon's `disk_caches` also counts shmem and tmpfs, which a guest without swap cannot free: a target built from it would push the guest into reclaiming a running build's executable pages. MemAvailable counts only free memory and reclaimable cache and slab. The balloon driver allocates without retrying or invoking the OOM killer, and the balloon boots with deflate-on-OOM, so a target the guest cannot meet stops short rather than killing anything.
   - vmmd waits up to 3 s for the guest to fill the balloon, then deflates it.
   - A request that arrives meanwhile keeps the guest running. A VM without balloon statistics, such as an older capture, freezes without a squeeze.
   - **Cost:** the next command re-reads its files, from the host's page cache or local NVMe. Measured: a rebuild ran in 950 ms after squeeze and compression.
   - **Result:** a session that did work falls from ~550 MB to ~140 MB.
   - **Running sessions** (finding 10). With the same switch, vmmd also squeezes a running session every `SandboxRunningSqueezeSec` (120 s; #8481).
     - It runs in the session's control loop, so it never overlaps a freeze, and it skips a frozen VM.
     - A session that keeps building holds ~350 MB on average, not ~570 MB.
2. **Compress frozen sessions** (finding 6). The same switch makes the freeze reclaim the paused guest into ADR-906 decision 6's memory-only swap: `frozenSwapReady` (zswap on, `memory.zswap.writeback=0`), then `memory.reclaim`, with `memory.swap.max` closed again before resume.
   - **Tenant memory never reaches a disk through swap.**
   - **Result:** ~58 MB per worked session after the squeeze (lz4), first command after resume ~1 s.
   - **Compressor:** sandbox nodes use zstd (finding 9: 54 MB per worked session, 26 MB → ~20 MB per unused one). App nodes keep lz4 for the frozen tier's fast thaws. The compressor is host-wide, and a sandbox node runs no apps (#8482).
   - #8481 compresses on every sandbox freeze. A later step may compress only above `SandboxCompressWatermarkPercent`, if resume latency matters more than headroom.
   - **Node sizing:** zswap holds a swap slot for every page it stores, even with writeback off. A sandbox node therefore needs:
     - a swapfile at least as large as the uncompressed memory of its frozen sessions, about 65 GB for 500 sessions of ~130 MB. It is allocated on disk but never written.
     - `faas_zswap_tenant_max` above the compressed total, about 30 GB for 500 sessions. bhs-3 has 8 GiB.
     - `max_pool_percent` covering the same, 25% of a 128 GB node = 32 GB.
     - The zswap role and the sandbox-node manifest set these.
3. **Pause idle sessions to a snapshot.** Above `SandboxPressurePauseWatermarkPercent`, the longest-idle sessions pause to a snapshot and free all their memory.
   - This is ADR-20261122132055's pause capture, extended from persistent sessions to ephemeral ones on sandbox nodes.
   - Their next call resumes them by implicit resume (ADR-20261122132055 §1), and paused seconds are not billed.
   - The snapshot is a session capture under the snapshot contract (ADR-171, ADR-481). It's on disk the way every snapshot is. This is not swap.
4. **Stop admitting.** New sessions queue (`AgentRunQueuedPerAccount`) until reclaim makes room.
5. **Evict only on memory PSI or MemAvailable below the ADR-909 floor.** Before anything is lost, pause the newest running sessions, which have the least state. Evict (end) a session only when its pause capture fails.

### 6. Owed before turning on

Each check runs on bhs-3, or a sandbox node of the same class, with its results recorded here:

| Check | Pass | Status (2026-12-05) |
|---|---|---|
| Page cache returned on freeze | After the squeeze, host anon of a session that built ≤ 200 MB | **Met by hand** (finding 5: 142 MB). Free page reporting failed it (finding 3), so §5.1 uses the balloon. Repeat through vmmd once #8481 is on. |
| Compression of a frozen session that ran the build workload | Charge after compression ≤ 120 MB; first exec answer after resume ≤ 1 s p95 | **Charge met** (58 MB). Resume ~1 s in two runs; needs a p95 from the soak. |
| Warm sandbox snapshot sharing: 20 sessions restored from one warm snapshot | Per-session private memory ≤ 60% of a cold boot's, with `Shared_Clean` covering the snapshot pages | **Met** (2026-12-22, `TestMetalSandboxWarmSnapshotSharing`, nested KVM test node, guest 6.18.69, Firecracker 1.17, 1 GB registries sessions): 11 MB private against 88 MB cold when idle (12%), with 72 MB `Shared_Clean`; 78 against 152 MB (51%) after running node and writing 16 MB. |
| pmem/DAX base for sessions (§8) | An active Chromium + Vite session's anon falls by ≥ 250 MB against virtio-blk | Estimated from finding 8. Owed: `test-metal`, then a sandbox node with `FAAS_PMEM_BASE_DIR` on. |
| Density soak: 500 sessions, 10% active at once, 30 minutes | No eviction; memory PSI some avg10 < 10%; Σ charges below the ceiling minus the headroom | Owed |

### 7. Warm snapshots on sandbox nodes

`FAAS_SCHEDD_SANDBOX_SNAPSHOTS=1` becomes the default on sandbox nodes once §6's sharing check passes. Sessions restore from a warm snapshot of their shape. The snapshot file is bind-mounted into each jail and mapped copy-on-write (`mem_backend` File), so its clean pages are held once per node. Cold boot stays the fallback (ADR-005).

### 8. Base image on pmem for sessions

Sandbox nodes run with ADR-908's pmem base (`FAAS_PMEM_BASE_DIR`), which is off on bhs-3 today.
- **How it works:** the read-only base is attached as a pmem device and mounted with DAX. Guests read Chromium, Node and the libraries straight from one host copy per account, not into their own page cache.
- **Saving:** about 310 MB of an active session (finding 8).
- **Isolation is unchanged:** the copy stays per account (ADR-908), so no two accounts map the same pages.
- **Cost:** none for sessions under `pmemEligible`, which needs a lease with an `AccountID` that is neither a builder nor networkless. Sessions carry the account, so a networked session qualifies.
- **Before switch-on:**
  - confirm it with `test-metal` on a native host;
  - check that warm snapshots and pause captures restore with the pmem device;
  - then turn it on per sandbox node. Turning it on restarts vmmd, which quarantines that node's running VMs, so do it while the node has no apps and is drained.

## Capacity

Two §4 bounds limit a node with a 100,238 MB ceiling:
- **Charge:** Σ charges ≤ 90,214 MB (10% headroom). Each session is charged max(memory, 64) + 8 MB, so a sampled session costs at least 72 MB.
- **Reservation:** Σ(256 + 8) ≤ 250% of the ceiling, so at most **~950 sessions**, whatever their memory.

The table shows §4 charges for 500 sessions, with the measured memory in brackets. Mix: 10% of sessions active, 40% idle and never used, 50% idle after doing work.

| Configuration | Active (50) | Idle, never used (200) | Idle after work (250) | **Charged for 500** | Average charge |
|---|---|---|---|---|---|
| No reclaim (today) | 578 (570) MB | 104 (96) MB | 558 (550) MB | **189,200 MB** (does not fit) | 378 MB |
| Freeze squeeze only (§5.1) | 578 (570) MB | 104 (96) MB | 158 (150) MB | **89,200 MB** | 178 MB |
| + lz4 compression (§5.2) | 578 (570) MB | 72 (40) MB | 72 (60) MB | **61,300 MB** | 123 MB |
| + running squeeze (§5.1) and zstd (§5.2) | 358 (350) MB | 72 (20) MB | 72 (54) MB | **50,300 MB** (35,000 measured) | 101 MB |
| + pmem base (§8) and warm snapshots (§7) | ~258 (~250) MB (est.) | 72 (~15) MB | 72 (~50) MB | **~45,300 MB** | ~91 MB |

- With everything in #8481 and #8482 (row 4), 500 sessions are charged 50 GB, 56% of the usable 90 GB, and hold 35 GB.
- At the same mix, the charge bound allows about **890 sessions** (90,214 / 101 MB). The reservation bound (~950) is close behind.
- With §7 and §8 the charge bound passes 950, so the reservation bound decides: about **950 sessions**.
- Past that, the 64 MB charge floor and the 256 MB reservation are the levers. Lowering either needs §6's soak to show the extra sessions are safe.
- §5.3 covers bursts of active sessions beyond the headroom.

Rows 1–4 come from measured sessions (findings 5, 6, 9, 10, 11; one to three sessions each); row 5 is an estimate. The mix is an assumption; §6's soak replaces both.

## Limits (`pkg/api/limits.go`)

| Name | Value | Meaning |
|---|---|---|
| `SandboxRunningSqueezeSec` | 120 | interval between squeezes of a running session (added in #8481) |
| `SandboxChargeFloorMB` | 64 | least charge for a sampled session (#8490) |
| `SandboxStartChargeMB` | 256 | charge before the first sample (#8490) |
| `SandboxStartChargeGraceSec` | 30 | how long after admission a session the samples miss keeps the start charge before it counts `ram_mb` + 8 (#8490) |
| `SandboxReservationFloorMB` | 256 | a session's reservation, at most `ram_mb` (#8490) |
| `SandboxThawHeadroomPercent` | 10 | ceiling share kept for sessions growing back after reclaim (#8490) |
| `SandboxCompressWatermarkPercent` | 60 | later step (§5.2): measured charge share of the ceiling above which compression runs; #8481 compresses on every freeze |
| `SandboxPressurePauseWatermarkPercent` | 85 | above this, idle sessions pause to a snapshot |
| `AgentdSandboxConcurrencyMax` | 1,000 | upper bound for `FAAS_AGENTD_SANDBOX_CONCURRENCY` (#8487) |

## Metrics (§12 additions)

- `sandbox_node_sessions{state="running|frozen|compressed|paused"}`
- `sandbox_session_charge_mb` (histogram, per node)
- `sandbox_reclaim_total{step="squeeze|compress|pause|evict",outcome}`
- `sandbox_node_cpu_pressure` (PSI cpu some avg10), alerting only

## Rollout

Each step is a PR behind its own switch, off by default. A step goes on in production only after the check that covers it passes.

1. **Reclaim §5.1 and §5.2:** the balloon squeeze and compression on freeze (#8481, `FAAS_SANDBOX_FREEZE_RECLAIM`), plus zswap sizing for sandbox nodes (zswap role and manifest).
2. **Count gate (§3):** `FAAS_AGENTD_SANDBOX_CONCURRENCY` (#8487). §2 and the node VM count need no change.
3. **Measured session charge and reservation (§4):** vmmd `charge_bytes` and schedd's per-VM sample of every VM (#8488), then the ledger terms behind `FAAS_SCHEDD_SANDBOX_MEASURED_CHARGE` (#8490).
4. **pmem base for sessions (§8):** the metal check, then `FAAS_PMEM_BASE_DIR` on sandbox nodes.
5. **Pause on pressure (§5.3)** for ephemeral sessions on sandbox nodes.
6. **Production:** mark bhs-3 as a sandbox node, move its apps off, and turn on steps 1–5 in order, with the soak (§6) at the end. Step 1 can go on before the rest: admission still books `ram_mb + 8`. It shrinks frozen sessions, and it also squeezes running sessions every `SandboxRunningSqueezeSec`, which costs an active build some latency (finding 10: 787 ms against ~630 ms).

## Rejected alternatives

- **KSM:** cross-tenant page merging is a side channel and costs CPU continuously (ADR-20261027090015).
- **Swap or zswap writeback to NVMe:** tenant memory would reach a disk through swap. ADR-906 decision 6 and the security rules forbid it.
- **Free page reporting with a guest `drop_caches` on freeze:** measured to return 0–30% of the freed memory (finding 3). The balloon squeeze is deterministic and needs no guest cooperation.
- **A smaller default session:** builds and browsers need the burst. The build above peaked at the 1 GB limit.
- **Raising the overcommit factor and keeping `ram_mb` reservations:** 500 sessions of 1 GB need a factor of ~5. That makes the bound meaningless and ignores what sessions actually hold.
- **Keeping the vCPU budget with a larger overcommit:** the owner chose memory as the only limit. A CPU budget large enough for 500 sessions isn't a limit.

## Open questions

- Should a sandbox node keep a small app reserve, or none? This ADR assumes none.
- Is a fixed thaw headroom enough, or should admission also count how many sessions sit reclaimed, since those are what can grow back at once (§4)?
- Does pause-on-pressure need a per-account fairness rule, so one account's idle sessions are paused before another's?

## Amendment 1 (2026-12-06): per-VM charges reach the admitting scheduler

**Finding.** On production (rc.398) the control-plane schedd admits every sandbox session and places it on bhs-3 (`FAAS_SCHEDD_AGENT_RUN_NODES`), but vmmd on bhs-3 streams its per-VM stats only to bhs-3's schedd. With the switch on the control plane, every session would go unsampled and be charged `ram_mb` + 8 MB after `SandboxStartChargeGraceSec`. With it on bhs-3, nothing changes, because bhs-3's schedd doesn't admit sessions. Measured on 2026-12-06, a session that did work fell from 1030 MB to 78 MB once frozen and compressed. The control plane couldn't see it.

**Decision.** With `FAAS_SCHEDD_SANDBOX_MEASURED_CHARGE=1`, a schedd that owns a node publishes each VM's charge with its node memory report, every `NodeMemoryReportSeconds`:
- `node_memory_reports.vm_charge_mb` maps instance id to MB;
- `vm_charge_at` is when vmmd's stats were read.

A schedd charging sessions on a peer node uses the published charges, if `vm_charge_at` is at most `NodeMemoryPeerMaxAgeSeconds` old. Otherwise it uses its own reading, as before. Charges, grace and fallbacks are unchanged. The switch goes on both the pool node's schedd, which publishes, and the admitting schedd.
- Freshness is judged by `vm_charge_at`, not `measured_at`. A previous schedd still upserts the row without the new columns, so it leaves the old charges in place. Those age out instead of looking fresh.
- A node with no VMs publishes an empty set, so its new sessions keep the start charge within the grace.
- The control plane's sandbox charges are at most ~6 s staler than local samples (2 s vmmd tick, 2 s report, 2 s read). That gap is well inside the 30 s grace and the 10% thaw headroom.

**Rejected (amendment 1).** Moving sandbox admission to the pool node's schedd. That would change which schedd admits and owns agent runs, and it would need separate routing for each pool node. The report path already carries node memory between schedulers.

## Amendment 2 (2026-12-07): sessions share compute nodes with apps, and yield CPU to them

**Owner decision (2026-12-06):** no separate sandbox nodes; apps and sandbox sessions work together on the same compute nodes. This ADR's "sandbox node" now means any compute node that hosts sessions. §4's measured charge and 90% stop for new sessions keep memory headroom for app wakes.

**Finding.** A session runs as an execution guest: it keeps its `cpu.max` quota (`CPUMillicores`), but its `cpu.weight` is its memory's (`SizeCPUWeight`), the same as an app instance of the same size. Under CPU contention, a session's `npm install` or build takes as large a share as an app's wake or requests.

**Why not a lower per-VM weight.** Compute nodes run with flat tenant cgroups off (`vmmd_flat_tenant_cgroups: false`), so each VM sits in its plan's sub-slice and the kernel first splits the tenant slice evenly between the sub-slices. A session's per-VM weight competes only with VMs of its own plan, so a Pro session's install would still take as much CPU from Hobby apps as before.

**Decision.** With `FAAS_SANDBOX_CPU_SLICE` on (group_vars `vmmd_sandbox_cpu_slice`), vmmd launches every sandbox session VM in `faas-tenant-sandbox.slice`, a sibling of the plan sub-slices inside `faas-tenant.slice` and its memory fence. `roles/systemd_slices` creates it with `CPUWeight=2` (`api.SandboxSliceCPUWeight`), an eighth of each plan sub-slice's 16 (`api.TenantPlanSliceCPUWeight`).
- Under contention all sessions together hold that share, whatever their plans and number. With one busy plan sub-slice, sessions get 2/18 of the tenant CPU, close to the 10/110 borrowed builds get against tenants. Inside the slice, sessions share by their memory's `SizeCPUWeight`, as before.
- Quotas are unchanged, and an idle host still lets a session use its whole quota. CPU still never gates admission (§2).
- **Starts keep their speed.** While any session starts, vmmd raises the slice to `api.SandboxSliceStartupCPUWeight` (16, one plan sub-slice) and writes 2 back when the last start is done. A start runs from the wake (cold boot, warm or pause-capture restore, readiness, template commands) through the workspace unpack, browser profile and recorder, up to the session's `booted` event.
  - Each start holds the boost for at most `api.SandboxStartBoostMax` (30 s), so a start whose ready command never succeeds cannot keep the slice at a plan's share. A user who starts sessions without pause can still keep it up; per-account session caps bound how many run.
  - vmmd writes the constant, not a value it read, so a vmmd that died mid-start leaves no lasting boost; a systemd reload also writes 2. A failed boost write is retried by the next overlapping start.
  - While the boost is up, running sessions share it too.
- **Warm snapshot captures** are platform work with fixed deadlines (`agentRunReadyWindow`, the browser prewarm). They launch in their plan's sub-slice as before.
- **Release order.** The switch is off in vmmd's code and in group_vars. `systemd_slices` creates the slice on every node; turn the switch on only after every compute node runs a vmmd that reads the slice. A host without the slice keeps sessions in their plan's sub-slice. Sessions already running keep their cgroup until they next wake.
- Adoption, native process recovery, the orphan cgroup reaper, the per-VM stats reader and leakcheck all look in the new slice.
- **Rollback.** An older vmmd does not look in the slice. Before rolling vmmd back past this release, turn the switch off and let the sessions in the slice end.
- **Flat tenant cgroups.** With them on, the switch has no effect: the slice would compete with per-VM weights (`ram_mb / 16`, thousands on a full host), and both its weights would need resizing first.
- `TestSandboxSliceWeightsMatchAPI` keeps the unit's `CPUWeight=2` and the role's plan sub-slice default equal to the `pkg/api` constants.

## Amendment 3 (2026-12-20): reclaim only above a watermark

**Finding.** §5.2 left "compress only above `SandboxCompressWatermarkPercent`" as a later step, and #8481 squeezes and compresses on every sandbox freeze. Production (bhs-3, 13 h, 21 sessions, 2026-12-20) paid that on a node whose tenant memory was 97% free: 2 GB sessions hit the 3 s squeeze cap and then spent 1.5–2.0 s in `memory.reclaim`.

Measured on the test host (`TestMetalSandboxFreezeReclaimBench`, Firecracker 1.17, guest kernel 6.18.54, zswap zstd, memory-only swap; a nested KVM guest shared with other work, so modes were interleaved and only the comparison holds; n=5, median (min–max)):

| | pause only | squeeze + reclaim |
|---|---|---|
| 1 GB session: freeze | 2 ms (2–3) | 2698 ms (2453–3104) |
| host CPU per freeze | 1 ms | 2311 ms (2166–2822) |
| charge after | 430 MB | 18 MB |
| first request after thaw | 3 ms (2–4) | 119 ms (105–133) |
| re-read of the workspace after thaw | 3 ms (3–4) | 645 ms (599–667) |
| guest CPU for the thaw | 55 ms | 702 ms |
| 2 GB session: freeze | 2 ms (2–5) | 3383 ms (2759–3491) |
| charge after | 495 MB | 18 MB |
| first request after thaw | 5 ms (3–8) | 123 ms (111–201) |

Reclaiming anon pages only (`swappiness=200`), to keep the drive's host page cache, was no better: 1 GB 986 ms (714–3115), 2 GB 2653 ms (2000–3055). The time is compression, not page cache.

**Decision.** `FAAS_SANDBOX_RECLAIM_WATERMARK_PERCENT` (vmmd; group_vars `vmmd_sandbox_reclaim_watermark_percent`, 0..`api.SandboxReclaimWatermarkPercentMax` = 80). With it above 0, vmmd squeezes and compresses sessions only while `faas-tenant.slice`'s charged memory (anon + shmem + file_mapped + zswap from its `memory.stat`, §4's charge for the whole slice) is at least that percent of the node's admission ceiling.
- Below the watermark a freeze only pauses the guest, and running sessions are not squeezed every `SandboxRunningSqueezeSec`.
- A session frozen below the watermark is remembered. Each session's squeeze tick checks the watermark, and once the node is above it the session is compressed where it sits, still frozen (`Manager.CompressFrozen`; a session that thawed meanwhile is left alone).
  - A paused guest cannot be squeezed, so it keeps its page cache and one pass stops at the 2 s reclaim budget: measured on the same host, a worked 1 GB session went from 428 to 64 MB (59–71) and a 2 GB one from 497 to 122 MB (46–137), against 18 MB with the squeeze. A pass that used its whole budget is followed by another at the next tick, up to 4 passes per freeze, so a session whose memory does not compress stops costing CPU.
  - Its first request after the thaw took 94–111 ms and the workspace re-read 28 ms, against 113 ms and 400–650 ms after a squeeze: the guest's own page cache came back from zswap instead of from the drive.
- The slice's `memory.stat` unreadable, or no admission ceiling, reclaims as before.
- 0 keeps #8481's behaviour: reclaim on every freeze. It is the default in code and in group_vars; 60 (`SandboxCompressWatermarkPercent` in §5.2's table) is the proposed value and setting it is the owner's call.

**What it costs.** Below the watermark a frozen session is charged its working size (430–495 MB above, against 18 MB), so the node reaches the watermark with fewer sessions. From there each idle session gets its first compression within one squeeze tick (`SandboxRunningSqueezeSec`, 120 s), and ends larger than a squeezed one (64–122 MB against 18 MB after one pass). The 90% stop for new sessions (§4) and the pressure pause above `SandboxPressurePauseWatermarkPercent` are unchanged; the cap at 80 keeps the reclaim ahead of both.

**Rejected (amendment 3).**
- A lower squeeze target (host-backed pages instead of `MemAvailable`): the squeeze is 0.3–0.6 s of the 2.7–3.4 s; the compression is the rest.
- Anon-only reclaim: measured above, no gain.
- Compressing in the background right after every freeze: the same CPU, spent on a node with nothing to gain from it.

**Known gap (amendment 3), closed by amendment 7.** The compression still owed to a session frozen below the watermark is kept in memory by that session's `RunSandbox` stream. If the stream ends or vmmd restarts before the node rises above the watermark, the session stays uncompressed, and charged at its working size, until its next freeze. The fix is a pass over frozen sessions owned by the manager instead of by each stream.

## Amendment 4 (2026-12-20): the charge counts swap cache the compressed pool refused

**Context.** The tenant slice's swap is memory only (`memory.zswap.writeback=0`). A page zswap cannot shrink (a downloaded archive, an image, random bytes in the guest's page cache) is refused by the pool, and with no device to write it to it stays in memory as swap cache: unmapped, so `memory.stat`'s `anon` does not count it, and not in `zswap` either. §4's charge, anon + shmem + file_mapped + zswap, therefore read a frozen session as lighter than it was, and measured admission (ADR-909) admitted against the lower figure.

Measured on the test host (`TestMetalSandboxFreezeReclaimBench`, `FAAS_TEST_SANDBOX_BENCH_WORK=light`: a 1 GB session that cached a 100 MB file of random bytes, frozen with squeeze and reclaim): §4's sum 20 MB; `memory.current` 129 MB, of which `inactive_anon` and `swapcached` 100 MB; nothing written to a swap device. On production (bhs-3, the same day) a session read 35 MB by §4's sum and held 56 MB, and a test session that cached the same file froze to about 150 MB in vmmd's own log.

The squeeze does not remove such pages when the guest has free memory to spare: the balloon's target is `MemAvailable` less the headroom, and a guest whose free memory alone covers it is never pressed to drop its page cache.

**Decision.** A VM's anonymous and shmem pages are the larger of `anon + shmem` and `active_anon + inactive_anon`; the charge is that plus `file_mapped` plus the zswap pool (`leakcheck.StatCharge`, used for each VM's charge and for amendment 3's watermark). The anon LRU lists hold every anonymous, shmem and swap cache page once, mapped or not; the larger of the two is taken because pages a reclaim pass has isolated are briefly on neither list. A running VM reads as before.

**What it costs.** Frozen sessions that hold incompressible data are charged what they hold, so a node admits fewer of them than it did on paper. No plan limit, bill or metric name changes.

## Amendment 5 (2026-12-20): drop the guest's page cache before the squeeze

**Context.** Amendment 4 charges a frozen session the incompressible cache it holds; this removes it. The squeeze presses a guest to drop its page cache only when its free memory is below the balloon's target (`MemAvailable` less the headroom), so a lightly used session keeps all of its cache through the freeze.

Measured on production (bhs-2, one 1 GB session, a 100 MB file of random bytes cached, five idle freezes each way, alternating; the cache was dropped per file from inside the guest):

| | cache kept | cache dropped | warm |
|---|---|---|---|
| frozen `memory.current` | 149–162 MB | 38–51 MB | |
| reclaim | 2.1–2.3 s | 0.45–0.55 s | |
| `node -e 0` after the thaw | 82–153 ms | 148–178 ms | 20–28 ms |
| re-read of the file after the thaw | 9–24 ms | 46–49 ms | 1.2–1.8 ms |
| a process spawn after the thaw | 1.9–3.4 ms | 2.5–2.8 ms | 0.5–0.7 ms |

On the test host the same session froze to 25 MB in place of 129 MB, and its re-read took about 540 ms in place of 11–14 ms: nested virtualization overstates the cost.

**Decision.** `FAAS_SANDBOX_FREEZE_DROP_CACHES` (vmmd; group_vars `vmmd_sandbox_freeze_drop_caches`, off). With it on, a freeze that squeezes and compresses first writes 1 to the guest's `/proc/sys/vm/drop_caches`, as root over the session's sandbox port (`FreezeOptions.DropCaches`, `JailerVMM.DropGuestCaches`).
- It runs only on a freeze that reclaims, so with amendment 3's watermark set the cache is dropped only while the node is above it.
- A `sync` runs first, for at most 2 s. Only clean pages can be dropped, and a file written shortly before the session went idle is still dirty at the freeze (the guest's flusher writes pages 30 s old, every 5 s): without the sync a session on the test host that had just written a 100 MB file kept 97 of its 121 MB. The sync is bounded because one over much dirty data could outlast the freeze; what it has not written by then stays cached.
- The sync and the drop together have 3 s. A drop that fails or times out is logged and the freeze goes on with the cache kept; a call that arrives meanwhile refuses the freeze, as during the squeeze.
- Only sandbox session guests: an app VM has no sandbox port. The running-session squeeze (§5.1) does not drop caches.

**What it costs.** The session's first file reads after a thaw come from its drives again: about 70 ms on a first `node` start and about 30 ms per 100 MB re-read in the table above. Turning it on is the owner's call.

**Rejected (amendment 5).**
- A smaller squeeze headroom: 16, 32 and 64 MiB all froze a worked session to 17 MB on the test host; the headroom is not what keeps the cache.
- Reading swapped memory back at the thaw, to pay for the drop's reads in advance: it made the first call slower (171–204 ms against 113 ms on the test host).

## Amendment 6 (2026-12-23): sessions do not share a CPU core with others

**Context.** Hyper-threading is on, and apps and sessions share compute nodes (amendment 2). Two VMs that run on one core at the same moment can leak data to each other through CPU bugs. Microcode closes the known ones as they are found; not sharing a core also covers part of the next one. Sessions run untrusted agent code, so they come first.

**Decision.** `FAAS_SANDBOX_CORE_SCHEDULING` (vmmd; group_vars `vmmd_sandbox_core_scheduling`, on for the nodes in `vmmd_sandbox_core_scheduling_nodes`). With it on, vmmd gives a session's Firecracker process a core scheduling cookie (`prctl(PR_SCHED_CORE)`, `CONFIG_SCHED_CORE`) right after launch, before the guest runs; its vCPU threads inherit it. The kernel runs two tasks on one core only when their cookies match.
- Sessions of one account share a cookie, so they can share a core. They never share one with an app, a daemon or another account's session.
- Apps and builds are not tagged, so apps still share cores with each other.
- A vmmd restart forgets the groups but not the cookies: adopted sessions keep theirs, and the account's next session starts a new group.
- Sessions pick the switch up when they start. A host without core scheduling, or with hyper-threading off, logs it and launches as before; a session whose tag fails is logged and runs untagged.
- It does not replace the VM boundary, and it does not isolate a guest from the host kernel on the sibling thread.

**What it costs.** Measured with real Firecracker VMs on the test host (2 cores, 4 threads, nested KVM, 4 runs, one cookie per VM; two identical baselines differed by up to about 5% from their median):

| | throughput or latency against no tagging | hyper-threading off |
|---|---|---|
| two busy 2-vCPU VMs | 100% | 51% |
| four busy 1-vCPU VMs, one group each | 53% | 55% |
| 2 busy VMs beside 4 serving requests | 84% | 84% |
| 6 lightly loaded VMs, request p99 (2.1 ms before) | 3.5 ms | 2.8 ms |

Turning it on is the owner's call, on one canary node first.

**Canary (2026-12-25).** On for one bare-metal node (8 cores, 16 threads). Same test before and after, two runs each, two 2-vCPU sessions of one account:

| | off | on |
|---|---|---|
| both sessions busy, throughput each | 933–1012 | 935–1003 |
| one busy, timer delay p99 in the other | 63–68 µs | 64–72 µs |
| both busy, p95 of an app on the node | 1.4–1.5 ms | 1.2–1.3 ms |
| session VM launch | 10–17 ms | 14–21 ms |

Every session thread carried its account's cookie; app VMs and vmmd carried none. The restart kept every running VM. The launch difference is from three or four launches each, too few to call. Still not measured on bare metal: a node full of busy sessions of different accounts, the case that halves throughput above.

**Second node (2026-12-31).** On for the other compute node too. Its restart kept every running VM, and new sessions there carry a cookie.

**Rejected (amendment 6).**
- Hyper-threading off: it costs every busy workload up to half its CPU, apps included.
- One cookie per VM: sessions of one account already trust each other, and it would idle half a core for each busy one-vCPU session.
- Tagging apps too: a node full of one-vCPU apps would lose about half its CPU capacity. A later step, after the canary.

## Amendment 7 (2026-12-24): finish compressing heavy sessions, once the node needs it

**Context.** A freeze compresses for at most 2 s (`reclaimBudget`), and with no watermark set nothing came back for the rest. Production (bhs-2 and bhs-3, 2026-12-21 to 24): 10 of 102 sandbox freezes stopped there. Seven of the ten were left holding 118–336 MB; a session whose freeze finished usually holds 45–70 MB. They are the loaded browsers and builds that decide how many sessions fit on a node.

Measured on the test host (`TestMetalSandboxFreezeFinishBench`, 2 GB sessions, Firecracker 1.17, guest kernel 6.18.69, zswap zstd; nested KVM shared with other work, so only the comparison holds; n=3, median (min–max)):

| | freeze only | finished by more passes |
|---|---|---|
| loaded browser, 1.1 GB: charge while frozen | 739 MB (721–790) | 237 MB (222–243) |
| extra passes, host CPU | – | 3 (3–4), 5.3 s (4.9–7.3) |
| first command after the thaw | 200 ms (182–228) | 274 ms (273–292) |
| then a page snapshot | 631 ms (553–646) | 1320 ms (1212–1402) |
| Node process, 850 MB: charge while frozen | 724 MB (676–731) | 252 MB (245–252) |
| extra passes, host CPU | – | 4 (3–5), 6.8 s (4.9–8.6) |
| first command after the thaw | 173 ms (149–220) | 151 ms (148–253) |
| then a request that reads its whole heap | 400 ms (284–420) | 2104 ms (2033–2396) |

**Decision.** `Manager.CompressFrozen` runs again on a session whose freeze reports `Unfinished`, every 3 s, up to 8 passes per freeze, until a pass ends for lack of anything to reclaim.
- **Only on a node that wants the memory:** when `faas-tenant.slice`'s charged memory is at least `SandboxFinishCompressPercent` (50) of the admission ceiling, or the reclaim watermark when one is set. Below it a heavy session stays as its freeze left it, and its next call pays nothing extra. The 120 s squeeze tick looks again, so a node that fills later gets the memory back then, ahead of the 90% stop for new sessions.
- **A waiting call ends a pass:** a call that waits for the guest (`AwaitFrozen`) stops the reclaim running on it, interrupting the kernel write, in a later pass and in the freeze itself. Requests shrink from 16 to 4 MB, since the kernel notices the interrupt only between batches: a call 500 ms into a reclaim then waited 0–924 ms on the test host (n=20, median about 0.2 s), against up to 2.7 s with 16 MB.
- **After a vmmd restart**, or any stream that takes a session over, a frozen session starts with its passes unspent. This closes amendment 3's known gap.

There is no new switch: it follows `FAAS_SANDBOX_FREEZE_RECLAIM`.

**Rejected (amendment 7).**
- A longer reclaim budget: the freeze holds the session's control loop, so a close would wait for all of it.
- Finishing on every node: the numbers above are what it costs a customer's next call, and an empty node has nothing to gain.

## Amendment 8 (2027-01-01): read a finished session back in parallel at its thaw

**Context.** A thawed guest decompresses its memory one page fault at a time, so finishing the compression (amendment 7) makes its next call slower. Several threads can do that work ahead of it.

Measured with `TestMetalSandboxThawBench` on a rented 16-thread machine (c8i.4xlarge, nested KVM, 2 GB sessions, zswap zstd, guest kernel 6.18.69), from the thaw to the end of the call's work, median (min–max):

| | freeze only | finished (am. 7) | finished, read back |
|---|---|---|---|
| quiet host, n=5: loaded browser, page snapshot | 632 ms (601–1227) | 1119 ms (1082–1468) | 753 ms (734–775) |
| Node process reading its whole heap | 781 ms (760–1469) | 1487 ms (1469–1756) | 747 ms (739–1089) |
| a command that needs almost nothing | 66 ms (60–73) | 72 ms (52–100) | 73 ms (59–169) |
| 10 busy threads on the host, n=3: loaded browser | 1298 ms (867–1318) | 1544 ms (1371–1602) | 1365 ms (1301–1397) |
| Node process | 947 ms (946–1575) | 2221 ms (1880–2281) | 1187 ms (1187–1313) |
| a command that needs almost nothing | 88 ms (72–121) | 92 ms (82–223) | 86 ms (77–100) |

The charge while frozen is the same with and without it: 270 MB for the browser, 248 MB for the process.

**Decision.** `ThawOptions.ReadBackRoom`. After such a thaw vmmd reads the session's swapped pages through `process_vm_readv`, which maps them in the Firecracker process as the guest's own fault would. It is a head start only: whatever it skips or fails to read, the guest faults in as before.
- **Only after an extra pass of amendment 7** on this freeze. Every other thaw is unchanged.
- **Only what fits:** the session's swapped bytes must fit between the tenant slice's charge and the 90% stop for new sessions, since the read-back leaves all of it resident. An unreadable charge or an unknown ceiling allows nothing.
- **One at a time per host**, so that room is not spent twice. A second thaw meanwhile faults its pages as before.
- **Only idle CPUs:** at most half of the CPUs with nothing to run when it starts, and at most 8. With fewer than two it is skipped: vmmd's slice outranks the guests', and one thread is no faster than the guest.
- It ends after 2 s. Each thread clears its buffer of guest memory when it ends.

vmmd already holds `CAP_SYS_PTRACE`, which it needs. There is no new switch: it follows `FAAS_SANDBOX_FREEZE_RECLAIM`.

**What it costs.** Even a small call brings the whole session back, and the next freeze compresses all of it again. The owner's goal of 350 ms is not reached.

**Rejected (amendment 8).**
- Waiting until the guest has taken much back by itself: 1031 ms for the browser against 745 ms.
- lz4 in place of zstd: 618 ms against 745 ms for the browser, for 382 MB against 265 MB per frozen session, and the compressor is host-wide.
- Leaving the 250 MB used last uncompressed: 664 ms with the read-back, for 200 MB more per frozen session.
