# ADR-20261209094558 · Sandbox checkpoints and named volumes

- **Status:** proposed (owner decisions, 2026-12-09)
- **Date:** 2026-12-09
- **Supersedes:** ADR-20261129160000 (save a running session as a template; unmerged, branch `feat/sandbox-session-template`). Its machinery is kept under the checkpoint name (§1.7); its routes never ship.
- **Amends (when accepted):**
  - ADR-20261122132055 §2 (a capture is used once: checkpoint captures are not), §3 (a fork-path restore may come from a checkpoint), §4 (a session may attach named volumes besides its workspace volume), §8 (checkpoints and named volumes are metered storage).
  - ADR-20261027090013 §2 (create options `checkpoint` and `volumes`).
- **Builds on:** ADR-005 (cold boot always works), ADR-159 (immutable captures), ADR-171 (a restore gets a new identity), ADR-733 (live capture of a running VM), ADR-20261110210000 (sealed, account-bound captures), the security rule "guests get block devices only, never host directories" (ADR-20261027090019).

## Context

Agents, evals and RL rollouts prepare an environment once (packages installed, a repo checked out, a model loaded, a dev server running) and then start many sandboxes from that point, again and again, over days. They also share data between sandboxes: a dataset, model weights, a dependency cache, or the output of one step read by the next.

Main already has most of the machinery (ADR-20261122132055):

- **Fork:** one live capture of memory and device state is restored into N new sessions, with a copy-on-write clone of the workspace volume.
- **Workspace volumes:** an ext4 file per session on XFS, reflink clones, changed-block backups stored as content-addressed 4 MiB chunks per account with one complete manifest per backup.
- **Cold resume:** a capture that cannot be restored boots the image on the volume (`resumed_cold`).

Two things are missing:

1. **Reuse.** A capture is used once. A fork capture is deleted once no fork in flight names it, so a prepared state cannot be started from tomorrow, or after its source ended.
2. **Sharing.** A volume belongs to one session. Nothing can be read by several sessions, or handed from one session to the next.

## Decision

Owner's choices, 2026-12-09:

- A checkpoint keeps **memory and disk**, and falls back to a cold boot that keeps the disk.
- Checkpoints **extend the saved-templates work** (ADR-20261129160000) into one resource, not a second one beside it.
- Shared storage this round is **named volumes only**: one read-write attach, or any number of read-only attaches of a point-in-time version. Several concurrent writers (a bucket mounted in the guest) is out of scope (§4).
- A checkpoint **lives until it is deleted**, under a per-plan count cap, billed by GB-month.

### 1. Checkpoints

#### 1.1 API

- `POST /v1/sandboxes/{id}/checkpoints {name, labels?}` answers `202` with the checkpoint, `state: "saving"`.
  - The source must be `ready` or `frozen`: ephemeral or persistent, with or without a workspace volume.
  - Refusals:
    - `sandbox_not_checkpointable` (409): the session is paused, starting, closing, or a task.
    - `sandbox_volume_rw_attached` (409): the session holds a named volume read-write (§2.5).
    - `sandbox_checkpoint_exists` (409): the account has a checkpoint of that name.
    - `agent_limit_exceeded` with `SandboxCheckpointsMax`.
    - `sandbox_unsupported`: `FAAS_SANDBOX_CHECKPOINTS` is off.
- `GET /v1/sandbox-checkpoints[/{id|name}]` returns `{id, name, state, error, source_sandbox_id, created_at, stored_bytes, labels, shape {preset, image, ram_mb, vcpu, network_mode, egress, browser, docker, volume_gb}, volumes [{volume_id, version_id, mount_path}]}`. `state` is one of `saving`, `ready` or `failed`.
- `DELETE /v1/sandbox-checkpoints/{id|name}` deletes it. Sessions already started from it are not affected (§1.5).
- **Start one:** `POST /v1/sandboxes {checkpoint: <id|name>, kind?, labels?, idle_timeout_sec?}`.
- **Start many:** `POST /v1/sandbox-checkpoints/{id|name}/start {count, kind?, labels?}`.
  - `count` is 1 to `SandboxForkMax`.
  - Like a fork, it answers `{sessions: [{id, state, token}]}`, refused whole when a limit would be passed.
- **Shape:** a session takes the checkpoint's shape.
  - A create that names a different `ram_mb`, `vcpu`, network mode, `volume_gb`, `template` or `snapshot_id`, or asks for the browser or Docker when the source had none, is a validation error.
  - `AgentRunRAMMBMax` still applies, so a downgraded account cannot start a checkpoint larger than its plan.
- `kind` defaults to `ephemeral`. `persistent` needs the plan to allow it, as a fork's does.
- A checkpoint still saving or failed is `sandbox_checkpoint_not_ready` (409).

