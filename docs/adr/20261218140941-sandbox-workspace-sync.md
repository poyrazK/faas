# ADR-20261218140941 · Sandbox workspace sync

- **Status:** proposed (slice 1 built)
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
   the sync and is reported; nothing is changed. `--on-conflict=local`
   overwrites the sandbox's version; `remote` and `keep-both` come with pull.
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

Bounds: `SandboxArchiveEntriesMax` files per manifest and changes per push;
a push unpacks to at most the token's `WorkspaceMaxBytes`; at most
`wsync.MaxPatterns` (4,096) patterns of 1 KiB. Both routes are data-plane
calls and resume a paused session like any other.

### CLI

`gregale sandbox session sync <id> [local-directory] [--to /workspace/DIR]
[--on-conflict fail|local] [--dry-run]` (default: the current directory into
`/workspace`). It prints what it wrote and deleted, says how many paths
changed only in the sandbox, and lists conflicts on stderr (exit 1);
`--json` prints a report, or the conflict problem.

## Compatibility

Both ops are new. vmmd validates every request, so a node whose vmmd
predates them refuses with "unknown op", as does a guest-init in an image or
warm snapshot from before them. The routes answer that as `422
sandbox_unsupported` ("start a new session"). Deploy order is the usual one:
gateway and vmmd, then the runtime (guest-init in the base image).

## Slices

1. **Built:** `pkg/wsync`, guest `file_manifest` + `file_apply`, the two
   routes, `sandbox session sync` (push).
2. Pull, bidirectional sync, `--on-conflict=remote|keep-both`
   (`keep-both` writes `<name>.remote-conflict`).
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
