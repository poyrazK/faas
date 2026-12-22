# ADR-20261222122624: Late usage readings do not refuse a managed PostgreSQL restore

- **Status:** proposed
- **Date:** 2026-12-22
- **Owner:** apid (managed PostgreSQL) maintainers
- **Amends:** [ADR-20261115190000](20261115190000-managed-postgres-final-window-headroom-grace.md) (which reservations a late reading pauses),
  [ADR-20261031091607](20261031091607-managed-postgres-ga.md) amendment 2 (the recovery targets this protects)

## Context

New databases, restores and resizes are refused with
`503 managed_postgres_usage_stale` while the account's usage has not been
collected. The provider sometimes reports nothing for whole hours: on
2026-12-22 it reported nothing for 07:00 and 11:00 UTC, and on 2026-12-17 for
about seven hours. On 2026-12-22 a production journey's `postgres create` was
refused this way.

The same check guards `gregale postgres restore` and the copy made by
`restore --switch`. A customer who lost data during such a gap cannot recover
until the provider catches up, which breaks the 15-minute recovery target for a
reason that has nothing to do with their database.

## Decision

1. **A customer's restore is admitted while readings are only late.** Late
   means a known database whose readings have not arrived: `coverage_missing`,
   `coverage_incomplete`, `observation_stale`, `final_correction_pending`,
   `final_window_pending` and `latest_window_pending`, with or without headroom.
2. **It covers** a restore into a new database (also into a recovery region) and
   the copy of a database switch.
3. **Everything else stays paused as before:** new databases, branches (a
   restore with a TTL), environment copies, restore drills and changes that
   raise cost.
4. **A restore is still refused** when recorded usage is at a monthly ceiling
   (`managed_postgres_usage_limit_reached`), and when the accounting itself is
   unsure: `identity_unknown`, `window_mismatch` or `shutdown_unconfirmed`. It is
   also refused while 3 or more deleted databases still owe readings
   (`ManagedPostgresLateUsageDeletedMax`): a deleted database leaves the database
   limit at once, so restoring and purging in a loop would otherwise add unseen
   spend without end. The plan, database limit, fleet ceilings and
   rollout gates are unchanged.

## Consequences

- During a gap an account can add restored databases that recorded usage does
  not yet show. The plan's database limit bounds the live ones and the
  deleted-database cap bounds the rest. Their usage is
  collected and counted once the provider reports it, so nothing goes unbilled,
  but a monthly ceiling can be passed before it is seen.
- A ready database that has never had a reading is `coverage_missing`, so it does
  not refuse a restore, however old it is. That is a collection fault on our
  side; `gregalectl billing postgres diagnostics` shows it.
- The grace has no time limit: a long provider outage is when recovery matters
  most. The collector's own alerts still fire.
- No schema, API or configuration change.

## Rejected alternatives

- **Also admit new databases.** They can wait, and the guard exists to stop
  spend nobody can see.
- **Raise `stale_after_seconds`.** It would relax the guard for everything and
  still refuse restores in a longer gap.

## Tests

`TestRestoreAdmissionPassesOnlyLateUsage` covers each reason for creates and
restores, and the deleted-database cap. `TestRestoreAdmissionScope` covers a restore, a switch's copy, a
branch and an environment copy.
