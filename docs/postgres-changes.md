# Postgres change workers

Run a worker every time a row changes: send the email when an order ships,
sync a customer to your billing provider, rebuild a search document. Gregale
captures inserts, updates and deletes of the table columns you choose and
delivers each change to one of your worker's queues, without dual writes in
your code and without running a change-data-capture pipeline yourself.

Postgres change workers are a preview on the Hobby, Pro and Scale plans and
are released to accounts on request.

## How it works

1. A row trigger on each table you declare writes the changed row's chosen
   columns, before and after, into an outbox table in the same transaction
   as your write. A rolled-back transaction leaves no change behind.
2. Gregale reads committed changes from the outbox and enqueues each one into
   your app's queue.
3. Your worker consumes the queue like any other: pull leases, retries, dead
   letters and `queue_depth` autoscaling all apply.

## Declare it

Add a `postgres_changes` block next to the worker and the queue binding that
receives the changes:

```yaml
schema_version: 1
worker:
  scale: { min: 0, max: 3, metric: queue_depth, target: 100 }
queue_bindings:
  - name: order-changes
    queue_name: order-changes
postgres_changes:
  database: shop               # a managed database
  queue_name: order-changes    # one of queue_bindings
  poll_interval: 5s
  feeds:
    - name: orders
      table: public.orders
      columns: [id, status, total_cents]
      operations: [insert, update, delete]
```

| Field | Meaning |
|---|---|
| `database` | A managed database of your account, by name or ID. |
| `connection_url_env` | Instead of `database`: the local environment variable holding the owner URL of a database you run. |
| `queue_name` | The queue binding that receives the changes. |
| `poll_interval` | How often Gregale reads the outbox, 1s to 10m (default 5s). |
| `feeds` | Up to 20 tables. |
| `feeds[].name` | Lowercase name; events are typed `database.<name>.<operation>`. |
| `feeds[].table` | The table; an unqualified name is in the `public` schema. |
| `feeds[].columns` | The only columns an event carries. The primary key must be listed. |
| `feeds[].operations` | Any of `insert`, `update`, `delete` (default all three). |

Postgres Changes is app-wide. Source deployments, including production
GitHub pushes and project source deployments, save the desired capture
settings with the candidate release. Gregale applies those settings after the
release takes all production traffic. The release publishes its shared queue
bindings with capture. A self-managed change that needs owner setup keeps its
previous queue until the new installation activates. Rolling back restores the
previous capture and queue declaration. An unchanged self-managed installation can
resume with its retained relay login. If the installed feeds differ or the
login is unavailable, run the owner install to finish the rollback.
Scheduled, failed, and preview deployments leave capture in place. A
`--no-triggers` deployment retains the last production release's capture
settings, including a pending change after its release is cleared. Removing a
feed from the production manifest removes its trigger after rollout. Removing
the whole block retires capture previously declared by a production
deployment. An explicit `gregale commit pause` also survives a rollback. Gregale removes managed database triggers and pauses self-managed
delivery. Use the current CLI with the database owner connection to remove
self-managed triggers. An active production manifest can take ownership of
capture originally installed by hand. Capture uses UTC for
timestamps with a time zone. Reapplying capture normalizes numeric and
timestamp primary-key ordering keys on pending outbox rows while preserving
their event IDs and payloads. Changes that move a primary key keep the
same ordering group for the lifetime of that row. A new row can reuse its old
primary key with an independent ordering group. Reapply the installation to
enable indexed ordering groups and portable ordering aliases on an existing
customer outbox. Reinstall also repairs the ordering index after an import that bypassed capture triggers.

### Managed databases

With `database`, Gregale installs the outbox and the triggers itself, as the
database's schema owner, and connects with a login of its own that can only
read the outbox and mark changes delivered. Gregale activates a changed queue
and connection together after the installation succeeds. The previous destination
keeps its connection if the customer transaction rolls back. If customer capture
commits and activation fails, the relay waits for matching capture markers.
Retry the same declaration to complete activation. A failed first install keeps
its source ID inactive so a retry can recover a customer-side binding.

### A database you run

With `connection_url_env`, installation runs on your machine after the release
takes production traffic. Set the variable to an owner connection URL.
Project deploy receipts carry this step for each affected workload. If you
deploy without waiting, the variable is missing, or capture setup needs a
retry, use the receipt’s resume command after rollout. You can also install
capture directly:

