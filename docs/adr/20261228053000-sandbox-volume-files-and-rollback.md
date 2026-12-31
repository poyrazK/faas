# Roll a sandbox volume back and reach its files without a session

Status: proposed

Date: 2026-12-28

Amends: ADR-20261209094558 §2.4 and §2.6 (named volumes: what is done with a
version, and how long it is kept).

## Context

A named volume keeps a version of itself every few minutes. Two everyday
things still needed a session:

- **Going back.** After a bad run a customer could only create another volume
  from an older version, and change every session that names the first.
- **Looking inside.** Listing a directory, fetching one result or placing one
  config file meant starting a sandbox that attaches the volume.

## Decision

Both are behind one apid switch, `FAAS_SANDBOX_VOLUME_FILES`, off by default,
on top of the switch and the account flag named volumes have.

### 1. Rollback

`POST /v1/sandbox-volumes/{id}/rollback {version}`. agentd stores the chosen
version's manifest again as the volume's newest version (reason `rollback`).
The chunks are shared, so it costs one small object whatever the size.

- **Nothing is lost.** The versions in between stay. Rolling back to the one
  that was newest undoes it. A rollback to the newest version does nothing,
  unless a lost session left unsaved writes (§3): it then gives those up.
- **Only an idle volume.** It is refused while a session writes the volume,
  while a copy is being made and while uploads wait. No session attaches the
  volume until the rollback is stored.
- **Later than what it replaces.** The new manifest is stamped after the
  newest one even if the node that took that one has a fast clock. A node keeps
  its own copy of a volume unless the store has a later backup, so an old stamp
  would have undone the rollback silently on that node.
- **A damaged newest version does not stop it.** The time then comes from the
  version's row. Writes a lost session never stored are given up: the owner
  chose another state, and may do so because no session starts on this one. If the chosen version is the one that cannot be read, the
  rollback is dropped and the volume keeps its newest version.
- **Versions are kept longer.** A version stays for 24 hours after a later one
  replaced it. Before, it stayed for 24 hours after it was taken, so a volume
  written once a week had nothing to go back to.

### 2. Listing and reading files

`GET …/files:list` and `GET …/files`, of any stored version, the newest by
default. While a session writes the volume this is its newest stored version,
and every answer names it.

- **apid reads the stored chunks itself** with a read-only ext4 reader in Go
  (`pkg/ext4read`). No node, VM or mount is involved, so reading works while the
  volume is attached, and the host kernel still never sees a filesystem a guest
  wrote.
- **The image is hostile input.** The reader bounds every length, count, depth
  and loop, checks extents against the image, and answers an error for what it
  does not know. It is Go, so a bug is an error or a panic of one request.
- **The journal** of a volume copied from under a running guest is replayed in
  memory, so the files are those the guest would find after a power cut.
- **Symlinks are shown, not followed.** Special files are listed and cannot be
  read.
- **Bounds:** 1,000 entries a page, 1 GiB a file, a journal of 1 GiB, and 64
  MiB of chunks kept in an apid. An account has four listings and downloads at
  once and an apid 64. At most eight read chunks at any moment, two of them of
  one account, and none while it waits for its client. Opening a version and
  finding a path, whose cost its writer decides, ends after 30 seconds. A download takes one byte range.

### 3. Uploading a file

`PUT …/files?path=…`, at most 16 MiB, answers `202` with an upload to poll.

- **apid** records the upload, stores its bytes in the shared store and marks it
  pending. **agentd** takes a volume's pending uploads, up to 32 files or 64
  MiB, and asks schedd for a node: the one that held the volume, or another of
  the agent pool. **vmmd** there makes a copy of the newest version, writes the
  files with debugfs in the guest disk sandbox (ADR-20261025090100), stores the
  copy as a new version (reason `upload`) and deletes it.
- **An apid receives 64 uploads at once**, four of them of one account: each is
  staged on its disk.
- **A volume no session writes.** An upload is refused under a writer. While
  uploads are pending a session can attach the volume read-only and not
  read-write, so neither overwrites the other. A volume changes in one place at
  a time.
- **One file fails alone.** A path below a file, a directory at the path or a
  full volume fails that upload with the reason. The rest go into the version.
  Of two uploads of one path the later wins. An error without a known reason
  fails the try. After two tries together the uploads are tried one at a time,
  so a bad one does not take the others with it.
