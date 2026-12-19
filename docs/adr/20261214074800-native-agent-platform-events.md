# ADR-20261214074800 · Platform event subscriptions for hosted agents

Proposed on 2026-12-14. Extends [platform events](20261207230000-platform-events-on-the-event-bus.md)
and [agent event subscriptions](20261213215500-agent-event-subscriptions.md).

## Decision

Allow `gregale_subscribe_event` to accept an exact platform source and type.
The agent uses its production inbox app by default. An API key may name
another app after app authorization, within the same organization and
account. Pin both app IDs and the organization. Watching the inbox app
park or wake would risk a feedback loop. Require a different app for those
events. The [usage guide](../agent-event-subscriptions.md#subscribe-to-platform-events)
lists the supported sources and limits.

## Capture and delivery

Platform events may have no other subscriber. Capture a matching receipt in
the producer transaction before `events_enqueue_fanout` can discard the row.
The earlier release acceptance fence still runs first. No HTTP invocation,
service credential, webhook relay, or historical backfill is needed. Leave
existing bus recipients and retention unchanged.

Only the platform and object storage producers qualify. Check the account,
producer app, environment, tenant absence, producer reach and current
registration. Exclude scenario test apps. Persist a bounded selection of
scalar fields on the receipt. A unique subscription and event ID pair
collapses repeated publication for a registration. A transaction rollback
removes the receipt too.

The existing apid callback worker leases up to 64 due receipts per pass
with `SKIP LOCKED`. Delay retries by 30 seconds, doubling to a maximum of
16 minutes. The database view checks ownership and revocation at capture
and claim. Before delivery the worker checks the thread, capability,
issuer and owner again. It appends the RAP message using the same key on
each attempt and confirms the receipt after a successful append. A worker
crash can cause another attempt. The inbox key deduplicates it.

Cancellation stops new matches and claims. Already claimed messages can
still arrive. The worker stops trying after 24 hours or subscription expiry.
Recent history and registration identifiers survive cancellation for
inspection and retry handling. These operational tables are excluded from
environment clones.

## Deployment

Apply the table and view migration first, then install the capture trigger
in its own transaction. Both migrations precede the apid rollout. Upgrade
all replicas before using the new tool arguments. Existing agents with a
cached toolset can reload it on restart. On an apid rollback the database
continues capturing matches until registrations expire. Restore the new
worker within the retention window to process pending receipts.
