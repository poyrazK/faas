# ADR-20261218140941 · Sandbox workspace sync

- **Status:** proposed (slices 1–4, 5a–5b and 6 built)
- **Date:** 2026-12-18
- **Amends:** ADR-20261027090013 §4 (sandbox data plane: two new guest ops
  and two routes).

## Context

A coding agent that works on a large repository from a laptop, and runs
builds and tests in a sandbox, has to move its tree there and keep it
current. Today it can upload a whole directory (`workspace:hydrate`,
`session import`), write files one at a time (`PUT files`), or check out a
connected repository (`checkout`). None of them sends only what changed, so
every round trip after an edit re-uploads everything or makes the agent
track changes itself; and none notices that the sandbox changed a file the
push is about to overwrite.

## Decisions (owner, 2026-12-18)

1. **Transfer.** Whole changed files first; content-defined chunking
   (FastCDC, ~64 KiB average chunks) later, so an edit in a large file
   sends only the chunks around it.
2. **Conflicts.** A path changed on both sides since they last agreed stops
   the sync and is reported; nothing is changed. `--on-conflict=local` keeps
   the local version, `remote` the sandbox's, and `keep-both` (two-way only)
   keeps the local version at the path and the sandbox's beside it as
   `<name>.remote-conflict` on both sides. A path deleted on one side and
   changed on the other keeps the change under `keep-both`.
3. **`.git`.** Never synced. History reaches a sandbox through the git fast
   path (slice 5): the sandbox checks out from the repository's origin, then
   sync carries the working tree's changes and local commits as a bundle.
4. **Continuous sync (`--watch`).** Does not keep the session from freezing
   or pausing; a local change resumes it (implicit resume) and syncs.

## Design

### Shared core: `pkg/wsync`

The CLI and guest-init run the same package, so both sides pick and hash
files identically.

- **Ignore rules** (widened by amendment 23). `.gitignore` grammar (`!`, trailing `/`, leading or inner
  `/` anchors, `*`, `?`, `[...]`, `**`), last match wins. A sync starts from
  defaults (`node_modules/`, `.venv/`, `__pycache__/`, `.pytest_cache/`,
  `.mypy_cache/`, `.DS_Store`), then the root's `.gitignore`, then its
  `.gregaleignore`, then each nested `.gitignore` as the walk reaches it,
  rewritten as root-anchored patterns (`*.o` in `pkg/` becomes
  `/pkg/**/*.o`). `.git` and root-level `.gregale-sync-*` staging
  directories are always skipped. The client sends the final pattern list
  to the guest, so the sandbox's own ignore files never decide.
- **Manifest.** Every file and symlink the rules keep: slash-separated path,
  type, permission bits, size, and the SHA-256 of a file's contents or a
  link's target. Links are never followed; special files are
  not synced, and empty directories are since amendment 12. A file's *version* is `f:<sha256>` with `:x`
  when executable, a link's `s:<sha256>`, and `-` is absent; two sides with
  one version are in sync. Hashing runs on up to 8 workers, and a cache keyed
  by (path, device, inode, size, mtime, ctime) lets a rescan read only what
  changed; guest-init keeps up to 100,000 hashes per session.
- **Three-way plan.** The client keeps the base, the manifest both sides
  agreed on after the last sync of one local directory to one sandbox
  directory, in the user cache directory
  (`<UserCacheDir>/gregale/sync/<hash of session, local path, remote path>.json`),
  out of the repository. For each path: equal versions are in sync; changed
  only locally is sent (a put, or a delete when gone locally); changed only
  in the sandbox is left (pull brings it, slice 2); changed on both sides to
  different versions is a conflict. Before a first sync the base is empty, so
  files both sides hold alike are in sync and files they hold differently are
  conflicts. After a sync the new base is every path the sides now agree on,
  and the old base for the rest, so a remote-only change or a conflict is
  still seen next time.
- **Apply stream.** A push is one gzip tar. Each entry carries PAX records:
  `GREGALE.sync.op` (`put`/`delete`), `GREGALE.sync.base` (the version the op
  expects to replace; left out by `--on-conflict=local`) and, for a file,
  `GREGALE.sync.hash`. The receiver stages every file in a
  `.gregale-sync-<uuid>` directory at the top of the synced directory (same
  filesystem, so committing is one rename) and checks each hash. Then it
  compares each op's base with what the directory holds *now*: any mismatch
  is a conflict and nothing changes, which also catches a sandbox write made
  after the client read the manifest. Otherwise each op commits in order: a
  file by rename (a reader never sees half a file), a link by replace, a
  delete by remove, pruning directories it empties. A write between the check
  and the commit is not detected; that window is the commit's length.
  Nothing is written through a symlinked directory, and a root-level sync
  never reads or writes the image's template-state directory
  (`/etc/faas/workspace-archive-exclude`).

### Guest ops and routes

| Guest op | Route | Answer |
|---|---|---|
| `file_manifest` (`path`, `ignore`, `max_entries`) | `POST /v1/sandboxes/{id}/files:manifest` `{path, ignore}` | `application/x-ndjson`: one entry per line, then `{"end":{"entries","bytes"}}`. A manifest without its end line was cut short. |
| `file_apply` (`path`, `max_bytes`, `max_entries`; upload = apply stream) | `POST /v1/sandboxes/{id}/files:sync?path=` (gzip body) | `200 {applied, written, deleted, bytes}`, or `409 sandbox_sync_conflict` with `sync_conflicts: [{path, local, remote, base}]`. |
| `file_fetch` (`path`, `max_bytes`, `max_entries`; upload = newline-separated paths, at most 64 MiB) | `POST /v1/sandboxes/{id}/files:fetch?path=` (text body) | `application/gzip`: an apply stream without bases, a put per file or link, a delete per path that no longer exists. A failure after the first byte aborts the response. |

| `file_fetch` with `chunked` | `POST files:fetch?path=&chunked=true` | as above, but a file of 256 KiB or more is a chunk list (PAX `chunked=1`, `size`) instead of its bytes. |
| `chunks_missing` (`path`; upload = `{hashes, sources}`) | `POST files:chunks-missing?path=` (JSON) | `{missing: [...]}`: the hashes neither the guest's chunk store nor the source files (indexed first) hold. At most 20,000 hashes and 10,000 sources. |
| `chunks_put` (`path`, `max_bytes`; upload = chunk tar) | `POST files:chunks-put?path=` (gzip body) | `{stored, bytes}`. Each chunk is checked and stored as it arrives, so a put cut short keeps what came. At most 4,096 chunks. |
| `chunks_get` (`path`; upload = newline-separated hashes) | `POST files:chunks-get?path=` (text body) | `application/gzip`: a chunk tar, each entry named by its hash. |

