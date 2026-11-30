# ADR-20261129210000: No-code change hook actions on app webhooks

- Status: Accepted
- Date: 2026-11-29
- Related: ADR-20261022121642 (Data API change hooks), ADR-076 and ADR-224
  (app webhooks), ADR-20261101093517 (webhook outbox caps), ADR-929
  (app producer events)

## Context

Change hooks publish every committed insert, update and delete of a hooked
table as an event from the Data API app's source. Acting on one still takes
code: another app with an `event_triggers` subscription, or a workflow. The
most common action is "call this URL when an order's status changes" (Slack,
Zapier, a CRM, a backend), and writing an app for it is the step customers
skip.

App webhooks already deliver platform events to URLs with signing, retry
policies, json or CloudEvents envelopes, delivery logs, replay and outbox
caps.

## Decision

Owner decisions (2026-11-29, all recommended):

1. **Engine: app webhooks.** Row changes become a selectable event,
   `data_api.change`, on the Data API app's own webhooks. Nothing new
   delivers, signs or retries.
2. **Actions: webhook only.** No email, Slack or workflow actions in this
   step; a webhook URL reaches all of them.
3. **Filtering: table, operation and changed columns.** A webhook that
   selects `data_api.change` carries `data_change` rules,
   `{"rules":[{"table":"api.orders","ops":["update"],"changed":["status"]}]}`:
   up to 16 rules (`AppWebhookDataChangeRulesMax`), each naming a
   `SCHEMA.TABLE`, optional operations (`insert`, `update`, `delete`; omitted
   is all) and optional changed columns (up to 32,
   `AppWebhookDataChangeColumnsMax`) that limit updates to those changing one
   of them. A change is delivered when any rule matches.

Details:

- `app_webhooks.data_change_filter jsonb` holds the rules. Two CHECKs (added
  `NOT VALID`) keep the event and the rules together, and an empty event
  filter never includes `data_api.change`, like `app.health.changed`. The
  API refuses one without the other; a PATCH whose event filter drops the
  event clears the rules.
- The change events route enqueues deliveries after each change publishes
  (or republishes as a duplicate). The change event's ID is the delivery's
  `source_event_id`, so an enqueue is idempotent per webhook. If any
  matching delivery cannot be recorded (the account's webhook outbox is
  full, or the store fails), the event's result is retryable: the runtime
  retries it before anything recorded after it, the event republishes as a
  duplicate and only missing deliveries are added. A retry for a delivery
  already recorded needs no outbox room.
- The delivery's payload is the change event: `id`, `type`
  (`SCHEMA.TABLE.inserted|updated|deleted`), `time` and `data` as change
  hooks publish it. Receivers deduplicate by `id`.
- CLI: `gregale data-api hooks subscribe NAME SCHEMA.TABLE [OPS...] --webhook URL
  [--changed COLS]` adds the rule to the app's webhook for the URL (a rule
  for the same table is replaced) or creates a webhook for row changes only
  and shows its signing secret once; `hooks unsubscribe NAME SCHEMA.TABLE
  [--webhook URL]` removes it, deleting a webhook that received nothing
  else; `hooks actions NAME` lists them. A webhook that receives every
  standard event (empty filter) is refused rather than narrowed silently.

## Consequences

- Deliveries need change hooks on: the table hooked in SQL and
  `data-api hooks enable`. Only production publishes, so only production
  changes are delivered.
- A full webhook outbox holds the app's change publication (and its event
  subscribers) until receivers drain it, instead of losing changes. The
  backlog bound of change hooks still applies.
- Webhooks belong to the Data API app, so its plan's webhook quota counts
  them.
- `data_api.change` joins the closed app webhook vocabulary, so an app's own
  outbox deliveries cannot use the name.
