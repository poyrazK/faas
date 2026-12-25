# ADR-20261225004730: Events, broker triggers and dead letters join beta

- **Status:** proposed (owner request 2026-12-24: carry events, with schemas,
  subscriptions, triggers and replays, and dead-letter queues into beta)
- **Date:** 2026-12-24
- **Amends:** the tier of `events`, `event-schemas`, `event-subscriptions`,
  `event-triggers`, `event-replays` and `dead-letter-queues`
- **Related:** ADR-20261029093000 (event GA gate), ADR-20261023215834 (event
  plan caps), ADR-20261023115741 (capability tiers)

## Context

The six capabilities let one app react to another app, to Gregale, or to a
broker, and recover the work that failed. Beta capabilities already rely on
them: stored workflows start on events, and Issues, analytics cohorts and
customer health publish to the bus. They stayed `preview`, which keeps a
capability off for every account an operator has not allowed.

The GA gate's throughput and database failover targets were met on a GCP
stand-in (ADR-20261029093000, 2026-11-07 amendment). GA still needs that
gate's remaining items. Beta does not.

## Decision

1. **The six move to beta together**, on Hobby, Pro and Scale. No limit
   changes. Broker trigger kinds stay on Pro and Scale.
2. **The gate is `TestEventDelivery` on production.** This change adds the
   steps it lacked: a replay reaches a subscriber deployed after the event and
   does not run twice, a registered schema refuses bad publishes, and a
   dead-lettered delivery completes when it is replayed.
3. **Their pages are published:** `events`, `broker-triggers` and
   `dead-letters`. `events-operations` stays unpublished because it documents
   recoveries and capacity controls. Operator material in `events` moved to
   `docs/ops/events-operator-notes.md`. The broker trigger capability now
   links to its own page.
4. **An operator checks the stored flags after the release.** A stored
   production flag row wins over the tier's default. For each of `events`,
   `event_schemas`, `event_subscriptions`, `event_triggers`, `event_replays`
   and `dead_letter_queues` that has a row with `default: false`, the operator
   sets `default` to true. Until then other accounts do not see it.

## Evidence for broker triggers

No production journey covers broker triggers, because the suite has no broker
to consume from. The evidence is the poller tests, the Kafka test against a
real broker (`pkg/sched/poller_kafka_e2e_test.go`), and a manual production run
on 2026-11-07 that delivered three of three records each from Kafka, NATS
JetStream and Redis Streams. A journey with a broker is needed before GA.

## Not in this step

- `event-acknowledgments`, `event-delivery-controls`, `event-recoveries` and
  `failed-events-console` stay in preview, and the pages say so.
  Each now owns its `gregale event` verbs, so help and the public CLI reference
  do not offer a verb whose routes answer 404.
- `queues` and its children are ADR-20261224183000's decision, not this one. A `kind: queue` trigger needs
  them, so it is usable only where queues are released.
- The Go SDK keeps the event, trigger and dead-letter methods on
  `preview.Client`, as it does for core realtime. Moving them to `faas.Client`
  with deprecated aliases is a separate change; the Go README says so. Node and
  Python generate their default clients from the tier, so they have them now.
- Batch trigger delivery stays behind `trigger_batch_delivery`.

## Consequences

- The beta tier promises support for production-shaped use, so an
  incompatible change to these routes or commands now needs a deprecation.
- `sdk/openapi.yaml` and the generated SDKs carry the routes, because they
  include every beta capability.
