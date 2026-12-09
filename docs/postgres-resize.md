# Change a PostgreSQL database's compute class

Resize moves a database to a different compute class, for example from
`development` to `burstable` when it needs more headroom. Resizing is in
beta.

## Compute classes

| Class | Plans |
|---|---|
| `development` | Hobby, Pro, Scale |
| `burstable` | Pro, Scale |
| `production` | Scale |

`gregale postgres capabilities` lists the classes your plan and region
include.

## Resize

```sh
REQUEST_ID=$(uuidgen | tr A-Z a-z)
gregale postgres resize orders --class burstable --request-id "$REQUEST_ID"
gregale postgres resize status orders "$REQUEST_ID"
```

```json
{
  "database_id": "956b241e-3b54-43f6-85ac-9df805807c52",
  "from_class": "development",
  "target_class": "burstable",
  "state": "pending",
  "connection_interruption_expected": true
}
```

- The request ID is a lowercase UUID that you choose. Keep it: repeating the
  request with the same ID returns the same resize's progress instead of
  starting another, so a retry after a timeout is safe.
- Clients may be disconnected during the change. They reconnect with the
  same credentials, so make sure your app retries a failed connection.
- Region, version, storage and the restore window stay as they are.

## When a resize fails

- A confirmed rejection reports `failed` and a `last_error_code`. The
  database keeps its original class, and you can send a corrected request
  with a new ID, or delete the database.
- An outcome Gregale cannot confirm yet stays `pending` until it can.
- A resize sent right after a branch or restored copy of the database was
  deleted can be refused with a conflict. Wait a minute and retry with a new
  request ID.

## Plan changes

A plan downgrade waits until your databases fit the new plan: the refusal
lists the databases to move to a class the new plan includes. Resize them,
then downgrade.

If the plan drops without that check, for example when a subscription ends,
a database in a class the plan no longer includes is suspended with
`plan_excess: service_class`. Resize it to an included class and it resumes
within minutes.

## API

Resizing needs the `postgres:manage` scope.
