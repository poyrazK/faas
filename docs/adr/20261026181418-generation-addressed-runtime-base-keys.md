# ADR 20261026181418 · Each runtime base generation has its own shared keys, so releases N and N-1 never overwrite each other's

- **Status:** proposed (2026-10-26)
- **Date:** 2026-10-26
- **Amends:**
  - [ADR-20261024085817](20261024085817-rollout-base-generation-and-drain-completion.md):
    implements its option (b) as cache routing, and closes its first two
    residual risks (an uncached base on an N-1 node, and a compute rollback
    across a generation change).
  - [ADR-20261024191249](20261024191249-rollout-publishes-release-bases-and-gates-activation.md):
    adds the `legacy` adoption verdict, which the pre-stage republishes.
    Closes its follow-up 1. Its follow-up 3 (gate deploy-time staging on
    N-1 nodes) is superseded.
- **Related:** ADR-005 (cold boot always works), ADR-435 (verified base
  producers), ADR-510 (snapshot backing identity), ADR-567 / ADR-632
  (runtime base convergence), ADR-595 (application standards), ADR-736
  (immutable runtime releases), [release compatibility](../release-compatibility.md)
- **Incident:** production-us, 2026-10-26, rc.296 compute rollout. The
  rollout was aborted.

## Context

### What happened

The control plane was on rc.296. fsn-2 had rolled to rc.296 and was drained,
and fsn-3 was still on rc.294.

| UTC | Event |
|---|---|
| 16:53 | fsn-2's rc.296 pre-stage (ADR-20261024191249) publishes rc.296's `base-minimal` generation to `base/base-amd64.ext4`, its digest sidecar and its scan sidecar. |
| 17:03 | A source build runs on fsn-3. rc.294's serving imaged restages `base-minimal` and rewrites the shared scan sidecar with rc.294's generation (`ghcr.io/poyrazk/base-minimal@sha256:19dd3482…`). |
| after | fsn-2's rc.296 vmmd refuses every cold boot with `scan_critical`: `runtime base "base/base-amd64.ext4" could not adopt its configured generation: refreshed scan generation … does not match configured runtime base`. |
| later | fsn-3 starts draining. Its wakes move to fsn-2 and fail. The rollout is aborted. |

### Why fsn-2 failed

Each runtime base had one logical key in shared storage, holding one
generation for the whole fleet. Whichever release staged last decided what
every other node fetched on a cache miss. The bases are `base-minimal`
(`base/base-<arch>.ext4`) and the function runtimes
(`base/runner-<runtime>-<arch>.ext4`).

ADR-20261024085817 and ADR-20261024191249 already recorded one direction of
this: once a node on release N publishes N's generation, an N-1 node refuses
any changed base it has not cached. This incident is the other direction. An
N-1 imaged republished N-1's generation, and N's nodes refused the base.

ADR-20261024191249's follow-up 3, gating deploy-time staging on N-1 nodes,
cannot help here: N-1's code shipped before anyone knew it needed the gate.
Every fix therefore has to live in the code that reads and writes the bases,
so that it protects the releases that come after it.

## Options weighed

**(a) Gate deploy-time staging on N-1 nodes.** Rejected. A release's code is
fixed when it ships, so this protects only later pairs. It also leaves
rollbacks and the N-1 cache-miss gap open.

**(b) Generation-addressed keys everywhere.** Nodes would boot, snapshot and
record producers under per-generation keys, through schedd, ADR-510 and the
producer catalogue. Rejected for now. A base producer's artifact key must be
the logical key in several places:
- the ADR-595 application-standard SQL functions;
- the ADR-435 lineage checks;
- `imagechain.ValidBaseKey`;
- vmmd's parent-materialization allow-list.

Changing those needs schema and RPC changes staged over several releases.

**(c) Compare-and-set on the logical key** (write only when it is absent or
already names this generation). Rejected. Releases already in production
would not follow it, and one copy per base still leaves an N-1 node that
misses its cache with nothing to read.

