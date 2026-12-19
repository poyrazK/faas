# ADR 20261022184951 · Native runtime snapshot capture for park and warm

- **Status:** proposed
- **Date:** 2026-10-22
- **Related:** ADR-568 (native capture gate; amends "Remaining implementation
  sequence" item 1 for runtime captures only), ADR-595 ("Native snapshot
  publication remains unavailable until its original producer and publication
  session can be attested"), ADR-1746–1750 (funded compute requires the native
  owner), ADR-005 (cold boot must always work), ADR 20261016 (selective data
  repair; producer frames for repair launches)

## Context

**Strict compute budgets and snapshot scale-to-zero cannot run together on
main.** The 2026-10-22 native acceptance on the internal test node showed it
from both sides:

- vmmd registers the financial compute owner only with
  `native_process_recovery = true`. Without it, the bypass guard refuses every
  app under a strict compute budget and `FinancialComputeReady` never becomes
  true (`cmd/vmmd/financial_compute.go`). The wake bench's strict passes
  stopped there (run `eaedw-20261022T173244`).
- With native process recovery, `JailerVMM.SnapshotKeepAlive` refuses before any
  effect: "native recovery: snapshot publication producer is unavailable"
  (`pkg/fcvm/vmm.go`, added by #4139 under ADR-568). Every park, including the
  prime park after a deploy, fails. `TestFinancialBudgetPreviewStopMetal` and
  `TestFinancialSystemDaemonRecoveryMetal` reached a booted VM and then failed
  there (runs `eaedb-20261022T155610` and `eaedb-20261022T162411`). The native
  financial harness enables native recovery on purpose
  (`FAAS_FINANCIAL_SYSTEM_ACCEPTANCE=1`).

**Why the refusal exists.** The ordinary capture writes Firecracker's memory and
device-state files into the jail's tmpfs by pathname, widens the VM's cgroup by
pathname, freezes the private drive by pathname, and deletes a failed capture.
None of that is owned by the native journal. If vmmd dies mid-capture, recovery
cannot tell which outputs and which VM state belong to which attempt, so it can
neither finish nor safely remove them. `freezeSnapshotDrive` refuses for the
same reason ("snapshot drive export has no durable producer authority").

**What already exists.** ADR-568 built a producer-owned capture sequence for
environment qualification (`captureEnvironmentQualificationSnapshot`,
`pkg/fcvm/native_snapshot_capture_linux.go`):

- durable publication intent before any output or Firecracker effect;
- disk-backed outputs on the private persistent staging root, not tmpfs;
- the original VM memory allowance instead of pathname cgroup widening;
- one-shot pause, create and resume through the pinned control channel;
- the private drive frozen while paused;
- exclusive publication of the four-object cohort (memory, device state,
  drive, backing sidecar) with object receipts. GCS writes are
  `DoesNotExist`-conditioned; the local writer copies into `O_TMPFILE` and
  publishes with exclusive `linkat`;
- no replay of an uncertain effect.

It is reachable only with a qualification capture permit
(`nativeSnapshotCapturePermit`), which is built from the qualification incoming
and capture journal records. Ordinary launches have neither record.

Runtime captures already use a fresh namespace per capture: park and warm keys
come from `state.SnapshotCaptureMemKey(deployment, tier, uuid)` (`pkg/sched/
engine.go`). Exclusive publication's fresh-namespace rule therefore fits them
without scheduler changes.

## Decision

1. **Scope.** Ordinary (protocol-1) park and warm captures on a vmmd running
   with `native_process_recovery`. Protocol-2 admitted runtime capture
   (ADR-595 `CaptureAdmittedRuntime`), migration capture and qualification
   capture keep their current rules.

2. **Runtime capture record.** Before any hook, pause or output, vmmd writes a
   runtime capture record to the native journal. It binds the live physical
   launch record (generation, kernel boot, complete lease), a fresh capture
   UUID, the scheduler's coupled keys (memory, device state, drive, backing
   sidecar derived from the memory key) and the request deadline. The capture
   permit becomes {physical launch record, capture record, optional
   qualification incoming record}. The qualification path keeps its incoming
   record and checks unchanged.

