# ADR-20261215074800 · Hosted agent worker pools

Proposed 2026-12-15. Extends ADR-20261214153100 and ADR-20261214201500.

## Context

A hosted thread can submit work and wait for its results. Keeping enough
threads polling requires a second scheduler outside the hosted runtime.

## Decision

Use [bounded pools](../agent-worker-pools.md) over production pull queues.
A separate, operator-configured `worker-` inbox on the same app selects
the deployed handler. The pool accepts no executable, arbitrary prompt or
external destination. Only the original controller thread and issuer can
change it. Generated threads are reserved for one job and cannot manage
pools. Recheck the owner, issuer, endpoint, binding and callback revocation
during dispatch.

Each apid periodically claims due pool checks with `SKIP LOCKED`. The
account lock, pool row and queue binding serialize decisions with other
replicas, controller changes and ordinary claims. A native lease, its
thread-bound claim receipt, input grants and a durable wake-up commit
together. The worker reads its preassigned claim and settles through the
ordinary tools. The wake-up has a stable inbox key. A live attempt requires
a matching native lease, generation and receipt fingerprint.

## Consequences

Idle pools hold no workers. Each admission spends one attempt even when
delivery fails. Startup counts against visibility. Stop admitting at the
concurrency cap, attempt budget or deadline. Pausing or deleting a pool
leaves existing leases to finish or expire. A queue may also have native
consumers. Workers must handle at-least-once processing. Billing controls
and result visibility remain with the existing platform and queue tools.

Pool configuration, change receipts and worker assignments are operational
state excluded from environment cloning. Queue receipt retention bounds
attempt history. Clean up pools after expiry plus the replay window.

## Rollout

Apply the additive migration before upgrading apid. Upgrade all replicas
before enabling a worker inbox so every replica recognizes reserved worker
threads. To roll back, stop new assignments, let existing leases drain and
roll back apid while leaving the additive schema in place.
