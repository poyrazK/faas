# Volumes for functions, apps and jobs

Status: proposed (owner decisions, 2026-12-28)

Date: 2026-12-28

Amends: ADR-20261209094558 §2 (named volumes: who may attach one, which
versions are kept, how long a node keeps a read copy).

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

All of it is behind `FAAS_APP_VOLUMES` on apid, off by default.

### 1. Attaching

`volumes` on an app, on an entry of `functions:` and on a job:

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

apid resolves each version in the transaction that creates the deployment and
records it in `deployment_volume_attachments`. The rows never change.

- **Snapshots.** A snapshot belongs to one deployment, so the volume mounted in
  its memory and the drive it is restored with are always the same version.
- **Rollback** brings back the old deployment and with it the old data.
- **New data.** `gregale volume refresh <app>` makes a deployment of the same
  build with the newest versions. It takes a snapshot and shifts traffic as any
  deployment does.
- **Kept versions.** A version stays while a deployment that serves, is rolling
  out, or is one of the app's last `AppVolumeRollbackDeploymentsKept` (5) ready
  ones names it. It is billed as stored bytes. A rollback further back is
  refused with `volume_version_gone`.
- **Deleting a volume** is refused while such a deployment or a job names it.

### 3. Copies on the nodes

- **Kept after the last reader.** A read copy stays on the node until the cache
  needs room, oldest use first, and never while a VM reads it. The cache has its
  own byte budget per node, set by the operator.
- **Complete or absent.** A copy is written under a temporary name, synced and
  renamed. At start vmmd deletes the temporary ones and keeps the rest.
- **Adopted VMs.** The adoption record names the read copies a VM uses. vmmd
  counts them again before it serves or evicts anything.
- **Placement.** schedd prefers nodes that hold the deployment's copies. The
  deployment is ready only once the node that takes its snapshot has them. A
  wake on another node waits for the download, so the 350 ms restore target
  covers nodes that hold the copy.
- **Old nodes.** vmmd reports a capability. schedd places a deployment or job
  with volumes only on nodes that have it, and apid refuses the attachment while
  no node does.

Paths that rebuild a VM's drives from its image alone (live function migration
and admitted runtimes) refuse a deployment with volumes, so it takes the
ordinary wake.

### 4. Jobs

- **Read-only.** The run resolves its versions when it is created. All its tasks
  and retries read the same ones.
- **Writing** (`mode: rw`) needs a run of one task. The run takes the volume's
  one writer lease, and waits for it within its start deadline.
- **All or nothing.** The task writes a private clone of the newest version. If
  it exits 0, vmmd unmounts, uploads the clone as a new version and only then is
  the task reported succeeded. On any other end the clone is dropped, and a
  retry starts from the last version again. No reader sees half a job's output.
- An upload that fails is a failed attempt (`volume_publish_failed`), under the
  job's retry rules. Its time is not billed.

This differs from a session, which publishes what it wrote even if it fails.

### 5. Upload

`gregale volume upload <name> <folder>` creates the volume if it is missing,
starts a short sandbox that writes it, copies the changed files and publishes a
version. `--delete` also removes files the folder does not have. The sandbox is
billed as any other. An interrupted upload is repeated and skips files that
already match.

`gregale volume` is the new name of `gregale sandbox volume`, which stays as an
alias. The API stays `/v1/sandbox-volumes`.

### 6. Security

- A version attaches only within its account. apid checks it as it resolves the
  version, and vmmd restores it with the account of the VM's own record.
- Read-only is a property of the Firecracker drive, not of the guest's mount.
- Guests get block devices only, as before.

## Not in this ADR

- Apps or functions that write a volume, and several writers at once.
- A deployment that follows the newest version by itself.
- On-demand loading for read copies (ADR-20261227150000 §1 covers writers'
  files). It is the next step if cold nodes prove slow.
- Buckets mounted as folders.

## Consequences

- One node copy serves every reader, so ten functions reading one 5 GB model
  use 5 GB of the node's disk.
- The first wake on a node without the copy is as slow as the download.
- A rollback keeps old data alive, and the customer pays for up to five extra
  versions where they differ.
- An rw job's run lasts as long as its upload.

## Order of work

1. Schema, resolution at deploy, retention, and the node cache.
2. The read-only drive in the app and job paths, with metal tests of cold boot,
   snapshot restore, a second node and a vmmd restart under a reader.
3. The CLI: `volumes` in `gregale.yaml`, `refresh`, `upload`.
4. Jobs that write.

Release: vmmd and schedd, then agentd (the version sweep), then apid, then the
switch. agentd goes before the switch because an older sweep does not know
deployments and could delete a version one of them needs.
