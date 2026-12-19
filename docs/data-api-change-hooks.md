# React to row changes with change hooks

Change hooks run your code when data changes: every committed insert, update
and delete of a hooked table becomes a Gregale event, and any app can
subscribe to it with `event_triggers` or start a workflow from it. Delivery
uses the event router's retries, dead-letter queue and replay.

1. Add the change event table with a migration, then hook tables. Hooking
   needs a primary key:

   ```sh
   gregale data-api hooks export > migrations/sql/0006_change_hooks.sql
   ```

   ```sql
   SELECT gregale_hooks.enable('api.orders');
   SELECT gregale_hooks.enable('api.users', exclude => ARRAY['password_hash']);
   SELECT gregale_hooks.enable('api.audit_log', payload => 'keys');
   ```

2. Turn publishing on. The command prints the event source, `app.<UUID>` of
   the Data API app:

   ```sh
   gregale data-api hooks enable shop-data
   ```

3. Subscribe from any app in your account. Types are
   `<schema>.<table>.inserted|updated|deleted`, so `api.orders.*` matches every
   change of one table and `*.deleted` every deletion. To handle each row's
   changes one at a time, in commit order:

   ```yaml
   work_policies:
     - name: order-changes
       max_running_per_key: 1
       pending_updates: all
   event_triggers:
     - source: app.8c0a63d2-5a7e-4b8f-9a55-2f8a3c1d9e01
       type: api.orders.*
       work_policy: order-changes
       work_key: data.key.id
       ordered: true
   ```

An event's `data` holds the change:

```json
{"schema": "api", "table": "orders", "op": "update", "key": {"id": 7},
 "new": {"id": 7, "status": "paid"}, "old": {"id": 7, "status": "new"},
 "changed": ["status"], "sequence": 1042, "txid": 88123}
```

- **What is recorded.** The trigger records a change inside the writing
  transaction, so a rolled-back write publishes nothing. Writes through the
  Data API, your backends and migrations are all recorded. An update that
  changes no included column records nothing. `exclude` keeps columns out of
  every event; `payload => 'keys'` sends only the key and changed column
  names. Rows over 64 KiB are left out and the event says `"truncated": true`;
  read the row by its key.
- **Delivery.** At least once. The Data API publishes changes in the order
  they were recorded and retries the first one that fails before anything
  after it, so each row's changes arrive in commit order. Event IDs are
  stable: deduplicate side effects by them. Changes are published promptly
  after writes through the API; changes made elsewhere publish while the
  Data API is running, within 30 seconds.
- **While the API is parked.** A parked Data API publishes nothing, so changes
  that other apps, migrations or SQL jobs record while it is parked wait for
  the next request to wake it. To bound that wait, add a drain schedule: a
  platform cron that wakes the API and publishes what is waiting.

  ```sh
  gregale data-api hooks enable shop-data --drain-every 5m
  ```

  Intervals are minutes that divide an hour, hours that divide a day, or
  `24h`. The cron counts against your plan's cron limits (the Free plan has
  none) and each run is app time. `--drain-every off` removes it. The
  schedule is stored before hooks turn on, so a plan that refuses it leaves
  hooks as they were.
- **Status.** `gregale data-api hooks status shop-data` shows the drain
  schedule and the delivery the Data API last reported, without waking it:
  waiting changes and when the oldest was recorded, rejected changes and the
  latest code, whether publications keep failing, and when changes last
  published. The API reports while it is awake, at most once a minute.
- **Production only.** Only the app's production deployment publishes.
  Stages and preview environments copy the table and its triggers but never
  publish: their API stops relaying, and `hooks enable --scope` refuses any
  scope but production.
- **Platform requirement.** Publishing uses the Data API's workload identity.
  On a Gregale installation that does not accept runtime reports yet,
  `hooks enable` refuses and changes nothing.
- **Backlog bound.** While 100,000 changes wait to publish, because nothing
  publishes them (a stage, an installation without runtime reports) or
  publishing keeps failing, new changes are not recorded, so the table cannot
  fill your database. Changes past the bound are lost; `hooks status` warns
  from 90,000 waiting, and reports when changes were last left out. To drop
  what waits, run `SELECT gregale_hooks.discard_waiting();` with the migration
  binding. Rejected changes do not count. Installations made by an earlier CLI
  get the bound, the left-out note and `discard_waiting()` when you apply
  `gregale data-api hooks export --upgrade` in a migration; it can be applied
  more than once.
- **Backfills.** `SET LOCAL gregale_hooks.skip = 'on';` in a migration's
  transaction records nothing for it.
