# A running sandbox moves to another node

Status: proposed 2027-01-01; off until its switches are on

Amends: ADR-20261122132055 §7 (evacuation), ADR-20261027090013 §4 (data-plane
calls), ADR-083 (live migration deferred; this covers sandbox sessions, not
apps)

## Context

A node that drains empties its sandbox sessions. A persistent session pauses,
uploads its capture to the shared store and resumes elsewhere, which takes as
long as the upload. An ephemeral session ends with `node_evacuated`. Either
way its open calls end. So a kernel patch costs customers their sessions, and
the operator waits for quiet hours.

## Decision

schedd moves a session while it runs. The session stops for short snapshots and
its last round of changes, and calls into it continue on the next node.

### 1. Rounds, then the pause

1. schedd reserves room on another node that can restore the capture: same
   CPU compatibility and Firecracker version, and volume room.
2. vmmd on the old node captures the running VM, as it does for a fork. The
   new node copies the capture. Each later round sends only the blocks that
   changed since the round before, until little is left or
   `SandboxMoveRoundsMax` is reached. A node moves `SandboxMovesPerNodeMax`
   sessions at a time.
3. schedd asks agentd to evacuate with `live_move`. agentd pauses the session
   as ever. The new node pulls what the pause capture changed, and only then
   does schedd report the pause, with the new node as its holder.
4. agentd resumes the session there at once. The capture is uploaded to the
   shared store afterwards, as any pause's.

Each round stops the guest while Firecracker writes its snapshot. Sessions
track dirty pages from their cold boot, so a round writes only what changed
since the last capture. The exception is a cold-booted session's first capture:
it writes the whole memory, and the guest waits that long once, before the
pause itself.

### 2. Anything that fails is an ordinary evacuation

No room, a node without the switch, a broken copy or a session that will not
quiet down: the session pauses and goes through the shared store, as before,
after its calls end: only a pause with a node ready cuts them. So does a
session whose volume could not be backed up with its pause capture. A last
round that expired only means the pause capture is sent whole.
These never move live: a session with a static egress address, a task, a
pinned template build or a writable named volume.

### 3. Ephemeral sessions move too

An ephemeral session may be `pausing` or `paused` only while it moves
(`resume_requested_at` set; the `sandbox_sessions` CHECK holds it). It keeps
its lifetime, is never listed as a paused session a customer can keep, and
ends with `node_evacuated` if it cannot be resumed.

### 4. Who may read a capture

A capture is a customer's memory. vmmd serves it only over node mTLS, only to
the node schedd named for that capture, and only until the move ends. Rounds
live in `/srv/fc/sandbox-moves`, are deleted with the move, when vmmd starts,
and after `SandboxMoveRoundTTLSec`.

A moved capture may be uploaded by either node (`moved` on its row), so the
sweep keeps a used one until neither can still be uploading it. The volume's
row names the new node as soon as the pause is recorded, and the old node's
copy is deleted then, so the session may end at any point after.

### 5. Calls continue

Firecracker closes every vsock connection of a VM when it snapshots it, so a
round would cut each open call, and a move certainly does. Long calls are
therefore resumable: command streams, code runs, previews, TCP tunnels and
ports, event streams and file watches.

- The gateway and guest-init each keep the frames the other has not
  acknowledged (1 MiB each way). When the connection breaks, the gateway finds
  the session, opens another connection with `call_resume`, and both sides
  send the rest again. Nothing is lost or repeated.
- vmmd cuts resumable calls for a round and for the pause of a move, and makes
  new calls wait until the guest runs again after a round's snapshot. A short
  call (a file read, an upload) is waited for instead: a round waits up to 20 s
  for a moment without one, and the pause is asked for again until there is one.
- The guest keeps a broken call for `SandboxCallLostSec` of running time, the
  gateway tries for `SandboxCallReattachSec`. A caller that leaves still ends
  its call at once.
- A guest-init from before this answers `call_resume` with an error. Its calls
  stay plain, and a move waits for them.

The client's own connection ends at the gateway and never notices.

### 6. Connections the session opened break

Connections from the session to the internet leave through the old node's
address. They break, as at any pause and resume. Programs that reconnect carry
on. Keeping them would need the old node to forward their traffic for the
rest of their lives, so a patched node could not restart. Revisit if customers
ask.

## Consequences

- `schedd_sandbox_moves_total{outcome}`, `schedd_sandbox_move_sent_bytes_total{phase}`
  and `schedd_sandbox_move_hand_over_seconds` show whether moves work and what
  they cost.
- A move needs disk on the new node for the capture's memory and drive, and
  leaves `SandboxMoveDiskFloorBytes` free.
- The node drain still completes by counting app instances (ADR-1527). Check
  that no session is left on a node before its power goes off; the runbook has
  the query.

## Rollout

Every switch is off. In order: the migrations, agentd and every vmmd on the
release; `vmmd_sandbox_live_move`; `faas_sandbox_resumable_calls`;
`faas_schedd_sandbox_live_move`. Turning the last one off stops moves at once.

## Evidence

Unit tests move a session's bytes between two vmmds and keep a TCP tunnel open,
byte for byte, through its rounds and a change of node.

`TestMetalSandboxLiveMove` passed on 2027-01-01 with Firecracker 1.17.0 and the
6.18.69 guest kernel, with no leaks: a cold-booted 1 GB session with a command
stream open through two rounds, a pause, a copy to an empty node cache and a
restore. The host was a small, busy, nested-virtualization VM with a slow disk,
so the times are upper bounds:

| Step | Guest stopped | Sent |
| --- | --- | --- |
| First round, whole memory | 7.6-9.8 s | 83-85 MB |
| Second round, changes only | 0.4-0.7 s | 5-8 MB |
| Pause, copy and resume | 1.3 s | |

Both ends ran on one host. A move between two real hosts, over their network
and through schedd and agentd, is still to be tested before the switches go on.
