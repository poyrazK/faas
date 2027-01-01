# One volume disk budget per node, for sessions, jobs and apps

Status: accepted

Date: 2027-01-01

Amends: ADR-20261230101742 (volume disk budget), ADR-20261231023000 §2 (idle
copies), ADR-20261228093500 §3 and §4 (copies apps read and jobs write).

## Context

ADR-20261230101742 gave each node 80 GB for the volumes of live sandbox
sessions. ADR-20261228093500 then added two more kinds of volume file, on the
same disk and outside that budget:

- Copies of the versions apps and jobs read: up to 200 GB, or until a tenth of
  the disk was free.
- The private copy a job writes: no limit, and nothing reserved for it.

Production's two nodes have 180 to 200 GB free of 894 GB. Most of the rest is
the node cache, which keeps 15% (134 GB) free. All of it together did not fit.

## Decision

### 1. One budget

`sandbox_volume_node_budget_gb` (80 GB by default) covers every volume file on
a node:

| | Counted | Until |
|---|---|---|
| A live session's volumes | full size | its VM is gone |
| The copy a job writes | full size | it is stored, dropped or swept |
| Copies apps and jobs read, in use or downloading | what they hold | nothing reads them |
| Copies nothing uses | what they hold | the disk is needed |

- A job claims its copy before it is made. A restarted vmmd counts the copies
  that wait for their publication.
- The base a job's copy is cloned from is in use only while it is cloned.
- The free-disk floor counts running downloads as well, so nothing else takes
  the disk they need.

### 2. Who makes room

- A session or a job removes read copies no VM has open, the longest unused
  first. The store always has them. Nothing is removed for a claim that would
  be refused anyway.
- **Apps keep 20 GB** (`VolumeReadCacheKeptGB`): sessions and jobs never remove
  read copies below that, so an app that scaled to zero still wakes on a busy
  node. The share is taken only by copies that exist, so a node whose apps read
  no volume loses nothing. It shrinks where the largest session (60 GB) would
  not fit beside it. Copies go whole, so the last one removed may take the rest
  a little below the share.
- A new read copy takes what claims leave, and removes only other read copies.
  Idle copies of sandbox volumes, which need their backup checked first, go
  within a minute (`ReclaimIdle`).

### 3. A smaller read cache

`FAAS_VMMD_VOLUME_READ_CACHE_GB` is 40 by default, and a limit within the
budget. 40 GB is the most one app attaches: four full 10 GB volumes.

### 4. A full node is passed over

Before a task that writes takes an instance, schedd asks the node for room for
the copy (`SandboxVolumeRoom`, as for a session). A full node is passed over,
and with no node the task stays queued. A node that fills up between the
question and the boot refuses it. The task then goes back to the queue with all
its tries, and its next try leaves that node out.

An app's wake that finds no room goes to another node (failover reason
`volume_disk`). Two things that follow other refusals do not follow this one:

- It does not count against the node's wake breaker. The node still boots every
  app that reads no volume.
- It does not park another customer's idle app, which would free memory and no
  volume disk.

schedd drops the copy of an attempt that was cancelled, reaped or lost as soon
as its VM stops, so its disk does not wait for vmmd's two-hour sweep.

## Consequences

- With the default on both nodes, all volumes together take 160 GB at most,
  plus what sessions leave behind for up to a minute.
- Apps that read more than 20 GB on one node keep its largest sessions out while
  their VMs run. Those wait or go to the other node. More budget or disk is the
  answer, and `vmmd_volume_read_cache_used_bytes` shows it.
- An app whose copy was removed downloads it again at its next wake. If other
  volumes fill the node by then, the wake is refused for capacity.
- `vmmd_sandbox_volume_refusals_total` and its alert now count refused apps and
  jobs too.
- A job's copy shares its base's blocks until it writes over them. The budget
  counts the copy whole, but the free-disk floor takes the shared blocks as
  written, so one job can use up to one volume (10 GB) of the floor.