Bounds: `SandboxArchiveEntriesMax` files per manifest and changes per push;
a push unpacks to at most the token's `WorkspaceMaxBytes`; at most
`wsync.MaxPatterns` (4,096) patterns of 1 KiB. Both routes are data-plane
calls and resume a paused session like any other.

### Pull (slice 2)

The plan is three-way in both directions (`--direction both`, the default;
`push` or `pull` is one way and reports the other side's changes as left).
Pulls run before pushes, so a keep-both copy exists locally before the push
sends it. The CLI fetches the files and links to pull with `file_fetch` and
writes them with the same apply engine the sandbox uses for a push: staged,
one rename per file, and each change expecting the local version the plan
saw, so a local edit made during the sync is a conflict. Because the sandbox
is not trusted, the pull also refuses any op it did not ask for, any file
whose version differs from the manifest's ("the sandbox changed while
syncing"), and any link whose target is absolute or leaves the directory.
Local deletes go through the same engine. Pushes always carry bases, even
for a conflict resolved as `local` (the base is the sandbox version the plan
saw), so a sandbox write during the sync is never overwritten unseen.

The record names what a push is about to send (`sending`) before the push
starts. A push can be applied although the sync never hears so (a dropped
connection, a killed command, a full disk), or only after the next sync began.
So `sending` keeps every version and every empty directory sent since the last
sync known to have ended well, and the next sync takes each of them the
sandbox now holds as sent for agreed on, instead of reading its own push as a
change made in the sandbox. Where an existing record cannot be replaced,
nothing is sent. A fork's or a moved directory's record names the one it
started from (`bases_from`) until a sync ends well, since until then the
contents to merge from are kept there.

### Chunks (slice 3)

A file of `wsync.ChunkThreshold` (256 KiB) or more travels as FastCDC
content-defined chunks (min 16 KiB, average 64 KiB, max 256 KiB, normalized
chunking), each named by its SHA-256, so an edit changes only the chunks
around it. A push chunks the large files, asks `chunks_missing` (with the
pushed paths the sandbox already has as sources, so its old copy supplies
the unchanged chunks), uploads the missing ones in batches of at most 32 MiB,
then sends the apply stream with chunk lists in place of those files. The
guest assembles each file from its store and indexed files, checks the whole
file's hash and removes the chunks it used. A chunk it no longer has fails
the push with `409 sandbox_sync_missing_chunks` and nothing changes; the CLI
re-sends the missing chunks once.

A pull asks `file_fetch` for chunk lists, holds the stream in a temporary
file, indexes the local files at those paths and fetches only the chunks
neither they nor the local chunk store hold with `chunks_get`.

Resumable: chunks persist where they land, in the guest's
`/workspace/.gregale-sync-chunks` (reserved, never synced, unused chunks
aged out after 24 hours and the store bounded by the token's
`WorkspaceMaxBytes`) and the CLI's `<user cache>/gregale/sync/chunks` (7
days). A transfer cut short is retried up to four times with backoff, each
attempt asking again what is missing, and a later sync resumes the same way.
A node from before slice 3 answers `sandbox_unsupported` to `chunks_missing`,
and the CLI then sends whole files; an old guest ignores `chunked` on fetch.

#### Chunks in the SDKs (amendment 8, owner 2026-12-24)

The three SDKs' syncs use the same routes, limits, retries and whole-file
fallback as the CLI. `TestVectors` records how `pkg/wsync` cuts a fixed 1.7 MB
input, and each port must cut it the same: a port that cut differently would
still sync, but would reuse nothing.

- Go keeps fetched chunks in the CLI's store, so a pull resumes too.
- TypeScript and Python keep no local store: they take chunks from the local
  file being replaced and hold the rest in memory. A stopped push still resumes,
  from the sandbox's store; a stopped pull fetches its chunks again.
- Python cuts about 12 MB/s (TypeScript about 116 MB/s; M3 Pro), so its push
  cuts only files the sandbox has an older version of, where most chunks are
  already there. New files go whole, unless together they are over the memory
  limit.

### Watch (slice 4)

`--watch` syncs once, then again whenever either side changes, until
interrupted. Following decision 4 it never keeps the session awake:

- **Remote:** a *passive* `files:watch` (`?passive=true`, request field
  `passive`). vmmd counts it as no call and marks no instance activity, so
  the session freezes and pauses on its idle timers as if the watch were not
  open; it never thaws a frozen VM for one (refused, `503`), refuses one
  while a pause or handoff is under way, and a pause ends one that is open
  (the VM and its connection go away). The gateway never resumes a paused
  session for a passive watch. The CLI reopens a watch that ended or was
  refused after the next sync or 15 s; a node from before slice 4 refuses
  the field (vmmd decodes requests strictly), which the gateway answers as
  `sandbox_unsupported`, and the CLI then syncs sandbox changes along with
  each local change.
- **Local:** fsnotify on the tree's directories (new ones added as they
  appear, ignored ones skipped); where watches cannot be added it rescans
  every 2 s instead.
- **Resume:** a local change syncs even when the session is paused: the CLI
  resumes it (`POST /resume`) and waits for it to be ready.
- **Debounce and echoes:** changes settle for 300 ms before a sync. A local
  event syncs only when a rescan (hashes cached by stat, so only changed
  files are read) differs from the tree as the last sync left it, which
  drops the sync's own writes and events that changed nothing. A remote
  event for a path the last sync pushed is ignored for 3 s after it.
  `dropped` events sync.

A sync under `--watch` that stops on conflicts prints them and waits for the
next change; one that fails ends the watch only when the session has ended.

### Git fast path (slice 5a)

On a first sync (no recorded base) of a directory that is a repository's
top level into an empty sandbox directory, unless `--git=false`:

1. The CLI picks the newest commit of HEAD origin is known to hold: its
   merge base with the upstream, else with `origin/HEAD`.
