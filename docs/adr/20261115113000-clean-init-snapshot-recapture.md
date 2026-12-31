# ADR-20261115113000: Recapture a missing init snapshot from a clean boot

- Status: Accepted (owner decisions 2026-11-15: destroy at park and
  recapture cleanly in the background; without headroom, retry later and
  cold-boot meanwhile, never capture request state)
- Date: 2026-11-15
- Amends: ADR-20261106214916 (snapshot refresh after a release),
  ADR-20261114153000 (primed init snapshots), ADR-055/071 (snapshot tiers)

## Context

A deployment's init snapshot is meant to be the app just after readiness,
and since ADR-20261114153000 just after priming. The deploy prime and the
release refresher capture it that way.

When a wake finds no usable init snapshot on its node, it cold-boots. That
happens after a snapshot is evicted from the node cache, on a node that never
held the snapshot, or after a release whose refresh did not run. The instance
then serves requests, and at idle park `captureInitOrReuse` finds nothing to
reuse and captures it. That snapshot holds whatever the requests left in
memory: in-memory sessions, caches, per-user data and `/tmp`, which lives in
memory. Every later wake on that node restores that state, in every instance,
until the next deploy. It is the same leak the warm tier was made opt-in for
(ADR-20261110180000), except that nobody opted in.

## Decision

1. **Park.** When a park of a request-mode instance would capture a new init
   snapshot because none on its node can be reused, schedd destroys the
   instance instead, transitions it to STOPPED (kind
   `park_clean_recapture`, reason `init_snapshot_missing`) and queues a clean
   recapture for the app's deployment on that node. These parks keep their
   capture:
   - profiled parks (the ADR-824 checkpoint handshake);
   - frozen-function parks;
   - sealed-grant ("measured") runtimes, which never reuse a capture;
   - instances without a deployment.
2. **Recapture.** The snapshot refresher drains the queue through its
   release-refresh boot path. The recapture is admitted like a prime (RAM and
   CPU, never a serving slot), boots in mode `refresh`, is primed, captured
   and parked. It is never routed or billed, and it runs one at a time, only
   while the node's tenant residency stays under
   `SnapshotRefreshMaxResidencyPercent`. The request is dropped when:
   - a snapshot appeared meanwhile;
   - the deployment is no longer live;
   - the app is no longer eligible (inactive, not request mode, held,
     quarantined).
3. **No headroom.** A request that cannot run is retried every 30 s;
   meanwhile wakes on that node cold-boot (ADR-005: snapshots are cache). A
   failed boot is retried after 1, 5 and 15 minutes
   (`SnapshotCleanRecaptureMaxAttempts`), then dropped; the app's next park
   queues it again. Request state is never captured.
4. **Switch.** Runtime config `snapshot_clean_recapture` is `on` (default) or
   `off`. `off` restores the old capture at park, and turning it off clears
   the queue. The queue is in memory: a schedd restart loses it, and the
   next park requeues.
5. **Metric.** `schedd_init_snapshot_clean_recapture_total{outcome}` counts
   `queued`, `refreshed`, `deferred`, `failed` and `dropped`.

## Consequences

- Restored state is always the app's startup state. A request-path cache or
  session can no longer come back from an earlier request.
- Until the recapture lands, wakes on that node cold-boot. That covers one
  park plus a boot and capture, usually under a minute with headroom, longer
  without. The previous behavior restored the dirty snapshot sooner.
- One extra boot per missing snapshot per node, unbilled, inside the
  refresher's headroom rule.
- The warm tier (opt-in) is unchanged: it still captures after traffic, by
  the customer's choice.
- Release skew: the change is schedd-only. vmmd only needs `PrimeInstance`
  (ADR-20261114153000) for the recapture to be primed; an older vmmd yields
  an unprimed but still clean capture.

## Amendment 2026-11-30: a customer-parked app is recaptured

A park through the app-level endpoint (`gregale park`) flips the app to
`evicted_cold` before schedd tears its instances down, and that teardown is
what queues the recapture when the node holds no init snapshot. Decision 2
dropped the request for any app that was not `active`, so it dropped every
recapture a customer park queued. On 2026-11-30 an app parked after each wake
queued 7 recaptures on bhs-2 and all 7 were dropped; every wake cold-booted
(3–13 s) until the next deploy captured a snapshot.

- The recapture now also runs for an `evicted_cold` app whose park was the
  customer's own: not a preview (its park may be preparing a deliberate cold
  start), a deployment without a liveness, lifecycle, admin or security park,
  and an account that is not suspended, held, capped or over its plan. Every
  other ineligible app is dropped as before.
- The recapture's boot is tracked as a prime boot, so the reaper's park of
  the parked app leaves it to capture and park itself, as it does a deploy's
  prime.
- The release refresher is unchanged: it still skips apps that are not
  `active`.

## Amendment 2026-12-22: the capture releases the app lock

A refresh booted without the app lock but took it back for its capture, and
the capture includes the upload to shared storage. A wake takes the same lock,
so a request that arrived during a recapture waited for the upload. On
2026-12-21 a capture on bhs-3 used its whole 65 s budget and the request got
`202 wake_in_progress` after 30 s. A failed recapture is retried, so the stall
repeated.

- The capture of a refresh instance (a clean recapture or a release refresh)
  now runs without the app lock. A wake during it cold-boots a second
  instance. Invariant 1 holds: a refresh never takes a serving slot. Its
  memory stays reserved until the capture ends (invariant 2).
- After the capture the lock is taken again and the instance must still be
  `snapshotting`. If a deletion or the watchdog retired it, the capture is not
  published.
- Deploy primes and ordinary parks still capture under the lock.

## Amendment 2026-12-29: a hook that keeps rejecting restores holds the recapture

An app's `after_restore` hook (ADR-348) can reject every restore. On
2026-12-29 one production app, whose database had been deleted, answered 503
to each hook call. Every visit cost three VM starts: the rejected restore, the
cold boot that served the request, and a clean recapture whose snapshot the
next restore was rejected with. At one visit every
15 minutes that was 96 rejected restores and 96 useless snapshots a day.

- schedd counts, per deployment, the restores in a row that ended in
  `after_restore_failed` (ADR-349). Restores that overlap count once, so a
  burst during a short fault is one rejection. The first `RestoreHookFreeRecaptures` (2)
  are recaptured at once, as before. After that the recapture waits
  15 minutes, doubling with each further rejection up to 6 hours. The park
  still destroys the used instance and never captures it. A warm capture
  (ADR-070) waits out the same hold.
- Meanwhile the app cold-boots, as it already did after each rejection
  (ADR-005), without the failed restore first.
- The hold ends when a restore succeeds, or when the deployment boots with
  other configuration than the rejected restores had (a changed variable,
  secret or project config, inherited ones included). That releases its
  queued recaptures on every node. A new deployment starts without one. It is in
  memory, so a schedd restart forgets it.
- The queue is keyed by deployment as well as app and node, so in a traffic
  split a held deployment does not displace the other one's recapture.
- A cold boot until the held recapture lands is the app's doing, so it
  reports `snapshot_grace` and stays out of the platform wake SLO, as the rejected
  restores did.
- The metric gains the outcome `held`: a park that queued a recapture behind
  a hold. Customers keep seeing `after_restore_failed` on the wake timeline
  of each rejected restore (ADR-350).
