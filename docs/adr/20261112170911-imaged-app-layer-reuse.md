# ADR-20261112170911 · imaged reuses an app layer whose inputs are unchanged

- **Status:** Accepted (2026-11-12, owner: "Go on then").
- **Date:** 2026-11-12
- **Amends:** the per-deploy scan reuse in `pkg/imaged/scan_reuse.go`
  (#5794), whose lookup gains the deployment a layer was copied from.
  ADR-038 (every layer is signed and verified at cold boot), ADR-075 (an
  enforce-mode deployment carries its own scan) and
  ADR-20261028102540 (scan reuse by scanner identity) are unchanged.
- **Switch:** imaged `FAAS_IMAGED_LAYER_REUSE`, default off.
- **Amended:** 2026-11-16, amendment 1 (the key is computed before the
  image's layers are read).

## Context

Production, the seven days to 2026-11-12 (`deployments.stage_state` and
imaged's "image preparation timing" log):

- **A build-cache hit still pays for the conversion.** 105 of 268
  successful source deploys (39%) were build-cache hits. Their p50 was 82 s:
  image build 46 s, security scan 12 s, snapshot preparation 20 s, source
  download 6 s. builderd skips the builder VM on a hit and hands imaged the
  cached OCI image. imaged then converts that image as if it were new: it
  unpacks the layers, runs syft, writes a new ext4 with `mkfs.ext4 -d`,
  hashes it and uploads it. On rc.339 (64 deploys after 11:00Z) imaged's
  layer phase was 27 s at the median and 38 s at p90, and its scan phase was
  17 s and 34 s.
- **The scan reuse by artifact digest almost never fires.** It hit 4 times in
  1,840 per-deploy scans. `mkfs.ext4` writes a random filesystem UUID, a
  random directory hash seed and the current time, so the same inputs never
  produce the same bytes, and the digest the reuse keys on always differs.
- **The inputs determine the layer.** `rootfs.Builder.Build` writes the OCI
  image's layers above the base (or above a shared runner base), guest-init
  as `/sbin/init`, the app manifest imaged computes (`/etc/faas/app.json`)
  and a passwd table. The plan sets the filesystem size and the passwd uid
  bound. Nothing else enters the file.

## Decision

1. **Layer input key.** For an eligible deployment (item 4), imaged computes
   a SHA-256 over, length-prefixed: a format version, the account ID, the OCI
   manifest digest of the built image, the shared runner base (its runtime,
   diff IDs and why the layer keeps more than `/app`, when one applies), the
   final app manifest as JSON, the digest of the guest-init binary and the
   plan. It computes the key after the manifest and the shared-runtime split
   are final, immediately before the layer build.
2. **Index.** imaged keeps one small JSON record per key on its node, under
   the artifact cache directory (`<cache>/layer-reuse`, or `layer-reuse`
   beside the apps root on a node without a cache). A record names the
   deployment that built the layer, its storage key, the artifact digest and
   size, the content bytes, the filesystem size, the SBOM key and the
   guest-init and runner digests. imaged writes a record after each fresh
   build of an eligible deployment. The index is a cache: losing it costs one
   build. A second file per artifact digest names the deployment whose scan
   covers those bytes (item 5).
3. **Reuse.** On a matching record, imaged publishes the recorded layer's
   bytes under the new deployment's key through the same path a fresh build
   uses. It streams them from the node's local copy (the artifact cache file
   or the local backend's file), hashes them while storage takes them, and
   signs the new key over that digest. The digest must equal the record's,
   or the reuse fails. The SBOM is copied to the new deployment's SBOM key.
   Every other step runs as before: the build digest pin, the runtime profile,
   the runner base, the rootfs stamp, replication and companion layers. If
   the source is no longer local, the digest differs or any step fails,
   imaged drops the record and builds the layer as today.
4. **Eligible deployments.** Source-build container deployments
   (`buildLocalOCIAppLayer`) without a signed source binding, and not sandbox
   templates. Functions, registry images, signed source builds and companion
   layers build as today.
5. **Scan.** A reused layer has its source's bytes, so its scan may reuse the
   source deployment's result under the existing rule: a complete scan of the
   same artifact digest, by the scanner and database of this node's last real
   scan, never for an enforce-mode app. The lookup, which covered the app's 20
   most recent deployments, also takes the deployment the digest file names,
   when that deployment belongs to the same account. imaged remembers the
   digest it computed while publishing, so the scan does not hash the layer
   again.
6. `imaged_app_layer_reuse_total{outcome}` counts hits, misses and fallbacks.

## Security

- **Tenancy.** The key and the scan lookup are bound to the account. A layer,
  its SBOM and its scan result never move between accounts.
- **Integrity.** The new key is published and signed exactly as a fresh build
  publishes and signs, over a digest computed from the bytes storage
  received. That digest must match the record. vmmd's signature verification
  at cold boot is unchanged.
- **Scope of the key.** It covers every input `Build` writes. A new image,
  manifest field, guest-init binary or plan changes the key, so the layer is
  rebuilt.
- **Evidence.** A reused scan is labelled with the deployment it came from
  (`reused_from`), as today. Enforce-mode apps scan every deployment.
- **Index trust.** The index lives in imaged's own cache directory, which
  already holds the artifacts it describes. A record only names bytes to
  republish. Their digest is checked before the new key is signed, so a
  wrong record costs a rebuild and cannot change what is signed.

## Consequences

- **Expected time saved on a build-cache hit:**
  - The layer phase drops from about 27 s to the work before the key (OCI
    digest, config, manifest) plus one local copy, hash and upload of the
    layer. That is a few seconds; the deploy-time histogram will show the
    actual figure.
  - When the scan reuse applies, the scan phase drops from about 17 s to
    staging.
- **A reused layer shares its source's filesystem UUID.** No guest mounts by
  UUID; drive1 is attached by position, and two app layers never share a VM.
- **The SBOM of a reused layer is the source's SBOM**, which describes the
  same files.
- **A record can outlive its source.** The source deployment's artifact can be
  collected, or evicted from the node's cache, while its record remains. The
  next reuse then fails over to a build and drops the record.
- **The index is per node.** A deploy handled by another node's imaged builds
  as today.
- **Not covered:**
  - Functions, registry images and signed source builds.
  - Sharing the index between nodes.
  - The scanner identity probe (ADR-20261028102540) as the reuse
    identity. Today a scan is reused only within an hour of a real scan on
    the node.

## Amendment 1 (2026-11-16): key before the layers are read

**Context.** Production, the 24 hours to 2026-11-16, both compute nodes:

- **Reuse fires.** 49 of 57 build-cache hits reused their layer.
- **A reuse is barely faster.** imaged's layer phase was still 26 s at the median on a reused layer, against 25–27 s for all deployments:
  - Republishing took 11.6 s at the median. Every reused layer was a 2 GiB ext4.
  - The other ~15 s ran before the key was computed. imaged extracted every layer blob of the image to temporary files, decompressed and hashed each layer against the config's diff IDs, and, for a shared runner base, decompressed the layers above the base again to split them.
  - A reused layer uses none of that: its bytes are the recorded layer's.

**Decision.** Decision item 1 changes. imaged computes the key from inputs it knows before it reads the image's layers:

1. **Image.** The OCI manifest digest. It is read and checked with the index, the manifest and the config, each against its descriptor. These are small reads; the tar passes seek over the layer blobs.
2. **Shared runner split.** The split's inputs replace its result:
   - the runtime;
   - the runner base's layer diff IDs;
   - the app's start command;
   - the app manifest *before* the split.

   With the image, these determine everything the split produces: which layers the app layer keeps, why it keeps more than `/app` (the split's reason), and the start command and `PATH` it writes into the manifest.
3. **The imaged build** (`wire.Version`). The split and the `/app` filter are code. A new imaged builds each layer once before it reuses again. Under v1, a change to the filter could have reused a layer the new code would build differently.
4. **Unchanged inputs.** The account, the guest-init digest and the plan stay in the key.

**How a deploy proceeds:**

- **Hit:** imaged republishes the recorded layer before reading any layer blob.
- **Miss, or a failed republish:** imaged extracts and verifies the layers, splits them and builds the layer, exactly as before, then records it under the key.
- **Key version:** the key format becomes `app-layer-reuse/v2`, so v1 records never match. The index prunes them like any other old record.

**Integrity.**

- **Why skipping the layer checks is safe.** A reuse no longer verifies the new archive's layer blobs. It does not use them: the manifest digest names each layer blob by digest, and the recorded layer was built from blobs that matched those digests.
- **What is still checked.** The manifest and config are verified as before. Republish still checks the bytes it copies against the record and signs the new key over them. A build still verifies every layer. *Amended 2026-12-22:* a build on a runner base checks the base's own layers by blob digest only, because the base's manifest and config pair that digest with the DiffID. It verifies every other layer in full, and only those count toward the uncompressed size limit.

**Expected effect.** A reused layer's phase drops from about 26 s to the republish (about 12 s), so a build-cache hit saves about 14 s.

## Amendment 2 (2026-11-17): runtime settings patch the embedded manifest

**Context.** A Kroki deployment on 2026-11-17 (CLI v0.1.18-rc.347) changed only runtime settings between revisions v8 and v9; the image digest was the same, and both converted the image again. The v2 key hashed the whole app manifest, but most manifest fields (ports, environment, health checks, hooks, release and gateway settings) only change the one file a build writes from it, `/etc/faas/app.json`.

**Decision.**

1. **Key.** The key covers the manifest's *layer content* fields: the entrypoint, working directory, user, execution mode and the `PATH` and `VIRTUAL_ENV` environment entries (the shared runner split reads the entrypoint and rewrites those three). Every other field is runtime-only. `TestLayerManifestFieldsAreClassified` fails when an `AppManifest` field is in neither list, so a new field cannot leave the key unnoticed. The key format becomes `app-layer-reuse/v3`.
2. **Record.** A record carries the input manifest (before the split) and the final manifest (embedded in the layer). A record without them is never used.
3. **Same input manifest:** republish, as before.
4. **Different runtime settings:** imaged replays the split's recorded rewrites on the new manifest and `rootfs.RepublishWithManifest` publishes a copy of the recorded layer with the new `/etc/faas/app.json`. Like the base guest-init patch, it uses debugfs at a pinned time (no mount, no root), and it refuses unless:
   - the copy's digest matches the record;
   - the embedded manifest is byte-for-byte the recorded final manifest;
   - afterwards the file holds exactly the new bytes, with the old owner and mode, and the image passes `e2fsck -fn`.

   A refusal builds the layer and keeps the record; any other failure drops it.

**Integrity.** The patched layer is published and signed like a build, over the digest of the bytes storage received. Its digest is new, so it has no scan source and is scanned. Its SBOM is the source's: the files it describes are unchanged.

**Metric.** `imaged_app_layer_reuse_total{outcome="patched"}`.

**Not covered here.** Registry images: see amendment 3.

## Amendment 3 (2026-11-17): unsigned registry images and companions

**Context.** Registry images, including every companion, converted on every deployment, even for a digest converted minutes before on the same node.

**Decision.** Unsigned registry conversions use the same index:

- **Eligible:** no publisher verification for the workload, the app does not require signed images, and the image resolved to a digest. A verified conversion publishes per-layer consumption evidence that a reuse does not produce, so it always converts.
- **App image (two-drive path).** The key adds `kind:registry-app`, the resolved image digest, the runtime base's layer diff IDs (the above-base split depends on them) and the manifest under the amendment 2 rules. It is computed after the image is resolved and before any layer blob is pulled. A hit (or a manifest patch) is stamped, replicated and scanned like a build. Only two-drive builds are recorded; an explicit full-rootfs deployment never looks up the index.
- **Companions.** The key adds `kind:companion:<name>`, the companion's digest and its whole workload contract (command, ports and the other settings built into its layer), so any contract change converts. A hit republishes; companions are never patched.
- **Kind separates layers.** The same digest makes a different layer as a source build, a registry app image or a companion, so the kinds never share records.

**Integrity.** As before: the republished bytes are checked against the record, published and signed like a build; the secret scan and the deploy scan run on the published layer.

## Amendment 4 (2026-12-29): a retry publishes the layer it already signed

**Context.** signd signs a storage key once (ADR-20261109170000). An image preparation can be retried after its layer was signed: on 2026-12-24 (bhs-3) and 2026-12-29 (bhs-2), another node had changed the runner base while the layer was being built. The base staging was only joined after the signature, so the retry found this deployment's own record, treated it as a mismatch and built the layer again. `mkfs.ext4` never writes the same bytes twice, signd refused the new digest, and the deployment failed for good.

**Decision.**

1. **The base settles before the signature.** `rootfs.BuildInput.BeforeSign` runs after the layer is published and before it is signed. The source-build path joins its base staging there. A stale runner base, or an upstream base that cannot be staged, now leaves the key unsigned, so the retry or the full-rootfs fallback signs it as a first build. A reused or patched layer waits the same way.
2. **A retry resumes its own layer.** Each layer is also recorded under a key of its own deployment: its storage key and the same inputs, without the imaged build and the guest-init. A retry looks there first and republishes those bytes, also from a newer imaged. signd accepts a repeated request with the same digest. If the manifest changed in between, imaged does not patch: patched bytes would be a second signature for the key.
   - Signed source builds get this key too. They still never reuse another deployment's layer.
   - Function layers get it with the guest-init and runner in the key, because the layer must match the runtime release it is pinned to.
3. **The record outlives an interrupted attempt.** A layer held before its signature, or a cancelled attempt, says nothing about the recorded bytes, so the record stays.
4. **An outage during a resume waits; it does not build.** When storage or signd fails while a deployment's own layer is published again, a build could only be refused. The preparation is left for the recovery loop instead, on the same terms as a stale runtime base: every 30 seconds, for at most 30 minutes, then the deployment fails. Two answers are final. If signd refuses the layer (`PermissionDenied`), the deployment fails at once with that reason. If the local copy no longer holds the recorded bytes, the layer is built. This applies to source builds, functions, registry images and companions.

**Integrity.** signd's rule is unchanged. A resumed layer is checked against its record like any other reuse, and the signature covers the digest storage received.

**Metric.** `imaged_app_layer_reuse_total{outcome="resumed"}`.

**Index size.** A source build now writes two records, so the index's 4,096 layer records hold about half as many deployments.

**Not covered.** An imaged stopped during the signature call itself, before it could record the layer. A function retried by a new release. Registry images and companions retried by a new release: they resume through their reuse key, which includes the imaged build. Sandbox templates and full-rootfs images, which have no record.