3. **Sequence.** Under native recovery, `SnapshotKeepAlive` runs the ADR-568
   producer sequence with that permit instead of refusing. The guest hooks
   (pre-snapshot extension, the app's `before_checkpoint`) run after the record
   is written and before the pause. They are guest-channel effects and create
   no host outputs. A warm capture ends after the one-shot resume and
   publication. A park (`Snapshot`) is the same capture followed by the
   existing native stop of the VM.

4. **Completion.** A capture succeeds only after all four object receipts, the
   acknowledged resume and the final owner check. vmmd then marks the record
   complete, retires its staged outputs and publication intent, and returns an
   ordinary `SnapshotInfo`. schedd and imaged record the snapshot row exactly
   as today. Stored bytes exclude the backing sidecar, as for qualification.

5. **Failure.** An uncertain effect is never replayed.
   - Failure before the pause retires the record with no VM effect.
   - Failure after the pause does not resume the VM. The VM is retired through
     the native stop path, the scheduler records a failed capture, and the
     app's next wake cold boots (ADR-005).
   - Partial objects on GCS are deleted with the generation-conditional
     deletes of ADR-568's artifact retirement, using the same durable
     `.retiring.json` marker and periodic retry. The authority is the runtime
     capture record's own failure, not a smoke receipt, because a runtime
     snapshot is a cache entry.
   - Partial objects on the local backend are retained and counted by the
     disk-drift sweep (`snapshot_disk_drift_total`) as unexpected entries. The
     local backend cannot delete by inode identity (ADR-568), and they are
     never deleted by pathname. (Superseded for runtime captures by
     Amendment 1: vmmd is the only writer of the native tree, so it retires
     them by name with their deployment.)

6. **Recovery.** On restart, vmmd never promotes a started but incomplete
   runtime capture record. Its partial objects are handled as in 5. Its VM is
   retired by the owner path. Until ordinary launches carry producer frames
   (the follow-up below), a VM from an earlier vmmd process stays quarantined,
   as every earlier-generation native VM does today.

7. **Restore.** Unchanged. Ordinary `Restore` already stages through the
   native launch and disk-staging owners. Acceptance must prove a wake restores
   a natively captured snapshot.

8. **Gate.** The capture opens behind a new vmmd setting,
   `native_runtime_capture` (default false, accepted only with
   `native_process_recovery = true`). It stays off in the production templates
   until the acceptance below passes on a native x86_64 KVM host. Protocol-2
   captures and any vmmd whose preflight lacks the complete native adapters keep
   the current refusal. ADR-568's item 1 ("keep native production capture and
   restore closed") is amended for this scope only.

## Acceptance

On a native x86_64 KVM host, with `native_process_recovery` and
`native_runtime_capture` on:

- New `pkg/fcvm` metal tests: warm and park capture; a wake restored from the
  capture; vmmd killed before the pause, after the pause, during publication and
  after the resume. Each must show no replay, the VM retired, partial objects
  deleted (GCS) or inventoried (local), and a clean leakcheck.
- `TestFinancialBudgetPreviewStopMetal` and
  `TestFinancialSystemDaemonRecoveryMetal` pass in the financial phase of
  `run-native-e2e.sh`.
- The wake bench's baseline and strict passes both run with native recovery on,
  so their p95 values compare like for like. Native outputs go to persistent
  staging instead of tmpfs, so the pause and capture cost must be reported.
- `make test-metal` and `make leakcheck` show no new failures against main.

## Consequences

- Once the setting is on, an app under a strict compute budget can park and
  wake from snapshots on a native host.
- Native capture writes to the persistent staging disk, so each concurrent
  capture needs staging space for its memory size, and capture on HDD hosts will
  be slower than tmpfs. Admission must account for staging capacity before the
  setting is on by default.
- Failed captures on the local backend leave immutable partial objects until a
  local identity-conditional delete exists. They show up in
  `snapshot_disk_drift_total`.
- Follow-up, separate ADR: producer frames for ordinary launches (as ADR
  20261016 added for data repair), so a restarted vmmd can retire VMs launched
  by its predecessor. Native owner-restart recovery, including #4885's financial
  recovery tests, depends on it.

## Implementation notes (2026-10-22)

- The runtime authority and capture record live in the native journal under
  `runtime-captures/<instance>.json`, with backing evidence under
  `runtime-captures/backings/<capture>.json`. The capture ID is the
  scheduler's capture UUID inside the v2 memory key.
- The capture permit carries either the qualification incoming record or the
  runtime authority. Every producer check uses the same accessors and re-reads
  whichever durable record is set.
- Runtime publication intents are version 2. They carry `runtime` instead of
  `incoming`, so qualification restore and artifact retirement reject them.
- After completion vmmd removes the intent, its four receipts and the record.
  The objects then belong to the snapshot row and imaged's GC.
- The Manager no longer resumes a VM after a failed native warm capture, and
  skips its own backing-sidecar write, because the producer published that
  object exclusively.
- Not yet implemented: deleting partial objects from a failed capture. They are
  retained and logged on every backend, and the incomplete record and intent
  stay in the journals. GCS generation-conditional deletion (decision 5) must
  land before `native_runtime_capture` is enabled on a GCS-backed node.

## Amendment 1 (2026-10-23): a root-only tree for native runtime snapshots

**Finding.** The first lane B run with the setting on (`eaedb-20261023T162911`
on the internal test node) reached the native producer from prime's park and
failed at publication: "storage: exclusive publication requires an original
owned directory without shared write permission". The local exclusive writer
refuses a path with any group- or world-writable component, and production
makes `/srv/fc/snap` mode 2770 `root:faas` on purpose
(`deploy/ansible/roles/compute_only_service`): vmmd writes snapshots as root
and imaged collects them as `faas-imaged`. So decision 5's local writer cannot
publish under `/srv/fc/snap` on any production layout. The same lane found a
journal bug: the ownership scan that gates every vmmd start rejected the
`runtime-captures/` directory, so vmmd could not restart after a runtime
capture (fixed in `84ed11eba9`).

**Decision.** Native runtime captures publish into a separate tree that only
vmmd can write, so no other principal can replace a published object.

1. **Root.** A new vmmd setting, `native_runtime_snapshot_root`, is required
   when `native_runtime_capture` is on. The production path is
   `/srv/fc/native-snap`: mode 2750 `root:faas`, on the same filesystem as
   `/srv/fc`. At startup vmmd refuses a root that is not a directory owned by
   its own uid, has any group-write or other-access bit, or is on a filesystem
   the exclusive writer does not support. Group read lets schedd and imaged
   inspect it. Snapshot memory holds tenant secrets, so the tree is never
   world-readable.
2. **Keys are unchanged.** schedd still chooses
   `snap/<deployment>/[warm/]captures/<uuid>/v2/{mem,vmstate,drive,backing}`,
   and the snapshot row stores it as today. The object lives at
   `<root>/<key>` instead of `/srv/fc/<key>`. Capture keys are fresh per
   capture, so a key names an object in at most one of the two trees.
3. **Publication.** On a node whose shared backend is local, the producer
   publishes a runtime capture's four objects to the native tree only. A remote
   backend (GCS) keeps receiving them: its `DoesNotExist`-conditioned writes
   already exclude other writers, and other nodes must be able to restore.
   Qualification capture keeps the canonical backend.
4. **Restore.** vmmd resolves a snapshot object in the native tree first and
   falls back to the canonical backend: restore staging
   (`materializeFromStorage`, `probeRestoreLocalPath`) and the backing-identity
   check. The local-path fast path is kept, so a native wake does not copy
   memory.
5. **Collection.** imaged stays the GC owner and decides what to delete, but
   it cannot write the native tree. When an object it deletes exists in the
   native tree, it asks vmmd to remove it with a new RPC,
   `RetireNativeRuntimeSnapshotObject(storage_key)`. vmmd accepts only a v2
   capture object key, unlinks it beneath the root without following links,
   removes the capture's own directories once empty (never the shared
   `captures/` directory a concurrent capture may be publishing into), and
   treats a missing object as success, like `Delete`. imaged's orphan sweep also scans the native tree and retires the
   objects of orphaned deployments the same way. Because vmmd is the only
   writer, removing a key by name removes exactly what it published. That
   closes decision 5's local gap for runtime captures: partial objects of a
   failed capture are collected with their deployment.
