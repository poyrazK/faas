# Watch event loss after production cutover

## Context

Release-owned event subscriptions switch at full production cutover. A canary
can pass its pre-cutover sample before an event affected by a narrower
subscription arrives. The HTTP post-release watch observes HTTP error and
latency regressions. Release-scoped event recovery starts after an operator
restores the previous release.

## Decision

A source manifest can opt into a post-cutover watch with its own loss budget and
minimum count of receipts matching the predecessor. Store the predecessor's
declared subscription rules when the release event window opens. A restored
deployment keeps its earlier observation.

The apid worker samples retained receipts in bounded pages. It takes the
exclusive side of the event acceptance fence before reading the clock and page.
Account and app ownership locks precede the fence so notification writes follow
the same lock order as release traffic changes.
This prevents a publisher still using an earlier snapshot from committing behind
the watch cursor. Each receipt is compared with the recorded predecessor's
rules and with its own immutable acceptance snapshot. Count one loss when the
old rules would have routed it and its snapshot has no matching application
subscription route. A matched route accounts for admission intent. Handler
execution has its own health evidence.

Store progress and first-breach notification in the same transaction. The webhook
uses the release event window ID as its source identity. The release status and
timeline expose counts and bounded receipt links. Recovery preview is available
when the exact predecessor has been restored and remains the subscription owner.

## Consequences

A watch without a predecessor or sufficient evidence is inconclusive. A confirmed
breach can still be reported when additional evidence is incomplete. Early
replacement stops the watch. All rollback and backfill actions remain operator
controlled.
