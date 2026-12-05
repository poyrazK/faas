# Automatically roll back a confirmed post-cutover event-loss breach

## Context

The post-cutover watch alerts on a confirmed routing loss. Operators can restore
the preceding release and use the recovery preview to backfill missed events.

## Decision

A manifest can opt into `event_loss_watch.on_breach: rollback`. Record the
choice with the release event window. Queue a request only for a fresh, caught-up
sample that exceeds its budget within that window. Preserve the alert and
receipt evidence if the watch cannot authorize automation.

Use the existing checked rollback operation. The watch window ID identifies its
request. The operation, the watch link and the readiness notification commit in
the same transaction. The worker uses the exact predecessor and verifies that
the watched release still owns the production lane. Binding, readiness and
other existing checked rollback controls still apply.

Check release command history when requesting rollback and immediately before
moving traffic. A queued, restoring or running release command in the scope
also blocks automation. At cutover the app lock fences admission of more release
tasks. A completed database switch can make a target ineligible.

Project the checked operation into release status and timeline. A verified
restore is recorded only after checked rollback completes. Recovery continues
through the operator-approved backfill workflow.

## Consequences

Alerting is the default. A newer serving release, incomplete evidence, expiry
and safety refusals leave an explained decision on the watch. A duplicate
worker attempt uses the same checked rollback operation and readiness handoff.
