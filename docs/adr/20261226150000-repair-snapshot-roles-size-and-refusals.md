# ADR-20261226150000: Repair snapshots carry roles, can leave tables out, and applies report refusals

- Status: proposed
- Date: 2026-12-26
- Extends: [selective data repair](20261016-selective-data-repair.md) and [apply resolution](2026101703-repair-apply-resolution.md)

## Problem

Use of the internal capability found three failures:

- The rehearsal dump names database roles in row-level security policies and
  per-role settings, but `pg_dump` never creates them. The restore stopped at
  `role "app_user" does not exist`, so no database with such a policy could be
  rehearsed, even when the policy was on an unrelated table.
- The dump holds the whole database and stops at 64 MiB. One unrelated event
  table blocked every repair, and the error did not name the limit.
- Every failed hosted apply was reported as `repair_outcome_unknown`, also when
  the source was unreachable before anything was sent, the plan had expired, or
  the source refused it because a row had changed.

## Decision

1. The exporter reads the names of the roles the dump needs (policies, settings
   for this database, user mappings) and puts statements that create the missing
   ones before the dump. They get no login, password, membership or privilege.
   The snapshot digest covers them. Installed guests need no change.
2. The operator can leave tables out with `--snapshot-exclude-tables`. The table
   itself is absent from the rehearsal, not empty: a check, trigger or view that
   uses it then fails instead of passing on no rows. The exporter refuses a table
   that is enrolled, partitioned or inherited, is not an ordinary table, or has a
   foreign key to or from a table that stays, because a repair could cascade
   through that key or violate it.
3. The 64 MiB limit stays. The sandbox holds the dump and the restored database
   in 512 MB of memory. The error now names the limit and the option.
4. The first hosted apply reads the source before it claims the operation. An
   unreachable source leaves it approved, and an expired plan fails it, also when
   the source can no longer be read. When the
   source refuses the correction, the response carries that reason
   (`repair_conflict` or `repair_check_failed`). The phase is still
   `outcome_unknown` until the source records the closure, as before: a response
   alone does not release write authority. A later attempt reports
   `repair_outcome_unknown`, because an earlier one may still be running.

## Consequences

- An excluded table is not covered by the rehearsal. The live apply still runs
  every check against the complete database before it commits.
- The source role needs read access to `pg_policy`, `pg_db_role_setting` and
  `pg_user_mappings`, which PostgreSQL grants to everyone.
- A database above the limit without tables to leave out still cannot be
  rehearsed.
