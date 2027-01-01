# Mount a saved folder in a running sandbox session

Date: 2026-12-25
Status: Accepted for build (owner 2026-12-25: "Write to a private copy")
Builds on: ADR-20261027090013 step 7 (persisted workspaces), ADR-20261209094558
(checkpoints and named volumes)

## Context

On Modal a sandbox saves one directory (`snapshot_directory`) and mounts it in
others (`mount_image`). On Gregale `workspace:persist` already took a `path`,
but the only use of a snapshot was `snapshot_id` at create, which unpacks it
into the root of `/workspace`. One session could not combine two saved folders,
place one at a path, or add one after it started.

## Decision

- `POST /v1/sandboxes/{id}/folders` `{snapshot_id, path}` unpacks a ready
  snapshot of the account into a directory of a ready or frozen session. It
  needs the sandbox write scope.
- The session gets a private, writable copy. There is no shared or read-only
  mount: named volumes cover data many sessions read in place.
- apid does it through the session's existing data plane, as a repository
  checkout does: it streams the archive from the artifact store to
  `workspace:hydrate` at a staging name, checks size and SHA-256, creates the
  parent directories and renames the staging directory into place. A failed
  mount removes the staging directory. The rename refuses a directory that
  holds files.
- No proto, vmmd or guest-init change, so it works on nodes and running
  sessions of the previous release.
- Mounts stay inside `/workspace`, as `workspace:persist` does.
- A snapshot saved by a job that uses secrets answers not found, and one under
  a linked app's protection only mounts in a session under the same
  protection, so a mount cannot move protected files to an open session.
- The sandbox SDKs add `snapshotFolder`, `mountFolder` and a `folders` option
  of `create`, which mounts after the session is ready and closes the session
  when a mount fails. The CLI adds `gregale sandbox session folder save|mount`.
- Quota, retention and size limits are the workspace snapshots' own. The only
  new limit is the path length (`SandboxFolderPathMax`).

## Consequences

- A mount copies, so its time grows with the folder and is bounded by the
  data-plane call limit (90 s). Mounting a snapshot as a block device with a
  copy-on-write layer would be instant, but needs a drive attached to a running
  VM and an image format in place of tar.gz. Measure real use first.
- The archive passes through the control plane. Moving the copy to the node is
  possible later behind the same endpoint.
- `folders` is an SDK option, not a field of `POST /v1/sandboxes`: a caller of
  the HTTP API waits for the session and mounts each folder itself.
