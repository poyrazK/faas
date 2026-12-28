# Sandbox volumes load on demand, back up every minute and fork while written

Status: proposed

Date: 2026-12-27

Amends: ADR-20261122132055 §4 (restores), ADR-20261209094558 §2.4–§2.6 (named
volumes) and ADR-20261224190000 decision 1 (vmmd's refused system calls).

## Context

A sandbox volume is a file on its node, copied to the shared store in 4 MiB
chunks. Three things about it cost customers:

- A session on a node without the volume waited for the whole download before
  it started: the time grew with the volume, not with what the session reads.
- Work since the last backup was lost with the node: up to ten minutes.
- A session writing a named volume could not be forked at all.

Unused chunks were also never deleted, though ADR-20261122132055 said they
would be. Backing up more often would have made that grow quickly.

## Decision

Four parts, each behind its own switch, all off by default.

### 1. A restored volume loads on demand

`FAAS_VMMD_SANDBOX_VOLUME_LAZY_LOAD`. vmmd places the volume's file sparse and
starts the session at once. A chunk is downloaded when something first touches
it; four workers download the rest in the background.

- **The gate.** Linux 6.14's fanotify pre-access events hold a read or write
  of a watched file until vmmd answers. An access whose chunk cannot be had
  within 60 s gets an I/O error, never zeros. On an older kernel vmmd restores
  volumes whole, as before.
- **What a partial file means.** Chunks not there read as zeros to anyone the
  gate does not see, so `<volume>.loading` records what is missing and
  `<volume>.loaded` logs what came. A backup or fork clone of a loading volume
  carries the list of chunks it lacks and names the store's chunks for them.
- **An older vmmd.** It knows a volume's backups by their `.backup…` files.
  While a volume loads, those files have `.loading…` names, so after a rollback
  the older vmmd finds no backup for the partial file and restores the volume.
  The load record names the file's inode: a file the older vmmd put in its
  place is whole, and only the record is dropped.
- **vmmd restarts.** The gate's descriptor is kept in systemd's descriptor
  store. A VM of the old vmmd therefore waits instead of reading zeros. The new
  vmmd ends the VMs whose volumes were still loading, then closes the old gate
  and goes on with the loads. Sessions with a loading volume are not handed
  over or adopted, named volumes included.
- **Host restarts.** The log may be ahead of the file, so the volume is dropped
  and restored from its newest backup. Clones of it that were still uploading
  are synced to disk when they are taken; they stay and finish.
- **System calls.** `fanotify_init` leaves vmmd's refused list. This class of
  group needs `CAP_SYS_ADMIN`, which vmmd has and Firecracker does not.

Whole restores also read 16 chunks at a time instead of one.

### 2. Backups as often as every minute

`FAAS_SANDBOX_VOLUME_BACKUP_SEC`, 60–600, read by agentd (workspace volumes)
and vmmd (named volumes); empty is 600. A periodic backup of a named volume
nothing wrote to stores nothing while the node's last one is under ten minutes
old. After that it stores a version anyway, in case agentd never recorded the
last one. Periodic versions of a named volume thin out
to the last one of each ten minutes; requested, pause and final ones stay for
the 24 hours they did.

agentd refuses to start with less than 600 while part 3 is off.

### 3. Unused chunks are deleted

`FAAS_AGENTD_SANDBOX_VOLUME_CHUNK_GC`. agentd visits each account every six
hours and deletes the chunks no manifest has named for a day.

- **Incomplete listings.** agentd passes the manifests its database says are
  stored. If the store's listing lacks one, nothing is deleted.
- **A backup that takes an unused chunk up again.** The collection writes a
  fence object, lists the manifests once more, deletes for at most 90 s and
  removes the fence. A backup writes its manifest, waits until no fence is left
  and checks that every chunk the manifest names is still there, uploading it
  again if not. It skips the check only for chunks its base backup names while
  that backup's manifest is still stored. One of the two always sees the other.
- **Finding the fence.** Its key is the minute it was written in. A backup
  probes the keys of the last three minutes, so its node needs no right to list
  the store. A collection that died holds backups up for those minutes only.
- **One collector.** agentd holds a Postgres advisory lock for the account
  while it collects, and waits for a running collection as it stops.
- **A volume still loading** from a deleted backup has finished long before its
  chunks have been unused for a day.

### 4. A session that writes named volumes can be forked

`FAAS_SANDBOX_FORK_WRITTEN_VOLUMES` (apid). Each fork writes private copies of
the volumes its source writes, as they were at the fork.

- The clone is taken while the guest is paused for the capture, so memory and
  volume are one moment. It uploads as a version of the source's volume, and
  each private volume is a copy of that version's manifest. The data is shared.
- A fork waits until its copies exist. If they never come (the node's vmmd is
  too old, or an upload never ended) it fails with `fork_volume_unavailable`
  rather than start on an empty disk.
- A paused source's forks copy its pause's version. Without one the fork is
  refused as before.
- A private volume is not listed and does not count against
  `SandboxNamedVolumesMax`. It is deleted a minute after its fork ends. To keep
  one, publish a version of it and create a volume from that version while the
  fork runs.
- One writer per volume still holds. A checkpoint of a writer is still refused:
  its sessions start at any later time and would each need a copy then.

## Not in this ADR

Several sessions writing one volume. A bucket fits that need.

## Consequences

- Starting on a cold node costs the chunks the session reads, not the volume's
  size. Reads of data that is not there yet are as slow as the store.
- While a volume loads, its reads go through the gate. A cached 4 KiB read took
  6.5 µs instead of 0.65 µs on the test host. The cost ends with the load.
- Losing the store while a volume loads turns into I/O errors inside the guest.
  Before, such a session did not start.
- A vmmd restart ends the sessions whose volumes are still loading. Persistent
  ones resume from their last pause or backup.
- A backup every minute costs store requests in proportion to what is written;
  an idle named volume costs one manifest every ten minutes.

## Rollout

`docs/runbooks/SandboxCheckpointsVolumesSwitchOn.md`, "Faster volumes". Order:
the collection, then the shorter interval, on-demand loading and forks. All of
them wait until every compute node's vmmd runs the release: an older vmmd's
backup does not look for the fence, so a collection could delete a chunk it
has just named.
