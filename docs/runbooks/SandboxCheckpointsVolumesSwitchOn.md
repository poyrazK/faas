# Sandbox checkpoints and named volumes: switch-on

Turns on reusable sandbox checkpoints and named sandbox volumes
(ADR-20261209094558 and its amendment 1) on a fleet that already serves
persistent sandbox sessions ([SandboxSessionsSwitchOn](SandboxSessionsSwitchOn.md)).
Each sits behind two gates (ADR-20261209094558 amendment 2):

- an apid switch (`FAAS_SANDBOX_CHECKPOINTS`, `FAAS_SANDBOX_NAMED_VOLUMES`):
  can the platform serve it at all;
- an account flag (`sandbox_checkpoints`, `sandbox_named_volumes`, the
  capability flags of `sandbox-checkpoints` and `sandbox-named-volumes`,
  children of `agents`): may this account use it. Off by default.

With either off for an account, apid answers the routes with
`sandbox_unsupported` or 404, `GET /v1/capabilities` lists the capability as
hidden, and the CLI and MCP server leave its commands and tools out.

## 0. Prerequisites

- **Release:** agentd, schedd, vmmd and guest-init on every agent-pool node
  run a release carrying the checkpoint capture and named-volume drives
  (anything after the merge of #8708 and #8778). Deploy order is the usual
  data → control plane → edge/node → runtime: the switches come last.
- **Migrations:** `sandbox_named_volumes` and `sandbox_volume_resume_accept`
  ran (`goose status` on the control plane shows both applied).
- **Persistent sessions on:** `faas_sandbox_persistent: true`. A checkpoint
  is taken from a paused persistent session, and a volume's versions are
  stored as its writer pauses.
- **Metal evidence:** `make test-metal` with the sandbox checkpoint and named
  volume tests passed on a native KVM host for this release (the section
  "Native KVM run" below). A nested-KVM run does not count.

## 1. Switch on

In `deploy/ansible/group_vars/control_plane/sandbox_sessions.yml`:

```yaml
faas_sandbox_checkpoints: true
faas_sandbox_named_volumes: true
```

Converge the control plane. `control_plane_service` renders
`FAAS_SANDBOX_CHECKPOINTS=1` and `FAAS_SANDBOX_NAMED_VOLUMES=1` into apid's
`zz-faas-environment.conf` and restarts apid. The two can go on separately;
they share the switch-on because the customer guide covers both.

## 2. Release to accounts

Release the account flags the way every capability flag is released, first
to the owner account only (its `agents` flag is already on):

```sh
gregalectl flags allow --key sandbox_checkpoints --account-id <owner-account-id> --reason "checkpoints trial" --yes
gregalectl flags allow --key sandbox_named_volumes --account-id <owner-account-id> --reason "named volumes trial" --yes
gregalectl flags inspect --key sandbox_checkpoints --account-id <owner-account-id>
```

`GET /v1/capabilities` for that account then leaves `sandbox-checkpoints`
and `sandbox-named-volumes` out of `hidden_capabilities`; for any other
account it still lists them. Widen the rule (plans, then default on) only
after section 3 passes.

## 3. Verify

1. On the owner account, run the sandbox journey against production
   (`scripts/e2e-journeys.sh`, `TestSandboxes`): `checkpoint_volume_gating`,
   `checkpoint_and_start`, `named_volumes` and `checkpoints_and_volumes_cli`
   pass. The gating step logs whether each capability is hidden; on the owner
   account both must read `false`. Before section 2 (or on an account without
   the flags) the same step passes with both hidden, and the other three
   skip.
2. By hand once: write a file from a persistent session that writes a
   volume, wait a few seconds, pause it, and read the file from a second,
   read-only session. Delete the writer. Pause, resume and checkpoint a
   persistent reader (a writer cannot be checkpointed), start a session from
   the checkpoint and read the file back. Then delete the sessions, the
   checkpoint and the volume.
3. Watch agentd for a day:
   - `sandbox_sessions_volume_behind` stays 0
     ([FaasSandboxSessionsVolumeBehind](FaasSandboxSessionsVolumeBehind.md));
   - `sandbox_resume_refusals_total{code="sandbox_volume_version_behind"}`
     stays flat;
   - `sandbox_resumed_cold_total` gains no `restore_failed` from sessions with
     volumes.

## 4. Publish the guide

Drop the `unpublished` field from the `sandbox-checkpoints-volumes` entry in
`docs/customer-pages.json`, so `docs/sandbox-checkpoints-volumes.md` goes out
with the next docs build.

## Faster volumes

Four more switches (ADR-20261227150000), all off. Turn them on one at a time,
in this order, and watch each for a day. **Every compute node's vmmd must run
the release before the first one:** an older vmmd's backups do not check for a
running collection and could lose a chunk to it.

1. **Delete unused chunks:** `faas_agentd_sandbox_volume_chunk_gc: true`, then
   converge agentd. The first chunks go a day later. Watch
   `sandbox_volume_chunk_collections_total{outcome="error"}` and
   `sandbox_volume_chunks_deleted_total`, and restore an old version by hand.
2. **Back up every minute:** `faas_sandbox_volume_backup_sec: 60` for the
   control plane and the compute nodes. agentd does not start with less than
   600 while the first switch is off, so set that one first. Watch the shared
   store's request rate and `sandbox_volume_backup_seconds`.
3. **Load volumes on demand:** `vmmd_sandbox_volume_lazy_load: true` on one
   compute node, then the rest. It needs Linux 6.14 or newer; vmmd logs
   "sandbox volumes cannot load on demand on this host" on an older one and
   restores volumes whole. Watch vmmd's `SandboxVolumeDemandChunk` and
   `SandboxVolumeLoad` operations and their errors. Restart vmmd while a volume
   loads once: that session ends and starts again, and no file reads as zeros.
4. **Fork a writer:** `faas_sandbox_fork_written_volumes: true`, once agentd,
   schedd and every compute node's vmmd run the release. Then add to
   `docs/sandbox-checkpoints-volumes.md` that a fork of a session writing a
   volume gets a private copy that is deleted when the fork ends, and how to
   keep it: publish a version of it and create a volume from that version.

**Back off:** set the switch back and converge. Turning 3 off drops the node
copies of volumes still loading; they come from their newest backup again.
Before a compute node goes back to a release without these switches, turn 1
off. Put
the interval back to 600 before turning the collection off.

## Native KVM run

Required before any account other than the owner's gets the flags.

- **Host:** x86_64, no tenants, `/dev/kvm`, root, cgroup v2 only, at least 16
  CPUs and 64 GB RAM, and `systemd-detect-virt` prints `none`: a
  rented bare-metal machine, not a VM. Never a production node: the run needs the
  host's jail uids and network namespaces to itself.
- **Set up:** `ansible-playbook -i inventory/native-acceptance.ini
  native-acceptance-host.yml`. Put `/srv/fc` on XFS with reflink.
- **Firecracker and kernel:** the same files the compute nodes run. Production
  runs our patched build (`deploy/firecracker/patches/`), but the playbook
  installs the upstream one, and both report 1.17.0. After the playbook, install
  `bin/firecracker-vmm` from the production release's bundle over the file that
  `/usr/local/bin/firecracker` links to, and the guest kernel from the same
  bundle. Then compare SHA-256 with a compute node; the version is not enough:

  ```sh
  sha256sum "$(readlink -f /usr/local/bin/firecracker)"
  ```

  The nested run of 2026-12-26 used 1.10.0, so it says nothing about this build.
- **Commit:** the release that production runs.
- **Run, in order:** `leakcheck`; the tests below in `pkg/fcvm`, three times
  each; `leakcheck` again.
  - `TestMetalSandboxNamedVolumeAndCheckpoint`
  - `TestMetalSandboxNamedVolumeIdleWriter`
  - `TestMetalSandboxForkOfANamedVolumeWriter` and
    `TestMetalVolumeGateHoldsAccessesUntilLoaded` (Linux 6.14 or newer)
  - `TestMetalSandboxDiskOnlyStart`
  - `TestMetalSandboxFork`
  - `TestMetalSandboxPauseAndResume`
  - `TestMetalSandboxPauseColdBootsOnItsDrive`
  - `TestMetalSandboxFilesystemPause`
  - `TestMetalSandboxVolume`
  - `TestMetalSandboxWorkspaceDisk`
  - `TestMetalSandboxCaptureDeltaChain` (also needs the desktop base)
- **Pass:** every test passes three times, none skips, and both leakchecks are
  clean. Record the commit, the Firecracker and kernel SHA-256, host type and log in the pull request
  that widens the flags.
- **After:** copy the logs off, then delete the machine and its disks.

## Volume disk on the nodes

Each compute node promises live sessions at most `sandbox_volume_node_budget_gb`
of volume disk (default 80, ADR-20261230101742), counted at the volumes' full
size, and only what stays above `sandbox_node_min_free_disk_gb`. The scheduler
passes over full nodes; a session that fits none waits and is tried again.

- `vmmd_sandbox_volume_claimed_bytes` against `vmmd_sandbox_volume_budget_bytes`
  shows how full a node is; `vmmd_sandbox_volume_refusals_total` counts the
  sessions it turned away (`sandbox: no disk for the session's volumes` in
  vmmd's log says which check refused).
- The copies jobs write and the ones apps read are in the same budget
  (ADR-20270101200000): `vmmd_volume_read_cache_used_bytes` is the part running
  apps hold.
- Raise the budget only when the node has the disk: budget plus floor must stay
  below the free space the node cache keeps (15% of the disk).
- Copies of volumes no session uses take what live sessions leave of the budget
  (`vmmd_sandbox_volume_idle_bytes`). Past it, or when the disk is short, vmmd
  removes the longest unused whose backup is stored
  (`vmmd_sandbox_volume_evictions_total`, ADR-20261231023000).

Before you raise a plan's limits, compare the largest session
(`LargestSandboxVolumeSessionGB`) and the expected number of them with the
budget of all nodes together.

## Off switch

For one account, or everyone, turn the account flags off: their routes and
tools disappear at once, with no converge. For the platform, set both
switches back to `false` and converge. New checkpoints and volumes are
refused. Existing sessions keep their attached volumes until they end, and
stored checkpoints and volume versions stay (they still count as sandbox
storage); delete them by hand if the rollback is for good. Republish the
`unpublished` entry first, so the guide does not advertise a refused API.

## Files and rollback

Rolling a volume back, and listing, comparing, downloading, uploading, moving and
deleting its files without a session (ADR-20261228053000). One switch, off:

1. Wait until every agentd, schedd and compute node's vmmd runs the release. An
   older agentd stores a rollback that a node with a newer copy ignores, and
   never finishes an upload, so the volume refuses writers. An older vmmd fails
   deletes, moves and new directories. On compute nodes with
   `faas_storage_grants`, secretd must run the release too.
2. Set `faas_sandbox_volume_files: true` and converge the control plane.
3. On the owner account, run `TestSandboxes/named_volume_files` of the
   journeys. By hand once: roll back a volume whose last writer ran on another
   node than the next one, and read a file from the new session.
4. Watch agentd's log for "write volume uploads" warnings, and vmmd's
   `SandboxVolumeWriteFiles` operation and its errors.

**Back off:** set it to false and converge. Rollbacks, uploads and
other changes already accepted still finish.
