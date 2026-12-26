# Share a folder between sandbox sessions

Save one folder of a session, such as `node_modules`, a cloned repository or a
model cache, and mount it in other sessions. Each session gets its own
writable copy, so its changes never reach the saved folder or another session.

## With the SDKs

```ts
import { Sandbox } from '@gregale/sandbox-e2b';

const setup = await Sandbox.create({ network: 'registries' });
await setup.commands.run('cd /workspace && npm install express');
const deps = await setup.snapshotFolder('/workspace/node_modules');
await setup.kill();

const worker = await Sandbox.create({
  folders: [{ snapshotId: deps.snapshotId, path: '/workspace/node_modules' }],
});
```

```python
from gregale_sandbox_e2b import Sandbox

setup = Sandbox.create(network="registries")
setup.commands.run("cd /workspace && npm install express")
deps = setup.snapshot_folder("/workspace/node_modules")
setup.kill()

worker = Sandbox.create(folders={"/workspace/node_modules": deps.snapshot_id})
```

`create` returns once the folders are in place; if one cannot be mounted, the
session is closed and the call throws. To mount into a session that already
runs, call `mountFolder(snapshotId, path)` (`mount_folder` in Python).

## With the CLI

```sh
SNAPSHOT=$(gregale sandbox session folder save $SESSION /workspace/node_modules)
gregale sandbox session folder mount $OTHER $SNAPSHOT --to /workspace/node_modules
```

## With the API

- Save: `POST /v1/sandboxes/{id}/workspace:persist` with
  `{"path": "node_modules"}` and the session's token. It answers
  `snapshot_id`.
- Mount: `POST /v1/sandboxes/{id}/folders` with
  `{"snapshot_id": "...", "path": "/workspace/node_modules"}` and your API
  key. The session must be running.

## Rules

- **Where.** Both the saved folder and the mount path are inside `/workspace`.
  The mount path must be new or an empty directory; missing parent directories
  are created. A path that holds files answers
  `sandbox_directory_not_empty`.
- **What is kept.** Files, directories, permissions and symbolic links. File
  owners are not: mounted files belong to the session's user.
- **All or nothing.** The files appear at the path only after the whole
  archive was unpacked and its checksum matched.
- **Size and time.** A folder is copied into the session, so mounting takes
  longer the larger it is, and fails after 90 seconds. For data too large to
  copy, or data every session should read without copying, use a
  [named volume](sandbox-checkpoints-volumes.md#share-data-with-a-named-volume).
- **How long.** A saved folder is a workspace snapshot. It counts toward your
  plan's snapshot storage and expires with it: Hobby 1 GB for 7 days, Pro
  10 GB for 30 days, Scale 50 GB for 90 days. The Free plan has none. Delete
  one earlier with `DELETE /v1/sandbox-snapshots/{id}`; sessions that mounted
  it keep their copies.

To keep installed packages, memory and running processes too, save a
[checkpoint](sandbox-checkpoints-volumes.md) instead.