**(d) Route each generation to its own shared keys inside the node cache.**
Chosen. A node keeps the logical name everywhere it already uses one: the
cache entry, the generation marker, drive0, snapshots and producer records.
Only shared storage changes. Each generation lives under its own keys, and a
release reads and writes only the keys of the generation it configures.

## Decision

### 1. Key layout

`storagekey.BaseGeneration(baseKey, generation)` names one generation of a
base:

| Logical key (node cache) | Shared key of generation G |
|---|---|
| `base/base-amd64.ext4` | `base/generations/<sha256(G)>/base-amd64.ext4` |
| `base/base-amd64.ext4.digest` | `base/generations/<sha256(G)>/base-amd64.ext4.digest` |
| `base/base-amd64.ext4.content` | `base/generations/<sha256(G)>/base-amd64.ext4.content` |
| `scans/base-amd64.ext4.scan.json` | `scans/generations/<sha256(G)>/base-amd64.ext4.scan.json` |

G is the exact image ref the release configures, the same string vmmd
compares (`FAAS_DEPLOY_BASE_REF_*`). A mirror ref of the same digest is
therefore its own generation, just as vmmd already treats it.

Only the bases vmmd admits by generation are routed: `GatedRuntimeBases`,
which is `base-minimal` plus every function runtime. The builder base, the
Debian parent, execution-profile bases and ADR-736 runtime releases keep
their keys. The runtime releases are already content-addressed.

### 2. The cache routes shared reads and writes

`LocalCacheBackend.RouteGeneration(key, parentKey)` maps a key to its name in
the parent store:
- `Put` writes the parent's `parentKey` and caches the bytes under `key`.
- A `Get` miss, `Refresh`, `GetCanonical`, `Exists` and `Delete` use
  `parentKey`.
- The cache entry and its generation marker stay under `key`.

Routing is refused when the parent keeps either key on a node-local backend,
such as single-box storage or a local `base/` prefix. That copy is the file
the node boots, and no other node shares it.

At startup imaged (serving and pre-stage) and vmmd route every gated base's
group to the generation their environment configures:
- imaged: `Handler.RouteBaseGenerations`;
- vmmd: `imaged.RouteBaseGenerations` with `imaged.ConfiguredBaseGenerations`.

imaged resolves each ref exactly as `EnsureBases` does. A base whose ref does
not resolve stays unrouted, and staging it fails on the same error.
`EnsureBaseExt4` refuses to stage a ref under a key routed to another
generation.

So a release with this change never writes the shared logical key of a gated
base. It never moves the generation that a node on a release before it reads.

### 3. vmmd adopts its own generation

`ensureBaseGeneration` keeps its fast path: the cache marker equals the
configured generation. Otherwise it adopts the group from these shared keys
(`LocalCacheBackend.RefreshFrom`), installing each under the logical name:

1. **The generation's own keys.** The scan sidecar comes first, as the commit
   marker, then the base and the digest sidecar.
2. **The legacy logical keys,** only when the generation's scan does not exist
   (`ErrNotFound`). This happens when a release before this one published the
   generation. They are adopted only while their scan names the generation.
   This is the expand step: release N still reads N-1's legacy keys.
3. **Refusal,** when the generation's own scan names nothing (a rebuild of it
   in flight). vmmd refuses instead of adopting older bytes from the legacy
   key, as before.

vmmd then marks the digest, the scan and the base, with the base last as the
commit record. The marks keep the whole group out of cache eviction, so a
later scan read never falls through to another release's copy. H10-103's
re-check (`refreshCachedScan`) also reads the generation's scan, and the
legacy scan only when it names the generation.

### 4. A reused base is published under its generation first

A verified reuse (ADR-435) proves the base bytes from this node's cache, which
says nothing about the generation's shared key. The first time a release with
this change reuses a base that an older release staged, `finishVerifiedBase`
does this:
1. uploads the verified cached bytes to the generation key, when that key is
   missing (`LocalCacheBackend.PublishCached`);
2. records its content sidecar;
3. writes the digest and scan sidecars.

