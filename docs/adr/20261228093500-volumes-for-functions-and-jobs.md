# Volumes for functions, apps and jobs

Status: proposed (owner decisions, 2026-12-28 and 2026-12-29)

Date: 2026-12-28

Amends: ADR-20261209094558 §2 (named volumes: who may attach one, which
versions are kept, how long a node keeps a read copy).

Amended by: ADR-20270101200000 (these copies share the node's volume disk
budget, and the read copies take 40 GB at most).

## Context

A named volume attaches only to sandbox sessions. A function that needs a
model, a dataset or a large lookup table must bake it into its image, which the
plan's app layer limit bounds, or download it after every cold boot.

The parts exist already. A volume's version is an immutable manifest of chunks
in the shared store. vmmd makes a version a file on the node once and attaches
it read-only to every VM reading it, and guest-init mounts the volumes its
kernel command line lists. Three things do not fit apps:

- vmmd deletes a read copy when its last reader ends. An app that scales to
  zero would download it again at every wake.
- vmmd deletes every read copy as it starts, because it assumes no VM survives
  a restart. App VMs can be adopted.
- Nothing ties a version to a deployment, so the sweep would delete a version a
  parked app still needs, against invariant 3.

## Decision

Owner's choices, 2026-12-28:

- A deployment keeps the version it started with. New data needs a deploy or a
  refresh. A job reads the newest version when each run starts.
- Sandboxes, a CLI upload and jobs fill volumes.
- Hobby, Pro and Scale, with the limits and storage price of sandbox volumes.
- A job that fails publishes nothing. The last five replaced deployments keep
  their versions.

All of it is behind `FAAS_APP_VOLUMES` on apid, off by default.

### 1. Attaching

`volumes` on an app and on an entry of `functions:` in gregale.yaml. A job, which
gregale.yaml does not declare, takes them from `gregale job volume set`.

```yaml
functions:
  - name: classify
    volumes:
      - volume: models
        path: /models
```

- Apps and functions attach read-only. `mode: rw` is refused there: instances
  come and go and many run at once, so the platform stays stateless for them.
- Mount path rules and `SandboxVolumeAttachMax` are those of a session.
- `version` pins one version. Without it the newest stored one is taken.
- A volume with no stored version is refused at deploy. A session gets an empty
  volume there, but a function that reads nothing is a mistake.
- Only the main workload sees the volumes, not its companions.

### 2. A deployment's versions are fixed

Postgres resolves each version in the transaction that creates the deployment
and records it in `deployment_volume_attachments`. The rows never change. It is
a trigger on `deployments` because four paths insert one (a deploy, a retry from
a stage, a GitOps candidate and a runtime upgrade), and none may skip it. A
second trigger refuses a superseded deployment that would serve again without
its versions.

- **Snapshots.** A snapshot belongs to one deployment, so the volume mounted in
  its memory and the drive it is restored with are always the same version.
- **Rollback** brings back the old deployment and with it the old data.
- **New data.** `gregale app volume refresh <app>` deploys the live source again, which
  reads the newest versions. The build cache keeps it short, and it takes a
  snapshot and shifts traffic as any deployment does. It is refused while a
  rollout splits the traffic.
- **Kept versions.** A version stays while a deployment that serves, is rolling
  out, or is one of the last `AppVolumeRollbackDeploymentsKept` (5) deployments it
  replaced in its scope names it. It is billed as stored bytes. A rollback further back is
  refused with `volume_version_gone`.
- **Deleting a volume** is refused while such a deployment or a job names it.
- **A deleted app** counts in both rules while it can still be restored, so a
  restore finds its data.
- **Only production settings.** A deploy to another environment does not change
  the app's volumes; it reads the ones production has.

### 3. Copies on the nodes

- **Kept after the last reader.** A read copy stays on the node until the cache
  needs room, oldest use first, and never while a VM reads it. The cache has its
  own byte budget per node, set by the operator, and its own directory: a
  sandbox session's read copies stay as they are, removed with the last reader.
- **Complete or absent.** A copy is written under a temporary name, checked,
  synced and renamed. At start vmmd deletes the temporary ones and keeps the
  rest.
- **One download.** VMs that need the same version wait for one download. It
  goes on when the wake that began it gives up, so the next wake finds it.
- **No room.** A version that does not fit beside the copies in use is refused
  on that node, and nothing is evicted for it.
- **Adopted VMs.** vmmd finds the copies a VM uses from the files its process
  holds open, and counts them again before it serves or evicts anything. The
  adoption record does not name them: an older vmmd refuses a record with a
  field it does not know, and would end the VM on a downgrade.
- **Placement.** Before a deployment's first boot schedd has up to two nodes
  make the copies, and the deployment is ready only once the node that takes its
  snapshot has them. That first boot goes only to a node with the copies. When
  those nodes are full, another one makes them first. A wait of more than two
  seconds leaves the scheduler's boot slots, so one large volume does not hold up
  other deployments. Later wakes go where they went before: to the nodes with
  the snapshot or the last warm instance, which are the ones with the copies. A
  wake on another node waits for the download, so the 350 ms restore target
  covers nodes that hold the copy.
