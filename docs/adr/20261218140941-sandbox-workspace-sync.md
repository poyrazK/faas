# ADR-20261218140941 · Sandbox workspace sync

- **Status:** proposed (slices 1–2 built)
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

- **Ignore rules.** `.gitignore` grammar (`!`, trailing `/`, leading or inner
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
  link's target. Links are never followed; special files and empty
  directories are not synced. A file's *version* is `f:<sha256>` with `:x`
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

### CLI

`gregale sandbox session sync <id> [local-directory] [--to /workspace/DIR]
[--direction both|push|pull] [--on-conflict fail|local|remote|keep-both]
[--dry-run]` (default: the current directory with `/workspace`, both ways).
It prints what it wrote and deleted on each side, the paths it kept both
versions of, and how many one-sided changes a one-way sync left; conflicts
go to stderr (exit 1). `--json` prints a report, or the conflict problem.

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
3. Resumable transfer and deltas: `files:sync/chunks:missing`, a chunk
   upload, FastCDC.
4. `--watch`: local fsnotify and remote `files:watch`, debounced, with echo
   suppression by hash; resumes a paused session on a local change.
5. Git fast path; SDK (`sandbox.sync()`), MCP and `gregale_sandbox` tool
   surfaces; journey test.

## Not yet

A persistent local hash cache (the CLI hashes the local tree on every run;
the guest's cache lives in session memory), syncing paths outside
`/workspace`, and empty directories.
