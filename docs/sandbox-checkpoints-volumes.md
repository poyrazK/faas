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
named volumes, so a start takes only `name`, `get_or_create`, `kind`, `labels`,
`idle_timeout_s` and `lifetime_s`; any other field is refused. See
[Name a session](sandbox-migration.md#name-a-session).

- **From the API:** `POST /v1/sandboxes` with `{"checkpoint": "warm-env"}` for
  one session, or `POST /v1/sandbox-checkpoints/warm-env/start` with
  `{"count": 10}` for many, admitted all at once or not at all. Sessions are
  ephemeral unless `kind` says `persistent`.
- **From the Agents SDK:** `options.checkpoint: 'warm-env'` on `create`, or
  `await client.startCheckpoint('warm-env', { count: 10 })`, which resolves
  once every session runs.
- A process that keeps its own random generator must reseed it in each
  session, as after a fork.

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
gregale sandbox volume create data --size-gb 1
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
the Agents SDK, `client.createVolume('data', { sizeGb: 1 })` creates it,
`options.volumes: [{ volume: 'data', mountPath: '/data', mode: 'ro' }]`
attaches it, and `client.publishVolumeVersion('data')` publishes.

## Go back to an earlier version

```sh
gregale sandbox volume version list data
gregale sandbox volume rollback data --to <version>
```

The version you name becomes the volume's newest one again. The versions in
between stay, so you can undo a rollback by rolling back to the version that was
newest before it. The command waits until the rollback is stored; pass
`--no-wait` to return at once.

A volume can be rolled back while no session writes it. Close or delete the
writer first (`sandbox_volume_in_use`).

From the API, `POST /v1/sandbox-volumes/data/rollback` with
`{"version": "<version>"}`. Read the volume until `copy_from_version` is gone.
If the version cannot be read any more, the rollback is dropped: the volume
keeps the `latest_version` it had, and the command says so.

## Reach a volume's files without a session

```sh
gregale sandbox volume file list data /models
gregale sandbox volume file download data /models/config.json
gregale sandbox volume file upload data config.json /models/config.json
gregale sandbox volume file move data /models/config.json /models/old.json
gregale sandbox volume directory create data /results/today
gregale sandbox volume file delete data /models/old.json
```

- **List and download** read the volume's newest stored version, or the one you
  name with `--version`. They work while a session writes the volume, but do not
  show what it wrote since that version. Run `gregale sandbox volume publish
  data` first to see it.
- **Upload** needs a volume no session writes. The file goes into a new version
  and replaces what was at its path; missing directories are created. The
  command waits until the file is in the volume. Until then no session can
  attach the volume read-write. An upload that keeps failing is given up after
  about half an hour.
- **Move, make a directory and delete** work like an upload: they need a volume
  no session writes, go into a new version, and the command waits for it.
  `--recursive` deletes a directory with everything in it. A move does not
  replace what is at the new path, and renames a directory only within the
  directory it is in.
- **After a lost session.** If the last session that wrote the volume ended
  before its last writes were stored, an upload or another change is refused with
  `409 sandbox_volume_version_behind`. Start a session that attaches the volume
  read-write and close it, then upload. A rollback, also to the newest version,
  gives those writes up.
- **Limits.** An upload is at most 64 MiB. The path of an upload, a move, a new
  directory or a delete holds letters, digits and `. _ @ + - /` only. A download
  is at most 1 GiB. An account runs four listings, comparisons and downloads and
  sends four uploads at once. For anything else, use a session that attaches the
  volume.
- **Symlinks** are listed with their target and are not followed.

From the API:

| Request | What it does |
| --- | --- |
| `GET /v1/sandbox-volumes/data/files:list?path=/models` | Lists a directory, 1,000 entries at a time (`next_cursor`). |
| `GET /v1/sandbox-volumes/data/files?path=/models/config.json` | Downloads a file. A `Range` request for one range works; one for several gets the whole file. `X-Gregale-Volume-Version` names the version. |
| `PUT /v1/sandbox-volumes/data/files?path=/models/config.json` | Uploads the request body. Answers `202` with an upload. |
| `DELETE /v1/sandbox-volumes/data/files?path=/models/old.json` | Deletes a file; `&recursive=true` a directory with its contents. Answers `202`. |
| `POST /v1/sandbox-volumes/data/files:move` | Moves `{"from": "/a", "to": "/b"}`. Answers `202`. |
| `POST /v1/sandbox-volumes/data/files:mkdir` | Makes the directory `{"path": "/results/today"}`. Answers `202`. |
| `GET /v1/sandbox-volumes/data/uploads/<id>` | Reads an upload or another change: `pending`, `applied` with its `version`, or `failed` with the reason. |
| `GET /v1/sandbox-volumes/data/files:diff?from=<version>&to=<version>` | Names what differs between two versions. |

From the Agents SDK, `client.volumeFiles('data')` has `list`, `read`, `write`,
`delete`, `move`, `mkdir` and `diff`, and `client.rollbackVolume('data', version)`
goes back. The E2B-compatible SDKs have the same calls on `Volume`.

## See what changed between two versions

```sh
gregale sandbox volume diff data <from-version>
gregale sandbox volume diff data <from-version> <to-version> --path /results
```

The answer names each path that was `added`, `removed` or `modified`; without a
second version it compares with the newest one. A directory that only one
version has stands for everything in it. A file counts as modified when it was
written again, also with the same content. An answer that reached its limit of
1,000 changes says so: narrow it with `--path`.

## Manage volumes

```sh
gregale sandbox volume list
gregale sandbox volume get data
gregale sandbox volume version list data
gregale sandbox volume resize data --size-gb 5
gregale sandbox volume delete data
```

- A volume grows while no session writes it, and never shrinks.
- A volume cannot be deleted while a live session attaches it
  (`sandbox_volume_in_use`).
- A version is kept for 24 hours after a later one replaced it. The newest one
  and any version a session or checkpoint still reads stay longer. Of the
  automatic backups, only the last of each ten minutes is kept.
- Stored versions count as sandbox storage. Chunks shared between versions,
  copies and checkpoints count once.
- Plans hold `SandboxNamedVolumesMax` volumes (Hobby 2, Pro 3, Scale 5), up
  to `SandboxNamedVolumeMaxGB` each (1, 5 and 10 GB). A session attaches at
  most `SandboxVolumeAttachMax` of them (2, 3 and 4). Free has neither
  checkpoints nor named volumes. Keep larger data in a bucket.
- A session starts once a server has disk for its volumes at full size. When
  none has, the session waits in the queue like any other that finds no room.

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
