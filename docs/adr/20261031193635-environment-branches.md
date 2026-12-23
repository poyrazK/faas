# ADR-20261031193635: Environment branches — lazy, copy-on-write project environments

Date: 2026-10-31
Status: Proposed
Owner: apid (project environments); schedd and vmmd (branch compute); managed PostgreSQL; s3-gatewayd (overlay buckets)
Amends: [ADR-20261026145832](20261026145832-cli-command-tree.md) (glossary: `branch` as a verb on `environment`)
Related: [ADR-590](590-complete-project-environment-clones.md) (full clones; branches reuse its artifact copy, table registry and promotion), [ADR-732](732-production-forks.md) (restore into a new instance, drive secret scrub), [ADR-348](348-customer-after-restore-hook.md) (after-restore hook), [ADR-222](222-in-process-secret-reload.md) (in-process secret reload), [ADR-155](155-provider-neutral-managed-postgres.md) and [ADR-20261031091607](20261031091607-managed-postgres-ga.md) (managed PostgreSQL), [ADR-20261031122757](20261031122757-s3-gateway-on-compute-nodes.md) (S3 gateway on compute nodes), [ADR-20261019120000](20261019120000-rehearsal-runtime-hot-path-isolation.md) and the scenario rehearsal ADRs (contained network, simulation), [ADR-20261027120000](20261027120000-multi-service-projects-ga.md), #6034, #6037, #6044

## Context

Test environments are turning into simulation environments: an agent, a pull request or a
person wants a full copy of production that they can break, and they want it now. That
needs every layer to branch, not only a sandbox: compute, databases, buckets, networking
and identity. Creating the branch has to take milliseconds, and each layer has to fill in
on first use.

Where Gregale stands on main (`a445de27c8`):

| Layer | Today |
|---|---|
| Config | `environment create --from` copies variables, secrets, secret references, routes and edge policies in one store call (`pkg/state/pgstore_project_environment_clone.go`). It creates no deployments. |
| Compute | ADR-590 full clones reuse the source's built artifact, then prime every target eagerly (cold boot, capture, park) and publish only when all targets are ready. Full clones are dark behind two runtime keys. ADR-732 forks restore a live capture into a quarantined, non-serving, network-less instance. |
| PostgreSQL | An isolated environment clone restores each database through Neon point-in-time branching (`init_source=parent-data` at `parent_timestamp`), *synchronously inside the request*. |
| Object storage | Isolated cloning is refused (`errIsolatedObjectStorageCloneUnsupported`); only `--share-resources` exists. |
| Networking | Private-network attachments are per app (`UNIQUE (app_id)`); networks and peerings are account-level and shared. Only PR previews get an environment-scoped service namespace (`cmd/gatewayd-internal/service_proxy_resolver.go`). #6034 keeps service calls inside the caller's environment. |
| Identity | API keys and org memberships are account identity. #6044 adds the environment to workload identity and refuses outbound integrations to stages. |
| Side effects | Stages don't fire crons (`cronDeploymentDisposition` discards non-default scopes), don't activate queue consumers, and workflows are production-only. |

Nothing here branches in milliseconds. ADR-590 can't get there either, because its design
copies everything up front: it primes every workload, waits 30 s for the data point to
settle, restores databases before it publishes, and fills buckets by copying a manifest.
That is the right design for a long-lived stage. It is the wrong one for a branch that
lives for an hour.

Decisions the owner took on 2026-10-31:
1. a new lazy primitive, not a faster ADR-590;
2. hybrid compute;
3. Neon now, behind an interface Gregale's own copy-on-write storage can replace later;
4. live egress by default, like staging;
5. the name `environment branch`.

## Decision

### 1. A branch is a project environment with a parent and a branch point

```
gregale environment branch <project> <name> [--from <environment>] [--ttl <duration>]
gregale environment branch <project> --list [--from <environment>]
```

`environment` is the command tree's name for `projects environments`
([ADR-20261026145832](20261026145832-cli-command-tree.md)), so the verb is
`projects environments branch` in the manifest. A branch is deleted with the ordinary
`environment delete`, which retires the branch's deployments first. `--at` and `--egress`
arrive with the slices that use them.

