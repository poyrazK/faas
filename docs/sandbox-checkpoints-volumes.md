# Reuse a prepared sandbox and share data between sessions

Two features save setup time and move data between sandbox sessions:

- **A checkpoint** saves a running session once: its memory, its root
  filesystem and its `/workspace`. Any number of sessions then start from it,
  with packages installed and processes running, for as long as the checkpoint
  exists.
- **A named volume** is a disk that belongs to your account, not to a session.
  One session writes it at a time. Any number of sessions read a stored
  version of it.

Both are off until they are switched on for your account.

## Save a session as a checkpoint

Prepare a session the way every run should start: clone the repository,
install dependencies, warm a cache, start a dev server. Then save it:

```sh
gregale sandbox checkpoint create <session-id> --name warm-env
```

The session keeps running while it is captured. The command waits until the
checkpoint is `ready`, which means its capture is in object storage; pass
`--no-wait` to return while it is still `saving`.

- **From the API:** `POST /v1/sandboxes/{id}/checkpoints` with
  `{"name": "warm-env"}`, then read `GET /v1/sandbox-checkpoints/warm-env`
  until `state` is `ready`. A `failed` checkpoint says why in `error`.
- **From the Agents SDK:** `await session.checkpoint('warm-env')` resolves
  once it is ready.
- **From the E2B-compatible SDKs:** `await sandbox.createCheckpoint('warm-env')`
  (TypeScript) or `sandbox.create_checkpoint("warm-env")` (Python) waits until
  it is ready. `Sandbox.listCheckpoints()`, `getCheckpoint(name)` and
  `deleteCheckpoint(name)` manage them (`list_checkpoints`, `get_checkpoint`,
  `delete_checkpoint` in Python), and the `Volume` class manages named
  volumes: `create`, `get`, `list`, `listVersions`, `publish`, `grow` and
  `delete`.
- **Which sessions.** The session must be running (ready or frozen). It must
  have no session environment variables set, or the checkpoint fails with
  `session_env_set`, so clear them before you checkpoint.
  A session that writes a named volume cannot be checkpointed
  (`sandbox_volume_rw_attached`). One that reads volumes can, and the sessions
  started from it read the same versions.

## Start sessions from a checkpoint

```sh
gregale sandbox session create --checkpoint warm-env
gregale sandbox checkpoint start warm-env --count 10
```

Each session restores the checkpoint's memory and disk, with its own network
address, tokens, clock and random state. The checkpoint fixes the session's
shape (preset or image, RAM, vCPUs, network mode, volume size) and its
named volumes, so a start takes only `kind`, `labels`, `idle_timeout_s` and
`lifetime_s`; any other field is refused.

- **From the API:** `POST /v1/sandboxes` with `{"checkpoint": "warm-env"}` for
  one session, or `POST /v1/sandbox-checkpoints/warm-env/start` with
  `{"count": 10}` for many, admitted all at once or not at all. Sessions are
  ephemeral unless `kind` says `persistent`.
- **From the Agents SDK:** `options.checkpoint: 'warm-env'` on `create`, or
  `await client.startCheckpoint('warm-env', { count: 10 })`, which resolves
  once every session runs.
- A process that keeps its own random generator must reseed it in each
  session, as after a fork.

## Save a sandbox's files when it ends

An ephemeral session's disk is deleted when the session ends. Ask for it to be
saved when you create the session:

```sh
gregale sandbox session create --snapshot-on-exit
```

When the session ends, its whole writable disk is kept as a checkpoint named
`exit-<session id>`: `/workspace` and everything you installed. Start from it
once it is `ready`:

```sh
gregale sandbox session create --checkpoint exit-<session-id>
```

Add `--snapshot-on-exit` to that one too, and the work goes on from session to
session.

- **What is not saved:** memory, running processes, session environment
  variables, `/tmp` and `/dev/shm`. A session from an exit snapshot boots
  fresh with the files in place.
- **Which ends count:** a close, the idle timeout, the lifetime, a revoked key,
  a spent budget or spend cap, and a node that stops serving sessions. Calls still running
  are ended first. Nothing is saved when Gregale ends the session (a suspended
  account, for example) or when its VM is lost.
- **See how it went:** `exit_snapshot` on `GET /v1/sandboxes/{id}` is `pending`
  while the session runs, then `saved` with a `checkpoint_id`, or `failed` with
  the reason in `error`. The session always ends on time, saved or not.
- **At the checkpoint limit** the save fails with `checkpoint_limit`, and none
  of your other checkpoints is removed.
- **It expires.** An exit snapshot is deleted after your plan's snapshot
  retention: 7 days on Hobby, 30 on Pro, 90 on Scale. `expires_at` says when. A
  checkpoint you make yourself never expires.
- **Files on disk are kept as they are,** including any secret a program wrote
  there.
