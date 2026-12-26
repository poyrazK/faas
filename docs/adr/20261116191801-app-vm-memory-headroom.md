# App VM memory headroom above the billable fence

Status: accepted

Amends: spec §4.4 and §11 ("cgroup scope `memory.max = plan + 8 MB`"),
ADR-005 (cold boot must always work).

## Context

Every app and job VM's cgroup `memory.max` was `ram_mb + 8 MB`
(`api.BillableRAMMB`), the same number admission and billing use.

On prod, every kernel OOM kill on the compute nodes from 2026-11-15 to
2026-11-16 (six) was the Firecracker process of a 128 MB app, killed at its
136 MiB fence during a **cold boot**. Each kill had the same shape: guest
memory 123–129 MB anonymous plus ~16 MB of Firecracker's own file-backed
pages. A cold-booting guest touches all of its RAM; the VMM's own pages do not
fit in 8 MB on top of a full guest. Snapshot restores fit because guest memory
is faulted in lazily, so these apps only started from a snapshot. Every time
a snapshot was missing or refused (four of the six followed "snapshot backing
images changed" after a base image update), the wake failed and the queued
request got a 502. 25 active apps run at 128 MB. That breaks ADR-005: cold
boot must always work.

## Decision

1. An app or job VM's `memory.max` is `api.AppVMMemoryMaxMB(ram_mb)` =
   `ram_mb + PerVMOverheadMB (8) + AppVMHeadroomMB (24)`; the headroom
   scales with RAM since amendment "headroom scales with RAM". Every place that
   writes or records the fence uses it: the jailer `--cgroup memory.max`
   argument, the post-boot fence, the fence restored after a snapshot widen,
   native snapshot memory limits and the adoption journal.
2. Admission, billing, metering and invariant 2 are unchanged: they keep
   `BillableRAMMB` (`ram_mb + 8`). The headroom is a kill fence, not a
   reservation. Measured admission (ADR-909) already sees what VMs really use.
3. ~~No `memory.high` below the fence.~~ Reversed by amendment "app memory.high" below. Database VMs use one (ADR-1027) because
   their excess is reclaimable page cache; an app guest's excess is hot
   anonymous memory and VMM pages, which `memory.high` would only throttle.
4. Builder VMs (`BuilderMemoryMaxMB`) and database VMs keep their own fences.

24 MB covers the observed ~17–19 MB excess over `ram_mb` with margin.

## Consequences

- A VM can hold up to 24 MB more host RAM than its billable size. Across the
  2× measured-admission overcommit this is bounded by measured memory and the
  eviction ceiling, as before.
- VMs already running keep their old fence until their next wake: adoption
  compares against the value recorded at boot, and a mismatch is repaired to
  the new fence, never refused.
- Small apps no longer depend on a snapshot to start.

## Alternatives

- **Give the guest less RAM than its plan.** The customer gets less than they
  pay for; rejected.
- **A 256 MB minimum app size.** Breaks 25 existing apps and the 128 MB tier
  customers chose; rejected.
- **Raise `PerVMOverheadMB`.** Moves billing and admission for every VM to fix
  a fence problem; rejected.

## Amendment "app memory.high" (2026-12-04)

Decision 3 is reversed: an app, job or sandbox VM's `memory.high` is its
billed RAM, `ram_mb + 8` (`memory.max` less `AppVMHeadroomMB`), the value
database VMs already use. vmmd writes it in the pre-boot fence, before
Firecracker runs. Builders keep none. Nodes running the native launcher keep
none either: the native capture allowance widens only `memory.max`, and a
capture held at the ordinary `memory.high` would be throttled.

**Why.** The guest's disk writes reach its drives through the host page
cache, which cgroup v2 charges to the VM's scope. With only `memory.max`, a
guest that has touched its RAM and then writes more than the headroom kills
Firecracker. Measured on metal (EC2 nested KVM, 2026-12-04, writes of 1.5×
guest RAM): with `memory.high` unset, both a 256 MB and a 1 GB VM were
OOM-killed on the first write. At `ram_mb + 8`, three writes each passed,
peaking 22 MB (256 MB) and 15 MB (1 GB) under `memory.max`. At `ram_mb + 24`
they passed too, but the 1 GB VM reached 1 MB under `memory.max`.

**The cost decision 3 feared did not show.** Filling a 256 MB guest's RAM
five times took 1.3 s unset and 1.4 s at `ram_mb + 8`: the kernel stays
under `memory.high` by reclaiming Firecracker's file-backed pages, which do
not slow the guest. A snapshot-restore bench (1 GB guest, 30 cycles, A/B/A/B)
showed no difference beyond the test host's noise (p50 290–494 ms with and
332–422 ms without). The kill fence (`memory.max`), admission and billing are
unchanged. A snapshot capture's wider `memory.max` raises `memory.high` with
it and restores it afterwards.

