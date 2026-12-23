# ADR-1259: Durable restore verification for drifting historical positions

- **Status:** accepted
- **Date:** 2026-10-14
- **Amends:** ADR-677

## Context

ADR-677 proves a Neon restore target by independently mapping the requested
time T through a historical connection and requiring that LSN to equal the
target's `parent_lsn`. It repeats the mapping on every reconcile, after a
worker restart and before readiness.

A live diagnosis on production-us (2026-10-14) ran six disposable-project
probes against production Neon with the canary configuration. It showed that
Neon maps T to *some* LSN inside the commit-free interval that follows T. The
chosen LSN depends on the WAL head at the moment of asking:

- Idle source: T resolved to the WAL head `0/1968180`, equal to the branch.
- After one empty commit landed after T, the same T resolved to `0/19681A0`.
  That LSN is inside the commit record not yet replayed, so it holds the same
  data.
- After more WAL, T resolved to `0/1968180` again.
- Before any later commit, two resolutions seconds apart returned `0/19681D8`
  and `0/1968210`.

Every LSN in that interval holds the same committed data, so equality across
two separate resolutions is a coincidence. In one run, a credential rotation
landed on the source after the restore branch existed. That target then failed
the re-check on 10 of 12 reconciles with `conflict`, under exponential backoff
from 30 s to 15 min. Restores of actively written databases are the normal
case.

Across 8 live restores, the first verification right after creation matched in
7. The failures came from the later re-observations.

A snapshot-based equivalence check was also ruled out. Neon's time-travel
computes report a synthetic snapshot (`1024:1024:`).

## Decision

1. **Verification record.** An adapter that verifies a restore target
   independently, under ADR-677 steps 1–4, also returns a
   `RestoreVerification`. It holds the exact target provider identity, the exact
   source, the requested point, and an adapter-defined evidence fingerprint of
   the target's immutable metadata. For Neon the fingerprint covers project,
   branch ID, parent branch, parent LSN, creation instant and initialization
   mode. The fingerprint carries identifiers only, never credentials. A lineage
   proven by exact provider timestamp metadata needs no record, because that
   metadata does not drift.
2. **Recorded once, under the lease.** The service writes the record durably to
   `managed_postgres_restore_verifications` in the same reconcile that observed
   it, before publishing readiness. The write requires the current provisioning
   lease and the database's recorded target, source and point. The record is
   append-once: a second, different record for the same database is a conflict.
   Gregale observed this evidence. It is not a receipt fabricated from request
   parameters, so ADR-677's prohibition does not apply. A record lives exactly
   as long as its database row: final account erasure removes deleted
   tombstones and their records with them. The down migration refuses to drop
   retained records.
3. **Later observations confirm instead of re-resolving.** Inspection,
   readiness, recovery of an acknowledged creation, and idempotent replay all
   receive the record. The adapter re-reads the exact target and requires it to
   reproduce the evidence fingerprint and to be settled. It then reports the
   recorded lineage without mapping T again. Any of the following is a
   conflict:
   - a reset or replacement target;
   - a changed parent or parent position;
   - a parent timestamp after the request;
   - a record that does not match the request.

   Without a record, ADR-677's behavior is unchanged.
4. **A mismatch before the first record means "not proven yet".** An
   LSN mismatch while no record exists returns `ErrLineageUnproven`, a form of
   `ErrUnavailable`. The service records `restore_lineage_unavailable` and
   retries at the poll interval for the first 20 attempts, then falls back to
   the ordinary backoff. Each retry is a fresh, independent attempt at ADR-677's
   proof. A target with a parent timestamp after the request remains a
   conflict, as before.
5. **Qualification.** Qualification still requires a fresh verification of the
   newly created target. It then carries that record into its readiness poll
   and its idempotent replay. What qualification version 7 proves is unchanged,
   so existing approvals stay valid.

## Validation and limits

Regression tests cover:

- record write and replay, conflicting records, and stale-lease writes;
- confirmation success, and conflicts for a changed parent LSN, creation
  instant or branch identity;
- the "not proven yet" classification and its poll-interval retry;
- qualification carrying the record through readiness and replay.

