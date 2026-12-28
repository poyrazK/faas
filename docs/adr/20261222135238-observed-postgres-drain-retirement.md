# ADR-20261222135238: Retire database-switch instances without the native journal

- **Status:** proposed (owner asked for the fix 2026-12-22)
- **Date:** 2026-12-22
- **Owner:** vmmd maintainers
- **Amends:** [ADR-993](993-managed-postgres-cutover-drain-receipts.md) (which evidence a retirement receipt needs),
  [ADR-20261023181931](20261023181931-rollbacks-that-restore-the-database.md) (drain timeout and the check before the fence)

## Context

A database switch (`postgres restore --switch`, `rollback switch`) fences the
app, then waits for vmmd to retire every instance the app has a row for. ADR-993
accepts only evidence from the native process journal, which needs
`native_process_recovery`. Production runs vmmd without it, because it cannot be
combined with `adopt_running_vms`. Every retirement was therefore refused.

The first switch to reach the drain on production (2026-12-22, run hu9onf)
fenced the app at 12:29:17Z, was refused every five seconds, and gave up at the
10-minute timeout. The app was unavailable for almost 11 minutes and kept its old
database. Nothing recorded why vmmd refused.

## Decision

1. **vmmd without native process recovery retires from observed absence.** It
   stops the instance through the ordinary confirmed teardown, then requires all
   of these on the host:
   - no process started with `--id <instance>`;
   - no cgroup scope with the instance's name (the kernel keeps a cgroup that
     still has members);
   - no `fc-<instance>` network namespace;
   - no jail, under any Firecracker version;
   - no live, pending-cleanup or resource-journal record in vmmd.

   Anything it cannot read is a refusal. With native recovery on, the journal
   stays the only evidence.
2. **An instance vmmd does not track is only checked, never torn down.** Without
   its lease, a teardown could remove a running VM's jail. This is the normal
   case for old `stopped` and `failed` rows.
3. **Absence stays true because of the fence.** The SQL authority holds the app
   fenced throughout. A boot registers itself before it checks the fence, and a
   retirement joins registered boots. Observed retirement refuses to run without
   the admission guard.
4. **Receipts stay distinguishable.** The generation is a version 5 UUID of the
   instance, wake and kernel boot; the journal's are random. It is the same on a
   retry, so a lost reply does not conflict.
5. **A switch that cannot drain is refused before the fence.** It fails with
   `drain_blocked`, and the app keeps serving, when an instance to retire is on a
   compute node that cannot retire it, or when the app has more instances than one
   plan captures. The node's lifecycle decides, because schedd marks a silent node
   unavailable by its own configured staleness. A `draining` node still counts as
   reachable while it reports, and schedd's router loads draining nodes at startup.
6. **The drain timeout is 3 minutes, was 10.** With the 2-minute settle limit, a
   failed switch reaches its abort within the 5-minute unavailability target.
7. **vmmd logs why it refused.**

## Consequences

- Observed absence is weaker provenance than the journal: it shows nothing of the
  instance is left, not which generation was stopped. For a switch that is the
  question that matters, since a stopped writer cannot write.
- The check before the fence covers unreachable nodes only. A vmmd older than
  this release still refuses, so during a mixed release a switch can fail after
  the fence, within 3 minutes. Release every compute node before enabling
  `database-rollbacks`.
- An old `stopped` or `failed` row on a retired node blocks the app's switches
  until retention deletes it, up to 30 days. The error says so. Accepting such
  rows needs a new plan member code (a migration) and weaker evidence, so it is
  left as a separate decision.
- `database-rollbacks` stays off on production until the switch journeys pass.

## Rejected alternatives

- **Turn on `native_process_recovery`.** It is experimental and would give up
  adopting running VMs across a vmmd restart.
- **Trust `stopped` rows.** ADR-993's reason still holds: a row is not evidence
  that the process is gone.

## Tests

`TestObservedDrain*` cover each host check, unreadable evidence, a live teardown
and a stable receipt. `TestDatabaseSwitchAbortsOnABlockedDrainOrATimeout` covers
refusal before the fence. `TestMetalObservedPostgresDrainRetiresARealGuest`
retires a real guest and checks that a vmmd that does not track it refuses.
