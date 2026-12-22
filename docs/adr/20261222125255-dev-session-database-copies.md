# ADR-20261222125255: Developer sessions start from a copy of a managed database

- **Status:** accepted (owner 2026-12-22)
- **Date:** 2026-12-22
- **Scope:** `cmd/gregale` (`dev --postgres-from`), apid (`/v1/dev/sessions`, `pkg/apid/previewdb`), `pkg/managedpostgres`, one migration
- **Amends:** ADR-20261102123523 (PR preview databases), ADR-20261203140817 (local Postgres logins)

## Context

`gregale dev --postgres` gives a developer environment an empty database. The
developer fills it with a release command and `--postgres-seed`. Seed data
rarely has the volume, odd rows and history of the real database, so bugs that
depend on them appear only after a deploy.

PR previews already solve this. A production database's `previews` setting
(`off`, `empty`, `copy`, `masked`) decides what a preview gets, and
`Service.EnsurePreviewDatabase` makes the copy: a Neon branch of the source's
project, or a masked copy on a native backend. The guards around those copies
(storage pool, compute hold, fleet share, no re-copy, purge without undo) all
test one thing, `Database.Preview`.

A developer database is separate: `ensureDevPostgres` creates it, finds it by
the session app's slug, and counts it in `DatabasesMax`.

## Decision

1. **Flag.** `gregale dev --postgres-from DATABASE` (or `dev.postgres_from` in
   `gregale.yaml`) implies `--postgres` and starts the session's database as a
   copy of the named one. `DATABASE_URL` and `MIGRATION_DATABASE_URL` are bound
   as today, so the release command runs pending migrations on real data.
   `--postgres-seed` still runs after the copy. `--postgres-region` is refused:
   a copy lives in its source's region. `--all` refuses the flag, as it does
   other per-app values; use each app's `dev:` block.
2. **The source database decides.** The existing `previews` setting is the
   consent, and it now covers developer sessions as well as PR previews:
   - `copy`: the session gets a full copy.
   - `masked`: the session gets a masked copy under the stored policy. Its
     bindings withhold credentials until validation passes, as for a preview.
   - `off` or `empty`: refused, with the command that changes the setting. The
     CLI never falls back to an empty database.

   The setting is never read from the repository; `dev.postgres_from` only
   names the source. The CLI help and `docs/preview-databases.md` say the
   setting covers both uses.
3. **One ownership model.** The copy is a preview database whose owner is the
   developer environment: `preview_environment_id` is the session app's ID and
   `preview_pr_number` is `0`. Every existing guard then applies unchanged.
   Its name is the session app's slug, so `dev info`, seeds and local logins
   find it as they find an empty one.
4. **Taken once.** Later syncs and later `gregale dev` runs keep the copy and
   what was written to it. A session that already has an empty database, or a
   copy of another source, is refused with `dev_postgres_source_conflict`; the
   developer runs `gregale dev --stop` and starts again. Running with plain
   `--postgres` keeps an existing copy.
5. **Waiting.** The CLI waits for the bindings before the first sync, as today
   (5 minutes). A masked copy can take longer; the CLI then stops and says to
   run the command again, instead of syncing an app without its database.
6. **Teardown.** `--stop`, lease expiry and the janitor purge the copy at
   once, with no 7-day undo. Deleting the source purges its developer copies
   first. The preview database sweep treats an undeleted session app as an open
   environment and purges copies whose session is gone.
7. **Limits.** A developer copy is outside `DatabasesMax`, like a PR preview's:
   on a plan with one database, counting it would make the feature unusable.
   An account may hold as many as its `DeveloperApps` allowance (one per
   environment), counted apart from PR previews. The fleet share
   (`ManagedPostgresPreviewFleetSharePercent`) bounds both together. An empty
   developer database still counts in `DatabasesMax`. No plan number changes.
8. **Local logins.** `gregale dev --local` may use a copy through the session's
   local login, under the rules of ADR-20261203140817. With `copy`, this puts
   real rows within reach of the developer's machine; `masked` is the answer
   where that is not acceptable, and the docs say so.
9. **Ownership.** Personal accounts only, as for developer databases and PR
   preview databases today. API sandboxes and rehearsal apps cannot use it.
10. **Gate.** A new capability `dev-database-copies` (maturity `preview`,
    parent `developer-environments`; Hobby, Pro and Scale). Teardown and the
    sweep are not gated.

## API

`DevPostgresRequest` gains `source_database_id` (`omitempty`); the CLI resolves
the name. `DevPostgresResponse` gains `source_database_id` and `copied_at`.

| Case | Answer |
|---|---|
| Setting is `off` or `empty` | `409 dev_postgres_copy_not_allowed` |
| Session database has another origin | `409 dev_postgres_source_conflict` |
| No restore window, or the backend cannot copy | the existing preview copy problem |
| Allowance or fleet share used up | the existing preview limit problem, with limit and observed value |
| Unknown database, or another account's | `404` |

A new audit event, `dev.postgres.copied`, records the source, the mode and the
session.

## Delivery

1. **Schema and service.** An expand migration replaces
   `managed_postgres_preview_fields_chk` so that `preview_pr_number` may be `0`.
   `PreviewOwner` accepts a developer owner, `EnsurePreviewDatabase` takes the
   name, and the count separates the two kinds. The sweep learns about session
   apps. Contract tests run on both stores.
2. **apid.** The request field, `ensureDevPostgres`'s copy path, teardown,
   problems, audit event and capability.
3. **CLI and docs.** The flag, manifest key, `dev setup`, `docs/gregale-dev.md`
   and `docs/preview-databases.md`.
4. **Journey.** `TestDevPostgresFrom`: a source with rows, a session that reads
   them, a write that does not reach the source, and `--stop` leaving no copy.

**Release skew.** An older apid's sweep does not know session apps and would
purge a developer copy after 10 minutes. The capability therefore stays off
until every apid runs slice 1, and is turned off before a rollback past it. A
copy lost that way costs the developer's test writes, never source data. An
older apid rejects the new request field, so it cannot answer with an empty
database.

## Consequences

- Someone who set `copy` for PR previews also allows it for developer sessions
  of the same account. That adds no reader beyond those who can already deploy
  a preview there.
- A Neon copy shares pages with its source until written, but it counts against
  the source project's branches and storage level. A long-lived session can hold
  a branch for the plan's whole lease (up to 336 h on Scale).
- Developer copies are held at 80% of the account's compute ceiling, like
  previews, so a dev session never suspends production.
- `masked` needs a native backend. A database on Neon can offer only `copy`.

## Rejected alternatives

- **A separate `dev_copies` setting.** Two switches for one question, "may
  production data leave this database for a test environment?"
- **New owner columns for developer copies.** Every guard and query that tests
  `preview_source_database_id` would need a second condition, and a missed one
  would let a dev copy count against production's storage pool.
- **Dump and restore through the CLI.** It is slow, puts production data on the
  laptop by default and bypasses the setting.
- **Sharing the source database read-only.** Most apps need to write, and
  migrations could not be tested.
- **A refresh flag now.** `--stop` and start gives a new copy. Revisit it if
  developers ask to keep the environment's other state.