2. The sandbox runs, in the target directory, `git init`, `git remote add
   origin URL` (GitHub in any form becomes `https://github.com/O/R.git`;
   other URLs lose their credentials) and `git fetch --depth=1 origin
   COMMIT`, then checks it out detached. A fetch it cannot make (a private
   repository the sandbox holds no credentials for, no egress, no git)
   removes the partial `.git`, and the sync sends the whole tree as usual.
3. The sandbox's manifest right after the checkout becomes the base, so the
   three-way plan sends only what differs from origin's commit: local
   commits' changes and the working tree's, deletions included.

After every sync of such a pair, the CLI moves the sandbox repository's HEAD
to the local HEAD: local commits the sandbox lacks go as a `git bundle`
(`HEAD --not <last HEAD>`, at most 32 MiB, written to a staging-named file
and removed after), the branch ref (or a detached HEAD) is set without
touching the working tree, and the index is reset to it, so `git status`
and `git log` in the sandbox match the local ones. When the sandbox's HEAD
is no longer the one the last sync left, the sandbox has commits of its own:
its history is kept, the files still sync, and the report says so. The base
file records that HEAD (`git_head`). `.git` itself is never synced.

### Bulk deletes (amendment 1, owner 2026-12-23)

An emptied, unmounted or `rm -rf`ed directory looks like a request to delete
the other side's files. A sync therefore stops before changing anything when
one side would lose more than 50 files, or at least 10 that are over 25% of
the files both sides last agreed on (`wsync.BulkDeletes`). A delete whose
contents the same sync writes elsewhere on that side is a move and does not
count. `--allow-deletes` (MCP `allow_deletes`, SDK `allowDeletes` /
`allow_deletes` / `AllowDeletes`) makes the deletes. The CLI's JSON error is
`sandbox_sync_bulk_delete`; a dry run and the SDKs report `held_deletes`.

`--watch` does not stop: it holds that side's deletes, with any put that
needs one of them gone first, and syncs the rest. The base keeps the held
paths, so every later sync plans them again, and a one-time sync with
`--allow-deletes` makes them. What local commits delete from a sandbox that
fetched origin in the same sync is not held: it lost nothing of its own.

### Local trash (amendment 3, owner 2026-12-23)

Before a pull replaces or deletes local files, the CLI keeps them under
`<user cache>/gregale/sync/trash/<id>` (hard links, copies where the
filesystem refuses them) with a manifest of what each was and the version
the sync left. `wsync.Apply` calls `Preserve` after every check and before
the first change, so a sync that cannot keep them stops with nothing
changed. Runs are kept 7 days, up to 2 GiB in all, oldest first out.

`gregale sandbox session undo [local-directory]` lists them;
`--from ID|latest [--path PATH]` restores them through the same apply engine:
all or nothing, a file edited since is a conflict unless `--force`, and what
a restore replaces is kept as a run of its own. A restored file differs from
the base, so the next sync sends it to the sandbox. The sandbox side has no
trash, and the SDKs keep none.

### `sandbox dev` (amendment 4, owner 2026-12-23)

`gregale sandbox dev [directory] [-- program]` is the sync in one command:
it creates a session (or takes `--session`), syncs, watches, forwards
`--port`s and runs one program as a background command whose output it
follows. It adds no API: every call is one the CLI already makes.

- The program starts after the first sync, and stops (TERM, then KILL after
  5 s) before the last one, so files it writes while stopping come down.
- A session `dev` created is closed at the end, unless `--keep`. A last sync
  that fails or conflicts leaves it running, with the commands to go on.
  Held deletes do not: whatever they hold is on this computer or was deleted
  here.
- The exit code is the program's; Ctrl-C answers 0, or 1 when the last sync
  did not finish.
- stdout carries only the program's output. Syncs report one line on stderr.
- It does not restart the program on a change: development servers watch
  their own files, which the sync writes.

### `dev.sandbox` in gregale.yaml (amendment 7, owner 2026-12-24)

The `dev.sandbox` block of the synced directory's `gregale.yaml` holds
`sandbox dev`'s defaults for a team: `command` (run with `sh -c`), `ports`,
`to`, `preset`, `template`, `ram_mb`, `network` and `docker`. A flag, or a
program after `--`, wins over its key, and `--sync-only` runs no program. The
keys that shape a session do not apply to one named with `--session`. A file
that does not parse stops the command, rather than starting a session without
the settings it names. Only the CLI reads the block; deploys validate and
ignore it.

### Merging edits (amendment 5, owner 2026-12-23)

A two-way CLI sync merges a file both sides edited, by lines against the
version both agreed on (`pkg/textmerge`, a Myers diff and a three-way walk),
when all three versions are UTF-8 text under `ChunkThreshold` and the edits
neither overlap nor touch. A `.json` file that was valid in every version and
is not after the merge stays a conflict. `--merge=false` turns it off, and
`--on-conflict local|remote` names a winner, so nothing is merged then.

- **Contents of the base.** After each sync the CLI keeps the base's text
  files under `<user cache>/gregale/sync/<pair>.bases/<sha256>`, up to
  256 MiB for a pair, removed 14 days after its last sync. Without the
  contents (a base an SDK saved, a file past the limit) a file edited on both
  sides is a conflict, as before.
- **Order.** The merge is computed before anything changes; if other
  conflicts remain, nothing is written. Then pulls, the merged files (written
  here through the apply engine, the local version going to the trash), and
  the push, which sends them in place of the sandbox's version. The plan
  after a merge is an ordinary one: the base moves to the sandbox's version
  and the merged file is a local edit of it. A failed push leaves the merged
  file here, and the next sync merges it again to the same text.
- The MCP tool runs the CLI, so it merges too. The SDKs do not.

### Resolving conflicts (amendment 9, owner 2026-12-24)

A stopped sync named the paths but not what disagreed, so an agent had to read
both versions itself, or pick a side and lose the other's edit.

- `sync --show-conflicts` answers, for each path both sides changed, the places
  where the versions disagree: the lines here, in the sandbox and, when the
  agreed version is kept, there too (diff3). It changes nothing. Text is at
  most 64 KiB in all; deleted, linked, binary and large files are listed
  without.