- `--from` defaults to `production`.
- `--at` defaults to now. It is the **branch point** T: every data layer reads the parent
  as of T.
  - *Amendment 2026-11-28 (owner decision).* A branch's point is 2 s before it is created
    (`managedpostgres.LatestRestoreLag`), not the moment of creation. The provider cannot
    restore to a moment it has not archived yet, so a point at creation made every branch
    with a database copy wait 2 s before its copy could start. Database copies and `as_of`
    bucket views show the parent 2 s before the create, one point for every data layer;
    configuration and secrets are still copied in the creating transaction. The store
    takes the 2 s off its own clock, the one the branch's and the databases' creation
    times come from. A database made between the branch point and the branch's creation
    is copied as of its own creation, the earliest point it can be restored to; one
    bound to the parent after the branch was made is not copied (a restore before its
    creation would fail the branch's data for good). A branch made earlier has its point
    at its creation and copies as before. While an older apid runs beside a newer one,
    the older reconciler copies a database made in those 2 s at the branch point and
    fails that branch's data; reset the branch. A copy branched from the database's head
    would have needed a new restore lineage proof (ADR-1259).
- `--ttl` defaults to 7 days, with a range of 1 hour to 30 days. Previews use the same
  range.
- `--egress` defaults to `live` (section 7).

The API is `POST /v1/projects/{project}/environments/{environment}/branches`. It returns
`201` with the new `ProjectEnvironment`. That response carries a `branch` object holding
the parent, the branch point, `expires_at`, the egress mode, and the state of each data
layer. There is no long-running operation to poll. Listing, reading and deleting use the
existing environment routes.

A new table `project_environment_branches` is keyed by `environment_id` and holds:
- the parent environment and branch point;
- `expires_at`;
- the egress mode;
- the depth;
- the creator.

A branch can be branched again, up to a depth of 2. While a branch has live children it
cannot be deleted; it expires only after its children do. Branches are never `protected`.

### 2. Creating a branch is metadata only

The create request makes no provider call, boots nothing and copies no data.

1. **One PostgreSQL transaction** (the plain clone transaction, `cloneProjectEnvironmentOnce`)
   inserts the environment, copies the same config rows `CloneProjectEnvironment` copies
   today, and inserts the branch row. Depth and the account's branch cap are checked
   inside it. The branch's copied workload specs get `min_instances = 0`: a branch keeps
   no warm floor of its own.
2. **One short transaction per parent workload** then creates the branch deployment
   through the ordinary `createDeployment` path. It reuses the parent's selected live
   artifact (ADR-590's `projectCloneArtifact` selection: same rootfs key, digest and
   sidecar layers, no build) and locks the parent's layer keys so layer GC either sees
   the new reference or the branch refuses the app. The row is created in
   `snapshotting` at 100% of the branch and recorded in
   `project_environment_branch_deployments`, with its parent deployment as lineage.
3. apid sends each deployment to schedd's `snapshot_prime`. For a request or service
   workload created by a branch, `Prime` verifies the layer signature and sends
   `deployment_ready` with `no_snapshot_reason = environment_branch` without booting.
   imaged admits that reason only for a deployment in the lineage table, and the row goes
   live. Workers keep the normal prime, since they run continuously. A lost notification
   is recovered by schedd's prime recovery, which re-primes rows left in `snapshotting`.
4. If any deployment cannot be created, apid deletes the branch.

Managed PostgreSQL and managed object storage are copied after the transaction by the
branch data reconciler: databases as point-in-time copies (section 4), buckets as overlay
buckets (section 5). Either leaves the branch's data pending, and its workloads dark,
until the copies are bound.

**Target:** apid-side p99 under 100 ms for a project at the plan's app cap. Rows are
bounded by existing per-project caps.

### 3. Compute: cold boot by default, restore the parent's capture by opt-in

**Default path.**
- The first request to an app in a branch takes today's unprimed wake: reason
  `no_snapshot`, cold boot from the parent's artifact, booted with the branch's env,
  secrets and bindings.
- From then on the branch captures its own init and warm snapshots, so later wakes take
  the normal snapshot path.
- Cost: one cold boot per app, on first use, and none for apps never called.
- *Amendment 2026-11-29 (owner decision): warm start.* When a branch's request or
  service deployment goes live (at once, or when the branch's data is ready), its
  owning schedd boots one instance of it (wake trigger `environment_branch.warm_start`),
  so the branch's first request does not wait for the cold boot (862 ms on prod,
  2026-11-28). The instance is billed like any other, plan RAM + 8 MB per running
  second, and parks after the plan's idle timeout, leaving the branch's first snapshot;
  the owner chose this over an unbilled warm-up or an opt-in. So the cost is now one
  cold boot and at most one idle timeout per app per branch, called or not. It is done
  once: a deployment with a snapshot or a running instance is left alone. Like a
  wake-ahead it never parks another app for room; a refused boot is logged and the
  first request cold-boots as before. Workers already boot at prime; jobs never do.
- *Amendment 2026-11-19.* A branch deployment carries no release command. The parent's
  release already ran against the data the branch copies at T, and schedd primes a
  deployment with a release command only after a release task for that deployment
  succeeds, which nothing starts for a branch: a parent with a release command (a
  migration) left every branch URL answering 404. A deploy into the branch runs its own
  release as usual.

**Opt-in path: restore with a new identity.** An app that declares:

```yaml
after_restore: { path: /internal/after-restore, identity: reload }
```

The opt-in lives on the existing `after_restore` hook (`AfterRestoreHook.Identity`), since
a reload needs the hook.

wakes in a branch from the parent deployment's **init-tier** capture instead of cold
booting. Rules:
- **Init tier only, never warm.** A warm capture holds the parent's request data.
- **Delivering the new identity.** Restored memory still holds the env and secrets from
  the parent's boot, because guest-init reads them only at cold boot
  (`guest/init/main_linux.go`). vmmd therefore writes the branch's env, secrets and
  binding URLs to a tmpfs file, like ADR-222's `FAAS_SECRETS_FILE`. The after-restore
  request carries that file's path and an identity digest.
- **Acknowledgement.** The hook must re-read config, reconnect, and answer with the same
  digest.
- **Fallback.** No hook, a wrong digest, or a timeout all count as ADR-348's
  `after_restore_failed`: the VM is killed and cold-booted from the same artifact under
  the branch identity.
- **Lineage.** A branch deployment records its parent deployment as
  `restore_lineage_deployment_id`. Snapshot lookup (`pkg/sched/wake_snapshot_reads.go`),
  the router ownership check (`pkg/sched/vmmrouter.go`) and vmmd's checks accept a
  capture from that lineage parent and from nowhere else. The runtime-config receipt is
  replaced by the branch's own receipt after the acknowledgement.
- **Instance setup.** ADR-732's restore-into-new-instance placement and drive secret
  scrub (`pkg/fcvm/fork_scrub.go`) apply. Each restore also gets a fresh IP, network
  namespace, jail user and RNG reseed, as today.
- **Ship gate: a credential-free capture** (decided 2026-11-03). A hook that
  acknowledges without reloading must not be able to reach the parent's data with the
  parent's credentials. Refusing those credentials on the network is not possible today:
  guests reach Neon endpoints directly, Neon endpoints share proxy addresses, guest egress
  filters by IP only, and the S3 gateway cannot tell which instance calls. So a branch
  never restores memory that held them:
  - Branches restore only from a **credential-free capture** of the parent deployment.
    It is an init-tier capture of a boot that receives placeholder values for every
    managed binding secret (database URLs, bucket keys): syntactically valid, pointing
    at a `.invalid` host, never a real credential. That boot also runs under a
    non-production workload environment (`branch-capture`), so any identity token it
    holds is refused by production-only integrations (#6044). Customer secrets keep
    their values; a branch copies them anyway (section 6).
  - The capture is a row of its own table, `environment_branch_captures`, one per
    parent deployment (`requested`, `ready` or `failed`, leased while it is made), not a
    `snapshots` row. **Production never restores it**, by construction: about thirty
    queries, restore checks and replica paths read `snapshots`, and none can select a row
    that is not there, so a production wake cannot come up with placeholder credentials.
    A branch restores from no other capture. A managed secret's placeholder keeps a URL's
    scheme and points it at `credential-free.invalid`; any other value becomes a fixed
    placeholder (`state.CredentialFreeValue`).
  - **Made lazily** (decided 2026-11-03). The first branch wake of an opted-in app
    cold-boots as on the default path and queues the credential-free capture of the
    lineage parent. Later wakes, in any branch of that parent deployment, restore from
    it. No capture is made for an app nobody branches, and a new parent deployment
    starts without one.
  - Opting in (`after_restore.identity: reload`) therefore also means the app does not need
    working managed connections during init: it connects after the after-restore
    reload, or lazily. An app whose init needs its database fails the capture boot's
    readiness; the capture is then marked failed for that deployment and its branches
    keep cold-booting.
  - **How a capture is made.** A schedd worker claims a requested capture (a lease of
    `api.EnvironmentBranchCaptureLease`) and boots the parent deployment on a new
    instance row with the production-fork mode (ADR-732): never routed, counted
    toward the node's RAM ceiling but not toward `max_concurrency`, never parked,
    idle-reaped or snapshotted. The boot is quarantined, so the guest can open no flow
    at all, and goes straight to vmmd's cold boot without the rehearsal or managed
    native admission wrappers. Once ready, the worker takes a warm capture into a
    fresh capture key under the parent's snapshot directory (the ADR-733 crash
    capture path, which writes no `snapshots` row), destroys the VM and publishes the
    artifact, CPU identity included, to `environment_branch_captures`. The row records
    the attempt's instance, so the next claim destroys a capture VM a stopped schedd
    left behind. A capture that cannot be made credential-free, or whose parent is gone
    or quarantined, fails at once; any other failure retries on a later tick, up to
    `api.EnvironmentBranchCaptureMaxAttempts`. The capture VM bills like a fork. imaged's
    orphan sweep keeps the directory of every deployment with a requested or ready
    capture; an imaged older than this keeps only deployments with snapshot rows, so
    5b must treat a missing capture object as a restore failure and cold-boot.
    **Capture objects** (built 2026-11-07). Before taking the snapshot, schedd records
    the attempt's memory key in `environment_branch_capture_objects`, which has no
    foreign key, so the row outlives its capture and its deployment. imaged's
    crash-capture pass (every 5 s) lists the keys no ready capture references, that
    were recorded over an hour ago (well past the capture lease), and whose deployment
    has no live leased attempt. These are failed and retried attempts, retired
    captures, and captures of deleted parents. imaged deletes the memory, vmstate,
    private drive and backing objects through its storage backend, treating a missing
    object as deleted, and forgets the key only when every delete succeeded. Captures
    that were already ready are backfilled by the migration. An older schedd records
    nothing, and its attempts leave objects behind as before. A copy of a failed
    attempt that is only on another node's local disk goes with the deployment
    directory (the local orphan sweep).
  - **How the identity is reloaded (5b).** schedd marks the restore with
    `AppSpec.identity_reload`. vmmd attaches a one-shot expectation to the restore and
    sends `identityReload` in the resume hook. guest-init then asks vmmd's
    runtime-config channel for the `identity` kind: the env and main-workload secrets a
    cold boot of the instance's own (branch) deployment receives, with the digest of
    their canonical document (`api.RestoreIdentityDocument`). vmmd answers only an
    instance in such a restore, checked before any secret is unsealed, and records the
    digest it served. guest-init writes the document 0400 to
    `/tmp/gregale-identity/identity.json` and calls the hook with
    `X-Faas-Identity-File` and `X-Faas-Identity-Digest`; the hook answers with
    `X-Faas-Identity-Ack: <digest>`. guest-init echoes the digest in the resume timing
    frame, and vmmd accepts the restore only on an exact match. Anything else, including
    a guest-init that predates the field and echoes nothing, is `after_restore_failed`
    and takes the existing cold-boot fallback under the branch's spec.
  - **How schedd's wake restores a branch from the capture (5b).** A wake with no
    snapshot of its own, for an app whose deployed manifest opts in, looks up the
    lineage parent's ready capture and uses it when it fits: same Firecracker version,
    the branch's guest RAM, a CPU some active node can carry, a writable drive, and the
    base image for HTTP/2 and gRPC apps. The restore then runs through the ordinary
    serving wake (tier `init`), with the capture kept out of every step bound to a
    `snapshots` row: no snapshot-recovery lineage on the instance, no placement hints or
    CPU-platform alternates by snapshot ID, and no snapshot runtime-config receipt. The
    instance publishes the branch's own runtime inputs, which the guest acknowledged.
    The snapshot reference carries the branch's own deployment ID and the capture's
    storage key, so the router's and vmmd's ownership checks need no lineage case:
    schedd alone resolves the parent. A restore that falls back to cold boot for any
    reason but the node's own fault retires the capture
    (`RetireEnvironmentBranchCapture`), so later wakes pay for one boot, not two; the
    branch keeps cold-booting from then on.
  - What this does not cover: a customer secret that itself holds a production
    credential reaches the branch by value, on either path. That is section 6's rule for
    every branch and stage.

### 4. PostgreSQL: Neon branches now, our own storage later

As built in slice 2:

- **Provider seam.** No new interface is needed. A branch copy is an ordinary managed
  PostgreSQL point-in-time restore (`managedpostgres.Service.RestoreWithResult`), which
  calls the backend's `Provider.Restore`. On Neon that is a branch in the source's Neon
  project (`init_source=parent-data` at `parent_timestamp`). Gregale's own copy-on-write
  storage would implement the same `Provider.Restore` in a later ADR.
- **Creation stays instant.** The branch transaction only counts the parent's managed
  PostgreSQL credentials. If there are any, the branch starts with `data_state = pending`
  and copies nothing; the parent's managed credentials are never copied into the branch.
- **Branch data reconciler** (apid, every 5 s, leased per branch so replicas don't
  collide):
  1. records each copy in `project_environment_branch_databases` before restoring it,
     under the deterministic name `br-<slug>-<hash(environment, source)>`;
  2. restores the source as of the branch point;
  3. binds the copy into the branch's scope once per parent binding, with fresh
     credentials and the same environment key and access;
  4. marks the data `ready` and primes the branch's deployments.

  Every step is idempotent, so a retry resumes. Retries back off exponentially (5 s to
  10 min, at most 20 attempts). Quota, unsupported-restore and invalid-request errors
  fail the data at once, with a message that carries no provider text.
- **Activation waits for the data.** This replaces the wake-path wait. schedd's no-boot
  activation and imaged's acceptance both require `data_state = ready`, so a workload
  never boots without its binding URLs; requests before then find no live deployment in
  the branch. The connection fence (`pkg/managedpostgres/connectionfence`) refuses
  connections rather than holding them, so it isn't used.
- **Deletion.** Copy rows have no foreign key to the environment. After a branch is
  deleted or expires, the reconciler claims each orphaned copy and deletes its bindings,
  then the copy, then the row. A copy whose restore never recorded its ID is found by
  name.
- **Accounting.** A copy carries a TTL that ends it with its branch, counted from the
  branch point (rounded up to a second) so a retry adopts the same copy. A branch that
  lives at most 7 days therefore makes a copy in the plan's PostgreSQL branch allowance
  (ADR-20261106103654 amendment 1: Hobby 2, Pro 5, Scale 20 at once), not its database
  limit, and the copy never takes the restore slot. A longer branch makes an ordinary
  restore under the database limit that still ends on its own. Past the allowance the
  branch's data fails with the quota message. Either way the copy needs point-in-time
  restore on the source and counts toward pooled storage and CU-hours. A check of Neon's
  per-project branch limit is a follow-up. (Amended 2026-11-12; this replaces the planned
  `EnvironmentBranchDatabases` allowance.)
- **Isolation.** Writes stay in the branch, and the parent database is never touched.
  Data never merges back.

### 5. Object storage: overlay buckets in the S3 gateway

Each bucket bound in the parent gets an **overlay bucket** in the branch. It is a real,
empty bucket in the branch's scope with its own physical name and its own credential,
shaped like the parent's binding (same label, permission and secret prefix). Its link to
the parent is a row in `object_bucket_overlays` (source bucket, consistency, `as_of = T`),
a new table, so an older gateway or apid ignores it. Branch creation stays metadata only.
The branch data reconciler (section 4) reserves each overlay bucket the way a customer's
new bucket is reserved, in the parent's region and through the placement pool
(`object.Service.ReserveRegionBucket`), so it never bypasses a backend's bucket ceiling.
It writes the overlay row before provisioning the bucket, then binds it into the branch's
scope (`pkg/apid/apidserver/environment_branch_objects.go`). No object is copied.

The overlay lives in s3-gatewayd behind credential resolution, since a credential is
bound to exactly one bucket (`pkg/s3gateway/overlay.go`):

| Operation | Behaviour |
|---|---|
| GET/HEAD | Serve the branch's own object. On a branch 404 that is not a delete marker, and with no tombstone for the key, read through to the parent's current object through the parent's own backend, which may differ from the branch's. A read-through returns no version ID. |
| PUT, multipart | Write to the branch only. |
| DELETE (single and bulk) | Write a tombstone, then delete the branch's own object. The tombstone lands first, so the parent's object never shows through in between. The parent is never deleted from. A delete of a version ID is branch-only. |
| ListObjectsV2 | Merge the branch's entries over the parent's (`listOverlayObjects`). The branch wins a key both hold, tombstoned parent keys are skipped, and a page stops at the first truncated list's last entry, so no key is skipped. Continuation tokens are the gateway's own: the start-after boundary of the next page. |
| Copy (CopyObject, UploadPartCopy) | The branch's own object when it holds the key. Otherwise, with no tombstone for the key, a server-side copy from the parent as the branch would read it (amendment 2026-11-14). |
| Version listing, tagging, attributes, multipart listing | The branch's own objects only. |

A read-through is admitted and metered against the branch bucket, which belongs to the
same account. The gateway caches each bucket's overlay for 30 seconds. An overlay never
changes its source, so only a deleted parent bucket can go stale, and a read through to
it finds nothing.

**Consistency.** Each overlay row records its consistency:
- **`live_parent`** (built): a read-through serves the parent's current object, so parent
  writes made after T show through.
- **`as_of`** (built, amendment 2026-11-14): for parents whose placement supports
  versioning (today S3 and GCS) with versioning observed on, a read-through resolves the
  parent version that was current at T. The gateway serves no other consistency, so a
  row it does not know reads as an empty branch.

**Amendment 2026-11-17: crons, event subscriptions and the object API.**
- A branch copies its parent's crons and event subscriptions paused, as a full clone does
  (ADR-20261104120000 amendments 2026-11-12 and 2026-11-14): disabled, `clone_paused` when
  the parent ran them. `gregale env resume-automation <branch>` turns those on for the
  branch alone. Copied crons count against the plan's cron limits when copied, as every
  cron does, so a branch whose copies would pass a limit is refused with the cron limit
  error. Deleting or resetting the branch deletes its crons and subscriptions with the
  environment.
- apid's object listing (`GET /v1/apps/{slug}/buckets/{bucket}/objects`, console and CLI
  object commands) lists a branch bucket as the gateway serves it: the merge (tombstones,
  `as_of`, emptied prefixes) moved to `pkg/objectoverlay`, which both use. Each object read
  from the parent carries `from_parent: true`. Every provider request counts against the
  branch bucket, as a gateway read-through does. Reading or downloading a parent object
  still goes through the gateway: apid presigns only the branch bucket's own objects.

