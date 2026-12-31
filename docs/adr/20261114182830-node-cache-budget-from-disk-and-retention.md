# ADR-20261114182830: The node cache sizes itself from its disk, drops what nothing references, and evicts live snapshots last

Identifier note: renumbered from ADR-20261114120000 to distinguish the earlier per-plan startup-window decision. Runtime policy is unchanged.

## Status
Proposed.

## Context

Every compute node keeps snapshot captures (memory, vmstate, drive, backing),
app layers, runtime release bases and kernels in its read-through artifact
cache (ADR-054 §2). Measured read-only on production-us, 2026-11-12/13:

- **The budget was smaller than the disk.** The budget is half of node RAM,
  capped at 32 GiB (`ResolveCacheMaxBytes`); production overrode it to 48 GiB
  by hand (`FAAS_STORAGE_CACHE_MAX_BYTES`, not in the repository) on 100 GB
  cache disks. On 2026-11-13 compute-2 evicted 40 fresh snapshot replicas in
  one hour while its disk had 36 GB free; the next wake of one app fetched its
  2 GiB drive from shared storage, took 6.2 s and answered one request 503.
- **Deleted snapshots stay on every node.** imaged deletes a snapshot's row
  and its shared objects, but `LocalCacheBackend.Delete` only evicts on the
  node that calls it. compute-2 held 171 memory files of deleted snapshots
  (16.7 GB allocated, 10.2 GB of their own blocks), all younger than three
  days, with their drives beside them. The 1-hour stale retention
  (`api.SnapshotStaleRetention`, #7038) makes deletions frequent.
- **Runtime release bases are never evicted.** Each node cached 67 runtime
  release bases (24 GB on compute-1), all read within the last day, so
  oldest-first eviction never reaches them. 94 releases exist; 35 are bound
  to live deployments and 7 to superseded ones.

Eviction is already guarded by a free-space floor
(`api.ArtifactCacheMinFreeBytes`, 8 GiB): the cache evicts oldest-first while
its filesystem has less free than the floor. The budget cap existed mostly
because the eviction walk stats every entry on each write; that walk runs on
every write whatever the budget, so its cost follows the number of entries,
not the budget.

## Decision

1. **The budget comes from the disk.** With `FAAS_STORAGE_CACHE_MAX_BYTES`
   unset, the budget is the cache filesystem's size less a reserve of
   `api.ArtifactCacheReservePercent` (15%) of the disk, never less than
   `api.ArtifactCacheMinFreeBytes`, or the RAM-derived budget when that is
   larger (`storage.ResolveCacheBudget`). The reserve is also the free-space
   floor, so captures, writable layer clones and build drives keep their room
   by eviction, not by an artificially small budget. A set
   `FAAS_STORAGE_CACHE_MAX_BYTES` still caps the budget. On a 100 GB disk:
   85 GiB budget, 15 GiB floor; on 1.5 TB: about 1.3 TB and 230 GB.
2. **Each node removes what nothing references.** vmmd's snapshothipd sweep
   (every `api.NodeCacheSweepInterval`, 10 minutes) reads, in one pass, every
   capture key a row references (snapshots, environment branch captures,
   crash captures, in-flight live migrations) and every runtime release with
   whether a deployment that is not failed or cancelled is bound to it or an
   upgrade targets it. It removes from this node's cache only:
   - objects of an immutable capture (`snap/…/captures/<id>/v2/*`) that no row
     references, once cached longer than `api.SnapshotCacheOrphanGrace`
     (6 h): a capture is cached before schedd records its row;
   - runtime release bases nothing uses, once the release is older than
     `api.RuntimeReleaseCacheGrace` (24 h), and release bases the database
     does not know, once unread for as long.
   Legacy mutable snapshot keys, app layers, bases and kernels are never
   swept. A failed read removes nothing. Removal never touches shared storage:
   a later read fetches the object again (snapshots are cache, ADR-005).
3. **Eviction order follows what is live.** The same pass gives the cache an
   eviction tier per key: a stale snapshot's capture and an unused runtime
   release first, a live (non-stale) snapshot's capture last, everything else
   in between; oldest first within a tier. A capture no row references yet
   stays in the middle tier until the sweep can tell it is an orphan, so a
   fresh capture is never evicted first.

`FAAS_NODE_CACHE_SWEEP=off` turns off 2 and 3 on a node.

## Consequences

- After rollout, a node's cache grows to its disk less the reserve instead of
  48 GiB. The production nodes' `FAAS_STORAGE_CACHE_MAX_BYTES=51539607552`
  (and a 24 GiB value in another env file on compute-2) must be removed for
  1 to take effect; while set, it caps the budget. That is an operator step.
- The eviction walk covers more entries on a larger cache; at today's few
  hundred entries per node it is a directory read and a stat per entry.
- Orphaned captures leave each node within the 6-hour grace plus one sweep;
  unused runtime release bases within a day of their release.
- A runtime release a deployment binds to after its base was swept is
  fetched again on that deployment's first cold boot on the node, as on a new
  node.
- vmmd reads two small queries every 10 minutes per node.

## Rejected

- **Evict on the node when imaged deletes the row** (a notification to every
  node). A node that is down or misses the notification keeps the files
  forever; the sweep is needed anyway, and alone it is enough.
- **Pin live snapshots in the cache.** A pinned entry is never evicted, so a
  disk full of live snapshots would refuse new captures. An eviction tier
  keeps them longest without making them unevictable.
- **Keep the budget, raise it by hand per node.** It drifts from the disk the
  node has, which is how a 100 GB disk ended up evicting at 48 GiB.

## Amendment 2026-11-15: a capture is one eviction unit; live layers go last

With the budget from the disk (cap removed on production-us at 09:35-09:40
UTC), snapshot fan-out retired 93 live replicas in the next three hours,
almost none in the day before. The cache was under budget; eviction ran when
free space touched the floor, and it removed the wrong files:

- **Single files of a capture.** Eviction went oldest-first by file. A
  restore refreshes the memory file's mtime but not the vmstate's, so the
  14 KB vmstate was always oldest: on one node 38 of 46 retired replicas still
  had their 1 GiB memory file and no vmstate. That frees nothing and leaves
  the capture unusable; fan-out retires the replica and the next wake on that
  node downloads the whole snapshot (3-9 s instead of ~0.5 s).
- **The layers live captures need.** App layers were in the normal tier, ahead
  of live captures, but fan-out retires a replica whose layer is gone (about
  16 of the 93).

Decision: the files of one capture (`snap/<deployment>/captures/<id>/...`)
form one eviction unit, aged by the newest of them, evicted whole and only
whole; a pinned or protected member keeps the whole capture. The app and
sidecar layers of deployments with a non-stale snapshot (keyed as fan-out
claims them) join the live captures in the last tier and are never swept.

## Amendment 1 — The lv-fc warn sits above the cache's floor (2026-11-16)

**Problem.** Spec §12 warns when `lv_fc_used_pct` passes 80%. With decision 1
a node's artifact cache fills `/srv/fc` to the disk less the 15% reserve and
evicts to defend it, so a healthy node with a full cache reads about 85% and
`FaasLvFcUsageHighWarn` fires on it permanently. On 2026-11-16 both
production nodes read 80–82%, still filling toward that point (fsn-3 rose
from 55% in a week), with eviction working.

**Decision.** `FaasLvFcUsageHighWarn` fires above 87% (for 10 minutes): past
the floor, where eviction is not keeping up or something outside the cache
fills the disk. The page stays at 90%, which is also where imaged's
budget-pressure GC starts (`api.SnapshotBudgetAlarmPct`). Spec §12's 80% warn
reads 87% for a disk the artifact cache shares. The constant is tied to
`api.ArtifactCacheReservePercent`; a change to the reserve moves it.

**Operator step done.** `FAAS_STORAGE_CACHE_MAX_BYTES` was removed from
`/etc/faas/storage.env` on both production compute nodes on 2026-11-16
(backup `storage.env.bak-20261116-cachecap`); it takes effect as each daemon
restarts. Before that, with 21 GB free, vmmd evicted 114 snapshot replicas from
compute-2's cache in 24 hours.


## Amendment 2026-11-17: vmmd alone evicts what it ranks

vmmd, schedd, imaged and builderd all open the compute node's cache
directory, but only vmmd ranks entries (the tiers come from its fan-out).
With the 48 GiB cap back on production-us from 2026-11-16 00:00 to the
rc.349 restart on 2026-11-17 13:07 UTC, the others' oldest-first eviction
deleted live app layers, and fan-out retired about 80 replicas for it.

Decision: vmmd holds an advisory lock on `.eviction-owner` in the cache root
while it runs. While the lock is held, another process using the directory
never evicts a snapshot capture (`snap/`) or an app layer (`apps/`,
`layers/`); it can still free bases, kernels and scans, so builderd's
pre-build reclaim keeps working. vmmd enforces the budget and the free-space
floor on every node cache sweep, not only on its own writes. Without vmmd
(a control-plane node) every process evicts as before, and the kernel
releases the lock when vmmd exits.

## Amendment 2026-12-23: sandbox session captures are referenced

The sweep did not read `sandbox_session_captures`. Six hours after a persistent
sandbox paused, its node dropped the capture, and the resume downloaded it from
the shared store. ADR-20261122132055 §2 keeps it on the node until cache
pressure takes it.

Decision: a `live` pause, fork or checkpoint capture counts as referenced, in
the normal eviction tier: it goes before live deployments' snapshots, and the
shared store has a copy. A `consumed` one counts only while the node may still
read it:

- a queued or starting fork restores it;
- a live capture that is not uploaded yet is a delta against it;
- it is the newest pause capture of a running session, so the next pause may be
  uploaded as a delta against it.

Every other consumed capture is swept after the orphan grace as before: older
bases of a delta chain are only read from the shared store, and nothing
restores an abandoned pause.

## Amendment 2026-12-31: deleted app layers are swept

The sweep never removed app layers. When imaged deleted a layer from shared
storage, every node that had cached it kept its copy until the disk ran low.
On 2026-12-31 the two production compute nodes held about 13 GB and 70 GB of
them, with 80% and 84% of the disk used.

Decision: the sweep also removes a cached `apps/` or `layers/` entry whose key
is `deleted` in `layer_artifact_retention`, `api.RetiredLayerCacheGrace` (24 h)
after the deletion. The reference fence (ADR-531) never lets such a key gain a
consumer again, so no start can need the copy. The sweep keeps:

- a layer that is `retained`, `deleting` or not in the ledger. A missing
  deployment row is not proof: jobs, environment clones, rollback protection
  and shared images can reference a layer too;
- the layer of a non-stale snapshot, and an entry not uploaded yet;
- every layer, when the ledger cannot be read.

The removal cannot be undone, because shared storage has no copy.
`FAAS_NODE_CACHE_SWEEP=off` turns it off with the rest of the sweep.