6. **Drift.** schedd's disk-drift sweep lists both trees and treats an object
   as present if either tree has it.
7. **Release skew.** The RPC is additive. An imaged that gets Unimplemented
   keeps the row and retries on the next GC tick. Nodes without the setting
   have no native tree, so imaged and schedd behave exactly as before.

**Consequences.** On the local backend, the strict guarantee holds without
native receipts on ordinary wakes: only vmmd can change a published runtime
snapshot. GCS-backed nodes are unaffected; GCS deletion (decision 5) remains
the prerequisite there.

## Amendment 2 (2026-12-18): resolving the native tree under vmmd's unit

**Finding.** The tree's exclusive writer, its startup check, publication
journal and snapshot-memory cgroup inspection open every path with
openat2(2) (`RESOLVE_NO_SYMLINKS`, `RESOLVE_NO_MAGICLINKS`, and beneath a
directory descriptor `RESOLVE_BENEATH` and `RESOLVE_NO_XDEV`).
`faas-vmmd.service` sets `RestrictSUIDSGID=yes`. systemd's seccomp filter for
that option cannot inspect the mode inside `struct open_how`, so it answers
every openat2 call with ENOSYS (confirmed on systemd 255 on bhs-2;
`DynamicUser=yes` implies the same filter). Tests and the metal lanes ran
outside the unit and never saw it. When rc.411 configured
`native_runtime_snapshot_root` for code-run templates, vmmd on bhs-2 failed
its startup check ("open private root /srv/fc/native-snap: function not
implemented") and never became ready. Templates were switched off (#8980).

**Decision.**

1. Every openat2 call goes through `pkg/openat2.Open`, and a forbidigo rule
   forbids `unix.Openat2` elsewhere. `Open` tries the syscall and, after the
   first ENOSYS, walks the path itself: each component is opened with
   `O_PATH|O_NOFOLLOW` relative to a descriptor the walk already holds and
   inspected through the new descriptor (statx type, inode, mount id). A
   symlink is refused with ELOOP, a non-directory with ENOTDIR, another
   mount under `RESOLVE_NO_XDEV` with EXDEV, and `..` above the starting
   directory under `RESOLVE_BENEATH` with EXDEV. The final component is
   inspected through `O_PATH` before it is opened with the caller's flags
   plus `O_NOFOLLOW`, and the opened descriptor must be the inspected object.
2. The walk implements only those four resolve flags, and only with
   `RESOLVE_NO_SYMLINKS` set; anything else (following symlinks,
   `RESOLVE_IN_ROOT`, `O_CREAT`, `O_TMPFILE`, `O_PATH`) fails with ENOSYS
   rather than resolving more loosely than the kernel.
3. `RestrictSUIDSGID=yes` stays on vmmd. Under the production unit the walk
   is the path that runs, so it is the boundary this ADR relies on, and its
   tests run every case through both the walk and the kernel's openat2 and
   require the same answer. The package's own Linux tests (storage, fcvm)
   also run again with the syscall forced off.

**Consequences.** Templates and native runtime capture can be turned back on
once a release carries this and the gate runs vmmd under its unit's sandbox
(follow-up). Each open now costs one statx per component on the walk path;
these opens happen during publication, retirement and startup checks, not
on the wake path.

## Rejected alternatives

- **Remove the refusal and keep the ordinary capture under native recovery.**
  Its tmpfs outputs, pathname cgroup widening and failed-capture deletion are
  exactly what native crash recovery cannot attribute (ADR-568, ADR-595).
- **Register the financial compute owner without native recovery.** After a
  vmmd crash its VMs could keep running without funded-compute retirement,
  which ADR-1746–1750 exist to prevent.
- **Cold boot every wake of a strict-budget app.** Cold boot is the fallback
  (ADR-005), not the serving path; it misses the wake latency target and costs
  more per wake.
- **Relax the exclusive writer for setgid group-writable directories
  (Amendment 1).** imaged's group could then replace a runtime snapshot that an
  ordinary wake restores without checking receipts. That is the trust the
  legacy park path has today, not the guarantee native capture exists for.
- **Give native runtime captures their own key prefix (Amendment 1).** The row
  would say where the object lives, but schedd would have to learn each vmmd's
  capture mode to choose the prefix. Keeping the keys moves the choice into
  vmmd, the only writer.