**Amendment 2026-11-17: emptied prefixes.** A delimited listing showed a parent common
prefix whose keys the branch had all deleted and, under `as_of`, one holding only keys
written after T. The gateway now checks each parent prefix the branch does not list
itself before listing it: under `live_parent` a prefix with no tombstone under it lists
at once (the parent listed it, so it holds a current object); otherwise one parent
listing of the prefix (at T for `as_of`) must hold a key the branch has not deleted. A
prefix that listing cannot decide (more than one provider listing of tombstoned or
later keys) still lists. One page checks at most 16 prefixes and then ends with a
continuation token, as a page cut at a provider horizon does. Tombstone lookups are
batched, so a source listing longer than one lookup (an `as_of` listing reads whole
provider pages) no longer answers 503.

**Amendment 2026-11-14: `as_of` and copy-through.**
- *Which consistency.* apid picks it when it records the overlay: `as_of` when the
  parent bucket's versioning is observed `Enabled`, its state is `ready` and its
  propagation window is over, so every version from T on is kept; `live_parent`
  otherwise. A retry keeps the consistency the first attempt recorded. The branch's own
  view (`GET .../environments/{branch}/branch`, `gregale environment branch --status`)
  reports each bucket's consistency and, for `as_of`, the instant it reads at.
- *Reads.* For a key the branch does not hold, the gateway lists the parent's versions
  of that key and serves the newest one written at or before T, through a versioned
  read. A key written after T, deleted at T, or whose version at T a lifecycle rule has
  since removed reads as missing (404). Of two versions with the same timestamp the one
  the provider marks latest wins, and otherwise a delete marker, so a tie never revives
  a deleted key. A parent whose provider cannot list or read versions answers 503: an
  `as_of` branch never falls back to the parent's current data.
