# ADR-20261129192000 Event subscriptions follow production releases

## Status

Accepted. Amends ADR-20261101030512 for top-level source deployment manifests.

## Context

The previous activation worker deferred removals until the deployment went
live. Upload still enabled new subscriptions and could change the retry
policy, schema selection, or work binding of a subscription used by the
serving release. Rolling back also left the newer subscription set active.

## Decision

Store the complete declaration in the deployment's durable subscription intent
when accepting a production source upload. Apply it in the transaction that
establishes the sole 100% serving release. A dark upload retains its declaration
for later promotion. A release with no manifest or one submitted with
`--no-triggers` does not own a subscription set. A manifest that declares
an empty set owns an empty set. A named staging deployment leaves these
app-scoped production subscriptions alone.

Restore the target's retained set on rollback. Match subscriptions by app,
source, type, and filter to retain their identities and delivery controls.
Read existing ID-only intents for compatibility. A rollback to a deployment
without a retained intent leaves the enabled set as it was.

Expose the proposed set in the offline deploy plan. Compare it to active
subscriptions in the authenticated dry run by source and event type.

For an opt-in manual promotion with an event loss budget, evaluate the stored
declaration and enabled subscriptions within the existing traffic transaction.
The app lock serializes subscription inserts and the subscription row locks
serialize changes to the enabled set and its matchers through cutover. Record
the checked configurations and bounded retained-event evidence in the promotion
receipt and audit event.

An opted-in single-app source release stores its canary event loss policy
with the subscription intent. The final stage checks the rolling acceptance
window under the same locks as manual promotion. A failed or inconclusive
decision commits rollout hold evidence without changing traffic. A passing
decision is recorded with the terminal advance. The stored policy also
applies to manual cutover, and explicit acceptance bounds add a second
check. A first canary without a predecessor checks the policy before its
direct activation at 100%.

An opt-in cumulative observation starts with the first live canary stage.
Outbox acceptance queues receipt IDs for that observation in the same
transaction as publication. Bounded samples atomically replace the pending
IDs with aggregate evidence. A missing unchecked receipt or a change to
active matchers makes the observation stale. Closing the canary removes its
pending queue and the terminal decision retains the report.

An account-scoped transaction lock fences receipt acceptance against starting
the observation and the final catch-up check. The final traffic transaction
requires a caught-up observation, the minimum sample, and a loss count within
budget. The queue records exact accepted IDs so a concurrent transaction
cannot skip evidence by committing with an earlier outbox ID.

A cumulative policy can set a hold timeout. The first blocked final attempt
records the deadline and the sole serving sibling in the observation. The
Safe Deploy worker rechecks the final gate after expiry, even when another
rollout check is holding progression. The recheck and exact-target recovery
share the traffic locks and require a fresh worker lease. A passing recheck
clears the hold and normal progression owns promotion. A blocked recheck can
restore only the recorded predecessor, with its evidence in the rollback
decision and deployment audit.

## Consequences

Earlier apid versions only claim prepared ID-only intents. New declarations
use the staged status and activate with production traffic. Event acceptance
continues to capture the active routing set at publish time.