- `sync --resolved VERSION=PATH` says the local file takes that sandbox version
  into account. The sync treats the version as the agreed one, so the local
  file is an edit of it and is pushed. If the sandbox holds a newer version the
  path is a conflict again: a resolution never overwrites what its author did
  not see.
- The MCP sync tool answers conflicts with that text and takes `resolved`.
  `gregale_undo_sandbox_sync` runs `sandbox session undo` (amendment 3).
- No API change: the text goes between the sandbox and the caller's CLI, and
  does not enter the conflict problem.

### Local hash cache (amendment 6, owner 2026-12-24)

The CLI keeps the hashes of a local directory's files under
`<user cache>/gregale/sync/<directory>.hashes` (`wsync.FileCache`), so a sync
reads only the files whose inode, size, modification time or change time
moved since the last one. `--watch` starts from it and saves it when it ends.

- A file changed less than 2 s before the scan is not saved: a second write
  in the same clock tick would leave the same times. Nor is anything on a
  system without change times (Windows), where a write can keep the
  modification time.
- The hashes only decide what a sync plans. A pull still reads and hashes
  each local file it replaces or deletes, so a wrong hash cannot cost an edit
  that the pull would overwrite.
- A missing or damaged file is an empty cache. It is removed 14 days after
  the directory's last sync.
- Measured on this repository (80,211 files, 550 MB, M3 Pro): a scan takes
  1.0–1.5 s instead of 9 s, with an 11 MB file.

### Merging and undo in the SDKs (amendment 10, owner 2026-12-24)

All three SDKs now merge as the CLI does (amendment 5; `merge: false`,
`merge=False` or `NoMerge` turns it off), keep the local files a sync
replaces (amendment 3), report them as `keptAs` / `kept_as` / `KeptAs`, and
bring them back with `undoSync`, `undo_sync` or `sandboxsync.Undo`, which need
no sandbox. They use the CLI's trash and merge copies, so an undo works
whichever client synced. `pkg/textmerge` is ported to TypeScript and Python,
its answers over fixed and random texts are in the shared vectors, and Go uses
a byte copy of it. The trash and the merge copies moved from the CLI to
`pkg/wsync`, which the Go SDK copies.

The SDKs also keep local hashes between syncs (amendment 6). Go shares the
CLI's file. TypeScript and Python share one of their own
(`<directory>.sdk-hashes`, JSON), since the CLI's is a Go encoding.

**Merge copies in a pack.** A first sync of 20,000 files against production
took 24 s when both sides already held the same files; 13 s of it was creating
a merge copy per file. 64 or more new copies now go into one `<id>.pack`, with
an `<id>.index` naming each one's place written after it; 10,000 took 0.1 s
rather than 6.4 s. A few still go into a file each, a pack less than half in
use is replaced, and a damaged one is as good as missing. An older CLI
ignores packs and makes its own copies again.

With the pack that first sync took 8.6 s (one run each). The CLI also reads the
session while it reads the local tree, which is not in that number.

### Watch in the SDKs (amendment 11, owner 2026-12-24)

`sandbox.syncWatch` (TypeScript), `sandbox.sync_watch` (Python) and
`Client.Watch` (Go) sync once, then again whenever either side changes, as
`--watch` does (slice 4), with these differences:

- Local changes are found by rescanning every 2 s (or five times as long as
  the last scan took), so the SDKs gain no dependency; the hash cache makes
  a scan read only what changed.
- A sync over the bulk-delete limit stops and is reported, like a conflict,
  rather than holding only the deletes. Either is tried again at the next
  change.
- The program hears of each sync that did something, of each failure (tried
  again after 15 s), and of the session's end, which ends the watch.

The remote side is the same passive `files:watch`: it does not keep the
session awake, a local change resumes a paused one, and each time it opens
the directory is synced once.

The guest needs no hash cache of its own on disk: a pause keeps the
session's memory, and the cache with it.

### Empty directories (amendment 12, owner 2026-12-24)

A sync now carries empty directories, in the CLI and the three SDKs. Before,
a program that expects its `tmp/` or `logs/` to exist failed after a sync.

- **Not entries.** A directory has no version, so it never conflicts and is
  never a held delete. Each side lists the directories that hold no synced
  file and no synced directory. `PlanDirs` compares them, after the files are
  planned, with the empty directories both sides last had (`dirs` in the base
  file). One made on one side is made on the other; one gone from one side is
  removed from the other; one emptied by a delete stays where a side kept it.
- **A directory that holds only ignored files** is known to exist and is never
  made on the other side, nor removed.
- **Applying.** Directories follow the files: removes, deepest first, then
  makes. One that is not empty stays, no link is followed, and one whose place
  a file has taken is skipped. A remove also takes the parents it leaves empty.
- **Wire.** `files:manifest` takes `dirs: true` and answers lines
  `{"path","type":"dir"}` (`size: 1` when it holds skipped files) and
  `dirs: true` in its end line. A push then may carry `mkdir` and `rmdir` ops,
  tar directory entries without a base. Directories count toward the manifest's
  entry limit.
- **Older sides.** The end line is the acknowledgment: without it a client
  sends no directory op and keeps its base's `dirs`. A node that refuses the
  field is asked again without it by the gateway, and a gateway that refuses it
  by the client. For a sandbox directory that does not exist yet, a client with
  empty directories to send asks `/workspace` whether the session takes them.

### Forks (amendment 13, owner 2026-12-25)

A fork, or a session started from a checkpoint, is a new session, so it had
no record of a last sync: a file edited in it was a conflict on its first
sync, although only one side had changed it. Its first sync now starts from
the record of the session it came from.

- **Which record.** With no record of its own and files in the sandbox, a
  sync reads `forked_from`, or the checkpoint's `source_sandbox_id`, and
  takes that session's record for the same local and sandbox directory. A
  source never synced here is passed over for its own source, 16 levels up.
- **When it holds.** The record carries `synced_at_ms`. Saved no later than
  the fork (or checkpoint) was created, it is an ancestor of both sides and
  is used whole: entries, empty directories, Git HEAD, and the kept texts,
  so edits on both sides merge. The capture is always taken after the row
  is created, so the created time is the safe side to compare with.
- **When it does not.** Saved later, or by a client from before the field,
  the record may name versions the fork never had. Planning on it would
  read the fork's older file as an edit and bring it back over a newer
  local one. Only the entries the fork holds exactly as recorded are then
  used; every other path has no base, and is a conflict where the two sides
  differ, as before.
