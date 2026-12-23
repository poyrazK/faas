# Row history and restore with a Data API

Keep a record of who changed which columns of a row, and when: for support
("what was this order's address before?") and audits. Add it per table:

```sh
gregale data-api history add api.orders
gregale data-api history add api.users --exclude password_hash --keep 365d
gregale data-api deploy shop-data
```

From then on every insert, update and delete is recorded in the same
transaction. Read a row's history, newest first:

```ts
const { data } = await db.rpc('history_orders', { row_key: { id: 42 }, max_entries: 20 })
// [{ op: 'update', changed: ['status'], old_values: { status: 'paid' }, new_values: { status: 'shipped' },
//    actor_access: 'user', actor_sub: 'user_123', request_id: '…', changed_at: '…' }, …]
```

```sh
gregale data-api history show shop-data api.orders id=42
```

- **What is kept.** Inserts keep the new row, deletes the old row, updates
  only the columns that changed (old and new values). Vector and tsvector
  columns and `--exclude` columns are never recorded; an update that changes
  only those writes nothing. An entry over 64 KiB keeps the changed column
  names without values.
- **Who.** Each entry names the actor: a user's `sub`, a server key
  (`server`), a scheduled job (`cron` and the job's name), or `sql` with the
  database user for changes made outside the API, plus the API request id to
  find in the logs.
- **Who can read it.** Whoever can read the row now, under its own
  policies, can read its history; nobody else, through the API or SQL. A
  deleted row's history is readable only by server keys and scheduled jobs.
  `max_entries` (up to 200) and `before_id` page through long histories.
- **Retention.** `--keep 90d` deletes entries older than 90 days as the table
  is written (a batch now and then); without it entries are kept. Rerun
  `history add` to change `--exclude` or `--keep`.
- `history show` reads through the [MCP data tools](data-api-reference.md#agent-access-through-mcp)
  as their subject, so turn them on first
  (`gregale data-api configure shop-data --mcp on --mcp-read-only`).
  The table needs a primary key.

## Restore from history

Undo a bad change from a row's history. Each entry in `history show` has a
`#number`:

```sh
gregale data-api history restore shop-data 42            # dry run: shows the change
gregale data-api history restore shop-data 42 --yes      # undo entry 42
gregale data-api history restore shop-data 42 --as-of --yes   # the whole row as it was right after 42
gregale data-api history restore shop-data --job cleanup --yes   # undo the job's latest run
gregale data-api history restore shop-data --request 4f0c… --yes # undo one request
```

```ts
await db.rpc('history_restore', { entry_id: 42, dry_run: true })
await db.rpc('history_undo_request', { job: 'cleanup' })
// { applied: true, refused: false, steps: [{ entry_id, table, row_key, action: 'insert', before, after, conflicts: [] }] }
```

- **What it puts back.** Undoing an update writes the old values of the
  columns it changed; undoing a delete inserts the row again; undoing an
  insert deletes the row. `--as-of` rebuilds the whole row from every later
  entry, and fails when retention or a 64 KiB entry left a gap. Excluded and
  generated columns are never written, so a re-inserted row has its
  excluded columns empty (or their defaults).
- **Conflicts.** When a later change touched the same columns (or a deleted
  row exists again), the restore is refused and nothing changes; `--force`
  overwrites. Undoing a request or job run applies its changes newest first
  in one transaction: all of them or none.
- **Who may restore.** It runs as the caller, so it needs the same rights
  the change itself would: policies decide which rows it may update, insert
  or delete, and the caller must be able to read the entry (a deleted row's
  entries: server keys and jobs). The CLI runs through the MCP data tools as
  their subject, with writes on (`--mcp on` without `--mcp-read-only`);
  agents use `gregale_restore_data_history`, which asks a person first when
  the agent's approvals cover undo or production changes. A dry run applies
  the change and rolls it back, so it needs the same writes and approval.
- **It is a change too.** A restore is recorded like any other change, with
  its actor and `restored_from` naming the entry it put back, so it can be
  undone the same way.

## Related

- [Data API](data-api.md): the everyday tasks.
- [React to row changes with change hooks](data-api-change-hooks.md).
- [Authorizing a Data API](data-api/authorization.md).
- [Agent access through MCP](data-api-reference.md#agent-access-through-mcp).
