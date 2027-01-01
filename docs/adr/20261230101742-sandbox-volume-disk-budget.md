# Sandbox volumes sized to the nodes' disk, with a budget per node

Status: accepted

Date: 2026-12-30

Amends: ADR-20261122132055 (persistent sessions: `SandboxVolumeMaxGB`),
ADR-20261209094558 §2.6 (named volumes: limits).

Amended by: ADR-20261231023000 (the scheduler sees the budget, and idle copies
are removed when their disk is needed), ADR-20270101200000 (the copies apps read
and jobs write share the budget).

## Context

A volume is a sparse file on the compute node that runs its session. The plan
limits allowed 200 GB volumes, a hundred to an account, and a session with
eight of them. Production has two compute nodes with 894 GB for tenant data
each, of which 140 and 166 GB were free on 2026-12-30; most of the rest is the
node cache, which evicts its oldest entries to keep 15% of the disk free.

Nothing checked a volume against that disk. The free-disk floor
(`sandbox_node_min_free_disk_gb`) looks at the disk of a session without a
workspace volume, at start, and did not count what live volumes may still
write. One session could fill a node under every other tenant on it.

No volume existed in production, so lowering the limits takes nothing away.

## Decision

### 1. Smaller limits

| | Free | Hobby | Pro | Scale | before |
|---|---|---|---|---|---|
| `SandboxNamedVolumeMaxGB` (new) | 0 | 1 | 5 | 10 | 10 / 50 / 200 |
| `SandboxNamedVolumesMax` | 0 | 2 | 3 | 5 | 5 / 20 / 100 |
| `SandboxVolumeAttachMax` | 0 | 2 | 3 | 4 | 2 / 4 / 8 |
| `SandboxVolumeMaxGB` (a persistent session's workspace) | 0 | 5 | 10 | 20 | 10 / 50 / 200 |

A workspace volume is 5 GB by default. Larger data belongs in a bucket.

### 2. A budget per node

vmmd promises live sessions at most `sandbox_volume_node_budget_gb` of volume
disk: 80 GB by default, hot operator setting, 0 for no budget.

- **At full size, before anything is written.** A session claims its workspace
  volume and named volumes, all or none, before one is restored or created. It
  gives them back once its VM is gone, also when the VM was kept for a reattach.
- **A version several sessions read counts once,** as it is one file.
- **Writing files into a volume without a session** claims its copy as well.
- **A restarted vmmd** counts the volumes of the VMs it adopts, without a check.
- **The largest session fits.** The setting refuses a value below the largest
  session a plan allows (60 GB), which would otherwise wait for ever.

### 3. The free-disk floor covers volumes, both ways

- A claim must leave the floor free after everything promised is written, even
  within the budget.
- What live volumes may still write is added to the floor, so sessions without
  a volume, code runs and the Docker Hub cache do not take it.

### 4. A refusal is a capacity refusal

The session goes back to the queue and is tried again, as with the floor.

## Consequences

- With both nodes on the default, 160 GB of volumes can be in use at once:
  sixteen full 10 GB volumes.
- **The scheduler does not see the budget.** A retry may reach the same full
  node while another has room, above all for a volume whose copy that node
  holds. Reporting it to schedd is the next step if refusals show up.
- **Copies of idle volumes stay on their node** and are not in the budget. They
  take cache space, and the floor refuses new volumes before the disk fills.
- **A backup's snapshot** holds the blocks a session overwrites while it
  uploads. That comes on top of the volume's size and out of the floor.
- Raising a limit later needs disk first: more budget, or nodes for storage.