```bash
export ORDERS_DATABASE_URL='postgres://owner:…@db.example.com/shop?sslmode=verify-full'
gregale postgres-changes install --connection-url-env ORDERS_DATABASE_URL
```

The current installer stamps outbox rows with their capture ID. The relay
keeps rows from a superseded, never-activated install in the outbox with
`capture_superseded` and continues delivering later rows for the same key.
Reapply capture with the current CLI to add stamping to an existing
self-managed outbox. Rows written before stamping retain their existing
delivery behavior.

The install creates the outbox, the triggers and a login named
`gregale_changes_<id>` with a random password. Only that login's URL is sent
to Gregale; the owner URL never leaves your machine. The login can read the
outbox, update its delivery columns and delete delivered rows, and nothing
else. Gregale connects with verified TLS to your database's host name, which
must resolve to public addresses and present a publicly trusted certificate.
A changed declaration stages changes as `pending_install`. A redeploy with
matching settings reuses a working installation. The existing capture and
queue keep running while PostgreSQL has the previous configuration. The CLI
serializes installs and uninstalls on the database, commits the new capture
and its marker together, and then activates the matching queue and relay login
in Gregale. Delivery waits during any gap between the database commit and
activation. A connected feed keeps its working relay login on reinstall. If
activation fails after PostgreSQL commits, rerun `gregale postgres-changes
install` with the current CLI.

## Consume the changes

Each queue message is a CloudEvents envelope:

```json
{
  "id": "6f1c…",
  "source": "gregale.commit.<source id>",
  "type": "database.orders.update",
  "data": {
    "feed": "orders",
    "table": "public.orders",
    "operation": "update",
    "key": { "id": 42 },
    "before": { "id": 42, "status": "pending", "total_cents": 1200 },
    "after":  { "id": 42, "status": "shipped", "total_cents": 1200 }
  }
}
```

Inserts have `before: null`, deletes `after: null`. An update that changes
none of the listed columns sends nothing. If a listed column is later dropped
from the table, events carry `missing_columns` and your writes keep working;
deploy again with the column removed.

```js
import { consumeQueue } from '@gregale/sdk-node/queues/runtime';

consumeQueue({ app: 'orders-worker', queue: 'order-changes', concurrency: 4 }, async (message) => {
  const change = message.payload.data;
  if (change.operation === 'update' && change.after.status === 'shipped') {
    await sendShippedEmail(change.key.id);
  }
});
```

This import path needs an SDK newer than 0.1.15; in 0.1.15 and earlier, import
from `@gregale/sdk-node/preview/queues/runtime`.

## Guarantees

- **At least once.** Make handlers idempotent; the envelope `id` is the same
  on every redelivery.
- **Committed changes only.** A rolled-back transaction emits nothing.
- **No ordering guarantee** across rows or retries. Use the key and a version
  or `updated_at` column when order matters.
- **No backfill.** Capture starts when the feed is installed. `TRUNCATE` is
  not captured.
- If the queue binding is missing or the queue is full, changes wait in the
  outbox and are delivered once the worker can take them.

## Cost and latency

Each write to a tracked table adds one outbox row in the same transaction;
delivered rows are deleted after 7 days. Gregale reads the outbox every
`poll_interval`. A managed database that scales to zero suspends after 5
idle minutes, so a `poll_interval` under 5 minutes keeps it running; choose
`5m` or more if a few minutes of delivery latency is fine.

## Operate

```bash
gregale postgres-changes status --app orders-worker    # relay health and backlog
gregale dlq orders-worker                               # changes your handler failed
gregale postgres-changes uninstall --app orders-worker  # stop and remove capture
```

If the app has no enabled consumer for the queue, `status` includes a
`delivery_issue` with the code `queue_consumer_missing`. Changes are still
captured and wait in your database. Add the consumer and deploy; Gregale then
delivers the waiting changes.

After uninstalling, apply the capture configuration again to reinstall and
reconnect the relay. If you run the database, complete the local installation
with its owner URL. Use `gregale commit resume` to resume installed capture
after a pause.

One database feeds one app: a second app cannot capture changes from a
database that already feeds another.