- **A path that cannot be read** is reported as damage only from a whole copy.
  In one that loads on demand the store may be away, so the try fails.
- **Not over unsaved writes.** A writer that ran and ended without a final
  version leaves its last writes in its node's copy, which the next writer there
  keeps. An uploaded version would replace that copy, so the upload is refused
  until a writer stores a version or the volume is rolled back.
- **A node that is away or busy** is passed over for another, and one that does
  not answer has half the time left. The upload is tried five times over a few
  minutes. Then it fails and the volume can be written again. After a failed try
  every upload of the volume begun over 30 minutes ago fails too, so a volume
  that takes a node's full ten minutes each time is held for 40 at most.
- **One volume of an account** is written at a time, so its slow ones do not
  hold up other accounts' uploads.
- **Every version tried is remembered** with its uploads. One a node stored
  whose answer was lost is deleted when the uploads are forgotten, a day later.
- **Paths** hold letters, digits and `. _ @ + - /`. The edit tool reads a
  script, and no other character is safe in it. Other names, larger files and
  deletions go through a session.
- **Ownership.** New files and directories belong to the sandbox user.

## Rejected

- **A short-lived sandbox for each request.** It needs no new parser. It also
  costs a boot and a place for every listing, and cannot read a volume without
  a compute node to spare.
- **Mounting on a node.** The host kernel never mounts a filesystem a guest
  wrote.
- **Writing in apid.** A writer of ext4 is far more code than a reader, and a
  bug in it damages a customer's data. e2fsprogs is already used and confined.

## Consequences

- apid parses customer disks. The reader has a fuzz target, and a test that
  damages images thousands of times.
- An upload costs a version. Small files sent together share one.
- Volumes keep more versions than before, by one day after each replacement.
- An older agentd stores a rollback without the later stamp, so a node may keep
  its own newer copy, and never finishes an upload. The switch goes on after
  every agentd, schedd and vmmd runs the release.

## Amendment 1 (2026-12-29): edits, larger files, comparing versions, granted nodes

### Delete, move and create a directory

`DELETE …/files?path=&recursive=`, `POST …/files:move {from, to}` and
`POST …/files:mkdir {path}` answer `202` with the same record an upload has, and
go the same way: pending on the volume, taken by agentd in order with the
uploads, written by debugfs on a node into one new version (§3). They are
refused and fail for the same reasons.

- **A directory with files in it** is deleted only with `recursive`.
- **A move never replaces.** A target that exists fails it. A directory is
  renamed within its parent only: debugfs does not rewrite `..`, so moving one
  elsewhere would damage the filesystem.
- **`mkdir`** makes missing parents, and fails when a file is at the path.
- **On a full volume** uploads that do not fit fail alone. A delete behind them is
  still made, and an upload behind the delete is tried in the room it made.
- **An older vmmd or agentd** does not know the operation and looks for the bytes
  of an upload, which do not exist. The change fails and nothing is written.

### Uploads of 64 MiB

An upload may be 64 MiB, before 16. One node batch holds 64 MiB, so a large one
goes alone. An apid receives 32 uploads at once, before 64, because each is
staged on its disk.

### Comparing two versions

`GET …/files:diff?from=&to=&path=` names what was added, removed and modified.
apid reads both versions' directories and inodes, not the files' contents.

- **A file is modified** when its inode's number, size, mode, owner, times or
  generation differ. An uploaded file gets a generation of its own, so two
  uploads of one size within a second differ. A session that rewrites a file with
  the same content is reported as a change.
- **A directory only one version has** stands for its contents.
- **Bounds:** 1,000 changes, 100,000 entries read and 20 seconds. An answer that
  stopped there says `truncated`; a `path` narrows it.

### Nodes without a store key

A node on storage grants (ADR-20261117190000) may reach volume data while it
runs a session of the account, or while it writes the account's uploads. For the
second, schedd now names the nodes it may pick (`PlaceSandboxVolumeWrite`) and
agentd records them on the claimed uploads before it asks for the write. The
key rules are in that ADR's amendment 3. The nodes besides the one that held the
volume are picked anew for each try, so a few broken ones do not fail it.

"Other names, larger files and deletions go through a session" (§3) now holds
for other names and larger files only.

## Rollout

`docs/runbooks/SandboxCheckpointsVolumesSwitchOn.md`, "Files and rollback".
