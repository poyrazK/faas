# ADR-20261205152258 · Shared upstream base images

- **Status:** accepted (owner decisions, 2026-12-05: curated list; lazy matching on any digest seen in the last ~90 days; only the customer's layers count; dark behind a platform flag)
- **Date:** 2026-12-05
- **Amends:** spec §4.6 (two-drive rootfs) and ADR-147 (full-rootfs fallback): an image built on an indexed upstream base takes the two-drive path instead of the full-rootfs fallback.
- **Builds on:** ADR-1500 (`deployments.runtime_base` selects drive0), ADR-435/595 (base producers and registry rootfs records), ADR-20261026181418 (generation-addressed runtime bases).

## Context

The two-drive path stores only the layers above a Gregale runner base. An
image built `FROM node:22-alpine` or `FROM python:3.12-slim` does not start
with a runner base, so ADR-147 stores it as one self-contained ext4 with all
its layers. That has two costs:

- The whole image counts toward the plan's image size. The Node Alpine base is
  about 130–160 MB unpacked, so on Free (256 MB) a Node image has about 100 MB
  left for the app, and Free needs the explicit full-rootfs override at all.
- Every deployment re-extracts, scans and replicates the same base bytes.

On production (2026-12-05, both compute nodes) only 6 distinct full-rootfs
images were cached, so the disk saving is small today. The plan-limit and
deploy-time gains are the reason to do this.

## Decision

### 1. A curated catalog

`api.UpstreamBaseCatalog` lists the bases: `node:22-alpine`,
`node:24-alpine`, `node:26-alpine` (also `node:lts-alpine`), `node:24-slim`,
`node:26-slim` (also `node:lts-slim`), `python:3.12-slim`, `python:3.13-slim`,
`python:3.14-slim`, `oven/bun:1-alpine`, `eclipse-temurin:21-jre`,
`eclipse-temurin:25-jre`, `debian:bookworm-slim`, `debian:trixie-slim` and
`mcr.microsoft.com/dotnet/aspnet:10.0`, linux/amd64 only (Amendment 1). Adding an image is a code change. A
base never comes from customer input.

### 2. A rolling digest index

Tags move every few weeks; an image matches only the digest it was built
on. imaged resolves every catalog tag every 6 hours and writes one object per
linux/amd64 manifest under `base/index/upstream/<name>/<digest>.json`: the
reference (`repository@digest`), its DiffIDs, and when it was first and last
seen. A digest stays matchable for 90 days after a tag last pointed at it.
Every node polls; the objects are keyed by digest, so concurrent writers only
race on `last_seen`. The poll runs only while the flag's kill switch is on,
and a deployment refreshes a stale index (older than 6 hours) before matching.

The index is a hint. Staging re-resolves the digest it names and builds the
base through the verified-base path, and the registry rootfs record must
still prove the customer image's chain extends the base producer's chain
(`checkRegistryRootfsBase`).

### 3. Matching and conversion

When a registry image does not sit on the app's runtime base
(`oci.ErrLayersNotAboveBase`), the account is released, the deployment did
not ask for full-rootfs explicitly, and the image has a resolved chain,
imaged looks for the indexed entry with the longest chain that is a prefix of
the image's DiffIDs. On a match it:

1. records the base as the deployment's `runtime_base`:
   `upstream-<catalog name>-<first 24 hex of the manifest digest>`;
2. stages the base (or reuses another node's publication) under
   `base/upstream-<name>-<hex>-amd64.ext4`, with guest-init and the boot
   layout like every base, through `EnsureBaseExt4` serialized with runtime
   bases;
3. converts only the layers above it, the same `app-layer` record and
   `rootfs.BuildInput` an image on a runner base gets, with the upstream
   producer as its base evidence.

Any failure clears `runtime_base` and falls back to the full-rootfs path,
unchanged. A layer over an upstream base is not recorded for layer reuse,
whose key assumes the app's own base.

### 4. Booting

schedd's `deploymentBaseKey` boots a container app's recorded
`runtime_base`, now either a shared runner base or an upstream base. Forks
use the same rule (they used the app runtime's base). vmmd needs no allow-list
change: a base key with no configured generation is read directly, and its
key names one immutable digest.

`EnsureAssignedBases` stages assigned upstream bases from their producer's
source reference, and only warns on failure: one customer image's base must
not keep imaged from serving every other app.

### 5. Plan limit

Only the converted layers count toward `AppLayerMaxMB`, as for an image on a
runner base. The shared base is the platform's.

### 6. Scans and provenance

The base is scanned at staging like every base. vmmd still refuses a base
whose scan sidecar is missing or incomplete, but admits an upstream base's
findings, including a failed scan: they belong to the image the customer
chose, which boots unrefused as a full rootfs today, and the per-deploy scan
reports them. The platform provenance policy (signatures from images.yml)
does not apply to an upstream base, as it does not to a full rootfs.

### 7. Garbage collection

imaged's GC tick removes a staged upstream base (ext4, sidecars and scan)
when no deployment that is not failed or cancelled records it and its
producer is older than 7 days, and removes index entries past the 90-day
window. Live and superseded deployments keep their base, so rollbacks and
restores still find it. Collection holds the lock that staging takes, keeps a
base whose producer is not recorded yet, and reads the deployments again
before deleting; an index entry it cannot read for a storage error is kept.

### 8. Rollout

Platform flag `upstream_shared_bases` (imaged, plan and org attributes),
off. Migration `20261205182316100` widens `deployments_runtime_base_check`
to accept `upstream-…` ids. Before enabling it for an account, a metal run
must boot an image `FROM node:22-alpine` over the staged base and wake it
from a snapshot (done: `TestUpstreamSharedBaseMetal`).

Enable the flag only once imaged, schedd and every compute node's vmmd run
the release that carries this ADR: an earlier schedd refuses an `upstream-…`
`runtime_base`, and an earlier vmmd refuses an upstream base with fixable
CRITICAL findings, with no full-rootfs fallback at boot.

## Consequences

- An image on a listed base deploys on Free without the full-rootfs override
  when its own layers fit in 256 MB.
- Deploys of such images skip extracting and scanning the base.
- An image built on a digest older than 90 days, or seen before the first
  poll, still takes the full-rootfs path until it is rebuilt.
- A customer's image now shares drive0 with other accounts' images on the same
  digest. The base is read-only and built by imaged from a verified public
  digest, as runner bases are.

## Not done

- Auto-promoting any layer prefix several apps share (owner chose the
  curated list).
- arm64.
- Sidecar images on upstream bases still take the full-rootfs sidecar path.
- Layer reuse for images on upstream bases.

## Amendment 1 (2026-12-06): a wider catalog, moved aliases, demand log

Measured on production (owner account, 2026-12-06): an app's drive1 is
32–45 MB on a shared base against 151–209 MB as a full rootfs, warm deploys
take 19–29 s against 34–44 s, and snapshot size and restore time do not
change.

- **Catalog.** The owner added `node26-alpine`, `node24-slim`, `node26-slim`,
  `python314-slim` and `bun1-alpine`. The Debian slim images save the most
  per app; Bun is a supported runtime on Free. Java (`temurin21-jre`,
  `temurin25-jre`): the full JRE is what pushes a JVM image past a plan's
  app-layer cap today (the Spring Boot guide works around it with `jlink`);
  over a shared JRE only the jar is the app's layer. `debian12-slim` and
  `debian13-slim` are the usual final stage of jlink, Go and Rust builds.
  .NET (`dotnet10-aspnet`, the only supported LTS) is the first base from a
  registry other than Docker Hub (MCR); it carries no Docker Hub mirror.
  Plain `alpine`, distroless and `golang` stay out: the first two are too
  small to matter and Go's final stage does not keep its builder image.
  The Spring Boot guide keeps its `jlink` image until the flag is released to
  every plan; with the flag off the full JRE still does not fit.
- **Moving aliases.** `lts-alpine` pointed at Node 26 while it was listed
  under `node24-alpine`, so Node 26 bytes were stored under a node24 name. An
  alias now belongs to the entry named for the version it points at. An index
  object records every catalog tag seen pointing at its digest (`tags`), and
  matching uses a digest only while one of those tags is still polled by its
  entry. A moved alias's old digests stop matching at once instead of winning
  the name tie for 90 days, while a digest a version tag also pointed at
  stays matchable. Such entries stay valid for restaging: a deployment that
  recorded the base boots from the base producer, and when that row is lost
  the index fallback still finds the reference.
- **Demand log.** Production does not record which public base an image was
  built on, so the catalog was chosen by guess. imaged now logs
  `upstream base match` for every direct image that could take an upstream
  base (not above the app's own base, no full-rootfs override), whether or
  not the flag releases its account: the matched entry, or the image's bottom
  DiffID when nothing matched, and how many index entries were loaded
  (`index_entries`; 0 means the index aged out, not missing demand) and
  matchable (`matchable_entries`). Accounts the flag does not release match
  only against an already cached index (`index_loaded` false: cache cold,
  warming in the background), so the log adds no storage read to their
  deployments. One caller per process reads the index from storage, outside
  the cache lock and detached from its own cancellation, and concurrent
  callers share its result; a read that began before a refresh is neither
  joined by later callers nor cached.
- **Pull budget.** 16 tags on every node every 6 hours would be 32 manifest
  GETs per node per poll, and Docker Hub counts each as an anonymous pull
  (about 10 an hour per IP; production imaged has no Docker Hub mirror, and
  customers' public pulls share the budget). imaged now asks each tag's
  digest with one manifest HEAD (`oci.TagDigestResolver`), which Docker Hub
  does not count. Index objects record the tag manifest they came from
  (`source_digest`), so a tag that still points at an indexed manifest,
  whichever node wrote it and across restarts, only moves that object's
  `last_seen`; only a moved tag is resolved. Objects written before this
  field are resolved once more.

## Amendment 2 (2026-12-08): local OCI images

Verified on production after amendment 1 (owner account): registry images on
the new bases kept a 32 MB drive1 and cold booted in 367–622 ms, but the same
Bun image uploaded with `--image-archive` became a 147 MB full rootfs that
cold booted in 1692 ms. Local OCI images (uploads through `--local-image`,
`--image-archive` and Compose `--local-images`, and every image builderd
builds from a Dockerfile or source) are converted by a separate path
(`buildLocalOCIAppLayer`) that only knew runner bases. In the 30 days to
2026-12-08 that path carried 120 Dockerfile and 357 source deployments as
full root filesystems.

- An unsigned local OCI image for a container app with no runtime, no runner
  base and no full-rootfs override is matched against the index by its
  config's DiffIDs, under the same flag and with the same demand log (now
  with the deployment `kind`). On a match imaged records `runtime_base`,
  stages the base alongside the layer build and builds drive1 from the
  layers above it only. As on the registry path, only the base (staging) or
  the split falls back: `runtime_base` is cleared and the full rootfs built;
  a failed build fails the deploy. The layer is reused under a key that
  names the upstream base it was split over. Later staging of the
  deployment's base (scan, snapshot) stages the upstream base, not a runner
  runtime of that name.
- Signed builder exports bind their base when the export is signed and keep
  the full rootfs. Production published no signed source rootfs in that
  window; supporting them needs the publication to name the upstream base
  producer.