- *Listing.* The parent side of a merged page comes from the parent's version listing,
  each key decided only once all its versions are in (a provider page may split a
  key's versions). One request reads at most 8 provider pages of 1,000 versions; a key
  with more versions than that, or a stretch that long with nothing at T, answers 503 or
  returns a shorter page with a continuation token.
- *Copy-through.* A copy in the branch bucket whose source key the branch does not hold
  and has not deleted copies from the parent, server side: the current object under
  `live_parent`, the version at T (pinned by version ID) under `as_of`. The authority
  is an ordinary copy grant on the parent bucket (ADR-562), which apid gives each
  write-capable credential it binds to the branch bucket, so the copy-receipt checks and
  database trigger are unchanged. The provider copies only within one backend, which a
  branch bucket shares with its parent; elsewhere, and for a credential without a grant
  (one the customer made later on the branch bucket), the copy answers the branch's own
  404 as before.
- *Accepted edge.* The grant is an ordinary copy grant, so a branch credential can also
  name the parent bucket by its UUID as an explicit copy source. That copies the
  parent's current objects, including keys the branch deleted and writes made after T.
  It reaches only data the branch's own credential could already read through its
  binding's parent, in the same account; isolation of the parent from the branch's
  writes is unchanged.

**Cleanup.** The branch owns each overlay bucket through
`project_environment_branch_buckets`, written before the bucket is reserved. After the
branch is gone, the reconciler revokes the bucket's credentials, empties and deletes it
(an environment-clone bucket is always emptied on delete) and drops its overlay and
tombstones. A bucket reserved before its row recorded it is found by its deterministic
name, which includes the branch environment's ID, so a branch re-created with the same
slug never adopts its predecessor's bucket.

**Direct-to-provider presigning.** It stays refused for overlay buckets. Today the one
direct path is job-artifact download (`pkg/apid/apidserver/job_managed_objects.go`).
Overlay data must always pass through the gateway.

### 6. Networking and identity are scoped to the branch

A branch is a project environment whose deployments run under the branch's scope, so
the stage-isolation fixes apply to it unchanged. Each keys on the caller deployment's
scope, which for a branch is its slug: never `default` (reserved for every environment)
or `production` (refused for branches).
- **Service calls and DNS** (#6034). A service call resolves to the target's deployment
  in the caller's environment. A branch has one for every parent workload (section 2), so
  branch calls stay in the branch. A branch caller whose target has no branch deployment
  is refused, not sent to production. PR previews keep their separate-app namespace; a
  branch needs none.
- **Private networks** (decided 2026-11-07: off by default, opt-in join). An attachment is
  per app, and vmmd applies an app's attachment to every live instance of the app, at boot
  and on every replay. Slice 4 therefore kept branches and attached workloads out of the
  same project. As built now, they share it:
  - A branch has `private_networks`, `off` (the default) or `join`, set at creation and
    never changed (`project_environment_branches.private_networks`). Only a live branch
    may join (a CHECK and the API refuse `join` for contained and simulated branches).
  - **Authority.** vmmd reads the mode with the branch egress policy it already reads on
    every wake (section 7), so a request cannot waive it, and caches it per deployment.
    For a branch that stays off, it drops the app's attachment from the wake before the
    network is prepared, and marks the instance `PrivateNetworkExcluded`. Both replays of
    an app's attachment (`UpdatePrivateNetwork*`, `UpdatePrivateNetworkAttachment*`) skip
    excluded instances, and vmmd adoption carries the mark. A branch workload that calls
    a private peer then fails instead of reaching production.
  - **Join.** A joined branch instance gets a member address of its own
    (ADR-20261104000101). It never owns the app's service address: schedd marks every
    non-production deployment `StaticEgressExcluded`, which makes it ineligible. It can
    reach the parent's private peers, including production's, so joining is a
    deliberate choice.
  - **Rollout.** The refusals are gone on both sides. Environment branches stay off
    (`environment_branches_enabled`) until every serving vmmd runs this release: an
    older vmmd would attach every branch instance.
  - **Evidence.** `TestEnvironmentBranchInstancesStayOffPrivateNetworksUnlessJoined` runs
    real wakes and both replays through vmmd's manager with the private network member
    store. The policy authority is the one `test-metal` proved for slice 6a. No metal
    harness runs private networks yet (no fabric or connector), so a guest-level proof
    waits for one.
  - A copy of each network per branch (its own VXLAN and service addresses) remains a
    possible later step.
- **Egress identity** (#6044). Only a production-lane deployment gets the app's static
  egress IP, so branches leave through shared egress. The egress allowlist comes with the
  per-environment workload settings.
- **Workload identity** (#6044). Tokens carry the caller's environment, so cloud trust
  policies can tell a branch from production. Outbound integrations refuse every
  non-production environment, branches included.

`environment_branches_enabled` stays off until #6034 and #6044 merge.
- **Credentials.**
  - Every managed binding in a branch gets fresh credentials for the branch's own
    database or overlay bucket, never the parent's.
  - Customer secrets are copied as values, as `environment create --from` does today.
  - Access to a branch is project access, the same as for a stage.

### 7. Egress and side effects: live by default, containment by opt-in

- **`live`** (default) behaves like a stage:
  - outbound traffic is real;
  - crons don't fire;
  - queue consumers stay inactive;
  - workflows stay production-only;
  - inbound webhooks and event subscriptions keep going to production. Their tables are
    keyed by app and have no environment.

  A branch receives only traffic addressed to its own hostnames.
- **`contained`** gives branch instances no outbound traffic except to platform services in
  the branch. As built in slice 6a, it is its own profile, not the rehearsal network: a
  rehearsal run is keyed by app and authorizes through run membership, while a branch shares
  its app with production.
  - **Authority.** vmmd reads every app wake's policy from the deployment it boots
    (deployment scope, then the project environment, then `egress_mode`). A request field
    can only ask for containment, never waive it. A deployment whose environment is gone
    is refused, since it may be a contained branch deleted mid-wake. Uncontained answers
    are cached per deployment, because a deployment's scope and its branch's egress never
    change. schedd asks for the profile (`AppSpec.environment_branch_contained`) and
    destroys a runtime that does not echo it (`WakeResponse.environment_branch_contained`).
    An older vmmd ignores the field, so it never serves a contained branch.
  - **Enforcement.** A separate `inet gregale_branch` table has a forward hook at priority
    -10 with policy drop. It admits connection replies, published ingress, the bridge's
    canonical service proxy (TCP 10081, which resolves a branch caller's targets inside the
    branch, #6034), the bridge resolver (port 53), and the `branch_db` set. The
    `branch_db` set holds IPv4 address and port pairs of the managed databases bound in the
    branch's scope. vmmd adds them only when the guest resolves one of those names:
    `AllowResolvedEgressRequest.name`, matched against
    `EnvironmentBranchDatabaseEndpoints`. A nameless answer from an older resolver adds
    nothing. The table is installed in the same atomic nft transaction as the ordinary
    rules, before guest execution. It is rebuilt by flushing its chain, never the table,
    so a re-render keeps the set. Resident resumes recheck the policy and reinstall the
    profile, and adoption refuses a contained guest. The ordinary chains still apply after
    it, so the profile can only narrow them. IPv6 has no exception.
  - **Host-mediated channels.** The outbound relay, workload identity tokens and event
    publishing are refused (`ErrEnvironmentBranchExternalActionDenied`): IP policy cannot
    constrain a vsock channel.
  - **Object storage (slice 6c, decided 2026-11-07): the bridge object relay.** Overlay
    buckets are served by the shared public S3 gateway, and opening a route to it would
    let a production key compiled into the build through. A contained branch reaches its
    buckets through a relay on the node instead:
    - gatewayd-internal listens on bridge TCP 10085. Both netns chains admit that port
      for contained guests only; no other guest has a use for it.
    - The guest resolver answers `objects.gregale` (outside `svc.gregale`, so no workload
      can take it) with the node's bridge address, so the name follows a restored guest
      to any node. The branch's bucket bindings name `http://objects.gregale:10085`.
    - The relay resolves the caller's deployment from its bridge source address, as the
      service proxy does, and requires a contained or simulated branch. It reads the
      access key ID from the SigV4 `Authorization` header or the presigned
      `X-Amz-Credential`, and forwards only a key bound to one of that environment's own
      overlay buckets (`EnvironmentBranchObjectCredentialAllowed`). It refuses unsigned
      requests, upload grants and requests that carry both kinds of key.
    - It forwards the request unchanged, Host included, to the node's loopback
      s3-gatewayd. s3-gatewayd accepts the relay host only from a loopback peer and
      verifies the signature as usual, so the relay holds no secret and cannot widen a
      key. Reads through to the parent (`live_parent`) work as for a live branch.
    - Rollout: the state layer keeps refusing (409
      `environment_branch_contained_objects_unsupported`) unless apid runs with
      `FAAS_ENVIRONMENT_BRANCH_CONTAINED_OBJECTS=1`. Set it once every serving
      gatewayd-internal, vmmd and s3-gatewayd runs this release. A node whose s3-gatewayd
      is unreachable answers 502.
  - **Refused combinations.** Rehearsal enrollment, static egress, managed native
    admission, the build/export and disposable-execution modes, and a runtime without
    atomic nft transactions.
  - **Rollout.** apid accepts `egress: contained` only with
    `FAAS_ENVIRONMENT_BRANCH_CONTAINMENT=1`. Set it once every serving vmmd, schedd and
    gatewayd-internal runs this release, and `test-metal` has passed on the native host.
    Leaving the gate off later does not remove enforcement from existing contained
    branches.
  - **Known limit.** The bridge resolver still forwards public lookups, so DNS queries
    leave the node. Containment is about side effects, not adversarial exfiltration.
- **`simulated`** is `contained` plus the rehearsal simulation broker (HTTP and Resend
  today) and side-effect capture: events, queue messages, webhooks and mail are recorded,
  not sent. `gregale test rehearse` can then target a branch.

  **Slice 6b design (decided 2026-11-04): rehearsal twins, not a branch-keyed run.** All
  rehearsal policy hangs off one `scenario_test_action_policies` row per app, and about 81
  schema references (mostly triggers and joins on `app_id`, over tables with no
  deployment scope) assume it. A branch shares its app with production, so a second,
  branch-scoped row would let a missed join count or capture production traffic into the
  branch's run. Instead:
  - A `simulated` branch's own instances get the `contained` profile (6a), unchanged.
  - **Seeding.** `POST /v1/dev/sessions/{project}/seed` makes a rehearsal member, a
    dev-session app for the run (`devSessionSlug(account, project, run)`), from one
    workload of a `simulated` branch. The member gets a deployment that reuses the
    branch deployment's built artifact (the same rootfs key, digest and sidecar layers;
    layer GC counts the new reference, and the layer signature is not bound to an app),
    plus the branch's non-managed variables and secrets. It then goes through the
    ordinary prime: one boot and a snapshot. No source is built.
  - **Managed data.** Managed PostgreSQL and object-storage bindings are not copied.
    Rehearsal members cannot hold real managed bindings (`ErrScenarioManagedBindings`),
    so the recipe declares isolated `postgres`/`objects` fixtures. A twin never touches
    the branch's copies, nor the parent's data.
  - **Rehearse.** A recipe service may name `from_branch: <environment>` instead of a
    source. The runner seeds that member instead of deploying source, then registers the
    run as today. Fixtures, the simulation broker, captured events, queue messages,
    webhooks and mail, and the sealed action inventory all stay keyed by the twin's own
    app, so no rehearsal query changes and production can never match.
  - **Gate.** `simulated` uses the same operator gate as `contained`, and seeding also
    needs the rehearsal gates the run itself requires (network containment and action
    simulation).

### 8. Lifecycle, limits and billing

- **Expiry and deletion.**
  - A sweeper deletes a branch at `expires_at`.
  - Deletion removes deployments and instances, branch databases (through the provider's
    restore-creation delete), overlay objects and tombstones, credentials, secrets and
    release-set pins. It ends with a registry probe that finds nothing left.
  - Project delete stays refused while non-production environments exist (#6037).
- **Limits** (`pkg/api/limits.go`):
  - `EnvironmentBranches` (live branches per account): Free 1, Hobby 2, Pro 5, Scale 20,
    the same as preview environments. A branch boots nothing until called, so the cap
    bounds rows and parked deployments, not running compute;
  - `EnvironmentBranchMaxDepth` = 2;
  - `EnvironmentBranchDefaultTTL` 7 days, `EnvironmentBranchMinTTL` 1 hour,
    `EnvironmentBranchMaxTTL` 30 days;
  - copies use the PostgreSQL branch allowance (`ManagedPostgresBranchesMax`), see Accounting.
- **Lifecycle** (amended 2026-11-12, owner decisions). A branch has its own view and
  lifecycle under `/v1/projects/{slug}/environments/{branch}/branch`:
  - `GET` reports the branch, the database copies it owns and each workload with its URL;
  - `POST .../extend` moves the expiry to now plus a TTL. A branch lives at most
    `EnvironmentBranchMaxTTL` (30 days) after its creation; a branch with database copies at
    most `EnvironmentBranchWithDatabasesMaxLifetime` (7 days), so its copies stay in the
    PostgreSQL branch allowance. The copies' expiry moves first
    (`managedpostgres.Service.MoveBranchExpiry`, compare-and-set on the old expiry), then the
    branch's. A branch whose data is pending is refused: its copies' TTL is fixed from the
    expiry when they are made, and a retry must adopt the same copy;
  - `POST .../reset` deletes the branch and creates it again from its parent with its slug,
    egress, private-network mode and lifetime. The environment gets a new ID: reusing an ID
    after a delete would let about 20 tables keyed by environment ID without a cascading
    foreign key (workload heads, queue bindings, runtime proofs, …) carry the old branch's
    state into the new one.
- **Stable branch URLs** (amended 2026-11-12, owner decision: opaque but stable, branches
  only). A branch holds a slot, `project_environment_branches.slot_id`, a UUIDv5 of the
  project ID and the branch slug (`state.EnvironmentBranchSlotID`), unique while the branch
  exists. A workload's `url` is `env-<slot>-<app>` in the same 57-character shape as the
  environment host, so it needs no new DNS name, certificate or allocation table; a branch
  deleted and made again under its name (reset, or by hand) holds the same slot, so its URLs
  survive. `ProjectEnvironmentByID`, and the gateway snapshot query `ReadPublicHostEnvironment`,
  fall back from an environment ID to the branch holding that slot; v5 slots never collide
  with v4 environment IDs. `environment_url` keeps the incarnation's own host. Branches made
  before the column have no slot and keep their environment URL. The gateway caches edge
  rules by host, so for a short time after a reset a slot host may apply the old
  incarnation's rules; they are the parent's rules copied at both creations. The dev bridge
  takes environment hosts only.
- **Organizations** (amended 2026-11-12, owner decision). Company projects branch through
  the reviewed project-access table (`pkg/apid/projectaccess/routes.go`):
  - listing branches needs the read action; creating one needs the configure action
    (Owner, Admin, Developer);
  - a branch copies its parent's configuration and secrets into an unprotected environment
    a developer may deploy to, so branching a protected environment other than production
    also needs the approve action (Owner, Admin). Production is exempt, as it is for
    releases (ADR-20261019071733 amendment 9): a developer already deploys to it;
  - deleting a branch needs the configure action; deleting any other environment still
    needs the delete action;
  - the branch data reconciler resolves the project's resource owner, so a company that
    owns its resources gets its copies under the organization's account and ownership.
- **Billing.** Instance-seconds bill as usual. Branch databases are metered by managed
  PostgreSQL and overlay bytes by the S3 gateway. Data inherited from the parent is never
  billed twice.
- **Diff and promote.** `environment diff` and `environment promote --from <branch>` work
  as they do for stages, on config and release sets only. Data is never promoted.
- **Gating.** apid runtime key `environment_branches_enabled` (default off), productcap
  `environment-branches` (`internal`, then `preview`), and the CLI hidden until admitted,
  as `fullclone.go` does for full clones.

- *Amendment 2026-12-15 (owner decision): beta on paid plans.* Environment branches move
  from `internal` to `beta` for Hobby, Pro and Scale; Free stays out of the beta. The
  release is the `environment-branches` capability flag with a plan rule for those plans,
  set by an operator after the release that carries this change; the
  `environment_branches_enabled` runtime switch stays the platform kill switch, and apid
  hides the capability from the account view while it is off. The CLI shows
  `environment branch` unless that view hides it; `FAAS_ENVIRONMENT_BRANCHES_ENABLED=0`
  hides it everywhere. Evidence on prod: `TestEnvironmentBranches` (2026-12-10, all pass),
  and on rc.405 (2026-12-15) `TestEnvironmentBranchData` (11/11) and `TestEnvironmentBranchPRPreviews` (7/7).
  Plan limits: Hobby 2, Pro 5, Scale 20 branches at once; Free 0, so Free is refused in
  code whatever the flags say (beta maturity alone would default the flag on for every
  plan). `environment-branches` is a child of `environments`, which is still preview: an
  account sees branches only while both flags are on for it, so the rollout releases
  `environments` to the same plans.
- *Amendment 2026-12-22 (owner decision): Free gets one short-lived branch.* The beta
  opens to Free with rules in `pkg/api/limits.go`:
  - one branch at a time (`EnvironmentBranches` 1), at most 24 hours after its creation
    (`EnvironmentBranchMaxHours` 24, also Free's default TTL). A reset starts a new 24 hours;
  - no data (`EnvironmentBranchDataAllowed` false): a parent that binds managed PostgreSQL
    or object storage is refused with `environment_branch_managed_data_unsupported`, in the creating
    transaction. A reset checks first, before it deletes the branch, so an account that
    moved to Free keeps a branch it can no longer make;
  - no crons (`EnvironmentBranchCronsAllowed` false). A paused copy counts against the
    cron limit, which is one on Free, so a project with a cron could never be branched;
  - pull requests keep app previews (`EnvironmentBranchPRPreviewsAllowed` false), with no
    reason on the check run, so a pull request never takes the only branch;
  - no other environments (`ProjectEnvironmentsAllowed` false). Showing branches needs the
    parent `environments` flag on for Free, which also opens environment creation. Schedd
    counts `max_concurrency` per environment and environments have no count limit, so
    without this a Free account could multiply its one instance. Creating or full-cloning
    one answers `plan_feature_gated`.
  On every plan a reset also counts the account's branches before it deletes one, a move
  that shortens a branch is never refused by a smaller plan's lifetime, and a branch cannot
  be protected: a protected environment is never deleted, so protection would have kept a
  branch past its expiry. The delete ignores the flag on a branch that already has it.
  A Free app and its branch can each run one instance; both are metered against the plan's
  included GB-hours. This replaces the 2026-12-15 rule that Free has no branches. After the
  release that carries it, an operator adds `free` to the plan rules of both flags.

### 9. Slices

| Slice | Delivers | Acceptance |
|---|---|---|
| 0 | Prerequisites: #6034, #6037, #6044 merged; the clone-database cleanup fixes (E1/E2 from the 2026-10-30 stage audit) merged. | Already tracked. |
| 1 | Branch primitive: schema, create/list/delete, TTL sweeper, config copy, unprimed artifact deployments, cold boot on first request, limits, gate. | Create p99 < 100 ms apid-side. First request cold-boots with no build row. Parent deployments, traffic and snapshots unchanged. Delete leaves nothing. |
| 2 | PostgreSQL branches: branch data reconciler (restore at T, bind into the branch, data-gated activation), orphaned-copy deletion. Copies sit in the PostgreSQL branch allowance (amended 2026-11-12). | The copy is restored at T and bound with new credentials. Workloads stay dark until it exists. The copy and its binding are gone after delete. |
| 3 | Overlay buckets with `live_parent` consistency, created by the branch data reconciler; overlay-bucket cleanup. `as_of` and copy-through followed (amendment 2026-11-14). | Read-through, write isolation, tombstones, merged listing. Parent unchanged. Nothing copied at branch time. The bucket and its credential are gone after delete. |
| 4 | Network and identity scoping. Service calls, egress and identity come from #6034 and #6044, which key on the deployment scope. Built here: branches and private networks refuse each other per project. Branch instances without the parent's attachments are a follow-up. | A branch caller never reaches a production service or private network. |
| 5 | Restore with a new identity (opt-in) from a lazily made credential-free capture of the parent deployment (section 3). Splits into 5a, the capture (placeholder managed secrets, `branch-capture` identity, its own `environment_branch_captures` table that production lookups cannot read), and 5b, the restore (tmpfs identity file, digest acknowledgement, lineage checks). Both need `test-metal`. | No real parent credential in any memory a branch restores. Production never restores a credential-free capture. Identity digest acknowledged; a wrong or missing digest cold-boots. |
| 6 | `contained` and `simulated` egress. Branches share projects with private networks (section 6): off by default, `join` by opt-in. 6a (built): the contained profile, its authority and the operator gate (section 7). 6b (built): `simulated` through seeded rehearsal twins (section 7): `POST /v1/dev/sessions/{project}/seed` and `from_branch` in `gregale test rehearse`. 6c (built): contained branches with object storage, through the bridge object relay (section 7). | 6a: public TCP and non-branch bridge ports are dropped while the service proxy, resolver and the branch's own database are reached, after resets too (`TestMetalEnvironmentBranchContainedProfile`). 6b: a twin boots the branch's build with no source build and serves the branch's values (`TestEnvironmentBranchSeedTwinMetal`); the run itself is covered by the rehearsal native acceptance. 6c: a contained branch guest reads and writes its overlay bucket through the relay, while a parent key is refused at the relay and the public gateway stays unreachable (`TestEnvironmentBranchContainedObjectsMetal`). |

## Consequences

- Branch creation costs one transaction. Each layer pays its own cost on first use, and
  only for apps that are actually called: a cold boot, a Neon branch, overlay misses.
- ADR-590 full clones stay. They give long-lived, fully primed, data-copied stages. A
  branch gives speed and pays at first use.
- PR previews can later become branches of production, one per pull request. That needs
  its own ADR.
- The opt-in restore path adds an app contract (`after_restore.identity: reload`). Until an app
  adopts it, its first wake in a branch is a cold boot.
- An overlay on an unversioned parent bucket is not point-in-time. The API reports this
  per bucket, so nobody mistakes `live_parent` for a snapshot.
- Sub-second branch-ready *data* needs Gregale-run copy-on-write PostgreSQL. With Neon,
  creating the branch takes milliseconds, but the first query waits for the provider.

## Alternatives considered

- **Make ADR-590 full clones faster.** Its guarantees are its cost: everything primed and
  every data point settled before publication. Rejected for branches; kept for stages.
- **Restore the parent's capture without an app contract.** The restored process keeps
  the parent's env, including its database URLs. Rejected: a branch could write to
  production.
- **Identity-free captures for app code, like ADR-171's sanitized runtime snapshots.**
  Apps read config at import time, so there is no generic capture point before identity
  enters. Rejected for app workloads.
- **Copy object data eagerly** (the environment-clone manifest copy). Cost grows with
  the data. Rejected for branches.
- **Gregale's own copy-on-write PostgreSQL first.** The owner chose Neon now; the
  `BranchProvider` interface keeps that option open.
- **Contained egress by default.** The owner chose `live`, like staging. Containment and
  simulation are opt-in.
- **`environment fork` or `environment create --lazy`.** `fork` already names ADR-732's
  quarantined debug instances. A flag hides the primitive. The owner chose
  `environment branch`.
