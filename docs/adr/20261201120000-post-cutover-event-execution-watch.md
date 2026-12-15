# Watch event handler outcomes after production cutover

## Context

The release event-loss watch checks captured routing matches. A deployment can
preserve its subscriptions and introduce handler failures. Subscription
execution health includes work from multiple releases and replay generations.

## Decision

Add the opt-in `event_execution_watch` manifest policy for a production
release that owns an explicit application subscription declaration. Opening
the release's first subscription window starts the watch. Original routing
admission links a retained execution root to that window using receipt
acceptance time. Operator routing recovery, handler replays, and backfills are
outside the sample.

The internal HTTP forwarder identifies the deployment from its verified node
target when it receives guest response headers. Once forwarding returns a
complete response, it can add that deployment to the exact original attempt.
The existing invocation transition still determines the result, including
settlement through the acknowledgment API. An application header, a selected
wake target, and a synthesized forwarding error cannot establish attribution.
Missing or uncertain evidence has its own outcome.

The watch samples bounded execution roots and attempt rows. It counts distinct
receipts with a confirmed outcome on the watched deployment and applies the
failure budget to receipts with at least one confirmed failed attempt.
Progress and the first breach's webhook enqueue commit in one transaction.
The watch's status, timeline, and receipt links report the observed outcomes.

## Consequences

A retry on a restored predecessor writes a separate attempt and preserves the
candidate's earlier result. Incomplete, truncated, or early-ended samples can
establish a breach from confirmed observations. A passing watch requires the
configured minimum and no remaining unknown or pending items in the sample.
The result freezes after the watch closes. The first breach is advisory.