A scan therefore never names a generation whose base is missing. This
migration is an upload, not a rebuild.

### 5. Adoption verdicts

`JudgeBaseAdoption` reads the keys in the same order vmmd does.

| Verdict | Meaning | Adoptable | Pre-stage |
|---|---|---|---|
| `cached` | The cache marker is the configured generation. | yes | leaves it |
| `published` | The generation's own scan names it. | yes | leaves it |
| `legacy` | Only the logical key names it. A node on a release before this one can restage that key at any time. | yes | **publishes it under its own keys** |
| `unpublished` | No generation of the base exists anywhere: none under its own keys, none under the logical key, and none listed under `base/generations/`. | yes | leaves it |
| `stale` | Otherwise. | no | publishes it |

Releases with this change never write the logical key, so a base first
published after it shows up only under some generation's keys. The
`unpublished` check therefore lists `base/generations/`. GCS, the OCI
fallback and the prefix router all list. On storage no other node shares, the
logical key is the publication, and the verdicts are those of
ADR-20261024191249.

## Consequences

**Mixed fleet, whichever node stages last.**
- When N-1 also has this change, N boots N and N-1 boots N-1. Neither
  release can reach the other's keys.
- When N-1 predates this change, N never writes the logical key, so N-1's
  cache misses keep reading N-1's generation. N stops reading the logical key
  once its own generation is published. The pre-stage publishes it before the
  node is activated.