- **Failures.** An event the platform refuses, such as one that does not match
  a registered event schema, stays in `api.gregale_change_events` with
  `failed_at` and `failure_code` and does not hold back later events. Fix the
  cause, then run `SELECT gregale_hooks.retry_failed();` or
  `SELECT gregale_hooks.discard_failed();` with the migration binding.
  Retried events take new identifiers (`data.sequence`) and publish after
  newer changes of the same rows; each keeps its event `id` and time.
- **Isolation.** The change event table is the Data API's: the REST API
  answers 404 for it, generated types leave it out, and its row-level security
  admits only the Data API's own relay.
- **Production only.** Events carry no environment, so only the Data API's
  production deployment publishes them. A stage or preview deployment's
  runtime is refused and its recorded changes stay in the table; a cloned
  environment that copied the setting publishes nothing.
- **Turning it off.** `gregale_hooks.disable('api.orders')` stops recording a
  table. `gregale data-api hooks disable shop-data` stops publishing and
  removes the drain schedule; recorded changes wait in the table, and hooked
  tables keep recording until the backlog bound. Unhook the tables too to stop
  recording.
- **Cost.** Each hooked write adds one row insert in its transaction. Events
  count toward your account's event limits like any publication.

## Send changes to a webhook

To call a URL when data changes, without writing an app, point a table's
changes at a webhook. Hook the table and enable change hooks first (steps 1
and 2 above), then:

```sh
gregale data-api hooks subscribe shop-data api.orders update --changed status \
  --webhook https://example.com/hooks/orders
```

Name the operations after the table (`insert`, `update`, `delete`; none means
all). `--changed` limits updates to those that changed one of the columns;
inserts and deletes are not affected. The first time a URL is used, Gregale
creates a webhook on the Data API app for row changes only and prints its
signing secret once; later commands with the same URL add a rule to that
webhook (a rule for the same table replaces the old one). A webhook holds up
to 16 rules, at most 8 KiB of JSON in all; split larger filters across
webhooks.

To send only some rows, add `--where COL=VALUE` (repeatable, up to 8
columns). A change matches when every named column equals the value: the new
row for inserts and updates, the old row for deletes. A value that reads as
JSON (`5`, `true`, `null`, `"7"`) keeps its type and anything else is a
string; numbers match by value, so `5` matches `5.0`.

```sh
gregale data-api hooks subscribe shop-data api.orders update --changed status \
  --where status=paid --where region=eu --webhook https://example.com/hooks/paid
```

Check the receiver before real data changes with a test delivery. It sends a
sample change that matches the webhook's rule (the first, or `--table` and
`--op`), signed and logged like a real one and marked `"test": true`:

```sh
gregale data-api hooks test shop-data --webhook https://example.com/hooks/paid
```

```sh
gregale data-api hooks actions shop-data          # what goes where
gregale data-api hooks unsubscribe shop-data api.orders   # stop sending a table
```

Each matching change is one delivery of the `data_api.change` event, signed
([verify it](webhook-receiver-verification.md)), retried and logged like
every app webhook: `gregale webhook deliveries` shows them. The body is the
change event, so deduplicate by `id`:

```json
{"id": "6c1f…", "type": "api.orders.updated", "time": "2026-11-29T10:00:00Z",
 "data": {"schema": "api", "table": "orders", "op": "update", "key": {"id": 7},
          "new": {"id": 7, "status": "paid"}, "old": {"id": 7, "status": "new"},
          "changed": ["status"], "sequence": 1042, "txid": 88123}}
```

- **Same filters over the API.** Any webhook of the Data API app can select
  the event: `"event_filter": ["data_api.change"]` with
  `"data_change": {"rules": [{"table": "api.orders", "ops": ["update"],
  "changed": ["status"], "when": {"status": "paid"}}]}`. `POST
  /v1/apps/{slug}/webhooks/{id}/data-change-test` queues a test delivery.
  The event and the rules go together, and a
  webhook with an empty event filter (every standard event) never receives
  row changes.
- **Order and retries.** Deliveries are queued in the order changes publish;
  each is retried on its own under the webhook's retry policy, so a receiver
  can see them out of order after a failure. Use `data.sequence` to order
  one row's changes.
- **Backpressure.** If your account's webhook outbox is full, the change is
  not lost: the Data API retries it, and changes recorded after it wait,
  until receivers drain the backlog. A webhook that keeps failing fills the
  outbox, so disable or fix it.
- **Quota.** These webhooks belong to the Data API app and count toward your
  plan's webhooks.

## Related

- [Data API](data-api.md): the everyday tasks.
- [Recovery and background workflows](data-api/workflows.md#hooks-while-the-api-is-parked):
  deliver hooks while the API is parked.
- [Verify outbound Gregale webhooks](webhook-receiver-verification.md).
- [Schedule database functions on a Data API](data-api-scheduled-jobs.md).
