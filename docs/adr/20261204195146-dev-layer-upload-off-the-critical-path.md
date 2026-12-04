# ADR 20261204195146 · A developer environment does not wait for its app layer upload

- **Status:** proposed (owner decisions 2026-12-04: scope, placement, failure handling)
- **Date:** 2026-12-04
- **Amends:** ADR-005 (cold boot always works) for developer environments only, for the time a layer upload is in flight
- **Related:** ADR-20261122200000 (a developer environment goes live from its prime), ADR-063 (the shared store is authoritative), ADR-20261115213230 (snapshot drives as deltas against their app layer), ADR-038 (signed layers)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

With `dev_prime_serves_enabled` on (ADR-20261122200000), a fresh Next.js
watch environment's first sync on prod took 56.4 s (2026-12-04, deployment
`5965d5ef`): sync 0.7 s, build 45.6 s, boot 6 s. Of the build, imaged spent
21.8 s turning the built image into the app layer, and **11.7 s of that was
uploading the layer to the shared store** (`publish_ms`). Over the three
days before, `publish_ms` was 3–15 s per deploy and up to 33 s, with a floor
of about 3–4 s even for a 29 MB layer.

The upload is synchronous because `LocalCacheBackend.Put` hands the blob to
the parent store first and installs the node's cache entry only after the
parent accepted it. A deployment is handed off only once its layer is in the
shared store, so any node can cold boot it (ADR-005, ADR-063).

A developer environment does not need that on its first boot. Its prime
cold boots right after the handoff, and the layer is already on disk on the
node that built it. The developer waits on an upload that only a later
cold boot on another node would use.

## Decision

For the deployments `state.DeveloperPrimeEligible` accepts (a developer
environment's own request or service deployment; not environment branches,
branch seeds, rehearsal members, PR previews or production), behind the hot
runtime setting `dev_layer_upload_async_enabled` (default off):

1. **Hand off before the upload.** imaged installs the layer in its node's
   cache, signs it (ADR-038; the signature is small and is still written
   synchronously), records the deployment's layer as *pending on* its node,
   hands the deployment off, and uploads the layer in the background. When
   the parent accepts it, imaged clears the pending mark. The node cache
   does not evict a layer that is pending.
2. **Boot where the layer is, else wait.** While a deployment's layer is
   pending, schedd places every cold boot of it (the prime, wakes,
   scale-out) on the pending node. If that node has no room, the cold boot
   waits for the upload and then places normally. It is never slower than
   today.
3. **No snapshot of a pending layer.** A snapshot drive is a delta against
   its app layer (ADR-20261115213230), so a snapshot taken before the layer
   is in the shared store would not restore on another node. While a
   deployment's layer is pending, schedd parks its instances without a
   capture, and clean recapture skips it. With uploads measured in seconds
   and the first idle park minutes away, this window is normally closed
   before it matters.
4. **Failure: retry, then rebuild on the next sync.** imaged retries a
   failed upload with backoff, and on start it resumes the uploads pending
   on its own node from the local cache. If the layer is lost (the cache
   entry is gone, or the node is gone), the deployment can cold boot
   nowhere. It is marked `layer_lost`; wakes are refused with a problem that
   tells the developer to sync again, and the developer's next sync builds a
   new deployment. No automatic rebuild is added.

Production deployments, PR previews and environment branches keep the
synchronous upload: their traffic may land on any node from the moment they
are live.

## Consequences

- A developer environment's first sync and every full rebuild lose the
  layer upload from the critical path: 11.7 s of 56.4 s in the measured
  Next.js case, more on slow store days.
- For the length of an upload, a developer environment is cold-bootable on
  one node. This narrows ADR-005 for developer environments only, as
  ADR-20261122200000 already narrowed snapshot availability for them. A
  developer environment has one user and at most a few instances, and a
  lost layer costs a re-sync, not data.
- Invariant 3 (an app always has a live snapshot or a cold-bootable rootfs)
  holds while the pending node is up; a lost layer breaks it for that
  developer environment until the next sync, and the refusal says so.
- schedd gains a placement constraint and a capture gate keyed on one
  deployment column, imaged gains a background uploader with restart
  recovery, and the node cache gains a pin. Release order: data (the
  column), then imaged and schedd, then the setting.

## Rollout

1. Expand migration: `deployments.layer_pending_node_id` (nullable,
   references `compute_nodes`) and the `layer_lost` reason.
2. schedd honours a pending layer (placement and capture gate) before any
   writer exists, so a later imaged never meets a schedd that ignores it.
3. imaged writes the pending mark and uploads in the background, behind
   `dev_layer_upload_async_enabled`.
4. Metal test: a developer deployment hands off before its upload, boots on
   the build node, a second node's cold boot waits for the upload, and a
   park during the upload captures nothing.
5. Enable on prod, remeasure the Next.js first sync against 56.4 s.

## Alternatives considered

- **Every deployment uploads in the background.** Saves 3–33 s on every
  deploy, but production traffic may land on any node as soon as it is
  live, and ADR-005 is load-bearing there. Rejected.
- **Always pin to the build node.** Simpler, but a full build node would
  make a developer wait for capacity instead of booting elsewhere a few
  seconds later. Rejected for "pin, else wait".
- **Rebuild automatically when a layer is lost.** Fully automatic, but adds
  a rebuild path through imaged and builderd for a rare case that the
  developer's next sync already covers. Rejected.
- **Smaller uploads (block deltas between layers).** Each layer is a fresh
  mkfs, so a dependency change likely moves blocks throughout the image;
  not pursued without a measurement.