#### 1.2 Session env

A checkpoint is restored into every session started from it, and it outlives its source. So, as in ADR-20261129160000 §2, vmmd refuses a capture while session env (`PUT …/env`) is set (`fork_refused{reason: "session_env_set"}` via the host-only guest op `session_state`). The checkpoint then fails with that code.

Secrets written to files, or passed in one command's `env`, are part of the capture like any other memory or disk; the docs say so. Credential brokering (ADR for #8625) is the recommended way to give a session secrets without letting them reach its memory, so it is also the recommended way to keep them out of checkpoints.

#### 1.3 Capture

The fork path, with capture purpose `checkpoint`:

1. apid inserts the `sandbox_checkpoints` row (`saving`, the source's shape) and sets `sandbox_sessions.checkpoint_requested_at`, then nudges agentd (`pg_notify`) as a fork request does.
2. agentd sees it at the next lease renewal (a pending fork goes first) and sends `fork{require_no_session_env: true}`.
3. vmmd checks the session env, takes the live capture (the VM pauses only while memory is written, node-first), and clones every writable volume while the guest is paused, so memory and disk agree. That is the workspace volume, plus drive1 for a session without one (§1.4).
4. vmmd answers `forked{session_env_checked: true}`. agentd records the capture (purpose `checkpoint`) and the volume backup it names on the checkpoint.
5. The checkpoint is `ready` once the shared store holds the whole capture and the volume backup manifest (agentd's upload watcher, or the sweep).

Read-only named-volume attachments are recorded by version (§2.4) and need no copy.

A `forked` answer without `session_env_checked` comes from a node of the previous release. agentd abandons that capture and fails the checkpoint with `unsupported_node`, as ADR-20261129160000 does.

The sweep fails a checkpoint that was:

- never captured before its source ended: `source_ended`;
- not captured within `SandboxCheckpointCaptureSec` (600): `capture_timeout`;
- not uploaded within `SandboxCheckpointUploadSec` (3600): `upload_timeout`.

#### 1.4 Restore and cold fallback

A session from a checkpoint is inserted with `fork_capture_id` set to the checkpoint's capture, `checkpoint_id` set, and `forked_from` NULL. The claim is the fork claim:

- `SandboxRunResume{fork: true}` on any node, preferring a node that holds the capture in its cache.
- The workspace volume comes from the checkpoint's backup (`volume_source_backup_id`, new): a reflink of a node-cached copy when there is one, otherwise a restore from the manifest.
- The guest gets a new identity and reseeds as a fork does (invariant 5, the `GREGALE_FORKED_FROM` marker, the opt-in `SIGUSR2`).

**Cold fallback keeps the disk.** A capture that cannot be restored (Firecracker upgrade, CPU mismatch, failed integrity check) boots cold, and the session reports `resumed_cold: true`:

- With a workspace volume: the image boots on the restored volume, as a persistent cold resume does.
- Without one: the capture's drive1 (the writable layer, already a capture object) boots as the rootfs layer without memory. This is the `fcvm.Manager.Wake` change ADR-20261129160000 §3 left open; it is in scope here, so packages installed into the root filesystem survive.

Either way the running processes are lost. The docs tell callers to make their start command idempotent.

#### 1.5 Lifetime

- A checkpoint capture is never consumed by its source's end, pause, resume or grow, or by `ConsumeSpentSandboxForkCaptures`: those sites skip purpose `checkpoint`.
- `DELETE` marks the checkpoint deleted. The capture sweep then deletes its objects once no `queued` or `starting` session still restores it. The volume backup manifest is deleted with it. Chunks are deleted only when no manifest of the account names them (the existing chunk GC).
- A session started from a checkpoint copies what it needs at start (reflink or manifest restore), so it never pins the checkpoint after it is `ready`.

#### 1.6 Limits and billing

| | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| `SandboxCheckpointsMax` | 0 | 3 | 20 | 100 |

- Failed checkpoints count until deleted, since they keep their name.
- **Stored bytes** of a checkpoint are its compressed capture plus the chunks its manifest names that no other live checkpoint, paused session or named-volume version of the account already counts.
- They add to `sandbox_storage_hours` (meter kind `sandbox_storage`) and share `SandboxPausedBytesFreePerAccount`. Above that they are billed per GB-month like paused sessions.

#### 1.7 From saved templates

`feat/sandbox-session-template` (cd0751b8d13) is merged into this work and renamed:

| Saved templates | Checkpoints |
|---|---|
| `POST /v1/sandboxes/{id}/template` | `POST /v1/sandboxes/{id}/checkpoints` |
| `kind: "saved"` rows in `sandbox_templates` (`app_id` made nullable) | own table `sandbox_checkpoints`; `sandbox_templates` keeps `app_id NOT NULL` |
| `create {template: <saved>}` | `create {checkpoint}`; `template` names built templates only |
| capture purpose `template` | `checkpoint` |
| ephemeral sources without a volume only | any running source; volume included |
| cold fallback boots the base image | cold fallback keeps the disk (§1.4) |
| `SandboxSavedTemplatesMax` | `SandboxCheckpointsMax` |

Kept as built: the `session_state` guest op and the env refusal, the old-node guard, the orphan sweep (`ConsumeOrphanedSandboxCheckpointCaptures`), the dashboard panel and the save deadlines.

### 2. Named volumes

#### 2.1 Model

A **named volume** is an account-owned ext4 volume that exists apart from any session. It uses the same file format, backups and chunk store as a workspace volume (ADR-20261122132055 §4).

- A **version** is a stored backup manifest of it: complete, immutable and point-in-time.
- A volume has at most **one writer**: one session that attached it read-write. The writer's node holds the newest copy.
- Any number of sessions attach a **version read-only**.

Guests get block devices only, as the security rules require. Read-only is enforced by Firecracker (`is_read_only` drive), not by the guest.

#### 2.2 API

- `POST /v1/sandbox-volumes {name, size_gb, labels?}` creates an empty volume. `size_gb` must be within `SandboxVolumeMaxGB`. The volume has no node copy until its first writer.
- `POST /v1/sandbox-volumes {name, from_version}` creates one from another volume's version (a manifest copy; the chunks are shared).
- `GET /v1/sandbox-volumes[/{id|name}]` returns `{id, name, size_gb, writer_session_id, latest_version {id, created_at, size_bytes}, stored_bytes, labels}`.
- `GET /v1/sandbox-volumes/{id}/versions` returns the newest first.
- `POST /v1/sandbox-volumes/{id}/versions` asks the writer's vmmd for a backup now, so readers can take it without waiting for `SandboxVolumeBackupSec`. It answers `202` with the version, `state: "uploading"`. Without a writer the newest version already is the current state, and it is returned.
- `PATCH /v1/sandbox-volumes/{id} {size_gb}` grows the volume while it has no writer, offline as a workspace volume grows. It never shrinks.
- `DELETE /v1/sandbox-volumes/{id}` is refused while the volume is attached (`sandbox_volume_in_use`) or while a checkpoint names one of its versions (`sandbox_volume_referenced`, listing them).

#### 2.3 Attach

Volumes are attached at create time only. Firecracker has no block hot-plug, so attach and detach on a running session are out of scope.

- On `POST /v1/sandboxes` and batch create: `volumes: [{volume: <id|name>, mount_path, mode: "rw" | "ro", version?}]`, at most `SandboxVolumeAttachMax`.
- `mount_path` must be absolute and outside `/`, `/proc`, `/sys`, `/dev`, `/etc`, `/usr`, `/bin`, `/sbin`, `/lib*`, `/workspace` and `/tmp`. Two attachments may not nest.
- **`rw`:** apid takes the writer lease (`sandbox_volumes_named.writer_session_id`) in the create's transaction. A volume with a writer refuses a second one with `sandbox_volume_in_use` (409), naming the holder.
- **`ro`:** the session attaches `version` if given, otherwise the newest stored version at create time. A volume with no version yet attaches as empty.
- Limits: `SandboxNamedVolumesMax` per account, `SandboxVolumeAttachMax` per session.

#### 2.4 Data path (vmmd)

**Writer:**

- vmmd prepares the volume file as it prepares a workspace volume: its node copy when that is newest, otherwise a restore from the latest version. It attaches the file as a writable drive.
- Backups run every `SandboxVolumeBackupSec`, at pause and at session end. Each stored backup becomes a version.
- At session end the final backup is taken before the writer lease is released, so the next writer or reader sees every write.
- A writer lost with its node loses at most `SandboxVolumeBackupSec` of writes, as for workspace volumes.

**Reader:**

- vmmd materialises a version once per node into `/srv/fc/sandbox-volume-versions/<account>/<version>.ext4`, checking every chunk's hash. It attaches that file to every reading VM on the node as a read-only drive.
- The guest mounts it `ro,noload`.
- The materialised file is pinned while a VM on the node uses it, then left to the snapshot cache's eviction.

guest-init mounts each attachment at its `mount_path` from a drive table passed in the boot config. A volume that does not mount fails the boot, as a workspace volume does.

Readers never see a writer's later writes. A version is a point in time, and taking a newer one means starting a new session. The docs show the pattern: the producer writes, calls `POST …/versions` (or ends), and consumers start with that version.

#### 2.5 Pause, fork and checkpoint

- **Pause:** a paused session keeps its attachments and its writer lease. A resume re-prepares a rw volume from its newest copy, as for a workspace volume.
- **Fork and checkpoint:** read-only attachments carry over by version, so the same version is mounted. A session holding a named volume rw cannot be forked or checkpointed (`sandbox_volume_rw_attached`): its memory holds the filesystem mounted read-write, and a copy would either break the single-writer rule or present a read-write mount on a read-only device.
- **Session end:** the session releases its writer lease after the final backup. A rw attachment never ends with the session's own workspace cleanup.

#### 2.6 Limits and billing

| | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| `SandboxNamedVolumesMax` | 0 | 5 | 20 | 100 |
| `SandboxVolumeAttachMax` (per session) | 0 | 2 | 4 | 8 |

- `size_gb` is bounded by `SandboxVolumeMaxGB`.
- ADR-20261230101742 lowers these limits and gives named volumes their own size limit, `SandboxNamedVolumeMaxGB`.
- Stored bytes are the unique chunks of the volume's kept versions. Kept versions are the newest one, those a checkpoint or a live attachment names, and those a later one replaced less than `SandboxVolumeVersionKeepHours` (24) ago (ADR-20261228053000 §1; younger than that before it). They are metered as `sandbox_storage` beside checkpoints, deduplicated the same way.
- A volume with a running writer is also counted at its allocated size, as a running workspace volume is.

### 3. Security

- Checkpoint captures and volume backups are sealed at the source and bound to the account (ADR-20261110210000). vmmd restores a checkpoint or materialises a version only into a session of the same account, checked against the session row.
- The checkpoint and volume routes take the account's API key with `sandboxes:write` / `sandboxes:read` (ADR-20261208082038), never a session's data-plane token. A process inside a session cannot checkpoint it, attach volumes or read another session's volumes.
- Read-only is a property of the Firecracker drive, so a compromised guest cannot write a version that other sessions read.

### 4. Not in this ADR

- **Several concurrent writers:** a bucket mounted in the guest over S3 with keyless bindings (#8616), or an NFS server in a sandbox on a private network.
- Checkpointing a **paused** session (its pause capture is used once; it would need reference counting of capture objects). Callers resume first.
- Hot attach and detach of named volumes.
- Starting a checkpoint with a larger shape.

### 5. Schema (expand only)

- `sandbox_checkpoints`: `id`, `account_id`, `name` (unique per account among non-deleted), `source_session_id`, `capture_id`, `volume_backup_id`, `state`, `outcome_code`, `outcome_message`, the shape columns, `labels`, `created_at`, `ready_at`, `deleted_at`.
- `sandbox_checkpoint_volumes`: `checkpoint_id`, `volume_id`, `version_id`, `mount_path`.
- `sandbox_named_volumes`: `id`, `account_id`, `name`, `size_gb`, `node_id` (newest copy), `writer_session_id`, `latest_version_id`, `labels`, timestamps, `deleted_at`.
- `sandbox_named_volume_versions`: as `sandbox_volume_backups`, with `volume_id` and `reason` in (`periodic`, `pause`, `end`, `requested`).
- `sandbox_session_volume_attachments`: `session_id`, `volume_id`, `mode`, `version_id`, `mount_path`.
- New `sandbox_sessions` columns: `checkpoint_requested_at`, `checkpoint_id`, `volume_source_backup_id`.
- The capture purpose CHECK adds `checkpoint`, NOT VALID first, validated in a second migration.
- The previous release never reads the new tables and never writes the new values.

### 6. Rollout

The flags are `FAAS_SANDBOX_CHECKPOINTS` and `FAAS_SANDBOX_NAMED_VOLUMES`. Both need `FAAS_SANDBOX_PERSISTENT` (production switch: #8508).

1. Merge `feat/sandbox-session-template`, then rename it to checkpoints (§1.7), add volume capture and the disk-keeping cold fallback (§1.4).
2. Add the start-many route and the checkpoint metering.
3. Named volumes: the API, writer lease and writer backups.
4. Read-only version attach: node materialisation and the guest-init drive table.
5. Fork and checkpoint interplay (§2.5) and metering.
6. Clients:
   - CLI: `gregale sandbox checkpoint create|list|get|delete|start`, `gregale sandbox volume create|list|get|delete|grow|version`, `--volume name:/path[:ro]`;
   - TS and Python SDKs and the E2B shims;
   - MCP sandbox tools and the `gregale_sandbox` agent tool.
7. Metal run, journey step (`TestSandboxes`: checkpoint → start 3 → check memory and files; writer → version → 2 readers → check isolation), docs.

### Metrics

- `sandbox_checkpoints_total{outcome}`: `captured`, `refused`, `failed`.
- `sandbox_checkpoint_start_seconds{fallback}`.
- `sandbox_named_volume_materialise_seconds`.
- `sandbox_named_volume_versions_total{reason}`.
- The vmmd operations `SandboxVolumeMaterialise` and `SandboxVolumeVersion`.

## As built (slice 1, `feat/sandbox-checkpoints`)

Rollout steps 1 and 2 (§6) are built behind `FAAS_SANDBOX_CHECKPOINTS`. Where they differ from the text above:

- **Volume restore:** a session from a checkpoint restores its workspace volume through the capture's `volume_backup_id`, the fork path's existing link, so `sandbox_sessions.volume_source_backup_id` is not added. `sandbox_checkpoints` keeps no `volume_backup_id` of its own either; the capture names it.
- **Schema:** migration `…100` adds `sandbox_checkpoints`, the two session columns and two NOT VALID checks: capture purpose `checkpoint` and `sandbox_sessions_volume_gb_v3_check`, which lets a session started from a checkpoint (`checkpoint_id` set, `forked_from` NULL) carry a volume. `…200` validates them and drops the checks they replace.
- **Fork requeue:** `RequeueSandboxForkElsewhere` keys on `fork_capture_id` instead of `forked_from`, so a checkpoint session whose claim node fails is requeued instead of left `starting`.
- **Routes:** `POST /v1/sandboxes/{id}/checkpoints`, `GET /v1/sandbox-checkpoints`, `GET|DELETE /v1/sandbox-checkpoints/{id}` (id or name) and `POST /v1/sandbox-checkpoints/{id}/start {count}`; `POST /v1/sandboxes {checkpoint}` starts one session. They take the deploy write and read scopes until `sandboxes:read`/`sandboxes:write` (ADR-20261208082038, #8588) lands. Go client only.
- **Metering:** checkpoint bytes are the capture plus its volume backup's chunks, added to `sandbox_storage`. Volume bytes count each account's distinct chunks once, as §1.6 says; see "Chunk dedup" under Named volumes. A checkpoint's or volume's own `stored_bytes` in its view still counts its chunks alone.
- **Metrics:** `sandbox_checkpoints_total{outcome}` is `captured`, `refused`, `orphaned`; `sandbox_checkpoint_start_seconds` is not built.

Not built yet:

- **Cold fallback without a volume (§1.4), built, metal run pending:** `WakeSandbox` gives a session-capture restore without a workspace volume `sandboxColdLayerKey`, the capture's drive key (`state.SnapshotDriveKey`), and `layerKeyForColdBoot` boots it in place of the layer or image drive. The cold boot resolves it through the same store and node cache as the restore (`probeRestoreLocalPath`, `materializeFromStorage`) and stages its own writable clone, so the capture object is never written. A session with a workspace volume cold boots its layer on the volume as before. A metal run must still show a forced restore failure (FC version mismatch) booting a checkpoint session with its installed packages.
- The metal run (step 7); the journey is built (`checkpoint_and_start` and `named_volumes` in `TestSandboxes`, `tests/journeys/sandboxes_checkpoints_test.go`). The clients (step 6) are built: `gregale sandbox checkpoint …` and `gregale sandbox volume …`, `--checkpoint` and `--volume` on `sandbox session create`, the TS and Python E2B shims' `createCheckpoint`/`create_checkpoint` with `checkpoint` and `volumes` create options, and the MCP tools `gregale_{create,list,get,start,delete}_sandbox_checkpoint(s)`, `gregale_{create,list,get,delete}_sandbox_volume(s)` and `gregale_list_sandbox_volume_versions`.
- The source's node copy of its workspace volume is not released while a checkpoint names its backup; the backup is what a start restores.

### Named volumes (slice 2)

Rollout steps 3–5 (§6) are built behind `FAAS_SANDBOX_NAMED_VOLUMES` (with `FAAS_SANDBOX_PERSISTENT`). Where they differ from §2:

- **Schema:** migration `20261211072955300` adds `sandbox_named_volumes` (the writer lease is `writer_session_id`, unique), `sandbox_named_volume_versions` and `sandbox_session_volume_attachments` (with each attachment's drive `position`). New tables only, `sandbox_checkpoint_volumes` (§2.5) among them.
- **Routes:**
  - `POST|GET /v1/sandbox-volumes`;
  - `GET|PATCH|DELETE /v1/sandbox-volumes/{id}` (id or name);
  - `GET /v1/sandbox-volumes/{id}/versions`;
  - `volumes` on `POST /v1/sandboxes` and batch create, where a batch attaches read-only only.

  - `POST /v1/sandbox-volumes/{id}/versions`, a version on request (below);
  - `from_version` on `POST /v1/sandbox-volumes` (below).
- **Version on request:** `POST …/versions` stamps `sandbox_named_volumes.version_requested_at` and answers `202` with the volume view, `version_requested_at` set. It does not answer with a version, because the writer's vmmd names it when it takes it: the caller reads the volume until `version_requested_at` is gone and `latest_version` is the answer (`gregale sandbox volume publish` waits that way; `gregale_publish_sandbox_volume` says so). A volume without a writer answers `200` with its newest version. The request reaches the writer's node through its lease renewal (`volume_version_requested`, like `checkpoint_requested`), agentd sends a `volume_version` stream frame, and vmmd runs `sync` in the guest as root and then backs up every volume the session writes, after any backup already running, marking those versions `requested`. Recording one clears every request made before agentd asked; a final version clears any request. agentd asks again after two minutes without an answer, for a vmmd that ignores the frame.
- **From a version:** `POST /v1/sandbox-volumes {name, from_version, size_gb?}` takes a stored version of another live volume of the account. `size_gb` defaults to the source volume's size, and a smaller one is refused (`ErrNamedVolumeShrink`). The new volume holds the version in `copy_from_version_id` (shown as `copy_from_version`) until agentd's sweep copies the source manifest under the new volume with a version ID derived from the pair, so a retry overwrites it, and records it as a `copy` version. The chunks are shared. Until then an attach is refused with the retryable `409 sandbox_volume_copying`, and the sweep keeps the source version even when its volume is deleted. `gregale sandbox volume create NAME --from-version V` waits for the copy; `gregale_create_sandbox_volume` takes `from_version`.
- **Pause and resume (§2.5):** a persistent session attaches named volumes.
  - **Pause:** vmmd syncs the guest of a session that writes named volumes before the capture (since 2026-12-23), so the pause's versions hold its last writes for readers and for a session deleted while paused. Once the capture has destroyed the VM, its vmmd first waits out any background version, then versions each volume the session writes as the VM left it (`pause` on the backup frame, reason `pause`). It sends those before `paused`. The writer keeps its lease while paused. The sweep releases only the leases of closed sessions.
  - **Resume:** a resume restores the session's own pause capture (no `forked_from`) with every drive: a reader's pinned version read-only, and the writer's file, prepared as for a cold start (the node copy, or the newest version, which is the pause's), bound in read-write under the jail name the capture recorded.
  - **Readers:** a persistent session reads only a stored version (`409 sandbox_volume_version_not_found` for a volume with none). Its resume mounts what its pause left mounted, never an empty volume made again.
  - **Failed pause version:** if the pause version fails, the newest version is older than the capture. The node copy is still exact, so a resume on the pause's node is right. A resume elsewhere would mount the older version under newer memory. agentd therefore records which written volumes the pause stored a version of (`sandbox_session_volume_attachments.pause_version_missing_at`), and a resume of a session missing one requires the capture's node, as a node-only capture does. Past `SandboxPinnedResumeWaitSec` (a drained or lost node has not taken it back) the resume is refused until the owner accepts the older versions (amendment 1). A pause of a session that writes named volumes uploads their versions before it reports, so agentd waits `SandboxNamedVolumePauseSecPerGB` longer per GB written. A metal run must cover a pause and a resume on another node.
  - **Requests while paused:** a version request names only a writer that runs or will (`queued` to `resuming`). A paused or ending writer's request is answered at once with the newest version, and a pause clears any request still pending.
  - **Sweep and attach:** a create that attaches or copies a version holds its row `FOR SHARE`. The sweep locks the row, checks again that nothing keeps it, and marks it deleted before it deletes the manifest, so no session or copy is left naming a deleted version.
  - **Ended sources:** an ended session whose backup a live checkpoint holds loses its node copy (once that backup is stored) and every other backup; its row and that backup stay until the checkpoint is deleted (`sandbox_volumes.node_copy_deleted_at`). An abandoned capture's backup never becomes the session's newest, so the backup sweep deletes it.
  - **Sync:** vmmd flushes the guest with the `sync` guest op (no shell needed), and falls back to `/bin/sh -c sync` for a guest-init from before it.
  - **Credentials and creator (after ADR-20261208174206, ADR-20261209153953):** a session from a checkpoint keeps its source's brokered credentials, as a fork does, because the capture's guest trusts that CA and holds those placeholders. Past the CA's NotAfter vmmd refuses to wake it (`credential_broker_unsupported`). Starting one passes the calling key's budget gate and records that key as the session's creator.
  - **Ask times:** a checkpoint capture or requested version answers the requests made by the database time of the lease renewal that reported them, never agentd's clock.
  - A new session with named volumes cold boots, never from a warm snapshot. vmmd refuses named volumes with a task.
  - **Reattach:** a persistent session whose stream was lost keeps its VM for a reattach (ADR-20261122132055 §7), with its named volume drives and writer state. agentd sends no named volumes on a reattach, and vmmd refuses them there. The read-only versions stay referenced until the VM is destroyed: by the reattached stream's end, the grace timer, or vmmd's stop.
  - **Final version:** the guest is thawed if frozen and synced before the final version, as before a requested one, so it holds what the session wrote last.
  - **Writer moves:** recording a version on a new node returns the node that held the writer's copy before; agentd deletes that stale copy there. vmmd refuses the delete while a session on that node writes the volume.
- **Fork and checkpoint:** read-only attachments carry over by version (§2.5).
  - A fork copies its source's attachments, the same version, mount path and drive position.
  - A checkpoint keeps them in `sandbox_checkpoint_volumes` (migration `…300`), and each session it starts attaches them.
  - Those sessions restore the capture with the drives staged read-only under the jail names the capture recorded (`RestoreSpec.SandboxNamedVolumes`). vmmd accepts named volumes on a capture restore only when every one is a pinned read-only version. Any other session with named volumes still cold boots.
  - Refused with `sandbox_volume_rw_attached`: a session that writes a named volume, or reads one that had no version, since there is no version to carry. A persistent fork, or a persistent start of a checkpoint that carries volumes, is allowed since pause and resume landed: the carried versions are pinned and stored, which is what a persistent reader needs.
  - While a live checkpoint names a volume, the sweep keeps its version and the volume is not deleted (`409 sandbox_volume_in_use`). A start whose volume was deleted anyway is refused.
  - The guest's memory holds the read-only filesystem as mounted from that version. The node's materialised file is the same version's data, with its journal replayed again. A metal run must show a fork reading the volume after restore.
- **Mount paths:** at most 96 bytes (`api.SandboxVolumeMountPathMax`), with no spaces, commas, colons, quotes or backslashes, because they ride the kernel command line: `gregale.volumes=<drive>:<path>:<rw|ro>,…`. guest-init mounts only the drives listed there, and never treats a listed drive 2 as the workspace volume.
- **Data path:**
  - A writer's file and a reader's materialised version both live in the workspace volume store: the writer's under the volume's ID, the reader's under `ro-<version>` (`ro-empty-<volume>` for a volume without versions).
  - A writer is prepared as a workspace volume is: from the node copy when that is newest, otherwise from the newest version.
  - A version is materialised once per node, its journal replayed with `e2fsck -p -f`, and removed when its last reading VM on the node ends. It is not left to cache eviction. vmmd removes every `ro-` file and its backup clones as it starts (`RemoveStaleNamedVolumeReads`): no VM survives a vmmd restart (detached VMs are destroyed as it stops), and a resume materialises its versions again.
- **Session view:** `GET /v1/sandboxes/{id}` lists the session's attachments as `volumes` (volume ID, name, mount path, mode, pinned version) while the flag is on. The list and batch views leave them out.
- **Versions:** the writer's vmmd backs up every `SandboxVolumeBackupSec` and once more on close (`final`), before the stream ends. agentd records each version under the writer's lease token, and the final one releases the lease. A writer that ends any other way gives the lease up in the sweep a minute later, losing at most one interval.
- **Sweep:** deletes manifests of versions no longer kept (§2.6), every version of a deleted volume, and a deleted volume's node copy.
- **Metering, chunk dedup (§1.6, §2.6):** the hourly sweep counts each account's distinct chunks once in `sandbox_storage` volume bytes, across paused sessions' newest backups, live checkpoints' backups and named volume versions.
  - Once per UTC hour, while the hour is not recorded yet, agentd lists those manifests (`MeteredSandboxVolumeManifests`), reads them and passes each account's distinct chunk count × 4 MiB to `RecordSandboxStorageHour`.
  - Parsed chunk sets are cached in memory, since a manifest never changes. The cache keeps at most 2 Mi hashes (64 MiB) and forgets the oldest past that.
  - A manifest it cannot read, such as one not uploaded yet, counts its `data_chunks`. If listing fails, every volume byte is summed per backup as before.
- **Not built:** every slice is built; the journey is built (`named_volumes` in `TestSandboxes`); the metal run is pending. Booting a VM with the extra drives and guest mounts still needs a metal run.

## Amendment 1 (2026-12-14): a resume from an older version needs the owner

Owner decision, 2026-12-14. Before this amendment, a paused writer whose pause stored no version, and whose node had not come back within `SandboxPinnedResumeWaitSec`, cold-booted from the newest stored version on its own. Everything the session wrote after that version was dropped without telling anyone. Now that resume stops and asks the owner.

- **Refused:** a resume past the wait, without the owner's acceptance, is refused with `409 sandbox_volume_version_behind`. The session stays paused with its capture, and the same code and message become its outcome until it resumes. The refusal happens at either of two points:
  - apid refuses the request when the wait was already over when it was asked.
  - agentd refuses the claim when the wait ran out while the request was waiting for the node. The session goes back to paused with the outcome.
- **Accepted:** `POST /v1/sandboxes/{id}/resume` with `{"accept_older_volume_versions": true}`, or `gregale sandbox session resume <id> --accept-older-volume-versions`, stamps `sandbox_session_volume_attachments.older_version_accepted_at` on the session's pinned read-write attachments. The resume then cold-boots from the newest stored versions, as it did before this amendment. An acceptance counts only if it is at or after the attachment's `pause_version_missing_at`. A body is optional, so clients from before this amendment send none and are refused as described above.
- **Other choices:** the owner may wait for the node to come back (a resume on it restores the capture), or delete the session.
- **Implicit resumes never accept.** A data-plane call to the paused session is answered as a paused session, the refusal stays its outcome, and the call is not asked again within the implicit-resume throttle.
- **Pins clear on every resume of a pinned session,** whether the node came back or the owner accepted: once the session runs, its copies are current. A later pause without a version pins it afresh and needs a new acceptance, so an old acceptance never covers a later loss.
- **No new event.** The refusal is the session's outcome. The bus stays as it was: a resuming → paused move emits nothing.

## Amendment 2 (2026-12-16): an account flag for each, on top of apid's switches

Owner decision, 2026-12-16: everything behind feature flags. Checkpoints and named volumes are now product capabilities of their own in `pkg/productcap`: `sandbox-checkpoints` and `sandbox-named-volumes`, internal, children of `agents`. Each has a platform flag (`sandbox_checkpoints`, `sandbox_named_volumes`), off by default, so an operator releases them account by account, as with every capability flag.

- **Both gates decide.** apid's `FAAS_SANDBOX_CHECKPOINTS` / `FAAS_SANDBOX_NAMED_VOLUMES` (and `FAAS_SANDBOX_PERSISTENT`) still say whether the platform can serve them. The account flag says who may use them.
- **Routes:** the capability gate hides `/v1/sandbox-checkpoints`, `/v1/sandboxes/{id}/checkpoints` and `/v1/sandbox-volumes` for an account whose flag is off (404 `no such API route`).
- **Session create:** `POST /v1/sandboxes` belongs to `agents`, so a create with `checkpoint` or `volumes` asks the account flag itself and answers `422 sandbox_unsupported` when it is off, as it does with the switch off.
- **Capability view:** `GET /v1/capabilities` lists both in `hidden_capabilities` while the account's flag or apid's switch is off. The CLI hides `sandbox-checkpoints` / `sandbox-volumes`, and the MCP server leaves out the checkpoint and volume tools (each set on its own capability, and with `agents` when that is hidden).
- **SDKs:** the E2B-style shims (TypeScript and Python) gain checkpoint list, get and delete and a `Volume` class (create, get, list, versions, publish, grow, delete). Off for an account, they raise `UnsupportedError` / `NotFoundError`; a delete reads only `sandbox_checkpoint_not_found` / `sandbox_volume_not_found` as "none".

## Amendment 3 (2026-12-26): every capture syncs the guest first

**Context.** §1.4 cold boots a session on its captured drive when the memory cannot restore. That drive was only as complete as the guest's last write-back. guest-init grows drive1's filesystem at boot, and a session paused soon after its start was captured with the new size on the drive and the new block groups still in memory. On the metal host, three of three such captures failed their cold boot: `Block bitmap for group 4 overlaps superblock`. Only a session that writes a named volume synced before a pause.

**Decision.** vmmd syncs the guest (`SyncSandbox`) before every pause, fork and checkpoint capture.

- A guest that cannot sync within its 30 s limit is captured anyway, as before: the capture's memory holds the writes, and a restore needs nothing more.
- The sync counts in the reported pause and fork time.
- **Limit.** A process that keeps writing between the sync and the capture still leaves its last writes in memory only, so a cold boot sees the drive as after a power cut.

## Consequences

- An E2B- or Daytona-style "snapshot a prepared sandbox and start from it" works with memory, workspace and root filesystem kept, and fans out to N sessions per call.
- Checkpoints cost storage for as long as they live. The count cap and GB-month billing bound it, and chunk dedup keeps a family of similar checkpoints cheap.
- Named volumes give producer-to-consumer sharing and read-mostly sharing (datasets, weights, caches) without breaking the block-devices-only rule. Concurrent writers still need a bucket.
- Read-only versions are cached once per node, so many readers on a node cost one copy of disk.
- A session with a rw named volume can be neither forked nor checkpointed. That trade keeps the single-writer rule simple.
