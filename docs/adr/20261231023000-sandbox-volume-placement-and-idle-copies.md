# Sandbox sessions go to nodes with volume disk, and idle copies make room

Status: accepted

Date: 2026-12-31

Amends: ADR-20261230101742 (volume disk budget), ADR-20261122132055 §4
(a volume's copy on its node).

Amended by: ADR-20270101200000 (copies apps read go before these).

## Context

ADR-20261230101742 gave each node a budget for the volumes of live sessions
and left two gaps:

- The scheduler did not see it. A session was sent to a full node, above all
  the one holding its volume's copy, while another node had room.
- A copy stayed on its node after its session, uncounted, until the volume was
  deleted or written elsewhere.

## Decision

### 1. schedd asks before it places

For a session with volumes, schedd asks the pool's nodes in parallel whether
the volumes fit now (`SandboxVolumeRoom`, one second in all) and places the
session past those that say no.

- The node answers with the check it makes when the session starts, so both
  agree on versions two sessions share and on copies it already holds. Nothing
  is promised: two sessions asking at once may both be sent to the last room,
  and the node refuses one, as before.
- A node that does not answer, or runs an older vmmd, counts as having room.
- When no node with room takes the session, any node of the pool may get it. A
  full one refuses it and counts the refusal, so
  `FaasSandboxVolumeDiskRefused` still sees a pool without disk.
- A session bound to one node is not moved: a capture only that node holds, or
  a volume whose newest backup is still uploading from there. Nor is one whose
  own node cannot vouch that the newest stored backup holds everything in its
  copy (`volume_stored`, checked as in §3): the session would go on elsewhere
  without its latest files, and the copy would be deleted as stale. It waits
  for its node, as before.

### 2. Idle copies use what live sessions leave

Once a minute vmmd adds up the copies no live session has claimed. They have
to go when they take more than the budget less what is promised, or when the
disk lacks the free-disk floor plus the largest session a plan allows. The
longest unused go first, until the rest fit.

Idle copies never make a claim fail by the budget: a copy that cannot go would
otherwise block the node for good. The disk it takes is not free, so the floor
counts it.

### 3. A copy goes only when the store has all of it

A copy is removed only if all of this holds:

- No session has claimed it and no process has it open.
- The node has the clone its last uploaded backup was read from, and a new clone
  of the volume shares every block with it: anything written or grown since
  keeps the copy. (The volume itself never does: XFS leaves allocated but
  unwritten blocks out of a clone.) A failed
  reflink proves nothing, and the volume is never copied instead.
- No backup of it is waiting to upload, and no pause's was given up.
- It is not loading on demand.
- The store still has that backup.

A copy that fails one of these stays, and `vmmd_sandbox_volume_idle_kept`
counts it.

### 4. A removed copy leaves a note of its backup

The newest backup on a node can be newer than the one on record: the stream to
agentd broke as the session ended. With the copy there, the next session went
on from it. The note, `<volume>.evicted.json`, keeps that: the node restores
the noted backup when it is newer than the recorded one. Deleting the volume
deletes the note.

## Consequences

- A session whose copy was removed, or that is placed away from it, downloads
  its volume again: a slower start instead of a wait in the queue.
- Asking costs a round trip to each pool node per session with volumes. With
  many more nodes, they should report their room instead.
- A close stores the final version while the VM still runs. If the guest writes
  after it, the copy differs and stays until the volume's next session; so does
  one whose last backup was taken while it was still loading on demand.
  `vmmd_sandbox_volume_idle_kept` shows how often that happens.