- `TestMixedReleaseFleetBootsEachGeneration` and
  `TestStagingKeepsEachReleasesGeneration` replay the 2026-10-26 order (an
  N-1 imaged restaging after N's pre-stage), and both nodes boot their own
  generation.

**Compute rollback.**
- A node rolled back to a release with this change re-adopts the older
  generation from that generation's keys, and rolling forward re-adopts the
  newer one.
- A rollback to a release before this change reads the logical key. No
  release with this change ever wrote it, so it holds whatever the last such
  release published.

**The ADR-20261024085817 exposure becomes recoverable.** A serving vmmd with
this change whose cache a candidate pre-stage moved re-adopts its own
generation at its next boot, instead of refusing until the rollout completes.
The play keeps its ordering (pre-stage behind the drain, rescue never
re-activates on exit 4) as defense in depth.

**One-time migration cost.** The first node to roll a release with this
change publishes every gated base that it has not cached and that is
`stale` or `legacy`.
- A base it reuses costs one upload.
- A base whose guest-init changed is rebuilt, which most releases already
  do.
- Later nodes find the bases `published`.
- ADR-20261024191249's budget (`join-node` 70 minutes) covers the worst
  case of every gated base.

**No extra node disk.** The cache keeps one entry per logical key, as
before. Shared storage keeps one set of keys per generation.

**Residual risks, not closed here:**
- **Same ref, different guest-init.** Two releases that configure the same
  ref share that generation's keys. Convergence still declines a
  publication built with another guest-init. But an N-1 cache miss gets N's
  bytes, and so N's PID 1, as before.
- **The producer catalogue's current pointer is still per logical key.**
  In a mixed fleet, alternating stages rebuild instead of reusing. That costs
  build time, never a boot. ADR-435 container conversions and runtime-default
  bindings can still refuse a base whose current producer belongs to the
  other release, as before.
- **The Debian parent stays on its logical key.** vmmd's
  parent-materialization allow-list accepts only that key. In a mixed fleet
  that changes the parent ref, parent rebuilds can alternate. Boots are
  unaffected, because children are standalone ext4.
- **Releases before this change still overwrite each other's logical key.**
  rc.294 and rc.296 can still flip it between themselves during the first
  rollout of a release with this change.
- **Generation keys accumulate.** Nothing collects them yet.

**New surface:**
- `storagekey.BaseGeneration` and `storagekey.BaseGenerationsPrefix`.
- `LocalCacheBackend` methods: `RouteGeneration`, `GenerationRoute`,
  `RoutesLocally`, `GetParent`, `RefreshFrom` and `PublishCached`, plus the
  package functions `storage.RouteGeneration` and `storage.GetParent`.
- `imaged.ConfiguredBaseGenerations`, `imaged.RouteBaseGenerations` and
  `Handler.RouteBaseGenerations`.
- The `legacy` adoption verdict.
- A `source` field (`generation` or `legacy`) on vmmd's
  `runtime base cache generation refresh completed` log.
- Startup log lines that list the routed bases.
- No migration, proto, metric, limit or Ansible change.

**Native acceptance owed before the next compute rollout:**
- On the internal test fleet, a two-node rollout of a generation-changing
  release in which the N-1 node stages after the N node's pre-stage, then a
  rollback of the N node.
- `make test-metal` and `make leakcheck`. vmmd's adoption path changed,
  though VM lifecycle did not.

The macOS development host cannot run these.

## Follow-ups

1. **Contract.** Once no release before this one can run or be rolled back
   to, stop reading the legacy logical keys and delete them. Collect the
   generation keys that no live or rollback-target release configures.
2. **Move the Debian parent to its generation's keys.** First vmmd's
   parent-materialization allow-list accepts generation parent keys (expand),
   then imaged stages the parent there.
3. **Key the producer catalogue's current pointer by generation.** This needs
   the ADR-595 SQL functions and the ADR-435 lineage to accept generation
   keys.

## Amendment 2026-10-30 · A scan checks the shared publication when this node's cached copy changed

**Incident.** production-us, 2026-10-29 21:28 UTC, rc.305 rollout on fsn-2.
The pre-stage built `base-minimal`'s new generation. While it scanned, the
serving rc.304 imaged's convergence (ADR-567) put rc.304's generation back
into the node cache: "runtime base converged to its shared publication".
The scan's stored-artifact check then read rc.304's bytes and failed with
`artifact_mismatch`. It published the fail-closed scan under the new
generation's keys, and fsn-2's vmmd refused every minimal-base boot
(`scan_critical`) for about two hours. #5959 lets a later pre-stage rescan a
fail-closed scan; this amendment stops the failure.

**Cause.** §1 keeps one cache entry per logical key ("No extra node disk"),
and every daemon on a node shares that cache. During a rollout the serving
N-1 imaged and the N pre-stage therefore write the same local file, each with
its own generation. The scan read that file twice: for its private copy, and
to confirm the stored artifact still held the scanned bytes.

**Decision.** A produced-artifact scan reads the stored artifact from this
node's cache first, as before. When that copy no longer holds the producer's
bytes, it reads the canonical publication (`storage.GetCanonical`), which is
routed to the generation's own key. A generation's key is written only by
releases configured for that generation, and it is the copy the scan evidence
vouches for on every node. Only a publication that differs as well fails the
scan. The same check guards reuse and renewal of a stored scan, so this covers
both directions:
- the N pre-stage's first scan while N-1's convergence rewrites the entry;
- the serving N imaged's deploy-time scan of its own generation while the
  N+1 pre-stage has written the entry. Before this change, that scan failed
  closed for every node on N.

Only release N needs this change, so it protects N's own rollout. It costs a
read of the shared publication only when the cached copy differs.

`TestPrestageScanSurvivesServingConvergenceOfTheSharedCacheEntry` runs the
serving daemon's real convergence inside the pre-stage's scan.
`TestServingScanSurvivesPrestageReplacingTheSharedCacheEntry` covers the other
direction.

**Residual risk, not closed here.** The pre-stage still commits its cache
generation marker (`markCachedBaseGeneration`) and the content sidecar from
the shared local file. If N-1's convergence rewrote that file first, the
marker names N while the file holds N-1's bytes. This repairs itself:
imaged N's startup staging and convergence re-adopt N's publication, and
re-adoption drops the marker. Until then, a vmmd N boot can attach N-1's
bytes. Closing this needs the pre-stage to verify the cached bytes after it
marks them, or a per-base lock shared by the daemons on a node. A lock only
helps once both N and N-1 take it.

## Amendment 2026-10-31 · A serving imaged keeps a newer release's guest-init

**Incident.** production-us, 2026-10-31, rc.312 rollout. fsn-2 had rolled to
rc.312; fsn-3 still served rc.311. fsn-3's pre-stage failed at 14:57 UTC. It
scanned `runner-base-debian-parent` for 467 s, and the bytes changed under the
scan (`artifact_mismatch`). Its failure publication was then refused because
the base's producer had changed after admission. Both nodes' snapshot boots of
node24 apps failed the same way at 14:49 and 14:55. In the 75 minutes from
14:06, the producer catalogue recorded ten producers of that one base. They
alternated between two guest-init digests (rc.311 `abfb23e4`, rc.312
`3da2a3c1`) over the same image (`f724602e`). Every earlier rollout window
shows the same alternation (2026-10-30 16:16–16:27, 2026-10-31 00:58–01:36).

**Cause.** Every release builds its own guest-init into every base. A base's
generation (§1) is its image ref, which a release usually leaves unchanged. Both
releases therefore stage the same logical key, and the catalogue's current
pointer is keyed by it (follow-up 3). ADR-435's reuse check accepts the current
producer only when its guest-init is this imaged's own. So while two releases
served, each rebuilt the other's base on its next stage and republished it as
current. ext4 builds are not byte-reproducible (H10-101), so every swap changed
the bytes. That staled every scan and snapshot boot in flight on that base.

**Decision.** A serving imaged keeps a current producer whose only difference
is its guest-init when another release published it after this imaged started.
Only a newer release's rollout does that while an older imaged serves. The
release pre-stage (`FAAS_IMAGED_PRESTAGE_ONLY`) still rebuilds every base it
stages with its own guest-init, so a release ships its guest-init, and so does
a rollback, whose pre-stage runs like any other. A serving imaged that started
after the publication still rebuilds; that covers the post-switch imaged's
deferred child bases. The same rule applies when a child base is built on its
current parent. The digest sidecar now names the guest-init in the bytes rather
than the staging imaged's own, which the guest-init patch path and convergence
read.

During a rollout, the older release's cold boots attach the newer release's
guest-init. When the image is unchanged, that already happens on every node
between its pre-stage and its vmmd restart. The guest protocol is
skew-compatible both ways
([release compatibility](../release-compatibility.md)).

**Residual risk.** The rule takes effect for the older release only, so it
protects the rollout after the release that carries it. If an older imaged
restarts during a rollout, it may rebuild once over the newer base. The newer
serving imaged then keeps that rebuild until the next pre-stage on any node.
Keying the producer catalogue's current pointer and the shared keys by
guest-init as well (follow-up 3) would remove the shared pointer altogether.
The generation check (ADR-20261024085817) would need to tell a guest-init
change apart from an image change, or every release would drain.

`TestVerifiedBaseServingReleaseKeepsANewerReleasesGuestInit` covers the three
cases: the older serving release keeps the newer base, a release started after
the publication rebuilds, and the pre-stage ships its own guest-init.

## Amendment 2026-12-24 · A starting imaged stages a base again when another release changed it

**Incident.** production-us, 2026-12-24, rc.421 rollout. bhs-2 had switched to
rc.421 and bhs-3 still served rc.420. The two releases pin different images for
the Debian parent and for node24. bhs-2's imaged published its parent at 11:30:27
and started to build node24 on it. A deploy on bhs-3 then published rc.420's
parent, at 11:30:53. At 11:31:23 the catalogue refused bhs-2's node24, whose
parent was no longer current (`runtime inputs changed after admission`). The
deploy path has waited out this conflict since 2026-11-27, but imaged's start
treated it as fatal: imaged exited, the activation failed, and the rollout
stopped with the fleet on two releases, which is what keeps the conflict going.
systemd's next start succeeded.

**Cause.** The October 31 amendment covers releases that differ only in their
guest-init. When a release also ships new base images, both releases still
share the catalogue's current pointer (follow-up 3), and each node's staging
moves it.

**Decision.** During its start, and in the release pre-stage, imaged stages a
boot-critical base again when it fails on this conflict: the builder base, the
assigned and release runtime bases, and the agent run base. It waits 5 s
between attempts, and one 20-minute window, opened by the first conflict,
covers the whole start. That stays inside the unit's 45-minute
`TimeoutStartSec`. After the window, or on any other error, the start fails as
before. One attempt that the other node does not interrupt is enough. Serving
is unaffected meanwhile: vmmd and schedd already run.

Two failures of the same race were not marked as this conflict, so the deploy
path failed on them too. One is a parent replaced between the parent's and the
child's stage. The other is a vmmd refusal because the parent's key already
holds the other release's bytes. Both now carry
`state.ErrApplicationStandardRuntimeStale`.

**Residual risk.** A node that takes deploys without a pause can keep winning
for 20 minutes. Follow-up 3 remains the fix that removes the shared pointer.

`TestStartupStagesAChildAgainAfterAnotherReleaseReplacedItsParent` replays the
incident with the real staging code and catalogue rules.

## Amendment 2026-12-29 · A release selects its published base again instead of building it once more

**Incident.** production-us, 2026-12-29, rc.425 rollout. bhs-2 ran rc.425 and
bhs-3 still served rc.423, which pins other images for the Debian parent and
the function runtimes. Between 08:35 and 09:24 UTC the two nodes published the
Debian parent eight times, in turns. Every deploy on either node staged the
parent and the runtime base again, found the other release's producer current,
and built its own once more, for 30 to 100 seconds each. A build that lost
the race failed its deploy attempt as stale. The first activation of rc.425
stopped on this.

**Cause.** The December 24 amendment lets imaged's start outlast the conflict.
It does not remove what keeps the conflict going: a release whose base was
replaced could only get it back by building it, although its own bytes and
their evidence were still there. Deploys also staged the parent every time,
although only building a child reads it.

**Decision.**

1. When another image's producer is current, imaged looks up the newest
   producer this release published for the key: the same source reference and
   guest-init. If this node's cache holds those bytes, imaged makes that
   producer current again, together with its newest scan, in one transaction.
   The newest scan counts even when it failed, so an older pass never comes
   back. A base without a scan, or with an expired one, is scanned as before.
2. Before it selects a producer, imaged compares the shared copy with the
   producer's digest and publishes this node's verified copy when they differ.
   A build whose record was refused leaves its bytes in shared storage. A read
   that fails says nothing about the bytes, so it changes nothing: publishing
   starts by refusing cold boots on the base. The deploy or start tries again
   later, as after a lost race.
3. The selection names the producer it replaces. Under the key's lock, the
   catalogue refuses it as stale when, since the shared copy was checked, a
   third producer became current or a newer one was published from the same
   image and guest-init.
4. A deploy stages the parent only when its runtime base has to be built.
5. An image preparation attempt no longer stages its runtime base a second time
   because the parent changed. A base is a whole filesystem.

`PublishBaseImageProducer` keeps ADR-435's rule that repeating a publication
never reactivates an old one. Selection is a separate operation that names an
existing producer and needs no migration. A current producer with the same
image and another guest-init still follows the October 31 amendment.

**Residual risk.** The catalogue still has one current pointer per key, and two
releases still move it in turns. That is now one short transaction instead of a
build, and it can still end the other node's deploy attempt as stale, which the
deploy path retries. A node that never cached its release's bytes still builds
once. The rule protects a rollout only on nodes that run it, so the rollout
that ships it is protected on the new release's nodes and the next one on all
of them. Follow-up 3 remains the fix that removes the shared pointer.

`TestRolloutNodesSelectTheirPublishedBaseAgain` replays the turns with the real
staging code and catalogue rules.
`TestReselectedBaseIsTheOneInSharedStorage` covers the shared copy,
`TestReselectingABaseOutlastsAStorageError` a storage error,
`TestReselectingABaseKeepsANewerPublication` the race with another node, and
`TestReselectedBaseIsScannedAgainAfterAFailedScan` the scan.