## Amendment "headroom scales with RAM" (2026-12-25)

`AppVMHeadroomMB(ram_mb)` is `max(24, ceil(ram_mb / 32))` MB: 24 MB up to
768 MB, 32 MB at 1 GB, 64 MB at 2 GB, 128 MB at 4 GB. `memory.high` stays at
the billed RAM, `ram_mb + 8`; only the kill fence above it moves. Admission,
billing and invariant 2 are unchanged, and nothing is reserved.

**Why.** On 2026-12-25 the host kernel OOM-killed three 2 GB sandbox VMs on
prod during disk-heavy installs. One had 2,029 MB of anonymous memory, 39 MB
of page cache, 37 MB of it under writeback, and 12 MB of kernel memory:
exactly at `memory.max`, with `memory.high` set 24 MB below it.

`memory.high` does not throttle a small overshoot. Linux
(`mm/memcontrol.c`, 7.0) computes the delay from the overshoot relative to
`memory.high`, squared, and skips it below 10 ms, which is an overshoot of
about 1.25%. 24 MB is 2.3% of 1 GB but 1.2% of 2 GB, so a VM of about 1.9 GB
or more reached `memory.max` before the kernel slowed it at all. The metal
tests behind amendment "app memory.high" used 256 MB and 1 GB VMs and passed.
At 1/32 (3.1%) the delay at the fence is about 60 ms per batch for every size.

Measured on metal (EC2 nested KVM, kernel 7.0; a guest holding 80% of its RAM,
four parallel writers, the disk limited to 30 MB/s), usage passes
`memory.high` by about 1.5% of the VM's RAM at every size:

| RAM | Peak over `memory.high` | 24 MB headroom | Scaled headroom |
| --- | --- | --- | --- |
| 512 MB | 9 MB | survives | 24 MB, the same |
| 1 GB | 15-16 MB | survives, 8 MB to spare | 32 MB, 17 MB to spare |
| 2 GB | 30 MB | OOM-killed within 10 s, 2 of 2 | 64 MB, 34 MB to spare, 2 of 2 |
| 4 GB | 60 MB | OOM-killed within 30 s | 128 MB, 68 MB to spare |

A faster disk leaves fewer pages under writeback: at 2 GB the overshoot was
20-28 MB at 80 MB/s and 11-18 MB at full NVMe speed, which is why the kill
was rare.

**A session whose VM ends says so.** The same kills showed that nobody ended
the session: vmmd sent the exit to schedd as an app liveness failure, which
schedd refuses for ever because sandbox sessions have no instance row, and
callers were told to retry. Now the exit goes to the session's own stream in
vmmd. It sends the last volume versions and usage, ends `NotFound`, and
agentd records `vm_lost` (a session with a workspace volume is paused, as
after any lost VM). Those versions are not final, since a final one gives up
the volume's writer lease, which a paused session needs when it resumes. A
session waiting for a reattach is destroyed.

A call that had not reached the guest answers `NotFound`, so the gateway may
resume the session and send it again. A call the guest had answers `Aborted`,
409 `sandbox_ended` to the caller, and is never replayed: it may have run in
part.

**Alternatives.** Lowering `memory.high` instead gives the customer less than
they pay for before throttling. A larger fixed headroom is wasted on small
VMs and too small again at 4 GB and up.