- **Old nodes.** vmmd reports a capability. schedd places a deployment or job
  with volumes only on nodes that have it.
- **Disk.** The budget is `FAAS_VMMD_VOLUME_READ_CACHE_GB` (40 by default),
  what sessions and jobs leave of the node's volume budget (ADR-20270101200000),
  or what leaves a tenth of the disk free, whichever is least. 0 turns volumes
  for apps off on that node.

Paths that rebuild a VM's drives from its image alone (live function migration
and admitted runtimes) refuse a deployment with volumes, so it takes the
ordinary wake.

### 4. Jobs

- **Read-only.** The run resolves its versions when it is created. All its tasks
  and retries read the same ones.
- **Writing** (`mode: rw`). A job writes one volume at most, and a run that does
  has one task. The run takes the volume's one writer lease at its first attempt
  and keeps it until it ends, so its retries write in turn with nobody else.
  While a session, another run or an upload has the volume, the run stays queued
  and is tried again every few seconds. Files keep the owner the job gave them.
- **Unsaved session writes.** A run does not take a volume while a sandbox still
  has writes to it that are not saved: a new version would drop them. The run
  fails and says so. A run whose version was deleted fails in the same way.
- **All or nothing.** The task writes a private clone of the newest version. When
  it exits 0, guest-init flushes and unmounts the volume and then reports the
  exit. schedd stops the VM, vmmd stores the clone as a new version, and only
  then is the task succeeded. On any other end the clone is dropped, and a retry
  starts from the newest version again. No reader sees half a job's output.
- **Storing it holds no memory.** The VM is gone while the upload runs, so the
  time is not billed and frees the run's place on the node. The task's lease
  covers `JobVolumePublishMax` (30 minutes). The version ID follows from the
  instance and the volume, so asking again finds what an earlier call stored,
  and a scheduler that restarts goes on with it. That task's log is then lost,
  and marked truncated.
- An upload that fails is a failed attempt (`volume_publish_failed`), under the
  job's retry rules.
- **Placement.** Before a task takes an instance, a node copies the versions it
  reads. The task stays queued meanwhile and goes back to that node. A node
  without room, or with an older vmmd, is passed over.
- **Old guests.** The job manifest says how many volumes the VM has, a field an
  older guest-init refuses, so a job never runs without its volumes.
- A copy nobody published or dropped goes after two hours.

This differs from a session, which publishes what it wrote even if it fails.

### 5. Upload

`gregale sandbox volume file upload <name> <folder> [path]` starts a short
sandbox that writes the volume, copies the changed files and publishes a
version. `--delete` also removes files the folder does not have. The sandbox is
billed as any other. An interrupted upload is repeated and skips files that
already match. It may leave part of the folder in a version, as any session that
stops does, so the command prints how to go back.

It is the workspace sync (ADR-20261218140941): guest-init's sync operations also
take a path inside a named volume the session writes. Their chunk store stays in
the workspace, so it never becomes part of a version. The commands keep the
`gregale sandbox volume` name, and the API stays `/v1/sandbox-volumes`.

### 6. Security

- A version attaches only within its account. apid checks it as it resolves the
  version, and vmmd restores it with the account of the VM's own record.
- A company app belongs to its creator's account, and so do the volumes it may
  read. Only the creator can add one. Teammates who may configure the app can
  keep, move or remove what it has, so their deploys work, but cannot make an
  app read a volume the creator did not give it.
- Read-only is a property of the Firecracker drive, not of the guest's mount.
- Guests get block devices only, as before.

## Not in this ADR

- Apps or functions that write a volume, and several writers at once.
- A deployment that follows the newest version by itself.
- On-demand loading for read copies (ADR-20261227150000 §1 covers writers'
  files). It is the next step if cold nodes prove slow.
- Buckets mounted as folders.

## Consequences

- One node copy serves every app and job, so ten functions reading one 5 GB
  model use 5 GB of the node's disk. A sandbox reading it has its own copy.
- The first wake on a node without the copy is as slow as the download.
- A rollback keeps old data alive, and the customer pays for up to five extra
  versions where they differ.
- An rw job's run lasts as long as its upload.

## Order of work

1. Schema, resolution at deploy, retention, and the node cache.
2. The read-only drive in the app path and the API, with metal tests of cold
   boot, snapshot restore, a second node and a vmmd restart under a reader.
3. The CLI: `volumes` in `gregale.yaml`, `refresh`, `upload`.
4. Jobs that read and jobs that write.

Release: vmmd and schedd, then the runtime release with the new guest-init, then
agentd (the version sweep), then apid, then the switch. Two parts must precede
the switch. An older sweep does not know deployments and could delete a version
one of them needs. An older guest-init ignores the volumes and boots the app
without its files.