- **Clocks.** `synced_at_ms` is this computer's clock and the created time
  the server's. The answer's `Date` header corrects a clock that is wrong;
  it counts whole seconds, so a difference within one second is not seen.
- **Cost.** One session read on a first sync, and nothing after it: the
  fork has its own record from then on. Reports name the source as
  `inherited_from`.
- The CLI, the MCP tool and the three SDKs do the same (`pkg/wsync`'s
  `inherit.go`).

### Sync, run, bring back (amendment 14, owner 2026-12-25)

An agent's loop was three calls: sync, run the tests, sync again for what
they wrote. `gregale sandbox session sync <id> [dir] -- <program>` is one.

- **Order.** A sync both ways, the program in the synced directory, a second
  sync. When the first sync stops (a conflict, held deletes) nothing runs,
  so a program never tests a tree that is not the caller's.
- **The program** is a background command followed to its end, so it may run
  up to the plan's limit (`--timeout` shortens it) and a dropped connection
  does not lose it. An interrupt stops it; the second sync still runs.
- **The second sync** runs however the program ended. Bulk deletes are held
  in the CLI while everything else syncs; the SDKs report them and stop.
- **Outcome.** The exit code is the program's, 124 at its time limit, and 1
  when it succeeded but its files could not all be brought back. `--json`
  answers `command` (the last 48 KiB of each stream), `changed` (what the
  second sync wrote here), `before` and `after`.
- **MCP.** `gregale_sync_sandbox_workspace` takes `shell` or `command` and
  `timeout_seconds` (300 by default) rather than being a second tool. A
  failing program is an answer, not a tool error, and the tool is open-world.
- **SDKs.** `runSynced` / `run_synced` / `RunSynced`; a non-zero exit is in
  the result.

### Review, then take some of it (amendment 15, owner 2026-12-25)

A dry run named paths, not changes, and a sync took everything or nothing.

