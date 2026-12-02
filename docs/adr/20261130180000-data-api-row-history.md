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

## Amendment 1 (2026-11-30): restore from history

Owner decisions: restore one entry and a row as of an entry; run as the
caller under RLS; refuse on conflict unless forced; dry runs, undoing a
whole request or job run, an MCP tool behind approval, and a journey step.

- **SQL, as the caller.** `gregale_history.restore_entry` (invoker) reads
  the entry under the entries' RLS (so a user cannot restore a row they
  cannot read, nor a deleted row's history), computes the target and writes
  it with the caller's grants and policies. An update or delete that RLS
  hides affects no row and is reported as refused by row-level security,
  never silently skipped.
- **Undo one entry:** update → its old values for the columns it changed;
  delete → insert the old row (`OVERRIDING SYSTEM VALUE`, so identity keys
  come back); insert → delete. **As of an entry:** walk back from the row
  now through every later entry; any gap (truncated entry, update with no
  row) fails rather than guessing. Excluded and generated columns are never
  written.
- **Conflicts:** current values of the entry's columns must still equal
  what it wrote (for a delete: the row must still be gone). Otherwise the
  step lists conflicts and the whole call rolls back unless `force`.
- **Dry runs and all-or-nothing** use one subtransaction: steps apply in
  order (newest first for a request), then a dry run or a refusal raises a
  private SQLSTATE that rolls them back; the steps are still returned. So a
  dry run also proves the caller may write the rows.
- **API:** `<schema>.history_restore(entry_id, as_of, force, dry_run)` and
  `<schema>.history_undo_request(request_id | job, force, dry_run)`, both
  `@gregale:rpc` invoker functions returning JSON; `job` picks the request
  id of the job's latest visible entry, since the platform's cron run list
  does not know the runtime's request ids. At most 1000 entries per call.
- **Audit:** a restore is recorded like any change, with the caller as actor
  and `restored_from` (set through a transaction-local setting the trigger
  reads) naming the entry; `history show` prints `#id` and `restoring #n`.
- **CLI:** `gregale data-api history restore NAME (ENTRY | --request ID |
  --job JOB) [--as-of] [--force] [--yes]`, a dry run unless `--yes`, through
  the MCP data tools write route as their subject (a human key needs no
  approval; MCP must not be read-only). **MCP:**
  `gregale_restore_data_history` (operate toolset) calls the same functions
  through the write route, so a person approves each call.
