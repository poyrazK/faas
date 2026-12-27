# ADR-20261227155200 · Save a sandbox's files when it ends

- **Status:** proposed (owner decisions 2026-12-27), dark (`FAAS_SANDBOX_EXIT_SNAPSHOTS`, off)
- **Date:** 2026-12-27
- **Amends (when accepted):** ADR-20261209094558 §1 (a checkpoint may hold the disk alone, may come from a session that ended, and may expire).
- **Builds on:** ADR-20261224185300 (a capture of the disk alone), ADR-20261218142233 §5 (a disk-only start), ADR-005 (cold boot always works).

## Context

An ephemeral session's disk is destroyed when the session ends. Someone who wants the files must save them first, with a checkpoint or a workspace snapshot, and a session that ends on its idle timeout or lifetime ends without asking. An agent that ran out of time loses the packages it installed and the work it had not copied out. Modal can snapshot a sandbox's filesystem as it terminates; Gregale has no equivalent.

A persistent session already keeps its files. This is for ephemeral ones.

## Decision

### 1. API

`POST /v1/sandboxes` takes `snapshot_on_exit: true`. It is off unless asked for (owner 2026-12-27).

- The whole writable disk is saved: `/workspace` and everything installed (owner 2026-12-27). Memory, processes, session environment variables, `/tmp` and `/dev/shm` are not.
- The result is a **checkpoint** named `exit-<session id>`. `POST /v1/sandboxes {"checkpoint": "exit-<session id>"}` starts a session from it. It boots cold with the saved files, and may itself ask for `snapshot_on_exit`, so work can go on from session to session.
- The session's view has `exit_snapshot`: `state` is `pending` until the session ends, then `saved` with `checkpoint_id`, or `failed` with `error`. `saved` means captured; the checkpoint is `saving` until the upload finishes and then `ready`, like any other.
- It is refused for a persistent session, one with named volumes (they keep their own data), one with an identity (as for every copy of such a session), and on a plan without checkpoints.
- It needs checkpoints: the `sandbox-checkpoints` capability as well as this switch.

### 2. Which ends are saved

Saved: a close, the idle timeout, the lifetime, a revoked key, a spent budget, allowance or spend cap, a node that stops serving sessions, and a failed network update.

Not saved: an end Gregale forces on the account or the session (operator close, suspension, abuse hold, deletion, egress abuse), reported as `ended_by_platform`; and a session whose VM is already gone (`vm_lost`, `lease_lost`), reported as `not_captured`. A process killed for memory does not end the session, so that case is covered.

### 3. Capture

The close frame carries a capture ID (`SandboxRunClose.exit_capture_id`, `RunSandboxClose.exit_capture_id`). There is no separate pause to wait for or retry.

1. vmmd saves the browser profile and the recording as at any close.
2. It cuts the calls in flight, syncs the guest, pauses the VM, takes a reflink of drive1, publishes it node first and destroys the VM: the capture of a filesystem pause.
3. It sends `paused`, with the capture, as the stream's last frame.

If a step fails, vmmd sends `pause_refused` with the reason and closes as it would have. **The session always ends**, and with the outcome that was decided: a failed save changes neither (owner 2026-12-27). The capture has `SandboxExitSnapshotSec` to finish.

A filesystem pause that cannot sync the guest falls back to capturing memory. An exit snapshot does not: the memory may hold the session's environment variables, and the session is ending rather than waiting. It fails with `guest_not_synced`.

A schedd or vmmd from before this change ignores the field and closes. agentd sees the stream end without a capture and records `not_captured`.

### 4. Record

agentd records the capture, the checkpoint and the session's result in one transaction under the account's agent lock. The plan's `SandboxCheckpointsMax` applies: at the cap the save fails with `checkpoint_limit`, the capture is handed to the sweep, and no other checkpoint is deleted (owner 2026-12-27).

An exit snapshot expires after the plan's `SandboxSnapshotRetentionDays`, as a workspace snapshot does: nobody chose to keep each one, so they must not pile up. The sweep deletes it like a customer's delete. Checkpoints a customer makes still never expire.

The drive is not metered, as for every sandbox capture (ADR-20261122132055 §8), so `stored_bytes` is 0. The count cap and the expiry bound what is kept.

### 5. Database

- `sandbox_sessions`: `exit_snapshot`, `exit_checkpoint_id`, `exit_snapshot_error`.
- `sandbox_checkpoints`: `expires_at`.
- `sandbox_session_captures`: the disk-only check also allows purpose `checkpoint`.

All are expand-only. No earlier release writes them.

## Consequences

- An end takes as long as the guest sync and a reflink, 0.2 to 1.5 s on the nested-KVM test box; the upload runs afterwards. The session's concurrency slot is held meanwhile.
- A checkpoint may have no memory. Starting from one always boots cold.
- Everything on the disk is kept, including a secret a process wrote there. The docs say so.

## Rejected

- **Reusing the persistent pause.** It needs a pausing state, a retry after a refusal and a timeout, any of which could keep a session alive past its end.
- **Saving only `/workspace`.** Installed packages are most of what is slow to redo.
- **On for every session.** Most sandboxes are throwaway, and what is saved is kept.
- **Deleting the oldest exit snapshot at the cap.** It would remove something the customer may still want.

## Rollout

1. Migrate, then release schedd and vmmd, then agentd, then apid.
2. Run `TestMetalSandboxExitSnapshot` and `leakcheck` on a native x86_64 KVM host.
3. Once every vmmd runs the release, set `FAAS_SANDBOX_EXIT_SNAPSHOTS=1` on apid.
