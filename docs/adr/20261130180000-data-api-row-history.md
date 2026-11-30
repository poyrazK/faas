# ADR-20261130180000: Data API row history

- Status: Accepted
- Date: 2026-11-30
- Related: ADR-20261022121642 (change hooks), ADR-20261129170000
  (embeddings: private-schema triggers), ADR-20261130160000 (scheduled
  jobs: the cron identity)

## Context

Support and compliance work needs "who changed this order, and what was it
before?". Change hooks publish changes as events, but nothing keeps them, and
customers end up writing audit triggers by hand, usually without access
control on the audit table.

## Decision

Owner decisions (2026-11-30, all recommended):

1. **One shared history table.** `gregale_history.entries` keys entries by
   table and primary key (`row_key` jsonb), so any table shape works with one
   migration pattern and schema changes to the source need nothing.
2. **Changed columns only.** An insert records the new row, a delete the old
   row, an update the old and new values of changed columns. An update that
   changes nothing recorded writes no entry.
3. **Whoever can read the row reads its history.** RLS on the entries calls
   `gregale_history.visible()`, which runs as the caller and checks the source
   row under the source table's own policies. A deleted row's history is
   readable only by server keys and scheduled jobs.
4. **Scope:** retention (`--keep`), the actor of each change, a CLI viewer and
   journey steps.

Details:

- `gregale data-api history add SCHEMA.TABLE [--exclude COLS] [--keep 90d]`
  writes a migration: the shared objects (`history.sql`, every statement can
  run again), the table's `tracked` row (primary key columns, excluded
  columns, retention), an `AFTER INSERT OR UPDATE OR DELETE` row trigger and
  `history_<table>(row_key jsonb, max_entries, before_id)` returning `SETOF
  <schema>.history_entry`, newest first, at most 200 a call.
- The private schema `gregale_history` is never exposed. The RPC is `SECURITY
  INVOKER` (the API exposes only invoker functions), so the entries' RLS
  applies to API callers and to any other database role alike. The trigger
  function is `SECURITY DEFINER` in the private schema, like the embedding
  queue's, so writers need no grant on the entries.
- **Never recorded:** `--exclude` columns, and vector and tsvector columns
  (derived and large). Entries over 64 KiB keep the changed column names
  without values (`truncated`).
- **Actor:** from the request's JWT claims: `sub`, `gregale_access` (user,
  anonymous, server, cron), `gregale_cron_job`, and `gregale_request_id`,
  which the runtime now adds to every request's and job's claims (a client
  value is replaced). Changes outside the API record `sql` and the session
  user.
- **Retention without a cron.** With `--keep`, about one write in a hundred
  deletes up to 500 expired entries of that table. This costs no cron slot,
  works on every plan and stays bounded; a table nobody writes keeps its
  old entries. (Chosen over a scheduled job, which would need an exposed
  prune function and a cron slot.)
- `row_exists()` is a definer helper so `visible()` can tell a deleted row
  from one the caller's policies hide; it reveals only whether a key exists.
- **CLI viewer:** `gregale data-api history show NAME SCHEMA.TABLE COL=VALUE`
  calls the RPC through the MCP data tools read route as their subject and
  prints a timeline (updates as `col: old -> new`).

## Consequences

- Each tracked write adds one insert in the same transaction.
- No runtime route, apid or schema change on the platform; the runtime
  adds one claim.
- Batch 8's guidance that job functions may be `SECURITY DEFINER` was wrong
  (the API never exposes them); docs and ADR-20261130160000 now say to give
  jobs a policy on `gregale_access = 'cron'`.
