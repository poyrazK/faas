# Delete, recover and purge a PostgreSQL database

Deleting a managed PostgreSQL database can be undone for 7 days. Purge it
when you want it gone at once.

## Delete

```sh
gregale postgres delete orders
```

```text
Managed PostgreSQL database orders (ac5519b6-847b-4058-888a-406bbd1a8fc7) is scheduled for deletion.
Undo before 2026-12-16T19:51:43Z with: gregale postgres recover orders
Until then it counts toward your plan's database limit. To delete it now: gregale postgres delete orders --purge
```

- The database moves to `deleting`. Its compute stops and it refuses
  connections.
- `get` and `list` show `restorable_until`, 7 days out.
- A database that never became ready is deleted at once.
- `delete` asks you to type the database's name. Scripts pass `--yes`;
  `--json` and non-interactive mode require it.

## Detach apps first

A database with an attached app cannot be deleted:

```text
managed postgres resource conflict: the database still has bindings; delete them first
```

Remove the bindings, or delete the app together with its bindings:

```sh
gregale postgres bindings list orders
gregale postgres bindings delete BINDING_ID
gregale app delete my-api --delete-bindings
```

## Recover

```sh
gregale postgres recover orders
```

Until `restorable_until`, `recover` returns the database to `ready` with its
data and restore history. Recovering applies the same plan check as create,
so a database your current plan no longer allows cannot be recovered. The
API is `POST /v1/postgres/databases/{id}/undelete`.

## Purge

```sh
gregale postgres delete orders --purge --yes
```

Purge deletes the database and its restore history at once, even during the
7 days. It cannot be undone through Gregale. The provider keeps the deleted
data for up to 7 more days before it erases it. The API is
`DELETE /v1/postgres/databases/{id}?purge=true`.

## Until it is purged

A deleted database:
- still counts toward your plan's database limit, so purge it if you need
  the slot now;
- keeps its name, so creating another database with that name returns 409;
- uses nothing from your compute allowance or storage pool, unless it has a
  restored copy.

## A source with restored copies or branches

A database that a restore or branch was made from can be deleted while the
copy lives, because the copy is stored inside it:

- The 7 days to recover it run as usual, and its usage keeps counting.
- After that, or at once with `--purge`, it stays in `deleting` with
  `last_error_code: restore_copies_remain`. It no longer counts toward your
  database limit and can no longer be recovered.
- It is deleted for good once its copies are deleted. Until then its name
  stays taken, and its storage stays in your pool.

## If a delete fails

If a delete fails while compute is stopping, check the database with
`gregale postgres get`: its delete may already be scheduled. Retrying the
delete finishes it without extending the 7 days, and `recover` can still undo
it.

## Deleting your account

An account with databases cannot be deleted. Purge each one first:

```sh
gregale postgres list
gregale postgres delete orders --purge --yes
```
