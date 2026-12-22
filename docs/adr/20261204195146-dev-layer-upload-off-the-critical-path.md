# ADR 20261204195146 · A developer environment does not wait for its app layer upload

- **Status:** proposed (owner decisions 2026-12-04: scope, placement, failure handling; 2026-12-05: build developer apps on the owner's node)
- **Date:** 2026-12-04
- **Amends:** ADR-005 (cold boot always works) for developer environments only, for the time a layer upload is in flight
- **Related:** ADR-20261122200000 (a developer environment goes live from its prime), ADR-063 (the shared store is authoritative), ADR-20261115213230 (snapshot drives as deltas against their app layer), ADR-038 (signed layers), ADR-20261122132055 §2 (node-first cache entries)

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

1. **Build on the owner's node.** A developer deployment's build prefers
   the app's owner node (`apps.node_id`) for the builders' existing
   affinity grace, in place of the cache affinity other builds use, while
   the setting is on (builderd follows it too; off, nothing changes). The
   owner schedd primes the app and verifies its layer (ADR-038) from its
   own node's storage, so a layer that exists only on another node could
   not be verified there.
2. **Hand off before the upload, on the owner's node only.** When the
   layer was made on the app's owner node, imaged installs it in that
   node's cache as a local-only entry (the node-first write of
   ADR-20261122132055 §2, which the cache never evicts), signs it (ADR-038;
   the signature is small and is still written to the shared store
   synchronously), records the deployment's layer as *pending on* the node
   (`deployment_layer_uploads`), hands the deployment off, and uploads the
   layer in the background. When the shared store accepts it, imaged
   deletes the pending row. A layer made on another node (the owner's
   builders were busy past the grace) is uploaded synchronously, as today.
3. **Boot where the layer is, else wait.** While a deployment's layer is
   pending, schedd places every boot of it (the prime, wakes, restores,
   scale-out) on the pending node. If that node has no room, or the app's
   owner has moved to another node, the boot waits for the upload (at most
   `DevLayerUploadWait`, 20 s, because it holds the app's lock and the
   gateway queues a wake for 30 s; past that it is refused with a retryable
   503) and then places normally. Best-effort boots (warm-pool fills,
   snapshot refreshes, app tasks) are pinned the same way but never wait;
   they are skipped or retried. Restores are pinned too,
   so a snapshot captured while the upload runs needs no gate: until the
   upload completes it restores only where its layer is, and after it
   anywhere.
4. **Failure: retry, then rebuild on the next sync.** imaged retries a
   failed upload with backoff (2 s up to 5 min, as node-first sandbox
   captures do), and on start it resumes the uploads pending on its node.
   If the layer is lost (its cache entry is gone, the upload gave up after
   `DevLayerUploadGiveUp`, or the node is gone), the row becomes `lost`;
   wakes are refused with `layer_lost`, a problem that tells the developer
   to sync again, and the developer's next sync builds a new deployment. No
   automatic rebuild is added.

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
- schedd gains a placement constraint keyed on one row per pending
  deployment; imaged gains a background uploader with restart recovery,
  reusing the node cache's local-only entries; builderd prefers the owner's
  node for developer builds. Release order: data (the table), then
  builderd, schedd and imaged, then the setting.

## Rollout

1. Expand migration: `deployment_layer_uploads` (one row per deployment
   whose layer is pending on a node or lost; no row means the shared store
   has it). A separate table keeps the hot `deployments` row and its scans
   unchanged.
2. schedd honours a pending layer (placement pin, wait, `layer_lost`)
   and builderd prefers the owner's node, before any writer exists, so a
   later imaged never meets a schedd that ignores it.
3. imaged writes the pending mark and uploads in the background, behind
   `dev_layer_upload_async_enabled`.
4. Metal test: a developer deployment hands off before its upload, boots on
   the build node, a wake while that node is full waits for the upload,
   and a restart resumes the upload.
5. Enable on prod, remeasure the Next.js first sync against 56.4 s.

## Alternatives considered

- **Every deployment uploads in the background.** Saves 3–33 s on every
  deploy, but production traffic may land on any node as soon as it is
  live, and ADR-005 is load-bearing there. Rejected.
- **Gate snapshot capture while the upload runs.** The first draft of this
  record parked without a capture while a layer was pending. Pinning
  restores as well as cold boots makes the gate unnecessary.
- **Verify the layer on the build node.** The owner schedd verifies every
  layer it primes; moving verification to the build node's schedd would
  split ADR-038's single gate. Building on the owner's node keeps it whole.
- **Always pin to the build node.** Simpler, but a full build node would
  make a developer wait for capacity instead of booting elsewhere a few
  seconds later. Rejected for "pin, else wait".
- **Rebuild automatically when a layer is lost.** Fully automatic, but adds
  a rebuild path through imaged and builderd for a rare case that the
  developer's next sync already covers. Rejected.
- **Smaller uploads (block deltas between layers).** Each layer is a fresh
  mkfs, so a dependency change likely moves blocks throughout the image;
  not pursued without a measurement.

## Amendment 1 (2026-12-22): app tasks run on the schedd that owns the app

§1 relies on the owner's schedd verifying a pending layer. App tasks did not
follow it: the control plane's schedd has no owner node, so it claimed any
app's task and verified the layer from the shared store, which did not have it
yet. On 2026-12-22, 7 of 14 developer deploys with a release command failed
with `release_infrastructure` this way; compute nodes' own schedds failed none.

A schedd now claims app tasks only for the apps it owns (`Engine.ClaimNodeID`,
the scope wakes and primes already use), and refuses one whose owner changed
after the claim. A schedd that is not on the pending node waits for the upload,
also when it has no owner node.