- **`--diff`** plans like a dry run and prints what the sandbox would change
  here as unified diffs. `--json` answers `changes` (`path`, `op`, the
  sandbox's `version`, `diff`, or `no_diff` with the reason), `total`,
  `outgoing` and `conflicts`, with 64 KiB of diffs in all and 500 paths. Only
  text under the merge limit is shown.
- **`--only [VERSION=]PATH`** (repeatable; a directory takes everything under
  it) narrows the plan: every other path is planned as it was after the last
  sync, on both sides, so nothing happens to it, the saved base keeps its old
  entry, and it is still a change (or a conflict) to the next sync. Such paths
  are reported as `left_out`. It applies to both directions of the sync.
- **The version** makes the review binding: the sync stops before changing
  anything when the sandbox's file is no longer the reviewed one.
- Empty directories and the git fast path wait for a whole sync. `--diff` and
  `--only` do not go with `--watch` or a program.
- **MCP.** `diff` and `only` on `gregale_sync_sandbox_workspace`. Diffs are
  the sandbox's text, so untrusted data.
- **SDKs.** `only`, `leftOut` / `left_out` / `LeftOut`, and `version` on
  planned pulls. No diff text: a program compares files itself.

### Between two sandboxes (amendment 16, owner 2026-12-25)

An agent on a remote connection has no local directory, and one that forked a
session to try things had no way to bring a fork's work back.
`gregale sandbox session transfer <from> <to>` and the MCP tool
`gregale_transfer_sandbox_files` (listed on remote connections too) bring one
session's file changes into another. Both run `pkg/sandboxtransfer`.

- **One way, three-way.** The target is planned as the local side of a pull:
  what changed only in the source is written or deleted, what changed only in
  the target stays (`kept`), and a path changed in both stops it with nothing
  changed. `--on-conflict from|to` picks a side; a path decided `to` is
  recorded as seen, so it is not reported again until the source changes it.
  `--only`, bulk-delete holds and dry runs are the sync's.
- **The common state** is the newest of: the record of the last transfer
  between the two, kept in both, and a fork point, the source's manifest
  written just before `sandbox session fork` or the MCP fork tool forks a
  running session (four are kept). A fork carries both kinds along, so a fork
  and its source, two forks, or a fork's fork find one. With neither, every
  differing file is a conflict and the answer says `first`. (Amendment 17:
  every fork has a fork point.)
- **Where records live.** In the sandbox, as
  `/workspace/.gregale-sync-<uuid>/record.json.gz`: a name every released
  guest already leaves out of manifests, archives and diffs, so this needs no
  new guest, gateway route or table. A sandbox could forge its record, but
  versions are content hashes: it can make its own version win only over a
  file whose contents it already knows.
- **Data path.** The source's fetch stream is rewritten into the target's
  apply stream as it passes (`wsync.Relay`), each file checked against its
  planned version, and nothing is kept in between. An MCP call compares at
  most 50,000 files a side and sends at most 256 MiB, because a remote one
  runs in our MCP server; the CLI has the sync's limits. Both sessions must
  be readable by the caller's own credential.
- **Not included.** Merging edits of one text file and fork points of every
  fork (amendment 17), empty directories and chunked large files
  (amendment 18), and the SDKs (amendment 20).

### Fork points from the guest, and merging (amendment 17, owner 2026-12-25)

Only a fork that our CLI or MCP tool made of a running session had a starting
point, and one line edited in both sandboxes stopped a transfer of the whole
file.

- **The fork's guest records its start.** vmmd already tells a restored fork
  that it is one (`forked`), before any command of the fork runs. Its guest
  then writes the fork point, whoever forked the session, running or paused.
  Pausing and capturing are unchanged and cost nothing more. A fork that
  starts from the disk alone is not told, and has none.
- **Only what the capture held.** Programs of the source run on in the fork
  and may write before the scan; recorded as the source's, such a write would
  be hidden from a transfer. The resume hook keeps the clock it finds before
  it steps it, and a file is recorded only when its change time is not later
  and no directory above it was renamed since. While another process runs in
  the hook, a second is taken off that clock, which is more than a guest runs
  before it.
- **What is not known is recorded too.** The guest lists the workspace before
  it reads any file. A listed file it cannot vouch for goes to `unknown`, and
  a directory that changed since the capture, which may have lost a file, to
  `unknown_dirs`. A path that only one sandbox has, and that the record does
  not rule out, is a conflict in either direction: it may be one side's new
  file or the other's delete. A client's own mark, still made before a fork,
  answers for these files, and for the directories when it is under 30
  seconds old.
- **Bounds.** A fork's start waits at most 300 ms for it; the scan ends after
  30 s, 50,000 files or 2 GiB, and the fork then has none.
- **Two forks of one session** each hold their own point. A file that both
  list with one version is what they had in common, also when the forks were
  made at different times. For a file the session changed in between, the
  newest client mark both hold answers, so the guest keeps the marks; without
  one it is a conflict.
- **No clock orders the records.** Laptops, gateways and guests date them. A
  transfer needs both sandboxes, so a pair record is always newer than a fork
  point, and fork points are listed newest first.
- **Merging.** As a sync does: a UTF-8 text file under 256 KiB edited in both
  is merged by lines from the common version when the edits are apart and a
  JSON file stays JSON. `--on-conflict from|to` decides only the files that do
  not merge, so that settling one file does not undo the edits of another.
  `--merge=false` (MCP `no_merge`) picks whole files. One transfer merges at
  most 16 MiB of text, which it holds until it is sent. The source is not changed;
  its version is what the two now agree on.
- **The common version's text** is kept beside the records, `texts.json.gz`,
  by hash and at most 8 MiB: by the guest at the fork, and by each transfer
  for what it sent. A text that is not there leaves a conflict. Files that
  commonly hold secrets (`.env`, keys, credentials) are never kept there, and
  a text goes once no record lists it.
- **Git.** A record's directory holds a `.gitignore` of `*`, so a repository
  at `/workspace` does not see it.

### Large files and empty directories in a transfer (amendment 18, owner 2026-12-25)

- **Chunks.** As in a sync, a file of 256 KiB or more is sent as
  content-defined chunks. The source lists its files' chunks, the target
  names those it lacks after indexing its own version of each file, and the
  source's chunk stream becomes the target's. The apply then builds each file
  and checks its hash. A failed request is retried up to four times, and what
  arrived is kept. A session that knows no chunks gets the files whole.
- **The byte limit counts what is sent**, not the size of the files, so a
  small edit of a large file passes it. A dry run reports whole sizes.
- **Empty directories** follow the rule of a sync: made or removed when only
  the source did it since the common point, and never removed when the target
  has something in it. Records carry them (`dirs`, `omitempty`); a record
  from before has none, so a directory is then only ever made. They stay
  behind when `--only` is given or a session does not list directories.

### Comparing forks (amendment 19, owner 2026-12-25)

- `gregale sandbox session compare SOURCE [FORK...] [-- PROGRAM]` and
  `gregale_compare_sandbox_forks` answer, for up to 16 forks
  (`SandboxCompareForksMax`), what a transfer of each to the source would
  change or conflict on, and the files more than one fork changed, with
  whether they hold one version. It is a dry-run transfer per fork, four at a
  time, so it says exactly what choosing a fork will do.
- Without named forks, the source's running forks are compared. A paused one
  is not resumed for it, because resuming bills.
- A program runs in every fork at once, after the comparison, so its own
  output files are not listed as the fork's work. A failing program is an
  answer; only a fork that cannot be compared or run is an error, and it does
  not hide the others. An interrupted comparison exits 130. An MCP call runs it for at most 60 seconds.
- Nothing picks a winner: tests that pass say little of which change is best.

### Transfers in the SDKs (amendment 20, owner 2026-12-25)

- **One route, not three more planners.** `POST
  /v1/sandboxes/{to}/files:transfer` on the session data plane runs
  `pkg/sandboxtransfer` in gatewayd-internal, so Go (`Client.Transfer`),
  TypeScript (`transferTo`) and Python (`transfer_to`) send one request and
  cannot differ from the CLI in what they merge or refuse.
- **Two tokens.** The target's session token is the call's credential, and
  the body names the source with its own. Both must verify, for the sessions
  named and one account; anything else answers as a missing session.
- **Its reads and writes are calls of the same routes**, made in the process
  over an `http.RoundTripper`, so each keeps its token check, plan limits,
  traffic-security enrollment and implicit resume. The gateway reads no
  database for it and keeps no file; the target's fresh token, if it resumed,
  is on the answer.
- **Bounds.** 50,000 files a side and 256 MiB sent, as an MCP call; 80
  seconds, under the client's 90. A gateway runs two at once, since it holds
  both file lists and the merged texts in memory, and one per account. The
  next ones wait up to 20 seconds for a turn, then get 503 with
  `Retry-After`. `gateway_sandbox_sync_calls_total{op="transfer"}` counts it.
- The CLI and MCP tools keep running the transfer themselves: the CLI has
  larger limits, and both work with gateways from before this route. (Changed
  by amendment 22.)

### Commits, both ways (amendment 21, owner 2026-12-30)

A handoff brings the sandbox's commits back and works for repositories the
sandbox cannot fetch (ADR-20261227143703 amendments 3 and 4). `--commits` on
`session sync` and `sandbox dev` does the same.

- **Off by default.** It sends a commit from this computer and makes a branch
  in the local repository, which nobody who runs a sync today asked for.
- **When.** After the files of every whole sync, so a watch brings a commit
  with the next change; `sandbox dev` also at its end, and with a program once,
  after it. A commit that changes no file raises no event and waits for the
  next sync. Commits that fail to come make the command fail; the files stay.
- **Taking them over.** The HEAD move used to refuse any HEAD but the one the
  last sync left, so after `git reset gregale/<id>` the sandbox never followed
  again. It now also moves on from a HEAD that is part of the local history,
  which drops nothing. A sandbox branch with commits of its own is not moved.
- **An agent's index and branch.** The move ran after every sync and reset the
  index even with nothing to move, which unstaged what an agent had just added
  and put it back on the local branch. It now does nothing when HEAD is at the
  local commit already. Both changes apply without `--commits` too.
- **Closing.** `sandbox dev` leaves its session running when commits stay
  there (another branch, no shared history).
- `--commits` does not go with `--only`, `--diff`, `--dry-run`,
  `--show-conflicts`, `--direction push` or `--git=false`. Not in the MCP tool
  or the SDKs.

### Transfers skip the caller (amendment 22, owner 2026-12-30)

`session transfer` and the MCP tool relayed the files, so bringing 30 MB from
one sandbox to another took 26 seconds on a 1.5 MB/s uplink. They now ask the
gateway first (`files:transfer`, amendment 20).

- **The relay stays as the fallback**, on any failure of the direct call: a
  gateway from before the route, a transfer over its limits or time, a busy
  gateway. An error in the request itself is found again by the relay, which
  names it as before. A caller that gave up does not start over.
- **Starting over is safe.** The target takes changes only over the versions
  the plan read, and keeps the chunks that arrived. If the gateway finished but
  its answer was lost, the relay finds nothing left to bring.
- **A dry run stays with the caller.** It moves only file lists and the small
  files a merge reads, and its answer is complete where the gateway's lists
  stop at 1,000 paths.

### Ignored files as Git sees them (amendment 23, owner 2026-12-30)

A sync read only the ignore files in the directory it was given. In a
subdirectory of a repository, files the repository's own `.gitignore` names,
`.env` among them, were sent. Now a sync of a local directory skips what Git
skips there (`wsync.LocalMatcher`; ports in the TypeScript and Python SDKs):

- After the defaults come, each overriding the ones before: the user's ignore
  file (`core.excludesFile`, or `$XDG_CONFIG_HOME/git/ignore`),
  `.git/info/exclude`, the `.gitignore` and `.gregaleignore` of each directory
  from the repository's top down, the root's own, and nested ones as the walk
  reaches them. `.gregaleignore` now works in every directory.
- A pattern above the root is rewritten to what it matches beneath it. One
  that ignores the root itself, or a directory between, is dropped: the user
  named that directory. One that a later `!` line overrules for that directory
  stays: with `*`, `!*/` and `!*.go`, a sync of `pkg` still skips `pkg/.env`.
- An empty `core.excludesFile` names no file, so the default one is not read.
- Git's grammar is read as Git reads it: `[!a]`, `]` and `-` at the edge of a
  class, an escaped trailing space, a byte order mark, and letter case under
  `core.ignorecase`. All of it is rewritten into the patterns guests already
  understand, so a guest of an older release skips the same files. Were the two
  sides to differ, a file only one of them skips would look deleted.
- An ignore file above the root or at it that cannot be read stops the sync.

A file already in a sandbox that becomes ignored stays there and stops
syncing. The repository is found without the `git` binary; the two settings
need it, and without it have their defaults. A sync of a directory outside any
repository reads the same files as before.

### Tracked files, resets and subdirectories (amendment 24, owner 2026-12-30)

- **Tracked files sync.** A file added with `git add -f` was skipped, so the
  sandbox's checkout showed it as deleted and an agent's `git commit -a`
  deleted it in the branch that came back. The CLI now lists the tracked files
  its matcher skips (`git ls-files`) and appends lines that keep exactly those
  (`Matcher.KeepTracked`), after all others. The lines use the grammar guests
  already read. A file `.gregaleignore` names stays out, also when that
  `.gregaleignore` stands in a skipped directory. Over 4,096 lines the
  files stay out as before and the first sync says so. The SDKs do not do this:
  they sync no Git state. The record names these files (`tracked`), so one
  removed with `git rm` is deleted in the sandbox too, although no rule keeps it
  any more; one that only left the index becomes an ignored file.
- **A reset to an older commit** left the sandbox ahead, with an error about an
  empty bundle. Nothing is sent now; HEAD moves back, and a commit older than
  the sandbox's shallow history is fetched from origin.
- **Subdirectories.** `--commits` in one is refused with the directory to sync
  instead, as it is outside a repository. Without it the report says that the
  sandbox has no history.

### Syncs that could not finish (amendment 25, owner 2026-12-30)

- **A rename to the same name.** `Foo.txt` to `foo.txt` in the sandbox, or the
  same accent written another way, met its own old file on macOS and was a
  conflict no policy could clear. An apply now sees that the file it finds is
  the one it deletes under the old name (all SDKs). Two files the local file
  system cannot hold apart are named in an error. A directory renamed that way
  takes its new name although files a sync skips keep it from being pruned.
- **A moved directory.** The record is keyed by the local path. A sync without
  one now takes the record of the same session and sandbox directory whose own
  directory is gone and was this one: `local_id` holds the inode and, on macOS,
  the creation time. Linux can reuse an inode, so there most of the files must
  be here as recorded. A file missing here gets no base, so it comes back
  instead of being deleted there. The old record is removed, so a directory
  moved back does not start from it. The SDKs do not look for a moved
  directory, but keep `local_id` in the record.
- **Unreadable files** are left out on both sides and named, instead of failing
  the sync (`skipped` in `--json`; the SDKs since amendment 27). Files whose name holds a line
  break or is not UTF-8 were already left out; they are named now too. A watch
  syncs an unreadable file or directory once it can be read.

### Line endings (amendment 26, 2026-12-31)

Files sync as they are on disk. With `core.autocrlf=true` (usual on Windows)
text files hold CRLF here, and Git in the sandbox, without that setting, showed
every one as changed; an agent's `git commit -a` rewrote them all. The sandbox's
repository now gets the local values of `core.autocrlf` and `core.eol` (`crlf`
for an unset `core.eol` on Windows) before its first checkout, which then
writes the same bytes as here, and with each later sync that follows the local
HEAD, so a repository synced before is repaired by the next one. For that the
script also writes the index entries of files Git calls modified again, with the
same content: Git takes a file for changed when its size is not the one in the
index, without reading it. What is staged there stays staged. A setting that
is not set here is left alone there. No file is converted by the sync itself.

### Unreadable files in the SDKs (amendment 27, 2026-12-31)

One file or directory the user may not read made every SDK sync fail. The three
SDKs now leave it out on both sides and name it in `skipped` / `Skipped`, as the
CLI does since amendment 25, and also name files left out for their name. A
watch finds a path made readable by its next scan.

For the CLI and the SDKs alike:

- An ignore file below the synced directory that cannot be read stops the
  sync, as the root's does. It may name a secret, and skipping the file, as
  amendment 25 first did, would send it. Where the directory cannot be
  entered either, nothing in it can be sent, and the directory is left out.
- The sync record keeps an unreadable path as both sides last agreed on it. An
  edit or delete made on either side meanwhile is synced once the path can be
  read, instead of being a conflict or coming back.
- Over 4,096 unreadable paths stop the sync with an error that names some. A
  reviewed version of an unreadable path is refused for that reason.

### The SDKs on Windows (amendment 28, 2026-12-31)

`sandbox-sync-macos.yml` runs the sync's Go tests on macOS, and
`sandbox-sync-sdks.yml` those of the TypeScript and Python SDKs on macOS and
Windows; the CLI is not built for Windows. Those two SDKs differ there:

- **Executable bit.** Windows has none, so a pulled script looked changed and
  the next push took its bit away in the sandbox. As Git does with
  `core.fileMode=false`, a sync remembers the bit: the one both sides last
  agreed on, or that of the sandbox's file at a path never synced. A file
  renamed here, or brought back by an undo, keeps its own. One renamed and
  edited between two syncs has none.
- **Links.** Windows stores targets with backslashes, and whether each is a
  directory. A pull writes both, and reads targets back with slashes. Making a
  link takes Developer Mode or an administrator: without them a sync leaves
  each new link out, names it in `skipped`, and syncs the rest.

The Go SDK does neither yet.

### Tool surfaces (slice 5b)

`gregale_sync_sandbox_workspace` in the management MCP server runs the
serving CLI's `sandbox session sync --json` (the local-CLI pattern of local
deploys, ADR-20261026141841): listed only on local connections (not hosted
or remote grants, whose files are not the caller's) with sandbox writes, in
the `sandbox` toolset. Its `path` is an absolute local directory, not the
filesystem root or the home directory. Conflicts are an answer, not an
error: `applied: false` with `conflicts`. The `TestSandboxSync` journey in
`tests/journeys`, run against production every day, drives the CLI against a deployed session: first push with
ignores, a chunked delta and a sandbox-side file in one two-way sync, a
conflict and `keep-both`.

### CLI

`gregale sandbox session sync <id> [local-directory] [--to /workspace/DIR]
[--direction both|push|pull] [--on-conflict fail|local|remote|keep-both]
[--dry-run] [--watch]` (default: the current directory with `/workspace`,
both ways).
It prints what it wrote and deleted on each side, the paths it kept both
versions of, and how many one-sided changes a one-way sync left; conflicts
go to stderr (exit 1). For large files it also prints how many chunks there
were, how many the other side already had and how many travelled (`chunks`
in each side of the `--json` report). `--json` prints a report, or the
conflict problem.

## Metrics (amendment 2)

`gatewayd-internal` counts the sync calls it serves, for every client:

| Metric | Labels |
|---|---|
| `gateway_sandbox_sync_calls_total` | `op` (`manifest`, `push`, `fetch`, `chunks_missing`, `chunks_put`, `chunks_get`), `result` (`ok`, `conflict`, `missing_chunks`, `unsupported`, `not_ready`, `refused`, `failed`, `aborted`) |
| `gateway_sandbox_sync_duration_seconds` | `op` |
| `gateway_sandbox_sync_bytes_total` | `op`, `direction` (`in`, `out`) |
| `gateway_sandbox_sync_tree_bytes_total` | none; the listed trees' sizes, against which `bytes_total` shows what comparing saved |
| `gateway_sandbox_sync_changes_total` | `change` (`written`, `deleted`, `conflict`) |

Every sync starts with one manifest, so `calls_total{op="manifest"}` counts
syncs. A client plans before it pushes: a conflict it finds in the plan, or
deletes it holds, end the sync without another call and are not counted.
`conflict` is the rarer case of a sandbox write made after the manifest.

## Compatibility

Both ops are new. vmmd validates every request, so a node whose vmmd
predates them refuses with "unknown op", as does a guest-init in an image or
warm snapshot from before them. The routes answer that as `422
sandbox_unsupported` ("start a new session"). Deploy order is the usual one:
gateway and vmmd, then the runtime (guest-init in the base image).

## Slices

1. **Built:** `pkg/wsync`, guest `file_manifest` + `file_apply`, the two
   routes, `sandbox session sync` (push).
2. **Built:** pull (`file_fetch`, `files:fetch`), two-way sync and
   `--direction`, `--on-conflict=remote|keep-both`.
3. **Built:** resumable transfer and deltas: FastCDC chunks, guest chunk
   store, `chunks_missing` / `chunks_put` / `chunks_get` and their routes,
   chunked fetch, CLI chunk store and retries.
4. **Built:** `--watch`: local fsnotify (rescan fallback) and a passive
   remote `files:watch` (vmmd: not activity, no thaw, no pause fence),
   debounced, echo suppression by hash locally and by pushed path remotely;
   resumes a paused session on a local change.
5. **Built (5a):** git fast path. **Built (5b):** the MCP tool and the
   journey.
6. **Built:** SDK sync in three languages. TypeScript `sandbox.sync()`
   (`@gregale/sandbox-e2b`) and Python `Sandbox.sync()` /
   `AsyncSandbox.sync()` (`gregale-sandbox-e2b`) are ports of the matcher,
   manifest, plan and apply stream; Go `sandboxsync.Client.Sync`
   (`sdk/go/sandboxsync`) uses `sdk/go/internal/wsync`, a byte copy of
   `pkg/wsync` that `scripts/sync_wsync_sdk.py --check` keeps identical
   (ci-light), behind a `go1.25` build constraint because `os.Root`'s
   methods need it while the module still says Go 1.23. All three keep the
   CLI's base file (same name and shape), so the CLI and an SDK can take
   turns on one directory pair. They send large files as chunks (amendment
   8) and hold up to 1 GiB of changed files in memory in TypeScript and Python
   (`SYNC_MAX_TRANSFER_BYTES`), and merge and undo (amendment 10); no git fast
   path or watch: those stay in the CLI. Parity is
   tested, not assumed: `pkg/wsync`'s `TestVectors` writes
   `testdata/vectors.json` (ignore grammar, nested ignore files, versions,
   every plan over four states, a scanned tree, a Go fetch stream) and
   copies it into each SDK, whose tests replay it; each SDK writes a push
   stream fixture that `TestVectorsPushStreamsFromSDKs` reads with the
   guest's reader.

## Not yet

Syncing paths outside `/workspace`.