Live acceptance needs one production-canary restore of an actively written
source. It must show the record written on the first verified observation and
readiness reached without re-resolving T.

The first proof still depends on one matching mapping. On a busy source that
can take several 15 s attempts. Creating the target from an LSN resolved
beforehand (`parent_lsn` instead of `parent_timestamp`) would make the first
match deterministic, but that path is not validated on Neon and is not adopted
here.

The record is as trustworthy as the store, like ADR-638's custody receipts.
The fingerprint re-check detects a provider-side reset or replacement, but not
a tampered database row.

## Amendment 2026-11-29: fork at the mapped LSN

A production environment branch copy (2026-11-29) never verified. Its source
was idle and was forked at its timestamp at WAL head `0/199B0A8`. About a second
later the head had moved by one non-commit record, and every mapping of T
returned `0/199B160`. The copy retried `restore_lineage_unavailable` for 13
minutes until it was deleted. On an idle source the head does not come back
without a commit, so decision 4's fresh attempts cannot succeed.

A live probe on Neon in a disposable project (2026-11-29) validated the path that
"Validation and limits" left open:

- A branch created with `parent_lsn` forks exactly there. Its rows exclude a
  commit made after T.
- `parent_timestamp` is null in the create response. Once the branch is
  ready, it is the last commit's time rounded to the second (before T). A
  timestamp-created branch reports the same, so Neon's timestamp never
  equals T and every restore already reached the historical mapping.
- T mapped to `0/19EF978`, then to `0/19EF9D8` a few seconds later: the drift
  above.

Decision:

1. For an exact source (a pinned branch) with a historical reader, the adapter
   maps T through the independent historical connection of ADR-677 *before*
   creating the target. It then creates the target with `parent_lsn` set to that
   mapping, written in `pg_lsn` form, instead of `parent_timestamp`.
2. In the same call, a target whose parent LSN equals that mapping is proven by
   it. The adapter does not map T again, and its record (decision 1) is written
   in that reconcile. This also covers recovering the target by name after a
   lost create response. Any other target, such as one an earlier call made, is
   mapped afresh as before.
3. Custody (ADR-638) is unchanged. The receipt is still written before any
   mapping after the fork. A source without a pinned branch, or a provider
   without a historical reader, still forks at the timestamp.

The proof is unchanged: an independent historical mapping of T equals the
target's parent LSN. Only its timing moves, so qualification version 7 stays
valid. If a pass ends before the target is ready, a later pass without the
record maps afresh, under decision 4, as before.

The mapping before the fork runs under the same 20 s deadline as the later
mappings. If it fails, nothing is forked and the pass is retried: a target
forked without it could never be proven, because Neon's timestamp never equals
T. Persisting the fork's LSN with the creation receipt would carry the proof to
later passes; that is left until production shows passes ending before the
target is ready.

## Amendment 2026-12-17: a restore wakes an archived source branch

Neon archives a branch after a few quiet days and restores it from cold
storage on the next compute start. The historical mapping requires the source
branch to be `ready`, so a restore from an archived source never started:
prod 2026-12-16, a full environment clone of an idle project retried until its
deadline.

When the mapping finds the source branch archived and its read-write compute
idle, the provider now starts that compute (the same request as
`StartCompute`) and answers unavailable, so the restore retries. While the
compute is already running and the branch is still archived, it only waits.
A busy project's refusal of the start (409, 423, 429, 5xx) is retried the
same way; any other refusal keeps its own class.

A disabled (held) compute cannot be started, so the branch would never be
restored. The provider answers `ErrRestoreSourceHeld`, and the service fails
the target at once with `restore_source_held` instead of retrying it until a
clone or branch deadline.

Any mapping of a restore that is not yet proven may wake the source, the one
before the fork and the re-mapping after it alike. That mapping's own
connection to the source starts its compute anyway, so the explicit start
adds no new kind of activity, and it touches no target, so it needs no
accounting reservation. A proven restore confirms its recorded verification
and never maps again, so a finished restore never wakes its source.
Nothing is mapped or forked from an archived branch: the restore proceeds once
Neon reports the branch `ready`, and the proof is unchanged. The start
costs the source a short compute run, which suspends again on its own timeout.