- **Not with** `kind: persistent`, named volumes or an identity.
- **From the API:** `"snapshot_on_exit": true` on `POST /v1/sandboxes` or on a
  checkpoint's `/start`.
- **From the SDKs:** `snapshotOnExit: true` (Agents SDK and E2B-compatible
  TypeScript) or `snapshot_on_exit=True` (Python).

## Manage checkpoints

```sh
gregale sandbox checkpoint list
gregale sandbox checkpoint get warm-env
gregale sandbox checkpoint delete warm-env
```

A checkpoint's `stored_bytes` count as sandbox storage until it is deleted.
Sessions started from it keep running after it is deleted. Plans hold
`SandboxCheckpointsMax` checkpoints: Hobby 3, Pro 20, Scale 100. Failed ones
count until you delete them.

## Share data with a named volume

Create a volume, then attach it to sessions at create:

```sh
gregale sandbox volume create data --size-gb 10
gregale sandbox session create --volume data:/data            # the writer
gregale sandbox session create --volume data:/data:ro         # a reader
gregale sandbox session create --volume data:/data:ro@<version>
```

- **One writer.** A read-write attachment takes the volume's writer lease; a
  second writer is refused while the first lives. The writer's data is backed
  up as a new version every 10 minutes and when it closes, which releases the
  lease.
- **Many readers.** A read-only attachment mounts a stored version: the newest
  one at create, or the one named after `@`. Readers never see later writes;
  start a new reader to pick them up.
- **Publish now.** `gregale sandbox volume publish data` asks the writer to
  store a version at once and waits until it is the newest, so a reader
  started next sees what was just written.
- **Copy a version.** `gregale sandbox volume create copy --from-version
  <version>` makes a new volume from a stored version. It shares the version's
  data instead of copying it, and attaches once the copy is recorded.
- **Mount paths** are absolute, at most 96 bytes, outside the system
  directories, `/workspace` and `/tmp`, and contain no spaces, commas, colons,
  quotes or backslashes.

From the API, `POST /v1/sandbox-volumes` creates a volume and
`POST /v1/sandboxes` takes
`"volumes": [{"volume": "data", "mount_path": "/data", "mode": "ro"}]`. From
the Agents SDK, `client.createVolume('data', { sizeGb: 10 })` creates it,
`options.volumes: [{ volume: 'data', mountPath: '/data', mode: 'ro' }]`
attaches it, and `client.publishVolumeVersion('data')` publishes.

## Manage volumes

```sh
gregale sandbox volume list
gregale sandbox volume get data
gregale sandbox volume version list data
gregale sandbox volume resize data --size-gb 20
gregale sandbox volume delete data
```

- A volume grows while no session writes it, and never shrinks.
- A volume cannot be deleted while a live session attaches it
  (`sandbox_volume_in_use`).
- Versions younger than 24 hours are kept, with the newest one and any version
  a session or checkpoint still reads; older ones are removed.
- Stored versions count as sandbox storage. Chunks shared between versions,
  copies and checkpoints count once.
- Plans hold `SandboxNamedVolumesMax` volumes (Hobby 5, Pro 20, Scale 100), up
  to `SandboxVolumeMaxGB` each (10, 50 and 200 GB). A session attaches at most
  `SandboxVolumeAttachMax` of them (2, 4 and 8). Free has neither checkpoints
  nor named volumes.

## Pause a session that writes a volume

A persistent session that writes a named volume stores a version of it as it
pauses, and resumes on that version anywhere.

If that version could not be stored, the newest copy of the volume is on the
node the session paused on, and the resume waits for that node. If the node
has not come back after 30 minutes, the resume is refused with
`409 sandbox_volume_version_behind`, and the session stays paused with that
code as its outcome. You choose what happens next:

- **Wait** for the node to come back, then resume again. Nothing is lost.
- **Accept the older version.** Everything the session wrote since that
  version is lost, and it boots without its memory:

  ```sh
  gregale sandbox session resume <id> --accept-older-volume-versions
  ```

  From the API, `POST /v1/sandboxes/{id}/resume` with
  `{"accept_older_volume_versions": true}`. From the Agents SDK,
  `client.resume(state, { clientOptions: { acceptOlderVolumeVersions: true } })`.
  From the E2B-compatible SDKs,
  `Sandbox.connect(id, { acceptOlderVolumeVersions: true })` (TypeScript) or
  `Sandbox.connect(id, accept_older_volume_versions=True)` (Python); without
  it, `connect` raises `VolumeVersionBehindError`
  (`VolumeVersionBehindException` in Python). The MCP tool
  `gregale_resume_sandbox` takes `accept_older_volume_versions`.
- **Delete** the session.

A call to a paused session's ports or files never accepts on your behalf. The
call answers as if the session were still paused.
