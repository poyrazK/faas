# ADR-590 · Complete project-environment clones and qualified promotion

- **Status:** proposed
- **Date:** 2026-09-29
- **Decision:** A complete clone captures one immutable, effective project-environment revision, recreates every workload and its selected artifact in a new environment, and prepares isolated point-in-time managed data. A qualified promotion carries the tested artifact and logical configuration revision to its target while preserving the target's live data and target-specific physical identities.
- **Why:** `env create --from` currently copies scoped values and selected policies but does not create live deployments. Many app controls remain on the shared `apps` row. Promotion copies artifacts and, optionally, the project config JSON; it does not carry the rest of the tested effective state. A successful clone or promotion must never imply parity that the platform cannot prove.
- **Consequences:** A clone and a promotion become durable, resumable operations with complete resource inventories, hashes, readiness gates, explicit substitutions, and rollback receipts. Existing partial clone and release-only promotion remain available during migration; the complete mode fails closed until every resource in its inventory has an implemented strategy.
- **Rejected alternatives:** Copying mutable database rows without a snapshot can mix versions. Reusing production database or bucket identities makes staging writes affect production. Copying staging data back to production can discard production writes. Treating application-wide settings as equal across environments can make a staging edit change production before promotion.

## Contract

`gregale env create staging --from production --full --wait` creates a usable,
independent staging environment from one source revision. Its receipt includes
the source revision, every copied or remapped resource, data capture points,
and a completeness result. The command succeeds only when the stage is ready.
An unsupported or uncloneable resource is a named blocker, never a silent skip.

`gregale projects environments promote PROJECT --from staging --to production
--full --wait` previews and applies the exact qualified logical revision. It
rechecks source and target generations and the qualification receipt before
preparing target resources or moving traffic. The result records each applied,
preserved, or substituted setting and the previous production revision for
rollback. A post-cutover verification failure triggers the fenced rollback.

The operation is project-wide: one selected artifact and one effective
configuration per workload, plus project-level routing and dependencies. New
mutable customer-facing settings must declare clone, diff, qualification,
promotion, and rollback behavior in a coverage registry. CI rejects a new
setting with no policy. The effective-state API and the clone receipt expose
the same inventory, so a resource cannot be omitted from both by accident.

## Environment ownership

Application identity remains stable across environments. Mutable runtime
behavior is resolved from a versioned `(project_environment_id, app_id)`
workload specification before build, wake, scheduling, and routing. Existing
unscoped app writes resolve to the production environment for compatibility.
The selected effective specification includes compute and scaling, runtime and
health, ingress and egress, routes and edge actions, sidecars, triggers,
bindings, alerts, environment variables, and customer secrets. It records
which values are inherited or explicitly owned; a complete clone materializes
inherited values so later source edits cannot alter the target.

The current non-secret project config JSON is a versioned plan identity. It
must be connected to runtime behavior through typed settings or named
environment variables before a change to it counts as a tested runtime change.
The revision hash covers the canonical effective settings and immutable
artifact identities. Secret values never appear in state/diff/receipt output;
the hash uses secret revision identities and keyed fingerprints.

## Clone and data capture

Clone starts from a database snapshot of the source environment revision and
active release set. Target deployment rows reuse immutable source artifacts
without rebuilding. The target release set is published only after all target
workloads are ready and every resource clone has been verified. Until then its
stable environment URLs return not-ready rather than falling through to the
source or ordinary application route.

Managed PostgreSQL is restored into a new database at a recorded recovery
point. Object storage is copied into a new bucket from a durable manifest of
source object versions/generations, with size and checksum verification. A
live `ListObjects` plus copy-by-key loop does not meet the point-in-time
contract. The provider must support version-addressed reads/copies or the
clone fails before it is advertised as complete. Cross-resource consistency
requires a source write barrier or application checkpoint while the PostgreSQL
recovery point and object manifest are captured. The barrier can be released
after immutable capture identities are secured; bulk copying is asynchronous.

Customer secrets are resealed for the target scope. Managed credentials are
new and refer only to the isolated target resources. External integrations
and unique hostnames use explicit logical-to-physical mappings. A staging URL
is generated automatically; a production custom domain is never claimed by
both environments. Missing mappings are blockers. Stage data is test data and
is never copied back during promotion.

## Qualification, promotion, and rollback

Qualification runs health and smoke checks against every member of one active
release set and records the complete effective-revision hash, data-clone
receipt, and target mapping requirements. Any relevant edit invalidates it.
For each logical binding, promotion either preserves an existing production
resource or prepares a compatible production resource; it never imports the
staging database or bucket ID. Customer secrets have explicit `promote` or
`target-preserve` policy, and generated credentials always resolve at the
target. The preview shows these decisions without revealing values.

Production schema changes use a compatible migration step before cutover.
The platform fences mutations with compare-and-swap on both environment
generations. It prepares target-scoped deployments and configuration, checks
readiness, then atomically switches the release graph and effective-config
pointer. Rollback restores both pointers together and leaves production data
at its current state. Operations are idempotent and retain a durable status
and compensation ledger for retries and cleanup.

## Acceptance

The production-shaped acceptance path must: clone a multi-workload project
with PostgreSQL and object storage while production writes continue; prove the
captured data point and isolation; change one setting of each supported kind
in staging; prove production is unchanged; qualify the exact staging revision;
promote in one command; prove the intended settings and artifacts changed in
production while production data was preserved; and roll back code and config.
Mutation races, failed resource preparation, stale qualification, unsupported
providers, and cleanup retries must fail closed. The native x86_64 KVM lane
must exercise actual deployment, wake, and route behavior.

## Implementation progress

The complete command contract above is not available yet. Implemented building
blocks are durable fenced clone operations, version-pinned S3/GCS manifests,
verified resumable object copies, and immutable environment workload settings.
The workload field registry assigns every `App` field a copy, remap, identity,
or operational disposition; it does not yet cover every related resource table.

The existing environment clone transaction now materializes independent desired
workload settings. New deployments pin their settings in the deployment create
transaction. Build/image processing, explicit scheduler admission, prime,
migration, park, task execution, environment URLs, deployment previews and
aliases resolve the pinned configuration. Declared-route edits advance the
desired revision, and the gateway uses the route revision pinned to a deployment.
Legacy deployments without a pin retain the pre-existing App behavior.

`GET/PATCH /v1/apps/{slug}?environment=staging` and the CLI's
`app [scale] --environment staging` support desired configuration edits.
Revision headers fence concurrent CLI edits, and direct app settings edits to
protected environments are rejected. Production App fields remain a compatibility
projection: workload configuration promotion updates that projection atomically,
and ordinary App edits advance an existing production desired head.

Remaining work includes a complete source inventory and consistent capture
barrier, independent data-resource publication proofs, complete compensation,
environment ownership of the remaining policies/triggers/integrations,
scope-specific capacity and
reconciliation, source-manifest/reconcile writes, and qualification plus atomic
promotion/rollback of the complete effective state. Production ingress still
needs request-specific settings for retained release/revision selections. Native x86_64 KVM
acceptance remains required; the current local checks use store integration
tests and scheduler/gateway fakes on macOS.

### Qualification configuration fence (2026-09-29)

Qualification state and receipts now include per-workload runtime configuration
hashes. The CLI captures these before probing exact deployment previews. Receipt
creation rejects a desired revision that differs from the deployed pin, and
promotion publication rechecks the latest receipt, source graph, workload hashes,
project configuration, and secret revisions in the cutover transaction. Legacy
receipts without workload hashes are accepted only while the environment has no
owned workload settings. New clients fingerprint legacy settings as well.

The MemStore and real PostgreSQL contracts exercise caller mutation, missing
fingerprints, desired edits during probes, and a source edit after qualification
but before publication; the rejected publication leaves the target graph intact.
API/CLI qualification checks and OpenAPI compliance pass. These checks do not
establish full clone readiness or native VM lifecycle acceptance.

### Workload configuration promotion (2026-09-29)

Promotions with `sync_config` fingerprint the exact source deployment settings,
the target desired configuration, and the configuration after target placement
is preserved. These hashes participate in preview/approval identity; an unchanged
artifact with changed settings is an update. Preparation inserts an immutable
target revision and deployment pin without advancing its desired head. The prior
head and fallback settings are persisted, and an unpinned legacy target deployment
is frozen before the production App projection changes.

Release activation switches the prepared heads and production projection in the
same transaction as the graph and project configuration. Rollback restores the
captured head or legacy fallback and projection in its graph transaction. Both
operations compare the exact expected head and configuration hash. Ordinary App
updates synchronize an existing production head; deployment pins stay immutable.
Revisions are allocated from retained history, including prepared revisions, so
rollback to a lower head does not reuse revision numbers. Preparation, publication,
and rollback retries reuse durable identities. Target static egress and overflow
placement are retained; these operations do not write managed data bindings.

The focused MemStore and PostgreSQL contracts verify preparation isolation,
configuration projection, retained legacy releases, retries, revision allocation,
rollback, and refusal to overwrite concurrent production edits. The API covers a
configuration-only promotion and rollback using the same artifact, with protected
approval and qualification, plus reconstruction after cutover. The complete state
package binary exceeded local disk capacity during concurrent unrelated builds;
its existing stage test files were also run unchanged through a small temporary
harness against the real stores. This is focused evidence, not full-suite or native
VM acceptance. Remaining full-clone gaps listed above still apply.

### Production routing isolation (2026-09-29)

Ordinary ingress weights, quarantine checks, and companion routes now select
only named production or legacy default deployments. Serving legacy default
traffic survives dark preparation in named production; named production takes
precedence once it serves traffic. Stage deployments remain available in exact
deployment target sets, but cannot acquire implicit default weights on cache
hydration. An authoritative empty production set stays empty, and first ordinary
host lookup hydrates stored weights before it can route.

Exact deployment routes retain their own settings without replacing the app-ID
production cache. Their companion routes also work for zero-traffic candidates.
Focused gateway and daemon contracts cover stage-only apps, preparation and
cutover, out-of-band stage wakes, cache eviction and failed-read retry, quarantine,
sidecars, and interleaved production/preview settings. Request-specific retained
release settings and scope-specific capacity/reconciliation still require work.

### Production wake selection (2026-09-29)

Gateway scope filtering and scheduler default selection share one production
lane policy. An unscoped scheduler wake honors the active production graph;
without a graph it selects serving named production or legacy default traffic.
Stage-only and dark-only deployments cannot become production implicitly.
Running-instance reuse is limited to the selected deployment, including explicit
stage and retained-release wakes. Fast-path port and provenance come from that
instance's deployment, and its execution mode is checked against pinned settings.
Legacy migration fallback, production warm-pool snapshot selection, and cron's
missing-production check use the same resolver. Warm-pool restore reads pinned
settings for its selected deployment.

The MemStore and PostgreSQL selection contracts cover legacy preparation,
production cutover, stage-only apps, and a newer direct deployment after graph
publication. Scheduler fake lifecycle checks cover cross-scope running-instance
reuse, pinned stage execution mode, existing wake behavior, and warm pools.
Scope-specific admission ledgers, pool counts, reaper floors, and reconciliation
remain unfinished. These local checks do not replace native VM acceptance.

### Deployed runtime policy corrections (2026-10-05)

Ordinary production ingress now reads workload settings from the same active
production graph or serving lane selected by scheduler wakes. Slug, custom-domain,
and tenant-surface visibility checks use the deployed settings. Desired edits and
dark production candidates preserve the serving release's policy; exact previews
retain their own settings and ordinary traffic keeps its deployment weight table.
Production graph publication and activation changes invalidate the app cache in
the graph transaction, with a durable ledger entry for missed notifications.

Runtime resolution starts from the legacy App projection and then applies the
selected deployment's immutable settings. A deployment created before settings
pins existed continues to wake and prime with its original runtime values after
a desired-only edit. New builds still resolve the desired environment settings.

Worker reconciliation resolves each selected deployment's execution mode,
replica limits, scaling policy, and stop policy before changing any pool. Stage
pools retain their deployed policy after desired edits or production mode changes.
Regression coverage includes production cutover and cached graph changes, legacy
runtime fences, and independent worker pools. These corrections do not complete
request-specific retained-release settings or the full clone acceptance gates.

### Effective production values during cloning (2026-09-29)

Cloning production now selects variables, customer secrets, and managed bindings
from the namespace of the deployment actually serving each workload. An active
production graph takes precedence; otherwise named production traffic wins over
legacy default traffic. Undeployed workloads preserve explicitly configured
production values, falling back to default only when production has no values.
The two namespaces are never merged by key, and preview apps are excluded from
the logical project workload roster.

The API captures the workload/scope roster once and uses it for managed binding
preparation. Both stores recheck that roster before committing target state, so
a scope cutover or roster change rejects the clone. Focused MemStore and real
PostgreSQL contracts cover legacy/named/undeployed values, secrets, previews, and
cutover rejection. API contracts cover legacy managed bindings and binding-plan
scope reuse. The value fence below also rejects same-scope edits. Provider data
versions still require the durable source capture and barrier above.

### Shared database topology and retry ownership (2026-09-30)

Isolated binding preparation now restores each source database once per target
environment, preserving sharing across workloads while issuing distinct scoped
credentials for each binding. All database copies in a preparation use one
microsecond-precision recovery time. Retries adopt the recorded time from an
existing restore intent; incompatible provider identities, specs, or recovery
times reject preparation before further restore calls. One matching legacy
copy can be adopted. Multiple existing copies of a shared source are a blocker.

The restore service reports whether the caller reserved a new target, including
the reservation-race path. Compensation never acquires ownership of an adopted
copy. Environment cleanup recognizes both database-level and legacy app-level
names and revokes all bindings before deleting each owned database once.

Focused provider/service and API contracts cover shared topology, distinct
credentials, retry reuse, compensation ownership, mismatched captures, legacy
adoption, and cleanup without source mutation. A common recovery time does not
establish cross-provider application consistency; the source write barrier and
durable complete-clone orchestration remain required.

### Source value fingerprint and secret lifecycle (2026-09-30)

Clone preparation now captures the effective value-scope roster and a canonical
fingerprint of source variables, encrypted customer secrets, lifecycle classes,
secret revisions, and managed binding/credential identities. It returns only the
scopes and hash. Both stores compare that fingerprint before writing target
configuration; same-scope edits, deletion, rotation, or binding changes reject
the clone. Delivery observations and timestamps do not affect the fingerprint.
Other scopes and preview apps are excluded.

PostgreSQL capture and clone run at repeatable-read isolation, so the scope check,
fingerprint, quotas, and copied rows observe one database snapshot. Source row
lock serialization failures surface as conflicts. The copy retains ephemeral
secret classes as well as customer revision identities; a clone cannot silently
make an ephemeral secret eligible for persistent VM snapshots.

Focused MemStore and real PostgreSQL contracts cover stable captures, irrelevant
scope changes, variable edits/deletions, secret rotation, and lifecycle class
preservation. The API verifies rejection after source edits during preparation,
compensation of the new data copy/credentials, and preservation of an existing
stage. API environment/qualification/promotion and OpenAPI checks pass locally.
This is an optimistic preparation fence, not the complete environment revision
or durable resource capture. Deployment artifacts, remaining settings/resources,
and the coordinated PostgreSQL/object-storage barrier still require integration.

Native acceptance has not run. A read-only check of the dedicated host configured
in `e2e-native.yml` failed because GCP reports its project suspended; restored
access or another designated native KVM host is required for that gate.

### Resource inventory and publication fences (2026-09-30)

Clone operation updates now retain every recorded resource identity. An assigned
source/version/capture point or target cannot be replaced or cleared. The roster
freezes after capture; later phases cannot add resources or erase them, including
compensation. Duplicate resource keys and unknown status values reject updates.
Declared resources must have a recognized strategy and a captured/ready status
before the operation can enter its copy phase.

Publication and readiness require the captured source revision marker, only
recognized resource strategies, every resource ready, and no operation error.
Physical data/workload resources require distinct source/target identities and a
capture/version identity. Object-storage resources must match all stored bucket
manifests, including the exact capture timestamp and manifest hash. Every entry
must have a persisted verified copy receipt; an omitted manifest, an incomplete
copy, or a claimed-ready bucket with no manifest rejects publication.

Focused MemStore and real PostgreSQL contracts exercise omitted/rebound resource
identities, duplicate keys, unsupported strategies, incomplete or missing object
manifests, exact nanosecond capture identities, error-bearing readiness, and
historical compensation receipts. Existing clone operation/object manifest
contracts also pass through the temporary focused runner, and API environment
contracts pass locally. The sqlc generation consistency check passes.

The store gates do not establish inventory coverage by themselves. The capture
worker must still enumerate the complete effective state, connect these operation
and object-copy primitives to resource preparation, and publish a ready deployment
graph. Those integration steps and native acceptance remain outstanding.

### Clone target ownership (2026-09-30)

All environment creation paths now honor active durable clone reservations.
PostgreSQL serializes reservation and environment creation on the project row;
MemStore uses its existing mutex. Only the owning operation in `copying`, at its
current revision, may materialize the isolated target. The operation row remains
locked through the target configuration transaction, fencing concurrent failure
or compensation. Shared-resource requests cannot use the full-clone owner path.

Focused MemStore and PostgreSQL contracts cover stale workers, unauthorized
creation, owner materialization and idempotent replay, plus concurrent creation
versus reservation races. These store contracts do not establish VM acceptance.

### Captured workload artifacts and atomic publication (2026-09-30)

The operation can now persist an immutable workload roster, selected source
artifacts, deployed settings, sidecar layers, and main/sidecar secret reload
opt-ins before provider copying. Capture retries adopt the stored revision;
later desired edits or source rollouts do not replace it. Configuration
materialization for an owning operation uses these captured deployed settings.
Nested JSON numbers retain their exact representation through persistence.
Source variable/secret and project-policy capture remain separate work.

Target deployment creation atomically attaches a fresh, zero-traffic deployment,
its configuration pin, cold-bootable rootfs and sidecar artifacts to the capture.
A retry reuses the original target. An internal API worker step submits durable
prime notifications to schedd and waits for every target to become live; it does
not rebuild source artifacts or copy production memory snapshots. This step is
not yet connected to a claim loop or public full-create API/CLI.

Publication verifies every workload receipt against its captured source and
attached target, live state, unchanged artifacts, desired head and deployment
pin, in addition to verified object-copy receipts. It atomically publishes the
target release graph and completes the operation. Generic operation updates
cannot advertise workloads ready without that graph. Stable environment hosts
return 503 during preparation, including before an edge route substitution;
preparation state cannot contaminate the shared production app cache. Exact
deployment preview routes remain available for readiness checks.

Focused MemStore and real PostgreSQL contracts verify source rollout isolation,
retry identities, sidecars/reload signals, pending/altered target rejection,
configuration races, atomic publication and replay. API handoff/retry and gateway
routing, cache and readiness contracts pass locally. sqlc regeneration is
consistent. The state contracts run through the existing temporary focused
runner because the full state test binary exceeded local disk capacity.
Native KVM acceptance remains outstanding. Full resource coverage, coordinated
data capture, artifact retention during long captures, physical setting remaps,
per-environment capacity and the one-command integration are still required.

### Durable clone worker leases (2026-09-30)

Both stores now support claiming, renewing and releasing clone work with delayed
retries and attempt counts. PostgreSQL owns its lease clock and skips locked
projects while retaining the project-before-operation lock order. A claim or
release increments the operation revision, so a previous owner's capture,
configuration materialization, deployment preparation and publication cannot
commit at its old revision. Expired claims reject clone mutations until takeover.
Renewal requires the current token, status and revision, and does not advance the
configuration fence or shorten a valid deadline. Terminal transitions revoke
the lease atomically, including release-graph publication. Worker tokens are
excluded from serialized lease status.

Focused MemStore and real PostgreSQL contracts cover competing replicas, expiry,
renewal, takeover, stale writes, retry delay, independent projects and locked
projects. The captured-workload publication contract also runs under a worker
lease. Existing operation, reservation, manifest and resource-publication fences
pass through the focused runner. sqlc regeneration is consistent.

These are queue primitives; the persistent API worker loop and public full-create
command still require integration. Provider calls must be bounded by the lease
and replay the frozen resource identities. Immutable object-copy receipts retain
their existing exact source-version/target verification checks; cancellation and
ownership of provider-side preparation remain part of the worker integration.

### Frozen project configuration (2026-09-30)

Workload capture now includes the source project configuration JSON in the same
store snapshot as the selected artifacts and deployed settings. Retry reads the
persisted capture, and owning target materialization copies it instead of the
latest source version. An absent source configuration materializes an explicit
empty target configuration. Public workload metadata exposes only its captured
configuration hash. The private workload hash authenticates the captured values
as well as the existing source version identity; JSONB numeric normalization does
not silently replace that identity.

Publication requires a matching project-configuration inventory receipt and
rechecks both the target version hash and actual stored values under the project
lock. Different values persisted under the same hash cannot pass. MemStore and
PostgreSQL contracts exercise a source edit after capture, capture replay,
exact large JSON numbers, omitted configuration receipts and target changes
between preparation and publication. Source variables, sealed customer secrets,
remaining policy/binding specifications and coordinated provider data capture
still need durable payloads and worker integration.

Source-layer cleanup currently remains based on deployment/snapshot retention.
Reused artifacts require durable retention throughout capture and for every
prepared/serving clone reference before enabling the complete command. The
existing macOS store/fake-readiness checks do not establish that lifecycle.

### Durable scoped value capture (2026-09-30)

The private workload snapshot now persists scoped variables and encrypted secret
configuration in the same database snapshot as its artifact and deployed
settings. Public metadata adds only a source-values hash. Owning target
materialization uses the frozen payload and source scope, so a later rollout,
variable edit or customer-secret deletion cannot redirect or alter the copy.
The preparation hash and quota checks use the captured rows. Missing value
payloads in an older capture are rejected instead of falling back to live rows.

Copied customer-secret rows retain their captured version and lifecycle class,
with independent pending delivery in the new scope. Managed ownership metadata
is captured for resource planning; those envelopes are excluded from customer
secret insertion. Prepared managed-secret accounting remains separate.

Focused contracts pass in the normal state package against MemStore and the
isolated local PostgreSQL fixture. They cover source edits/deletion after
capture, a legacy-to-named-production rollout, replay, independent target secret
delivery, preflight quota rollback and hidden values in metadata. A MemStore
contract proves that removing a source managed credential cannot bypass its
captured preparation requirement or overwrite an independently prepared target.
API handoff retry and gateway publication/readiness checks also pass. Earlier
disk-space failures were superseded by these successful focused runs; these are
not full-suite or native VM acceptance results.

This is durable capture and configuration materialization. Target-value
publication checks and mutation fencing across all intent/reconciliation
writers, host-key resealing and captured-key retention still require integration
before enabling the complete command. Binding/policy payload capture, coordinated
provider data capture and artifact retention remain required as described above.

### Immutable workload layer retention (2026-09-30)

Captured rootfs and sidecar keys now acquire durable pins in the capture
transaction. Existing private captures are backfilled by the migration. A full
capture requires a backend storage key; a host filesystem path alone cannot
establish an immutable shared artifact identity. Prepared deployments, serving
deployments, usable snapshots, resident instances, aliases, and active or
unexpired release graphs retain their layers. Captured and retained references
remain in deduplicated physical layer accounting after source soft deletion.

Cleanup records a durable request even when a consumer currently holds the
layer. Once unreferenced, it commits a deletion identity before touching the
backend. Publication and consumer guards serialize against that identity, and
a claimed/deleted key cannot acquire another consumer. Backend errors keep the
claim pending; a fresh imaged daemon retries both failed deletions and previously
held cleanup requests without requiring the original snapshot rows. Cleanup
resolves recorded main and sidecar keys as well as the canonical legacy key.
Permanent backend refusals remain pending and observable as errors; they are
not recorded as successful deletion.

MemStore and real PostgreSQL contracts cover captured source retirement,
prepared targets, deduplicated capacity, concurrent cleanup/publication,
snapshot/instance/alias/release retention, retired-key rejection, stable deletion
identities, cleanup-request persistence and migration backfill. Imaged contracts
cover backend failure followed by daemon reconstruction, held stage layers,
sidecars and reclamation after the last reference disappears. Earlier focused
checks passed in the normal state package; the expanded contracts use a
temporary runner with narrow fixture interfaces because local disk capacity
prevented linking the full state test binary. This is store/backend evidence,
not native VM acceptance.

Physical existence verification and shared base/kernel/runtime artifact
lifetimes still require audit. The complete command, coordinated provider data
capture, complete configuration/binding coverage and native KVM lifecycle gates
remain required before this feature can be advertised as fully copyable stages.

### Target value publication checks (2026-09-30)

Every captured workload now requires explicit variables and secrets inventory
receipts, including empty sets, tied to its app and frozen source-values hash.
Both the transition into publication and the final release-graph transaction
read the actual target rows. For customer values they compare the complete
captured configuration, mapping only the source/target scope address. This
includes the sealed envelope, host-key identity, lifecycle class, ownership
metadata and secret version; runtime delivery observations are excluded.
Missing, extra or modified rows reject publication without acquiring a serving
graph. Error diagnostics include workload and field categories, never values.

PostgreSQL configuration writes to variables and secrets now take the same app
row lock held by publication, covering direct writes, deletion, customer intent,
resealing and managed-binding reconciliation. Delivery-only updates are excluded
from this fence. MemStore already serializes these operations with its mutex.
This establishes an order between the proof/graph commit and configuration edits;
editing a published stage remains a normal configuration operation.

Focused MemStore and PostgreSQL contracts verify edits before publication,
changes between the two gates, unexpected variables, changed envelopes under an
unchanged value digest, secret deletion, missing receipts and wrong capture
hashes. Real PostgreSQL blocking tests verify existing-key updates, inserts,
deletes and maintenance resealing against the publication lock. The managed
credential contract verifies a named rejection instead of advertising readiness
without an isolated-resource and prepared-envelope proof.

Managed values remain intentionally unavailable at this publication gate until
their durable binding specifications, fresh target-envelope identities and
independent provider-resource proofs are integrated. Host-key resealing and
captured-key retention also remain required. These store checks do not establish
native readiness, coordinated provider data capture or the complete command.


### Frozen managed-resource catalogue (2026-09-30)

New private workload captures include managed PostgreSQL binding definitions,
database specs and provider placement/identity, plus every workload-owned bucket
in the selected source scope. Bucket definitions include public-read/serve-path
policy, active credential labels and permissions, compute-binding ownership and
API-key access grants. Standalone buckets and customer credentials are included
without relying on application secret discovery. Transient leases, retries,
rotation staging rows, signing keys and sealed credential material are excluded
from the worker catalogue. Captured managed application envelopes remain in the
existing private values capture and are never replayed as customer credentials.

PostgreSQL reads these catalogue rows in the same repeatable-read transaction as
workload artifacts, deployed settings and source values. Capture rejects unready
resources, missing managed envelopes, mismatched credential generations, and
incomplete or foreign-scope object bindings. Each normalized definition set has
a separate hash and enters the complete workload capture hash. Retries and the
account/project-scoped worker reader use the persisted payload, including after
source edits or metadata deletion; returned definitions are independent copies.
Older captures without a catalogue cannot supply a complete resource plan.
MemStore captures its object catalogue atomically, but rejects managed PostgreSQL
capture with a named unavailable error because that memory catalogue belongs to
a separate store. A secret ownership ID cannot substitute for a provider spec.

Publication rejects captured standalone resources with a named proof-unavailable
error until their isolated target resources and copy receipts can be verified.
This closes the path where a bucket with no managed application secret could be
omitted while the workload/value graph was advertised ready. The existing
managed-envelope publication gate remains in place. Catalogue capture preserves
configuration metadata; it does not retain provider data or establish a shared
application write checkpoint.

Focused MemStore and real PostgreSQL contracts cover standalone bucket policy,
credential permissions and access grants, source deletion, retry stability,
caller-copy isolation and ownership boundaries. PostgreSQL contracts also cover
frozen database specs/access/generation and missing managed envelopes. The managed
credential preparation/publication regression now runs against the real
PostgreSQL catalogue rather than invented memory-store binding IDs. The complete
worker, coordinated provider capture, independent target proofs, credential
issuance/resealing and native VM acceptance remain required.


### Restore preparation from captured database definitions (2026-09-30)

Managed PostgreSQL restore requests can now carry a frozen source definition.
The account-owned source must still resolve to the captured provider resource,
backend and fingerprint. The restore target uses the captured spec rather than
re-reading later desired configuration. Preparation checks both captured and
current recovery windows, and rejects incompatible existing or concurrently
adopted targets before reconciliation/provider I/O. Project environment database
copy preparation supplies this definition from its plan. The durable catalogue
worker can supply the same definition from its private capture.

Focused service contracts verify frozen specs after source edits, idempotent
restore retries, unchanged production intent, physical placement/identity drift,
shortened recovery windows and conflicting target adoption. This preserves
restore configuration identity; application write checkpoints and the complete
leased clone worker remain separate required integrations.


### Frozen scoped route and edge policies (2026-09-30)

Durable workload captures now include the selected deployment's explicit route
configuration and the source environment's headers/CORS policy, including the
absence of a scoped policy. Each normalized policy definition has a separate
hash and enters the complete private workload hash. Materialization uses these
captured definitions rather than reading mutable source route/edge rows again.
Routes therefore agree with the deployed workload settings even when a desired
source head or legacy route row differs. A scoped edge policy added after
capture does not silently appear in the target.

Both publication gates authenticate the actual target route and scoped edge
rows. PostgreSQL route/edge configuration inserts, updates and deletes take the
same app lock held by publication; readers do not acquire policy-row locks in a
reverse order. Existing environment-before-app route writers keep their lock
order. Captures predating the policy payload cannot materialize a complete
configuration through a live-source fallback.

MemStore and real PostgreSQL contracts cover source policy edits/additions after
capture, route agreement with deployed settings, edge changes before both gates
and direct route-row changes under unchanged workload hashes. PostgreSQL blocking
contracts cover route/edge insertion, update and deletion as well as variable and
secret writers. The expanded store contracts run through the temporary runner
with narrow fixture interfaces to avoid the large state test binary on this
shared disk. SQL generation matches independent regeneration.

This captures the current environment-owned policy surface. Application-wide
edge-rule kinds, inherited application policies, CORS preset references and
OpenAPI-backed route documents still require isolated ownership, frozen payloads
and coverage checks before enabling complete stages. Provider copy proofs,
coordinated data capture, the complete worker/command and native VM acceptance
remain required.

### Full-copy command and durable status contract (2026-09-30)

The SDK and CLI now recognize `env create --full --wait`. Full requests use a
dedicated `POST /v1/projects/{slug}/environment-clones` route, so older servers
cannot ignore a new flag and perform a partial clone. Both this route and full
requests to the legacy create endpoint reject admission with the stable
`environment_full_clone_unavailable` code and named coverage, checkpoint,
managed-binding and policy blockers. Admission performs no clone writes.

`GET /v1/projects/{slug}/environment-clones/{clone}` exposes the durable
operation before its target environment exists. The account/project checks
apply to the operation itself. Explicit response DTOs exclude private captures,
values, idempotency keys and worker leases; status responses are not cached.

`env clone-status` resumes inspection or waiting. Polling keeps the captured
operation identity and monotonic revision, distinguishes terminal failure from
success, and returns a single JSON receipt. Local timeout returns exit code 3
and a resume command without cancelling the server operation. SDK/CLI/handler
contracts and OpenAPI route/schema/error parity pass. Full admission remains
closed until the complete leased worker and isolation proofs are implemented;
these command contracts do not establish full stage support.

### Leased PostgreSQL copy step from the frozen catalogue (2026-09-30)

The copying-phase database worker step now reads only the stored workload and
binding captures. It authenticates their rosters and hashes, rejects conflicting
definitions across workloads, and produces one physical restore per captured
source database. Target reservation names include the operation identity. The
capture owner must record the same canonical microsecond recovery time for all
database resources before entering copying; a retry never chooses a new time.

Before provider IO the worker renews its token/revision lease, verifies the
exact database resource roster, and bounds IO by the lease deadline. Each
completed reservation is checkpointed with its target ID and status before
another database starts. Target account, spec, backend, physical separation,
restore origin and recovery time must agree with the capture. A worker that
loses its lease cannot checkpoint or compensate a replacement worker's copy.

Account-scoped lookup by the exact operation-owned reservation name repairs a
crash after provider completion but before the operation checkpoint. Completed
restores can be adopted after their original PITR window expires, without
re-reading source definitions or performing another restore. Pending restores
still pass the service's current and captured recovery-window checks.

Focused real PostgreSQL evidence covers two workloads sharing one database,
source spec/binding edits after capture, an unavailable checkpoint, replay after
PITR expiry, stale-worker rejection, takeover during provider IO, and rejection
of changed target lineage. Planner contracts cover invalid/missing catalogues,
resource inventories and inconsistent recovery points. This step does not yet
create target credentials or establish a cross-provider write checkpoint.
The claim loop, object-copy/credential steps, complete coverage gates and
native acceptance remain required; full-copy admission stays closed.

### Object manifest writes require worker ownership (2026-09-30)

Manifest insertion and copied-object checkpoints now accept explicit worker
authority. Both stores verify account/project, token, revision, phase and live
lease under the operation lock. Legacy writer methods are limited to operations
that have never been claimed, including after a claimed lease is released.
A replaced worker cannot record progress under its replacement's live lease.
The PostgreSQL manifest path uses generated sqlc queries throughout.

Leased capture/copy helpers renew ownership before provider IO and bound IO by
the renewed deadline. Retries use the already committed version manifest.
MemStore and real PostgreSQL contracts cover expiry, release, takeover and
idempotent checkpoints; the application worker contract covers takeover after
physical copy and retry of the same pinned version without relisting.

These checks fence durable metadata writes. An already accepted provider write
can outlive a worker, so physical write completion, pending target access and
publication still require isolation checks before full-copy admission opens.

### Durable object target reservations and copy worker steps (2026-09-30)

A full-copy bucket reservation now has a durable operation owner as well as its
captured source bucket identity. The leased reservation writer reads placement
only from the authenticated private catalogue under the project/operation and
app locks. Generic reservation writers cannot assign or adopt this owner.
Retries adopt the same owned placement after source metadata deletion, provider
completion or worker takeover; a foreign target or changed placement is rejected.
Standalone buckets are included even when no managed application secret refers
to them. Target names include the operation identity, and quota checks include
unfinished copies.

Targets remain private and inaccessible through customer bucket reads/lists,
S3 credential creation/resolution, API-key grants, multipart initiation and
upload-route creation until the owning operation is ready. Internal target
reads require the current worker token, revision and lease. Captured public
policy remains in the private catalogue for the eventual publication writer.

The capturing worker step requires the coordinator's persisted canonical
microsecond data point, preflights all providers, reserves/checkpoints targets,
provisions private buckets and commits exact version manifests before copying.
The copying step authenticates the complete bucket roster and manifest hashes,
uses frozen provider placement, verifies copied bytes and checkpoints completion.
Object and PostgreSQL resources must declare the same data point. This equality
check does not itself establish an application write barrier. Replays of completed
steps make no redundant progress write, relist or object copy.

MemStore and real PostgreSQL contracts cover ownership, quota exhaustion, foreign
targets, source deletion, takeover and pending-target access. The application
worker contract runs against both stores and injects failures after manifest
commit and byte-verified copy but before resource checkpoint. Existing bucket,
credential, grant, multipart and upload-route store contracts and focused API
regressions pass; independent sqlc regeneration matches.

These are callable phase steps, not a deployed claim loop. Full admission remains
closed while credential preparation/publication proofs, complete policy/resource
coverage, source data retention and coordinated checkpoints, physical provider
write fencing, compensation and native VM acceptance are still required.

### Atomic object credential preparations (2026-09-30)

A private preparation ledger now commits each captured source credential's fresh
target credential and, for a compute binding, all six sealed runtime envelopes
in one transaction. Its hash excludes delivery observations and authenticates
the prepared identities and encrypted content. The ledger is not an API DTO.
Replay recovers the same credential rather than minting another key, and the
reader checks the actual credential and target envelopes against the ledger.
Changed, revoked or missing prepared content cannot silently become a proof.

The writer requires the live token/revision lease in copying, the frozen source
credential's label/permissions/binding prefix, an operation-owned private bucket
and a complete verified object-copy receipt. It accepts neither source resource
identities nor source scopes as targets. Customer credentials have no runtime
envelopes; compute credentials have exactly the captured binding's six keys.
Preparation happens before environment materialization, which already requires
independent prepared managed values. The operation's existing target reservation
provides ownership while the environment row does not yet exist.

Store contracts cover stale authority, missing data proof, source deletion,
quota exhaustion, incomplete/mixed envelopes, secret-key collision rollback,
replay, independent caller copies, takeover, private data-plane denial and
changed target-envelope rejection. They run against MemStore and real PostgreSQL
with the existing credential/binding regressions. Independent sqlc regeneration
matches. Generic customer credential writers continue to reject pending copies.

The worker still needs to generate/seal credentials and consume these receipts,
and the complete publication proof must authenticate every resource, grant and
managed value. These preparations do not open full admission or substitute for
coordinated provider capture, physical write fencing and native acceptance.

### Object credential worker and source runtime isolation (2026-09-30)

The copying phase now consumes the private credential preparations. It requires
every captured bucket's copy receipt to be ready before preparing credentials,
renews the worker lease before each preparation, and reads the durable receipt
before generating keys. New target credentials retain captured labels,
permissions and binding prefixes, receive independent signing keys, and seal
the six compute values for the target bucket/scope. Only compute credentials
contribute the IDs and secret count required by environment materialization.
Standalone customer credentials are recreated without application envelopes.

A completed replay uses the persisted identities and sealed values without
requiring the current endpoint configuration or host encryption keys. It neither
regenerates keys nor changes operation progress. Private preparation skips the
generic app-wide runtime stamp and snapshot invalidation: the target has no
running release, and preparing it must not invalidate production snapshots.
Normal customer binding creation retains its existing invalidation behavior.

The MemStore and real PostgreSQL worker contracts inject failure after a
credential commit but before its acknowledgement. They remove production
credentials before preparation, decrypt target values with an independent test
identity, verify exact target mappings and permissions, materialize the prepared
stage, and resume under replacement ownership without additional credential
writes. Store contracts also verify production runtime stamps and snapshots
remain intact during private preparation. Full admission remains closed pending
the complete publication and operational isolation proofs described above.

### Object preparation proofs before materialization (2026-09-30)

Durable environment materialization now authenticates every captured managed
object credential against this operation's private preparation ledger. Matching
binding IDs and secret counts alone cannot establish isolation. The check
requires the mapped target ID to be one of the caller's prepared bindings,
revalidates captured permissions/prefix, operation-owned private placement and
the byte-verified copy receipt, and compares actual signing material and all
runtime envelopes to the immutable preparation hash before writing an
environment. Mixed PostgreSQL/object secret ownership is rejected explicitly.
Legacy configuration clones keep their existing preparation contract.

The PostgreSQL verifier locks the app/bucket and then the actual signing and
envelope rows in the materialization transaction. The ledger's separate target
identity must agree with its authenticated payload. A concurrent host rekey
cannot leave materialization using a stale equality result: it waits for the
signing row and rejects a serialization conflict or changed prepared content.
Missing content behind an existing receipt is a conflict, rather than an
invitation to generate replacement keys. Infrastructure errors retain their
original classification for retry handling.

MemStore and real PostgreSQL contracts reject forged prepared bindings with
matching counts, reject altered envelopes before environment creation, and
accept the authentic preparation after restoration. The PostgreSQL contract
observes an actual lock wait behind an in-flight signing rekey, commits that
change, and verifies no environment was created. The worker's real-crypto
materialization/retry contract continues to pass. Independent sqlc regeneration
matches. This establishes the object preparation portion of materialization;
complete resource/managed-value publication and full admission remain gated.

### Managed object value publication proof (2026-09-30)

Publication now builds its expected managed object values from authenticated
target preparations, using the same catalogue, independent placement and copied
data checks as materialization. It verifies the original captured value hash
first, copies customer variables/secrets into the target address, and substitutes
each managed object envelope with its fresh target owner, ciphertext, key
identity, class and initial version. The complete actual target value set must
match that expected configuration; extra, missing, mis-scoped or changed values
cannot be justified by a generic ready receipt. Managed PostgreSQL values still
require their own preparation proof.

Store contracts exercise a workload containing both customer values and six
managed object secrets. The authentic preparation passes the value check and
reaches the independent resource-publication guard. An altered preparation is
rejected before that guard, and no serving release is created. Existing
customer-value, missing-receipt, scoped-policy, PostgreSQL managed-value and
concurrent-intent publication contracts pass against MemStore and PostgreSQL.

The resource publication guard remains closed for captured databases/buckets:
the value proof does not establish every credential/grant/public-policy mapping,
provider write fencing, cross-provider checkpoint consistency or retention.
Full-copy API admission remains closed and this work is not native acceptance.

### PostgreSQL ownership and customer visibility (2026-09-30)

Managed PostgreSQL now has an operation ownership marker. Owned rows must carry
complete restore lineage and an independent logical/provider identity. Ordinary
reservations cannot assign or adopt that marker. Customer database reads/lists,
create/restore adoption, deletion and binding operations exclude private targets.
Visibility requires a ready owning operation, its target environment and an exact
ready source-to-target database resource mapping. Unknown owners stay private.
Internal catalogue reads remain complete for lifecycle and accounting work.

Normal restore and binding reservations also check customer visibility inside
their transaction. The new queries use sqlc; normal databases retain their
existing behavior. MemoryStore lacks the durable clone catalogue and therefore
keeps every owned database private rather than guessing publication authority.

The managed PostgreSQL package and APId database/worker regression contracts
pass against real PostgreSQL. They cover non-ready owners, incomplete publication
metadata, ordinary operation denial without provider calls, independent identity
constraints and preservation of internal visibility. Independent sqlc output
matches. This slice supplies visibility enforcement; the clone worker still
needs to assign ownership atomically during reservation before provider IO.
Fresh PostgreSQL binding preparations, compensation and full publication remain
unfinished, and full-copy admission remains closed.

### Leased PostgreSQL reservation before restore (2026-09-30)

The database phase now reserves operation-owned targets through the state store,
before invoking the managed PostgreSQL reconciler. The reservation transaction
locks the project/operation, authenticates the current worker token and revision,
validates the complete database roster and common canonical recovery point, and
derives target configuration solely from the authenticated workload catalogue.
It serializes account quota with ordinary reservations and checks live source
provider identity, availability and both captured/current recovery retention.
Lease authority is rechecked after lock waits and before commit.

Ownership, frozen configuration and restore lineage commit in the same target
row. A unique operation/source reservation index retains that identity even
after deletion. Recovery reads it under the current clone lease and rejects
changed placement, names, lineage, owners or checkpoint mappings. Foreign
customer reservations, including deleted name collisions, cannot be adopted.
The database definition receipt encoding remains compatible with the earlier
worker. The managed service exposes admission/capability validation without
provider IO; ordinary restores use that same validation.

Completed replay reads only the authenticated private target. It can survive
lost reservation/restore acknowledgements, source unavailability or shortened
retention, exhausted quota and a subsequently disabled provisioning rollout.
Pending targets reconcile through the internal lifecycle path; customer
Get/Restore intentionally cannot access them. A restored database remains
private until full publication, rather than becoming visible on provider ready.

Real PostgreSQL worker contracts verify invalid authority/rosters, quota failure
without writes, source identity and retention drift, observed account-lock waits
that outlive the lease, lost acknowledgements, changed/duplicate reservations,
private customer access during provider restore and takeover without another
restore. Managed PostgreSQL package and APId clone/binding regressions pass;
independent sqlc output matches.

This completes private database reservation wiring, not full data isolation
acceptance. Fresh PostgreSQL credential preparations and their publication
proofs, leased compensation, coordinated retained capture and physical provider
write fencing remain required. There is still no persistent full clone loop,
and full-copy API admission remains closed pending the remaining coverage and
native acceptance gates.

### Private PostgreSQL binding preparation (2026-10-01)

The PostgreSQL credential phase reserves each independent binding identity before
provider IO. Its private ledger binds the operation, captured source binding,
target app/scope/key/access, restored database placement and data receipt. The
reservation is authenticated under the current clone lease and shares the
account/app/secret-target locks used to serialize intent and quota. A provider
request uses the reserved binding ID and first credential generation, so lost
acknowledgements and replacement workers retry the same provider intent.

The managed binding service accepts this reserved intent through a separate
deadline-bound preparation path. The worker seals the new connection URL and
atomically commits its envelope, ready binding state and immutable preparation
hash through the leased state writer. Reads compare the actual binding and
sealed envelope with both reservation and preparation hashes. Completed replay
uses that durable proof without the source secret, current host encryption keys,
provisioning configuration or additional quota. Source secrets are never opened
to issue target credentials.

Private preparations preserve production runtime stamps. Ordinary binding
reconciliation, due sweeps and the ordinary credential sink exclude pending
operation-owned databases. The schema snapshot also includes the pre-existing
PostgreSQL secret ownership columns, allowing all new SQL and typed catalogue
reads to be generated by sqlc.

Real PostgreSQL worker contracts cover read/write and read-only bindings sharing
one restored database, independent target decryption, lost reservation and
preparation acknowledgements, quota rollback, mismatched ownership/scope/key,
altered envelopes, completed replay and worker takeover during credential IO.
An old worker cannot commit after takeover; the successor retries the identical
provider request. The managed PostgreSQL package regression and APId clone and
binding contracts pass. Independent sqlc regeneration matches.

This supplies the private preparation phase. Materialization and publication
must still authenticate these receipts before accepting PostgreSQL managed
values. It does not fence already accepted physical provider writes, implement
leased compensation or the persistent full clone loop. Full-copy admission and
native acceptance remain gated by the requirements above.

### PostgreSQL preparation proofs before materialization and publication (2026-10-01)

Durable materialization now authenticates every captured managed PostgreSQL
binding against its private reservation and preparation ledger. It reuses the
worker's captured database roster, canonical recovery point and independent
operation-owned placement checks, then locks the actual binding and sealed
secret and compares their content with both immutable hashes. Every resulting
target binding must appear in the prepared ID set. Caller-supplied IDs and equal
secret counts cannot justify an unowned database or a changed preparation.
Legacy configuration clones retain their existing contract; MemStore cannot
establish a durable PostgreSQL restore proof.

Publication derives expected PostgreSQL values from the same authenticated
preparations, substituting the target owner, credential reference, generation,
scope/key, ciphertext, key identity, class and first version. Customer values
remain tied to their captured source hash. Every workload's complete actual
target value set is checked before the independent resource-publication guard;
an earlier resource blocker cannot conceal drift in a later workload.

Real PostgreSQL worker contracts reject forged preparation IDs, altered binding
identities/generations/keys, reservation hashes and ciphertext before environment
creation. They observe materialization waiting behind a concurrent binding-row
edit and reject its committed change. Authentic preparations materialize with
the captured customer values and reach the independent resource guard. Changed
managed envelopes and edited/extra customer variables on either workload fail
publication before that guard, and no serving graph is created. APId clone and
binding regressions and the state clone/object/value-publication contracts pass.

These checks establish PostgreSQL managed-value preparation evidence. Complete
resource, grant and public-policy publication, coordinated retained data capture,
physical provider write fencing, compensation, the persistent full clone loop
and native acceptance remain required. Full-copy admission stays closed.

### Atomic configuration capture and derived source revision (2026-10-01)

A new internal PostgreSQL creation path accepts source/target names and an
idempotency key without a caller-supplied revision or release. In one repeatable
read transaction it locks the project/source and workload roster, selects the
actual source release and effective value scopes, freezes the existing typed
workload catalogue, derives its canonical root, reserves the operation, stores
the captures and pins their layer artifacts. The operation's source revision is
the derived root hash. A failure, including retired artifact detection after
row insertion, rolls back the reservation and catalogue together.

The versioned root binds account/project/source/release identity, the project
configuration version and normalized content hash, and the sorted workload
roster with artifact/snapshot, settings, values, bindings and policy hashes.
Operation IDs, target names and target preparation progress do not change the
source revision. Its stored definition contains identities and hashes; values
and sealed material remain in the private workload captures.

A durable marker distinguishes this path from legacy operations. Every
PostgreSQL workload-catalogue read verifies a marked root against the operation,
its stored bytes and the reconstructed frozen catalogue before workers,
materialization or publication consume it. A missing root or workload cannot
downgrade to legacy behavior or trigger recapture from current production.
Leased root reads check authority before and after verification. Retrying the
creation request authenticates and returns its committed capture without
re-reading the live source; a legacy operation cannot be adopted as a marked
capture through an idempotency collision.

Real PostgreSQL contracts cover effective production/default scopes, equal
source revisions across different target identities, source edits/new captures,
lost-response-style creation replay, wrong/stale ownership, altered/missing
roots, incomplete rosters, artifact-pin rollback and an undeployed workload
failure without partial reservation. State clone/object/value-publication and
APId clone/binding regressions pass; independent sqlc generation matches.

This root authenticates the currently implemented configuration catalogue. It
does not assert coverage of all related policies, triggers and integrations,
capture empty projects, coordinate or retain provider data checkpoints, or
enable full-copy admission. The resource coverage registry and capture barrier
must extend this path before the complete command can use it.

### Application schema coverage registry (2026-10-01)

The clone boundary now has an explicit table/column registry checked against
the actual migrated PostgreSQL schema through sqlc. Discovery includes every
regular or partitioned parent table in the active application schema. Tenant
identity columns and foreign keys alone are insufficient: generic scope IDs,
including `runtime_config_entries.scope_id`, can also select application
configuration. Partition children inherit the parent policy. Other schemas are
outside this check.

The initial registry classifies 289 tables: 80 configuration, two retained
customer-data tables, 172 operational tables, 25 account-identity tables and
10 platform-configuration tables. Configuration requires an environment-scoped
capture/copy/diff/qualification/promotion/rollback strategy. Retained realtime
channel heads and messages require an isolated data strategy. Operational
records describe executions, leases, observations, delivery history or platform
bookkeeping; target operational state must be initialized by its owner.
Account identities remain account-owned. Platform infrastructure and immutable
runtime catalogues are references whose existing acceptance and retention
requirements remain applicable.

Every table and column name is explicit. Unknown tables/columns and missing or
renamed tables/columns produce deterministic named blockers. The canonical
schema report hashes sorted table names, classifications and column names.
Input order or caller classifications cannot alter the registry, and returned
policies are defensive copies. This hash describes schema coverage; it does
not hash customer row content, types, constraints or JSON object keys.

Atomic internal capture checks for an unrecognized schema before reserving a
new operation. Committed idempotent replay continues to authenticate its frozen
catalogue without depending on the current live schema. Both public full-clone
entry points add named schema/strategy blockers to the existing closed
admission response. A schema read failure returns an unavailable response and
cannot fall through to creation. The report is project-authorized and reads
metadata only, without customer values or sealed material.

The migrated-schema contract detects a new setting column, a new table without
ownership columns or foreign keys, directly and indirectly referenced tables,
and a renamed table. It verifies rejection before operation/target reservation,
immutable replay, restored-schema recovery and account isolation. Registry
contracts check configuration/data/identity/operational/platform boundaries,
canonical ordering and caller mutation isolation. HTTP contracts cover named
blockers, failed schema reads and absence of a partial target on both routes.
State clone/object/value-publication regressions and APId clone/binding
regressions pass. Independent sqlc regeneration matches the committed output.

Registration alone establishes no complete copy strategy. The two retained
data tables and all configuration tables still report unavailable complete
strategies, including tables with existing partial capture support. Freezing
their actual source instances and content, extending the configuration root,
coordinating retained data checkpoints, proving publication and promotion,
worker orchestration and native acceptance remain required. Full-copy admission
stays closed.

### Frozen work-policy definitions and producer bindings (2026-10-01)

Atomic configuration creation now captures the application work-policy
catalogue and its event/trigger bindings in the same repeatable-read transaction
as workloads, values, managed bindings and scoped route/edge policies. The
versioned private definition contains the effective source app/scope, the
complete policy roster with policy revisions, replacement/debounce/expiry and
fairness settings, and every event/trigger work binding with its source identity,
selectors and action. Unbound policies are part of the roster. Creation/update
timestamps, runtime lanes, invocation/trigger work queues and cancellation
receipts are excluded from this configuration catalogue.

The current work-policy and producer APIs are application-wide. This capture
freezes that actual shared effective configuration; it does not assert that the
source or target already has independently scoped policy ownership. The source
query includes every policy/binding row for the app and counts invalid policy
or producer-parent ownership separately, so an ownership mismatch cannot become
a silently omitted row. Normalization validates policy revisions, bounded
durations before duration conversion, modes, identities, selectors, duplicate
rosters and binding-to-policy references, then sorts each roster. Empty
collections are explicitly versioned captures.

The definitions are private workload-snapshot material. They contribute to the
workload policy hash, snapshot hash and derived configuration-root revision.
The root remains an identity/hash-only document. Timestamps cannot cause a
configuration change through these definitions. Existing snapshots without
this extension retain their serialized/hash contract; new atomic captures do
not regenerate policy definitions on idempotent replay.

A leased internal reader authenticates the operation's marked configuration
root and frozen workload roster, checks its live authority before and after
reading, and returns defensive typed definitions with a canonical catalogue
hash. Missing, changed or invalid material fails; the reader never falls back
to live production policies, and legacy operations cannot supply the marked
capture contract.

Publication of a capture with this catalogue is explicitly blocked pending
durable work-policy isolation evidence. Matching values or counts cannot prove
environment-scoped admission, independent producer identities or work lanes.
The guard applies to empty catalogues as well, because a later production
policy must not appear in an already copied empty stage.

Contracts cover policy/producer field coverage, canonical ordering, invalid
graphs and overflowing durations, caller mutation isolation, explicit empty
capture, immutable replay after live policy/binding edits, changed source
revision on a new capture, wrong lease ownership, tampered/missing frozen
catalogues, and invalid policy ownership without a partial operation. The sqlc
schema snapshot now includes these three pre-existing tables; no new live
tables or migration are introduced by this capture extension.
State clone/object/value-publication, schema/capture and work-policy/binding
regressions pass, as do the APId clone, binding and work-policy regressions.
Independent sqlc regeneration matches.

Runtime integration still requires scoped policy definitions and edits, scoped
producer configuration, admission and retained-release routing that select the
requested environment, independent replacement/fairness/cancellation lanes,
and complete qualification/promotion/rollback proofs. Work lanes are currently
keyed by app/policy/key and do not establish stage isolation. Full-copy admission
remains closed while these and the previously listed requirements are completed.

### Stage selection for durable request invocations (2026-10-01)

The gateway async envelope now carries the environment selected by host routing
as a separate internal field. An admission resolver compares any client release
or deployment pin with that environment. Unpinned stage requests select the
stage's active release and persist its immutable pin. A stage with no active
graph cannot fall back to production or an unscoped wake. Standalone named
environments remain unavailable through this path. The current APId invocation
endpoints explicitly select the default environment and reject stage pins until
their configuration and producer admission support scoped selection.

Delivery recovers the environment from the owned identity of the persisted
release/deployment pin. A new sqlc query reads only that identity; the existing
resolvers still enforce retention, membership and live deployment status. Stage
resolution additionally checks the published environment's account/project
identity and the selected deployment's actual app, scope and live status. A
missing or expired graph, foreign pin, malformed stage-to-production member or
unavailable stage reader cannot select production. No new customer header,
invocation column or migration is needed. Older delivery code rejects the stage
pin against its production lookup, so newly admitted stage work cannot become a
production invocation during a rolling upgrade.

Async route receipts have independent namespaces for each stage. Production
keeps its committed receipt IDs, including the legacy default alias. Conflicting
existing receipts must resolve to the same logical environment. Stage request
admission reads retry defaults and request-listener compatibility from the
selected deployment's immutable workload settings, so a desired-head edit does
not change a retained deployment's retry configuration.

Queue consumers, keyed policy lanes and completion destinations still have
application-wide ownership. Stage use of these resources returns a named work
isolation conflict. Both state stores reject queue/destination admission and
keyed admission before insertion or lane mutation, and delivery rechecks the
same restriction. The async HTTP surface returns the stable
invocation_environment_work_isolation_unavailable conflict code for this guard.
A delayed rejection alone would permit keep_latest to replace
an existing production row before failing delivery.

MemStore and PostgreSQL contracts cover stage admission and frozen delivery
after active-graph changes, explicit revision pins, both directions of ingress
scope mismatch, absent graphs, invalid scope/account/foreign-app pins, and
rejection before production replacement. PostgreSQL contracts also cover an
expired release and a malformed graph member. Gateway/enqueuer contracts cover
host-derived scope, independent and conflicting receipts, legacy receipt
identity, and pinned retry defaults after desired settings edits. The scheduler
component contract verifies that draining an admitted stage invocation selects
the stage deployment. These checks use fake lifecycle components and do not
establish native KVM acceptance.

Selected state, gateway, gateway-internal, scheduler and APId regressions pass.
Independent sqlc regeneration matches the generated files.

The API regression run exposed a pre-existing inventory assertion expecting a
newer deployment outside the active release. It failed identically against the
previous commit through a source overlay. The assertion now follows the active
release member, consistent with the existing environment-state implementation
and the release selection decision above.

This routing contract does not establish scoped policy definitions, producer
ownership, work lanes, complete runtime configuration/binding isolation or
qualification/promotion/rollback coverage. Full-copy admission and the captured
work-policy publication guard remain closed while those requirements and the
previously listed resource/provider and native acceptance requirements remain.

### Environment-owned desired work policy collections (2026-10-01)

Work policy definitions now have a complete optional collection within the
existing immutable workload settings. This reuses desired-head compare-and-swap,
environment protection, deployment pinning and configuration hashes. It adds no
table or independently mutable pointer. Nil identifies legacy material; an
explicit empty collection persists through deleting the last policy and never
inherits later application-wide production definitions.

State edits preserve unrelated settings and use a collection revision clock.
New or changed definitions receive the next clock value; unchanged definitions
keep their revisions. Deletion advances the retained clock, so recreating a name
cannot reuse its earlier revision. Caller-supplied definition revisions are not
authority. A no-op preserves the settings ID and hash while still checking CAS
and protection transactionally. Clock overflow, malformed definitions, duplicate
names, invalid duration ranges and policy quota overflow fail before mutation.
Reads authenticate account/project/app/environment identity and the settings
hash. Generic app settings edits preserve the extra collection defensively.

Policy CRUD accepts `?environment=<registered-stage>` and the optional
`If-Workload-Revision` header. Responses expose the containing workload revision
and configuration hash. An uninitialized stage collection is unavailable rather
than a production lookup. Stage responses use the containing immutable settings
creation time for their configuration metadata timestamps. Legacy unqualified
production requests continue using their existing collection. Protected scoped
edits are refused, including no-ops. Direct production collection activation
through the new state edit helpers remains unavailable.

Atomic source capture freezes the deployed policy collection into workload
settings. For legacy deployments it captures the complete production roster,
including unbound definitions and explicit emptiness. A deployment already
pinned to an environment-owned collection uses that collection, independent of
later production policies or desired-head edits. The private producer catalogue
and settings book must agree. Application-wide producer bindings without a
definition in the scoped collection produce the named isolation conflict and
leave no partial operation. Committed operation replay retains its old root and
does not recapture live source policies. Legacy nil-book serialized hashes remain
unchanged.

This establishes editable desired policy ownership and immutable capture, not
runtime activation. Work lanes, cancellation receipts and producer ownership
still need isolated environments. Stage cancellation is rejected before the
legacy idempotency lookup, which otherwise could replay a production receipt for
the same path and key. Production receipt replay remains usable without
cancelling newer work. Qualification refuses any desired or pinned policy book,
including an empty one, with a named activation-proof conflict. Clone publication
also refuses a settings book even when a legacy capture has no producer catalogue.
Neither byte equality nor a settings revision proves isolated execution.

MemStore and PostgreSQL contracts cover explicit emptiness, production/sibling
stage isolation, frozen deployment reads, stale and protected edits, no-op
identity, deletion/recreation clocks, defensive copies and qualification refusal.
PostgreSQL capture contracts cover stage-to-stage pinning, unchanged roots after
global production edits, empty capture, replay and unsupported producer rollback.
API contracts cover scoped CRUD, invalid/ambiguous selectors, protection and
cancellation before receipt replay. The OpenAPI embed and generated Node/Python
clients are synchronized, including previously added stage APIs. These checks
do not establish native KVM, provider data consistency or complete clone acceptance.

Selected state and APId regressions pass, including clone and qualification
contracts and legacy idempotency cases. OpenAPI lint passes with existing
warnings, the Node SDK builds, and the selected Python client/post-processing
tests pass (35 cases). No new SQL was added in this step.

Full-copy admission and policy publication remain closed. Next requirements are
durable environment ownership of keyed lanes and producer bindings, runtime
selection of pinned policy definitions, their activation/publication proof, and
the remaining resource/provider, promotion and acceptance work listed above.

### Environment-owned keyed admission and cancellation (2026-10-01)

Keyed state admission now resolves an owned stage pin and selects the work
policy from that deployment's immutable workload settings. Caller policy fields
and revisions must match the deployed definition before any lane mutation. An
uninitialized or explicit empty collection cannot inherit production policies.
Desired edits or deletions do not change already deployed or admitted work.

Stage key and fairness digests include the immutable environment UUID in
separate namespaces. Existing production digests remain unchanged. Identical
application keys in production and two stages have independent sequences,
keep-latest replacement, running reservations, fairness limits and cancellation.
Account capacity remains shared. Raw application/fairness keys are not persisted.

Two operational ledgers record domain ownership and admission identity. Admission
includes the owning environment, pinned workload specification and settings hash,
policy revision, key/fairness digests and fairness limit. It commits with the
invocation and lane mutations. These ledgers are registered as operational state
and are never copied into a clone. PostgreSQL admission anchors creation, debounce
and expiry to one server clock rather than mixing server and transaction-start
timestamps. The sqlc schema snapshot now includes the established invocation work
columns used by these queries; all new SQL is generated through sqlc.

Claims reject missing or mismatched domain/admission records and scoped pins
that lack ownership. Delivery authenticates the admission against the selected
deployment's policy book and checks timing and scheduling metadata. Removing a
stage pin or work fields from an owned invocation cannot select production.
In-memory admission records and work envelopes are copied defensively. Retention
deletion removes the admission with its invocation, matching PostgreSQL cascade;
permanent app deletion removes its operational ownership.

`cancel-pending?environment=staging` now cancels only the stage namespace. It can
drain previously admitted work after deleting a desired policy, without looking
up a production policy. Running work continues. HTTP receipt keys include the
environment's immutable identity, and the state operation rechecks that selected
identity. Production's existing receipt identity and replay behavior remain
unchanged. Reusing an operation UUID for another state namespace conflicts, and
receipt replay never cancels subsequently admitted work. API documentation and
the generated Node/Python clients describe the scoped cancellation behavior.

Environment deletion and failed-clone compensation refuse owned work ledgers
until an isolated drain/cleanup transaction is implemented. API deletion reports
`environment_work_cleanup_unavailable` and retains the environment. Queue-source
work, event/broker producers and completion destinations remain blocked for
stages until their own bindings, consumers and counters have isolated ownership.
The public invocation APIs still select production; this step enables the pinned
keyed state path and scoped cancellation, not every stage producer.

MemStore and migrated PostgreSQL contracts cover production/sibling isolation,
policy mismatch before mutation, independent claims/fairness, pinned policy edits
and deletion, scoped cancellation/replay, defensive copies, malformed operational
ownership and cleanup fences. The scheduler fake dispatches keyed stage work to
its pinned stage deployment after desired policy deletion. Selected state, API,
scheduler and gateway regressions pass. Independent sqlc regeneration matches;
OpenAPI lint, Node build and 35 selected Python tests pass.

Full-copy publication and policy qualification remain closed pending complete
producer activation, cleanup, resource/data orchestration and promotion proof.
These local contracts do not establish provider checkpoint consistency or native
x86_64 KVM acceptance.


### 2026-10-01: invocation ownership and transactional stage work cleanup

Every newly admitted stage asynchronous invocation now stores the environment's
immutable UUID in `invocations.environment_id`. Production keeps the legacy NULL
owner. The owner is operational state, excluded from invocation JSON and clone
capture. The upgrade adopts existing keyed admission proofs and canonical,
owned revision/release pins; foreign release membership and ambiguous dual pins
are not adopted. The sqlc schema snapshot and clone column registry include the
owner and established key/fairness lane tables.

Admission authenticates and canonicalizes the stage pin before writing, then
rechecks ownership and the selected deployment inside the admission transaction.
Scoped ordinary/keyed admission, cancellation and both claim paths acquire an
environment KEY SHARE lock before lane, invocation or quota locks. Deletion and
clone compensation acquire the environment's exclusive lock first. A deletion
that wins that lock prevents late admission or cancellation from committing an
invocation, lane or receipt. Claims authenticate stored owner/pin identity before
state transitions or quota reservation. Delivery also reads the persisted owner,
so stripping the marker and routing headers from a passed work envelope cannot
select production.

After the existing live-deployment/protection guards, deletion validates work
ownership and removes the environment's pending/terminal invocations, admission
proofs, key/fairness lanes and domain ledger in its existing cleanup transaction.
Failed-clone compensation uses the same cleanup after its deployment and managed
secret guards. Ownership mismatches, cross-environment digest references and
unsupported broker/producer references fail before deletion. MemStore validates
all work before any map mutation. Cancellation receipts remain durable to fence
operation UUID reuse after deletion; recreating the same slug gets a distinct
HTTP receipt namespace because its environment UUID changes.

Any dispatching row or unreleased quota reservation blocks deletion, including
an expired execution lease. The normal invocation reaper must release the claim
and capacity first, or the worker must finish. API deletion returns 409
`environment_work_busy` for this case and
`environment_work_ownership_conflict` for inconsistent ownership. Idle owned
work no longer returns the earlier `environment_work_cleanup_unavailable`
placeholder. OpenAPI and generated Node/Python clients describe these outcomes.

Migrated PostgreSQL and MemStore contracts cover isolated cleanup of ordinary,
keyed, pending, superseded and completed rows, fairness/lane removal, sibling and
production sequence preservation, running-work recovery, retained receipts,
recreated-stage idempotency, damaged plain/keyed claims, migration backfill and
real PostgreSQL lock contention against deletion. Selected state, API,
scheduler and gateway contracts pass. Independent sqlc regeneration matches;
OpenAPI lint passes with warnings, the Node client builds, and eight selected
Python tests pass. These are the local verification gates for this increment.

Full clone publication and producer activation remain closed. Queue, cron,
broker and completion-destination bindings still require scoped ownership;
provider checkpoint consistency, complete resource orchestration, promotion,
and native x86_64 KVM acceptance remain required for the full feature.

### 2026-10-01: stage queue configuration and immutable clone capture

Queue definitions now have a complete environment-owned collection in the
immutable workload settings. It records logical binding and queue names,
delivery mode, workload class, enabled state, concurrency and retry policy.
It excludes runtime consumer IDs, leases, counters and messages. An absent
collection remains a legacy/uninitialized value; a complete empty collection
cannot inherit current production bindings. Collection edits share the workload
revision CAS and the environment protection transaction, including no-op writes.
The collection retains its clock after deleting its final definition. Reads for
a deployment use its pinned settings rather than the current desired head.

Atomic clone admission now captures queue definitions in the same repeatable-read
transaction as the selected artifacts, settings and other configuration. Legacy
production captures retain private source row IDs for later identity remapping;
stage-owned definitions retain logical names without production consumer IDs.
Both the policy and settings hashes cover the canonical queue definitions. A
source stage without an owned collection cannot adopt nonempty production queues.
Wrong account ownership aborts capture without creating a partial operation.

A leased queue catalogue reader authenticates the committed configuration root
and worker token before returning defensive copies. Subsequent production edits,
desired stage edits and live source ownership changes do not alter a committed
capture. Missing or damaged catalogue proof never falls back to the live source.
The sqlc schema snapshot now includes the established queue configuration table;
the new capture query is generated through sqlc.

MemStore and migrated PostgreSQL contracts cover isolated edits, stale revisions,
protected no-ops, canonical hashes, pinned deployment reads, complete empty
collections, frozen clone replay, lease authentication, foreign ownership and
damaged capture rejection. These establish configuration persistence and capture.
Public scoped queue editing, isolated consumer projection and message partitions,
admission/dispatch ownership and activation proof remain required. Qualification
and clone publication reject queue collections until that proof exists, including
complete empty collections. These contracts do not establish native runtime or
provider data-copy acceptance.

### 2026-10-01: scoped queue configuration API and CLI

Stage workloads expose GET and PUT at
`/v1/projects/{slug}/environments/{environment}/workloads/{workload}/queue-bindings`.
Both methods verify the account, project, registered stage and workload ownership.
The PUT body contains `expected_revision` for the complete workload settings head
and a required complete `bindings` array. An empty array clears definitions;
an omitted/null array is invalid. Protected stages and stale revisions conflict.
The response contains logical definitions, collection/workload revisions and the
configuration hash, without production binding IDs. An uninitialized collection
returns `environment_queue_collection_unavailable` and the workload revision in
`X-Gregale-Workload-Revision`, including zero for a new settings head.

The CLI exposes the same collection through:

```sh
gregale projects environments queues get shop staging shop-worker
gregale projects environments queues set shop staging shop-worker --file queues.json
```

`queues.json` contains the workload revision observed before editing and all
desired bindings, for example `{"expected_revision":4,"bindings":[]}`. The set
command also accepts stdin. It requires an explicit stage and revision and never
uses the production queue API. Existing deployments keep their pinned collection.
Responses and human output report consumer activation as unavailable; saving a
definition does not provision a consumer or enable qualification/promotion.

Legacy queue-binding CRUD, status and the simple queue-workload endpoint now
reject stage/ambiguous environment or scope queries before production access.
Create validates selection before idempotency reservation/replay, so a stage
refusal cannot poison a production receipt and a production receipt cannot answer
a stage request. Existing production receipt identity is preserved.

Contracts cover complete replacement and clearing, no-op/stale/protected writes,
foreign account/project ownership, function push validation, plan restrictions,
no accidental consumer creation, legacy selector/replay isolation and CLI routing.
OpenAPI and generated Node/Python clients describe the scoped API. The generated
CLI reference now includes queue commands and preserves the full-copy/status
commands through their source manifest rather than hand-edited generated text.
Full consumer isolation, data checkpoint orchestration and promotion acceptance
remain required for fully copyable stages.

Selected MemStore/migrated PostgreSQL queue, capture and qualification contracts
pass, including worker release membership with revision retention configured.
Selected API/CLI, scope, idempotency and generated-reference contracts pass.
OpenAPI lint passes with warnings, the Node SDK builds, and nine selected Python
SDK contracts pass. These local gates do not establish full native/provider
acceptance or complete configuration coverage.

### 2026-10-01: atomic preparation of owned queue consumers

A stage deployment can prepare its complete pinned queue collection through
`PrepareProjectEnvironmentQueueConsumers`. Preparation verifies the account,
project, registered environment, active workload, live deployment and immutable
workload settings. PostgreSQL locks environment ownership before app ownership
and the deployment; retries serialize on that deployment. The complete parent
record and all consumer rows commit together. An explicit empty collection gets
its own record, while an uninitialized collection cannot inherit production.

Each deployment and sibling environment gets fresh physical consumer IDs. A
retry of the same preparation returns the persisted IDs. Disabled definitions,
delivery mode, workload class, concurrency and retry policy are preserved. The
parent authenticates the complete collection revision, count, settings hash and
logical book hash; every consumer authenticates its definition. Reads reject
missing children, damaged definitions, unknown fields, altered hashes and
foreign ownership. A damaged persisted projection cannot be repaired implicitly
by re-running preparation. Later desired edits retain older deployment settings
and consumer identities, and the next deployment receives a fresh projection.

The new runtime-set and consumer tables are operational reset boundaries in the
clone schema registry. Production queue binding rows and triggers are untouched.
Environment deletion removes prepared consumers with the owned workload specs;
the existing live-deployment guard still applies. Ordinary workload edits now
preserve the owned queue collection, including explicit empty collections.

The only supported runtime-set state is `prepared`. Preparation does not admit
queue messages, activate a worker, reserve account capacity or establish queue
dispatch isolation. Qualification and clone publication remain unavailable until
message partitions, producer ownership, quota-aware claims, delivery and recovery
checks exist. The public queue API continues to report activation as unavailable.

Selected MemStore and migrated PostgreSQL contracts pass for owned/pinned
preparation, concurrent retries, complete empty collections, new deployment
identities, configuration edits, environment deletion locks, idle cleanup,
injected partial-write rollback and damaged/unknown-field rejection. Existing
queue configuration/capture, invocation ownership/cleanup and migrated schema
coverage contracts also pass. Independent sqlc regeneration matches the generated
files and `git diff --check` is clean. These local contracts do not establish
message dispatch, full configuration coverage, provider copying or native VM
acceptance.

### 2026-10-01: production queue consumer boundaries

Production queue triggers previously selected pending work by app and source.
That selection could claim a stage-pinned delayed task, and a production trigger
could hide the same task from the generic drain. Generic due lists and the drain
now retain environment-owned tasks regardless of production trigger definitions.
Their ordinary quota-aware claim and pinned deployment delivery paths apply.

Named and retained legacy queue pollers exclude environment-owned rows and owned
stage revision/release pins before the candidate/batch limit. The ownership
checks also apply to named claims, active production concurrency counts, partial
batch releases, retry, acknowledgement and dead-letter callbacks. Header matching
accounts for case, whitespace and supported UUID spellings. A missing ownership
marker cannot make an owned stage pin eligible for a production consumer.

The named claim takes the environment ownership lock before lane/row/binding
locks and verifies production eligibility again at row lock and update. All
changed poller, claim and due-list queries are generated through sqlc. A shared
typed invocation conversion preserves private environment ownership, quota and
work-lane metadata along with the persisted delivery envelope.

These boundaries do not activate prepared stage queue consumers or admit stage
queue messages. Their isolated message partition and consumer claim/dispatch
proofs remain required, along with complete resource and data-copy strategies.

MemStore and migrated PostgreSQL contracts verify that production triggers do
not hide stage delayed tasks, their quota-aware claims retain ownership, and
production named claims reject owned stage rows/pins without mutations. Poller
contracts cover delayed, named and retained unnamed queues, forged acknowledgement,
retry/dead-letter/release callbacks, preserved stage leases/account reservations,
and a 1,100-row stage backlog that must not consume the production candidate
budget. Existing keyed queue receipt, concurrency, fairness, paging, quota,
invocation ownership/cleanup, consumer preparation and generic drain checks pass.
The drain's simulated gateway/VM contract selects the pinned stage deployment;
this is not native VM acceptance. Independent sqlc regeneration and the whitespace
check pass. Complete stage queue dispatch and full cloning remain unverified.

## Deployment-owned stage queue message admission (implementation increment)

A private state-store admission path now requires an explicitly selected live
stage deployment and a previously prepared complete queue runtime set. It resolves
an enabled logical binding from the pinned workload specification, authenticates
revision or release membership, freezes the binding's retry settings, and writes
the message and its operational ownership record atomically. Generic enqueue
continues to reject shared producers pointing at stages. The internal admission
supports every valid worker/job pull/push and function HTTP push definition.

The ownership record retains environment, account, app, deployment, runtime set,
consumer, workload specification and configuration/definition hashes, together
with the server admission clock, canonical revision/release pin hash and logical
queue name. A different release graph reusing the same deployment cannot rewrite
a previously admitted message’s graph. Delivery and claim verify
that record against the complete pinned projection. Missing, stripped or changed
ownership, source, queue, retry settings, pins or hashes cannot be treated as
production or ordinary async work. These messages and records are operational
state and are reset at clone; they never become copied production messages.

Queue claims require the account-quota-aware path. Consumer concurrency counts
all dispatching or quota-reserved messages in the environment/app/logical queue
domain, including prior deployment generations and expired unreaped leases.
PostgreSQL performs that count after reserving the account quota row, whose lock
serializes competing claims across consumer generations. Any rejection rolls
back the reservation and message transition. MemStore provides the same atomic
checks under its mutex. Production and sibling environments have independent
consumer limits and share the account's existing total quota.

Idle environment deletion authenticates retained queue ownership and the complete
pinned projection before removing messages and dependent operational consumer
records. Retired deployments and expired release pins remain usable as cleanup
evidence; claims and delivery require live, usable pins. Busy reservations block
deleting the environment. Foreign or corrupted ownership blocks the entire
cleanup. The cleanup query fetches queue-owned IDs, rather than collecting all
stage message payloads in memory. MemStore copies envelope bytes and optional
fields so returned values cannot rewrite stored delivery intent or leases.

Public queue activation, class-specific consumer dispatch, clone qualification
and full clone publication remain gated. This increment supplies message
ownership and atomic concurrency admission, not complete stage queue execution
or the full resource/data-copy orchestration. Native VM/provider acceptance,
common database/object checkpoints, remaining resource isolation strategies and
production promotion/rollback still require completion.


MemStore and migrated PostgreSQL contracts cover atomic admission/rollback,
namespace ownership, frozen workload/retry/revision/release inputs, all valid
consumer classes/modes, fresh message identities across UUID spellings,
concurrent consumer/account admission, cross-deployment logical domains,
production/sibling separation, expired-lease recovery, completion/cancellation,
retired-deployment cleanup and corrupted ownership without partial mutations.
Existing consumer preparation, work-policy admission/lifecycle, environment
ownership/cleanup, due-list, quota, schema coverage, production queue poller and
generic drain contracts also pass. The final selected run completed state in
154.530 seconds and scheduler in 18.526 seconds. Independent sqlc regeneration
and the whitespace check pass. This evidence is local state/scheduler coverage;
full VM/provider acceptance and full clone capability remain outstanding.

### Production queue diagnostics and failed-event isolation

Legacy app-only queue readers now own production. The PostgreSQL
`production_invocation_work` view and the equivalent in-memory predicate exclude
persisted environment owners, private queue/work admission records, and owned
stage revision/release pins. Pin matching handles folded header names, compact
UUIDs, braces, URN prefixes and whitespace independently of release expiry.
Filtering precedes counts, page limits, cursor anchors and mutations.

This boundary applies to app/named-queue state, producer backlog admission,
replaceable work-lane counts, queue peeks, dead-letter pages, queue completion
notifications, acknowledgements, queue replay, and the pending-per-app rollup.
Queue replay also checks the URL's app before mutation. Completion notifications
are hints: both their predicate and the final payload read enforce ownership.
Returned in-memory envelopes do not alias stored payloads, leases or retry data.

Invocation-derived entries in the unified failed-event ledger have a durable
`environment_owned` marker. A database trigger records stage ownership when an
event is captured, preserves it on later updates, and the migration backfills
existing failures from source ownership or retained revision/release pins.
Source retention cannot turn an owned stage failure
into a production event. App/account reads, cursor anchors, individual and bulk
replay, and individual and bulk discard filter the production projection.
Global ledger retention still removes expired operational evidence without
changing source work. The schema registry records the new operational column.

Legacy queue/inbox and unified failed-event HTTP routes reject stage or
ambiguous selectors. Mutation guards precede idempotency lookup so an existing
production receipt cannot satisfy a stage-selected request. Handler extraction
keeps every changed HTTP handler within the repository's 50-line convention.

Prepared stage queue messages remain private and excluded from production
consumers. Public stage queue activation and delivery, the coordinated database
and object checkpoint, complete configuration/resource strategies, promotion
and rollback, and native VM/provider acceptance remain required for the full
one-command clone capability. These isolation changes do not qualify a stage
for promotion or open full-clone admission.

Verification for this increment: the final focused state run passed in 18.780
seconds against PostgreSQL 16 and MemStore. It covers shared queue names across
production/two stages, stage backlog filtering before limits, counts/oldest age,
leases and quota remaining unchanged by reads/rejections, defensive payload
copies, foreign queue and unified-ledger cursors, bulk replay/discard,
damaged owners/pins, deleted sources, migration rollback/reapplication/backfill,
legacy queue replay/state/peek and exhaustive schema-registry coverage. The
final API run passed in 1.612 seconds, including stage IDs/notifications,
selector validation before receipt replay, production app ownership, existing
queue/inbox APIs, project environment queue configuration, app/account unified
DLQ and dashboard failed-event operations. Production queue poller contracts
passed in 11.429 seconds and queue scaling contracts in 0.630 seconds.
Independent sqlc 1.31.1 regeneration matches checked-in output; the whitespace
check and changed-handler size check pass. These are selected local tests, not
a full-suite or native VM/provider acceptance claim.

### Stage queue producer depth admission

Private stage queue enqueue now enforces the account's current
`api.Limits.MaxQueueDepth` in an independent `(environment_id, app_id)` domain.
Every queue name and deployment generation shares that workload's depth; a
binding rename or new deployment cannot create another capacity allowance.
Production and sibling environments retain their separate backlogs. Free-plan
accounts cannot use private stage queue admission, and a plan change affects
subsequent admissions without rewriting pinned consumer definitions.

MemStore checks capacity under its existing mutation lock. PostgreSQL acquires
an environment `FOR NO KEY UPDATE` lock before app/deployment ownership locks,
then checks the domain and inserts the invocation plus private admission proof
in the same transaction. This serializes concurrent producers across deployment
generations while remaining compatible with the claim path's environment
key-share lock. Existing deletion locks still take precedence. SQLC queries
select the domain through its ownership indexes before counting.

Pending/dispatching rows and unreleased reservations retain their depth,
including expired leases that have not been recovered. Private admission
ownership remains authoritative when a row's mutable environment/source fields
are damaged; persisted invocation ownership also counts a queue whose admission
proof is missing. Over-capacity failures leave no row or proof and do not
reserve async claim capacity. Completion and cancellation free depth normally.
No new plan limit is introduced.

Worker/job delivery requires a pull consumer path: the existing request wake
and HTTP gateway reject workloads without listeners. HTTP function push uses
the request transport. Producer depth admission is a prerequisite for those
class-specific stage paths; public activation and full-clone qualification
remain unavailable until the entire runtime contract is wired
and verified. Preparation continues to cover all supported consumer classes.

Verification: the final selected state run passed in 71.973 seconds, covering
MemStore and PostgreSQL producer races across queue names/generations,
production/sibling separation, authoritative plan changes, expired leases,
terminal release, damaged ownership and no partial row/proof/quota writes.
Existing private queue ownership, class/mode preparation, consumer concurrency,
cleanup, production queue boundaries and account quota contracts also passed.
The API caller regressions passed in 1.869 seconds and scheduler queue/drain
regressions in 24.382 seconds. Independent SQLC 1.31.1 generation and the
whitespace check passed. Full suite and native VM/provider gates remain open.


### Private stage queue claims and delivery receipts

The private store transport now claims the next due message in one selected
stage deployment and pinned binding. It orders by due time, creation time and
message ID, excludes future messages and breached deadlines, and never searches
production or another stage/deployment. The adapter must name the pinned
transport mode. This supports the pending-message pull needed by worker/job
consumers and the same lease primitive for push adapters; preparation still
covers every supported consumer definition, including HTTP function push.
This is a store contract, not evidence of native worker/job execution or an
HTTP push runtime adapter.

Claim resolves the complete owned consumer book, authenticates the message's
private admission and selected pin, reads the current account plan/status and
abuse hold, and enforces the existing account and logical consumer concurrency
limits. Lease duration is positive and bounded by the account's existing async
invocation deadline limit. PostgreSQL takes environment/app/deployment ownership
locks first, then reserves the account counter before checking consumer
capacity across generations and claiming the message. The invocation transition,
reservation and receipt insert commit together. MemStore mirrors this under its
mutation lock. Empty reads and rejected claims leave no quota, receipt or attempt
increment.

Every delivery attempt returns a fresh cryptographically random 256-bit opaque
receipt. Only its SHA-256 digest is persisted, alongside the attempt, issue and
expiry times and a digest of the complete admission owner. Completion and retry
require this receipt in the same selected scope, a matching frozen consumer and
pin, the same current attempt and lease, and a live lease/deadline. An expired,
recovered, cancelled, wrong-scope, duplicate or previous-attempt receipt cannot
acknowledge or retry a new delivery. Retry uses the message's pinned policy,
clamped to the current account plan's finite attempt budget; each transition
away from dispatching releases its reservation once. Lease recovery consumes
that attempt budget too: the next scoped claim moves an exhausted pending
message to stage dead-letter without reserving quota or issuing a receipt,
and a subsequent read can consume the next message. Deployment retirement
stops claims while allowing an existing valid lease to finish.

Generic invocation discovery, claims and finish methods cannot bypass a receipt-owned
attempt. Their PostgreSQL receipt check observes the invocation row lock before
reading the receipt, and their mutations/counters roll back on rejection.
Receipt ownership survives damage or loss of the admission proof: the receipt
references the invocation directly, and production queue readers, rollups,
queue poller selection/claim/release/retry/finish and retained failed-event
ownership exclude receipt-owned work even when environment and pin fields are
lost. Receipt rows cascade with invocation retention and are explicitly
registered as operational state that resets at clone. Downgrading the receipt
migration is rejected while receipt-owned messages remain, preserving their
ownership and acknowledgement fence.

Public stage ingress/activation, consumer access credentials, all native
class-specific adapters and full-clone qualification remain gated. This change
does not enable the one-command full clone or claim an independent coordinated
PostgreSQL/object-storage checkpoint. Those runtime/provider and complete
configuration gates remain part of this ADR's full objective.


Verification: the state regression run passed in 161.299 seconds, covering
existing private queue admission/preparation/depth/concurrency/cleanup,
production queue boundaries, generic invocation completion/retry/quota, keyed
work lifecycle and migrated schema coverage. The final focused state run passed
in 31.768 seconds, including all five supported class/mode definitions,
scoped FIFO selection, future/deadline exclusions, concurrent claims and
completion, receipt rotation, retries and timeout attempt budgets, cancellation,
lease recovery, retirement, failure rollback, lost ownership, generic drain
filtering before page limits, migration rollback/reapplication and schema policy.
API regressions passed in 1.434 seconds and scheduler queue/drain regressions in
17.119 seconds. Final independent SQLC 1.31.1 regeneration matches checked-in
output and the whitespace check passes. These are selected local tests; full
suite, lint and native VM/provider acceptance remain open for the full feature.

### Deployment-scoped live environment reads

The guest metadata environment endpoint derives its deployment, app and account
from the accepted instance-bound Firecracker stream. Its existing `default`
request selector means the running deployment's values. It cannot select another
deployment or environment. Named production, legacy default and stage values
remain separate row sets, including when a selected row set is empty.

The store reads deployment ownership and plaintext environment values in one
PostgreSQL statement snapshot (or one MemStore critical section). App deletion,
failed/cancelled deployments, incompatible project ownership and broken pins
reject the read. Pinned deployments retain their original environment UUID in
`deployment_runtime_environment_owners`. This operational marker survives
environment/spec/pin deletion and cannot be rebound to a recreated environment
with the same slug. It cascades only when deployment history is removed. The
migration backfills existing pins and rejects rollback while owners remain.
Legacy project deployments without pins require an environment that predates
the deployment; they cannot adopt a later replacement stage.

Live environment reads no longer use an application-wide cache or rely on
notification delivery for isolation and freshness. Each request revalidates
ownership and reads the current selected values. An opaque content revision
includes deployment, scope and environment lifetime and changes when any key
is removed, including a key older than the latest modification timestamp.
The framing, request dispatch and secret-reload helpers are shared across build
targets so their protocol contracts run without KVM; Linux retains the native
Firecracker listener registration.

This increment covers the plaintext live environment endpoint. Secret lifetime
fences, boot/restore consumers and native stage queue adapters still require
integration and acceptance. It does not open public full-clone activation or
establish a coordinated database/object-data checkpoint.

Verification: the final focused MemStore/PostgreSQL state run passed in 67.386
seconds, covering scope separation, empty projections, ownership, stage
deletion/recreation, one-snapshot reads, lost pins, immutable rebinding, migration
backfill/rollback, deployment-history purge, schema coverage, queue receipts and
workload clone/promotion regressions. Shared runtime environment and existing
secret-reload protocol tests passed in 0.787 seconds. Independent SQLC 1.31.1
regeneration matches checked-in output, and the whitespace check passes. The
vmmd test binary cross-compiles for native Linux x86_64; it was not executed on
a KVM host. Full suite, lint, test-metal, leakcheck and VM/provider acceptance
remain open for the complete feature.

### Owned runtime values for boot and live secret reads

The runtime value reader now captures plaintext values, sealed secret inputs,
main/sidecar secret grants and reload opt-ins together with the deployment's
environment owner. PostgreSQL uses one statement snapshot; MemStore uses one
critical section and copies mutable byte slices and maps. It retains the
deployment/environment lifetime checks described above. Production, legacy
default and stage values remain distinct, including empty scopes.

Wake, snapshot priming, migration and app-task runtime preparation use this
snapshot for plaintext and main/sidecar secret selection. A failed or mismatched
read prevents boot rather than silently omitting configuration. Wake reads the
snapshot before reserving an instance, and derives its ephemeral-secret restore
policy from that same secret set. This removes the separate policy/payload
reads that could otherwise permit restore while supplying an ephemeral secret.
Sidecar declarations retain their immutable layer ordering and positive grants.

Live guest secret reads use the trusted instance's deployment/app/account tuple
to obtain the same owned snapshot. An old VM cannot adopt secrets from a deleted
and recreated stage with the same slug. Main and sidecar reload opt-ins are read
with the secret grant and sealed rows, preserving revocation behavior.

Secret delivery/reload observation writes still need transactional deployment,
environment-lifetime and sealed-envelope fences. Scope-specific park/reaper
policy, native stage queue adapters, the coordinated database/object-data
checkpoint and all full-clone activation gates remain open. This increment does
not enable public full-clone activation or establish native VM acceptance.

Verification: owned value/environment MemStore and real PostgreSQL contracts
passed in 69.309 seconds, including scope/grant isolation, defensive copies,
MVCC visibility, deletion/recreation, lost pins and retained lifetime owners.
The scheduler gate passed in 5.970 seconds, covering wake/prime, migration,
app-task runtime preparation, coherent main/sidecar values under rotation,
ephemeral-secret restore policy, failed-read lock release/retry and real
PostgreSQL restore-pressure selection. Guest runtime environment/secret protocol
contracts passed in 0.846 seconds, including an actual MemStore stage
deletion/recreation. API clone/queue/workload regressions passed (API 0.550
seconds, apid 1.246 seconds). Independent SQLC regeneration matches checked-in
output and the whitespace check passes. The additional Linux x86_64 test-binary
cross-compile ran out of host disk space; this increment has no completed native
build/VM evidence. Full suite, lint, test-metal, leakcheck and provider acceptance
remain open for the complete feature.

### Transactional secret reload and acknowledgement ownership

Guest projection/signal reports and application acknowledgements now carry a
host-generated fence from the owned runtime snapshot. The fence fingerprints
the deployment, environment lifetime, sealed secret book and main/sidecar
grants, excluding mutable delivery observations and plaintext values. Secret
creation time distinguishes a deleted/recreated row even when its envelope and
delivery version are copied back unchanged.

Guest revisions use the same owned identity and the selected secret rows,
including their creation lifetime and grant configuration. They also include
the workload identity. A delayed guest revision cannot acquire a fresh host
fence by matching the copied envelope of a replacement row. Changes to an
unselected secret do not change the guest revision, while the host's complete
book fence still detects intervening mutations during a write.

Both stores revalidate the fence in the observation write transaction/critical
section, including empty projections. PostgreSQL locks the environment before
app/deployment ownership, retained pins, reload opt-ins and sorted secret rows.
Main summaries, per-runtime observations and acknowledgements use SQLC queries
and roll back together on conflict. Revocation acknowledgements are limited to
the instance's exact scope. Historical unfenced callers are accepted only for
unowned production/default deployments; a stage or retained ownership marker
requires a fence even after its current pin disappears. Stopped instances cannot
submit a new owned reload acknowledgement.

MemStore secret deletion now cascades per-runtime observations everywhere,
matching PostgreSQL's scoped secret foreign key. Stage deletion/recreation,
managed credential cleanup and clone compensation cannot attach old
observations to a replacement secret with the same key and version.

Boot/start secret delivery summaries still require these transactional fences.
Native stage queue adapters, scope-specific lifecycle/reconciliation, coordinated
PostgreSQL/object data capture, complete configuration strategy coverage and
full-clone activation/qualification remain open. This increment does not enable
the public one-command full clone or establish native VM/provider acceptance.

Verification: the expanded MemStore and real PostgreSQL gate passed in 75.250
seconds, including owned snapshot/lifetime contracts, transactional report/ack
fences, a PostgreSQL writer observed waiting for an environment deletion,
empty revocation acknowledgements, per-workload observations, managed secrets,
object credentials and clone/deletion/rollback regressions. Guest protocol
contracts passed in 1.109 seconds; API/apid clone, queue, workload and secret
regressions passed in 0.693/1.780 seconds. Independent SQLC 1.31.1 output matches
the checked-in files, and the whitespace check passes. The vmmd test binary
cross-compiles as an x86_64 Linux ELF; it was not executed on KVM. Full suite,
lint, test-metal, leakcheck and provider acceptance remain open.

### Owned boot secret delivery summaries

Wake and snapshot priming now carry the host-generated sealed configuration
fence from their single owned runtime snapshot through the unlocked VM start
window. Main and sidecar delivery candidates share that same complete-book
fence. Completion does not acquire a newer snapshot to authorize an older
payload. The store requires this fence for every boot delivery write.

Both stores validate the deployment, original environment lifetime, sealed
envelopes and grant configuration again in the write transaction/critical
section. They also require the exact instance's current wake ID. PostgreSQL
locks the instance attempt, and the entire candidate batch is checked before
any summary is changed. Rotation, resealing, identical-envelope recreation,
stage recreation or a changed wake attempt rejects the old completion without
attributing it to replacement inputs.

A successful delivery requires an instance that still holds runtime resources.
Failure summaries also accept the same attempt after its instance becomes
FAILED; STOPPED instances cannot write a new boot summary. A later failure
cannot downgrade an already delivered version. Failure reasons use the closed
`runtime_start_failed` code. Delivery writes use SQLC; its schema snapshot now
includes the existing delivery columns from migration 20260922174018492,
without adding a new database migration.

This increment covers delivery observations, not authorization to activate the
complete-clone feature. Native stage queue adapters, scope-specific lifecycle
and reconciliation, coordinated PostgreSQL/object capture, remaining resource
strategies, complete activation and qualification, and native VM/provider
acceptance remain open.

Verification: the final expanded MemStore/real PostgreSQL gate passed in
122.873 seconds, covering boot and reload fences, same-envelope recreation,
version-preserving reseals, rejected partial batches, current failed attempts,
stopped attempts, exact wake IDs, deletion/recreation, a boot writer observed
waiting for an environment deletion, managed secrets, object credentials and
clone/deletion/rollback regressions. Scheduler wake/prime, main/sidecar delivery,
migration and app-task regressions passed in 1.179 seconds; API secret and clone
regressions passed in 1.634 seconds; guest runtime protocols passed in 0.803
seconds. Independent SQLC 1.31.1 generation matches the checked-in output and
the whitespace check passes. Scheduler and vmmd test binaries cross-compile
as Linux x86_64 ELF files; neither was executed on KVM. Full suite, lint,
test-metal, leakcheck and provider acceptance remain open.

### Owned snapshot parking and isolated production pools

Parking now checks the deployment's owned runtime values when evaluating
ephemeral secrets and at each existing capture freshness boundary. A deleted
or recreated environment cannot supply policy for an older VM. Migration and
paused restore share the owned configuration snapshot used to construct their
payload; paused restore checks that configuration again after the VM RPC and
rejects changed plaintext, sealed values, grants or environment ownership.

Production warm-pool reconciliation resolves the selected production/default
release and its pinned settings before computing its target. Sibling stage
rows neither satisfy that target nor enter production cleanup. Obsolete
production releases and incompatible RAM/mode rows are retired; ephemeral
production values retire only production paused capacity. Warm promotion reads
owned inputs before resuming, rejects recreated stage ownership and retires
selected incompatible or ephemeral candidates without touching sibling pools.

Periodic recovery uses a conservative bulk SQLC candidate read for shared
positive targets, live production deployment pins and retained paused rows,
filtered by scheduler ownership. A zero shared target cannot hide a positive
pinned target or cleanup after a missed notification. A failed candidate read
falls back to reconciling the owned app list. Idle paused-pool counts are now
separate for each deployment and use its pinned target, preventing production
recovery from being undone by the subsequent idle pass.

These checks are not transactional runtime or snapshot publication fences.
Delayed imaged publication, changes after a paused restore recheck, stored
paused-payload revisions, scope-specific configuration stamps and serving
floors/billing remain open. Native stage pool fills, remaining configuration
and customer-data strategies, full-clone activation/qualification and native
VM/provider acceptance are also unfinished; the public one-command full clone
remains unavailable.

Verification: scheduler parking, prime, migration, boot-delivery, warm-pool,
promotion and reaper regressions passed in 1.425 seconds. The shared MemStore
and real PostgreSQL candidate contracts passed in 3.571 seconds, including
pinned targets after desired-head edits, retained stage rows, deleted apps,
superseded production pins and scheduler node ownership. Independent SQLC
1.31.1 generation matches the checked-in output and the whitespace check
passes. The scheduler test binary cross-compiles as a Linux x86_64 ELF; it was
not executed on KVM. Full suite, lint, test-metal, leakcheck and provider
acceptance remain open.

### Snapshot publication retains original environment ownership

The sole snapshot-row writer now validates the original deployment environment
inside the insertion transaction/critical section. PostgreSQL discovers the
owner without taking locks, then locks that exact environment before the app,
deployment and immutable pins. It rechecks the owned runtime environment after
locking, matching environment deletion's ordering and retaining serialization
with the existing configuration-change stamp trigger. Deleted or recreated
stage ownership cannot publish a delayed warm or init capture.

Stage notifications require a matching source instance. Its current start
time must equal the captured start time, so an earlier runtime cannot publish
after the same row has started again, even without a config-change stamp.
Historical production/default notifications remain accepted without a source
only when no app configuration-change stamp exists. New owner, source and
stamp reads/locks use SQLC. Imaged's retention-policy reads use the same owned
runtime values instead of a slug lookup. Failed/cancelled snapshot attempts
acknowledge redelivery before reading runtime values, preserving referenced
artifacts and avoiding repeated smoke attempts.

Verification: the expanded MemStore/real PostgreSQL gate passed in 23.448
seconds, including original and replacement lifetime publication, sibling
source rejection, exact source start times, existing config-stamp fences,
owned runtime reads/pins and warm-pool candidates. One PostgreSQL test observes
the snapshot writer blocked by the specific environment-deletion transaction
before committing it and asserting rejection. Focused imaged publication,
activation, redelivery, ephemeral policy and artifact-cleanup regressions
passed in 1.360 seconds; scheduler regressions passed in 1.597 seconds.
Independent SQLC 1.31.1 output matches, the whitespace check passes, and the
scheduler cross-compiles as a Linux x86_64 ELF without KVM execution.

The full imaged suite still fails
`TestHandleNotification_AppChanged_Deleted_CarriesAppID` and
`TestRunGCTick_PerEvictionSQLCount`. Both reproduce with an unmodified
`a9dca5680` source overlay; artifact lifecycle/GC integration remains open.
An earlier expanded state run exhausted host disk during migration setup;
the 23.448-second rerun passed after superseded task cache archives were freed.
Captured configuration revisions, scope-specific change stamps and GC/floors,
transactional paused runtime publication, native stage adapters, coordinated
customer-data capture, complete strategies and activation/qualification, full
suite/lint and test-metal/leakcheck/provider acceptance remain unfinished.


### Snapshot retention follows environment lifetimes

Snapshot GC now groups rollback generations by app and original environment
UUID, using normalized production/default scope only for genuine legacy
rows without an environment. Each deployment's immutable warm-snapshot policy
controls its tiers, so desired-head or shared-App edits cannot alter retained
stage snapshots. Normal and pressure cleanup use the same generation policy;
account byte totals still span the account's stages. Lost original owners,
missing pins and terminal deployments are cleanup debt and do not consume a
healthy rollback slot. Deleted/recreated slugs cannot acquire old snapshots.

The normal, stale-retention and pending-deletion selectors carry original
ownership, pinned policy and exact physical rootfs keys through one SQLC join
or MemStore critical section. The schema snapshot now includes the existing
snapshot deletion tombstone column. Pending retries have no age cutoff,
including when a snapshot timestamp is ahead of the process clock. The GC
loop no longer reloads deployments per eviction and still uses durable layer
deletion claims: a shared stage image survives until its last retained
reference is gone. App cleanup checks authoritative deletion status before
removing snapshot captures, protecting active apps from replayed delete hints.

Verification: the focused MemStore and real PostgreSQL GC/retention gate
passed in 15.456 seconds. It covers pinned policy after both desired-head and
shared-App edits, all three selectors after stage recreation, lost owner/pin
records, age-fenced legacy ownership, future tombstone retries, and existing
slug/tier/storage-key/stale-retention contracts. The full imaged suite passed
in 6.039 seconds, including shared physical-layer retention and final deletion,
per-stage windows, pinned tiers, original lifetime separation and active-app
artifact protection. The two previous full-imaged failures are resolved:
the delete notification fixture now records the actual app deletion, and
physical rootfs metadata avoids per-eviction deployment lookups. Independent
SQLC 1.31.1 regeneration matches and the whitespace check passes. An earlier
expanded state run hit host disk exhaustion during fixture migration; the
focused rerun passed after superseded task archives were freed.

This closes snapshot retention isolation, not the complete clone contract.
Scope-specific capacity/admission/reaper floors and change stamps, captured
configuration publication fences, transactional warm publication, remaining
native adapters and resource strategies, coordinated customer-data capture,
full-clone activation/qualification and production-shaped acceptance remain
open. The public one-command complete clone is still unavailable. Full-suite
and lint gates plus native x86_64 KVM test-metal, leakcheck and provider
acceptance have not been completed.


### Idle reaping uses pinned environment policy

The native scheduler reaper resolves workload settings and original environment
ownership once per deployment on each tick. Running replicas contribute only
to their own environment lifetime's minimum floor; retained deployment
overrides are folded into that lifetime's floor. Default/production normalize
for legacy rows. Paused pools remain tied to the exact deployment payload.
Idle timeout, worker exemption, warm-pool target, scale-in cooldown duration
and eviction priority now come from the deployed pin rather than the mutable
shared App projection. Missing policy or deleted/recreated ownership cannot
authorize idle or aggressive scale-in. Every instance's app/account is checked
even when its deployment policy is cached.

Production prewarm windows apply against the pinned runtime floor, including
when the desired App floor is larger, and never protect sibling stage rows.
A stage-only idle park does not write the production scale-in timestamp or
emit a production floor-release audit. The existing production load signal
cannot authorize aggressive stage scale-in. The pure selector accepts an
explicit environment load key; a native scoped stage load feed remains to be
implemented before the full clone contract can support that behavior.

Verification: the final full scheduler package passed in 42.061 seconds on
macOS; the focused reaper/ownership/warm-pool gate passed in 1.070 seconds.
New native loop tests wake pinned production and stage generations, mutate
desired/shared settings, and verify independent minimum floors and idle
timeouts, stage-only scale-in stamp isolation, and production prewarm against
a retained pin. Pure and store-backed policy tests cover recreated lifetimes,
transient read failure, explicit stage load selection, worker/priority policy
and cached ownership checks. Existing conntrack, active-request, tail-task,
minimum-floor, cooldown, warm-pool and lifecycle regressions pass. VM calls
use the scheduler test fakes; this is not KVM or provider acceptance.

The idle floor and runtime policy selection are isolated, but admission caps,
minimum replica fills, billing, load/prewarm feeds, shared scale-out/cooldown
telemetry, debugger/audit aggregation and stage lifecycle/resource cleanup
still require environment ownership. Captured configuration and warm
publication fences, remaining configuration/resource strategies and native
adapters, coordinated customer-data capture and full-clone activation and
qualification also remain open. The public complete-clone command remains
unavailable. Repository-wide tests/lint and native test-metal, leakcheck and
provider acceptance remain unverified.

### Scaling history belongs to the original environment

Operational scale-in and scale-out clocks are now persisted per app and
original environment UUID. They reset for a cloned or recreated environment;
deployment generations in one lifetime share them. A stage never reads or
writes the production App clock projection. Pinned default/production aliases
share their production environment, and genuinely unpinned legacy aliases
share a production scope key. PostgreSQL legacy runtime-value ownership now
matches MemStore for those aliases, without inferring a production UUID from
a desired environment created independently of the deployment.

Stamp writers lock the original environment, app, deployment and retained pin,
then recheck ownership before publishing history. Lost pins or owners,
terminal deployments and deleted/recreated environments reject writes.
Environment deletion removes its operational clock rows. Production-only
compatibility stamps update existing production rows and the App projection.
Ordinary native wake admissions consult and stamp the actual deployment's
history. Idle and aggressive reaping use environment clocks and stamp the
actual parked instance's deployment once per environment.

Verification: the focused scheduler gate passed in 1.026 seconds and the full
scheduler package passed in 18.020 seconds on macOS. The combined MemStore and
real PostgreSQL scaling, runtime-value ownership, snapshot-publication and
clone-schema coverage gate passed in 35.472 seconds. Tests cover independent
stage/production cooldowns, retained history across generations, fresh
replacement history, compatibility aliases/stamps, caller pointer isolation,
foreign identities, lost owner/pin rejection and a PostgreSQL writer blocked
on deletion of its original environment. Independent SQLC 1.31.1 regeneration
matches; the whitespace check passes. Scheduler VM calls use test fakes.

Admission counters and their cold-start discriminator still use app-wide
concurrency. Explicit deployment reconciliation retains its existing gate
bypass. These paths, minimum/warm replica fills, load/prewarm feeds, billing,
debugger/audit aggregation and stage resource cleanup still need environment
ownership. Captured configuration/warm publication fences, remaining native
adapters and configuration/data strategies, coordinated customer-data capture
and full-clone activation/qualification remain open. The public complete-clone
command remains unavailable; repository-wide tests/lint and native x86_64 KVM
test-metal, leakcheck and provider acceptance remain unverified.

### Serving counts and startup recovery retain environment ownership

The scheduler ledger now retains an authenticated original environment key
alongside each instance reservation. Deployment generations share a serving
count only within that lifetime. Admit, snapshot transition, warm promotion
and release maintain it under the existing ledger mutex; paused/primes/tasks
continue to consume resident node capacity without serving concurrency.
Legacy production reservations retain their compatibility key.

Ordinary admission uses its own environment's count for cooldown cold-start
bypass and the no-signal minimum-floor decision. Production running replicas
therefore cannot hold a parked stage on cooldown or satisfy its no-signal
floor. The scaling-history and runtime-value reads must agree on the original
lifetime before a new VM is admitted; reaping also checks that agreement.
The actual selected deployment's scaling history is read once on ordinary
admission, avoiding the previous redundant read during logical resolution.

Startup recovery rebuilds original environment and deployment counters from
resident rows, caches policy per deployment, and restores CPU sizing from the
deployed pin. Already-resident over-cap rows remain accounted for through a
recovery-only concurrency bypass; subsequent normal admits still see the full
count. A deleted original stage is assigned an orphan deployment key, so its
resident RAM stays charged without contributing to a replacement lifetime.
Transient ownership failures abort startup instead of adopting a fallback.
Warm fills and missing-reservation repairs retain the owned environment key.

Verification: the focused environment/lifecycle/recovery gate passed in 1.197
seconds and the final full scheduler package passed in 18.318 seconds on
macOS. Contracts cover a stage cold-start beside running production, scoped
no-signal floors, cross-generation counts, snapshot/warm/release lifecycle,
recreated lifetime separation, retained orphan capacity, pinned CPU recovery,
over-cap recovery and transient ownership failures. A concurrent property
test matches environment counts to successful admissions, preserves the shared
plan cap and checks complete counter/RAM release. Existing literal-ledger
callers are supported through lazy index reconstruction. VM calls remain
test fakes; no native KVM/provider acceptance is claimed.

The configured concurrency ceilings and rollout grants still use aggregate
app counts; their environment policy is the next admission requirement.
Explicit deployment reconciliation retains its existing gate bypass. Scoped
minimum/warm fills, load/prewarm feeds, billing, debugger/audit aggregation,
resource cleanup, captured configuration/warm publication fences, remaining
adapters and clone strategies, coordinated data capture and full-clone
activation/qualification remain open. The public complete-clone command
remains unavailable. Repository-wide tests/lint and native test-metal,
leakcheck and provider acceptance remain unverified.

### Environment serving ceilings within the shared plan budget

Native admission now checks the selected deployment's environment serving
count against its deployed configured ceiling. Every environment still shares
the app's plan concurrency budget and the node's physical RAM, vCPU and CPU
limits. Desired configuration changes do not replace a deployed stage's limit.
The existing rollout allowance requires a serving generation in that same
environment; a new sibling stage cannot borrow production's allowance. Even
simultaneous environment rollouts remain bounded by the shared plan ceiling
plus one slot. Warm promotion and missing-reservation repair use these same
boundaries and retain the original owner. Public limit errors retain the
existing steady-plan ceiling and stable error code.

Valid pinned production and genuinely unpinned legacy production share the
production compatibility count, while retaining distinct original ownership
indexes. Stages and orphaned reservations do not contribute to it. Production
scale-in/out writes now synchronize existing production clock rows with the
App projection in the same PostgreSQL transaction, preventing legacy and
pinned generations from maintaining conflicting cooldown histories. Stage
history remains independent.

Verification: the focused capacity gate passed in 1.166 seconds. MemStore and
real PostgreSQL runtime-scaling contracts passed in 17.074 seconds, including
alternating legacy/pinned production clock writers and independent stage
history. The final full scheduler tree passed: scheduler 18.132 seconds and
all eight child packages. Tests cover independent deployed limits, shared
plan exhaustion, same-environment rollout prerequisites, concurrent rollout
bounds, warm promotion, recovered over-cap stage reservations, and mixed
legacy/pinned production. Independent SQLC 1.31.1 generation matches and the
whitespace check passes. VM operations use macOS test fakes.

Explicit deployment reconciliation retains its existing ordinary gate bypass.
Coordinated wakes, minimum/warm fills, load/prewarm feeds, billing, debugger
and audit aggregation, resource cleanup, captured configuration and warm
publication fences, remaining adapters and clone strategies, coordinated
customer-data capture and full-clone activation/qualification remain open.
The public complete-clone command remains unavailable. Repository-wide
tests/lint and native x86_64 KVM test-metal, leakcheck and provider acceptance
remain unverified.

### Coordinated wakes retain deployed environment and boot ownership

The engine selects an actual deployment and its original environment before
entering the wake coordinator. Production and stage requests cannot share a
leader outcome, and a replacement deployment or recreated stage cannot join
an old boot. Detached leaders preserve that selection. Native burst siblings
recheck it through ordinary admission, without taking the explicit-deployment
gate bypass. A changed selection refuses a continuation instead of admitting
on another generation. Initial burst and prewarm targets use only the selected
environment's serving count; the shared plan and physical node budgets remain
authoritative in every admission. Fan-out resolves deployed settings, replacing
the mutable App policy cache. This adds policy/ownership reads to coordinated
entry; its production latency has not been benchmarked.

App deletion forgets all of the app's deployment coordinator entries without
touching another app. Original stage lifetime checks also run on the existing
instance fast path. The current EnsureWake RPC remains production-only;
preview and exact-deployment gateway routes still use their scoped admission
path. Internal engine callers can use an explicitly scoped context.

Replacement testing exposed that a boot with no secret deliveries could
publish RUNNING after its original environment disappeared. Native wake and
prime now use a mandatory host-authored publication fence even for an empty
secret set. MemStore validates ownership and updates runtime/state under its
mutex. PostgreSQL locks the original environment, app, deployment, instance,
retained configuration pins and sealed inputs through a SQLC runtime/state
CAS. It verifies the exact app, deployment, node, wake ID and provisional
state. Lost owners/pins, recreated lifetimes and changed sealed inputs reject
publication. A failed native boot destroys its VM, releases the ledger and
retires its still-owned provisional row, preserving another reconciler's
state. Priming uses the same publication boundary and transition observations.

Verification: the focused wake/coordinator gate passed in 1.444 seconds before
the prime extension. The final full scheduler tree, including prime and
secret-rotation contracts, passed: scheduler 37.911 seconds and all eight
child packages. Real PostgreSQL and MemStore publication contracts passed in
8.358 seconds; a writer was observed blocked on deletion of its original
environment, then rejected after replacement committed. Contracts also cover
empty sealed inputs, wrong identity/epoch/node, lost pins, desired edits that
preserve deployed settings, retained readiness/request observations and
replacement/production independence. Schedd daemon tests passed in 1.206
seconds. The related gRPC and gateway suites passed in 1.034 and 50.724 seconds
before the prime extension; that broader run failed while linking scheduler
packages because the host disk filled. The final scheduler gate supersedes
those failed links. Independent SQLC 1.31.1 generation matches and whitespace
checks pass. VM operations remain macOS fakes; native KVM/provider acceptance
is not claimed.

Stage-native warm fills, producer load/prewarm feeds, floor aggregation,
captured plaintext/configuration publication fences, transactional WARM
publication, billing/audit/resource cleanup adapters, remaining configuration
and resource strategies, coordinated PostgreSQL/object-data capture and
full-clone activation/qualification remain open. The public complete-clone
command remains unavailable; repository-wide tests/lint, native test-metal,
leakcheck and provider acceptance remain unverified.

### Warm pools reconcile deployed stages and publish their original ownership

Scoped warm-pool reconciliation now selects an environment's active release
graph before traffic-bearing direct deployments. An unscoped call retains
production selection, including its legacy default lane. Dark direct rows
and desired workload heads cannot select a pool. Each selected deployment
supplies its immutable settings and original environment lifetime; sibling
paused rows cannot satisfy its target or enter its cleanup set. A proven lost
owner is retired through its physical instance, while an unavailable owner
read fails closed. Recreating a stage does not adopt its former paused VMs.

The notification and periodic paths discover every live environment plus
retained paused rows. Bulk candidate selection includes positive stage pins,
even when the shared App or the current desired head requests zero. All
environment fills in an app pass share the existing four-restore budget and
the physical node ledger. Paused capacity reserves RAM/vCPU/CPU without
consuming serving concurrency. A failed environment policy read does not
prevent another environment's recovery. Snapshot-less targets remain pending;
warm-pool filling does not cold boot.

Owned runtime publication now supports WAKING to WARM and WARM to RUNNING,
alongside ordinary wake and prime. It requires the captured deployment and
original environment fence, node, wake ID and expected state. Runtime identity
and lifecycle state are committed by the same SQLC CAS or MemStore mutex
operation. Restore and resume use this boundary; changed sealed inputs or a
lost environment detected at publication reject the transition. Cleanup uses
the expected provisional state and preserves another state writer. Conditional
terminal writes now stamp their retention anchor in that same SQLC update.

Verification: the focused scheduler pool gate passed in 2.175 seconds. Final
MemStore and real PostgreSQL contracts passed in 23.852 seconds, covering
stage/direct/dark graph selection, positive deployed pins after desired edits,
owned paused publication, replay and identity rejection, original-environment
deletion locks, sealed-input changes and conditional terminal retention.
The full scheduler tree passed: scheduler 56.466 seconds and all eight child
packages. Schedd daemon tests passed in 56.415 seconds. Contracts cover pinned
shape and scoped values, shared fill budgets,
periodic recovery, disable cleanup, recreated lifetimes, temporary ownership
failures, changes after the restore read and changes during warm resume.
Independent SQLC generation matches and whitespace checks pass. VM calls use
macOS fakes; this is not native KVM or provider acceptance.

The following section closes the plaintext publication and paused-runtime
configuration proof gaps identified at this step. Ordinary scoped wake
selection still has its earlier direct-deployment fallback and
needs alignment with graph selection where applicable. Producer load/prewarm
feeds, floor aggregation, billing/audit/resource cleanup, remaining adapters,
all configuration/resource clone strategies, coordinated isolated PostgreSQL
and object-data capture, durable one-command orchestration and qualified
promotion/rollback remain open. Public complete cloning stays unavailable.
Repository-wide tests/lint, native x86_64 KVM test-metal, leakcheck and provider
acceptance remain unverified.

### Runtime publication retains captured environment configuration (2026-10-01)

The owned runtime snapshot now includes the deployed workload specification,
its validated settings, deployment artifact inputs and built sidecar layers.
PostgreSQL reads these with scoped variables and sealed secrets in one statement;
MemStore uses one mutex window. Boot builders compare their loaded App and
Deployment inputs against that snapshot and use its sidecar layers directly.
Desired revision heads and delivery observations do not enter the fingerprint.
Unknown or hash-mismatched pinned settings fail closed. Empty App collections
with equivalent runtime semantics are normalized for SQL/JSON hydration; owned
work and queue pointers retain their explicit-empty behavior.

Wake, prime and paused restore require a configuration fingerprint at runtime
publication. It covers plaintext keys/values and row lifetimes, sealed inputs,
deployed settings, artifacts and sidecar configuration. The original environment,
app, deployment and retained specification remain protected through the instance
CAS. Variable/secret writers serialize on the app; deployment child writers
serialize on their deployment, including insertion into an empty set. Publication
reads committed value rows without taking tuple locks that could wait behind a
writer already blocked on those parents.

Publication stores the captured fingerprint with the physical instance, wake ID
and node in the same transaction as runtime identity and lifecycle state. A warm
resume must match that stored capture and the current owned inputs. Supplying a
new fingerprint cannot bless an old paused VM. Reconciliation retires stale or
unproved paused rows; promotion checks before the resume RPC and rechecks during
its atomic WARM-to-RUNNING publication. Missing historical proofs are not backfilled
from current configuration. Instance retention deletes its proof as well.

Focused MemStore and real PostgreSQL contracts pass through an isolated harness
containing eleven unchanged repository contract files and the original pool
fixture, importing the actual working-tree Store implementation. They cover
plaintext insertion/edit/deletion/recreation, sibling isolation, artifact and
sidecar changes, corrupted settings, durable proof reconstruction and refusal to
adopt new values. Blocking-query observations prove writer/publication ordering
in both directions, including secret, variable and sidecar tuples whose writers
wait on their parent. Legacy contracts also verify actual route, CIDR, egress-port and retry inputs,
including mutable App settings for deployments without a pin. The final focused
harness passed in 73.081 seconds. The full scheduler tree passed (scheduler
18.945 seconds and all eight child packages); schedd daemon tests passed in
1.042 seconds. These include missing/stale paused proofs before resume, edits
during resume and after the restore read, and production/stage isolation.
Independent SQLC generation matches and whitespace checks pass. The full state
package binary hit local disk exhaustion before linking; this harness is focused
evidence and does not stand in for the full state suite.

The global runtime-config timestamp and snapshot publication/cache invalidation
still require environment qualification; a stored VM proof is not a complete
snapshot lineage or migration handoff protocol. Ordinary scoped wake graph
selection, remaining resource/configuration adapters, coordinated isolated
PostgreSQL/object data capture, one-command orchestration, full qualification and
promotion/rollback remain open. Public complete cloning stays unavailable.
Repository-wide tests/lint, native x86_64 KVM test-metal/leakcheck and provider
acceptance remain unverified.

### Durable copying coordinator and target materialization (2026-10-01)

apid now polls the durable clone queue and drives an authenticated configuration
capture through database restoration, version-manifest object copying, fresh
PostgreSQL bindings and object credentials, target configuration materialization,
dark deployment creation, schedd prime notifications and publication checks.
Successful resource checkpoints retain the current operation revision for the
next step and lease release. Provider calls retain their lease deadlines. Errors
and readiness waits release the claim with a delayed retry; an unknown commit
outcome waits for lease expiry rather than adopting another worker's revision.
The worker logs stable reason codes without arbitrary provider error text.

The coordinator checks the frozen workload/configuration inventory and common
database/object capture point before provider copying. Pending/capturing work
still returns `data_checkpoint_unavailable`; it does not choose a wall-clock
point and call it a coordinated checkpoint. Compensation remains explicitly
unavailable. These phases do not materialize a target or publish a release.

A private materialization receipt commits in the same transaction as the target
configuration. It retains the original environment UUID and each workload's
original desired specification identity and hash. A retry reuses that lifetime
without recopying configuration. It rejects an edited desired head, corrupted
settings, or a deleted/recreated environment with the same slug. Deletion cannot
cascade away the receipt's original environment identity. Lease authority is
rechecked after lock waits before both first materialization and replay commit.
Publication also checks the receipt before app/resource locks and in its final
graph transaction.

Copying-phase checkpoints now allow `copying` and `verifying` resource statuses
while waiting for providers or schedd. Entering copying still requires captured
or ready resources. The resource set and captured source/version identities
remain immutable, and assigned target identities cannot be replaced. The new
integration path exposed this distinction: the previous gate rejected every
pending deployment's durable readiness checkpoint.

The schema registry now includes this operational receipt and the prior runtime
instance configuration proof table. Real migrated-schema capture had previously
rejected that unregistered runtime table; registering it does not assert a
customer configuration copy strategy or open complete admission.

Verification: the new coordinator/inventory/checkpoint tests and five real
PostgreSQL coordinator contracts pass (12.293 s), including committed-but-lost
materialization acknowledgement, failed prime handoff, worker takeover,
independent shared-database/bucket preparation, original object-version copying,
no duplicate targets, mixed capture points rejected before provider copy,
partial workload readiness, developer edits, environment recreation and delayed
checkpoint waits. Existing API clone worker/admission regressions pass (6.525 s).
Four unchanged state test files also pass against the working-tree store through
a task-owned focused runner (5.033 s): MemStore/PostgreSQL resource publication
fences, migrated-schema coverage and atomic configuration capture. This runner
is not the full state suite. Independent sqlc regeneration and `git diff --check`
pass.

The tests use real PostgreSQL for control-plane transactions and fake database
and object providers. Complete-mode admission remains closed. Even fully primed
targets stay in copying when independent data-resource or work-policy activation
proofs are unavailable; the coordinator does not bypass those existing guards.
Coordinated data capture, complete resource/policy strategies, compensation,
qualified full promotion/rollback, real-provider acceptance and native x86_64 KVM
`test-metal`/`leakcheck` remain required before the requested feature is complete.

### Observed PostgreSQL restore lineage and durable receipts (2026-10-01)

Neon restoration now checks the actual target branch's project, parent branch,
recovery timestamp and full-data initialization before returning an adoptable
identity. The same checks apply to fresh creation, deterministic-name recovery,
an accepted creation whose response was lost, and discovery-based cleanup before
the target identity was acknowledged. Cleanup retains the original requested
point, including provider qualification cleanup. A matching name alone cannot
authorize adoption or deletion of an unrelated fork.

Inspection reports lineage from actual branch metadata. It does not echo the
restore request. The timestamp must represent the exact captured instant;
equivalent time zones are accepted, while different instants reject adoption.
Neon's API permits branch lineage without a `parent_timestamp`. Such an
observation carries no timestamp proof; an LSN requires a separately verified
mapping before it can establish this timestamp contract. The adapter also
requires observed full-data initialization rather than accepting a schema-only
fork. See the [Neon branch API schema](https://neon.com/api_spec/release/v2.json).

Asynchronous snapshot capture and private snapshot restore apply bounded reads
to the original acknowledged or discovered identity before returning complete
evidence. Replay and lost-response discovery follow the same observation path.
An incomplete observation can supply additional metadata later, but a reported
owner, source, snapshot or capture-point contradiction stops recovery immediately;
an omitted retention field cannot hide that contradiction. A snapshot restore
acknowledgement cannot supply readiness evidence: the adapter reads the exact
target independently, tolerates its temporary absence within the bounded read,
and returns an authenticated pending fork without treating it as restored. These
reads never repeat creation, finalize a preview or relax the exact timestamp
contract. Missing final metadata remains unavailable.

Ordinary PITR and private snapshot restores share complete, bounded branch
discovery. Searches pin creation-time ordering and the deterministic owner name,
read all pages before returning a unique match or absence, and reject overlapping
IDs, duplicate matches, foreign project identities, missing lists, changed sort
metadata and cursor cycles. Exhausting the page budget is unavailable rather
than partial evidence. Recovery therefore cannot create a second restore or
report cleanup complete merely because the original target was on a later page.
Lifecycle inspection, read-only health and default-source selection consume that
same complete branch inventory. Missing/null lists remain unknown rather than
authorizing a missing-resource observation; explicit empty lists prove absence
only after pagination completes. Read-only health still performs no SQL repair,
credential retrieval or compute activation.

Clone-owned lifecycle reconciliation requires observed lineage before recording
a provider identity and again before asynchronous readiness. A private
`managed_postgres_restore_proofs` receipt then commits atomically with the ready
generation. It retains the original account/operation, backend fingerprint,
source and target physical identities, recovery point, observed specification
and generation. PostgreSQL reads its clock after obtaining the target row lock,
checks the still-live worker lease, and timestamps the receipt with that server
clock. A failed or conflicting receipt insertion rolls back readiness. The
receipt's lifetime belongs to the target; retained source/account/operation
identities do not introduce additional parent-lock ordering during this write.
MemoryStore implements the same atomic receipt contract for local tests.

Ready-state recovery requires the original matching receipt, including after a
committed-but-lost acknowledgement. A missing receipt or changed backend,
physical identity, recovery point, specification or generation cannot be
adopted as verified readiness. A Store without the receipt capability rejects
clone reconciliation before provider calls. Credential preparation and captured
configuration materialization/publication lock and check this same durable
receipt against the actual target row. No credential material is stored in it.

This establishes an individual PostgreSQL restore observation and its durable
control-plane receipt. Complete publication still requires the coordinated
database/object checkpoint, retained immutable source identities, object data
and access-policy proofs, remaining configuration/resource strategies,
compensation, qualified promotion/rollback, native acceptance and real-provider
acceptance. In particular, a Neon project ID selects a mutable default branch;
the coordinated capture protocol must pin the exact source branch. The adapter
reports that exact branch identity, and clone reconciliation rejects a bare
project selector as equivalent evidence. Complete-mode admission remains closed.

Verification: focused managed PostgreSQL contracts pass (82.657 s), including
four real PostgreSQL receipt contracts, provider observation failures before
adoption and asynchronous readiness, and qualification cleanup retaining the
original point after an ambiguous restore. They cover atomic readiness/receipt
commit, a lost acknowledgement followed by service restart, missing receipts,
account isolation, target/backend/spec/point/generation drift, rollback on
receipt conflict and an expired worker waiting on an unchanged locked row.
The separate capability check verifies that a Store without atomic receipts
rejects both provisioning and legacy-ready clones before provider calls.
The full Neon test package passes (1.073 s), using HTTP fixtures and leaving
paid live-provider qualification disabled. API clone/coordinator/materialization
regressions also pass against real migrated PostgreSQL (12.765 s), including
missing or stale receipts rejected before target credential issuance or target
environment materialization. Independent SQLC generation matches and whitespace
checks pass. These focused control-plane/adapter contracts do not establish
cross-provider checkpoint consistency, real-provider acceptance, a complete
state/repository test run, lint, or native KVM acceptance.


### Upstream reconciliation (2026-10-02)

The stage implementation is reconciled with main through `72893dc28`. The
merged migration set was applied to a fresh local PostgreSQL 16 database;
`schema.sql` was regenerated from that database and SQLC regenerated from the
combined named queries. This preserves the runtime configuration proofs,
materialization receipts, environment-owned queue/work admissions, and atomic
PostgreSQL restore receipts alongside upstream tenant, scheduling, exclusive
operation, service-capacity, development-bridge, and Runs changes.

The upstream shared async-route enqueue helper now owns stage selection as well
as trusted platform-tenant identity. Idempotency receipts are distinct for each
stage/customer combination; committed production receipt IDs retain their
original encoding. The helper uses the selected deployment's frozen retry
settings and rejects a receipt from another environment or customer.

Environment host visibility is checked after loading the pinned workload
settings. A production visibility edit cannot hide or expose a stage. Private
stage hosts still require the development bridge's verified scope. The new
`platform_tenant_required` app setting is copied into workload settings,
deployment pins, production projection, promotion, and rollback. False is
omitted from the canonical settings encoding to preserve preexisting immutable
configuration hashes; a true value is explicitly captured.

Both SQLC and raw invocation readers retain platform-tenant identity, occurrence
ID, first-start deadline, failure rules, work decision, and outcome code. Invalid
JSON is returned as an error before claims or delivery receipts commit. These
fields must reach the scheduler and queue consumers without dropping the
admitted customer identity or the scheduled work's retry decision.

The schema inventory now names 323 base tables, including 23 new upstream table
boundaries. Feature flags, exclusive policies and trigger bindings, UDP listener
configuration, issue alert policies, and ingest credentials retain explicit
`isolated_strategy_unavailable` blockers. Knowing a table's schema is not
proof that its rows have an isolated capture/activation/promotion strategy.

Complete admission and publication remain closed. This integration does not
establish a coordinated application/database/object-storage checkpoint, provider
configuration independence, full row coverage, compensation, or native VM
acceptance.

Verification for this merge used a task-owned local PostgreSQL instance:

- The migrated-schema/configuration/promotion/rollback contract set passed
  (`pkg/state`, 6.632 s).
- The final tenant/scheduled-work metadata, environment queue delivery,
  service-capacity, schema coverage, and workload contract set passed
  (`pkg/state`, 71.943 s).
- Clone coordinator, materialization/credential proof, app environment, tenant,
  and message/flag-context regressions passed (`cmd/apid`, 16.693 s).
- Environment/tenant/async-route regressions passed (`cmd/gatewayd-internal`,
  0.948 s; shared `pkg/gateway` regressions, 0.804 s).
- CLI environment/tenant/clone regressions passed (`cmd/gregale`, 0.875 s).
- Selected environment/clone/runtime-config/exclusive-operation regressions
  passed (`cmd/schedd`, 0.822 s; `cmd/vmmd`, 0.820 s).
- Complete local managed-PostgreSQL and Neon package suites passed
  (29.270 s and 0.829 s). Real-provider tests were disabled.
- Independent SQLC regeneration reproduced the committed generated sources;
  whitespace/conflict-marker checks passed.

These are local contracts and mocked provider tests, not native x86 Linux KVM,
`test-metal`/`leakcheck`, or real PostgreSQL/object-storage provider acceptance.

### Captured and isolated feature flag configuration (2026-10-02)

Environment cloning now includes feature flags in both stores. The private
project-configuration snapshot records the original environment identity, its
selected flag version, and the complete flag configuration. Rules, customer
groups, subjects, variant weights, progressive rollout settings, and stable
rollout seeds are retained. Captured operations materialize this immutable
payload without rereading later source flag edits. Each workload capture must
agree on the same flag snapshot, and the authenticated configuration root
includes its hash without exposing the targeting configuration.

The cloned environment starts its own flag history at version one with actor
`environment-clone`. Source history and same-environment restore pointers are
not copied. Existing flag seeds remain unchanged so percentage, variant, and
subject allocations remain comparable during testing. Subsequent edits use the
ordinary version compare-and-swap API; new flags get seeds derived from the
target environment, while copied flags retain their original immutable seeds.
Production and stage edits are independent. An empty source flag configuration
is explicitly captured and copied rather than represented by missing evidence.

Flag insertion commits with target environment/configuration materialization.
A materialization retry returns its original environment receipt and preserves
developer flag edits. Both publication proof boundaries require the original
target flag version, clone actor, and exact configuration. Even a later version
with identical contents fails the initial clone proof. PostgreSQL holds the
flag writer's environment lock through graph publication. Flag writers acquire
their project foreign-key lock before the environment lock, matching clone
capture order and avoiding a clone/writer deadlock. Environment deletion and
clone compensation remove the independent flag history in both stores.

The optional snapshot/root fields retain the encoding of older captures for
authentication. An older capture without flag evidence cannot materialize or
publish by falling back to current source flags; it requires a fresh capture.
Materialization also verifies that the source slug still identifies the original
environment lifetime.

This increment does not qualify feature flags as a complete resource strategy.
The schema registry retains `isolated_strategy_unavailable` for
`feature_flag_versions` until promotion and rollback can atomically activate
the selected tested flag configuration with durable version fences. Full-mode
admission and publication remain closed while those strategies, coordinated
database/object checkpoints, compensation, and provider/native acceptance are
unfinished.

Verification on the final source used the task-owned local PostgreSQL 16
instance. Environment-clone, captured-configuration, flag isolation/publication,
flag lock-order, and schema coverage contracts passed (`pkg/state`, 18.184 s).
API clone coordinator/materialization and feature flag regressions passed
(`cmd/apid`, 14.653 s), including preservation of developer flag edits after a
lost/retried materialization response. Independent SQLC regeneration matched
the generated sources, and whitespace checks passed. An earlier API attempt
failed when the host ran out of disk space during test database creation; the
final suites passed after reclaiming stale task-owned build artifacts. No real
provider or native KVM acceptance was run for this increment.

### Qualification pins the observed flag revision (2026-10-02)

The existing qualification receipt's per-workload fingerprints now include
the complete flag snapshot whenever the environment has published a flag
version. The flag fingerprint authenticates environment lifetime, version,
and configuration contents. It includes empty configurations published as a
version, and distinguishes a new version containing identical configuration.
An environment that has never published flags retains the legacy workload
fingerprint. Legacy or missing fingerprints cannot certify an environment
with a published flag revision.

The environment-state API exposes `feature_flags_hash` as opaque metadata.
Deployment settings hashes remain their existing identities; their values
are not replaced by qualification fingerprints. Before health and smoke
probes, the CLI captures the environment's flag hash and combines it with
each selected deployment's settings hash. The wire fingerprint is lowercase
hex SHA-256 of UTF-8 `gregale.dev/environment-workload-qualification/v1`, NUL,
the settings hash, NUL, and the flag hash. With no published flag version,
the settings hash is sent unchanged. This algorithm is shared by the CLI
and state stores through `api.QualificationWorkloadConfigHash`.

Receipt creation verifies those fingerprints under the environment lock.
PostgreSQL acquires the project foreign-key lock before the environment lock
so receipt insertion cannot deadlock with a clone holding the project row.
Promotion preview and the final cutover transaction both revalidate the
recorded fingerprints. A flag publish during probes or after qualification
is rejected without changing the target release graph. Fresh probes can
qualify the unchanged deployment against the new flag version; flag edits
do not require rebuilding that deployment. A stored flag payload changed
without advancing its version also invalidates the receipt.

The OpenAPI source/embed copy and generated Node and Python state models
include the optional metadata field. Both SDK generators reproduced their
output on a second run. Flag contents and targeting lists remain absent from
the qualification fingerprint metadata.

Verification used real task-owned PostgreSQL 16 and both state stores:
qualification, promotion, environment-state, flag-clone, and OpenAPI contract
regressions passed in `pkg/state` (22.647 s). API qualification/promotion/state
contracts passed (1.841 s), and CLI qualification/promotion contracts passed
(0.802 s). An initial combined build ran out of host disk space after the
state tests passed; API and CLI verification passed after reclaiming this
task's completed test archive. Full `pkg/api` testing from that initial
attempt did not complete. Spec source/embed copies match and whitespace
checks pass.

This establishes the flag qualification fence required by full promotion.
Atomic copying of the tested flags into the target release graph and rollback
to its retained previous flags are still required. The complete-clone feature
and the flag schema strategy remain unqualified until that activation contract
and the remaining data/resource/native acceptance gates are implemented.


### Atomic flag activation and rollback (2026-10-02)

`sync_config` promotion now freezes the source flag configuration and previous
target configuration when its durable operation is created. The private
`project_environment_promotion_feature_flags` row retains both environment
UUIDs, exact versions, authenticated payloads, hashes, and committed target and
rollback version receipts. Creation reads both environments under the same
project/environment lock order used by cutover. Preview and approval identity
include both flag snapshots, including the never-published version-zero state.
The store checks the preview identities while creating the operation, so a
change between approval and creation cannot silently become its new snapshot.

Forward activation authenticates the retained snapshots and requires unchanged
source and previous-target heads. It appends one independent target flag
version together with project configuration, workload settings, release graph,
and operation receipts in the existing cutover transaction. The exact tested
configuration retains its rollout seeds. A key independently created in both
environments with different seeds causes a conflict. Referenced customers must
still belong to the account; PostgreSQL locks those identities through commit.
Artifact-only promotion leaves the target flag history untouched.

Rollback requires the exact promoted target flag version and configuration,
then appends a new version containing the retained previous configuration in
its graph/configuration transaction. Its restore pointer refers only to the
target's own history. Replay verifies the committed version, configuration,
actor, and restore pointer; a later flag publication with identical contents
still invalidates both cutover and rollback replay. Source changes after a
committed cutover cannot change its replay or retained rollback configuration.
Missing or corrupt snapshots fail closed, including legacy operations that
would otherwise recover by reading current source flags.

The API now sends the preview flag hashes to operation creation and reconstructs
resume identity from authenticated retained metadata. Configuration verification
also revalidates the atomic cutover receipt. Recovery paths cannot identify a
synced cutover or rollback from matching deployments alone. A flag-only change
with unchanged project settings and artifacts still publishes a new graph and
restores flags on rollback. A revision changed during operation creation returns
a stale-preview conflict without retaining an operation or changing the graph.

The new migration is recorded in the schema registry as operational state;
operation snapshots and receipts are not copied into another environment. It
is included in the live schema dump and generated SQLC bindings. Full clone
admission/publication remain closed. This increment does not qualify the flag
schema strategy without its remaining resource/runtime audit, or replace the
coordinated database/object checkpoint, other resource strategies, compensation,
provider, and native acceptance requirements.


Verification passed against both stores and the task-owned local PostgreSQL 16
instance: flag promotion/rollback, source and target revision drift, first
source publication, empty configurations, conflicting seeds, unchanged-content
revisions, corrupt and missing snapshot evidence, failed graph atomicity,
workload promotion, qualification, flag lock-order, and schema coverage contracts
(`pkg/state`, 19.062 s). API promotion/qualification/state regressions passed
(`cmd/apid`, 1.370 s), including unchanged-artifact flag-only cutover/rollback,
stale target approval, and flag drift injected after validation but before
operation creation. Independent SQLC regeneration matched all generated files;
whitespace checks passed. Earlier attempts encountered a test fixture reserved
slug and shared-host disk exhaustion; the final runs passed after correcting the
fixture and reclaiming this task's stale build cache artifacts. No whole-repo,
provider, or native KVM acceptance is claimed.


### Captured Neon restore endpoint configuration (2026-10-02)

Neon branch restoration now sends the captured service-class compute bounds and
scale-to-zero timeout in its dedicated endpoint creation options. Previously
only the endpoint type was sent, so creation inherited mutable project defaults;
those could differ from the configuration authenticated by clone capture. Root
project provisioning and restore endpoint creation use the same adapter mapping
for the provider-neutral specification. The request changes only the new branch
endpoint and does not update source project or source endpoint settings.

The endpoint options are defined in the primary
[Neon OpenAPI schema](https://neon.com/api_spec/release/v2.json), under
`BranchCreateRequestEndpointOptions`. This use of explicit options preserves the
captured compute intent; it does not establish an independent project-level
region, PostgreSQL major, retention, or quota configuration strategy.

The complete Neon adapter suite passed (0.883 s). The new contract covers all
three service classes, scale-to-zero enabled/disabled, and successful/lost
creation responses. It decodes actual HTTP request fields independently, then
inspects the restored target against deliberately different project defaults;
the observed target specification and exact data lineage match the requested
capture. Replays issue no additional creation request. The test provider rejects
any source mutation request. Real provider acceptance was not run.

Checkpoint inspection also confirmed that root database identities currently
retain a project alias, while a verified restore lineage identifies an exact
project/branch pair. Source branch identity must be frozen before the coordinated
capture, rather than resolving a mutable default during bulk restoration. The
shared application/database/object checkpoint and source-data retention remain
required; pending/capturing coordinator phases continue to report
`data_checkpoint_unavailable`. This increment does not enable full admission or
publication.

### Pinned managed PostgreSQL data identities (2026-10-02)

A managed database now records a separate `data_resource_id` from the provider's
actual observation. The lifecycle `provider_resource_id` retains its cleanup and
metering scope. For Neon, the former is an exact project/branch pair and the
latter remains the project ID for a root database. This avoids changing root
cleanup into branch-only deletion or billing a project aggregate as branch usage.

The data identity commits atomically with provisioning readiness under the same
lease, backend fingerprint, desired generation, specification and lifecycle
identity. PostgreSQL obtains the row lock before reading the server clock; a
worker that loses its lease during that wait cannot publish a pin. Readiness
acknowledgement loss recovers the committed identity without another provider
request. A ready row cannot have its pin replaced through this provision writer.

Credential issuance, rotation and revocation use the pinned data identity, as do
ordinary restore reservations for databases with evidence. Lifecycle cleanup
continues using the original provider identity. Clone-owned restores atomically
retain their target data identity in the provider lineage receipt; receipt reads
and credential preparation reject a changed target dataset.

The frozen clone binding catalogue and database source hash now include the
source data identity. Both the worker and leased reservation writer require it,
compare it with the live logical source before creating a private target, and
restore from that exact identity. Distinct lifecycle/data identities are covered
in the clone worker contracts. Empty legacy fields retain their old receipt
encoding, but cannot authorize a complete clone. Existing ready rows are not
backfilled from their mutable current default; attesting their original bound
dataset remains necessary before those sources can support full cloning.

Migration `20261002030000000` adds checked nullable data identities to databases
and restore receipts. The source schema inventory names both columns. Managed
PostgreSQL lifecycle and usage-list projections now use SQLC and include the pin
through internal, customer, list, and recovery reads. The provider evidence
contains no credential material and adds no public API fields.

This increment pins source identity; it does not establish the shared database
and object-store checkpoint or source retention. The coordinator's
pending/capturing phases and complete admission/publication remain closed pending
that evidence, remaining resource strategies, compensation and acceptance.

Verification: the complete managed PostgreSQL suite passed (12.131 s), including
atomic identity readiness, lost acknowledgement recovery, stale observation and
lease rejection, post-lock expiry fencing, credential rotation/revocation,
restore lineage and lifecycle cleanup. The complete Neon adapter suite passed
(0.896 s), with a simulated default-branch change followed by exact-branch
inspection, credentials, restoration and root project cleanup. No live provider
mutation was performed.

Clone-worker/coordinator and ordinary database-copy contracts passed (11.049 s).
Focused state contracts passed (2.741 s), including schema drift admission,
registered migration columns and the frozen PostgreSQL binding catalogue after
source data-identity changes. Final state/API builds used temporary Go overlays
containing the original selected test declarations and their helpers, with all
production code included, to fit the shared host's available disk. A preceding
API run passed before the final validation refinements (10.572 s); later full
test-file builds exceeded shared disk space. These results do not claim the
complete state/API or repository suites. The overlay files and diagnostics are
retained in the task-owned runtime; repository test files were not reduced.
Independent SQLC regeneration matched all generated files and whitespace checks
passed. Provider and native KVM acceptance remain outstanding.

### Observed object version retention (2026-10-02)

Leased clone workers now require provider observations showing that every
uncopied source version remains protected through the worker's deadline. The
check runs before committing a manifest, before adopting an existing manifest,
and before consuming its remaining bytes. It authenticates the manifest hash
before provider IO, rejects mismatched version/metadata identities, and checks
deadline and cancellation again after observations. Worker takeover still fences
checkpoint writes. Already verified target copies can replay without reading
the source version or depending on its continued retention.

The S3 adapter reads the exact version with `HeadObject`, verifies the returned
version, size, ETag and modification time, and observes its existing fixed
COMPLIANCE retention. Governance retention and removable legal/event holds do
not satisfy this conservative strategy. A bucket default does not establish
protection for an older version. The adapter follows the provider's
[per-version protection contract](https://docs.aws.amazon.com/AmazonS3/latest/userguide/object-lock.html)
and [HEAD retention fields](https://docs.aws.amazon.com/AmazonS3/latest/API/API_HeadObject.html).

The GCS adapter requests the exact generation with a metageneration precondition
and validates the returned bucket/key, generation, metageneration, size, ETag
and creation time. It observes either an existing Locked object retention or a
locked bucket policy with the server's per-generation expiration. Unlocked
policies and removable holds are rejected. Sub-day bucket policies are excluded
because the pinned Go SDK does not guarantee their enforcement. These checks
use the provider's [Object Retention Lock](https://docs.cloud.google.com/storage/docs/object-lock)
and [Bucket Lock](https://docs.cloud.google.com/storage/docs/bucket-lock) contracts.

These adapters only read existing protection. They do not set irreversible
retention on a customer's source. Missing or insufficient observations produce
`object_snapshot_retention_unavailable`; a later lease obtains new observations
and cannot substitute live keys or recapture a newer manifest. This secures the
current worker IO window. Durable protection across a queued operation's entire
lifetime, retention acquisition/renewal, and a strategy for sources without
preconfigured permanent locks remain necessary. A retry can fail if its pinned
source versions expire or disappear between leases.

Retention protects object bytes. GCS editable metadata and S3 tags still require
their own frozen capture strategy. These observations do not drain application,
background, external, or shared-resource writers and do not establish a common
database/object checkpoint. Pending/capturing coordinator dispatch, complete
admission, remaining resource strategies and compensation remain closed pending
that implementation and acceptance.

Verification: the complete object-storage package passed (0.634 s), including
native SDK requests against local S3/GCS HTTP fixtures, exact version and
metageneration selection, identity mismatches, missing/short/bypassable
protection, cancellation and expiry. Focused API contracts passed (2.616 s),
including MemStore capture/copy rejection, lease takeover, durable target replay,
and real PostgreSQL object-worker recovery after manifest/copy checkpoint
failures. The API build used a temporary test-only overlay containing original
selected declarations and helpers, with all production code included; initial
attempts exceeded the shared host's available disk. This is scoped verification,
not the complete API/repository suites or live provider/native KVM acceptance.

### Frozen configuration capture dispatch and commit leases (2026-10-02)

The coordinator now drives pending/capturing operations from their authenticated
typed configuration root, workload snapshots, and frozen binding catalogue. It
builds a deterministic roster containing the source revision, project config,
and each workload's selected artifact, variables, secrets, workload settings,
route policy, and edge policy. Reader ordering cannot change this roster.
Existing capture progress must equal the canonical roster before replay.

When the captured catalogue contains no PostgreSQL or bucket data, the worker
advances through capturing into copying without inventing a data timestamp. A
lost capturing acknowledgement leaves its committed roster and no target
environment. The previous worker retains its acknowledged revision; a later
lease recovers the frozen source rather than rereading later source edits.
Captures with either dataset still return `data_checkpoint_unavailable` before
advancing the capture phase, invoking providers, or materializing a target.

PostgreSQL status advancement and final release-graph completion now recheck a
claimed operation's live lease with `clock_timestamp()` at the actual write.
This closes expiry during operation-row or target-flag lock waits. A rejected
final completion rolls back the release graph and keeps the operation's status,
revision, and target release identity unchanged. The never-claimed legacy path
requires both zero attempts and no lease token. Legacy operations with no
captured workloads retain their resource-only publication behavior; workload
captures still authenticate their roster and hold the target flag lock through
publication.

These changes cover the currently implemented internal catalogue. They do not
establish complete schema/resource coverage, a coordinated database/object
checkpoint, compensation, or full public admission. Those requirements and
provider/native acceptance remain outstanding.

Verification: 12 selected API coordinator/capture contracts pass (8.534 s), and
79 selected state clone/environment tests pass (25.023 s),
including real PostgreSQL locks, publication rollback, feature-flag isolation,
frozen configuration, qualification, promotion, and rollback. The publication
lease test first reproduced a successful graph commit after lease expiry, then
passed with the final write fence. The tests use original selected declarations
and helpers through temporary test-only overlays, with all production code
included. A full state test compilation exceeded the temporary build volume;
the selected tests are scoped evidence, not the full package/repository suites.
SQLC 1.31.1 output matches an independent regeneration. The final API run used a
fresh PostgreSQL 16 cluster on a temporary RAM volume after the shared host disk
filled during fixture creation; its fixtures ran the complete migration set.

### Owned PostgreSQL snapshot capture and dispatch recovery (2026-10-02)

Managed PostgreSQL providers can now implement an optional snapshot interface.
The Neon adapter captures the exact pinned project/branch and the capture owner's
supplied timestamp through the native
[create snapshot API](https://api-docs.neon.tech/reference/createsnapshot).
It authenticates the observed manual snapshot's owner, source, timestamp and
creation identity. Automatic expiry is cleared only on that owned copy through
the native [update API](https://api-docs.neon.tech/reference/updatesnapshot), and
an independent observation must report explicit null expiry. Missing retention
evidence, duplicate owner names, changed identities and different points fail.
Neither snapshot creation metadata nor a running-operation acknowledgement is
reported as completed creation, restorability or stage readiness.

Discovery and retention are separate operations. Discovery cannot create a
snapshot or change its retention. Retention accepts an existing exact snapshot
ID and cannot replace a disappeared copy. Cleanup authenticates the same owned
identity and observes absence after the native asynchronous
[delete API](https://api-docs.neon.tech/reference/deletesnapshot); HTTP 202 alone
cannot complete cleanup. A missing name match cannot establish absence of a
known snapshot ID. Provider resolution uses the frozen backend fingerprint,
without falling back to current defaults, and provider contexts inherit the
worker deadline. Cleanup remains available when provisioning is disabled.

Provider methods alone do not establish a shared database/object/config
checkpoint, snapshot completion, target restoration or full stage readiness.
Public admission and native/provider acceptance remain closed.

Verification: the complete managed PostgreSQL suite passed (128.334 s), and the
complete Neon adapter suite passed (3.803 s). The native API fixtures exercise
identity and retention mismatches, missing evidence, lost acknowledgements,
query/body contracts, read-only discovery and owned asynchronous cleanup. No
live provider resources were mutated.

### Leased PostgreSQL snapshot ownership (2026-10-02)

Migrations `20261002040000000` and `20261002050000000` add a private checked
snapshot ledger and a dispatch checkpoint. A leased capturing operation first
reserves the source's frozen definition, hash and common data point, under the
same database row lock used for lifecycle deletion. New intent requires the
live logical source to retain that exact dataset and sufficient PITR history.
A retained replay uses its original receipt after that finite history changes.
The source has a lifecycle deletion hold from reservation until observed cleanup,
including during an unknown provider creation outcome. Restrictive foreign keys
also prevent cascaded removal of the uncleaned ownership ledger.

The ledger commits `requested` before network IO. Only the worker that receives
the first successful dispatch acknowledgement may invoke creation. Worker
retries and takeovers discover the owned copy and retain its exact ID; they do
not issue another creation POST or select a new point. An unknown dispatch with
no observable copy remains unavailable and held. This includes a crash between
dispatch commit and the HTTP call: absence does not resolve whether the call was
submitted. A provider-supported authoritative resolution or an explicit operator
recovery procedure is still required for that ambiguous case.

Snapshot observations commit under the current token, revision and phase with a
server-clock lease check at the actual write. Lease expiry while waiting on the
source or receipt row cannot reserve, dispatch, retain or complete cleanup.

These receipts alone do not establish asynchronous snapshot completion, a shared
writer checkpoint, target restoration or full clone readiness. Worker capture
and compensation dispatch still need to consume them. Public admission and
provider/native acceptance remain closed.

Verification: nine selected state contracts passed (462.212 s), including real
PostgreSQL source lifecycle holds, recovery after takeover, frozen-source
mismatches, schema registry drift and lease expiry while waiting on the source
and receipt rows. The tests use original selected declarations and helpers
through a temporary test-only overlay with all production code included. This
is scoped evidence, not the complete state/API or repository suites. Independent
SQLC regeneration matches, and whitespace checks pass.

### Snapshot worker capture and compensation recovery (2026-10-02)

The internal capture worker authenticates its immutable plans and receipts, records
provider observations, and leaves the operation in capturing. It cannot release
a writer barrier, restore targets or publish a stage based on snapshot metadata.

Compensating coordinator dispatch now recovers owned snapshot cleanup. It
persists any discovered ID before deletion so a lost deletion/checkpoint reply
can recover by that exact ID. Pending asynchronous deletions retain their hold.
Never-dispatched intents can be cleaned without provider IO; dispatched unknown
outcomes cannot be marked cleaned merely because discovery finds no copy.
Other resource compensation still gates the final compensated state.

The source writer barrier, common database/object/config checkpoint, snapshot
completion and restoration proofs, successful-copy snapshot disposal, complete
resource strategies, account/project deletion integration and ambiguous dispatch
resolution remain required. Clone database targets still use their existing PITR
restore path; these retained receipts are not yet used as target restore inputs.
Full public admission and native/provider acceptance remain closed.


Verification: eleven selected API contracts passed (90.274 s), including
creation/reservation/receipt/cleanup acknowledgement loss, takeover,
finite-history changes, pending deletion, unknown dispatch, and existing
capture/coordinator regressions. The final run uses original selected test
declarations and helpers through a temporary test-only overlay with all
production code included. Full test-file builds were attempted; the API linker
exhausted the shared disk. This is scoped evidence, not the complete API or
repository suites. No live provider resources were mutated. Native KVM and live
provider acceptance remain outstanding.


### Shared object writer tracking and private bucket fences (2026-10-02)

The object data plane now reserves a durable placement-pinned writer receipt
before each synchronous provider mutation. The API object-delete and multipart
workers, and the S3 gateway PUT/part upload/delete/batch delete/copy/tag/multipart
paths use this guard. Reservation failure prevents provider IO. Observed
synchronous provider success removes the receipt through a bounded completion
acknowledgement that can survive caller cancellation. Provider errors, response
loss, asynchronous HTTP acceptance and failed completion persistence leave the
writer outstanding; request deadlines do not establish drainage.

The API reserves a separate native-write-grant receipt before exposing a native
PUT URL or multipart-part URL. Signing success, a failed signing response, an
expired URL and an expired multipart session do not clear that receipt. An
expired native URL may already have admitted a provider-side upload. This
increment deliberately supplies no generic grant-expiry or lease-expiry drain
rule. Existing outstanding native grants require a future provider-specific
revocation/drain proof or a replacement upload path controlled by Gregale.

Private per-bucket fences close new instrumented write admission, report
outstanding synchronous writers and native grants independently, and require
an exact owner token plus the source placement to inspect or release. They do
not expire automatically. A source-row lock serializes fencing and writer
admission. Lifecycle deletion takes that same lock and checks fences in a fresh
statement after waiting; it cannot delete a fenced source. Successful writers
already admitted can still record completion while the fence is held. Releasing
and reacquiring a fence does not erase unknown writes or native grants.

These primitives are not an environment checkpoint and are not wired into full
clone admission. Zero tracked writers does not prove coverage of legacy issued
URLs, external provider credentials or application/background writers. The
future leased coordinator must own and recover its fences, establish complete
writer coverage, secure PostgreSQL and object snapshots at one justified
application checkpoint, and release only after immutable source retention or
failed-capture recovery. No coordinator-selected timestamp or ready-stage
publication is added here. The full clone and other-resource compensation gates
remain closed.

Verification: the complete S3 gateway suite passed (4.353 s). Eleven selected
state contracts passed (25.996 s), and twenty-one selected API contracts passed
after the final handler extraction (1.999 s). A separate verbose PostgreSQL run
confirmed actual execution of the
new receipt/fence and blocked-lifecycle contracts (15.353 s). The focused state
and API builds retain original selected test declarations and helpers via
outside-repository test-only overlays, with all production files included.
Independent SQLC generation matched the committed generated files. A broader
production build was attempted and exhausted the shared disk; scoped test
builds then compiled the changed production paths successfully. No live
provider resources were mutated. Full repository, native KVM and live provider
acceptance remain outstanding.


### Brokered upload URLs participate in source fencing (2026-10-02)

New API PUT and multipart-part signed URLs now authorize requests through the
configured Gregale S3 endpoint. They no longer expose provider-native write
URLs. A private operational grant records only a random token's SHA-256 hash,
the exact account/app/bucket placement, object key, declared byte count,
portable metadata/tag headers and, for a part, its upload/part/provider ID.
Tokens use 256 bits of randomness and are returned only in the upload URL.
The API response keeps its existing URL/method/headers/expiry shape. Download
URLs remain provider-native read capabilities. Public SigV4 S3 requests retain
their existing authentication and routing.

Grant issuance authenticates the ready bucket placement and shares the source
row lock with writer admission/fencing. It rejects an active fence. Expiry is
chosen by the database clock (default 300 seconds, maximum 900 seconds), and
part expiry is capped by the active upload's expiry. Each redemption rechecks
the current placement and session, exact method/path/size/metadata, and rejects
mixed authentication, additional operation parameters and duplicate tokens.
No grant can authorize GET, DELETE, CopyObject or a different multipart part.
The gateway then uses its normal bounded upload/part proxy. The provider URL
stays private, and durable writer admission occurs before actual provider IO,
including when the customer's URL was issued before the fence was acquired.

A brokered grant itself does not count as a native writer: it cannot modify
provider storage outside Gregale. An already admitted provider request has an
independent writer receipt. Expiry and bounded background pruning remove only
request-admission grants; they cannot remove or drain active/unknown writes.
Known legacy native-grant receipts are preserved and still require actual
provider revocation/drain evidence. Native URLs issued before writer tracking,
external provider credentials, PostgreSQL writers and a coordinated application
checkpoint remain unresolved. This change does not open full clone admission,
select a capture timestamp or publish a stage.

Deployment order for this protocol is migration and S3 gateway first, then API
URL issuance. Older gateways cannot redeem the new broker grants. API and
gateway registries must share the configured public endpoint and immutable
backend placements. Clients must send the returned upload headers, as required
by the existing signed-request contract. Multipart upload creation/completion
still use their provider lifecycle, and staging snapshot/retention work still
requires independent provider evidence.

Verification: the complete S3 gateway suite passed (3.679 s). Sixteen selected
state contracts passed (15.960 s), including actual PostgreSQL expiry/pruning,
source fencing, multipart binding/expiry and blocked lifecycle tests. Twenty-four
selected API contracts passed (1.395 s), including API-to-gateway PUT and part
uploads, blocking replay of earlier URLs after fencing, exact capability
substitution rejection and existing accounting/recovery/lifecycle regressions.
State and API runs used original selected test declarations and helpers via
temporary outside-repository test-only overlays with all production files
included; the verbose runs contained no skips. Independent SQLC regeneration
matched the generated files. No live provider resources were mutated. Complete
repository, deployed protocol, native KVM and live provider acceptance remain
outstanding.


The writer inventory also found the public policy-controlled
`POST /uploads/{route}` path. It now reserves the same durable source writer
before creating a new idempotency intent and invoking `ObjectWriter`. A fence
rejection creates no pending upload intent, so the same idempotency key can be
retried after checkpoint capture. Early local exits can release their receipt
only with concrete non-dispatch evidence from the current request. Once the
provider has been called, error/cancellation/panic cannot clear the receipt.
Observed success records a bounded completion even if the caller disconnects.
The upload route uses a local wrapper over the shared state primitives because
importing the objectstorageactivity wrapper would create a package cycle.
Eleven targeted upload-route contracts passed (0.826 s), including
active/unknown writer coverage and retry after fence rejection. The complete object-storage provider
suite has not been rerun in this increment.

### Clone-owned object barriers and abandonment recovery (2026-10-02)

Object write fences now optionally reference their owning clone with a
restrictive foreign key. The durable operation owns the fence, rather than the
current worker token. Its stable fence token is the operation UUID. An expired
or relinquished worker lease never reopens writes. The private leased acquisition
writer authenticates the frozen binding catalogue, locks the exact ready source
placement, and commits ownership together with the fence. It cannot adopt an
unrelated generic fence, including one with an identical token. Generic read,
acquire and release operations cannot take ownership of a clone's fence.

Replacement workers can read and reacquire the same owned barriers using their
current operation revision, status and lease token. Counts remain observations
of instrumented requests and native grants, not claims that all writers have
drained. Successful synchronous requests can still record completion. The
source placement and ownership are rechecked after source-row lock waits;
fresh SQL clock checks reject workers whose leases expired during the wait.

Abandonment is a separate private transaction allowed only in `compensating`.
It releases all of this operation's object fences atomically after authenticating
every source placement. It does not delete unknown request/native-grant receipts
or another owner's fences. Repeated abandonment after a lost commit reply is
idempotent. The coordinator invokes this recovery before provider snapshot
cleanup, so unavailable provider cleanup cannot keep an already abandoned
object capture's source admission closed. Other cleanup remains outstanding.
Ordinary source lifecycle deletion still rejects an active fence. Operation
advancement into copying, publishing or terminal states and direct release-set
publication reject remaining owned object fences; the operation cannot discard
recovery authority while holding source writes closed.

There is deliberately no successful-capture release path yet. It must require
the verified coordinated checkpoint and retained immutable source identities.
Pending/capturing coordinator dispatch still returns
`data_checkpoint_unavailable` before acquiring these barriers. Complete public
clone admission remains closed. This increment implements barrier ownership and
abandoned-capture recovery, not PostgreSQL drainage, writer coverage, a common
application/data point, snapshot restorability, or complete compensation.
Workers using this protocol must all run compatible fence ownership queries
before capture activation; older generic release queries do not enforce the
new ownership condition.

Provider review also confirms why the current Neon controls cannot by themselves
establish the missing barrier. The pinned `EndpointUpdateRequest.disabled`
description states that `check_availability` operations periodically reenable
disabled computes. Neon documents that roles created with its API receive
`neon_superuser` membership, including the credentials issued by this adapter;
its session termination privilege only covers roles outside that membership.
See [Neon role privileges](https://neon.com/docs/manage/roles#the-neonsuperuser-role)
and [endpoint update](https://api-docs.neon.tech/reference/updateprojectendpoint).
A durable database connection closure, privileged maintenance/recovery access,
existing-session drainage, background writer control and preservation of original
access settings still need an implemented and provider-verified strategy.
Endpoint suspension, default read-only settings and cooperative advisory locks
are insufficient evidence on their own.

Verification: 15 selected original state contracts passed (25.909 s), including
the memory/PostgreSQL ownership and takeover contracts, placement substitution,
three confirmed source-lock waits with lease expiry, object writer/lifecycle
regressions and migrated-schema coverage. Twelve selected API contracts passed
(31.490 s), including real PostgreSQL coordinator recovery across failed and
lost abandonment replies, source admission reopening with an unknown writer
still tracked, and existing coordinator/native snapshot regressions. There were
no skips. The focused overlays keep all production files and original selected
tests/helpers. Independently regenerated SQLC output matches exactly. Full state,
API/repository suites, deployed mixed-version protocol and live-provider/native
acceptance have not been established by these checks.

### Private PostgreSQL connection closure and abandonment (2026-10-02)

The SQL component of a database barrier lives in
`pkg/managedpostgres/connectionfence`. It requires a private maintenance database
on the exact source cluster and a private role that owns every selected source
database. Its installer rejects public/other-role connection grants, login-role
membership that exposes maintenance authority, foreign maintenance sessions,
and schema/function grants. PostgreSQL infrastructure superusers remain trusted
operators; their active maintenance sessions still invalidate isolation checks.
Server housekeeping without an assigned session role OID, including autovacuum,
does not count as a foreign maintenance client. The unprivileged owner cannot
read other processes' backend types; the guard uses the visible session role OID
and still rejects clients whose role names have disappeared after a role drop.
Source drainage continues to count every backend, including server housekeeping.
See [PostgreSQL activity visibility](https://github.com/postgres/postgres/blob/REL_16_STABLE/src/backend/utils/adt/pgstatfuncs.c).
The maintenance schema is not a control-plane migration or a cloned application
configuration input. SQLC owns the installer, catalogue reads and transactional
functions, and `make sqlc-check` verifies both generated packages.

Closing admission transactionally records the durable operation UUID, immutable
source identity supplied by the caller, exact database OIDs/names/owners, and
original connection flags before setting `ALLOW_CONNECTIONS false`. One active
owner is allowed per maintenance database. Recovery reuses those exact pins;
another owner or a renamed/replaced/reowned/reopened database is rejected. No
worker lease expiry automatically reopens admission. Release restores only the
recorded flags and cannot reopen a database that was originally closed. Names
are quoted inside SQL-owned functions, including punctuation and quote
characters; Go does not build production SQL.

Admission closure is distinct from session drainage. Existing sessions can
continue writing. Observation independently rechecks the selected identities and
counts all sessions for their OIDs; `Drained` requires a closed selected set with
zero observed sessions. The controller neither terminates sessions nor attests
complete cluster/background writer coverage. PostgreSQL documents the admission
setting in [ALTER DATABASE](https://www.postgresql.org/docs/16/sql-alterdatabase.html).
Its backend initialization code also permits specially initialized background
workers to override this setting; a provider coverage qualification must account
for that separately. See
[PostgreSQL connection initialization](https://github.com/postgres/postgres/blob/REL_16_STABLE/src/backend/utils/init/postinit.c).

Client cancellation after dispatch is an unknown commit outcome. A disconnected
client can leave a SQL statement waiting for a database lock, and it can commit
after the lock becomes available. Recovery authority must remain durable. The
separate abandonment function serializes against close in the maintenance
ledger. If no closure is visible yet, it records an `abandoned` terminal marker;
otherwise it restores the exact original settings. Both outcomes reject a later
close from the same operation. A lost abandonment reply is recovered without
changing the terminal timestamp or releasing another operation's barrier.
Terminal records must not be deleted while old dispatch attempts can arrive.
Successful release requires an existing closure and does not accept an
abandonment marker as proof of completed capture.

This component is not yet wired to the clone worker or the Neon adapter. Private
maintenance resource bootstrap/ownership/cleanup, exact provider placement
attestation, complete database inventory and writer closure, control-plane
lease authority for remote dispatch, application drainage, and the common
database/object checkpoint remain required. Neither a local session count nor
this provider-local ledger establishes those properties. The existing capture
and public complete-clone admission gates remain closed for data-bearing
operations until the coordinated protocol is implemented and qualified.

Verification: all eight connection-fence top-level contracts and their nine
identity/privacy subcases passed against isolated databases and roles on a real
PostgreSQL 16 cluster (7.833 s), with no skips. They include existing-session
writes after admission closure, independently observed drainage, replacement
controller recovery, exact original-flag restoration, concurrent-owner rejection,
a confirmed database-lock wait with server timeout and transactional rollback,
abandonment before delayed dispatch, and recovery of a client-cancelled in-flight
close. This does not establish Neon behavior, full repository acceptance or the
complete coordinated checkpoint.

### Control-plane ownership of PostgreSQL barriers (2026-10-02)

The private PostgreSQL barrier store reserves source recovery authority before
any maintenance resource or connection-closure IO. The reservation derives its
configuration hash, backend placement, lifecycle resource identity and exact
dataset identity from the authenticated frozen binding catalogue. It does not
require or select a data point. `held` denotes durable recovery authority,
not an acknowledgement that admission is closed or sessions have drained.
One active owner is allowed for a source catalogue row and for an exact
backend/fingerprint/dataset identity. A reservation cannot adopt another
operation's hold or rebase itself to a different source placement.

Lease handoff preserves the operation owner and all original pins. Reservation,
active-hold reads and abandonment mutations lock the same source catalogue row
as lifecycle deletion, recheck its ready placement, and reject stale worker
tokens/revisions/statuses. Fresh SQL clock checks also reject lease expiry
during source or receipt lock waits. `ClaimDelete` checks these recovery holds
after acquiring its source lock, including when ordinary binding dependencies
have been removed. The final clone advancement and release-set publication
queries reject remaining active database holds, so copying, failure or terminal
cleanup cannot discard their recovery authority.

Abandonment has a committed `abandoning` intent before remote recovery. The
source hold is released only after a trusted worker supplies an independently
observed `released` or `abandoned` terminal record for the exact operation owner
and dataset. Missing remote state, lease expiry, cancellation and arbitrary
future timestamps are not evidence. The source placement is checked again
before the control-plane write. A lost commit reply can be recovered using the
same immutable terminal record even after source lifecycle legitimately
advances; a replay cannot rewrite its terminal state or timestamp. These are
private worker methods, not public endpoints or general-purpose hold-release
operations. There is still no successful-capture release seam.

The clone coordinator and Neon maintenance/bootstrap adapter do not yet dispatch
these barriers or supply those terminal observations. The qualified adapter
must authenticate the exact remote source and maintenance ownership before
using this seam. Complete provider inventory, background/external writer
coverage, application drainage, the common retained database/object checkpoint,
successful-source release, and full compensation remain outstanding. Existing
data capture and public complete-clone admission gates remain closed. All clone
workers and managed PostgreSQL lifecycle workers must run the new ownership and
deletion queries before remote barrier dispatch is activated.

Verification: a focused run of 21 original state contracts passed (23.193 s),
including PostgreSQL barrier ownership, source deletion protection, replacement
worker authority, terminal-record substitution, placement substitution, four
confirmed source-lock waits with lease expiry, direct publication rejection,
existing memory/PostgreSQL object-barrier contracts, native PostgreSQL snapshot
ownership/source holds, and migrated-schema inventory coverage. A follow-up run
of all six new PostgreSQL barrier contracts passed (14.618 s), adding another
operation's acquisition/abandonment rejection and explicit hold-state checks
after expiry. Both runs used the opt-in migrated private-database harness and
outside-repository overlays retaining all production files and original selected
test declarations/helpers; neither run contained skips. Independent SQLC
regeneration matches both generated packages. Full state/API/repository suites,
deployed mixed-version behavior and live-provider/native acceptance remain
unverified.

### Owned native snapshot restore evidence (2026-10-02)

A private provider/service protocol now restores an operation-owned retained
snapshot into a separately named native fork. The source backend fingerprint,
spec, lifecycle and exact dataset, snapshot owner and capture point remain
frozen. Recovery discovers the original name until its opaque identity is
persisted, then reads only that identity. Discovery cannot create a replacement;
a missing pinned target cannot authorize another POST. Creation requires the
caller's already committed target ownership and first-dispatch receipt. The
control-plane dispatch receipt is supplied by the private durable fork worker
described below; public clone dispatch remains separately gated.

The [Neon snapshot restore API](https://api-docs.neon.tech/reference/restoresnapshot)
is explicitly called with `finalize_restore: false` and the captured source
branch as `target_branch_id`. Exact native snapshot lineage (`restored_from`)
and independently read target `current_state: ready`, empty pending state and
`restore_status: restored` establish native storage restoration. Snapshot
metadata has no readiness field; creation timestamps, retention and POST
acknowledgements alone cannot establish this completion. The target's creation
time must follow the retained snapshot, and project organization, region and
PostgreSQL major are independently rechecked. An optional `restored_as` must
agree with the captured source when supplied. Branch discovery follows every
page, rejects duplicate exact names and cursor cycles, and uses the documented
API page bound rather than introducing a plan quota.

Storage restoration is not application readiness, a common database/object
checkpoint or publication authority. Copied maintenance resources, SQL roles,
admission flags, endpoint configuration, credentials, target catalogue adoption
and cleanup still require isolation and durable worker integration. The public
data-bearing capture gate remains closed. No provider resource was changed.

Verification: the managed PostgreSQL/Neon package run passed 111 top-level
unit/memory/mock contracts; 16 opt-in PostgreSQL store contracts and one live
Neon lifecycle contract were skipped. After adding future-time rejection and
invalid-selector checks before provider IO, all six snapshot-restore contracts
passed again. They cover asynchronous observation, lost replies and delayed
visibility, identity and placement substitution, paginated discovery and pinned
missing targets. `go vet` for both packages and `git diff --check` pass. These
are service and HTTP fixture proofs; live-provider and full clone acceptance
remain unverified.

### Recoverable maintenance bootstrap and exact Neon connection (2026-10-02)

The SQL bootstrap now separates private owner reservation, closed database
creation, and activation. Its caller must durably reserve a private UUID for
the exact dataset before IO. This identity is distinct from a public stage name
or a transient worker lease. The reserved NOLOGIN role carries a versioned
ownership marker with the UUID, exact source identity, actor/owner OIDs and
state. Recovery checks both this marker and PostgreSQL's creator grant
provenance; a role created by an application administrator cannot be adopted
by copying the marker or granting membership to the platform administrator.
Unrelated databases at the reserved name are never adopted or overwritten.

All production SQL is generated by SQLC. Bootstrap functions exist only in the
dedicated connection's temporary schema. A session advisory lock, acquired in
the authenticated source SQL database, spans the nontransactional CREATE and
all state changes. Every worker must use that same source database. CREATE
itself specifies `ALLOW_CONNECTIONS false`, with the private nonce role as
owner. Recovery can identify a committed creation after losing its response.
The resulting database OID must be persisted before activation. Activation
atomically revokes PUBLIC access, opens the database, records its OID and removes
the nonce role's CREATEDB privilege. The platform's private source owner inherits
the nonce role's database privileges; applications receive no such membership.
The connection fence controller accepts this inherited ownership and can check
both independently supplied bootstrap OIDs on every maintenance operation.

Reserved bootstrap retirement serializes with creation and leaves a permanent
role tombstone, even when reservation has not arrived yet. It never removes
resources or retires an activated installation. Late reserve/create attempts
cannot restore the owner or its CREATEDB privilege. Failed/cancelled bootstrap
calls close their dedicated session; cancellation and a missing early catalogue
observation are not permission to drop control-plane recovery authority. This
retirement proof is separate from the connection fence ledger's operation
abandonment record and is not yet accepted by the clone coordinator.

This role isolation implementation requires PostgreSQL 16 or later. Older
CREATEROLE semantics need a separately qualified strategy; this does not reduce
the complete-stage feature's required provider/version coverage. The relevant
creator and role-management checks are visible in
[PostgreSQL role creation](https://www.postgresql.org/docs/16/sql-createrole.html)
and in Neon's pinned PostgreSQL 16 source:
[role creation and alteration](https://github.com/neondatabase/postgres/blob/a42351fcd41ea01edede1daed65f651e838988fc/src/backend/commands/user.c),
[role membership authority](https://github.com/neondatabase/postgres/blob/a42351fcd41ea01edede1daed65f651e838988fc/src/backend/utils/adt/acl.c).
Source review does not establish deployed Neon behavior.

The Neon adapter exposes the separate bootstrap worker operations. It resolves
the exact `project/branch` identity, rejects default aliases, checks the project
organization/region, branch/project, unique direct read/write endpoint and
pending operations, requests that exact branch's private `gregale_owner` URI,
and independently rechecks placement after receiving it. The returned role,
database, host and port must match; the PostgreSQL major is pinned across both
observations and checked again on the SQL connection. It rebuilds a minimal
connection with verified TLS and a fixed application name, discarding supplied
startup/session options.
Connection errors are redacted. Bootstrap observations use the source database
before source admission is closed; recovery of an installed barrier must use
the private maintenance database and its durable ready receipt instead.

Still required: the control-plane maintenance registry and leased dispatch
authority, ready-maintenance connection/recovery wiring, qualified activated
cleanup and cloned auxiliary-resource handling, complete database/background
writer inventory, application drainage, the common retained database/object
checkpoint, successful source release and compensation. Data capture and public
complete-clone admission remain closed. No live Neon resource was mutated.

Verification: all 13 connection-fence top-level contracts passed against real
isolated PostgreSQL 16 databases/roles (35.570 s, no skips), including the new
bootstrap recovery, 13 ownership
substitution cases, three retirement orderings and a confirmed cancelled
advisory-lock wait. Four connection identity/version/privacy substitutions are
rejected before owner creation. All 30 Neon unit/mock top-level contracts passed
(0.800 s), including exact branch selection, 23 placement/credential failures and
rejection before IO of invalid/default-alias requests. The opt-in live Neon
lifecycle test was skipped because its environment was not configured. SQLC
regeneration and `go vet` pass for both affected packages. An earlier regression
run was interrupted by a local disk-full PostgreSQL restart; its verified owned
fixture leftovers were removed before the successful rerun. No test databases
or roles remain, and the shared bootstrap database remains unmigrated. Full
repository, live-provider and native acceptance remain required.

### Durable maintenance ownership registry (2026-10-02)

`managed_postgres_checkpoint_maintenance` now retains a private maintenance UUID
for each exact source dataset. It records the initial reserving operation,
backend fingerprint, lifecycle resource, dataset identity, owner/database OIDs,
and each bootstrap dispatch intent before remote work. Its lifetime is separate
from an operation's source writer hold. A later clone may reuse a ready owner
only after acquiring its own authenticated source hold; it cannot rebase the
owner, placement, initial operation or dispatch timestamps.

The private store requires a live capturing lease and held source fence, or a
compensating lease and persisted abandonment intent. It locks the operation,
source fence, source catalogue and maintenance receipt in that order, then
rechecks SQL-clock lease authority after lock waits. Source placement must still
match the frozen capture and receipt. Bootstrap progresses through role,
database and activation request/acknowledgement states. Replacement workers
recover the original dispatch receipt. OIDs are immutable once observed; the
trusted adapter must authenticate them independently before recording them.
The OID checks use PostgreSQL's unsigned 32-bit identity representation.

Ready means maintenance readiness only. It cannot move an operation to copying,
select a data point, or release writers. Compensation retains the source hold
while an owned maintenance bootstrap is unresolved, then still requires the
separate authenticated remote terminal barrier record. The registry may finish
an owned bootstrap during compensation so that the remote abandonment ledger
can become available. Activated cleanup, registry retirement and project/account
deletion integration remain required. No provider bootstrap is dispatched by
the coordinator in this increment, and data capture/admission remain closed.

Verification: 28 selected original state contracts passed (29.469 s, no skips),
including the first six maintenance contracts and existing PostgreSQL/object
barrier, source snapshot and migrated-schema inventory contracts. All eight new
maintenance contracts subsequently passed (31.294 s, no skips), adding placement
substitution and four independently confirmed maintenance-row lock waits with
lease expiry. They cover private owner recovery, stale workers, phase ordering,
immutable observations, compensation and reuse across operations. Observed OIDs
in these state contracts are metadata fixtures; the real PostgreSQL bootstrap
contracts above provide separate SQL evidence. Both focused runs retain all
production files and selected original tests/helpers through an external AST
overlay and use the opt-in private migrated PostgreSQL harness. Independent
SQLC regeneration and `git diff --check` pass. Full state/API/repository suites,
live-provider and native acceptance remain unverified.

### Leased maintenance recovery and PostgreSQL abandonment wiring (2026-10-02)

The worker now consumes the maintenance registry through a provider-neutral
reconciliation service. Every bootstrap phase renews the clone lease, reserves
or recovers the original private owner, authenticates its frozen plan and
persists dispatch intent before SQL IO. Idempotent SQL bootstrap recovery uses
the same source advisory lock and ownership receipt after an unknown reply.
Acknowledgements are recorded under fresh lease authority before another phase
starts. Ready receipts are independently observed and then reread under the
control-plane source lock; readiness still provides no data checkpoint.

The service resolves the captured backend fingerprint, region and spec. Neon
checks that the frozen lifecycle resource and exact dataset belong to the same
project, and to the same branch when the lifecycle resource names a branch. A
project-only lifecycle identity never substitutes a new default dataset. The
captured PostgreSQL major must agree with independently rechecked endpoint
placement and the SQL server. These checks also apply during compensation.
Owned recovery continues when new database provisioning is disabled.

A ready owner can now be authenticated through `gregale_checkpoint` after
source connections are closed. The private SQL owner marker, creator grant
provenance, source identity, actor/session identity, database/owner OIDs and ACL
are rechecked. The temporary bootstrap function permits only ready observation
from this database; reservation, activation and retirement remain source-only
operations. The Neon adapter requests the exact branch's private maintenance
database URI, retaining verified TLS and minimal startup parameters. Its
connection fence controller checks the persisted OIDs and private installation.
No complete writer-coverage capability is advertised by this recovery seam.

Coordinator compensation now persists PostgreSQL source abandonment intent
before maintenance recovery and remote IO. It finishes an already owned
bootstrap when needed, authenticates the ready maintenance owner, and records
the operation-specific remote barrier tombstone. The maintenance nonce and
barrier operation UUID remain separate. A subsequent independent provider read
must return that exact remote terminal record before the source hold is
released. Missing rows, substituted identities, cancelled calls and unknown
responses retain recovery authority. After a lost committed release reply, a
replacement worker recovers the stored terminal receipt without dispatching
another abandonment. Object barrier and native snapshot cleanup follow; complete
compensation and publication still require their remaining resource proofs.

Data-bearing capture still waits before provider dispatch. Still required are
qualified closure and complete database/background/external writer coverage,
application drainage, the common retained database/object checkpoint, successful
capture release, asynchronous snapshot/restorability proofs, cloned auxiliary
resource handling, activated maintenance retirement, older PostgreSQL versions,
complete configuration strategies, secret substitution, promotion and rollback,
and provider/native acceptance. No live provider resource was changed.

Verification: all 15 connection-fence contracts passed against real isolated
PostgreSQL 16 resources (28.036 s, no skips). The two ready-maintenance contracts
passed again after adding portable version pins and actual session-role
substitution (2.168 s). The managed PostgreSQL and Neon packages reported 106
passing top-level unit/memory/mock contracts; 16 opt-in PostgreSQL store contracts
and one live Neon lifecycle contract were skipped because their test environments
were not configured for that run. All 14 selected original coordinator contracts
passed (13.398 s, no skips), including maintenance phase recovery, lost replies,
worker handoff, independent terminal proof and existing capture/snapshot/object
regressions. The two new worker contracts passed again after the final phase
guards (3.952 s). Coordinator runs retain all 441 production files and selected
original test declarations/helpers through an external test-only AST overlay.
Their provider observations are metadata fixtures; SQL recovery is separately
verified by the real PostgreSQL contracts. SQLC regeneration, `go vet` for the
three managed PostgreSQL packages and `git diff --check` pass. Local disk
exhaustion interrupted an intermediate final check; the existing test server
recovered, unused verified test templates were removed, and the final worker
rerun passed. Full repository, live-provider and native acceptance remain
unverified.

### Durable native snapshot fork dispatch and worker recovery (2026-10-02)

`project_environment_clone_postgres_snapshot_restores` now reserves one private
target owner per operation and captured database. Its foreign key retains the
original snapshot receipt. Account, backend fingerprint and target owner cannot
be selected by the caller; they derive from the authenticated capture. New
reservation checks the live source placement under its lifecycle row lock and
requires an independently retained snapshot. It does not consult a finite PITR
window after retention. A capturing resource must still have its original
captured state and no catalogue target.

Reserved targets count against the existing managed database account quota.
The same account row lock and combined count protect ordinary customer database
creation, older clone reservations and these private native forks. Recovery
reuses an existing reservation when limits or new provisioning admission change.
The future adoption/retirement lifecycle must transfer or release that quota
without double counting; it is not implemented by this increment.

The private receipt advances from reserved to requested before provider IO,
then to restoring or restored through exact independent observations. Its
snapshot, source dataset, capture point, snapshot creation time and first target
identity/creation time are immutable. Ready observations cannot regress, and
replays preserve the first completion time. SQL-clock authority is rechecked
after account/source/snapshot/receipt row waits. Future target creation times
and times that cannot be represented exactly at PostgreSQL microsecond precision
are rejected.

The capture worker renews its lease and bounds native calls by that lease.
Only a worker receiving the first committed dispatch may call restore. An
unknown commit, lost provider reply, delayed visibility or lost observation
acknowledgement recovers through discovery, using the reserved owner and then
the exact persisted native identity. An unknown dispatch that never becomes
visible retains its recovery intent; this seam cannot authorize another POST
or prove remote retirement from absence alone.

Native storage completion cannot publish a target or advance to copying.
Operations with these receipts retain capture/compensation authority until a
qualified adoption or retirement lifecycle exists. Snapshot cleanup likewise
refuses to discard a snapshot with an unresolved fork. No public capture path
invokes the new worker yet, and the existing data-bearing admission gate remains
closed. Required next work includes native fork cleanup and catalogue adoption,
copied SQL auxiliary/credential/admission isolation, endpoint configuration,
complete writer coverage and coordinated database/object capture, all remaining
configuration strategies, promotion/rollback, and provider/native acceptance.
No live provider resource was changed.

Verification: the final state run passes all 13 selected original contracts
against the private migrated PostgreSQL harness (27.500 s, no skips), including
the four new fork contracts, existing snapshot lifecycle contracts and the
migrated schema inventory. They cover durable dispatch, quota interoperability,
source placement changes, immutable observations, worker takeover, cleanup and
phase guards, and four independently confirmed row-lock waits with expired
leases. The final coordinator run passes 14 selected original contracts
(24.637 s, no skips), including the three new native fork worker recovery
contracts and existing configuration/capture/snapshot regressions. State and
coordinator runs retain all 523 and 442 production files respectively through
external test-only AST overlays. Native observations in these runs are metadata
fixtures; the preceding service/Neon HTTP contracts provide separate adapter
evidence. SQLC independently regenerates both packages byte-for-byte, `go vet`
and `git diff --check` pass. Local disk exhaustion interrupted an intermediate
state run; only reconstructible task cache objects and inactive verified
task-owned test templates were removed before the final passing rerun. The
original snapshot expiry tests now set explicit short fixture deadlines,
preserving their independently observed row-lock waits; ordinary lease renewal
only extends a lease and had kept their minute-long initial deadlines.
Full repository, live-provider and native acceptance remain unverified.

### Owned native snapshot fork retirement (2026-10-03)

The private fork receipt now preserves deletion intent, exact provider target,
target creation time and a canonical immutable set of provider operation IDs.
Only a live compensation lease can begin cleanup. An undispatched reservation
can retire locally; a requested restore with an unknown outcome must first
recover its native identity through the existing authenticated discovery path.
An absent name cannot retire that intent or release its quota.

The managed PostgreSQL deletion seam authenticates the frozen backend, source
dataset, snapshot and fork times and known physical target before provider IO.
Owned recovery remains available while new provisioning is disabled. The Neon
adapter rechecks project organization, region and PostgreSQL major, and verifies
the exact branch's generated owner name, snapshot lineage, creation time and
unfinalized, nondefault state before DELETE. It never substitutes a branch found
by display name for a missing pinned identity.

A DELETE acknowledgement cannot finish retirement. The adapter requires an
authenticated `delete_timeline` event for the exact project and branch, finished
status for every pinned operation, and a separate exact branch read confirming
absence. Operation IDs returned by DELETE are persisted before independent
observation. A lost or empty reply can recover references through paginated
operation history; the worker persists those references and repeats observation
using the pinned set before terminal mutation. Missing operations, failed or
unfinished statuses and changed identities retain recovery authority. These
requirements follow the [Neon branch deletion API](https://api-docs.neon.tech/reference/deleteprojectbranch)
and [operation API](https://api-docs.neon.tech/reference/getprojectoperation).

The adapter can attempt the same exact branch DELETE again only after fresh
ownership/lineage/time checks and a complete current operation listing showing
no deletion event. This is scoped to the persisted physical identity; Neon
does not promise generic DELETE retry safety. Provider qualification remains
required. Root/default branches and branches with children can be undeletable,
and old operation history can expire. Such refusals or missing evidence keep
the receipt; no project deletion, unprotection or absence-only fallback is
authorized by this protocol.

Only verified retirement releases the private fork's managed database quota.
Snapshot cleanup continues to hold a source snapshot while any native fork
remains unresolved. Compensation runs source abandonment, fork retirement and
then snapshot cleanup. Failed/compensated operation transitions also refuse to
discard lease authority while source snapshots remain unretired. A replacement
worker reuses committed identities and operations, and skips provider IO after
a lost committed terminal reply. Deleted fork receipts remain readable after
their source snapshot is retired. All mutations recheck SQL-clock authority
after owned row-lock waits. The migration refuses downgrade when retirement
rows cannot be represented in the old protocol.

This increment does not adopt the fork into the target database catalogue or
publish a stage. Native fork adoption, copied SQL auxiliary/credential/admission
isolation, successful snapshot disposal, complete writer coverage, coordinated
database/object capture, all remaining configuration strategies, promotion and
rollback, and live-provider/native acceptance remain required. The public
data-bearing capture gate remains closed. No live provider resource was changed.

Verification: all 11 selected service/Neon HTTP contracts pass without skips
(0.846 s and 0.779 s). All 16 selected state contracts pass against the private
PostgreSQL harness (33.363 s, no skips), including quota release, source snapshot
holds, immutable identity/operation recovery, worker takeover and four confirmed
fork-row lock waits with expired leases. All 19 selected original coordinator
contracts pass (24.934 s, no skips), including native fork cleanup, lost replies,
pending deletion, independent pinned terminal reads and source abandonment
regressions. State and coordinator runs preserve all 524 and 443 production
files through external test-only AST overlays. Their native observations are
metadata fixtures; service/Neon contracts separately exercise HTTP authentication
and asynchronous operation/absence proof. SQLC independently regenerates both
packages byte-for-byte (nine files), `go vet` passes for state, API and the two
managed PostgreSQL packages, and `git diff --check` passes. A private schema
Down/Up round trip with no retirement rows also passes and is rolled back.
An intermediate state fixture incorrectly discarded its resource inventory;
the corrected test proves the snapshot terminal guard using valid compensated
resources. Local disk exhaustion interrupted the first API build and an
inactive task-template cleanup; the private test server recovered and the final
API run passed. Full repository, live-provider and native acceptance remain
unverified.

### Private native capture catalogue ownership (2026-10-03)

A restored native snapshot fork now transfers its existing owner into a private
managed database catalogue row in the same transaction as its adoption receipt.
The row keeps the exact native provider identity and frozen source definition,
source dataset and common capture point. Adoption does not consult live PITR
retention or reselect today's source configuration. The account quota lock,
operation lease and snapshot/fork ownership are rechecked before commit. A lost
commit reply recovers the same catalogue owner without another provider restore.

This row has `clone_resource_role='checkpoint'`, a separate deterministic private
name, no qualified data-resource identity and observed generation zero. It is
not the final stage database. The ordinary target and capture have separate
reservation keys for the same operation and captured source. Customer get/list
and customer database locks exclude captures even if a broad or forged operation
receipt names one as a published target. Ordinary provisioning, deletion and
background reconciliation cannot claim the capture owner. Its frozen metadata
and still-unready state are checked whenever the fork receipt is read or reused.

The quota charge transfers from the native receipt to its catalogue row without
release or double counting. Pending retirement retains that charge and the
source snapshot. Independent native deletion proof retires both the capture
catalogue row and fork receipt atomically under the compensation lease. Deleted
receipts remain recoverable after source snapshot cleanup. Downgrades refuse to
remove adoption or capture ownership that the older protocol cannot represent.

Neon's `history_retention_seconds` and network access configuration belong to
its provider project; a same-project fork cannot isolate changes to those
settings. Its snapshot finalization operation also reassigns the original
branch's computes and names. Therefore the native preview fork is an immutable
capture resource for this workflow, not a qualified complete stage database.
The final stage requires an independently configured provider project and a
verified copy from the owned capture (or a provider operation with equivalent
independent configuration and immutable data proof). Native source finalization
and source-project setting changes cannot implement stage activation or
promotion. See the [project update API](https://api-docs.neon.tech/reference/updateproject)
and [snapshot finalization API](https://api-docs.neon.tech/reference/finalizerestorebranch).

The private capture worker adopts completed native forks, retaining an unready
catalogue owner on failure and skipping remote discovery after a committed
adoption. The public data-bearing capture gate remains closed. Remaining work
includes independent target-project materialization, copied SQL admission,
roles/credentials and background-resource isolation, complete writer coverage,
coordinated database/object capture and successful disposal, all configuration
strategies, promotion/rollback, and provider/native acceptance. No live provider
resource was changed.

Verification: all 20 selected state contracts pass against the private migrated
PostgreSQL harness (38.142 s, no skips), including the four adoption contracts,
existing fork/snapshot lifecycle and schema inventory contracts. They cover
frozen configuration after PITR expiry, exact owner reuse, quota transfer and
retirement, metadata substitution, capture/final-target coexistence, customer
visibility even with a forged publication receipt, and independently confirmed
account/fork/catalogue lock waits with expired leases. All 22 selected original
API contracts pass (20.074 s, no skips), including the two adoption recovery and
cleanup contracts and the ordinary captured PITR worker regression. State and
API runs retain all 525 and 443 production files through external test-only AST
overlays. Provider observations are metadata fixtures; this increment does not
qualify provider data/configuration isolation. Independent SQLC regeneration
matches both packages byte-for-byte (nine files). Vet for state, API and the
managed PostgreSQL/Neon packages and `git diff --check` pass. Both new migrations
also pass a rolled-back private schema Down/Up round trip without owned rows.
An initial SQLC boolean-expression type mismatch was corrected by a single
EXISTS over the two hold sources. Disk exhaustion interrupted intermediate
state/API runs; only verified inactive task test databases were removed before
the final passing sequential runs. Full repository, live-provider and native
acceptance remain unverified.

### Independent PostgreSQL copy target preparation (2026-10-03)

An adopted native capture can now reserve a separate, still-private final
database owner during the capturing phase. The transaction authenticates the
frozen source, retained snapshot, adopted capture and catalogue identities,
then reserves quota and the deterministic final target name together. It does
not consult live source PITR or desired settings. Source, native capture and
independent target each retain their own quota charge until qualified retirement.
A foreign or legacy reservation cannot be adopted into this protocol.

The independent target has its own durable first-dispatch marker. Unknown create
outcomes use discovery without another POST; known provider IDs and creation
times remain pinned. Observed provider identity commits with the unready
catalogue row. Preparation completion is separate from database data readiness:
the row remains provisioning, with observed generation zero, no qualified data
identity, no credentials or customer publication authority. Generic PITR
provisioning, reconciliation, deletion and customer reads cannot claim it.

The Neon implementation authenticates the exact native capture and snapshot
with read-only API calls, then creates a separately configured provider project.
It never finalizes the source restore or edits its project. Creation copies the
frozen managed PostgreSQL specification. Independent observations check project
name/organization/region/version/creation time, root branch, endpoint ownership,
actual and default compute settings, storage quota and history retention, and
operation status. Search follows every bounded page, rejects duplicate owner
matches, cycles and unavailable/incomplete project lists. A creation reply is
followed by independent reads, including when the reply claims completion.
Pinned missing projects cannot trigger replacement creation. See the
[project creation API](https://api-docs.neon.tech/reference/createproject) and
[project listing API](https://api-docs.neon.tech/reference/listprojects).

Active copy targets hold their native input and capture-phase authority. An
undispatched reservation can retire locally under the compensation lease,
atomically retiring its catalogue owner and releasing only that charge. A
dispatched project cannot use this shortcut. Its verified remote retirement
protocol is still required. Downgrade refuses to erase any target ownership.

The private worker prepares targets with renewed clone leases, durable admission
and dispatch receipts, and exact discovery after failures or handoff. It does
not advance the operation, publish a stage, release source writers, or place the
intermediate capture in the stage resource map. This helper remains separate
from public data capture until independently verified import/export, copied SQL
and background-resource isolation, dispatched-project retirement and successful
capture disposal are qualified. Configuration independence alone does not prove
a complete data copy. Object/common-point consistency, full configuration
coverage, promotion/rollback and provider/native acceptance also remain open.

Verification: all 24 selected state contracts pass against the private migrated
PostgreSQL harness (35.550 s, no skips), including the four new independent
reservation/dispatch/observation/retirement contracts, metadata substitution,
confirmed account/receipt/catalogue lock waits with expired leases, and native
snapshot/fork/schema regressions. All 24 selected API contracts pass (21.794 s,
no skips), including the two independent target worker contracts, original
native capture/adoption/cleanup, coordinator and ordinary PITR worker regressions.
External AST overlays retain all 527 state and 444 API production files and
select only original test declarations. All seven service/Neon HTTP contracts
pass (0.546 s and 0.668 s); their provider observations are metadata fixtures,
not independent data/configuration qualification against Neon. Independent SQLC
regeneration matches both packages byte-for-byte (nine files). State/API and
managed PostgreSQL/Neon vet, whitespace checks and a rolled-back empty private
schema Down/Up round trip pass. Tests caught and fixed a shadowed reservation
error; a target-creation fixture was also corrected to report its actual time
instead of a future timestamp that the store correctly rejected. Disk exhaustion
interrupted intermediate setup, provider builds and one state run. Only verified
inactive task test databases were removed. Full repository, live-provider,
complete clone and native acceptance remain unverified.

### Independent PostgreSQL copy target retirement (2026-10-03)

Compensation now retires independently owned copy projects before the adopted
native capture and retained source snapshot. A committed cleanup intent precedes
provider mutation. Dispatched targets retain their original request, provider
identity, creation time and preparation metadata, and acquire separate deletion
start/observation times. Receipt and catalogue retirement commit together after
an exact terminal observation; source and capture quota remain reserved until
their own cleanup completes. Undispatched targets keep the existing local-only
retirement path. Generic lifecycle workers cannot take over active copy owners.

Unknown creation outcomes require discovery of the original private owner across
both active and recoverable-deleted provider project lists. Every page must be
complete and unambiguous. The current Neon wire format reports incomplete lists
with `unavailable_project_ids`; this is now checked in preparation and cleanup,
alongside the older unavailable marker. Missing names, incomplete lists, duplicate
owners or changing creation identities cannot authorize retirement or another
project creation. Once pinned, cleanup uses the exact provider ID and creation
time, with no name-based replacement. Cleanup authenticates frozen ownership and
does not read or mutate the live source or native capture through provider APIs.
Mutable compute/storage/retention drift does not prevent an otherwise exactly
owned failed project from being cleaned up.

The Neon adapter requires both a matching entry from
[`GET /projects?recoverable=true`](https://api-docs.neon.tech/reference/listprojects)
and absence of the exact active project, rechecked after reading the deleted
descriptor. The entry must match the owner name, provider ID, organization,
region, PostgreSQL major and creation time. A
[project DELETE acknowledgement](https://api-docs.neon.tech/reference/deleteproject)
is never terminal proof. A separate worker observation supplies retirement
authority, including recovery after a lost DELETE reply. Recovery remains
available when new provisioning is disabled. Uncertain observations retain the
target charge, immutable input and operation recovery authority.

The current official OpenAPI supplies no project-deletion operation action or
deletion timestamp in the project descriptor. The adapter therefore does not
reuse branch-deletion operations as project evidence or invent a deletion event
time. Neon documents deleted projects as recoverable for seven days; after the
descriptor expires, a bare 404 is insufficient and cleanup remains pending.
Live qualification of the recoverable-list filter, exact active GET behavior,
recovery races and repeated DELETE following fresh ownership authentication
remains required before public admission. The reviewed
[Neon OpenAPI](https://neon.com/api_spec/release/v2.json) had SHA-256
`54dfd27c22f64fb31f100497885cb2465a512028aa3ca5e17ac574d554fb20e5`.

Verification: all 27 focused state contracts pass on the private migrated
PostgreSQL harness (32.885 s, no skips), including cleanup of an unknown dispatched
owner, atomic identity/retirement, exact substitution rejection, preparation
retention, replay after input cleanup, and confirmed receipt/catalogue lock waits
with expired leases. All 27 focused API contracts pass (16.092 s, no skips),
including lost intent/identity/DELETE/retirement replies, handoff, pending quota
and input holds, undispatched retirement without provider IO, and coordinator
cleanup ordering. Original snapshot/fork/schema, coordinator and ordinary PITR
worker regressions remain in these runs. External test-only AST overlays retain
all 528 state and 445 API production files. All ten service/Neon HTTP contracts
pass (0.426 s and 0.686 s); these are metadata fixtures, not live-provider data
qualification. Independent SQLC generation matches both packages byte-for-byte
(nine files). State/API/service/Neon vet and whitespace checks pass. An empty
private-schema Down/Up round trip, rolled back without changing the migration
version, caught and fixed removal of a temporary constraint after its referenced
columns; the passing round trip restores all sixteen receipt columns. Downgrade
refuses rows with deletion intent or observation. Full repository, live-provider,
independent SQL/data import, successful capture disposal, object/common-point
consistency, full configuration coverage, promotion/rollback and native acceptance
remain open. This increment does not enable complete stage cloning.

### PostgreSQL shared-catalogue copy inventory (2026-10-03)

Database materialization now has a private SQLC reader for cluster-wide metadata
on an independently authenticated capture connection. A single database archive
does not cover these resources: PostgreSQL documents
[`pg_dump`](https://www.postgresql.org/docs/current/app-pgdump.html) as a
per-database export and directs global objects to a separate cluster export.
The new inventory is input to that copy plan; it is not an export/import or
checkpoint-completeness receipt.

All database catalogue entries are read, including templates, provider/system
databases, closed databases and copied private maintenance resources. The reader
records ownership, ACLs, encoding, collation/locale/version, connection admission,
connection limits and tablespace identity. It also reads roles and their flags,
role memberships including grantor and ADMIN/INHERIT/SET authority, tablespace
ownership/ACL/options, prepared transactions, and all database/role/role-in-database
settings from
[`pg_db_role_setting`](https://www.postgresql.org/docs/16/catalog-pg-db-role-setting.html).
The subsequent plan must explicitly classify every entry, including provider and
maintenance resources; none is filtered out merely because it is not a usual app
database. Prepared transactions cannot be recreated by a database dump and must
remain a named qualification blocker unless a qualified strategy handles them.
Physical tablespace paths require target-specific mapping.

The inventory reflects the capture's actual catalogues, including temporary
writer-barrier admission changes. Copy planning must recover original admission
from the authenticated fence receipt when deriving logical target configuration;
it cannot treat temporary closure as the customer's intended connection policy.

The reader checks frozen SQL database/role names and OIDs and the expected server
major. It rejects a changed session role or an already active caller transaction.
Every read uses one read-only repeatable-read transaction and transaction-local
`pg_catalog` search path, which cannot be hijacked by application objects or
persistently change the source's settings. Borrowed session state is restored on
commit or rollback. Catalogue references are checked against the complete role,
database and tablespace inventory. OIDs are source replacement detectors and
must never be reused as target physical identities. Provider branch/endpoint and
snapshot-point authentication remain separate caller obligations; SQL OIDs alone
cannot establish the correct fork or common data point.

Role/database configuration can contain customer secrets. The private payload
uses a domain-separated HMAC-SHA256 fingerprint with an operation-scoped key;
ordinary JSON and formatted output expose counts and the fingerprint only.
The explicit payload export must go through authenticated encryption with the
operation's scope before persistence. Recovery requires authenticated decryption,
the original fingerprint/key and SQL identity pins; it validates the payload
shape and recovers it without rereading today's source. Passwords and password
hashes are not read. New target credential generation and explicit role/binding
substitutions are still required, rather than silently omitting login roles.

Version-dependent catalogue fields are read through JSON probes. Membership
INHERIT/SET authority follows the actual per-grant fields on PostgreSQL 16+
([catalogue definition](https://www.postgresql.org/docs/16/catalog-pg-auth-members.html));
older membership catalogues lack those fields
([PostgreSQL 14 definition](https://www.postgresql.org/docs/14/catalog-pg-auth-members.html)),
so the reader records member-role INHERIT and permitted SET behavior. Locale
fields likewise tolerate supported older catalogue layouts. This does not
qualify the still-open PostgreSQL 14/15 private-maintenance bootstrap or any
unrun version's complete copy path.

Verification: three contracts pass against the private PostgreSQL 16 server
(1.002 s, no skips), using fresh databases and unprivileged login roles. They
exercise a database with connections disabled, database ACL/limits/locale,
cluster-role and closed-database settings, membership authority, stable keyed
fingerprints and config drift, secret/password redaction, malicious search paths,
wrong identity/major pins, caller transactions and cancellation. Private payload
recovery succeeds after the source connection closes and rejects changed config,
identity, key, fingerprint, version, unknown fields and trailing JSON. Real
catalogue reads caught and fixed the database encoding column name and the JSON
representation of PostgreSQL OIDs; numeric OID casts now decode without losing
identity. Vet and whitespace checks pass. Independent SQLC regeneration matches
all three packages byte-for-byte (thirteen files), preserving the prior generated
state and connection-fence packages. All owned test roles/databases were removed
and the bootstrap remains unmigrated. Provider IO, other PostgreSQL versions,
per-database schema/data/background inventory, sealed durable capture integration,
export/import, final dataset verification, full repository and native acceptance
remain unverified. Complete clone admission remains closed.

### Private sealed PostgreSQL copy inventories (2026-10-03)

The cluster inventory now has a private authenticated envelope and a write-once
control-plane receipt. `copyinventory.SealInventory` keeps SQL database/role
names and OIDs, scoped config values, the original inventory payload and its
random fingerprint key inside age encryption. A purpose namespace and envelope
version are authenticated with the payload. Ordinary JSON/formatted output
exposes receipt metadata without SQL names, config values, keys or ciphertext.
Passwords/password hashes remain absent from the inventory; importing roles
still requires new credentials and explicit substitutions.

The encrypted scope binds account, project, clone operation, source database,
frozen source version/backend/fingerprint, source provider/dataset, retained
snapshot identity and creation time, adopted native capture owner/provider and
creation time, common capture point and PostgreSQL major. Recovery compares
both stored and encrypted scope against scope derived from the locked frozen
receipts/catalogue. It also verifies the keyed inventory fingerprint and SQL
identity pins. A ciphertext checksum detects storage corruption; it supplies
neither source authenticity nor data-copy authority. Current/previous host age
identities recover the original envelope during key rotation. Missing keys,
tampering, another namespace/version or changed scope fail recovery without
falling back to today's source or replacing the original fingerprint key.

`project_environment_clone_postgres_inventories` stores only that ciphertext and
non-secret scope/receipt metadata. Production SQL remains generated by SQLC.
First insertion requires the capturing operation's fresh revision/status/token
and unexpired lease, the retained snapshot and the validated adopted native
catalogue. Reads require worker authority as well; authority is rechecked after
row-lock waits. Exact replay preserves the original ciphertext and timestamp.
Different metadata or randomized re-encryption cannot overwrite a committed
capture. Receipts survive authenticated snapshot/native-capture cleanup during
compensation, and the migration refuses downgrade while any receipt exists.
The clone schema registry classifies the table as operational state.

The private apid helper recovers a committed receipt before invoking a reader.
Only a missing receipt during capture can generate a new random fingerprint key,
read, seal and commit. It requires a usable sealing/decryption key before the
read, bounds the call by the worker deadline and lets state recheck ownership
before commit. Lost committed replies and worker handoffs therefore recover the
same sealed input. No live provider reader is installed: the reader must first
authenticate the exact owned capture and compute independently. Scope alone
does not select or authorize a SQL endpoint.

Private metadata safeguards live in `pkg/api/limits.go`: a complete inventory is
limited to 4 MiB, its envelope to that plus 16 KiB, and ciphertext to the envelope
plus 64 KiB. Oversized metadata returns a quota error and is never truncated.
The reader checks aggregate returned catalogue bytes and canonical payload size;
these client bounds do not qualify provider-side catalogue aggregation cost.
These are structural metadata bounds, independent from customer storage/data
allowances. SQL catalogues are still capture input, including temporary fence
settings; applying the original connection policy needs the authenticated fence
receipts and an explicit projection during import.

Verification: six inventory/envelope contracts (1.017 s), thirty-one focused
state contracts (37.529 s) and thirty-one focused apid contracts (23.760 s) pass
without skips. Four final state inventory contracts also pass after the quota
classification change (4.271 s). Real private PostgreSQL 16 reads exercise
encryption and recovery after the SQL connection closes. Envelope contracts
reject substitutions of every scope field, malformed namespaces/versions,
unknown/trailing JSON, changed SQL identities/key/fingerprint, tampered
ciphertext and oversize metadata; rotation recovers with the previous identity.
State/worker contracts exercise committed reply loss, exact replay, worker
handoff, missing keys without recapture, catalogue replacement, cancellation,
lease expiry after a receipt lock, unchanged ciphertext/timestamps, compensation
cleanup recovery and rejection of metadata as data-readiness authority. The
provider receipts in worker/state fixtures are synthetic; their actual SQL
inventory reads use the private test cluster and do not qualify provider SQL
placement. The test provider now advertises PostgreSQL 16 as well as its
existing 17 to exercise that real reader without weakening version pins.

Vet passes for inventory/state/apid; independent SQLC generation matches all
thirteen generated files across the three packages. The empty inventory table
round-trips Down/Up in the task-owned schema database; a populated downgrade
is rejected. Test overlays retain all 530 state and 446 apid production files
and replace only test files. Local disk exhaustion initially prevented apid
recompilation; final verification used a task-owned temporary RAM build/cache
workspace and stripped test linker debug symbols. No source files, SQL checks
or production declarations were removed for compilation. No provider resource
IO, public admission, deployment or native acceptance ran.

This protocol grants no source-writer release, independent target readiness,
export/import completion or public complete-clone admission. Owned capture
compute creation/recovery/cleanup and qualified SQL access, all-database export
and import, background/extension coverage, original-policy projection, final
dataset verification, PostgreSQL 14/15 bootstrap qualification, common object
capture, successful disposal, full repository/provider/native acceptance and
the remaining configuration/promotion strategies remain open.


### Private owned capture readers and retirement protocol (2026-10-03)

A provider-neutral private reader protocol now creates or discovers temporary
compute on the exact owned native capture. It retains a separate reader owner,
first dispatch time, endpoint ID and creation-time pin. Creation requires the
frozen backend/spec, retained snapshot, independently authenticated preview
fork and enabled account admission. Discovery remains available with creation
disabled and never repeats POST. These methods currently have no clone-worker
caller; a durable ownership/dispatch receipt must precede any installed caller.
They supply endpoint metadata, not SQL qualification or complete-copy authority.

The Neon adapter creates a deterministically named `read_only` endpoint on the
owned preview fork, with the frozen class, region and compute settings. It
explicitly requests passwordless access off. No source endpoint update or
snapshot finalization is involved. Unknown identity discovery requires the
current API's complete project endpoint array; absent arrays, unexpected
pagination, duplicate IDs/names and foreign placement cannot authorize creation.
An acknowledged or list-discovered endpoint is independently read by exact ID
with its creation time pinned before adoption. Lost POST replies get one
read-only discovery; unresolved absence retains uncertainty without another POST.
Known-ID absence never falls back to a mutable display name. A present endpoint
is considered available only with independently observed active/idle state,
no pending transition, enabled compute, passwordless access off and a direct
host for its exact ID. Availability is rechecked before credential use.

Discovery authenticates the original native fork from committed snapshot/fork
pins even if the retained source snapshot has since been disposed. A changed
fork creation time, restoration lineage, default/finalized branch, organization,
region or major is rejected. Creation still requires the actual retained source
snapshot. This lets compensation find uncertain reader creation without
selecting today's source or changing the common data point.

The private connection-config helper explicitly sends `endpoint_id` when
requesting an unpooled URI for `gregale_checkpoint` and `gregale_owner`. Neon's
[connection URI API](https://api-docs.neon.tech/reference/getconnectionuri)
otherwise selects a branch's read-write endpoint by default. The helper verifies
exact role/database/host/port and independently rechecks provider placement after
credential retrieval. It rebuilds a minimal verify-full TLS configuration,
stripping returned hostaddr/startup/session overrides and enforcing a read-only
session default. It does not connect to SQL, resolve OIDs or export data; the
credential-bearing configuration stays private and is not logged or stored.

Private cleanup consumes the exact reader ID/time and committed cleanup intent.
It independently authenticates the known native capture from retained receipt
pins and works without rereading a disposed source snapshot. The
[endpoint deletion API](https://api-docs.neon.tech/reference/deleteprojectendpoint)
returns a chain that may contain `suspend_compute`; autosuspend uses that action
too. Cleanup therefore retains only IDs obtained from its DELETE reply and reads
each exact operation, validating project, branch, endpoint, action and intent
time. Returned finished statuses, 204 responses and a single 404 never retire
ownership. Terminal exact operations plus independently repeated endpoint
absence are required. Discovery never dispatches DELETE or creates resources.

A lost endpoint DELETE reply cannot adopt an unrelated autosuspend from an
operation list. It can recover through independently qualified deletion of the
exact owned native capture plus repeated absence of the exact known endpoint.
[Branch deletion](https://api-docs.neon.tech/reference/deleteprojectbranch)
places computes idle; it does not promise endpoint descriptor removal. A
remaining endpoint therefore continues to hold ownership even after terminal
capture deletion. Reader deletion chains are bounded at 128 operations in
`pkg/api/limits.go`; oversized chains fail closed without truncation. Unknown
reader creation still needs discovery and durable cleanup coordination; this
increment does not prove retirement of an unobserved endpoint by name alone.

A normal managed PostgreSQL test build exposed a dependency cycle from the
inventory package back into its parent service through state. Shared errors
now live in `managedpostgres/pgerrors`; the existing service variables alias
the same identities, preserving errors.Is and quota classification. Inventory
and state depend on those sentinels without importing the service lifecycle.
No test/production files were hidden or overlaid to repair the cycle.

Verification: all 102 managed PostgreSQL contracts, 56 Neon mock-provider
contracts and six inventory/envelope contracts passed (25.360 s, 2.038 s and
3.573 s respectively), with the separately opt-in paid live lifecycle explicitly
excluded. Twelve final reader provider contracts also passed after the receipt
recovery change (1.282 s); four service reader contracts passed before it.
There were no skips in these runs. The broader suite exercises real private
PostgreSQL 16 lifecycle/clone visibility, lease expiry and encrypted inventories;
HTTP provider tests use local fixtures and make no Neon resource calls. An
initial broader run failed because the private PostgreSQL server had stopped
during interruption; authoritative pg_ctl status confirmed it was down before
restart, and the rerun passed. Vet and whitespace checks pass. No provider
credentials, paid resources, deployment or native acceptance were used.

Durable reader ownership/first dispatch/cleanup integration, quota and compute
metering, qualified SQL identity/session access, per-database export/import,
closed-database admission-policy projection, final dataset proof and the wider
configuration/object/promotion implementation remain required. No reader
provider methods or connection helper are installed into the public clone path;
complete clone admission remains closed.


### Durable temporary reader ownership (2026-10-03)

`project_environment_clone_postgres_copy_readers` now retains a reader owner
before dispatch, bound to scope derived from the locked frozen snapshot and
adopted native capture. Its owner and capture catalogue identities are unique;
ordinary metadata contains no SQL credentials or inventory plaintext. The
schema registry classifies it as operational state. Reservation requires fresh
capture lease authority, uses the existing account quota lock order and counts
all unretired readers. The caller's allowance cannot exceed the structural
64-reader account ceiling in `pkg/api/limits.go`. This is not a plan entitlement
or compute billing promise; the native capture also keeps its existing database
quota charge until qualified disposal.

Creation and deletion have separate durable dispatch claims. Only the worker
that first commits each claim receives dispatch authority. Committed reply loss,
worker handoff and unknown provider outcomes recover the original owner and
first dispatch times without another POST/DELETE. Independent discovery pins
endpoint ID and creation time; subsequent observations cannot replace them.
Availability can change with fresh endpoint metadata and grants no SQL session,
writer release, data-copy completion or resource target/readiness authority.
State rechecks account/project/revision/status/token and lease expiry after
locks, including unchanged receipt locks. Provider observation times must fit
the committed request and the control-plane clock.

Compensation first records reader cleanup intent. An undispatched reservation
can retire locally. A dispatched unknown identity cannot retire by absence or
release the native capture needed for discovery. Discovery during cleanup can
pin the original endpoint while keeping availability false. Known cleanup
retains the exact endpoint/time and bounded operation IDs, requires a separately
recorded proof before terminal retirement, and preserves retired receipts for
replay. Endpoint operation IDs require a committed DELETE dispatch. Native
capture deletion fallback IDs must exactly match the retained native cleanup
chain; the reader's trusted provider observation still needs terminal native
deletion plus exact endpoint absence. State alone does not verify remote
operations or infer endpoint absence from branch deletion.

Native cleanup may begin after a known reader enters deletion, allowing its
lost DELETE reply to recover through capture deletion. The adopted capture's
catalogue retirement and database quota release remain blocked until every
reader retires. This avoids treating an idle/missing branch or DELETE reply as
compute disposal. Unknown creation still retains discovery input and quota;
qualified retirement of a never-observed endpoint remains required before the
complete clone workflow can guarantee all uncertain-outcome cleanup cases.

Verification: thirty-two focused state contracts pass against private
PostgreSQL 16 (139.810 s, no skips), including six new reader contracts and the
existing snapshot/copy-target/inventory/registry contracts. One additional
account-quota contract passes (4.265 s), racing distinct source reservations
against one ceiling. New contracts exercise concurrent owner reservation,
first dispatch and worker handoff, unknown outcomes, immutable scope/endpoint
pins, changing availability without readiness, stale authority, lease expiry
after a receipt lock, local retirement, stored operation proof requirements,
retained native-chain fallback, capture quota holds and replay after native
catalogue retirement. Provider observations in these state fixtures are
synthetic; they do not qualify actual remote compute or SQL placement.

State vet and normal builds of state/apid pass. Independent SQLC regeneration
matches all thirteen generated files across state/inventory/connection-fence.
The new empty table round-trips Down/Up in the task-owned schema database;
PostgreSQL rejects downgrade with retained ownership, including retired rows.
The focused test overlay retains all 532 state production files and replaces
only test files. An unused import and a quota-fixture workload identity collision
were fixed before successful verification. No provider mutation or public
admission ran.

The provider and durable state protocols are ready for private worker wiring;
no production reader dispatch or SQL connection callback is installed yet.
Compute metering, unknown-creation retirement, qualified SQL/OID/session access,
export/import and the wider complete configuration/object/promotion workflow
remain open. Complete clone admission remains closed.

### Private reader worker and compensation ordering (2026-10-03)

The private capture worker now prepares temporary readers from authenticated
frozen plans, retained snapshots and adopted native captures. Before reserving
or claiming an undispatched reader it checks account admission, the frozen
backend and both creation and cleanup capabilities. The reservation allowance
uses the central structural reader ceiling; compute metering remains separate.
Every provider call is bounded by a renewed clone lease. Only the first durable
creation claim dispatches POST; requested and observed owners use discovery,
including when provisioning or account rollout is disabled. An unknown absence
never grants another POST. Availability polling preserves the endpoint/time
pins and does not populate a resource target, publish an environment or create
an inventory receipt.

Native compensation now cleans adopted-capture readers before beginning branch
deletion and rechecks reader retirement before releasing the capture catalogue
and quota. Undispatched readers retire locally. Dispatched unknown identities
must be discovered before native deletion can start. Known reader cleanup
commits its own DELETE claim once and retains independently observed operation
proof before retirement. A lost DELETE reply or dispatch acknowledgement may
recover through the exact retained native deletion chain and independently
observed endpoint absence. Pending or unavailable known-reader deletion can
allow native deletion to progress; it cannot release its catalogue or source
snapshot while the reader remains unretired. A terminal branch alone is not
endpoint disappearance. Retired reader replay performs no reader provider IO.

Verification: thirty-five focused clone/coordinator contracts pass against an
isolated PostgreSQL 16 instance (42.242 s, no skips), including seven new reader
worker contracts. They cover frozen input, admission before first dispatch,
changing availability, endpoint replacement, unknown creation, committed
reservation/dispatch/observation/proof/retirement reply loss, disabled rollout
recovery, worker handoff, exact endpoint and native cleanup chains, absence
requirements, local retirement and native quota holds. Five reader service
contracts pass (0.547 s), including creation/cleanup capability admission.
Normal managedpostgres/apid builds and managedpostgres/focused APID vet pass.
The focused APID test overlay retains
all 448 production files and replaces only test files. Provider effects are
mocked; this is not acceptance evidence for actual remote compute or SQL.

One initial assertion used an older synthetic fixture without a valid public
configuration capture; it was removed in favor of the existing coordinator
checkpoint contracts. A disk-backed regression attempt then exhausted local
test-database space. Verified inactive task databases were cleaned and the
successful complete focused run used an isolated temporary RAM volume.

Reader preparation remains a private seam; the public coordinated capture
gate is unchanged. Qualified SQL/OID access, export/import, compute metering,
never-observed creation retirement and the complete configuration/object/
promotion workflow remain required.

### Private authenticated SQL inventory access (2026-10-03)

The service now borrows an already owned, endpoint/time-pinned reader through a
synchronous provider callback. Creation/account rollout gates do not disable
recovery reads. Frozen backend and source identity remain mandatory, and the
provider deadline is authoritative for the callback. Missing, repeated or
malformed callback authority, missing OIDs and mismatched PostgreSQL majors are
rejected. Callback failures cannot be discarded by a successful provider return.
This seam neither persists connection configuration nor supplies a dataset
completion receipt.

Neon's implementation uses the exact direct readonly endpoint and minimal
verify-full connection configuration, with platform-owned read-only and
pg_catalog startup settings. The identity query explicitly qualifies catalogue
relations and functions; a caller's search path cannot substitute them. Before
and after the trusted read it checks an idle, non-busy connection, database,
current/session role, PostgreSQL major, read-only mode and nonzero database/role
OIDs. It independently rechecks provider placement around the read and rejects
changed SQL identity. Connection failures are redacted, and normal, rejected
and partially established connections close under a bounded cleanup context.

The private APID inventory reader binds the callback to fresh reader/snapshot/
adopted-capture records and the exact inventory scope. A missing inventory reads
cluster metadata through the authenticated connection, then seals it under the
original capture scope and generated fingerprint key. A committed inventory
reply loss reopens that exact sealed receipt without another SQL/provider read.
Unavailable readers and wrong-major SQL cannot supply inventory. Cluster
inventory is still metadata input to export planning, never exported data,
target readiness or writer-release authority.

Verification: thirty-seven focused APID clone/coordinator contracts pass against
isolated PostgreSQL 16 (31.662 s, no skips), including two new SQL inventory
composition contracts. Twenty-nine normal provider/inventory contracts pass
with no skips: eight service contracts, fifteen Neon HTTP/local SQL contracts
and six inventory/sealing contracts. Real local SQL exercises identity, OIDs,
read-only mode, open/closed transactions, private settings and sealed recovery;
provider metadata is mocked. No successful live Neon SQL connection, remote
capture acceptance or copied-dataset acceptance is claimed. Independent SQLC
regeneration matches all thirteen generated files. Normal managedpostgres,
Neon, inventory and APID builds and provider/focused APID vet pass. The focused
APID test overlay retains all 449 production files; its versioned-package import
selection was repaired before the successful run.

Private capture preparation can now read a sealed cluster inventory through
its owned reader. Public complete clone admission remains closed. Per-database
export/import, configuration/role/extension/background coverage, temporary
closed-database admission projection, compute metering, unknown-creation
retirement and the wider common-point/object/configuration/promotion work remain
required.

### Private complete database export plan and encrypted dump (2026-10-03)

Cluster inventory now produces private export requirements for every catalogue
database, including both templates, closed databases and the reader/maintenance
database. Roles, memberships, database/role settings, tablespaces, ownership,
ACLs, locale and connection limits remain retained input. No name or provider
category is filtered out. An authenticated fence receipt may supply the original
ALLOW_CONNECTIONS value only when database name, OID and owner OID match a
closed captured entry. That projection changes logical admission only. The
captured inventory fingerprint remains a reference; it does not authenticate a
new projected payload. Caller mutations cannot change the retained plan. Any
prepared transaction blocks all ordinary database dump requirements until its
copy strategy is qualified.

The new private `copyarchive` prototype streams a custom-format `pg_dump`
directly into age encryption. `pg_dump` exports one database; cluster globals
need the separate retained catalogue input.
[PostgreSQL documentation](https://www.postgresql.org/docs/17/app-pgdump.html).
The envelope embeds the exact operation/capture scope,
inventory fingerprint, complete selected database metadata and reader role OID
inside the envelope. It returns ciphertext length/hash and dump byte count only
after successful dump execution, post-dump SQL identity verification and age
stream closure. A closed captured database remains an explicit unsupported
export requirement until an owned admission projection is qualified; it is
never silently skipped. The borrowed source connection must be idle, read-only
and match database name/OID, current/session role, reader role OID and PostgreSQL
major before and after the dump. Independent provider placement remains the
caller's responsibility.

The executable path is absolute and its PostgreSQL major must match the source.
Commands use fixed custom-format/no-password arguments with no schema, data,
owner or ACL filters. Database names are percent encoded literally. The child
receives a minimal libpq environment with ambient password-file lookup disabled;
passwords are absent from arguments and diagnostics. Any dump stderr, execution
failure, invalid dump magic, cancellation,
output failure or byte-budget overrun prevents a successful receipt. Central
structural limits are 1 TiB per plaintext dump, 64 KiB version output and a
10-second connection timeout, independent from actual storage admission or
billing. Network export currently requires PostgreSQL 16+ system-root
verify-full TLS; PostgreSQL 14/15 network trust and custom trust roots remain
unqualified. Custom TLS callbacks, client certificates and protocol constraints
are rejected rather than silently discarded. Unix-socket export supports local
qualification.

Opening an archive strictly compares every encrypted scope/database/reader pin,
rejects unknown/trailing header fields and checks custom dump magic. The stream
must be consumed to EOF for full age authentication before import authority.
Atomic artifact reservation/publication, receipt recovery, retention, metering,
private resource classification, credential regeneration, cluster-global import,
closed-database projection and a production importer are still required. This
package is not installed in the complete-clone worker or public command.

Verification: ten inventory/export-plan contracts and six archive contracts pass
against isolated local PostgreSQL 16 with no skips (2.215 s and 5.047 s).
The real export fixture uses a non-superuser owner and a database name containing
spaces, a slash, URI punctuation and Unicode. Its encrypted archive is consumed
to EOF and restored into a fresh independent database with normal `pg_restore`
owner/ACL behavior. Rows, bytea, JSON, an enum, view, index, function/trigger,
sequence state, default/table grants, comments, large-object bytes/grants and
target-only writes are verified, while source contents remain unchanged. Other
contracts cover all header substitutions, key rotation, malformed headers,
tampered/truncated age tails, source identity/transaction/admission rejection,
dump warnings, cancellation, storage errors and quota failure. One initial
verification query used an unavailable large-object privilege function; the
successful run checks its catalogue ACL instead. This is local dump coverage,
not live provider, common-point or complete stage acceptance. Normal inventory,
archive, Neon and APID builds and inventory/archive vet pass.

### Private retained archive streaming and readback (2026-10-03)

A neutral archive backend now streams the finalized encrypted dump directly to
an atomically consuming storage writer. The helper permits only an exact
operation/owner UUID key in `postgres-copies/<operation>/<owner>.age`. A failed
producer closes the stream with an error; the driver must not publish partial
input. The producer must honor cancellation. A write reply alone does not
supply a receipt: the helper independently reads the stored artifact to EOF,
authenticates every encrypted header pin and the age payload, enforces byte
budgets, and computes ciphertext length/hash and plaintext dump length. A lost
reply after storage commit can recover from those exact bytes. Any corrupt,
truncated, appended, unavailable or rebound artifact prevents a receipt.
Wrapped producer quota failures retain their stable error classification without
exposing private diagnostics.

Central structural bounds are 2 TiB per ciphertext artifact, 128 TiB of reserved
archive bytes per account and 4,096 archive owners per account. The existing
1 TiB plaintext bound remains. These are private safety ceilings, independent
of customer storage entitlement, billing or actual driver capacity; trusted
callers must supply smaller admitted budgets as appropriate. Driver selection,
frozen configuration/namespace authentication, create-only storage publication,
cleanup and metering still need qualification before public workflow wiring.

Verification: all ten normal archive contracts pass against local PostgreSQL 16
with no skips (23.890 s), including four new retained-artifact contracts. A real
local dump streams through storage, receives independent readback verification,
and recovers the exact receipt after its source connection closes. Existing
real dump/restore isolation coverage also passes. A subsequent focused contract
passes the added wrapped-quota case. The memory storage fixture models atomic
stream consumption and committed write reply loss; it does not qualify a live
remote driver. Archive vet passes. Full TOC/global import and dataset readiness
remain separate requirements; the public complete-clone gate remains closed.

### Durable private PostgreSQL archive ownership (2026-10-03)

The new archive ledger reserves one owner for each operation/source/database OID
before storage IO. It pins the original inventory scope/fingerprint, encryption
recipient, artifact driver identity/configuration fingerprint, exact owned key
and byte reservation. New reservations authenticate the adopted native capture;
recovery authenticates the retained inventory and operation without requiring
a live source or capture catalogue. Concurrent reservations serialize on the
account and retain one owner. Every reservation, including a retained or
uncertain upload, consumes count and byte admission until qualified cleanup is
implemented. Existing ownership can replay when admission is reduced, but its
key, storage or byte pins cannot change.

Only the first fresh-lease claim changes reserved ownership to uploading and
authorizes dispatch. A lost claim reply supplies no second dispatch. Verified
receipts record only after dispatch, bind the exact database/scope/fingerprint,
and remain immutable on replay. State rechecks lease authority after locks and
before transaction commit. Retained ciphertext metadata is a transfer receipt;
it does not prove cluster-global import or complete dataset readiness. Recovery
reads remain possible during compensation, which cannot dispatch new uploads.
Downgrade refuses any retained owner, including an undispatched reservation.
All twenty new columns have an explicit operational schema policy.

Verification: five new state contracts pass against isolated PostgreSQL 16 with
no skips (7.283 s). They exercise concurrent reservation, first dispatch and
worker handoff, stale authority and lease expiry after a receipt lock, immutable
pins and receipts, held count/byte admission, reduced-admission replay, retained
inventory authentication and recovery after capture catalogue retirement. The
migrated schema coverage contract separately passes (2.948 s). The empty
migration round-trips Up/Down/Up, and populated ownership blocks Down; complete
migrations run in the state fixtures. Independent SQLC regeneration matches all
thirteen generated files across state/inventory/connection-fence. Normal state
build and focused state vet pass. Test overlays replace only test files and keep
all production sources. Qualified retirement, retry generations, storage
entitlement and usage metering remain required before public admission.

### Private retained archive worker recovery (2026-10-03)

The private APID archive worker selects the database only from immutable export
requirements derived from the original sealed inventory. It uses the retained
owner's encryption recipient and storage pins on every retry. Only a first
durable upload claim calls the trusted export producer; uploading and retained
owners use independent readback without another dump or storage write. Retained
receipt replay can operate without a source connection or producer and survives
key rotation when the original decryption key remains available. Missing original
keys or changed artifact configuration prevent IO. An unknown claimed upload
with no stored artifact keeps its ownership and byte reservation; it cannot
infer absence as permission to overwrite or release admission. Only fresh
lease authority can commit the verified receipt.

Verification: all thirty-nine focused APID clone/coordinator contracts pass
against isolated PostgreSQL 16 with no skips (25.665 s), including two new archive
worker contracts. They exercise committed reservation, claim, upload and receipt
reply loss, original-key recovery after worker handoff, storage drift, corrupt
ciphertext and unknown write holds. Worker fixtures use real local storage and
SQL identity checks with synthetic dump output; the archive package separately
verifies actual PostgreSQL dump/restore data. Normal managedpostgres/Neon/archive/
state/APID builds and archive/focused state/APID vet pass. The APID test overlay
keeps all 450 production source files and replaces only test files. Initial
state/APID disk-backed attempts exhausted host disk space; successful reruns
used a task-owned RAM volume and isolated PostgreSQL instance. Missing schema
classification was corrected before the successful coordinator run.

This helper is not installed in the public coordinator. Selected-database SQL
access, closed-database admission, archive storage configuration freezing and
create-only publication (including the OCI namespace), qualified artifact
cleanup/retry/metering, all database/global imports and independent dataset
completion remain required. Source writer closure/common-point capture,
object/configuration coverage, production-preserving promotion/rollback and
native/provider acceptance remain part of the complete objective. No public
clone readiness or production stage promotion is claimed.

### Private selected-database reader SQL (2026-10-03)

Owned reader SQL can now borrow a selected catalogue database with its original
OID and reader-role OID. The private request comes from a retained immutable
export requirement. Before provider IO it checks original source/backend,
snapshot/capture identity and all capture times against the frozen definition
and durably pinned reader. Missing or substituted database/role identity,
invalid callback authority, a changed backend or unsupported provider rejects
the borrow. Existing-reader reads remain independent of creation/account rollout
and retain the provider deadline. A closed captured database still returns an
explicit unsupported requirement until admission projection is qualified.

Neon obtains credentials through the fixed maintenance database on the exact
direct readonly endpoint, then selects the retained database name literally in
pgx configuration. SQL names containing spaces, slashes, URI punctuation,
Unicode or a newline cannot become URL query/options or change the endpoint.
Connection establishment retains minimal verify-full trust and platform-owned
readonly/search-path startup settings. Before and after the synchronous callback,
SQL checks PostgreSQL major, name/OID, current/session role, original reader-role
OID, read-only mode and idle transaction state. Provider placement is rechecked
around the borrow, including comparison with the originally connected endpoint
host. Successful, rejected and partially established connections close under a
bounded cleanup context. Neither this request nor its callback proves imported
data or complete stage readiness.

Verification: six normal service contracts pass with no skips (0.574 s), including
three new selection contracts and the original SQL callback contracts. Six normal
Neon contracts pass against local PostgreSQL 16 with no skips (0.982 s), including
three new contracts. They check placement before connection, literal name
selection, exact OIDs, post-read read-write/transaction/host drift, callback
failures, credential redaction and connection closure. HTTP/provider metadata is
mocked and the successful SQL connection uses an isolated Unix socket; remote
Neon SQL placement/trust acceptance is not claimed. The test administrator's
read-only setup was corrected before successful fixture creation. Normal
managedpostgres/Neon builds and vet pass. Closed-database
projection, provider privileges across every database/global, private-resource
classification and PostgreSQL 14/15 network export remain unqualified.

### Private owned-reader database archive composition (2026-10-03)

The archive worker can now compose its durable ownership protocol with the
selected-database reader. It authenticates fresh reader/snapshot/adopted-capture
records, original inventory scope, source version and capture identity before
borrowing SQL. The selected requirement is supplied only by the immutable export
plan. Dump encryption finalizes inside the synchronous borrow, but the producer
returns success only after the provider's post-dump SQL and placement checks.
If those checks reject a completed dump, the upload pipe ends with an error and
atomic storage cannot publish its bytes. The uncertain owner and byte reservation
remain held. Retained archive recovery invokes neither this producer nor reader
SQL and can succeed without the managed PostgreSQL service or dump executable.

Verification: all forty-one focused APID clone/coordinator contracts pass against
isolated PostgreSQL 16 with no skips (33.192 s), including two new composition
contracts. One streams a real dump of a database distinct from the inventory
connection, with a literal space/slash/URI punctuation/Unicode/newline name.
Full encrypted readback verifies its original pins; `pg_restore` renders the
custom dump and confirms the selected table/row. Recovery uses the exact
retained bytes with no new SQL or storage write. The other injects a provider
rejection after a successful real dump and verifies absent publication, retained
upload ownership and no repeat dump on retry. Actual reader permissions and
local SQL are tested; provider metadata/native capture are synthetic, and remote
compute, immutable common-point or complete-stage acceptance is not claimed.
The local trusted-socket fixture was given nonempty connection material matching
the provider contract after a passwordless fixture caused a libpq password-file
warning. Passwordless export qualification remains separate.

Normal state/managedpostgres/Neon/archive/APID builds and provider/focused APID
vet pass. The test overlay keeps all 451 APID production source files and replaces
only test files. Complete clone admission remains closed. Closed-database
projection, all database/global imports, final independent dataset completion,
frozen/create-only artifact storage and qualified cleanup/retry/metering,
source writer closure/common-point capture, object/configuration coverage,
production-preserving promotion/rollback and native/provider acceptance remain
required for the full one-command stage workflow.

### Private authenticated archive staging (2026-10-03)

Retained database archives can now be fully authenticated into a private local
spool before any SQL restore. Staging checks the original encrypted header,
complete age stream and exact retained ciphertext hash/length and plaintext
count. It reads storage once and retains an immutable requirement copy, so a
later key replacement or caller metadata mutation cannot change the input.
The spool is mode 0600 and unlinked before its first plaintext write. Failure,
close or process termination releases it without leaving a named plaintext file.
The caller must freeze storage and reserve local capacity within the existing
central archive ceilings; this primitive supplies no durable dispatch authority.

Verification: three staging contracts and all existing archive contracts pass
against isolated PostgreSQL 16. Tests cover corrupted/truncated/appended tails,
receipt and SQL identity drift, declared and actual byte budgets, cancellation,
storage/output failures, immutable input and plaintext cleanup. A failed storage
read also closes a returned body. Stage admission remains closed.

### Private target restore execution (2026-10-03)

An authenticated staged archive can now be restored into a separately pinned SQL
target with the matching PostgreSQL client major. The target descriptor binds
original scope, independent owner/project/data/endpoint identities and creation
times, selected SQL name/OID and role name/OID. SQL authentication requires an
idle read-write connection and checks current/session identity before and after
the write. A mandatory synchronous callback separately authenticates provider
placement and durable dispatch authority. Numeric OIDs may coincide in different
clusters; SQL identity alone cannot establish physical isolation. A canonical
descriptor digest pins private names without writing them into the import ledger.

The fixed restore preserves object ownership and ACLs and uses one transaction
with exit on error. It has no object filters or destructive cleanup. Database
creation is a separate step: PostgreSQL's create option can select the archived
database name and also handles database comments, database/role settings and
database grants. Those original catalogue/global requirements still need their
own qualified materialization. See the [PostgreSQL 16 restore documentation](https://www.postgresql.org/docs/16/app-pgrestore.html).

Each staged object allows one attempted write. Process failure, cancellation,
diagnostics or a rejected post-write SQL/provider check returns no execution
receipt. A rejection after commit does not prove rollback; the caller must retain
uncertain ownership. Successful execution also supplies no independent dataset,
global configuration or complete-stage readiness evidence.

Verification: all nineteen archive/staging/restore contracts pass against isolated
PostgreSQL 16 with no skips (8.612 s), including six restore contracts. An ordinary
database owner restores rows, bytea/JSON/enum values, sequences, views, indexes,
functions/triggers, comments, default/table/large-object grants and large-object
contents. Target-only writes leave the source unchanged. A late large-object OID
collision rolls back earlier schema writes and preserves the existing target
object. A post-commit placement rejection proves that committed SQL cannot become
a completion receipt or a second attempt. Other checks reject target/role/scope
drift, read-only/open-transaction connections, placement mutation, wrong/missing
tools, secret diagnostics and cancellation. Local SQL placement is qualified;
provider identities are synthetic and remote provider acceptance remains required.

### Private durable per-database import ownership (2026-10-03)

Each retained archive can now reserve one import owner bound to its exact archive
owner/hash and the independently prepared target reservation. The immutable
target descriptor digest includes SQL and provider pins; raw SQL names and
credentials are absent from this ledger. Original inventory/archive and native
capture/target/catalogue ownership are authenticated under the operation lease
and shared transaction locks. Reservation requires retained input and a prepared
independent target. One import per already charged archive inherits its count
bound, and target admission remains charged separately.

The state transitions are reserved → importing → executed. Only the first
committed claim grants SQL dispatch. Concurrent claims, worker handoff and lost
claim replies cannot repeat an uncertain write. Failed or unknown outcomes retain
the importing owner. A trusted actual execution receipt must match the complete
retained input and target digest before the executed transition. A committed
receipt can replay without changing its timestamps or granting another dispatch.
These rows do not set database data-resource identity, observed generation,
resource completion, target visibility or stage readiness. Independent recovery
of uncertain SQL commits and qualified ownership retirement remain required.

Verification: seventeen focused state archive/target/import/schema contracts
pass against isolated PostgreSQL 16 with no skips (162.848 s), including four new
import contracts. They cover concurrent reservation/claim, worker handoff and
stale leases, exact input/SQL/provider descriptor substitution, immutable source
configuration, prerequisite rejection, private-name exclusion and absence of
publication. The migration round-trips an empty table with identical columns and
constraints and refuses rollback with a reserved owner. The migrated schema
registry recognizes the new operational table. SQLC regeneration matches all
thirteen generated files. Normal state/managedpostgres/Neon/archive/APID builds
and state/archive vet pass. A host disk-space failure made the first state log
incomplete; the complete successful rerun uses a task-owned RAM volume.

The restore primitive and durable ledger are still private and are not connected
to public clone admission. Owned target SQL/provider borrowing, all database/global
and closed-database materialization, complete dataset verification, frozen artifact
storage and cleanup/metering, writer closure/common-point capture, complete object
and configuration coverage, production-preserving promotion/rollback and native/
provider acceptance remain required for the full one-command stage workflow.

### Private owned-target SQL borrowing (2026-10-03)

A trusted worker can now borrow authenticated SQL for an already prepared,
independently owned target. The request binds the original source/capture scope,
target owner/project creation time, root branch, direct read-write endpoint and
creation time, and selected database/role names and OIDs. The service requires one
completed synchronous callback, preserves callback failures and enforces its
deadline even when a provider supplies another context. Repeated, late, missing
or unfinished callbacks cannot produce successful borrowing. Existing ownership
recovery remains independent of new-resource rollout and account admission.

Neon authenticates native capture and independent project topology around SQL
access. Credentials come from the fixed provisioned bootstrap database and role;
the selected database name is assigned literally after rebuilding a minimal
verify-full connection configuration. Provider URI options cannot choose another
host, endpoint or startup policy. SQL requires an idle read-write session with
exact major, database/role OIDs and current/session role. Provider placement and
SQL identity are checked again after the callback, and every opened connection
is closed. Shared reader/target closure preserves the existing bounded cleanup.
Only the existing platform bootstrap role is supported at this boundary.

Verification: all ten focused service contracts (0.558 s) and fourteen Neon
contracts (4.896 s) pass with no skips, including seven new target SQL contracts.
They cover authority/scope substitution, callback protocol and cancellation,
provider metadata/credential/endpoint faults, literal unusual database names,
ordinary owner writes, SQL identity/transaction drift, post-write placement
rejection and partial-connection cleanup. Original target preparation/discovery/
cleanup and reader SQL contracts pass. Normal state/managedpostgres/Neon/archive/
APID builds and provider vet pass. HTTP/provider metadata is synthetic and actual
SQL uses an isolated PostgreSQL 16 Unix socket; remote Neon trust/placement and
native acceptance remain unqualified. Bootstrap discovery, durable SQL identity
pins and all database/global provisioning remain required. Public clone admission
is still closed for database/object copies.

### Private owned-target database import composition (2026-10-03)

The private single-database worker now composes authenticated archive staging,
durable import ownership and provider-owned target SQL. It selects requirements
only from the immutable every-database export plan, checks fresh retained storage
and original snapshot/adopted-capture/independent-target records, and authenticates
the complete encrypted input before borrowing SQL. The first durable claim is
made inside the authenticated callback. Restore boundaries recheck the exact
borrowed connection, immutable target descriptor and live importing owner under
the lease. The execution receipt is recorded only after the enclosing provider's
post-write SQL and placement checks succeed.

A lost claim reply or unknown post-write outcome holds the importing owner and
cannot re-dispatch SQL. A previously committed execution receipt can replay
without SQL or another storage read, including after managed-service/tool removal.
Replay is a historical command fact; it supplies no current dataset or placement
proof. The caller must still qualify target SQL pins, provision all original
databases/globals, freeze artifact storage and reserve local spool capacity.

Verification: all forty-four focused APID clone/coordinator contracts pass against
isolated PostgreSQL 16 with no skips (86.312 s), including three new composition
contracts. They retain a real encrypted selected-database dump, restore it into
an isolated target and verify that target-only changes leave source rows intact.
Committed-but-lost record replies replay without another dump/storage/SQL call.
Provider rejection after a real SQL commit retains uncertain import ownership;
retry performs no staging or SQL. Damaged input, insufficient spool capacity and
committed-but-lost claim replies cannot execute target writes. The composition
fixture uses an administrator; ordinary-owner privileges are qualified separately
by archive and provider SQL contracts. Provider/native metadata remains synthetic.

Normal state/managedpostgres/Neon/archive/APID builds and focused APID/provider
vet pass. The APID overlay keeps all 452 production source files and replaces
only test files. Together with target SQL service/provider verification, 68
focused contracts pass, including ten new contracts. Public clone admission and
coordinator wiring remain unchanged. Complete database/global materialization,
independent dataset proof and uncertain-commit recovery, qualified cleanup,
writer closure/common-point capture, object/configuration completeness,
production-preserving promotion/rollback and native/provider acceptance remain
required for the full one-command stage workflow.

### Private independent-target bootstrap SQL discovery (2026-10-03)

An already prepared independent target can now be inspected to discover its
fixed provisioned bootstrap database/role names and OIDs, root data-resource
identity and direct endpoint identity/creation time. The request requires a
pinned independent project and original adopted capture. It supplies no
customer-selected SQL name or OID. The service uses the frozen backend and
provider deadline and validates the observation before returning it. Owned
inspection remains available when new provisioning/admission is disabled.
Formatted and ordinary JSON observations expose neither SQL names nor physical
identities; durable names must be stored only in sealed private metadata.

Neon performs only GET discovery and authenticated SQL catalogue reads. It
authenticates the native capture, independent root topology, endpoint creation
time, readiness and password-only direct access before connecting. It shares
the selected-target minimal credential configuration, so untrusted URI options
cannot alter endpoint or startup policy. The fixed provisioned database/role,
major, OIDs, current/session identity and idle read-write SQL state are observed
around a fresh provider placement check. All opened connections are closed,
including partial connection failures. Inspection performs no DDL or restore and
grants no durable SQL dispatch or dataset readiness.

Verification: twelve service contracts (0.569 s) and seventeen Neon contracts
(2.624 s) pass with no skips, including five new discovery contracts and all
previous target/reader SQL and target preparation/discovery/cleanup contracts.
The new contracts cover missing ownership, frozen-backend substitution, malformed
or substituted private pins, credential/topology/time drift, cancellation, real
ordinary-owner OID discovery, read-only/open/closed sessions, wrong database/role/
major, post-SQL drift and partial-connection cleanup. The first SQL fixture used
a customer-selected slash-containing name as a fixed provider bootstrap name;
the successful fixture now uses a valid task-owned provisioned bootstrap name.
Literal customer-selected database names remain qualified by the restore-borrow
contracts. Actual SQL runs on isolated PostgreSQL 16; HTTP/provider/native
metadata is synthetic. Normal state/managedpostgres/Neon/archive/APID builds and
provider vet pass. SQLC and migrations are unchanged.

These observations still require durable sealed ownership and independently
qualified role/database/global provisioning before writes. Public clone admission
remains closed. Full common-point capture, independent dataset completion,
uncertain-commit recovery and cleanup, complete object/configuration copying,
production-preserving promotion/rollback and remote/native acceptance remain
required for the full one-command stage workflow.

### Private encrypted target SQL pins (2026-10-03)

The independently observed bootstrap target descriptor can now be sealed in a
separate authenticated age namespace. SQL names/OIDs and endpoint pins remain
inside encryption; the outer original source scope, target owner/project/time,
descriptor fingerprint, recipient and ciphertext hash bind durable ownership.
Recovery verifies the entire receipt, strict versioned envelope, namespace and
canonical all-field target digest before returning private pins. Only identities
matching the committed recipient are tried, so a substituted recipient cannot
borrow another available rotation key. Existing central copy envelope/ciphertext
ceilings bound this metadata; no new quota or credential material is introduced.
The descriptor supplies neither SQL dispatch nor current placement/dataset proof.

Verification: all 22 archive contracts pass against isolated PostgreSQL 16 with
no skips (11.765 s), including three new sealing contracts. They qualify exact
private-name/OID recovery, rotation, timestamp normalization, redacted output,
outer scope/owner/project/recipient/hash substitution, damaged/truncated ciphertext,
wrong namespaces, malformed/trailing envelopes, inner SQL/provider pin drift and
both ciphertext and decrypted-envelope budgets. Existing actual dump/stage/restore
contracts pass. Public complete clone admission remains closed.

### Private durable target SQL pin ownership (2026-10-03)

One write-once encrypted bootstrap identity is now retained for each prepared
independent target. The record binds the original inventory fingerprint/scope
and exact target owner/project creation time. Operation, native capture, frozen
reservation, target catalogue and retained inventory are locked together under
the live worker lease. The first committed bytes and key win; even an equivalent
re-encryption cannot replace them. The existing charged target reservation bounds
record count, and existing central encrypted-metadata ceilings bound each record.
SQL names and SQL OIDs are absent from plaintext ledger columns. These records
set neither data-resource identity nor observed generation/resource/stage readiness.

Verification: all 21 focused archive/import/target/schema state contracts pass
against isolated PostgreSQL 16 with no skips (55.368 s), including four new pin
ownership contracts. They cover concurrent first capture, exact receipt replay,
worker handoff/stale leases, scope/source-inventory/physical/SQL descriptor and
ciphertext/key substitution, prepared-target prerequisites, byte budgets, damaged
committed bytes, immutable source configuration and absent target publication.
The new migration round-trips an empty table with identical columns/constraints
and refuses rollback with any committed pins. The schema registry classifies the
new table as operational. The schema snapshot is regenerated from real migrations;
independent SQLC regeneration matches all thirteen generated files. Normal state/
managedpostgres/Neon/archive/APID builds and state/archive vet pass.

The first database verification run was refused by the test harness because
schema generation had migrated its shared bootstrap database. The successful
complete run uses a fresh unmigrated bootstrap and isolated migrated test
databases. Full-repository/lint/native/provider acceptance is not claimed. Pin
retirement and account/project deletion integration remain required along with
complete database/global provisioning and independent dataset completion.

### Private target SQL pin worker composition (2026-10-03)

The private worker now composes retained source inventory, authenticated target
bootstrap inspection, encryption and durable pin ownership. It validates the
frozen source/version/backend against the original inventory, then checks fresh
snapshot/adopted-capture/prepared-target records before inspection. Shared SQL
preparation also checks the exact retained snapshot ID, point and creation time
against sealed inventory scope; the selected-database import worker uses that
same preparation. No provider observation can replace a committed pin receipt.

A committed-but-lost record reply recovers the original encrypted descriptor
without another inspection. Rotation uses the original retained recipient key
and requires neither the managed service nor a current encryption recipient.
Missing decryption keys or damaged committed bytes preserve ownership and return
an error. In-flight target catalogue changes cannot become a committed receipt.
This operation performs identity capture only: complete database/global
provisioning, durable DDL dispatch and final dataset proof remain separate work.

Verification: all 47 focused APID clone/coordinator contracts pass against
isolated PostgreSQL 16 with no skips (106.269 s), including three new worker
contracts. They read real target SQL OIDs, encrypt/recover exact pins, inject a
committed lost reply, hand off the worker, rotate keys and recover with provider
inspection disabled. Other cases reject absent/unreadable keys, source-version
and stale-lease substitution, provider/observation failure, damaged ciphertext and
in-flight catalogue ownership drift without another capture or publication.
Physical provider/native capture metadata is synthetic; the composition fixture
uses administrator SQL. Ordinary-owner/fixed-bootstrap privileges and local
provider SQL placement are qualified separately by their existing contracts.

The APID overlay keeps all 453 production source files; the state overlay keeps
all 538 production source files. Both replace only test declarations. Together
with archive and state verification, 90 focused contracts pass, including ten new
contracts. Normal state/managedpostgres/Neon/archive/APID production builds,
state/archive vet and focused APID vet pass. Complete verification explicitly
provides the fixed PostgreSQL dump executable; earlier exploratory runs omitted
that test input and their skipped results are excluded. Public clone admission
and coordinator wiring remain closed/unchanged. Full database/global
materialization and dataset verification, unknown-write recovery and ownership
retirement, writer closure/common-point capture, object/configuration completeness,
production-preserving promotion/rollback and remote/native acceptance remain
required for the full one-command stage workflow.

### Private transactional target role seeds (2026-10-03)

The immutable every-database export plan now supplies a deeply copied, private
role catalogue. A role seed plan explicitly accounts for every captured role,
including predefined, provider and private maintenance roles. Existing resources
require pinned target OIDs and identical names/attributes/configuration; matching
a name cannot adopt ownership. Different provider/private semantics require a
qualified mapping strategy. Source and target majors and bootstrap SQL pins must
match. The original role plan, including the pre-write target catalogue, is sealed
in a separate age namespace and recovered with its original recipient, inventory
fingerprint, source scope and target fingerprint. Today's source or target cannot
rebase that encrypted input. Existing central metadata ceilings apply.

New roles retain captured attributes, expiry, connection limit and role settings,
with LOGIN deferred and PASSWORD NULL. Existing mapped roles remain unchanged.
Role memberships/grantors, database-scoped settings, comments/security labels,
parameter ACLs and fresh stage credentials/activation require subsequent global
materialization. No source password or password hash is copied. Unavailable role
or parameter authority fails the whole transaction; settings are never omitted.
PostgreSQL 16 requires explicit SET authority for custom placeholders, including
when an ordinary CREATEROLE owner can create the role. PostgreSQL's own dump code
also treats list settings such as search_path specially; the temporary SQL helper
parses their stored quoted lists and individually quotes each element. This
preserves comma-containing, quoted, long and empty entries.
See [PostgreSQL GUC permission checks](https://github.com/postgres/postgres/blob/REL_16_STABLE/src/backend/utils/misc/guc.c)
and [dump configuration handling](https://github.com/postgres/postgres/blob/REL_16_STABLE/src/bin/pg_dump/dumputils.c).

SQLC owns all statements; dynamic identifiers and literals are quoted only inside
fixed SECURITY INVOKER temporary functions. An advisory transaction lock serializes
workers on the bootstrap database, and live dispatch authority is checked again
after waiting and before commit. Role creation and a private target receipt commit
atomically. Exact retries verify the original plan, baseline and created role
identities/attributes, retaining the original OIDs and timestamp without role DDL.
A lost reply after commit returns no successful receipt; a fresh authenticated
session can recover the exact sealed plan and committed target receipt. Catalogue
drift, shared protocol storage and substituted receipts fail closed. This is role
seeding only, not a credentials, complete globals, dataset or stage-ready receipt.

Verification: seven new role contracts pass against two independent local
PostgreSQL 16 clusters using ordinary CREATEROLE/CREATEDB owners (1.966 s), including
explicit narrow SET authority for the custom setting fixture. They qualify private
encryption/rotation and strict recovery, complete role dispositions, exact settings
and password reset, unchanged source roles, concurrent first commit, stale waiting
workers, lost committed replies, permission/precommit rollback, catalogue drift and
receipt/ACL substitution. All ten inventory and twenty-two archive contracts also
pass with no skips (1.004 s and 5.369 s), including real encrypted dump/restore.
An existing inventory test import cycle was fixed by using the shared pgerrors
identities directly. Normal production builds and inventory/role/archive vet pass.
The SQLC check now stages and compares every configured generated package; the
actual make gate passes, including all seventeen generated files.

This private PostgreSQL 16+ primitive is not wired into public cloning. Durable
control-plane ownership of the sealed role plan and provider worker composition,
role/global completion and retirement, database creation/import/verification,
PG14/15 qualification and remote provider acceptance remain required. Public
database/object clone admission stays closed. Complete writer closure/common-point
capture, object/configuration coverage, production-preserving promotion/rollback
and native acceptance remain required for the full one-command stage workflow.

### Private durable role plan ownership (2026-10-03)

Each independently prepared target can now retain one write-once encrypted role
plan before role DDL. The ledger binds the original inventory fingerprint and
ciphertext hash, original bootstrap descriptor fingerprint and ciphertext hash,
source scope and exact target database owner. It locks the live operation, native
capture, frozen reservation, target catalogue, inventory and bootstrap pin record
before accepting input. The actual stored operation must still be capturing and
the independent target must be prepared. The first ciphertext, recipient and
capture timestamp win; equivalent re-encryption cannot replace them. The existing
charged target bounds record count and central encrypted-metadata ceilings bound
each record. Plaintext SQL names, SQL OIDs and role settings are absent.

Lease-bound recovery reads the original encrypted record. Substituting either
committed prerequisite's ciphertext fails even when its logical fingerprint is
unchanged. Live source desired configuration cannot rebase the input. Recovery
and capture check current authority again before commit. This ledger records
private plan ownership only: it performs no provider IO, role DDL or dataset
publication and sets no target data-resource identity or observed generation.

Verification: all 28 focused state archive/import/independent-target/pin/role-plan
and schema coverage contracts pass on isolated PostgreSQL 16 with no skips
(65.819 s), including four new role-plan contracts. They qualify concurrent first
capture, original encrypted plan recovery/key rotation, worker handoff and stale
leases, source/target/scope and ciphertext/recipient replacement, prerequisite
ciphertext replacement, fresh stored-phase rejection, original-pin prerequisites,
metadata bounds, damaged committed bytes and absent publication. The fixture uses
real catalogue/encryption data with synthetic provider/capture placement; it does
not execute target role DDL. Actual isolated role creation is qualified by the
separate role contracts. The migration round-trips an empty ledger with identical
columns/constraints and refuses rollback with committed ownership. The prerequisite
pin migration test now follows the child-before-parent rollback order.

The test overlay preserves all 540 production state files and selects original
internal/external test declarations by their dependency closure and package scope.
Earlier exploratory failures from a shared test error variable are excluded from
this complete run. Normal state/managedpostgres/Neon/role/APID production builds,
focused state vet and the actual SQLC check pass. The schema snapshot is regenerated
from live migrations on the temporary UTF8 verification database; all seventeen
generated files match. The schema registry classifies role-plan ownership as
operational. Full-repository/lint/native/provider acceptance is not claimed.

Inventory recovery now restricts age decryption to identities matching the
committed recipient. A relabeled recipient cannot borrow another available
rotation key. All eleven inventory and twenty-two archive contracts pass with no
skips (2.959 s and 9.279 s), including the new recipient-substitution regression.
The stored-phase role-plan test additionally restores and successfully reads its
original ciphertext before changing the operation phase; that isolated contract
passes again (2.192 s), separating phase rejection from damaged-byte rejection.

Worker capture/seeding composition, complete role/database/global materialization,
credential activation and ownership retirement remain required. Public database/
object clone admission stays closed. Complete writer closure/common-point capture,
independent dataset verification, object/configuration coverage,
production-preserving promotion/rollback and native/provider acceptance remain
required for the full one-command stage workflow.

### Private role plan capture and seeding worker (2026-10-03)

The private APID worker now composes role-plan ownership with authenticated target
SQL borrowing. It recovers source roles only from the originally sealed inventory
and bootstrap identity only from the originally sealed target pins, checking the
frozen source definition and operation scope. Its role-only export-plan view does
not project temporary database admission and must never be used for database
exports. Existing target roles are classified by their independently observed
catalogue OIDs; the role planner additionally requires identical source logical
attributes and settings. Every source role remains required, including predefined
and provider/private roles. Unsupported differences fail without mutation.

When no role plan is retained, the worker reads the independently owned target
catalogue through the provider borrower. Only successful provider postchecks
permit sealing and committing the original role plan. A lost control-plane commit
reply performs no role DDL; retry first recovers the original ciphertext. Committed
plan recovery requires no target SQL/provider IO, current encryption recipient or
source reread. Missing original keys and damaged ownership remain errors rather
than recapture permission.

Role seeding starts only after durable plan recovery and live ownership checks.
The provider borrower checks target placement around the SQL callback, while the
role primitive rechecks the original plan owner and lease before dispatch, after
the advisory-lock wait and before/after transaction commit. The worker checks
ownership again after provider postchecks. Any error returns no successful role
receipt. Exact retries authenticate the original target transaction journal and
retain original created role OIDs and timestamp after uncertain committed replies.
New roles remain NOLOGIN with PASSWORD NULL, preserving original settings and
holding captured login intent for later credential activation. This does not grant
database dataset readiness or publish a stage.

Verification: all sixteen focused APID role/import/bootstrap-pin/inventory worker
contracts pass with no skips (77.202 s), including four new role-worker contracts.
The new fixture compares PostgreSQL system identifiers to require genuinely
independent local source and target clusters. It exercises real role creation,
original source metadata despite later source role changes, explicit target role
identity recovery, original-recipient rotation, control-plane handoff, committed
provider reply loss, stale/phase/owner drift at dispatch, unreadable plans and
provider postcheck rejection before plan retention. Borrowed connections close on
success and failure; target data-resource identity and observed generation remain
unpublished. Provider/capture placement is synthetic, and the worker fixture uses
an administrator; ordinary CREATEROLE owner privileges remain qualified by the
separate role primitive contracts. The focused overlay preserves all 454 original
production APID files and selects original test declarations by dependency closure.
An initial final-assertion failure used a nonexistent pg_authid column and is
excluded from the corrected complete run. Normal production builds and focused
APID vet pass. Full-repository/lint/native/remote-provider acceptance is not claimed.

This worker remains private and is not installed in public database/object clone
admission. Complete role memberships/grantors, database-scoped globals and creation,
dataset import/verification, credentials/activation and ownership retirement remain
required. Common-point writer closure, complete object/configuration coverage,
production-preserving promotion/rollback and native/provider acceptance remain
required for the full one-command stage workflow.

### Private complete role membership materialization (2026-10-03)

The private role module now freezes and materializes every captured membership,
including predefined/provider/private roles, the exact grantor and ADMIN/INHERIT/
SET options. Membership catalogues return detached, redacted worker views of the
original inventory. Each immutable membership plan binds that original inventory,
the original role seed plan and its committed OIDs/timestamp, bootstrap target
pins and an authenticated post-seeding target grant baseline. Encryption uses a
distinct plan type and age namespace, recovering only with the original recipient.
Source changes and different role seeds cannot rebase it.

All grants, option changes, removals and the private target receipt commit in one
transaction. The role and membership protocols share an advisory lock and live
authorization checks before dispatch, after lock waiting and before/after commit.
Fixed SQLC functions quote identifiers on the server. A fixed-point reconciliation
resolves grant dependencies and temporary cycles, preserving existing ADMIN until
dependent removals/replacements permit its reduction. Revocations use RESTRICT;
no CASCADE can silently remove desired grants. Final verification compares the
entire target graph and every seeded role identity/attribute. Missing authority
to reproduce a grantor rolls back the whole transaction. This follows PostgreSQL's
[grantor and membership rules](https://www.postgresql.org/docs/16/sql-grant.html)
and [dependent revocation rules](https://www.postgresql.org/docs/16/sql-revoke.html).

Exact retries require the original target journal and current grant graph, retaining
the first application timestamp without GRANT/REVOKE. A lost committed reply returns
no successful receipt and can recover the original journal with the sealed plan.
This final graph step follows operations needing temporary creator grants and
precedes login activation; NOLOGIN and PASSWORD NULL remain unchanged. It grants
no database dataset readiness or public stage publication.

Verification uses two independent local PostgreSQL 16 clusters. Seven new
membership contracts cover an ordinary CREATEROLE/CREATEDB owner, exact grantor/
option retention, multiple grantors and dependent grants, conflicting reverse
target edges, sealed key/namespace/scope/seed substitution, source and target
baseline drift, concurrent first commit, stale lock waiters, committed reply loss,
precommit rollback and unavailable grantor authority. All fourteen role/membership
contracts pass with no skips (3.966 s). An exploratory concurrent run shared global
source role mutations with other packages and is excluded; role qualification now
runs independently. Production builds, normal role/inventory/archive vet and the
actual SQLC gate pass, including all eighteen generated files. No provider/native
or full-repository acceptance is claimed.

All eleven inventory and twenty-two archive contracts also pass with no skips
(1.082 s and 14.785 s), run sequentially after role qualification. Task-owned older
verification logs were losslessly compressed with original and compressed hashes
recorded when local disk pressure rejected a file write; shared caches and unrelated
files were retained. The corrected test files and final verification runs are the
acceptance evidence for this increment.

The membership primitive was initially delivered before durable control-plane
ownership and worker composition; that integration is recorded below. Database
creation/scoped globals, comments/security labels, parameter
ACLs, credential preparation/activation, archive imports/verification and retirement
remain required. Public database/object clone admission stays closed. Common-point
writer closure, complete object/configuration coverage, production-preserving
promotion/rollback and native/provider acceptance remain required for the full
one-command stage workflow.

### Private durable membership ownership and worker recovery (2026-10-03)

`project_environment_clone_postgres_membership_plans` retains one original encrypted
complete grant plan per operation/source and independently prepared target. Its
lease-authorized capturing transaction locks the original inventory, bootstrap pins
and role plan. It retains all three exact prerequisite ciphertext hashes, scope,
fingerprints, original recipient and first ownership timestamp. The worker supplies
the exact role-plan ciphertext hash it used, so parent replacement during first
capture is rejected. Re-encryption or rotation cannot replace an occupied plan.
Existing ciphertext caps and target reservations bound this private ledger. Raw SQL
names/OIDs, grantors/options, seeded role identities and seed timestamp remain in
authenticated ciphertext. Occupied migration rollback refuses ownership loss.

`RecoverMemberships` opens that original encrypted graph using the original role
plan and source inventory without SQL/provider IO or a current recipient. It checks
the complete source graph, exact embedded role plan and matching original key.
The embedded seed OIDs/time are subsequently checked against the independently
authenticated target's original role-seed transaction journal before any grants.
Recovering metadata supplies no proof that target mutation committed.

The private APID worker first recovers immutable role and membership ownership.
For an absent membership plan, it prepares/recovers roles, reads the target's
post-seeding catalogue through authenticated SQL borrowing and requires provider
postchecks before committing the sealed graph. A lost control-plane record reply
dispatches no GRANT/REVOKE. Retried recovery uses the original target baseline and
seeded identities; a changed graph or unavailable original key cannot authorize
recapture. Live membership ownership is checked before dispatch, after lock waiting,
before/after SQL commit and after provider postchecks. Errors return no successful
membership receipt. A lost committed target/provider reply can recover the original
target graph journal and application timestamp without repeated grants.

Capture and final reconciliation follow database/credential preparation needing
temporary creator grants and precede LOGIN activation. This private composition
publishes no data-resource identity, observed generation or stage readiness. Public
database/object clone admission stays closed. Database creation/scoped globals,
comments/security labels/parameter ACLs, credentials/activation, independent import
verification and private ownership retirement remain required. Common-point writer
closure, complete object/configuration coverage, production-preserving promotion/
rollback and native/provider acceptance remain required for the full stage workflow.

Verification for this increment: all sixty-seven contract roots pass with no skips:
thirty-two focused state/archive/import/target-pin/role/membership/schema contracts
(230.189 s), twenty focused APID inventory/pin/import/role/membership worker
contracts (343.527 s), and fifteen complete role/membership primitive contracts
(15.429 s). Four new state roots cover concurrent original ownership, handoff,
all prerequisite ciphertext substitution, first-capture parent mismatch, metadata
caps/damage, stored phase changes, private output and empty/occupied rollback.
Four new worker roots cover lost control-plane and target/provider replies,
SQL-free original-key recovery, changed live source metadata, stale/phase/owner
dispatch, target graph drift and recipient/provider rejection before retention.
The additional primitive root proves that SQL-free recovery cannot substitute
the authenticated target's original seed journal before grants.

State metadata fixtures require a private database for the fixed SQL journal
namespace, use existing-role mappings and synthetic provider placement, and perform
no role DDL. New worker fixtures compare independent cluster system identifiers,
use real role/grant SQL and an administrator bootstrap; ordinary owner authority
remains qualified by the dedicated primitive cluster pair. An initial schema-only
state fixture shared its journal and is excluded. An exploratory worker run omitted
the pg_dump setting and skipped existing archive contracts; a subsequent primitive
run encountered cleanup timeouts and residual fixture roles. Both are excluded.
The final worker and primitive runs use separate fresh cluster pairs and complete
without skips. Normal production builds, focused state/APID vet, normal role/
inventory/archive vet and the actual eighteen-file SQLC gate pass. The focused
overlays preserve all 542 state and 455 APID production files. Full-repository,
lint, remote-provider and native acceptance are not claimed.

### Private complete database creation planning and recovery (2026-10-03)

`copydatabases` retains a complete original logical database catalogue, including
closed databases, templates, private/provider entries, scoped GUCs, encoding,
locale provider/locale, ICU rules, collation version, admission intent, ACLs,
ownership and tablespace mappings. Every database and tablespace requires an
explicit disposition. Existing database adoption requires an observed target OID
and matching immutable encoding/locale/tablespace semantics. New target OIDs are
preallocated outside PostgreSQL's reserved range, distinct from all source database
OIDs and the target baseline. Tablespaces require observed target identities and
matching logical name, owner, ACL and options; provider-owned physical locations
remain independent placement work. No source database or configuration is skipped.

The encrypted plan retains the authenticated bootstrap pins, complete pre-write
target database/settings/tablespace baseline and original seeded role plan, target
role OIDs and first seed timestamp. Recovery uses the original matching recipient,
source inventory and bootstrap pins without SQL, a live source reread or a current
recipient. Sensitive names, scoped settings and SQL identities remain private.
Database catalogue getters detach all nested mutable values. ICU rules are now
captured using portable catalogue JSON; their optional encoding leaves older v1
inventory bytes and keyed fingerprints unchanged when rules are absent.

PostgreSQL [CREATE DATABASE](https://www.postgresql.org/docs/16/sql-createdatabase.html)
runs outside a transaction and supports explicit database OIDs in PostgreSQL 16.
The target protocol therefore holds the same **session** advisory lock used by
role/membership preparation across journal transactions and top-level creation.
A private bootstrap-owned journal retains the complete original plan and every
source/target OID pair. New entries progress through checked reserved, creating
and created states. Existing pinned entries retain their first ownership time.
The creating claim commits before CREATE; lost claim replies dispatch no DDL.
New databases are bootstrap-owned, non-template and closed, using original
encoding/locale/ICU rules/collation version/connection limit and mapped tablespace.
Desired ownership, ACLs, settings, template status and admission remain retained
for subsequent final materialization after data and credential preparation.

All statement generation stays in SQLC. PostgreSQL's server-side `format` quotes
identifiers and literals in a fixed SQLC query. Go transmits that returned utility
command whole because CREATE DATABASE cannot run inside the temporary SQL functions
or transactions used by the role/membership protocols. Go neither builds nor logs
SQL strings. The query inherits template0's tablespace when it matches the pinned
mapping; explicitly naming that same tablespace would require an additional CREATE
ACL. Other mappings retain the explicit tablespace and its authority precondition.

Retries hold the shared lock, verify the actual original role seed journal and
complete target role/database/settings/tablespace catalogues, and require fresh
lease/dispatch authorization at mutation and commit boundaries. A creating entry
can recover only its planned OID, exact initial database metadata and original
claim. If no database exists after the prior backend released the session lock,
the same claim can retry CREATE with that OID. A created entry whose database is
missing or changed refuses recreation. Extra databases, changed baseline/scoped
settings, substituted seed journals or shared/private journal damage reject
mutation. Errors and lost committed replies return no successful receipt; exact
retries retain the first completion time. Session lock uncertainty closes the
dedicated connection. Child SQL pins retain the original independent provider
owner, endpoint and scope, but prove only database preparation.

This primitive does not authorize imports, activate credentials or admission,
materialize final scoped globals/ACLs/owners, prove data readiness or publish a
stage. Durable control-plane database-plan ownership and worker composition were
initially absent; their integration is recorded below. Per-database SQL pins,
PostgreSQL 14/15, remote provider behaviour,
comments/security labels/parameter ACLs, final global materialization, independent
import verification and ownership retirement remain required. Public database/
object clone admission stays closed. Common-point writer closure, complete object/
configuration coverage, production-preserving promotion/rollback and native
acceptance remain required for the full one-command stage workflow.

Verification: all fifty-seven contract roots pass with no skips, using two
independent local PostgreSQL 16 clusters and ordinary CREATEROLE/CREATEDB target
owners: eight new database creation/recovery roots (8.601 s), twelve inventory
roots including legacy-MAC/deep-copy regression (1.447 s), twenty-two archive
roots (8.226 s), and fifteen role/membership roots (4.913 s). New contracts cover
all database/template dispositions, ICU rules and scoped config retention,
independent OIDs and closed/bootstrap-owned creation, exact retries, key rotation/
relabeling/namespace/source/owner substitution, lost creating and completed
replies, precommit claim rollback, missing-create recovery, actual advisory-lock
waits, stale leases, concurrent first completion, target drift, shared journals,
missing completed databases and substituted role-seed timestamps. Exploratory
fixture/codec failures and a build interrupted by disappearing shared cache
entries are excluded; final qualification uses a task-owned isolated build cache.
Normal production builds (state, managed Postgres/Neon, inventory, roles,
databases and APID), normal core vet and the actual twenty-two-file SQLC gate
pass. Full-repository, lint, remote-provider and native acceptance are not claimed.

### Private durable database ownership and worker recovery (2026-10-03)

`project_environment_clone_postgres_database_plans` retains one original encrypted
complete database plan per operation/source and independently prepared target.
Its capturing transaction locks the original inventory, bootstrap pins and role
plan, retains all three exact ciphertext hashes, and requires the worker's original
role-plan hash before first ownership. Scope, fingerprints, matching recipient,
ciphertext and first ownership timestamp cannot be replaced. Existing ciphertext
caps and target reservations bound this private ledger. SQL names/OIDs, database
configuration and the original role seed remain encrypted. Occupied rollback
refuses ownership loss; dependent rollback fixtures drop this child before parents.

The private APID worker opens existing ownership with the original key without
target SQL or a current recipient. It checks the complete captured inventory and
the exact embedded original role plan. Database preparation requires an explicit
original projected export plan: role-only inventory recovery cannot reconstruct
pre-fence admission intent. The comparison retains every captured byte and scope
while allowing that authenticated admission projection; once owned, recovery must
match the retained logical database plan. Durable original fence/admission recovery
and common-point caller integration remain required before public dispatch.

For first ownership, the worker prepares/recovers the original roles, verifies
their actual target seed journal, and reads the target catalogue through authenticated
SQL borrowing. All databases receive observed existing OIDs or preallocated distinct
new OIDs; every source tablespace requires a mapping. Provider postchecks precede
control-plane retention. A lost retention reply dispatches no CREATE DATABASE.
First-capture parent substitution is rejected. Retried planning retains the original
baseline, recipient, dispositions and logical configuration despite live source edits.

The worker prepares every database on one borrowed bootstrap connection from that
durable complete plan. Fresh live ownership checks apply before SQL, at the primitive's
lock/mutation/commit boundaries, and after provider postchecks. Partial physical progress
remains privately owned and recoverable; errors return no successful complete receipt
set. A lost creating/completed or provider reply recovers the planned OIDs and original
completion timestamps. New databases remain bootstrap-owned and closed. These receipts
grant neither import authority nor data-resource identity, observed generation or stage
readiness. Public database/object clone admission stays closed.

Per-database durable SQL pins were initially absent; their integration follows below.
Maintenance access, final database globals/ACLs/
owners, credential preparation/activation, independent import verification and private
ownership retirement remain required. Common-point writer closure, complete object/
configuration coverage, production-preserving promotion/rollback and native/provider
acceptance remain required for the full one-command workflow.

Verification: all 118 contract roots pass with no skips: 36 focused state/archive/
import/target-pin/role/membership/database/schema roots (118.866 s), 24 focused APID
worker roots (195.806 s), and 58 complete primitive roots across database creation
(7.832 s), inventory (1.166 s), archives (8.947 s) and roles/memberships (6.152 s).
Four new state roots cover concurrent first ownership, handoff, every prerequisite
ciphertext substitution, metadata damage/caps, changed stored phase, private output
and migration roundtrip/occupied rollback. Four new worker roots cover lost retention
and target/provider replies, original-key metadata recovery, original admission and
configuration retention, stale/phase/owner dispatch, target drift, changed parents
and recipient/provider rejection before retention. The inventory regression checks
full capture identity independently of its original admission projection.

Independent local PostgreSQL 16 cluster pairs qualify target mutation. State metadata
fixtures use existing-role mappings, private database journals and synthetic provider
placement. A privacy fixture now uses a distinct SQL database name because the shared
name `postgres` also appears as its legitimate backend ID. Exploratory runs with a
migrated shared public ledger, incomplete dependent rollback fixtures, the ambiguous
privacy assertion, and a subprocess timeout under compiler pressure are excluded.
The final state and sequential primitive runs succeed. Normal production builds,
focused state/APID vet, normal core vet and the actual 22-file SQLC gate pass. Focused
overlays replace only test files and preserve all 544 state and 456 APID production
files. Full-repository, lint, remote-provider and native acceptance are not claimed.

### Private durable per-database preparation pins (2026-10-03)

`copydatabases.SealedPreparation` retains the original source database mapping,
child SQL identity and first creation completion time under its own authenticated
namespace. Its encrypted body binds a fingerprint of the complete original database
plan, including dispositions for other databases and the original role proof.
Recovery requires that exact plan, original export projection and matching original
recipient. A bootstrap-pin envelope, another source OID, a changed complete plan,
relabeled key or changed scope/owner/identity cannot substitute a child receipt.
Metadata recovery performs no SQL or source reread and proves no current dataset.

`Receipt.VerifyForWorker` authenticates the original bootstrap identity and role
seed, holds the shared session advisory lock, and reads the existing private
database journal. It requires the exact original completed/existing entry and
completion time, and compares the complete current database/settings/tablespace
catalogue with the retained baseline and owned creations. Fresh dispatch authority
is checked around lock waiting and verification. A missing journal, pending entry,
changed timestamp, catalogue drift or missing completed database is rejected.
Verification installs no durable journal and never retries CREATE DATABASE.

`project_environment_clone_postgres_database_sql_pins` retains one original
encrypted receipt per source database and prepared target. Its foreign keys bind
both the complete database plan and an already charged archive reservation. This
bounds children to the existing archive quotas, including closed databases and
templates; no source database is omitted. The source OID reuses the existing archive
index. Target SQL names/OIDs and preparation timestamps remain encrypted. Scope,
inventory fingerprint, target provider identity/time, exact database-plan ciphertext,
all immutable archive reservation fields and first pin ownership time are retained.
Archive upload/retention can progress while its original reservation fingerprint
remains fixed. First capture requires both original prerequisite hashes. Ciphertext,
recipient or fingerprint replacement is rejected. Occupied rollback refuses
ownership loss; parent rollback fixtures remove this child before dropping parents.

The APID capture worker checks the requested database and charged reservation
before parent preparation. It recovers original child metadata without SQL or a
current recipient. For an absent child it uses the original complete plan on the
authenticated bootstrap connection, checks live parent/archive ownership, and
requires provider postchecks before sealing and retention. Lost target/provider or
control-plane replies retain owned physical progress; errors return no usable child
receipt. Exact recovery retains the original SQL identity and creation timestamp.

The separate verification worker requires existing durable child, database and role
ownership and opens their original encrypted inputs without invoking capture helpers.
It checks the actual target journal through authenticated SQL borrowing, checks live
child ownership at verification boundaries and after provider postchecks, and returns
no receipt when authority or placement is uncertain. It performs no provisioning
when a preparation is absent. All newly created databases remain bootstrap-owned,
non-template and closed; this increment supplies no import dispatch, credential
activation, data-resource identity, observed generation or stage readiness.

Qualified maintenance access and closure for every database, final globals/ACLs/
owners, credential preparation/activation, unknown-import recovery and independent
data verification remain required before dataset publication. Common-point source
writer closure/admission recovery, complete object/configuration coverage, ownership
retirement, production-preserving promotion/rollback and native/provider acceptance
remain required for the full one-command workflow. Public database/object clone
admission stays closed.

Verification for this increment: all 78 contract roots pass with no skips: 40
focused state/archive/import/bootstrap-pin/role/membership/database/child-pin/schema
roots (80.825 s), 28 focused APID worker roots (159.321 s), and all 10 database
primitive roots (7.129 s). Two new primitive roots cover encrypted original plan/
mapping/time recovery, key/namespace/body/scope substitution and damaged actual
journals without repair. Four new state roots cover concurrent original ownership,
handoff, first-capture parent/reservation mismatch, every parent ciphertext and
archive reservation substitution, legitimate upload progress, bounds/damage/stored
phase, private output and migration roundtrip/occupied rollback. Four new worker
roots cover lost retention/provider replies, original-key recovery, handoff,
validation before provisioning, absent-preparation verification, journal/authority
drift and complete original coverage of closed databases and templates.

Qualification uses separate local PostgreSQL 16 cluster pairs for primitive,
state and worker contracts. Ordinary CREATEROLE/CREATEDB owners qualify the primitive;
state metadata fixtures map existing roles and use private databases with synthetic
provider placement. Worker fixtures use real target SQL and synthetic provider
pre/postchecks. Earlier green worker runs before the validation and metadata-only
verification corrections are excluded. The final worker run succeeds. Normal
production builds, normal core vet, focused state/APID vet and the actual 22-file
SQLC gate pass. Focused overlays replace only test files and preserve all 546 state
and 457 APID production files. No full-repository, lint, remote-provider or native
acceptance is claimed.

### Private closed-database maintenance windows (2026-10-04)

`copydatabases.Receipt.WithMaintenance` admits one synchronous restore callback
on an originally prepared closed database. The caller must first durably reserve
its dispatch owner (the import's original UUID), authenticate the independently
owned provider and borrow the original bootstrap connection. The window binds
that UUID, the complete original plan fingerprint, source/target database OIDs
and original preparation completion time. It cannot create a preparation, mint
an import owner or attest to an imported dataset. `MaintenanceClosure` is opaque
and redacted; it attests only to restored original closed admission/configuration.

The original shared bootstrap session advisory lock spans opening, the child
callback and closure. Roles, memberships and database creation use that same lock.
A separate private `gregale_copy_database_maintenance.windows` journal preserves
the existing two-table creation namespace. Each database has one immutable window,
with `open`, `closing`, `closed` states and checked finite timestamps. A partial
unique index permits one active window per complete target plan. A crashed window
on another database prevents new admission until its original owner closes it.
Private schema/table ownership, sharing, relation/column shape, active index and
every window's original mapping/plan/preparation timestamp are checked on recovery.

Opening and recording the original window commit atomically. The temporary
connection limit is two: the identity-checking child connection and serial
`pg_restore` connection. The database's template flag is temporarily false.
The bootstrap role must have actual owner and CONNECT authority. Every other
non-superuser LOGIN role must lack both effective CONNECT and owner membership.
Original role-seed verification keeps newly seeded customer roles NOLOGIN with
no copied source password. Existing unsafe login/membership admission fails before
mutation. Provider superusers remain an administrative trust boundary, requiring
independent provider isolation checks around the enclosing borrow.

No database ACL is changed, including its original NULL representation. PostgreSQL's
ordinary grant/revoke implementation writes an explicit ACL, so revoking and
regranting defaults would not restore the captured raw catalogue. See the
[PostgreSQL 16 ACL implementation](https://raw.githubusercontent.com/postgres/postgres/REL_16_STABLE/src/backend/catalog/aclchk.c).
Original encoding, locale/ICU rules/collation version, owner, tablespace, ACL and
scoped settings remain exact. Maintenance catalogue comparisons allow only the
specific admission/template/limit changes authenticated by the original window.
Ordinary preparation/verification retains its original strict catalogue checks.

After callback success, failure, cancellation or expired dispatch authority,
bounded cleanup first atomically disables connections and records `closing`.
It then verifies the complete original catalogue and role seed, requires every
child session to have drained, restores the original template flag/connection
limit and records the first closure timestamp. Cleanup does not terminate sessions.
A leaked or foreign session, role drift or another database's drift leaves the
selected database closed with its original window still owned; no closure receipt
is returned. Exact later recovery may finish after the independent cause is resolved.
The two-connection limit and ten-second cleanup bound live in `pkg/api/limits.go`;
they are internal protocol bounds, not new plan or billing allowances.

Live dispatch authority is checked before/after lock waiting, before opening,
at the opening commit boundary, around the callback and before returning success.
The original owned window permits close-only cleanup under the held lock even
when its dispatch context/lease expires. An uncertain lock closes the dedicated
connection. `CloseMaintenance` authenticates a fresh close-only borrower and
recovers the exact original window; it neither opens admission nor imports SQL.
Missing/damaged ownership is rejected without installation or repair. A lost
opening/closing commit reply supplies no usable result. Any retry of
`WithMaintenance` closes/observes its original window and rejects callback replay.
Terminal close-only retries verify the actual original catalogue/seed and return
the original completion time.

Existing closed templates are supported only with qualified original owner
rights and private admission. Open baseline databases and the bootstrap database
holding these journals still require separate closure/relocation protocols;
provider entries without sufficient owner authority fail unsupported. Every such
entry remains required by the complete immutable plan. None is omitted to claim
complete copy support. Additional verification access after uncertain imports,
final database globals/ACLs/owners, credential preparation/activation and provider
qualification remain required.

The APID import coordinator has not yet composed this window with its durable
child SQL pins and import dispatch/closure recovery. This increment supplies the
private PostgreSQL 16 primitive, not public one-command stage cloning. Public
database/object clone admission stays closed. Common-point source writer closure
and admission recovery, complete object/configuration coverage, independent data
verification, ownership retirement, production-preserving promotion/rollback and
native/provider acceptance remain required for the full workflow.

Verification: all 72 primitive contract roots pass without skips: 22 database
roots (15.224 s), 13 inventory roots (1.056 s), 22 archive roots (7.004 s) and
15 role/membership roots (5.204 s). The 12 new database roots cover NULL ACL and
zero-limit restoration, new databases/existing closed ICU templates, unauthorized
logins/owner assumption, failed/cancelled/expired dispatch, committed opening and
closing reply loss, crashed borrowers, leaked/foreign sessions, role/database
drift, damaged/shared/missing-index ownership, stale lock waiters, serialization
across databases, input/scope/borrower rejection and required unsupported provider
entries. The actual encrypted dump/stage/restore test preserves original object
ownership and verifies a stage-only write does not change its source data.

Qualification uses two independent local PostgreSQL 16 clusters and ordinary
CREATEROLE/CREATEDB workers. Fixture-only explicit role authority permits restoring
original object ownership; synthetic provider pins do not qualify a remote provider
or credential activation. Normal production builds for state, managed PostgreSQL
and APID, normal vet for all four primitive packages, and the actual 23-file SQLC
gate pass. Exploratory runs with a non-comparable test result, incorrect utility
boolean rendering, an unqualified fixture search path and empty libpq credentials,
and the green run preceding the active-window index/reply-loss cases are excluded.
No full-repository, state/APID test rerun, lint, PostgreSQL 14/15, live provider or
native KVM acceptance is claimed.

### Private imports bound to original database preparations (2026-10-04)

The private APID importer now consumes the first retained per-database SQL
preparation, its complete original database plan, and its original charged
archive reservation. Its target argument is an exact assertion against the
opened child receipt; callers cannot select a new database or rediscover one.
Metadata recovery uses existing child/role/database/bootstrap pins and matching
original age identities. It neither captures missing parents nor prepares or
recreates a database. The strict closed-catalogue verification seam remains
available for ordinary preparation verification, while maintenance recovery
opens metadata before quiescing an uncertain original window.

A new append-only migration adds three nullable digest columns to each import:
the exact child preparation ciphertext, complete database plan ciphertext, and
archive reservation. A CHECK requires the complete tuple or all NULL; a composite
foreign key retains the original child identity. First reservation validates all
parents and the exact child target under the same durable operation/target/archive
locks. Bound import reads, claims and execution records validate the original
child and its complete prerequisites at every boundary. An occupied import cannot
be re-encrypted, rebound or silently adopted. Rollback refuses every occupied bound
owner, including reservations and uncertain imports. Legacy all-NULL records
remain owned for their existing private ledger protocol; the maintenance importer
rejects them in every state. These columns are operational ownership in the clone
schema registry and do not become copied customer configuration.

For a new attempt, the worker authenticates and stages the original retained
archive before target SQL. It borrows the original bootstrap endpoint, verifies
the original closed preparation, and commits the sole durable import claim before
opening admission. The original import UUID owns the SQL maintenance window. The
bootstrap session lock spans opening, the nested child borrower, and closure. The
child borrower runs the real authenticated restore and closes all its connections
before maintenance restores original closed admission/configuration. Both child
and bootstrap provider postchecks, successful original closure and fresh durable
authority are required before recording execution. Lost reservation/claim replies
return no successful result and cannot authorize an unobserved dispatch.

An `importing` retry borrows only the original bootstrap and closes/verifies the
original window. Archive storage may be unavailable during this recovery. It never
fetches/stages the archive, borrows the child, opens admission or runs restore
again. It still returns an unavailable command outcome;
closure alone cannot determine whether SQL data committed. This also covers a
committed claim with no maintenance window: ownership stays uncertain and no new
window/import is fabricated. A recorded `executed` command is replayed only after
original window closure/catalogue verification and provider pre/postchecks; changed
admission, missing/substituted windows or failed placement cannot be bypassed by
stored command metadata. Original closure timestamps survive handoff. Leaked child
sessions leave admission closed with the window `closing`; after those sessions
exit, the same owner can finish closure without repeating restore.

This increment applies to qualified original closed, non-bootstrap database
preparations. Open provider/bootstrap entries remain required and unsupported by
this protocol. Ordinary pin/import authority still requires the actual durable
`capturing` phase. Recovery in compensation/retirement needs separately qualified
close-only lineage authority; mutation authority is not generalized to other
phases. Independent dataset equivalence/unknown-command verification access,
complete database globals/final ownership and credentials, ownership retirement,
common-point database/object writer closure and complete public clone orchestration
remain required. Public database/object clone admission stays closed.

Qualification passes 44 focused state/schema/prerequisite roots and 32 focused
APID roots, with vet enabled and no skips. Test-only AST overlays preserve all
546 state and 457 APID production Go files. The actual encrypted selected-database
export/stage/restore preserves original object ownership and demonstrates isolated
target writes; tests exercise committed reservation/claim/execution reply loss,
provider postcheck failures, lost opening/closing replies, close-only handoff with
archive storage unavailable, leaked child sessions, original-key recovery,
substituted prerequisites, legacy owners, changed phases/stale workers and executed
replay rejection after admission/window/placement changes. Empty migration round
trips and occupied rollback refusal include the new preparation foreign key.

The source and target are two independent private local PostgreSQL 16 clusters;
fixture SQL administrators permit original object ownership restoration. Provider
pins/postchecks are synthetic and do not qualify live provider authority or
credential activation. Normal production builds for state, managed PostgreSQL and
APID and the actual SQLC gate pass. The public-ledger fixture-root attempt, missing
schema registry/fixture updates, wrong-database journal assertions and regression
run preceding archive-outage recovery are excluded from final evidence. No full
repository test/lint, PostgreSQL 14/15, live provider or native KVM acceptance is
claimed. Owned test servers and their RAM volume are retired after qualification;
the pre-existing private server and reusable build cache are preserved.

### Separate access for independent database verification (2026-10-04)

A private `copydatabases.Receipt.WithVerificationAccess` protocol now opens a
separately owned inspection window after the exact original import window is
closed. It consumes the original complete preparation and source export plan,
original import UUID, and a distinct verification UUID. It does not infer that
restore ran or committed. This permits inspection after an uncertain command
outcome without adopting or redispatching the retained import owner. Public
clone admission remains closed; independent dataset comparison and durable
control-plane verification ownership are still required before worker wiring.

The dedicated `gregale_copy_database_verification.windows` journal binds every
row to the original preparation time and plan fingerprint, exact source/target
OIDs, original import UUID and first opening/closure timestamps. Its immutable
owner is distinct from import and provider/scope owners. All import parents must
be closed. One active verification window is allowed across the complete plan;
import and verification share the existing bootstrap session lock. Schema/row
privacy, column types, finite chronological timestamps and the exact active
index expression/predicate are checked before use. Missing/damaged journals,
changed parents, substituted owners or changed preparation bytes are conflicts;
close-only recovery never installs or repairs them.

Only a never-opened verification owner runs its callback. An existing window is
recovered close-only and returns conflict, including after loss of a committed
opening or closure reply. `CloseVerificationAccess` returns the first retained
closure timestamp after full original catalogue and role-seed checks. It leaves
the import journal and its timestamps unchanged. A successful `VerificationClosure`
attests only to restored closed admission/configuration; it is opaque and redacted,
and cannot attest to callback execution, matching data, final globals or readiness.
Unknown inspection outcomes currently require separately qualified durable retry
or retirement ownership; this primitive does not fabricate a new attempt.

Opening atomically retains ownership and temporarily admits the trusted worker
using the same centralized two-connection ceiling as import. Customer roles stay
NOLOGIN and other non-admin login/CONNECT/owner capabilities must remain isolated.
No database ACL is changed, preserving NULL ACLs. The bootstrap lock spans the
callback and bounded closure. Quiescing closes admission before full catalogue
and role checks; leaked child connections are never forcibly terminated and leave
an owned `closing` window. After the cause exits or original drift is resolved,
the exact owner can complete closure. Cancellation/authority loss uses the same
bounded cleanup timeout. Import dispatch/closure and strict preparation/create
readers reject every active verification owner, including a closing window whose
settings happen to equal its original two-connection baseline.

`VerificationTarget.WithReadOnly` authenticates the exact borrowed child identity,
checks fresh window/worker authority and provider placement, then runs inspection
inside a `REPEATABLE READ, READ ONLY` transaction. It rolls back before fresh
identity/provider/window checks and returning the borrowed connection. Callback
failures are sanitized; ended transactions, changed identity/read-only state,
cancellation, stale authority and failed provider postchecks return no successful
inspection. PostgreSQL read-only semantics protect ordinary inspection from data
writes; the bootstrap role remains a trusted worker capability, not a privilege
boundary against platform code that already has that role. The enclosing borrower
must close every child connection before the outer callback returns. A retained
access target cannot authorize reads after its original window closes.

This is required access infrastructure for a complete verifier. An ordinary
`pg_dump` archive comparison is insufficient: [PostgreSQL 16 documents that stored
materialized-view rows are not dumped and foreign-table contents require explicit
inclusion](https://www.postgresql.org/docs/16/app-pgdump.html). Complete original
stored-data coverage, external/foreign/extension resources, unambiguous catalogue
projection and bounded independent row comparison remain required. This change
introduces no equality or readiness proof based on command exit, row counts or
archive bytes. Open provider/bootstrap entries remain required and unsupported
by the closed non-bootstrap window protocol.

Qualification includes the full copydatabases contracts with vet enabled: original
archive export/stage/restore and isolated writes followed by separate read-only
inspection; zero limits, templates and NULL ACL restoration; write rejection;
unchanged original import receipts; owner/parent/privacy/index substitution;
failed/cancelled/stale callbacks; child/placement/transaction failures; leaked
sessions; role/unselected-catalogue drift; different-database serialization;
concurrent and stale waiters; and loss of committed opening/closure replies.
Focused APID import/preparation regressions and normal production builds qualify
compatibility; generated SQLC output includes the new fixed SQL source and gate.
Independent local PostgreSQL 16 clusters use ordinary CREATEROLE/CREATEDB workers
and fixture administrators. This does not qualify PostgreSQL 14/15, live provider
permissions, complete clone orchestration, full repository lint/test, or native
KVM acceptance. Owned qualification resources are retired after testing; existing
private infrastructure is preserved.

### Independent qualified stored-data comparison (2026-10-04)

The private `copycontents` package now captures an independent contents manifest
from the exact authenticated immutable source reader and compares it with actual
SQL data read through the separately owned target verification window. Its
opaque `Match` binds the original manifest fingerprint to the exact target pins.
This is contents evidence: source writer closure/native snapshot coverage,
complete DDL/globals/extensions, original archive/preparation/import ownership,
window closure, final credentials and stage readiness remain separate required
proofs. No public clone admission or APID dataset publication is enabled here.

The source manifest includes every required local stored user relation, including
extension-owned tables, inheritance/partition leaves, partition parents and
materialized views. `ONLY` prevents double counting inherited/partitioned data;
zero-column rows and empty/unpopulated materialized views retain explicit state.
Sequence inspection records `last_value` and `is_called`; PostgreSQL's internal
sequence WAL cache counter is operational, not copied logical state. Large-object
OID membership and logical byte streams are independently read with transaction
owned `INV_READ` descriptors, including objects larger than one read block.
Physical indexes/TOAST and built-in catalogues are not separate logical data
sets; values from TOAST are included through their owning user rows. Catalogue
metadata and large-object permissions/ACLs still require their separate complete
schema/global strategies. User data and private names never appear in ordinary
manifest, configuration, match, error or formatted output.

Reads use authenticated READ ONLY, REPEATABLE READ transactions and fresh
source/target identity, provider placement and durable-authority assertions around
data objects. Fixed transaction-local output settings make date/time, interval,
bytea, floats, currency and client encoding comparable without changing persistent
source configuration. `row_security=off` raises an error if policies would hide
rows; it does not grant a bypass privilege. [PostgreSQL documents COPY's type
output and escaping behavior and its row-security handling](https://www.postgresql.org/docs/16/sql-copy.html).
Only server-quoted SQLC-generated COPY commands execute; Go never builds SQL from
identifiers. Source capture rolls back and rechecks placement before returning;
target comparison consumes the existing verification transaction and never opens
admission, restores SQL, or rewrites data.

COPY text directly invokes type output, avoiding application-defined casts to
text. A reviewed builtin-output registry and recursively qualified enum, domain,
array, composite, range and multirange dependencies define this initial comparison
profile. Type/function identities and logical names/ordered columns are checked;
source relation and custom-type OIDs are not compared with target OIDs. Foreign
and temporary relations, SQL_ASCII, arbitrary extension/custom base output, and
unqualified object-reference types such as `regproc` return explicit private
coverage blockers. These are required strategies, not silently omitted objects.
`CoverageError` exposes a stable reason; its SQL identity is available only to the
owning worker for mapping to the authorized logical database resource. An
extension's other stored tables remain inventory input even when their types are
ordinary builtins. External writers/background resources still require complete
source closure and extension/provider qualification.

Every row is streamed into an HMAC over unambiguous canonical field/row framing.
NULL, empty strings, literal NULL markers, Unicode, escaped tabs/newlines and
zero-column rows remain distinct. Keyed row digests are externally sorted as a
multiset and streamed into a second HMAC with the exact row count. Duplicates are
retained; row order, heap layout, source/target OIDs and merge layout cannot rebase
the result. Equal counts, XOR/sum checksums and command exit status are never data
proofs. Row payloads never enter spools: only keyed 32-byte digests do. A bounded
binary merge uses immediately unlinked private files and releases every owned
file/directory on success, error or cancellation. Large objects use separate
keyed byte-stream digests and retained OID identities.

Structural caps live in `pkg/api/limits.go`: 65,536 relations/types/large objects,
1,048,576 catalogue columns, type depth 64, an 8 MiB digest chunk, 32 merge levels,
64 GiB of live digest data, 1 MiB large-object read blocks and ten-second bounded
capture cleanup. The existing 1 TiB archive bound limits streamed canonical data;
private catalogue/manifests use the existing 4 MiB inventory bound. Lower worker
budgets may be supplied; changing budgets does not change equality. Fixed small
merge buffers and filesystem metadata are additional bounded overhead. These
private limits are not storage entitlements. Durable reservations, charging and
worker placement for the extra manifest/spool work remain required before wiring.

The complete original source descriptor, comparison key, logical type/column
projection and contents are authenticated under an operation-scoped HMAC and
sealed under `gregale-postgres-copy-stored-contents-v1`. Private serialization
explicitly bypasses the source descriptor's ordinary redaction. Recovery consumes
the original source requirement and retained ciphertext/recipient; a current key
cannot replace an unreadable original manifest or its comparison key. Header,
source-role/OID/scope/inventory, recipient, fingerprint or ciphertext substitution
returns no manifest. The worker must retain and verify the first durable manifest
owner alongside its exact native/archive/preparation lineage; that control-plane
ledger and verifier integration remain pending. An uncertain restore may be
verified from actual matching data without inventing a successful command receipt.

The real independent-cluster qualification path captures typed rows and large
objects, seals/recovers the original manifest, performs encrypted custom archive
export/stage/restore, and independently compares target data inside the original
verification window. It covers duplicate multiplicity, zero-column/inherited/
partitioned rows, nested enums/domains/arrays/composites, escaped/private values,
sequence state, multi-block large objects, old-key handoff, and application-defined
casts that attempt to hide changed enum values. Changes to rows, duplicate count,
sequence state, materialized population and large-object bytes/membership return
no match. An uncompressed 256 KiB text value confirms actual TOAST storage is
present: comparison follows its owning logical row, excludes physical `relkind=t`
storage, and detects a one-byte value change after restore. Policy-filtered rows,
unreachable foreign data, unqualified extension
output, object-reference types, stale placement, changed SQL identities,
cancellation and exhausted byte/spool budgets return no captured proof and retire
owned resources.

A source materialized view whose stored rows differ from its current query is
explicitly exercised: pg_restore's refresh produces different contents and the
independent comparison rejects it. Complete support still needs a qualified
materialized-row copy strategy; this change prevents false completeness but does
not replace that strategy. Local PostgreSQL 16 qualification and the actual SQLC
and normal production-build gates do not qualify PostgreSQL 14/15, live provider
permissions, complete clone orchestration, or native KVM acceptance. The public
full database/object clone gate remains closed while those and the earlier full
scope requirements are unfinished.

### Original contents manifest ownership and recovery (2026-10-04)

`project_environment_clone_postgres_contents` now reserves private ownership for
each original SQL database before contents capture. Its `(operation, source
database, SQL database OID)` index binds the exact retained inventory ciphertext,
original archive owner/reservation and original reader owner/endpoint identity.
The reader identity includes its immutable scope, request time and endpoint birth
time; availability observations and cleanup may progress without changing those
pins. Foreign keys enforce the original inventory/archive/reader tuples. The
schema coverage registry classifies this control-plane ledger as operational;
these rows are not customer configuration copied into another stage.

New reservations and first capture publication authenticate the native capture
and an observed available reader under the operation lease. Account holds are
serialized with the existing database account lock. Structural caps in
`pkg/api/limits.go` are 4,096 contents owners and 1 GiB of reserved ciphertext per
account, with each reservation bounded by the existing ciphertext cap. Lower
worker limits may be supplied. A successful replay retains its original charged
bytes; failed reads, cancellation, lost replies, compensation and reader cleanup
do not release the hold. This bounds retained manifest ownership, not row-read
CPU, digest spool placement, storage entitlements or billing. Qualified contents
owner retirement and worker resource charging remain required before full wiring.

The first captured fingerprint, ciphertext and encryption recipient are immutable.
Equivalent re-encryption cannot overwrite them. A read rechecks lease authority
after all receipt locks; stale/expired workers cannot obtain private contents or
publish a result. Recovery uses retained parents without a current source SQL
connection or live reader. Original archive/reader identity substitution or
damaged ciphertext returns no recovered owner. Authenticated reader retirement
preserves the contents receipt and its quota charge. Downgrade is refused for any
owned reservation, including one whose read was never dispatched. The generated
migration is replay-safe and its empty-table downgrade/upgrade retains the same
columns and constraint shape.

The private APID contents worker recovers committed ciphertext before invoking a
trusted reader. A missing owner is reserved with the current openable recipient;
an existing reservation retains its original recipient across rotation. It seals
the independent manifest and authenticates its complete original private source
descriptor before storage. A reservation that observes a concurrent first capture
opens that capture without another source read. Lost committed responses recover
the original manifest and comparison key. Missing old keys, tampering, stale
handoff, foreign source descriptors and exhausted reservations return no manifest;
none causes a current-source recapture or replacement of the first ciphertext.

The PostgreSQL control-plane contracts exercise concurrent owners, exact first
ciphertext, handoff, stale/expired leases, account count/byte caps, original parent
substitution, reader retirement, and actual migration round-trip/downgrade refusal.
The worker contracts use actual independent contents capture in a selected local
SQL database, with synthetic owned provider receipts and borrowed connections.
They exercise record/reservation reply loss, original-key recovery, post-read
provider failure, raced capture recovery, cancellation and substitution. Store
fixtures separately own opaque ciphertext; those tests alone do not authenticate
customer data. Existing inventory/archive/import/preparation regressions and the
schema coverage gate remain part of focused compatibility qualification.

No live source reader is installed by this private callback seam. Complete owned
reader composition, target verification ownership/publication, original writer
closure/native point coverage, stored materialized-row copying, all remaining
schema/globals/extensions/data strategies, provider qualification, ownership
retirement/metering and the complete stage coordinator remain required. Normal
production builds, local PostgreSQL 16 and actual SQLC checks do not qualify the
full repository, PostgreSQL 14/15, paid providers or native KVM acceptance. The
public full database/object clone gate remains closed.

### Owned reader composition for original contents (2026-10-04)

The private APID contents path now composes the original manifest reservation
with the retained provider reader. Captured manifest recovery still happens
before this path: it needs no provider connection, current source definition,
creation admission or spool directory. A missing manifest uses its original
charged owner and encryption recipient, and derives a request from the exact
retained native snapshot, adopted capture and observed reader. The selected SQL
database and authenticated role come from the original immutable export plan.

During capture, the worker rechecks that owner's original inventory ciphertext,
archive reservation, reader identity, recipient, bytes and creation time. It
authenticates the exact provider reader before borrowing SQL, around transaction
ownership and every data object, and after the provider's final SQL/placement
postchecks. Each provider lookup is surrounded by durable lease and original
request checks. Handoff, cancellation, unavailable/replaced input, a concurrent
first manifest or failed postcheck returns no new manifest. Actual Capture owns
its read-only repeatable-read transaction and private digest spools; the provider
owns and closes the borrowed SQL connection. Failures retain the original charged
reservation and native inputs for recovery and separately qualified retirement.

The focused local contracts use actual selected PostgreSQL 16 data with synthetic
owned provider receipts. They exercise committed response loss and original-key
handoff without another source read, pre-read substitution, authority loss during
actual row capture and after successful provider postchecks, concurrent first
publication, and read/sort budget exhaustion with closed SQL and empty spools.
These checks do not qualify live provider permissions or PostgreSQL 14/15.

This is private composition, not complete stage coordinator wiring. Repeated
provider/receipt checks are bounded by the worker lease and provider deadlines;
production work admission, digest spool placement and CPU/storage charging still
need qualification. Target verification ownership/publication, original writer
closure, complete schema/globals/data strategies, stored materialized-row copying,
retirement/metering and all other stage requirements remain pending. The public
full database/object clone gate remains closed.

### Durable target contents verification (2026-10-04)

The private target verification worker now compares actual qualified logical data
to the original retained source manifest. It never dispatches another restore or
recaptures current source data. Verification has its own immutable owner, bound
to the captured contents owner and first ciphertext, original import dispatch and
start, child SQL pins and preparation, archive reservation, target fingerprint,
scope, encryption recipient and held byte budget. Reads and mutations authenticate
those parents and recheck the worker lease after receipt locks. The schema registry
classifies the private ledger as operational. It grants no catalogue readiness.

The state sequence is `reserved -> verifying -> compared -> verified`. A first
claim is durable before target SQL access. The native journal opens at most one
verification window for that original database and import. The worker borrows the
exact selected child, owns a read-only repeatable-read transaction, compares the
original typed logical rows, sequences and large objects, rolls back, and completes
the child's provider postchecks. It then seals and stores the first match while
that original native window remains open. Provider placement and durable authority
are checked around data reads and provider lookups. Private digest spools and child
SQL connections are closed on success and failure.

The encrypted comparison envelope binds both SQL database OIDs, import and
verification owners, original native opening time, scope, manifest and target
fingerprints. Its MAC uses the original manifest's private comparison key; age
encryption and plausible public metadata alone cannot invent a data comparison.
Authenticated opening produces an opaque retained-match capability bound to the
exact first ciphertext. A zero capability, a foreign native closure or equivalent
re-encryption cannot publish `verified`. Native closure must authenticate the
original preparation, both owners and opening, preserve the first SQL closure
time, and complete bootstrap provider postchecks. Only then is the control-plane
verification timestamp recorded. Native and control-plane timestamp chains are
checked separately; a native SQL timestamp is not treated as that worker's local
wall clock.

The envelope is capped at 8 KiB and ciphertext at 16 KiB in `pkg/api/limits.go`.
Each already charged contents owner can hold exactly one verification owner, so
the existing 4,096-manifest account ceiling bounds retained comparison ciphertext
at 64 MiB. Parent foreign keys prevent release of the contents hold while this
owner exists. This cap is retained proof storage only; it grants no additional
CPU, row-read, digest spool, object-storage or billing entitlement. The first
recipient and byte reservation remain immutable across handoff and rotation.
Missing old keys and damaged parent/proof data fail without a replacement capture.
Any owned reservation prevents downgrade, including an undispatched one. Empty
downgrade/upgrade qualification removes dependent children in reverse order and
restores their original columns and constraints. The new migration is replay-safe.

A lost committed comparison response recovers the first `compared` ciphertext and
performs close-only native recovery. A lost closure response recovers `verified`
with the original native and control-plane times. Neither recovery reads source
or target data again. A lost claim response can make the first native comparison
only if no SQL window was ever opened. An uncertain original import whose actual
data matches can be verified after its native admission is closed; its import
state remains `importing`. Data equality does not manufacture a restore-execution
receipt or mark that dispatch `executed`.

Local qualification uses real PostgreSQL 16 source data, an encrypted `pg_dump`
archive and restoration into an independent target cluster, with synthetic owned
provider receipts. It covers lost reservation/claim/comparison/closure responses,
lost native opening/closure responses, original-key handoff, uncertain imports,
actual row differences, provider postcheck failures, data/sort budget exhaustion,
lease handoff and cancellation during target reads, ciphertext/parent substitution,
zero/foreign closure capabilities, concurrent ownership, expiry while waiting for
a receipt lock, actual migration downgrade guards and the schema coverage gate.
Opaque state ledger fixtures qualify ownership only, not data authentication.

Failed comparisons before durable `compared` evidence close their original native
window and retain the charged `verifying` owner. Replaying that window is close-only
and fails; it never performs another comparison. Automatic retries still require
qualified control-plane attempt history, new-owner admission and retirement under
production budgets. Reopening an old window or redispatching its import is
not an allowed shortcut. Fully closed source writers, a common configuration and
data cut, complete schema/globals/data strategies, stored materialized-row copying,
final authority and settings, provider isolation, PostgreSQL 14/15, retirement and
metering, object copying and the complete stage coordinator remain pending. The
public full database/object clone gate remains closed.

### Bounded native verification retries (2026-10-04)

Native verification now supports a separate new attempt after authenticated
closure of its predecessor. The original verification and import journals retain
their first owners, rows and timestamps. Additional attempts use the private
`gregale_copy_database_verification_retries` namespace. Its table stores the exact
source/target OIDs, preparation fingerprint and time, original closed import
owner and opening/closure, new owner and ordinal, predecessor owner and exact
opening/closure, and this attempt's first opening/closure. Retained history is
validated as a consecutive chain; gaps, forks, reused owners, changed bindings or
damaged schema/permissions cannot become an access or closure capability.

`PostgresCopyVerificationAttemptsMax` caps the total at three, including the first
window. Thus there are at most two additional native history rows per original
database. The private retry API requires an opaque, authenticated predecessor
closure bound to the same preparation and import. It admits only the immediate
next ordinal and a new owner. The shared bootstrap session lock and both journal
checks serialize first and retry windows across all databases in that target.
Concurrent owners for one predecessor cannot both run their callbacks. Owner
reuse from another database's import, first window or retry is rejected before
opening admission. The original database configuration and ACL remain preserved.

A retry borrows the same opaque verification target and owns the same read-only
repeatable-read transaction as the first attempt. Data comparison and sealed
match authentication still bind the exact new owner and native opening. Successful
closure is separate from a data match. Failure/cancellation/handoff quiesces and
closes the selected new window; a leaked child session is not killed and prevents
closure until its borrower closes it. An existing owner is recovered close-only
and returns conflict from the callback API. Lost opening and closure responses do
not cause another data read. Close-only retry recovery authenticates the asserted
current and predecessor owners from the retained native chain, preserving the
first committed opening and closure times. A missing row yields no closure and
does not itself grant opening authority.

Ordinary preparation/create/import readers authenticate the complete original
and retry history. They reject any active or quiescing attempt, including a
quiescing catalogue whose settings already equal the original closed database.
An older verification owner cannot supply a publishable closure while another
attempt owns active access. The first journal's shape is unchanged; no foreign
key is added to it, since PostgreSQL's internal reference triggers would change
its qualified private shape. Retry parent identity is authenticated from both
journals under their shared lock. All install/read/mutation SQL is generated via
SQLC; the generation check includes the additional protocol file.

Local PostgreSQL 16 qualification includes real encrypted archive restoration
and independent contents comparison during a new attempt, exact original history,
read-only semantics, opaque predecessor/closure binding, a third-attempt ceiling,
stale/foreign parents, concurrent owners, cross-database owner reuse and access,
lost native opening/closure responses, failure/cancellation/authority loss, leaked
child recovery, active/quiesced entry fencing, and damaged history/permissions.
This is native protocol qualification. Control-plane failed-attempt recording,
durable retry intent, ciphertext reservations, CPU/spool/billing admission and
retirement, and APID/coordinator composition are still required before enabling
automatic retries. A native closure alone cannot justify retrying a compared or
verified owner. Mixed-version reader rollout also needs qualification before
production wiring. Provider isolation, PostgreSQL 14/15 and every remaining full
stage requirement remain pending; the public full database/object clone gate
remains closed.


### Durable verification failure and retry admission (2026-10-04)

The control plane now retains closed unmatched attempts in the subordinate
`project_environment_clone_postgres_verification_attempts` ledger. Its first row
records the original owner's exact native opening and closure, target SQL OID,
original recipient and reservation, and control-plane failure time. Recording
this row requires the original opaque preparation and an authenticated native
closure for that owner and ordinal. A zero, foreign or metadata-only closure
cannot admit a retry. The original verification remains immutable in `verifying`;
its row, timestamps and original manifest/import/child SQL pins are preserved.
Once failure history exists, original claim, comparison and closure mutations
are fenced. `failed` means closed without durable matched evidence, rather than
an attestation that data is equal or that the original import executed.

Each retry reserves a new owner before claiming dispatch. It binds the original
scope, contents ciphertext and manifest fingerprint, original import owner and
start, child SQL pins, database plan, archive reservation and physical target
fingerprint through its retained parent. The next ordinal stores its immediate
failed predecessor owner and exact native opening/closure. The table's ordinal
ceiling and self/parent foreign keys retain the consecutive lineage; every read
also authenticates the complete chain, timestamps, recipient and byte holds.
Operation and parent locks serialize competing owners. Lease token/revision and
the control-plane clock are checked after locks, in SQL mutations, and before
commit. Handoff retains the original owners and reservations. Reads remain
available for authenticated compensation; new admission and mutations require
capturing state and a prepared target.

A compared or verified owner cannot become failed or authorize another attempt.
A committed comparison whose response was lost therefore recovers its first
ciphertext, rather than being interpreted as retry permission. New matched
ciphertext is capped by that attempt's immutable hold and binds its owner, native
opening, original import, manifest and target. Verified publication requires an
actual authenticated retained match and exact opaque native closure for the
current ordinal. Existing proof and closure responses are idempotent and preserve
first timestamps; metadata envelopes alone cannot publish verification.

The maximum remains three total attempts, including the original, with at most
two new 16 KiB proof holds per charged contents owner. The existing 4,096 contents
owner account ceiling and restrictive parent foreign keys bound original plus
retry proof holds at 192 MiB. The derived ceiling is named
`PostgresCopyVerificationBytesPerAccountMax` in `pkg/api/limits.go`. The first
failed history row reuses the original reservation and does not duplicate its
ciphertext charge. This is retained proof storage admission only. It grants no
CPU, row-read, digest spool, object-storage or billing entitlement; native history
and all held proof/parent storage still require qualified retirement.

Local PostgreSQL 16 qualification includes concurrent reservation and claim,
immutable owner/key/budget and first ciphertext, changed parent/predecessor
rejection, stale leases and expiry while waiting on an attempt lock, the total
attempt ceiling, actual migration replay/empty round trip/owned downgrade guards,
and complete clone schema coverage. APID integration contracts use actual source
contents, an encrypted pg_dump archive restored in an independent cluster,
a failed child provider postcheck, authenticated close-only recovery, two newly
owned native attempts, successful independent data comparison and exact current
closure. The successful closure cannot be reused as failure/retry evidence;
retained original history and import dispatch are unchanged. Provider receipts
remain synthetic fixtures, not paid provider permission qualification.

These interfaces and composition contracts do not yet wire automatic APID worker
or stage coordinator retry dispatch. That worker still needs durable failed-owner
recovery, exact never-opened versus uncertain native dispatch classification,
original-key handoff, current-attempt provider checks, CPU/spool/billing admission
and complete cleanup. The original private worker remains first-attempt only.
Mixed-version rollout, PostgreSQL 14/15, provider isolation, the common config/data
cut and all source writer closure, complete data/schema/globals strategies,
final authority, object copying, full coordinator and production-preserving
promotion/rollback remain required. The public full database/object clone gate
remains closed.

### APID owned verification retry worker (2026-10-04)

The private `projectEnvironmentClonePostgresVerificationWithRetries` worker now
composes original verification, durable failed-attempt history, new-owner
reservation/claim and the native retry protocol. Each invocation makes at most
one new target comparison. A failed comparison returns its error after fresh
close-only recovery and, when lease/key/provider authority remains valid,
recording the exact native closure as failed. Subsequent invocations select the
retained head and reserve the next distinct owner. The original import dispatch,
source manifest, preparation, physical target, first owner and closed history
remain preserved. The total attempt ceiling is enforced by the control plane and
native protocol; exhausting it cannot create another SQL window or data read.

An original undispatched reservation or lost claim response resumes its original
first dispatch through the already qualified first-window protocol. An original
SQL window whose opening response was lost is recovered and closed without a
comparison, then retained as failed before any next owner is admitted. Existing
retry intent is inspected close-only first. A missing retry row is reported only
after complete bootstrap provider postchecks succeed. The worker separately
recovers the actual opaque predecessor closure, binds its ordinal and exact
opening/closure to retained failed history, and supplies that capability and the
fresh claimed owner to native first dispatch under the shared bootstrap lock.
Missing-row metadata alone never grants opening authority. A held retry window
is closed and retained as failed without re-running its callback; another
invocation may admit its successor.

Original and retry comparisons share a worker helper. It requires the actual
native access identity for the expected ordinal, verification owner and original
import, and the pinned SQL target. Borrowed child access uses the native read-only
repeatable-read helper, original retained manifest, fresh parent/lease/native
and provider placement checks, rollback and complete child provider postchecks.
Only then is its sealed match persisted while the native window remains open.
Each authorization checks the original owner, complete attempt history and exact
child SQL pins. After comparison publication it expects the new retained state.
Exact current native closure, bootstrap provider postchecks and final ownership
checks precede verified publication. Every failing worker path returns zero
proof metadata, including a store that returns an already committed row with an
error.

Recovery re-reads durable state before recording failure. Lost committed match
and closure responses therefore recover their first ciphertext and timestamps
close-only, with no source/target data read, import redispatch or new owner.
Compared and verified owners remain ineligible for failed-attempt admission.
Handoff retains the held recipient and requires the original keys for manifest,
preparation and matched proof recovery; changing the configured current recipient
cannot replace retained ciphertext. Cancellation or lease loss during reads
quiesces/closes native access but prevents control-plane publication. A later
fresh lease records its exact closed unmatched owner, and a subsequent invocation
can admit a new bounded attempt. Damaged manifests, ciphertext, original parents
or native lineage cannot become verified proof.

Local PostgreSQL 16 contracts exercise real encrypted archive restoration and
independent original-manifest comparisons, successful original/retry replay,
uncertain original import state, all original/retry reservation/claim/match/
closure response losses, lost failed-attempt publication, committed native
opening/closure reply losses, actual row differences and read-budget exhaustion,
provider failures including a missing row before failed bootstrap postchecks,
original-key rotation/handoff, damaged retained proof/parents, and cancellation
or handoff during actual retry reads. Original first-worker and native/store
composition contracts remain included. Provider receipts are synthetic owned
fixtures; this qualification does not establish paid-provider permissions.

The full stage coordinator still requires production CPU/row-read/spool/billing
admission, dispatch/backoff policy, source writer closure and a common config/data
cut, full schema/globals/data strategies and final authority, durable retirement,
object copying, mixed-version rollout, PostgreSQL 14/15 and provider isolation,
and production-preserving promotion/rollback. This private worker publishes only
subordinate verification evidence. The public full database/object clone gate
remains closed.

### Durable verification read credits (2026-10-04)

The control plane now retains an aggregate planned read reservation per original
verification owner and immutable debits for its consecutive native attempts.
Reservation must precede the first claim: an original owner that has already
started, failed or compared without a hold cannot receive retroactive credits.
The reservation authenticates original contents, import, database preparation,
physical target, scope and all retained attempt history. Existing reservations
recover their original identity, caps and creation time; they cannot expand or
reset their consumed credits.

Account admission locks the operation, account and then child ownership rows.
It charges every retained aggregate reservation, including uncertain or failed
work. The existing 4,096 contents-owner ceiling also bounds reservation count.
`PostgresCopyVerificationReadBytesPerDatabaseMax` allows at most three 1 TiB
attempts, while `PostgresCopyVerificationReadBytesPerAccountMax` limits aggregate
planned read holds to 128 TiB. These are temporary structural safety ceilings in
`pkg/api/limits.go`, separate from storage entitlements and monetary billing.
Callers may choose lower count and byte limits. Replaying a charged reservation
does not count it twice.

A new debit requires the current claimed verification owner and the next
consecutive ordinal. Original dispatch requires no failed history; retries must
be the latest claimed subordinate owner. Each debit consumes its complete planned
maximum before dispatch, up to 1 TiB, and must fit the aggregate remaining credits.
Its sort memory and disk caps must fit the original reservation and the existing
8 MiB memory and 64 GiB disk bounds. Lost debit responses recover the exact first
owner, quantities and timestamp, including after proof advancement or closure.
Changing those values, skipping a debit, retroactively charging an older failed
owner or spending beyond the retained aggregate is rejected. No uncertain debit
is refunded. Lease authority is checked again after lock waits and before commit;
failed calls expose no budget metadata.

Restrictive foreign keys retain the original verification and exact retry
owners. Budget and debit reads re-authenticate their parents, account/project,
consecutive ownership, time ordering and aggregate arithmetic. Empty downgrade
and replay are supported; any owned reservation prevents destructive downgrade.
Both tables are explicitly operational in clone schema coverage. The debit table
uses `project_environment_clone_postgres_verification_read_debits` to stay within
PostgreSQL's 63-byte identifier limit.

Local PostgreSQL 16 contracts qualify concurrent reservation/debit and immutable
replay, retained charges through three closed attempts, aggregate exhaustion,
fixed sort caps, legacy/advanced/unknown-dispatch refusal, corrupt parents and
ledger rejection, lease handoff/expiry after a budget lock, migration replay,
empty round trip/owned downgrade guards and complete clone schema coverage.
These ledger tests use explicit opaque ownership fixtures. The existing APID
contracts separately qualify actual native closures and data comparisons.

This foundation does not yet wire the private verification workers to these
reservations. Production readers must be fenced during rollout and every new
comparison must consume the corresponding immutable debit. Host/CPU admission,
actual aggregate spool capacity, placement, backoff, measured usage, billing and
qualified retirement remain required. The full stage coordinator, common
config/data cut and source writer closure, complete schema/data/globals and final
authority, object copying, provider isolation and PostgreSQL 14/15 qualification,
and production-preserving promotion/rollback remain incomplete. The public full
database/object clone gate remains closed.

### Verification worker read admission (2026-10-04)

Original and retry APID verification workers now consume the durable read-credit
ledger. The original worker reserves up to three times its normalized per-read
maximum before claiming the first owner. Existing holds keep their original
read and sort caps. Workers require the optional private budget-store capability;
a store without it cannot dispatch verification SQL or read target data.

Native `WithVerificationAccessAdmitted` and
`WithVerificationRetryAccessAdmitted` invoke a required admission callback only
after authenticating the never-opened owner, closed import and exact retry
predecessor under the shared bootstrap lock. The callback commits that owner's
planned debit before native SQL opening. Fresh authorization follows admission
and surrounds opening, read-only child comparison, provider postchecks and proof
publication. Existing windows recover close-only without invoking admission or
comparison, preventing retroactive funding of uncertain legacy work. The older
native primitives remain private composable capabilities; production rollout
must fence every older data-reading worker before relying on this policy.

The admission helper authenticates the original held prefix and exact successful
store extension. A committed debit whose response was lost retains its complete
planned charge without opening a native window. A subsequent fresh worker recovers
its first read/sort quantities and timestamps, uses those caps for the actual
comparison and does not debit again. Limits configured on a later worker cannot
replace a held debit. A newly selected attempt must fit the original remaining
aggregate and sort caps. Quota denial leaves it claimed but never opened, allowing
a subsequent bounded dispatch of that same owner after the caller selects limits
that fit. Exhausted or failed reads retain their debits; no failure, cancellation,
response loss or handoff refunds them. Ledger quota rejection is mapped to the
native protocol's stable managed-PostgreSQL quota error.

Every worker authorization also re-authenticates its held ledger. Changed scopes,
parents, debits or aggregate arithmetic prevent comparison/proof publication.
Legacy matched proof with no budget may still recover its actual retained match
and native closure without data access or reader configuration. An unmatched
legacy owner may recover its exact closed native failure, but cannot receive a
retroactive hold/debit or authorize a newly owned retry. Close-only proof recovery
spends no new credits and accepts an absent reader configuration.

Local PostgreSQL 16 qualification uses actual encrypted archive restore between
independent clusters and original-manifest data comparison. It covers lost
aggregate/first-debit/retry-debit responses, debit-before-opening assertions,
changed limits after handoff, immutable matched replay, aggregate and sort cap
rejection before SQL opening, charged failed attempts, unmatched and matched
legacy recovery, missing private store capability and ledger corruption during
actual reads. Existing original/retry worker and native/store composition
contracts also retain their gates for keys, provider failures, cancellation,
uncertain import, native response loss and comparison/closure publication.
Provider observations remain synthetic fixtures; paid-provider permission
qualification is still pending.

This wires planned target-verification read credits, not complete production
resource admission. Source capture admission, CPU/host placement, aggregate spool
capacity, backoff, measured usage, billing and qualified retirement remain
required, alongside the common config/data cut and source writer closure, full
schema/data/globals and final authority, object copying, PostgreSQL 14/15 and
mixed-version qualification, full coordinator and production-preserving
promotion/rollback. The public full database/object clone gate remains closed.

### Shared contents spool admission (2026-10-04)

Private source-contents capture and original/retry target verification now share
an explicit worker-owned `copycontents.ReadPool`. The server supplies one pool
across operations and accounts. Per-attempt configuration cannot substitute
another pool; every authorization authenticates that configured owner again.
Source capture reserves before provider placement or SQL borrowing. Verification
reserves only at the authenticated never-opened admission point under the native
bootstrap lock, before a new read-credit debit and SQL opening. Capacity refusal
leaves the claimed owner never opened and spends no new debit. Once capacity
returns, that same owner may dispatch under a fresh lease. A recovered debit
selects its original read and sort caps before physical admission.

The pool explicitly bounds simultaneous readers, aggregate sort memory and
aggregate sort disk. `pkg/api/limits.go` caps these at two readers, 16 MiB sort
memory and 128 GiB sort disk per private worker, with at least 1 GiB filesystem
free-space reserve. Operators must supply explicit limits and may lower the work
caps. Reservations charge complete planned sort caps against aggregate counters
and actual available filesystem space. Existing physical consumption is also
retained in this conservative admission check. These bounds cover sort work;
they are not total process/PostgreSQL RSS, a CPU quota, storage entitlement or a
monetary allowance. VM instance admission remains owned by schedd and vmmd.

A private directory owned by the worker UID and a persistent non-symlink lock
marker have one exclusive OS-locked owner. A second process or path alias cannot
start independent accounting for that directory. The marker must never be
unlinked, and every read and sort flush/merge rechecks the retained directory and
marker inode identities. Actual sort output checks available headroom before
each run or merge. This is a local spool policy, not a reservation against other
filesystem users; they can cause later work to fail its headroom check. All copy
contents work on a node must use the configured shared directory. Deployment
still needs to establish that owner and prevent older workers from bypassing it.

An opaque reservation binds the exact normalized configuration. It cannot be
expanded, reused by another worker invocation or fund parallel contents readers.
The worker retains capacity through read rollback, sort descriptor cleanup,
provider postchecks, native closure and verification publication. Early release
while a contents reader is active revokes further access but retains the capacity
until its sort cleanup ends. Closing the pool while reservations remain is
refused. Process exit closes unlinked digest descriptors and releases the OS
lock; empty private sort directories may remain, without retained row data.
Transient capacity release does not refund durable verification read debits.
Retained manifest and matched-proof recovery remains close-only and requires no
reader configuration or new physical reservation.

Local contracts exercise aggregate concurrency/memory/disk refusal, private
directory and marker policy, aliases and a competing process, process-exit lock
recovery with a real unlinked sort descriptor, immutable configuration, released
and shared-capability refusal, free-space exhaustion and release during a read.
PostgreSQL 16 contracts use real source contents and encrypted archive restoration
between independent clusters. They cover source refusal before provider/SQL
borrowing, original/retry refusal before debit or native opening and resumption of
the same owner after handoff, missing/substituted pool refusal, held capacity
during actual reads and provider postchecks, changed spool identity during reads,
and the existing manifest/verification ownership and recovery contracts. Provider
observations remain synthetic; paid-provider permissions are unqualified.

This supplies shared local contents-spool admission to the private workers. The
public full database/object clone gate stays closed. Production worker bootstrap,
CPU enforcement and host placement, archive/import/object work admission, source
read credits, dispatch/backoff, measured usage/billing and durable retirement
remain pending, as do the common config/data cut and writer closure, complete
schema/data/globals and final authority, PostgreSQL 14/15 and mixed-version/provider
qualification, full coordinator and production-preserving promotion/rollback.

### Resumable PostgreSQL data work composition (2026-10-04)

`processProjectEnvironmentClonePostgresData` composes the private archive,
contents-reader, database-preparation, import and verification workers for one
original projected database export. It authenticates the selected OID and frozen
source scope, then uses existing durable ownership to select the next step.
Archive retention, source-contents capture, preparation and import each advance
one step per invocation. The caller can checkpoint/relinquish its operation lease
between steps. No second progress ledger or publication state is introduced.
Successful verification returns only the exact current verified subordinate
owner for the expected scope/OID and bounded attempt.

Later ownership takes precedence over producer configuration. Existing
verification runs its qualified original/retry recovery directly. A started
import first recovers the original preparation and archive identity, closes its
exact native maintenance window under full provider checks, and only then invokes
independent contents verification. This recovery does not need an archive driver,
export/import tools or scratch configuration. A retained verified or compared
owner also recovers with no reader configuration. Earlier steps never recapture
source contents or redispatch an original archive import merely because a new
worker has different configuration.

Import close-only work reads existing ownership and cannot reserve or dispatch a
missing or undispatched import. Its successful result is deliberately an empty
command receipt. An actual closed uncertain import may be independently verified,
but closure does not assert that a restore command completed. The original
importer retains its stricter command-receipt semantics. Both paths bind import
identity to the original archive receipt, physical target and child preparation;
closure and complete provider postchecks precede new verification admission.
Failures return no progress or proof metadata, including lost committed replies.

Local PostgreSQL 16 contracts drive real encrypted archive export, original
source-contents capture, native preparation, restore and independent verification
with lease handoffs between steps. They qualify executed and uncertain imports,
recovery without producer/storage/tool configuration, immutable verified replay,
lost committed match recovery, failed bootstrap postchecks before target reads,
close-only recovery without a command receipt, missing/reserved import refusal
before SQL and stale-lease refusal. These fixtures begin with qualified retained
snapshot-reader/export and target-role/database-plan inputs. Provider observations
are synthetic and do not qualify paid-provider permissions.

The durable coordinator already runs in APID and polls retained clone intent.
Its data-bearing capture path still returns `errCloneCheckpointUnavailable`
until the common configuration/data point and writer closure are secured. This
composition is a private data-work entry point; it is not yet installed in that
coordinator or a separate bounded production process. CPU/host placement and
archive/import/object resource admission, source read credits, metering/billing,
retirement, complete schema/data/globals and final authority, object copying,
PostgreSQL 14/15 and mixed-version/provider qualification, graph publication and
production-preserving promotion/rollback remain required. The public full
database/object clone gate remains closed.

### Dedicated private APID clone worker (2026-10-04)

`apid --clone-worker --config /etc/faas/apid.toml` now has a separate boot path
that loads the same intent owner and durable coordinator without opening API,
advisory, bridge or metrics listeners. It starts no provider reconciler, mail,
status evaluator or notification subscriber. The optional generated
`faas-apid-clone-worker.service` runs as `faas-apid` in `faas-cp.slice` with
`MemoryMax=1073741824`, `MemoryHigh=768M`, `CPUQuota=100%` and `TasksMax=64`.
Those hard bounds cover the process and inherited subprocesses. The process
also sets `GOMAXPROCS=1` and `GOMEMLIMIT=768MiB`. The hard limits are declared in
`pkg/api/limits.go`; they do not admit provider PostgreSQL compute or count as
customer storage/billing entitlements. The existing parent slice ceiling still
governs total control-plane memory.

Boot requires a non-root Linux process in the exact cgroup-v2 leaf
`/faas-cp.slice/faas-apid-clone-worker.service`. It reads the kernel's actual
`cpu.max`, `memory.max` and `pids.max`, rejecting unlimited/missing/malformed or
wider caps. Membership is checked again after reading those limits. Kernel
authority and the one OS-locked private contents pool are checked before each
durable queue claim; contents read reservation and active read authorization
also recheck them. Losing that authority stops this queue loop or rejects the
read. This is a host boundary, not a replacement for native SQL ownership,
provider placement checks, durable read debits or common source checkpoints.

The worker requires an authenticated fleet identity/recipient pair and HMAC
credential before installing any key accessors. Current and previous host
identities remain available for original ciphertext recovery. Its systemd
credentials omit sessions and log-archive credentials. Its only writable host
path is the private `0700` spool at `/var/spool/faas/apid-clone-worker`.
`ReadPool.CheckForWorker` checks actual directory/marker identity and the free
space reserve without allocating a reader or durable read credit. The normal
API process keeps its existing coordinator for configuration-only work and
has no private contents pool.

The Ansible role ships the unit and private spool but does not enable or start
the optional worker. Existing active installations use `try-restart` after unit
updates. Optional credentials include its previous host identity; the object
storage role projects the same provider configuration into both APID modes
and refreshes active workers when registry/credentials change. PostgreSQL pool
capacity now includes four worker connections: the declared control-plane
budget is 46, including optional data planes. The existing admission calculation
therefore requires 170 connections for a two-compute-node fleet and 620 for a
twelve-node fleet, including its rollout/operator margin.

Local verification covers actual private pool ownership checks and kernel-file
fixtures for finite bounds, arithmetic overflow, legacy/foreign/moved cgroups,
missing controls and cancellation. It proves rejected admission precedes durable
claims and new/active reads, empty queues beat the owned loop, fleet rotation is
retained and failed key loads do not partially replace accessors. Generated
unit round trips/diff, provider/credential delivery, pool capacity and existing
configuration coordinator regressions are qualified separately from the 38
real PostgreSQL integration roots for the preceding data-work composition.
Native Linux systemd cgroup/process acceptance remains outstanding.

This boot path is installed for the existing durable coordinator. The new
PostgreSQL data-work composition still needs the common checkpoint and final
database/global authority before it can be installed there. Archive/import and
object admission, source read credits, measured metering/billing and owned
retirement also remain required. Enabling this private service does not enable
public full clones. PostgreSQL 14/15, mixed-version and paid-provider
qualification, complete configuration/object coverage, graph publication and
production-preserving promotion/rollback remain in the complete contract.


### Provider service for native PostgreSQL admission closure (2026-10-04)

The managed PostgreSQL service now exposes the optional private
`CheckpointConnectionClosureProvider` capability. Closing consumes the exact
operation owner, source dataset, authenticated ready maintenance owner and
selected database names. A separate observation consumes the same selection
and performs no installation or close dispatch. Backend fingerprint, region,
captured specification and separate maintenance/barrier owners are validated
before provider IO. Ownership recovery continues when provisioning is disabled.
The selection is bounded at 1,024 databases by
`api.PostgresCheckpointDatabasesMax`; oversized or invalid names/sets are refused
before IO and never truncated. PostgreSQL identifier lengths are measured in
bytes. Caller selection and returned database evidence have independent slices;
ordinary JSON and formatted output redact the private identities and names.

The Neon adapter uses one direct, verify-full connection to the ready private
maintenance database. It independently rechecks the captured endpoint/host and
major version after connecting and after native work. The original maintenance
owner, database OID, owner OID, bootstrap marker, SQL role and major version are
authenticated before dispatch and after observation. Existing abandonment and
terminal observation share these checks. A failed connector closes any pool it
returned and sanitizes connection errors. Cancellation or any failed postcheck
returns zero evidence, including after an actual closure committed; durable
source recovery authority must remain held for the same owner.

A valid observation requires the exact sorted database set, unique nonzero
OIDs, original owners, a finite PostgreSQL-precision closure time, nonnegative
session counts and a consistent drained flag. Existing sessions can continue
writing after admission closes. Closure retries recover the original timestamp,
OIDs and original connection flags; an observation cannot adopt another set or
owner. Released/abandoned records cannot supply closed admission evidence.
Neither `ClosedAt` nor an empty session count chooses a common capture point or
attests complete source/background writer coverage.

The data-bearing capture gate remains closed. The coordinator still needs a
qualified durable selection covering every source database, all application and
external/background writer barriers, the common frozen configuration/database/
object checkpoint, retained-source proof and successful barrier release before
it can install the native data composition. Paid Neon privileges and behavior,
PostgreSQL 14/15 and mixed-version operation, complete schema/data/globals and
final authority, resource admission/usage/retirement, object/configuration
coverage and production-preserving promotion/rollback remain required.


Verification: 208 original top-level contracts passed across managedpostgres,
Neon and connectionfence, without test or production overlays. The paid live
provider lifecycle contract was explicitly excluded. PostgreSQL 16 tests use a
fresh isolated native cluster, real private maintenance bootstrap and SQL
closure, synthetic provider HTTP placement and a private test connector mapping
the authenticated endpoint to that cluster. They qualify admission versus
existing-session writes, independent drainage, original closure recovery,
selection/owner substitution, observation without installation, refusal before
SQL for changed maintenance OIDs/owners/major or placement, and recovery after
committed SQL followed by failed native/provider checks or cancellation. Fourteen
relevant service/adapter roots passed again after adding final context checks
before returning evidence. The normal APID production build passed; 526 actual
production files were pinned and checked. The exact owned PostgreSQL process,
roles/databases, RAM fixture and generated binary were retired after verification.

The first package run exposed an overly broad privacy-test sample (the database
name `a` also matched ordinary redaction text); the sample was corrected without
weakening the assertion. One original native cancelled-close contract received
an installation refusal before dispatch on that run. Its isolated rerun and the
complete native package rerun passed. That transient refusal was not reproduced;
these local checks do not qualify deployed provider availability, a common
checkpoint, full repository acceptance or native Linux worker enforcement.


### Retained original PostgreSQL selection before checkpoint (2026-10-04)

`checkpointselection` now seals an immutable original database-name set before
a coordinated capture point exists. Its scope binds the operation, account,
project, frozen database definition hash, source database/backend/dataset,
PostgreSQL major and ready private maintenance UUID/OIDs. Names are canonical,
bounded by `api.PostgresCheckpointDatabasesMax`, and exclude the maintenance
database so its recovery connection stays accessible. A random HMAC key and
the names remain inside a namespaced age envelope. The public fingerprint is
keyed; ordinary JSON and formatting redact the selection. Recovery accepts
retained previous fleet keys but never substitutes a new selection/key after
damage, missing decryption keys or worker takeover.

The private control-plane receipt is write once under the original source
recovery hold. Its SQLC transactions derive scope from the authenticated frozen
capture and locked live source/ready maintenance receipt. Current worker token,
revision, phase and lease expiry are checked after lock waits and before commit.
An exact replay returns the original ciphertext/time; a replacement conflicts.
Foreign-key restrictions preserve its original fence and maintenance recovery
parents. Compensation can read the original while the source is abandoning,
but cannot rewrite it. The schema registry classifies this table as operational
recovery intent. It is not stage configuration or successful capture evidence.

The private APID selection helper recovers the original receipt before invoking
a producer. New reads require usable fleet keys, worker admission and a lease
deadline. Cancelled reads cannot retain a new selection. The connection-closure
worker accepts only that retained original and recomputes the supplied frozen
definition hash before remote IO. It reuses and independently authenticates the
ready maintenance owner, checks admission before maintenance/close/observation,
and separately observes the exact closure. Original database OIDs, owner OIDs,
connection flags and closure time must agree, while current session counts may
change. A final control-plane read checks current lease, placement, scope and
retained ciphertext identity. Lost replies, changed pins, cancellation, failed
admission or lease handoff return zero evidence and retain source recovery
authority, including after remote closure committed.

These helpers are private and are not installed in the capture coordinator.
The inventory producer still needs complete provider/native database coverage
and all application/external/background writer barriers. Neither a retained
selection nor closure/drainage establishes the common configuration/database/
object point, source retention, successful barrier release or stage readiness.
Original receipt retirement/account deletion, complete PostgreSQL authority and
schema/data fidelity, object/configuration coverage, admission/usage, paid
provider and native Linux qualification, and production-preserving promotion/
rollback remain part of the full clone contract. The data-bearing gate remains
closed.

Verification: 42 original top-level contracts passed (five encryption, 21 state,
16 APID), without skips. State/APID use test-only focused overlays preserving
43/149 original declarations respectively, with zero production replacements.
Real isolated PostgreSQL control-plane persistence qualifies write-once replay,
lost committed replies, key rotation, stale workers, ready owner/live placement,
source-lock lease expiry, independent pin comparison, post-closure admission/
cancellation/handoff and preservation of the held source without target
reservation or publication. Provider closure observations in these new APID
contracts are synthetic; native SQL/provider acceptance remains the separately
qualified preceding layer. The normal production APID build passed and 1,025
actual production files were pinned and checked. The real migrated schema
matches the live dump after normalizing trailing whitespace, replaying the new
migration against existing shape succeeds, and SQLC regeneration matches.

Initial local verification found an unsupported registry field and a test that
set the live major to its existing value. Both tests were repaired and the
focused suites passed. The first owned schema dump populated the test root;
only that empty owned schema was retained in a separate fixture database and
the owned test root was recreated from template0 before successful integration
checks. This did not alter another process or database. Exact owned test
databases, PostgreSQL process, RAM fixture and generated binary are retired
after qualification. Full repository, deployed provider and native Linux
acceptance are still outstanding.

### Native source catalogue discovery for original selection (2026-10-05)

The private PostgreSQL selection producer now reads the native `pg_database`
catalogue through the authenticated maintenance connection. It includes
templates, databases closed to connections, and databases owned by other roles;
only the authenticated maintenance database is excluded. A read-only repeatable
read transaction obtains the selection, bounded by the existing database quota
with one extra row to detect overflow. Discovery installs no checkpoint ledger
and changes no source connection flags.

The optional managed PostgreSQL capability validates the frozen backend and
source identity, requires the original ready maintenance owner and OID pins,
bounds provider IO and returns no selection on failed checks. The Neon adapter
independently authenticates native maintenance and provider placement before and
after the read. Private APID wiring retains the result through the existing
encrypted, write-once selection protocol under the original source hold and
clone lease. Lost acknowledgement, worker handoff and key rotation recover the
committed original without rediscovering today's catalogue. Incorrect frozen
plans, cancellation, lease handoff during IO or changed source placement cannot
commit new intent.

This is source discovery, not complete writer coverage or a common capture
point. Catalogue changes and PostgreSQL/background writers still need coverage
checks and barriers; configuration and object-storage data must share the
qualified capture point, with retained source data and authenticated barrier
release. The coordinator's data-bearing gate and public full-clone admission
remain closed until those contracts qualify.

Verification uses actual isolated PostgreSQL 16 for the native catalogue and
connection flags, plus encrypted receipt and lease persistence in the full APID
test package. Provider placement responses are synthetic HTTP fixtures; live
paid-provider and native Linux full-clone qualification remain outstanding.
Read-only rollback retains the caller's deadline. A real SQL rollback message
blackhole qualifies bounded failure and recovery of the pool's only connection
slot; restoring the earlier unbounded cleanup fails that regression contract.

### PostgreSQL transaction drainage and catalogue rechecks (2026-10-05)

The native closure observation now counts unresolved prepared transactions in
each selected database as well as admitted sessions. `Drained` requires both
counts to be zero. PostgreSQL explicitly permits prepared transactions to
survive their originating session, so disconnected clients are insufficient
evidence ([PostgreSQL 16 PREPARE TRANSACTION](https://www.postgresql.org/docs/16/sql-prepare-transaction.html)).
The barrier never commits or rolls back a customer's prepared transaction;
abandonment restores original connection admission while retaining that state.

Each observation also counts every native database OID outside the original
selection, excluding only the authenticated private maintenance database.
Templates, system databases and other owners remain visible. Native ledger,
selected identities and catalogue observations use one read-only repeatable
read transaction with caller-bounded cleanup and a fresh maintenance/schema
authentication after commit. This prevents mixing catalogue snapshots; it does
not establish stability after the observation.

The service validates nonnegative transaction/catalogue counts and rejects a
provider's false drainage assertion. Neon propagates these native counts through
its existing placement and maintenance authentication. The private clone worker
rejects a nonzero omitted-database count in either the close reply or independent
observation. It retains the original encrypted selection and source hold, creates
no target data and advances no capture resource when this check fails. Unresolved
prepared transactions return busy evidence under the original hold.

Complete source coverage remains unfinished. Extension background workers can
even bypass `ALLOW_CONNECTIONS`
([PostgreSQL 16 background workers](https://www.postgresql.org/docs/16/bgworker.html)).
The common configuration/database/object point, immutable source retention and
authenticated successful barrier release must qualify before data-bearing
capture and public full-clone admission can open.

Qualification includes actual isolated PostgreSQL 16 with
`max_prepared_transactions=32`: a real prepared insert survives client disconnect,
blocks drainage, remains visible after worker replacement, and survives barrier
abandonment. Restoring the old session-only predicate through a test-only Go
overlay fails this regression. Passing qualification uses the normal production
sources; the counterexample does not alter the checkout. The contract explicitly
skips on a test cluster with prepared transactions disabled, so its dedicated
enabled-cluster run remains necessary.

The focused native/service/Neon contracts passed 24 top-level tests (48 including
subtests). The normal APID production/test package compiled, and its 9 focused
recovery tests passed (18 including subtests), with no skipped cases. APID uses
actual migrated PostgreSQL persistence
and synthetic provider replies; this does not qualify a live paid-provider common
point. Targeted managed PostgreSQL lint passed with zero issues. Local build
storage pressure required task-owned RAM build/cache storage; the passing APID
run used unmodified production/test source files. At this checkpoint PR #4251
was closed and the branch retained the work for further development.

### Composed source barrier preparation (2026-10-05)

A private driver now derives the complete PostgreSQL and object source roster
from the authenticated frozen configuration. It reserves every PostgreSQL hold
and acquires every owned object write fence before provider maintenance,
discovery or closure IO. Independent roster reads reject omissions, duplicates,
changed owners, changed placement and invalid writer counts. Shared PostgreSQL
bindings produce one source plan. Each database consumes its original encrypted
selection and the existing independently observed native closure protocol.

Control-plane validation compares the current source with the original root in
a repeatable-read transaction before hold acquisition and after remote IO. It
reads the current release selection, artifacts, values, secrets, flags, workload
settings, policies, bindings and workload membership. Drift returns a conflict
without recapturing or replacing the frozen root. Final lease authorization and
worker admission checks bound which worker can consume the observations.

Lost replies, cancellation, partial acquisition and worker handoff retain all
committed holds and original native selection. Tracked requests remain busy
until their completion is acknowledged. Native grants remain outstanding;
the request-completion API cannot clear them, and an authenticated provider
revocation/drain protocol remains unfinished. Elapsed time does not erase
either kind of writer. Error paths return no usable barrier observation. The
existing compensating protocols remain responsible for abandonment.

The driver returns transient instrumented-writer observations only. Sequential
database observations and a matching configuration snapshot do not prove a
shared capture point, configuration stability after that snapshot, complete
provider/background writer coverage, or immutable data retention. It selects no
capture timestamp, records no capture resources, creates no target and releases
no source. The driver is private and is not called by the active coordinator;
data-bearing capture and public full-clone admission remain gated. Next work
must qualify those remaining contracts and successful source release before
connecting this driver to capture dispatch.

Qualification uses actual migrated PostgreSQL 16.15 with UTF-8 encoding and the
CI template-database harness. The normal state and APID production/test packages
compiled without source overlays. Eighteen focused top-level tests passed (58
including subtests), with no failed or skipped cases. Coverage includes eight
configuration drift categories, partial acquisition with a lost reply, original
selection recovery after handoff, complete shared-database/two-bucket rosters,
request/native-grant accounting, zero-count capture gating, and authority or
roster changes during provider IO. Provider replies remain synthetic; these
tests do not qualify a live provider common point.

State and APID lint passed separately with zero issues using the repository's
pinned golangci-lint v2.4.0, built with Go 1.25.13. The newer system linter is
not used for this qualification.

The release increment combines original catalogue discovery, transaction
drainage checks and private barrier preparation under ADR-590. It retains the
data-bearing capture and public full-clone gates described above. Integrating
current main also retains its shared-cluster test serialization and maintenance
session authentication fixes. PR #4251 remains a closed historical proposal;
the combined increment is prepared in a new release PR.

Native adapter fixtures allow one minute for aggregate cleanup of their three
owned databases and roles. Each database drop forces a PostgreSQL checkpoint;
the former ten-second aggregate budget left occupied fixture names under disk
contention. This test cleanup budget does not change production IO deadlines.

### Private native object-grant retirement and recovery (2026-10-06)

A private provider protocol and durable control-plane intent now prepare native
object-write grant retirement. Reservation requires an owned source bucket hold
and freezes the exact sorted tracked-grant roster, source placement, source
configuration root and request identity before provider IO. Dispatch is retained
before each authenticated idempotent resume; retries and replacement workers
reuse the original request and roster. Provider calls receive independent copies
of that roster. A disappeared receipt, additional grant or placement substitution
rejects recovery rather than silently replacing the selection.

Revocation replies cannot settle native grants. The worker requires a separate
authenticated read of the provider's immutable retirement journal, bound to the
original source, request and plan hash. The provider retirement identity becomes
write-once on its first observation. Only permanent revocation of every selected
native capability together with zero already-admitted native writes consumes
the exact original native receipts. Synchronous request receipts remain
independent. Missing journals, unknown replies, negative counts, changed
identities, elapsed time and signing/URL expiry do not establish drainage.

Source-row locks serialize roster checks and consumption, with fresh SQL-clock
lease authorization after waits and before commit. The private APID driver checks
worker admission and authority around provider IO and validates the original
frozen source configuration before and after retirement while capturing.
Uncertainty returns no usable observation. Compensation may resume an already
dispatched original retirement even after source configuration edits, but cannot
start an undispatched one. Dispatched unknown or busy retirements block local
source-hold abandonment; an undispatched intent may abandon admission without
clearing any grants. The provider contract creates no temporary remote admission
hold and must never invalidate unrelated buckets or newer capabilities.

The native provider adapter remains a qualification gap. The protocol requires
an authenticated mapping to the original issued capabilities and a recoverable
provider journal with independent admitted-write observations. Historical
control-plane receipt UUIDs alone do not provide that mapping. Built-in S3 and
GCS adapters do not implement this capability and fail closed; credential
rotation, ordinary IAM success or object listings are not substitutes. Provider
replies in local contracts are synthetic, not live-provider revocation evidence.

The retirement worker is private and is not installed in the active capture
coordinator or composed barrier driver. It selects no capture time, retains no
object manifest or PostgreSQL recovery point, creates no target and releases no
successful-capture source hold. Complete provider/external/background writer
coverage, a common frozen configuration/database/object point, immutable source
retention and authenticated successful source release remain required before
data-bearing capture and public full-clone admission can open. Independent
restoration, credential remapping, publication/readiness and qualified promotion
preserving production data also remain unfinished.

Qualification uses task-owned migrated PostgreSQL 16.15 with UTF-8 encoding,
`max_prepared_transactions=32` and the official template-database harness.
Twenty-two focused state/schema top-level contracts passed under the race
detector (71 including subtests), and seventeen normal APID top-level contracts
passed (72 including subtests). There were no failed or skipped cases in those
final runs. Coverage includes original selection and caller mutation, changed
provider identity or roster, lost reservation/dispatch/provider/observation
acknowledgements, worker handoff, lease expiry after source-lock waits,
configuration/admission/placement drift during IO, unknown native outcomes,
compensation after configuration edits, schema registration and existing
coordinated-capture/broker regressions. Normal production and test packages
compiled without source overlays. Pinned golangci-lint v2.4.0 built with Go
1.25.13 reports zero affected-package issues; SQLC v1.31.1 parity, formatting
and whitespace checks pass. These contracts do not qualify a live native
provider or native x86_64 KVM full clone.

### Compose original object-grant retirement into source barriers (2026-10-06)

The private composed barrier driver now resumes native object-grant retirement
for every frozen source bucket that has outstanding grants or retained retirement
intent. It acquires and independently checks the complete PostgreSQL/object hold
rosters, then preflights every required native capability before any provider IO.
An unsupported backend retains the committed source holds without dispatching
PostgreSQL closure or creating a native retirement intent. Each retirement uses
the original durable request, source placement and sorted grant roster; partial
multi-bucket retirement and replacement workers recover that same selection.

A locally drained retirement still requires a fresh independent provider
observation. Zero local grants cannot hide a missing journal, changed retirement
identity, changed plan hash, renewed write activity or incomplete revocation.
Only original native grants are consumed on valid drainage; synchronous request
receipts require their own acknowledged completion. The driver's observations
remain transient and return no usable evidence on uncertainty.

Active compensation now resumes already-dispatched original retirements before
abandoning object admission holds. It derives their scope from retained intent
under the owned holds, so source configuration edits do not replace the original
selection. Unknown or busy retirement prevents release of every remaining object
hold. Reserved or absent intent initiates no provider calls and consumes no
writers. Once all dispatched retirements have independent drain evidence, the
existing lease-authorized transaction releases the operation's object holds
together, retaining unresolved synchronous receipts. Recovery after a lost
release acknowledgement does not initiate further native calls for sources
whose holds were already released. This abandonment resumes admission after
aborted capture; it is not successful capture-barrier release or complete
resource compensation.

R2 is the first requested provider target, with OVH also acceptable. Cloudflare's
[temporary credential documentation](https://developers.cloudflare.com/r2/api/s3/temporary-credentials/)
states that revoking a parent token invalidates every credential derived from
it. That statement does not establish drainage of already-admitted writes, an
immutable authenticated retirement journal or a mapping from historical local
grant receipts to the originally issued native capabilities. Shared-parent
revocation also cannot satisfy the contract by invalidating unrelated sources.
No live provider identity or credentials were available for qualification.
Built-in S3 adapters used for R2/OVH remain unsupported for native retirement;
the shared orchestration does not claim a qualified R2 or OVH adapter. Provider
responses in local contracts are synthetic.

The composed capture driver remains outside active capture dispatch and public
full-clone admission. This increment selects no common capture timestamp,
retains no completed PostgreSQL/object recovery point, creates no isolated stage
and releases no successful-capture source hold. Complete provider, external and
background writer coverage; stable configuration through a common capture point;
immutable recovery retention; successful source release; independent restore
and credential remapping; readiness and publication; and qualified promotion
preserving production data remain required.

Qualification uses task-owned migrated PostgreSQL 16.15 with UTF-8 encoding,
`max_prepared_transactions=32` and the official template-database harness.
Nineteen focused normal APID contracts passed (73 including subtests), and eight
state-store contracts passed under the race detector (29 including subtests).
Neither run had failures or skips. Coverage includes all-source preflight,
partial multi-bucket retirement, original-intent handoff, independent observation
after local drainage, unsupported native capabilities, busy compensation after
configuration edits, reserved-intent abandonment and lost release replies.
Pinned golangci-lint v2.4.0 built with Go 1.25.13 reports zero affected-package
issues. SQLC v1.31.1 parity, ADR-number uniqueness, formatting and whitespace
checks pass.
Normal production and test packages compile without source overlays. These
contracts do not qualify a live native provider or native KVM full clone.

### Retain source configuration across capture barriers (2026-10-06)

A durable, operation-owned configuration guard now freezes the current typed
source catalogue while the private composed driver closes instrumented data
writers. The hold records the original project/account, source environment,
frozen revision, generation and acquisition time. Worker lease expiry, lost
acquisition replies and replacement workers retain that same hold. A fresh,
matching capturing lease and a live catalogue equal to the original frozen
configuration root are required to acquire or recover it. Uncertainty returns
no usable capture observation.

Database triggers cover the current typed root's App membership and settings,
environment values and secret references, flags, releases and deployment
artifacts, policies, workload specifications, selected sidecar state, and
PostgreSQL/object binding definitions. They reject edits, deletion, insertion
into previously empty collections and moves into or out of the source project.
The hold is conservative and project-wide because other environments can share
App rows and project configuration. It does not supply missing capture strategies
for the wider configuration schema.

Acquisition briefly serializes with configuration writers through an updated
synchronization clock. Writers retain a shared clock/guard lock through commit;
acquisition takes the clock before the operation and project guard, and validates
the live catalogue without acquiring configuration row locks. This ordering
drains previously admitted edits and project deletion cascades without locking
an operation or configuration row needed by those writers. The clock update
also rejects repeatable-read or serializable writers whose old snapshots could
hide changed ownership or newly inserted bindings. Other projects resume their
configuration writes after the acquisition transaction commits. Every lock
wait is followed by fresh SQL lease authorization, with bounded worker context.
The fence path locks the operation row without the general workload helper's
project row lock. Guard observations are plain reads under the owner operation
lock; only acquisition and owned release update a guard. Open-scope observations
and unowned abandonment therefore cannot block an admitted project deletion
that may already own the guard row while waiting for the operation cascade.

The new private stable-barrier entry acquires configuration first, composes the
existing all-source holds and original grant retirement, then independently
rechecks the exact configuration hold. Its observation remains transient: it
selects no common point and releases no successfully captured source.

Active compensation releases an aborted operation's configuration hold before
attempting data-writer or retained-resource cleanup. A lost release reply is
recoverable without reclaiming the abandoned configuration. Dispatched native
retirement still uses its retained original intent after configuration edits;
unknown data outcomes keep their separate holds and compensation unfinished.
Copy/publication/terminal transitions reject a retained configuration owner,
and migration downgrade refuses to remove an owned guard.

OVH is the next live object-storage qualification target within the user's
requested R2/OVH scope. Its documented
[versioning](https://docs.ovhcloud.com/en/guides/storage-and-backup/object-storage/s3-versioning)
and [Object Lock](https://docs.ovhcloud.com/en/guides/storage-and-backup/object-storage/s3-managing-object-lock)
are relevant to the existing version-addressed snapshot/retention adapter;
live endpoint, credentials and pre-existing protection still require
qualification. The clone worker creates no irreversible retention policy on
customer source objects. R2's
[S3 API compatibility](https://developers.cloudflare.com/r2/api/s3/api/)
does not support bucket versioning or Object Lock, so the existing versioned
capture strategy cannot qualify it. OVH's documented
[user/policy controls](https://docs.ovhcloud.com/en/guides/storage-and-backup/object-storage/s3-identity-and-access-management)
also do not establish the required original-capability retirement journal and
drainage of already admitted native writes. Built-in native retirement remains
unsupported. No live provider credentials were available for this increment.

The active data capture coordinator and public full-clone gate remain deferred.
Complete provider, application, external and background writer coverage; the
common configuration/database/object point; retained recovery identities and
versions; authenticated successful source release; isolated restoration,
credential remapping, complete configuration/resource coverage, publication and
readiness; and qualified promotion preserving production data remain required.

The next writer-coverage slice must include lifecycle deletion, not just the
gateway/request mutation roster. Repository inspection found that
`LifecycleExpirationService` calls `DeletionService` through its separate
`object_deletions` journal. `BeginObjectDeletion` uses `ObjectCapacityFenced`,
whose conditions do not include the clone's object write fence; the clone's
request/native counters count `object_bucket_mutations`, not this journal.
Prepared/dispatched deletion intent and uncertain recovery can therefore outlive
zero request/native counts. Admission closure, original dispatched-outcome
recovery and independent drainage must cover those entries before they can
contribute common-point evidence. Upload/multipart, cleanup, retention and other
background/provider paths still require a complete writer inventory. This
inspection is a gap finding, not qualification of object writer coverage.

Qualification uses task-owned migrated PostgreSQL 16.15 with UTF-8 encoding,
`max_prepared_transactions=32` and the official template-database harness.
Forty-seven state contracts passed under the race detector (122 including
subtests), and thirty-three normal APID contracts passed (102 including
subtests). Seven compute-resize unit/qualification contracts (24 including
subtests) and five PostgreSQL resize contracts also passed under the race
detector against the freshly integrated main. No selected test failed or
skipped. Coverage includes phantom/moved configuration, old transaction
snapshots, admitted writer and project-deletion drainage, project/App row lock
inversion, unowned reads during deletion, lease expiry after synchronization,
lost hold/release replies, worker handoff, retained data holds, downgrade
refusal, account/App deletion and existing barrier/coordinator regressions.
Normal production and test packages compile without source overlays. These
contracts do not qualify a live OVH/R2 provider or native KVM full clone.
Pinned golangci-lint v2.4.0 built with Go 1.25.13 reports zero issues across
state, APID and managed PostgreSQL. SQLC v1.31.1 parity, repository policy,
ADR-number uniqueness, formatting and whitespace checks pass. The policy
scripts retain their existing optional skips for unavailable Packer and nft;
no VM lifecycle or native KVM acceptance is claimed by those checks.

### 2026-10-06: Include lifecycle deletion journals in source capture drainage

The lifecycle/customer deletion path now participates in the existing object
source admission barrier. `BeginObjectDeletion` checks the bucket's retained
write fence after acquiring its source row lock and reading an existing retry
identity. Exact retries observe the original deletion journal; new IDs fail
before preparation or provider mutation. MemStore preserves the same contract.
An admitted prepared intent can still dispatch, and original dispatch/recovery
can still settle while capture holds admission closed.

The append-only migration
`20261006161300941_object_deletion_capture_admission.sql` also enforces this
boundary before insertion into `object_deletions`. It locks the source bucket,
requires ready placement, and checks the committed capture hold with a fresh
READ COMMITTED snapshot after any lock wait. Older replicas cannot bypass the
boundary by omitting the new Go-side check. Admission from REPEATABLE READ or
SERIALIZABLE is rejected because an old snapshot could hide a committed hold;
the production deletion store uses READ COMMITTED. Updates to original intent
and recovery journals retain their existing authorization and immutability
rules. Downgrade refuses to remove admission enforcement while any object
capture hold remains. No existing migration, journal identity or column changes.
The schema snapshot contains the two objects read from migrated PostgreSQL;
SQLC output is regenerated.

Owned object-fence observations expose a separate `Deletions` count of every
prepared/dispatched intent for that bucket. This uses the original journal and
its existing active-bucket index, without a second synthetic mutation receipt.
The private stable capture driver requires request, native-grant and deletion
counts all to be zero, and rejects negative counts in owned roster validation.
S3 and control-plane deletion ingress now use that journal directly instead of
wrapping it in a generic request receipt. Otherwise original deletion recovery
could settle the journal while leaving an unrelated request receipt permanently
outstanding, and a newly denied deletion could strand a receipt without any
provider mutation. Existing unmapped request receipts remain retained; this
increment supplies no authority to erase legacy uncertain activity.
Terminal preparation cancellation, original provider rejection, or authenticated
completion drains the deletion count. Lease expiry, caller cancellation, retry
delay and a rejection of a recovery request do not settle an earlier uncertain
dispatch. Immutable selected-version recovery and versioned marker proof retain
their existing semantics; mutable absence supplies no completion proof.

Worker handoff keeps the same source hold and original deletion evidence.
Abandoning capture resumes admission and preserves unresolved deletion intents;
another capture observes them again. The capture coordinator does not claim
responsibility for completing the deletion worker's original provider request,
erase its evidence, or infer completion from zero synchronous request receipts.
The active public full-clone gate remains deferred, and even zero instrumented
writers selects no common point or stage publication.

The remaining writer inventory includes version-retention/legal-hold operations,
multipart/upload recovery, recursive bucket cleanup and external/native writers.
In particular, `VersionProtectionService` dispatches native protection PUTs
through `object_version_protection`, whose active intents are absent from the
capture counters. The current configuration guard also fences changes to that
table; admitting and settling an original protection intent must be considered
together when closing that path. Source version/retention qualification on OVH,
a qualified common configuration/PostgreSQL/object point, retained recovery
material, authenticated successful source release, isolated restoration and
readiness, and exact-revision promotion remain outstanding. R2 still requires
a different snapshot strategy. No live provider secrets or native KVM
qualification were available for this increment.

Qualification on task-owned migrated PostgreSQL 16.15 passed 48 state contracts
(137 including subtests), 20 object-storage contracts (167 including subtests),
and 12 S3 gateway contracts (32 including subtests), all under the race detector.
The normal APID suite passed 47 selected contracts (123 including subtests).
All 459 selected cases passed without failure or skip. Coverage includes
admission/acquisition lock waits in both directions, older-replica insertion,
old transaction snapshots, migration replay/round trip/downgrade refusal,
lifecycle discovery interrupted by capture, source pause/resume, retained
uncertain originals, immutable recovery, mutable marker/absence distinctions,
worker handoff, abandonment/reacquisition, independent capture counts and
retained legacy request evidence. Normal production and test packages compile
without source overlays. Pinned golangci-lint v2.4.0 reports zero issues across
state, object storage, S3 gateway and APID. SQLC v1.31.1 parity, migration-ID
checks, repository policy, formatting and whitespace checks pass. Existing
optional policy skips for unavailable Packer and nft remain. These local
contracts do not qualify live OVH/R2 storage or native KVM full cloning.

### 2026-10-06: Drain original retention and legal-hold mutation journals

The private capture barrier now observes `object_version_protection` alongside
request receipts, native grants and deletion journals. Every original
`waiting` or `applying` protection intent keeps its bucket busy, including
undispatched work, expired leases and uncertain provider acknowledgements.
Terminal settlement removes only that journal from the drainage count; it does
not release the source hold. Negative protection counts invalidate the owned
source roster before provider work. This closes the counter omission identified
in the preceding increment without asserting complete writer coverage.

New retention/legal-hold admission checks the retained bucket write fence
under the same source-row lock used by acquisition. Exact-ID retries continue
to return their original journal. The append-only admission migration also
protects older replicas and direct SQL inserts, using a fresh READ COMMITTED
snapshot after a source-lock wait. Higher-isolation admission is rejected.
Removing enforcement refuses both bucket and configuration holds.

The project configuration guard permits only operational UPDATE progress on
an original protection journal. Its immutable intent, account/App/bucket scope,
key, public/native version identity and creation time remain unchanged. Existing
journal triggers still enforce worker leases, monotonic dispatch, terminal
state and retained event-hold baseline evidence. The additional guard rejects
rewriting an established baseline or settled record. INSERT and DELETE remain
configuration mutations. Original workers can therefore claim, dispatch once,
retain uncertainty, and settle while customer configuration is held; this
exception does not allow editing the requested policy or other configuration.
The registry still classifies protection configuration as requiring an isolated
strategy. Recovery of a mutation does not establish a clone policy mapping or
prove that the resulting provider retention qualifies an immutable capture.

The memory/PostgreSQL protection contract exercises preparation, exact retry,
new admission rejection, retained dispatch after expiry, process restart,
stale-worker rejection, uncertain-dispatch preservation, terminal drainage,
continued admission closure and explicit release. PostgreSQL recovery runs
with a retained project configuration hold, and unrelated configuration stays
fenced afterward. Migration tests compare the actual ordered predecessor and
successor downgrade/upgrade chain and refuse downgrade under a bucket hold.
An older-replica source-lock wait must see the newly committed hold, and old
transaction snapshots cannot bypass admission. HTTP event-hold cases cover
immutable and null versions, enable/change/release intents, lost PUT ACKs,
incomplete readback, recovery without repeated PUTs and independent counters.
The S3 SDK admission check requires a paused-write response, zero native PUTs,
zero new journals/request receipts and no header advertising an uncreated
protection journal. Only a durably created original can expose a recovery ID.
Terminal journal state is an instrumented observation. Independently qualified
provider drain and retention evidence remain necessary before selecting a
common point or successful source release.

Full public stage capture remains deferred. Multipart/upload journals,
recursive cleanup, application/PostgreSQL and external/native writer coverage,
a qualified common point, retained recovery material, successful source
release, isolated restoration/readiness and exact-revision promotion remain
outstanding. OVH live retention qualification remains unavailable; R2 needs a
different snapshot strategy. This increment installs no customer retention and
makes no live-provider or native-KVM qualification claim.

Qualification on task-owned migrated PostgreSQL 16.15 passed the selected
state, object-storage HTTP and S3 SDK contracts under the race detector. The
normal APID capture, configuration/grant barrier, coordinator, deletion,
lifecycle and protection integration suite passed. Production and test packages
compile without source overlays. Pinned golangci-lint v2.4.0 reports zero issues
across state, object storage, S3 gateway and APID. SQLC v1.31.1 parity,
migration-ID checks, repository policy, formatting and whitespace checks pass.
The existing optional Packer and live nft skips remain; these local checks do
not qualify a live provider, a complete common point or native KVM restoration.

### 2026-10-06: Observe upload and multipart journals during capture

The private bucket barrier now counts pending upload receipts and every live
multipart session, including expired sessions and uncertain acknowledgements.
Legacy untracked failed uploads also remain busy: a failure status does not
prove that a provider write never happened. New tracked, legacy and multipart
journal admission checks the held source bucket. An append-only PostgreSQL
trigger protects older replicas, locks account before bucket, requires READ
COMMITTED and refuses removal while bucket holds exist. Exact original retries
and operational journal progress remain available under the hold.

Memory and PostgreSQL contracts exercise original upload dispatch, uncertain
recovery, restart and authenticated settlement; multipart activation, expiry,
verified abort and drainage; continued admission closure; and independent
request receipts. Migration coverage checks upgrade replay, round-trip guard
shape and downgrade refusal. Negative counts reject the source roster before
provider capture.

This is journal observation and admission enforcement, not complete provider
recovery composition. Generic provider receipts still pin their original
placement independently, and settlement cannot erase them. Binding upload and
multipart recovery to those retained receipts is the next bounded increment.
Recursive cleanup, other writer coverage, live provider qualification and a
qualified common point remain outstanding. Full public capture stays gated.

Qualification passed on task-owned PostgreSQL 16.15: the selected upload and
multipart state contracts, migration round-trip/older-replica/isolation and
source-lock-wait checks, object-storage HTTP and S3 gateway regressions ran
under the race detector. The normal APID capture and coordinator suite passed.
Pinned golangci-lint v2.4.0 reports zero issues across the four affected package
groups. SQLC v1.31.1 parity, migration-ID and repository policy checks pass;
optional Packer and live nft checks remain skipped. These local checks do not
qualify a live provider or a complete common point.

### 2026-10-06: Bind new tracked uploads to their original provider receipt

Each new tracked route upload, gateway PUT and tracked copy now creates one
request receipt atomically with its prepared journal. The receipt binds the
upload identity to the original backend, fingerprint and physical bucket.
The provider paths reuse that receipt instead of admitting a second unrelated
writer. A provider ACK leaves the receipt in place until the original journal
settles. Terminal settlement removes it in the same transaction; rollback
retains both the journal and its receipt. Prepared expiry uses the existing
non-dispatch settlement path. Generic completion cannot retire a bound receipt.

An append-only migration composes the two records for older replicas too.
Database guards prohibit changing a binding or its placement, deleting an
unsettled receipt, creating a binding under a capture hold, and downgrading
while bindings or bucket holds exist. The memory store preserves the same
creation/settlement ownership. Recovery reads require the original journal
scope and current recovery token/lease, reject changed placement, and never
create a receipt. Positive exact-receipt recovery can therefore settle an
original upload under a retained source hold without reopening admission or
erasing an unrelated provider request.

This increment does not adopt existing unbound receipts. Older unbound journals
may still be probed through their existing path, but successful recovery cannot
remove an unrelated unknown writer. Binding and provider recovery composition
for multipart initiation, parts, completion and verified abort remain the next
bounded increment. Full public capture remains gated pending that work, other
writer coverage, live provider qualification and a qualified common point.

Qualification passed on task-owned PostgreSQL 16.15: memory/PostgreSQL upload
capture, recovery, schema-registry, URL-capability and bucket-fence contracts;
binding guards, settlement rollback, migration round trip and downgrade refusal;
and route/gateway/provider regressions ran under the race detector. The normal
APID upload, gateway PUT/copy/historical recovery and capture/coordinator suite
passed, including positive recovery under a retained hold with an unrelated
request still outstanding. The affected gateway and SDK lost-ACK checks passed
after the final context-wiring correction. Pinned golangci-lint v2.4.0 reports
zero issues across state, object storage, activity wrappers, S3 gateway and
APID. SQLC v1.31.1 parity, migration-ID and repository policy checks pass.
Optional Packer and live nft checks remain skipped; these checks do not qualify
a live provider, a complete common point or native KVM restoration.

### Bind multipart completion and abort to the original session receipt (2026-10-07)

New multipart reservations now create a pinned provider receipt in the same
transaction as the session. Completion and abort resume that receipt through
an optional store interface rather than asking capture for a fresh admission.
The read requires the current unexpired lease, original native upload ID,
object key, scope, encryption/protection snapshots, and captured placement;
completion also checks the original size, conditions, part revision and vector.
A provider ACK alone does not retire it. Completed settlement or verified abort
removes only the bound receipt atomically with the terminal journal transition.
Rollback restores both. Database triggers enforce creation and ownership for
older replicas too, reject intent reassignment and refuse a busy downgrade.

Initiation and independent part writers still use their separate provider
receipts. An unknown initiation result cannot be adopted or recreated through
this completion/abort interface. Legacy sessions use ordinary admission, which
capture rejects while held; their unknown receipts are never inferred away.
Native part grants and late-transfer checks retain their existing evidence and
drain requirements. This increment therefore does not claim closure of every
multipart writer. Public fully copyable capture remains gated on those remaining
writers, provider qualification for R2/OVH, and a qualified common checkpoint
across PostgreSQL and object storage, followed by restoration and promotion.

Validation: memory/PostgreSQL multipart and upload capture contracts pass under
`-race`, including stale/expired authority, rejected intent rewrites, atomic
retirement, rollback and migration round trips. Multipart SDK tests pass under
`-race`, including held completion recovery after lost replies and verified
abort with an unrelated receipt still outstanding. Control API multipart and
broker URL regression checks pass. SQLC v1.31.1 parity, migration and repository
policy checks pass; golangci-lint v2.4.0 reports zero issues across state, object
storage, activity wrappers, S3 gateway and APID. Optional Packer/live nft checks
were skipped. These checks do not qualify a live provider or a common point.

### Separate multipart initiation recovery from creation (2026-10-07)

The S3 adapter now exposes an optional read-only initiation recovery capability
for the R2/OVH path. Recovery lists existing native uploads and never calls
creation. A complete empty listing returns `ErrNotFound`; incomplete or invalid
listings fail closed, and multiple exact-key uploads remain a conflict. The
portable helper refuses unsupported adapters rather than falling back to
`EnsureMultipartUpload`, and rejects an invalid identity returned by an adapter.
The existing request callback runs before every discovery page, allowing the
eventual journal integration to recheck authority throughout a paginated read.

An empty listing after a lost reply is only a negative observation. It cannot
authorize another initiation or retire a writer receipt. A discovered native
identity is also only a candidate: S3 pending-upload listings do not expose
session metadata. Adoption still requires original journal authority and
qualified exclusive key ownership. This capability does not establish that
ownership for native credentials used outside Gregale.

This bounded increment supplies the provider boundary needed for durable
initiation dispatch binding; control API and gateway initiation still use their
existing admission paths. Next work must persist dispatch ownership before
creation, conservatively classify existing uncertain sessions, and compose
positive recovery with the original receipt. Independent part writers and live
R2/OVH qualification remain outstanding. Full public capture remains gated.

Validation: the full object-storage package passes under `-race` against the
task-owned PostgreSQL 16.15 instance. Recovery regressions cover a lost create
reply followed by delayed listing visibility, adapter restart, negative and
ambiguous discovery, incomplete listings, expired authority between pages,
invalid requests/identities, and refusal to fall back to a legacy adapter's
creation method. Pinned golangci-lint v2.4.0 reports zero issues for object
storage; text encoding, shell quoting and ADR-number checks pass. These are
local adapter and regression checks, not live R2/OVH qualification.

### Bind once-only S3 initiation dispatch and positive replies (2026-10-07)

New bound multipart sessions now have a separate durable initiation record.
The control API and S3 gateway reuse their original pinned session receipt for
S3 initiation, including while a source capture hold is retained. The S3
adapter creates a fresh native upload without adopting listing candidates,
claims dispatch immediately before the non-idempotent request, and disables
SDK retries. Validation, encryption-key checks and configured usage callbacks
run before the claim. A denied claim sends no creation request.

A positive native reply is recorded with a bounded context that survives caller
cancellation before activation. If activation is interrupted, a replacement
lease can resume that exact recorded native ID without another provider call.
The receipt remains outstanding through activation and drains only at the
existing completed or verified-abort settlement. An unknown reply, including
a crash after claiming dispatch but before sending the request, stays fenced:
neither a new lease, an empty listing, session expiry nor a candidate upload ID
authorizes another create or proves terminal settlement. Provider-specific
proof or a future reconciliation mechanism is required to resolve that state.

The append-only migration conservatively marks pre-existing bound journals as
already dispatched; it never backfills a claim that they were safe to create.
Database guards make dispatch sticky, prohibit deleting live evidence, require
the live original dispatch owner to record a reply, preserve initiation layout,
and require the recorded result for managed activation. Busy downgrades are
rejected. Memory and PostgreSQL stores preserve the same authority and
placement checks. The new table is operational and excluded from stage copies.

Adapters without the optional dispatch capability and genuinely unbound legacy
journals retain ordinary admission. They cannot resume through a capture hold,
and no existing unknown request receipt is adopted or erased. This increment
qualifies the local S3 path rather than native credentials used outside Gregale
or every provider. Independent part writers, live R2/OVH qualification and a
qualified cross-store common checkpoint remain outstanding. Public fully
copyable capture remains gated.

Validation: memory/PostgreSQL initiation, multipart, upload-capture and schema
registry contracts pass under `-race`, including stale/expired authority,
dispatch rollback, rejected evidence/layout rewrites, conservative migration
backfill, busy downgrade refusal and migration round trips. Adapter, activity
and gateway multipart/encryption/capture regressions pass under `-race`. The
AWS SDK gateway test proves held recovery after interrupted activation with
one native create, and retained writer evidence after a lost native reply, while
preserving an unrelated receipt. Control API multipart, encryption, capture,
broker-grant and recovery checks pass, including replacement-lease initiation
recovery on memory and PostgreSQL. SQLC v1.31.1 parity, migration-ID and repository
policy checks pass; pinned golangci-lint v2.4.0 reports zero issues across state,
object storage, activity wrappers, S3 gateway and APID. Optional Packer/live nft
checks remain skipped. No live provider or common-point qualification is claimed.

### Retain independent part receipts until validated proof (2026-10-07)

An acknowledgment audit exposed a prerequisite gap in the remaining part-writer
work: gateway part PUTs retired their request receipt on an HTTP success code,
before checking the body, ETag and supplied encryption headers. Part copies had
transfer fencing but no independent bucket mutation receipt. Both paths now
reserve a pinned request receipt before provider IO and retire only that receipt
when the caller has validated synchronous evidence. Multipart PUTs require HTTP
200 and one valid, bounded ETag. The S3 copy adapter also requires HTTP 200;
HTTP 202 with an otherwise plausible copy result remains uncertain. Copies may
retire their receipt on the adapter's explicit proof of rejection without
mutation. Errors, malformed acknowledgments and lost replies retain custody.

The shared HTTP helper now returns its receipt for caller-owned validation.
Legacy single PUTs and fixed-admission multipart proxies also validate their
acknowledgment before recording receipt completion. Receipt settlement retains
the bounded context that survives caller cancellation. A receipt admission
failure before part PUT dispatch can release its transfer reservation; provider
uncertainty cannot. A database acknowledgment failure reports unavailability
and leaves the receipt outstanding.

These are independent request receipts, not yet bindings to durable part
transfer identities. A transfer timeout, parent completion or verified abort
cannot erase an unknown independent receipt. Recovery through the original
transfer, immutable attempt ownership and qualified reconciliation remain next
work, followed by live R2/OVH and common-checkpoint qualification. Fully copyable
public capture remains gated.

Validation: race-enabled memory/PostgreSQL AWS SDK tests acquire a capture hold
inside the native part writer and prove its receipt exists before IO. Validated
PUT/copy results and proven copy rejection drain only their own receipt;
missing, oversized or duplicate ETags, asynchronous acceptance and lost replies
retain it alongside the parent and an unrelated writer. Held retries dispatch
no new part write. Multipart, copy and encryption adapter/activity regressions
pass under the race detector, as does the complete S3 gateway suite. Pinned
golangci-lint v2.4.0 reports zero issues for object storage, activity and gateway
packages; repository policy checks pass. Optional Packer/live nft checks were
skipped. These are local tests, not live qualification.

### Bind independent part attempts to once-only dispatch (2026-10-07)

A new operational part-writer journal now reserves immutable attempt identity
with every newly admitted transfer token. The gateway claims that original
attempt before a part PUT or copy, including broker URL and cross-bucket copy
transfers. Claiming dispatch creates its pinned request receipt in the same
transaction. A source hold rejects fresh transfer admission but permits a
previously reserved attempt to claim its first dispatch against the unchanged
placement. An expired transfer or parent cannot claim a new dispatch; replay
of a claimed or settled attempt sends no provider request.

Validated synchronous success or qualified copy rejection settles the transfer
and its own receipt atomically, using the bounded cancellation-independent
acknowledgment context. Ordinary transfer settlement and generic receipt finish
cannot erase a dispatched writer. Unknown replies survive transfer deadlines,
worker restart and parent abort/completion attempts; neither replacement tokens
nor provider cleanup inferred from time may remove their evidence. A late
positive reply can still settle the original attempt while the parent is
aborting. Settled attempts retain their identity to reject replay, and successful
part settlement preserves both the parent receipt and unrelated writers.

The append-only migration classifies existing nonempty transfer tokens as
already dispatched and uncertain. It never assigns them a fresh claim or adopts
an existing anonymous receipt. These legacy records count directly against the
capture hold when they have no bound request receipt, including when an older
worker already marked their parent complete. Managed receipts are counted once.
Database guards preserve dispatch, transfer identity, original placement and
parent intent, reject deleting unresolved dispatched evidence, and refuse a
busy downgrade. Memory and PostgreSQL stores enforce the same managed writer
contract; all new journal columns and the table are operational and excluded
from stage copies.

Fixed legacy proxies without transfer authority and stores lacking the optional
binding interface retain ordinary admission. No unknown legacy request is
adopted through that fallback. Resolving uncertain managed or legacy attempts
still requires qualified provider proof; durable content/copy intent and provider
reconciliation remain further work. Live R2/OVH writer coverage and the common
PostgreSQL/object checkpoint remain unqualified. Public fully copyable capture
stays gated.

Validation: memory/PostgreSQL part, multipart, capture and registry contracts
pass under the race detector, covering held original dispatch, blocked fresh
admission, replay, wrong placement, cancellation, atomic settlement, unrelated
custody, rollback, restart, migration round trips and busy downgrade refusal.
The PostgreSQL migration test retains a legacy transfer whose parent was already
complete. Memory clock and PostgreSQL fixture checks prove an expired transfer
cannot be replaced while its parent remains live. The full gateway, object
storage and activity suites pass under the race detector, including broker URL,
cross-bucket copy, encryption and lost-reply regressions. These are local tests,
not live provider or common-checkpoint qualification. Control API multipart,
encryption, capture, broker-grant and recovery checks pass. SQLC v1.31.1 parity,
migration-ID and repository policy checks pass; pinned golangci-lint v2.4.0
reports zero issues across state, object storage, activity, gateway and APID.
Optional Packer/live nft checks remain skipped.

### Preserve exact independent part-copy intent (2026-10-07)

Managed multipart copies now record a versioned private intent in the same
transaction that claims the original part dispatch and creates its request
receipt. The record preserves source bucket identity and physical placement,
requested and observed native version selectors (including empty and `null`),
source ETag and measured size, destination key and native upload ID, inclusive
byte range, exact expected part size and customer source conditions. Capacity
reservations may exceed the copied size; the intent retains the actual request.
The gateway passes the same inspected source and range to the provider after
this transaction commits. Memory and PostgreSQL journal readers authenticate
the original destination scope and placement.

Intent is immutable through dispatch and settlement. Database guards bind it to
the admitted source authority, measured range, capacity grant and original
parent, reject late insertion or rewriting, and refuse downgrade while an
unsettled copy intent or capture hold exists. Settlement retains the intent in
writer history. The additive migration leaves existing dispatched attempts
without intent; neither migration nor a later read invents their source.
A bound journal lacking the copy-intent capability fails closed rather than
claiming a copy through its ordinary part-dispatch method. Legacy journals
retain ordinary admission, which capture holds block.

This is durable intended IO, not provider ownership or drain proof. An existing
part with matching ETag and size may predate the uncertain attempt, and a late
request may still overwrite it. No listing, timeout, intent read or restart
retires an uncertain receipt. Streamed part PUT content intent, qualified
provider reconciliation, live R2/OVH writer coverage and a common
PostgreSQL/object checkpoint remain further work. Public fully copyable capture
stays gated.

Validation: the selected memory/PostgreSQL multipart, capture, binding and schema
registry contracts pass under the race detector, including exact intent,
wrong placement and scope, replay, rollback, restart, immutable raw writes,
retained history and busy downgrade. The full gateway race suite verifies the
saved range and expected size before native copy IO and retains unknown receipts
on lost or malformed acknowledgments. Object storage and activity race suites
and control-API multipart, encryption and recovery checks pass.
SQLC v1.31.1 parity, migration-ID and repository policy checks pass. These are
local tests; no live provider or common-checkpoint qualification is claimed.
Pinned golangci-lint v2.4.0 reports zero issues across state, object storage,
activity, gateway and APID. Optional Packer/live nft checks remain skipped.

### Preserve streamed part PUT intent and validated body identity (2026-10-07)

Managed part PUTs now persist a versioned private intent with the once-only
part dispatch: original destination key and native upload ID, exact requested
size and the authenticated SigV4 payload SHA-256 when one exists. The capacity
grant may exceed the requested size; this record retains the current request.
Broker part URLs use a zero incremental byte grant because their parent layout
already reserves capacity; intent validation instead requires the exact part
size from that admitted layout, including the shorter final part.
Unsigned payloads and streaming signature markers do not become invented
pre-dispatch hashes. Existing attempts remain without PUT intent on migration.

The gateway hashes forwarded plaintext incrementally. Once the incoming body
has reached its exact decoded length and passed payload, checksum and chunked
trailer validation, it durably observes its SHA-256 against the original writer
before releasing the final bytes to the provider transport. This observation
uses a bounded context that survives caller cancellation. Ordinary parts keep
streaming and do not acquire spool capacity; protected parts retain their
existing spool and checksum behavior. A separate transport-body completion
signal prevents an early provider response from settling a protected part just
because its incoming spool was already validated.

Intent and observed body identity are immutable. Observation is idempotent only
for the same original digest and unsettled writer, checks any declared SHA-256,
and neither settles the transfer nor retires its receipt. Wrong destination
scope or placement, partial or invalid bodies, hash rewriting, replay and late
intent insertion fail closed. Positive synchronous provider proof still settles
the original transfer and receipt atomically, retaining its intent and body hash
in writer history. Busy downgrade refuses unresolved PUT intent or capture holds.
All new columns are operational and excluded from stage copies.

A complete body observation proves which validated bytes the gateway intended
to forward, not provider acceptance, ownership or drainage. An unknown request
can remain in flight after observation, and partial uncertain streams can lack
an observed hash entirely. No hash, timeout, listing or restart releases their
capture custody. Journals lacking PUT-intent support cannot downgrade a bound
writer to ordinary dispatch; legacy journals retain held ordinary admission.
Qualified provider reconciliation, live R2/OVH writer coverage and the common
PostgreSQL/object checkpoint remain further work. Public fully copyable capture
stays gated.

Validation: selected memory/PostgreSQL multipart, binding, capture-hold and
schema-registry contracts pass under the race detector, including unsigned and
signed intent, scoped and idempotent body observations, declared-hash mismatch,
raw SQL rewrites, rollback, restart, retained history and busy downgrade.
The full gateway and activity race suites pass, including complete streamed
body identity before final native bytes, retained hashes after lost or invalid
ACKs, unobserved custody after an early ACK, protected-spool forwarding,
chunked integrity, encryption and cross-bucket-copy regressions. Ordinary PUT
fixtures deliberately have no available spool space. SQLC v1.31.1 parity,
migration-ID and repository policy checks pass. These are local checks, not
live provider or common-checkpoint qualification.
Control-API multipart, signed part URL, default-encryption, version-quota and
recovery checks pass after validating zero incremental URL grants against the
parent layout, including its shorter final part. Optional Packer/live nft
checks remain skipped.
Pinned golangci-lint v2.4.0 reports zero issues across state, object storage,
activity, gateway and APID.

### Independent multipart part observations

The provider boundary now offers `ObserveMultipartPart`, a read-only lookup of
one part under the original native upload identity. The caller must supply an
original-journal authority check, executed before provider IO. The lookup uses
the preceding part marker and a one-item limit; invalid identities, malformed
pages and inconsistent cursors fail closed. The S3 adapter validates native
bucket/key/upload response scope before returning the observation.

A candidate, even with matching size or ETag, may be an older part. A missing
part or upload is only a negative observation. This helper provides no write,
retry, adoption or receipt-settlement authority. R2/OVH delayed-write drainage
and native credential closure still require provider qualification before any
automatic recovery or public fully copyable capture can be enabled.

Validation: the full object-storage race suite passes, including native scoped
GET fixtures, missing observations, malformed pages and denied journal
authority. Pinned golangci-lint v2.4.0 reports zero issues for object storage;
text encoding, shell quoting and ADR numbering checks pass. No live-provider
drainage qualification was performed.

### Durable common-checkpoint coordinator intent (2026-10-07)

A private coordinator step now pins one checkpoint request to the captured
source revision, held configuration generation and complete frozen database/
bucket roster. The plan includes original backend fingerprints and physical
source identities. It contains no credentials, worker tokens or caller-selected
timestamp. A qualified driver is required before any source hold is acquired.

The coordinator composes the existing stable configuration and data barriers,
waits for tracked writers, and rejects unselected native PostgreSQL databases.
It commits a `data_checkpoint` intent before committing dispatch. Only the
worker that durably claims the planned-to-capturing transition may invoke
capture. An uncertain dispatch is recovered through independent observation
of the original request, never another capture call. Missing evidence remains
blocked, including a dispatch claim whose commit reply was lost before IO.

The optional driver contract requires authenticated complete native/background
writer coverage and retained immutable capture identities for every original
source under one common boundary. Zero instrumented writers cannot satisfy
that contract. The independent receipt must match the operation and canonical
plan hash, contain the exact source roster, and provide a common UTC point no
earlier than the held configuration. The coordinator rechecks host admission,
worker authority, configuration and the complete held roster around provider IO.

A separate receipt digest preserves all original source capture identities as
well as the common point. A changed source identity under the same aggregate
checkpoint ID is rejected on recovery. The PostgreSQL intent write checks the
exact worker token, operation revision, live lease and held configuration in
the committing transaction. Lost commit replies are recovered by the next
worker against the retained intent/receipt, without recapturing the sources.

Both checkpoint journal resource kinds remain unsupported publication
strategies. This step does not release source holds, populate subordinate
snapshot/manifest journals, enter copying, publish a stage, or enable public
full-clone admission. No built-in qualified driver is installed. Native
provider implementations, independent capture-identity adoption into the
existing PostgreSQL/object workers, verified source-hold release and full
publication remain necessary. Live R2/OVH qualification remains deferred.

Validation: focused PostgreSQL tests pass for original-capture recovery,
worker takeover before commit, lost intent/capture/receipt replies, incomplete
or rewritten evidence, and the existing stable capture barriers. SQLC parity,
text encoding, shell quoting and ADR numbering checks pass. These are local
contract tests with a test driver, not native-provider qualification.
Pinned golangci-lint v2.4.0 reports zero issues for the API and state packages.

### Original snapshot and manifest adoption (2026-10-07)

A private adoption driver now reads subordinate captures by their original
common-checkpoint identities. It must independently verify snapshot ownership
under the existing clone snapshot request (including owner and idempotency
key), original request start time, immutable creation time and absence of
automatic expiry. For objects,
the original capture identity is the canonical version-manifest hash. The
driver reads that original complete manifest and verifies retention at the
pinned source through the worker lease deadline; a fresh listing at the same
timestamp is not adoption evidence. No built-in qualified driver is installed.

The coordinator reobserves the original checkpoint after reading subordinate
evidence and rechecks configuration, host admission and the complete held
source roster around IO and commit. Shared private receipt types preserve the
existing checkpoint proof encoding. Caller-supplied target identities and
mutable source definitions are not adoption inputs.

One PostgreSQL transaction imports retained snapshot receipts into the existing
snapshot journal, reserves private object target bucket rows from frozen
bindings, imports exact version manifests into the existing manifest journal,
and appends the complete dataset inventory with a private adoption digest.
The committing write checks the exact worker token, revision, live lease and
held configuration. A quota failure or invalid receipt rolls back the entire
adoption, including earlier snapshot imports and bucket reservations. Snapshot
dispatch claims already see retained state after adoption and cannot authorize
another capture. Target bucket reservation does not provision a remote bucket.

An append-only migration admits only a manifest-backed private target bucket
INSERT under the original owned hold and live capturing operation. It locks
the operation, guard, source and source fence while checking admission. The
complete original manifest is inserted before its target row in the same
transaction. Source rows, existing target rows, credentials and policy changes
retain the project-wide configuration guard; no session-setting bypass is used.

Recovery independently reads the original captures and verifies every imported
journal and target reservation. A lost commit reply reuses those original
identities. Missing or rewritten imported evidence stays blocked and cannot
be repaired by recapture. The adoption digest excludes the independently
observed object-retention deadline so lease renewal can verify continued
retention without rebinding immutable manifest content.

Source holds remain owned and closed. This step does not release holds,
provision targets, copy data, publish a stage or enable public full clones.
The checkpoint and adoption resource kinds still block copying/publication.
Native driver implementations and qualification, verified successful hold
release, target preparation and final configuration/publication inventory are
still required. Live R2/OVH qualification remains deferred.

Validation: focused PostgreSQL tests pass for lost adoption replies, immutable
snapshot/manifest identities, missing-journal refusal, quota rollback and held
configuration admission. Existing common-checkpoint, stable-barrier,
PostgreSQL snapshot and leased object snapshot tests also pass. The migration's
Up/Down/reapply SQL and admission query plan were checked in PostgreSQL;
the full migration chain runs through the new version in the test fixtures.
SQLC parity, text encoding, shell quoting and ADR numbering checks pass.
Pinned golangci-lint v2.4.0 reports zero issues for the API and state packages.
These remain local tests with a test driver, not native-provider qualification.

## Private successful source-hold release

A separate private successful-release protocol now follows atomic adoption.
Before native release IO, PostgreSQL stores the exact original checkpoint plan,
receipt and adoption digest. Plan/source types move into the state package with
unchanged JSON field order and encoding. Recovery verifies frozen bindings,
retained PostgreSQL snapshot receipts, complete original object manifests and
private target reservations against that original proof. It never rebuilds a
release plan from mutable source configuration.

The journal transitions from planned to requested once under the exact live
worker lease. Only a known committing dispatch claim authorizes native release.
Requested retries independently observe the original native request; a lost
claim acknowledgement or absent terminal evidence cannot authorize redispatch.
The stable native request identity is `release-<operation ID>`. A qualified
release driver must authenticate the original pinned placements and operation
ownership, release only the original native barriers, and preserve all original
immutable captures. No built-in qualified driver is installed.

Independent release evidence binds the request, plan, checkpoint receipt and
complete ordered source roster. Every source must report the original capture
identity, operation owner, pinned physical/data resource, released terminal
state and original terminal timestamp. The reader must also independently
verify original capture retention through the worker deadline. Retention
horizons may extend across leases without changing the immutable release hash.
Observation must never release, retry, recapture or regrant anything.

Local PostgreSQL and object write fences and the project configuration hold
remain owned while native release is uncertain. One transaction verifies the
original adoption again, records the independent release digest, marks owned
PostgreSQL fences released, deletes owned object fences, reopens the original
configuration generation and appends a private release marker. The final write
checks the exact worker token, revision and live lease; any failure rolls back
all local release effects. Unresolved shared PostgreSQL maintenance or object
grant revocation prevents settlement.

After a lost commit reply, a replacement worker reads the saved original plan
and reobserves the original native terminal journal and capture retention.
Successful replay leaves the operation revision unchanged and never reads or
clears newly acquired source holds. Source configuration changes after release
therefore do not rebind the capture or break recovery. Missing or rewritten
capture journals still fail closed.

This seam remains private and the operation remains capturing. The checkpoint,
adoption and release markers continue to block generic copying and publication.
Reserved object targets remain private and unprovisioned. Target preparation,
PostgreSQL restore, copy verification, complete publication inventory and
qualified native drivers remain necessary before public full-clone admission.
Live R2/OVH qualification remains deferred at the user's request.

Validation: PostgreSQL release tests pass for lost native/claim/commit replies,
source configuration changes and later holds, complete operation replay,
foreign or incomplete terminal evidence, stale workers, modified capture
journals and rollback of every local hold after an injected final write failure.
The verifier reads unpublished targets through the operation-owned private
lookup and normalizes stored snapshot timestamps to their original UTC instants.
The release migration's Up/Down/reapply SQL and indexed journal read plan were
checked in PostgreSQL; owned release journals explicitly block downgrade.
Configuration guard, schema coverage, snapshot, write-fence and target
reservation regressions pass, including the complete guard successor migration
round trip. SQLC parity and text encoding, shell quoting and ADR numbering
checks pass. These tests use a test driver, not native-provider qualification.
Pinned golangci-lint v2.4.0 reports zero issues for the API and state packages.

## Released-checkpoint target preflight

Private object target preparation now has a read-only preflight that renews the
worker lease before independently observing original release and capture
retention. It requires a completed durable release, validates its immutable
journals against the renewed deadline, and reads the exact reserved targets and
manifests from frozen bindings. Source configuration changes do not select new
versions or targets. Failed or incomplete retention evidence returns no targets.
The operation and resource inventory remain unchanged, and targets stay private.

This is the prerequisite for native target preparation. The generic bucket
provisioner currently retries creation after uncertain native replies; connecting
it requires an operation-owned creation recovery protocol first. PostgreSQL
restore, copying and publication remain gated. Live provider qualification is
still deferred.

Validation: PostgreSQL preflight tests pass after source configuration mutation,
confirm target reservations remain unpublished and unprovisioned, and reject
pending release or retention shorter than the renewed lease. The existing
checkpoint release recovery tests also pass. No live provider test was run.

## Private checkpoint object target creation recovery

Released checkpoints now have a separate private target creation journal. Its
original plan binds the operation, source and reserved target IDs, account/app,
pinned backend fingerprint, region, native name, original manifest and checkpoint.
The stable native request is `target-<operation ID>-<target ID>`; the plan digest
must be authenticated by a qualified provider's durable ownership journal.

Only a known committing planned-to-requested claim authorizes creation. Lost
claim acknowledgements and requested/ready recovery authorize observation only,
including worker handoff and lost native or local commit replies. A missing
original native journal blocks progress; it never selects or adopts an unowned
bucket. The general provisioning/recovery worker excludes common-checkpoint
reservations, including reservations before the release journal exists.

Independent original request evidence must prove the operation owner, exact
native resource and plan, original UTC creation time, and a currently private,
empty target. Original source release and capture retention are independently
checked through the renewed lease both before dispatch and after native IO.
One worker-fenced transaction records the creation digest and marks the private
reservation ready; failure of the final bucket update rolls back both effects.
Resource inventory and operation revision stay unchanged. A ready replay requires
the same original creation digest. Downgrade refuses any owned target journal.

This is a private qualified-driver seam with no built-in provider implementation.
It creates no credentials, copies no data and publishes nothing. PostgreSQL
restore, object copy verification, final publication inventory and native provider
qualification remain required. Target retirement also needs independent terminal
cleanup proof before this ownership journal can be removed. Live R2/OVH
qualification stays deferred.

Validation: PostgreSQL tests pass for lost native/claim/commit replies, worker
handoff, source mutation, foreign ownership/request/placement evidence, public
or nonempty targets, stale workers, retention loss after native IO, and rollback
of the journal and private bucket readiness after an injected final write failure.
Ready replay preserves the replacement worker's operation metadata and inventory.
General bucket claims/recovery exclude checkpoint reservations. The new migration
passes Up/Down/reapply and refuses downgrade with owned dispatch authority.
Original release, preflight, ordinary bucket lease/mutation, schema registration,
configuration-fence and target-reservation regressions pass. SQLC parity and
repository encoding, shell quoting and ADR numbering checks pass. These are
private-driver tests with real PostgreSQL, not native provider qualification.
Pinned golangci-lint v2.4.0 reports zero issues for the API and state packages.

## Private restore from a released PostgreSQL checkpoint

A qualified private driver can now restore the original retained PostgreSQL
snapshot after successful source release. This path authenticates the original
release/adoption journals and frozen bindings instead of rechecking mutable live
source database state. It renews the worker lease and independently verifies all
original capture retention before native dispatch and again before recording the
restored fork. Pending release and insufficient quota authorize no native IO.

The existing durable native restore owner remains the stable request identity.
Only a known committing request claim dispatches restore; lost claim/native/local
commit replies and worker handoff authorize observation of the original request.
Independent evidence must bind its exact owner, original snapshot/data resource,
capture point, creation times and stable target identity. Pending forks remain
pending; replacement or foreign evidence cannot be adopted.

Restored forks remain private native owners, without catalogue adoption or
resource inventory changes. Legacy restore/adoption paths reject common
checkpoint inventories so they cannot bypass retention checks or invalidate the
original release proof. Auxiliary SQL isolation, target catalogue adoption,
copy verification, publication and retirement remain separate requirements.
There is no built-in qualified checkpoint restore driver. Live R2/OVH tests
remain deferred.

Validation: PostgreSQL checkpoint restore tests pass for lost native/claim/commit
replies, source state changes, worker handoff, foreign owner/snapshot/source
proof, retention loss after native IO, pending forks, quota before dispatch and
unreleased checkpoints. Original operation inventory remains unchanged and
legacy restore/adoption stay blocked. Existing restore-worker and state-layer
quota, adoption, cleanup, substitution and lease-lock-wait regressions pass.
SQLC parity and encoding, shell quoting and ADR numbering checks pass. These
are private-driver tests against real PostgreSQL; native qualification was not run.
Pinned golangci-lint v2.4.0 reports zero issues for the API and state packages.

## Original fork SQL isolation and private catalogue adoption

A separate private isolation journal binds the released checkpoint, original
retained PostgreSQL snapshot, restored native fork owner, physical resource,
pinned backend and immutable capture/creation times. The stable native request
is `isolate-<operation ID>-<owner ID>`. Only a known committing dispatch claim
may apply SQL isolation; lost claim/native/commit replies and handoff authorize
observation of the original journal, never another isolation request.

Qualified drivers must isolate only the original fork's own authentication and
writer scope, without changing source/shared authentication or customer data.
Independent evidence proves complete writer closure, disabled inherited logins
and scheduled/background jobs, private scope, exact ownership and the original
closed roster. Observation checks current closure through the renewed worker
lease without regranting or repairing SQL. Original capture retention is checked
before dispatch and after native IO. Changed rosters, reopened writers, missing
native evidence and expired retention fail closed.

One transaction authenticates these proofs, transfers the existing native owner
into a private `checkpoint` catalogue row, and records the isolation digest.
The row remains provisioning, excluded from customer reads and general database
provisioning. No new fork, quota owner, target credentials or ready state is
created. Failure of the final isolation write rolls back catalogue insertion,
fork adoption and proof together. Replay reads the same unready owner without
mutating the operation inventory or original checkpoint proof. Native restore
replay recognizes an already adopted owner; SQL closure is rechecked separately.

Downgrade refuses any owned isolation journal. The qualified-driver seam has no
built-in native implementation. Data copy verification, usable stage database
preparation, credentials, publication and terminal retirement remain required.
Live R2/OVH qualification stays deferred.

Validation: real-PostgreSQL tests pass for lost isolation replies, worker
handoff, foreign or incomplete proof, changed rosters, reopened writers,
retention loss, private visibility and atomic catalogue/adoption rollback.
Migration round trips and refusal to downgrade owned journals pass. Existing
checkpoint restore, native adoption, quota, cleanup and schema registry tests
pass, as do SQLC parity, encoding, shell quoting and ADR numbering checks.
These tests exercise private test drivers; native provider qualification was
not run.
Pinned golangci-lint v2.4.0 reports zero issues for the API and state packages.

## Original checkpoint PostgreSQL data verification

A private verification journal binds the original retained snapshot and capture
point, exact isolated fork owner/backend, immutable isolation digest and existing
PostgreSQL copy byte cap. It requires catalogue adoption before reservation and
fresh original retention and SQL closure before dispatch. Only a known committing
claim may issue the bounded comparison. Lost claim/native/commit replies and
worker handoff observe the original native request without repeating data reads,
recapturing current source or restoring a replacement fork.

Qualified comparators must compare the complete canonical logical inventory and
contents of the retained snapshot and original fork, including schemas, empty
objects, table contents, sequences and large objects. Unsupported objects must
fail qualification or comparison, never be silently omitted. The driver must
use pre-existing operator-only read access, enforce the immutable per-side read
cap and worker deadline, and supply its qualified shared memory, spool and
account admission bounds. It may not alter data, authentication or SQL closure.
There is no built-in qualified native comparator. This seam does not substitute
provider restore success or a physical page checksum for data verification.

The terminal receipt requires an exact request/plan digest, complete equal
canonical content digests, read-only evidence, absent unsupported objects,
bounded per-side read counts and an original UTC comparison time. Recording it
rechecks the original checkpoint retention and the independently current
isolation proof through the work lease. Changed rosters, reopened writers,
expired retention, altered equal digests or substituted owners fail closed.
The immutable terminal digest prevents replacement proof on replay; final-write
failure leaves the requested owner available for observation-only recovery.

Verification remains private and does not change operation inventory, catalogue
readiness, credentials, publication authority or the original released checkpoint
proof. Downgrade refuses any owned verification journal, and its restrictive
foreign key retains the isolation authority. Usable stage database preparation,
credentials, complete publication and terminal retirement remain outstanding.
Live R2/OVH qualification remains deferred.

Validation: real-PostgreSQL control-plane tests with private test drivers pass
for lost native/claim/commit replies, observation-only worker handoff, substituted
owners, missing/unequal/incomplete/unsupported or over-budget data evidence,
changed terminal proof, reopened SQL writers, changed rosters, retention loss,
late-write rollback and private unready catalogue visibility. Verification and
predecessor isolation migration round trips and owned-journal downgrade refusal
pass. Existing checkpoint restore/isolation and state-layer native restore,
adoption, quota, cleanup and schema-registry regressions pass. SQLC parity,
encoding, shell quoting and ADR numbering checks pass. These tests authenticate
the protocol; they do not qualify a native comparator or perform live R2/OVH
qualification.
Pinned golangci-lint v2.4.0 reports zero issues for the API and state packages.

## Verified original fork private runtime readiness

A separate private runtime journal binds the original verification plan and
terminal digest, isolation authority, retained snapshot, exact native fork owner
and frozen database specification. Only a verified, isolated and catalogue-adopted
fork can reserve it. A known committing claim dispatches one qualified runtime
request. Lost claim/native/commit replies and handoff observe that original
request without another qualification probe, provisioning, replacement restore
or source recapture.

Qualified drivers must independently observe the original private runtime and
its exact immutable dataset, using existing operator-only read access. They
must preserve customer data and closed SQL writers/logins and may not create
credentials. Terminal evidence authenticates the original request and plan,
owner, physical fork, non-source dataset, complete frozen specification,
read-only private access and original readiness time. Independent current
runtime health must cover the renewed worker lease. Original data verification,
SQL isolation and capture retention are rechecked before dispatch and after
native IO; reopened writers, altered verification proof, changed ownership,
missing access or expired health/retention fail closed.

One transaction records the stable runtime receipt, pins its exact dataset and
changes the same private catalogue owner to `ready` with observed generation 1.
A failure of the catalogue write rolls back the receipt and readiness together.
Replay authenticates the original receipt and independently current health.
Every native-fork catalogue read now distinguishes an unready owner from a
ready owner backed by the original runtime/isolation/verification journals;
altered dataset, generation, role or specification is rejected. Prior restore,
isolation and verification coordinators can replay a qualified ready owner.

The catalogue role remains `checkpoint`, excluded from customer reads and the
general provisioning worker. Operation inventory and original checkpoint proof
remain unchanged, and ordinary credential preparation/publication gates are
not advanced. Fresh stage credentials and complete publication remain separate
requirements. Compensation can retire this exact ready fork and retains the
historical runtime proof; existing binding/child/read-owner guards remain in
force. Downgrade refuses any owned runtime journal and preserves the original
verification authority through a restrictive foreign key.

There is no built-in qualified native runtime driver. Live R2/OVH qualification
remains deferred, and private runtime readiness does not establish full stage
readiness or public one-command cloning.

Validation: real-PostgreSQL control-plane tests with private drivers pass for
lost qualification/claim/commit replies, observation-only handoff, source state
changes, incomplete/foreign runtime evidence, source dataset rejection, changed
specification, lost private read access and insufficient health coverage.
Post-IO SQL closure, original verification and retention loss and stale workers
fail closed. Final catalogue failure rolls back runtime proof and readiness;
altered catalogue dataset, generation and role and replacement runtime datasets
are rejected. Ready fork compensation and retirement replay pass. Customer reads
and the general lifecycle worker exclude the private owner. Runtime and prior
isolation/verification migration round trips and owned-journal downgrade refusal
pass. Original restore/isolation/verification and state-layer native adoption,
quota, cleanup and schema-registry regressions pass, as do SQLC parity, encoding,
shell quoting and ADR numbering checks. These tests validate protocol and
metadata ownership, not native driver qualification or live R2/OVH behavior.
Pinned golangci-lint v2.4.0 reports zero issues for the API and state packages.

## Fresh inactive checkpoint PostgreSQL credentials

A separate private credential journal derives each binding from the frozen
capture and exact original runtime-ready fork. It assigns a new generation-1
binding and native identity, retains the captured app, target scope, environment
key and access mode, and binds the original runtime/verification/isolation proof
and dataset. Source credential material is never read, copied or accepted as an
input. Reservation precedes encryption and any provider IO.

The worker generates 256 bits of fresh entropy, encodes a password and seals an
age envelope containing the immutable plan digest before claiming native work.
The namespace, plan digest, original key ID and ciphertext digest are checked
before dispatch. New centralized limits bound each encrypted envelope to 4 KiB
and each account to 4,096 owned journals, including planned owners. Account
locking serializes reservations; occupied ownership remains charged until an
explicit future retirement protocol. This caps retained credential-password ciphertext at 16 MiB
per account without relying on a provider retry to recover secret material.

Only a known committing claim can prepare the named fresh inactive native
identity with that original password. The adapter must prove exact original
request, envelope, owner, dataset, access, identity and creation time, no
source/inherited authority, private scope and unchanged original fork SQL scope.
Independent observation must prove the identity remains disabled through the
renewed worker lease. Providers unable to separate inactive credential ownership
from the original closed SQL roster cannot qualify this seam. Preparation may
not add SQL grants, enable logins/writers or publish app secrets.

Lost sealing/claim/native/commit replies and handoff reuse the original encrypted
material and observe original native intent without reissuing or repairing an
identity. Key rotation can open the original envelope during overlap; an absent
original key blocks dispatch before the claim, and never authorizes resealing.
Requested/prepared observation recovery needs no plaintext or key access.
Plaintext buffers are cleared after the synchronous native call, debug/JSON
representations redact the secret, and provider errors that could echo credential
input are replaced with a non-secret unavailable error.

Runtime health, original data verification, SQL closure and capture retention
are authenticated before dispatch and again after native IO. Changed scope,
access, ownership, proof or current disabled state fails closed. A final-write
failure leaves the original requested owner available for observation-only
recovery. Prepared identities remain private journal entries; no managed binding,
app-secret publication, source modification or operation-inventory change occurs.

Native fork cleanup refuses any owned credential journal so uncertain or prepared
identities cannot outlive a deleted dataset without explicit retirement evidence.
Downgrade likewise refuses owned journals and retains original runtime authority
through restrictive foreign keys. Activation, native credential retirement,
sealed connection-value preparation and complete publication remain separate
requirements. There is no built-in qualified native credential driver; live
R2/OVH qualification remains deferred.

Validation: the targeted credential, restore, isolation, verification and runtime
coordinator suite passes against PostgreSQL, alongside state/schema tests,
SQLC parity, encoding, shell-quoting and ADR-number checks; targeted lint
reports zero issues. Credential cases
cover both captured bindings sharing a database, lost replies and handoff,
proof rejection, prerequisite loss after IO, key rotation and envelope tampering,
late writes, migration ownership guards, account quota, cleanup blocking and
plaintext redaction. Native observations use the protocol test driver; these
checks do not establish live provider qualification.

### Private checkpoint PostgreSQL credential retirement

Compensation now has a separate credential retirement journal, pinned to the
original credential plan, preparation state, encrypted-material digest, request
time and terminal preparation digest. It never decrypts, reseals or rewrites the
original password journal. Planned, sealed, requested and prepared owners all
require an explicit native retirement receipt; generic identity absence does not
establish that a delayed preparation request cannot create authority later.

A qualified adapter must permanently fence the exact original preparation
request, remove only its named fresh identity, close its sessions and prove no
source authority or change to the original fork SQL roster. Its independent
observation binds the original preparation and retirement requests, plan, identity,
owner, dataset and normalized completion time. Providers unable to establish this
permanent fence cannot qualify. There is still no built-in qualified adapter.

Only a known committed claim dispatches retirement. Lost reserve/claim/native/
finish replies and worker handoff preserve original intent; requested and retired
recovery only observe it. An unknown claimed request without a native receipt
retains ownership and blocks database cleanup. Final writes and read-only replay
require the exact compensating worker, revision and live lease. Published bindings
or app-secret references reject this private retirement path. Changed native
proof or terminal receipt likewise fails closed.

Retirement authenticates captured binding and original runtime provenance without
requiring current database health or a new retention horizon. It remains replayable
after the original fork has been deleted. Fork deletion and local catalogue
retirement require a completed retirement journal for every credential owner of
the database, including multiple bindings sharing one fork. Retiring one identity
cannot release another identity's dataset. Original preparation and retirement
evidence survive compensation; downgrade refuses any retirement journal, including
completed records, through restrictive foreign keys and explicit ownership guards.

This is a private compensation seam, not full stage activation or publication.
Retained encrypted ownership continues to count toward the existing bounded account
ledger; ciphertext erasure and audited quota reclamation require a separate
retention protocol. Sealed connection values, activation, complete publication and
live provider qualification remain outstanding. Live R2/OVH qualification remains
deferred at the user's request.

Validation: the targeted PostgreSQL coordinator suite passes retirement,
credential preparation, native restoration, SQL isolation, data verification and
private runtime readiness against PostgreSQL. Retirement cases cover lost
reserve/claim/native/finish replies, invalid permanent-fence evidence, all four
preparation states, multiple binding owners, stale workers and handoff, late final
writes, empty/owned/terminal downgrade guards, immutable terminal receipts and
replay after fork deletion without credential keys. State/schema tests and SQLC,
encoding, shell-quoting and ADR-number checks also pass; targeted lint reports
zero issues. Native effects are supplied
by a protocol test driver; these results do not establish provider qualification.

### Private sealed checkpoint PostgreSQL connection values

Prepared inactive credentials can now own a private connection-value journal.
Its immutable plan binds the original credential plan, preparation receipt and
password-envelope digest to an independently attested target endpoint. The
qualified adapter must identify the exact endpoint, target owner, native resource,
dataset and fresh credential identity, with private scope, verified TLS server
identity, disabled logins, no source authority and unchanged SQL scope. Observation
is read-only; provider-supplied URLs, passwords and connection options are never
accepted. There is no built-in qualified endpoint adapter.

Hostnames are canonical lowercase ASCII DNS names or canonical IP literals without
IPv6 zones, capped at 253 bytes with 63-byte DNS labels. Database names are bounded
ASCII identifiers (letters, digits, underscore or hyphen), capped at 63 bytes, and
ports must be nonzero. Canonical IPv6 hosts are bracketed correctly in the generated
URI. Endpoint birth time and identity remain immutable while the independently
current attestation horizon covers the worker lease. Changed endpoint identity,
host, database, port, TLS proof, ownership or native scope fails closed.

The coordinator constructs a PostgreSQL URI with the original generation-one
identity/password and exact target host, port and database, requiring
`sslmode=verify-full`. It seals a plan-bound connection envelope with the current
age recipient, after opening the original password envelope only during key overlap.
It clears owned plaintext byte buffers and never sends plaintext to SQL, logs or
native endpoint observation. Password and connection URI strings exist transiently
while constructing the URI; Go strings cannot be explicitly zeroed. Missing original
keys retain planned ownership without authorizing password replacement or resealing.

Runtime health, original data verification, SQL closure, capture retention,
credential-disabled state and endpoint scope are authenticated at reservation and
again before the final seal commit. All writes and read-only recovery require the
exact capturing revision and live worker lease. A committed seal is immutable;
lost replies and handoff retain the original plan, recipient and ciphertext, and
sealed observation recovery needs no credential keys. Endpoint horizons are fresh
proof rather than part of the immutable plan. The original checkpoint inventory,
managed bindings and app secrets remain unchanged.

Each existing bounded credential owner can own at most one connection-value row,
with ciphertext capped at 4 KiB. Combined password and connection ciphertext is
bounded at 32 MiB per account by the existing 4096-owner ledger. Retained rows
continue to count until a future audited erasure/quota-reclamation protocol.
Downgrade refuses both planned and sealed connection ownership through an explicit
guard and restrictive credential foreign key. Credential retirement can still
release a fork because its permanent preparation fence makes retained private
connection ciphertext unusable; compensation cannot prepare new connection values.

This completes private value preparation, not stage activation or app-secret
publication. Activation, atomic binding/secret publication, retained-secret erasure
and live native provider qualification remain separate requirements. Live R2/OVH
qualification remains deferred at the user's request.

### Retiring unused adopted checkpoint captures

Capture retirement now accepts adopted snapshots and object manifests when the
operation never acquired native target or borrower intents. Each unused object
reservation must first have its authenticated release record. Deleted catalogue
labels alone do not authorize capture cleanup.

The terminal native capture proof and per-source catalogue retirement records
commit in one transaction. PostgreSQL snapshots become deleted with the original
identity and proof timestamp; frozen snapshot metadata, object manifests and
entries remain available to authenticate the original adoption. Completed replay
checks that evidence without provider calls. A failed catalogue write rolls back
the terminal proof, and downgrade refuses while retirement authority or proof
remains owned.

Captures used by native restores, copies, readers or credential preparations remain
blocked. Connecting their authenticated retirement proofs and whole-stage terminal
reconciliation remains outstanding. Public full-stage admission remains gated.

### Object dependency proofs before capture retirement

Adopted capture retirement now authenticates each recorded object creation and
optional copy against the frozen release, manifest and original placement. A
native intent requires its saved terminal target retirement proof, including
permanent closure of the original creation, copy and writers, target absence and
no native grants. An unused reservation still requires its separate authenticated
completion record. Orphan object intents fail closed, and publication withdrawal
remains mandatory.

The same dependency checks run during reservation, claim, terminal commit and
completed replay. Proof changes after dispatch leave capture retirement requested
and catalogue records owned; recovery observes the original request. Target proof
replay continues after snapshot catalogue retirement. PostgreSQL restore, reader,
copy-target and credential dependencies remain blocked pending their authenticated
retirement linkage. Public full-stage admission remains gated.

### PostgreSQL target dependency proofs before capture retirement

Capture retirement now authenticates terminal compensation for every recorded
PostgreSQL restore. The original frozen release, snapshot, restore owner and
optional isolation journal must match the saved compensation plan, and the deleted
restore must reference its exact native terminal proof digest. Missing native
proof cannot be replaced by deleted state or by missing catalogue dependencies.

Credential preparations require their original authenticated retirement proofs
and local publication withdrawal, rechecked even after target compensation has
completed. These checks also protect claim, terminal capture commit and completed
replay. Target and credential proof replay continues after snapshot retirement;
proof changes during dispatch leave the capture request pending for observation
recovery without another dispatch.

PostgreSQL copy readers and copy targets remain blocked until their complete
retirement provenance is connected. Whole-stage reconciliation and qualified
native provider adapters remain outstanding; public full-stage admission is gated.

### Permanent PostgreSQL copy dependency retirement contract

The private copy retirement contract pins the original adopted, isolated capture
and frozen SQL scope, plus the original reader and/or independent copy-target
ownership journals. Plans and proofs are bounded by
`PostgresCheckpointCopyRetirementMaxBytes` (2 MiB). Native observations must
permanently fence the original creation keys, close all reader operations
(including queued cleanup) and all copy writers, and prove each complete owner
namespace absent with no native grants. Source data, snapshot and capture must
remain unchanged.

Unknown native identities may remain unknown under owner-wide absence proof, or
be supplied by the qualified observer after an original request was dispatched.
Known identities cannot change; undispatched reservations cannot invent physical
identities. Proofs for omitted dependencies, protected source/capture identities,
missing closure and changed terminal replay are rejected. Legacy deleted/retired
labels and deletion receipts do not satisfy this contract.

The private durable journal now authenticates this original plan under the
compensation lease, including the exact completed source-compensation digest,
frozen bindings, capture adoption/isolation, reader scope and independent target
catalogue. Reservation replay cannot replace ownership. Claim commits
`planned` to `requested` once; recovery of a requested journal observes the
original native retirement request without another dispatch claim.

Terminal native proof, reader retirement, independent target deletion/quota
release and target retirement commit in one transaction. Reader/target rows carry
foreign-key links to that exact proof digest. Unknown physical identities remain
unknown in original catalogue rows; the native proof may report a discovered
identity without fabricating legacy deletion operation receipts. Re-read before
commit verifies the complete catalogue and proof agree, so any failed mutation
rolls back the proof and quota release.

PostgreSQL target compensation and capture retirement now authenticate these
complete copy proofs, including replay after native capture/snapshot retirement.
Legacy `retired` labels without proof links remain blockers; changed original
ownership, missing closure, changed terminal evidence and new borrowers block
cleanup. Empty journal migrations can replay up/down; a journal in any owned
state prevents downgrade.

The private native coordinator now renews the compensation lease, authenticates
original borrower ownership and commits a dispatch claim before native IO.
Lost reservation, claim, native, observation and finish replies recover from the
saved journal; requested recovery only observes, while terminal replay performs
no native IO. Adapter inputs have independent nested ownership records, and each
native call is bounded by the worker lease deadline. Invalid closure proofs,
cancelled workers and lease handoff leave the request owned and recoverable.

A qualified provider adapter and whole-stage reconciliation remain outstanding.
Public full-stage admission remains gated; these control-plane checks do not
qualify a native provider. Live provider qualification remains deferred.

Validation: focused PostgreSQL API tests cover lost reservation/claim/native/
observation/finish replies, worker handoff, cancelled finish, missing closure,
changed source/digest proofs, absent or partial borrower ownership, nested adapter
mutation and terminal replay without native IO. Existing durable journal and
parent cleanup regressions pass alongside them.

### Checkpoint terminal compensation gate

The generic operation transition now refuses `compensating` to `compensated`
for inventories containing common-checkpoint roots or evidence. Marking every
resource `compensated` is not proof of native cleanup, especially after unknown
capture, restore or isolation outcomes. Such operations remain recoverable in
`compensating`; legacy source-revision compensation remains available.

Opening this terminal transition requires an atomic whole-stage reconciler that
authenticates original source compensation, target and credential retirement,
publication withdrawal, and retained checkpoint cleanup. The individual journals
implemented so far do not establish that complete terminal condition. Public
full-stage admission and live provider qualification remain gated.

### Retained common-capture retirement proof contract

Terminal compensation additionally needs authenticated absence of retained
PostgreSQL snapshots and object manifests. The private capture-retirement plan
pins the complete original source-compensation journal, including its immutable
terminal proof. Pending source compensation cannot authorize capture retirement.
The contract covers unused capture intents, unknown capture outcomes, known
receipts and original release intents with unknown outcomes.

A native terminal observation must bind the original capture request and complete
plan digest, permanently fence that request, and cover the exact sorted source
roster. For each source it must prove absence of all artifacts in the original
capture owner's namespace, absence of native borrowers, and unchanged source data
and restored access. Known capture identities must match the original receipt;
unknown outcomes retain an empty identity and require owner-wide absence rather
than a fabricated replacement receipt or a single provider not-found result.
Terminal replay accepts only the saved observation digest. Retirement requires
no renewed source retention window.

This is a proof contract, not a durable journal, native dispatch coordinator or
authority to mark the operation compensated. The remaining store must authenticate
the frozen capture and completed source proof, gate on every original borrower
and target retirement, claim dispatch once, observe recovery without redispatch,
and retire retained local catalogue records atomically with the terminal proof.
Only then can whole-stage reconciliation authenticate this evidence alongside
publication withdrawal and target cleanup. Public full-stage admission remains
closed; live R2/OVH qualification remains deferred.

### Private capture-retirement worker coordination

The private worker now drives capture retirement through the authenticated store
journal and a qualified native-driver seam. It renews the compensating lease,
reserves the store-derived original plan, and commits its dispatch claim before
native IO. Driver calls share the worker deadline and receive separate deep copies
of the entire nested source-compensation plan and proof. Admission is checked
around dispatch, observation and terminal persistence.

Requested recovery only observes the original native request. Lost claim replies,
native acknowledgements and worker handoff never authorize another dispatch;
provider not-found leaves cleanup requested rather than fabricating a terminal
proof. A saved terminal proof is replayed through the authenticated store without
fresh native mutation or observation, including after a lost finish reply.

Recovery tests cover unused, unknown and known pre-adoption captures, durable claim
ordering, adapter mutation, lost reservation/claim/native/observation/finish replies,
worker handoff, stale and cancelled workers, incomplete native proof, admission
failure, pending source compensation and adopted-capture rejection. This remains
an internal seam with no built-in qualified R2/OVH driver or public full-stage
admission. Authenticated retirement of adopted snapshots/manifests and final
whole-stage reconciliation remain outstanding; live qualification stays deferred.

### Durable pre-adoption capture retirement

Capture retirement now has a bounded durable journal with an immutable original
source-compensation plan, once-only dispatch claim, terminal native observation
and digest. Reservation derives its authority from the authenticated saved source
compensation rather than caller-provided evidence. Every read, claim and finish
reauthenticates the complete original plan and operation-owned source-hold absence.
Configuration-clock, project, operation and app locks follow source compensation's
ordering, with lease authorization checked again before commit.

The first store path supports unused capture intents, unknown capture outcomes
and receipts recorded before local adoption. It refuses adopted snapshot or object
manifest catalogues and any recorded restore, object-target, PostgreSQL copy-reader,
copy-target or credential dependencies, including during reservation replay. A
closed or deleted state flag does not bypass this gate. Consequently this path
needs no local catalogue deletion and preserves all frozen evidence.

Only the first committed planned-to-requested claim permits native dispatch.
Lost claim replies and worker handoff recover the original requested identity
without another dispatch. A failed terminal write retains the request; identical
terminal proof replay succeeds, while changed source or retirement evidence fails
closed. Downgrade refuses planned, requested and completed journals, and the
source-compensation foreign key prevents deleting their original ownership record.

Tests cover original capture phases, pending or missing source evidence, lease
handoff, cancelled finish, partial catalogue adoption, terminal rollback and replay,
changed ownership and migration round trips and downgrade refusal. Native worker
coordination and authenticated retirement of adopted catalogues remain separate
work before final whole-stage reconciliation. Public full-stage admission stays
closed; live R2/OVH qualification remains deferred.

Validation: the targeted PostgreSQL coordinator suite passes connection-value
preparation, credential retirement/preparation, native restoration, SQL isolation,
data verification and private runtime readiness. New cases cover original-password
URI contents and TLS options, IPv6, hostile or foreign endpoint proofs, current
proof changes before the final write, lost reserve/seal replies and worker handoff,
key rotation/missing keys, immutable ciphertext and bounds, late-write recovery,
empty/owned downgrade guards, and retirement compatibility. State/schema tests,
canonical endpoint component tests, SQLC parity, encoding, shell-quoting and ADR
number checks also pass. Targeted lint is clean after applying equivalent boolean
character checks and rerunning their endpoint tests. Native effects use the
protocol test driver; these results
do not establish live provider qualification.

### Private checkpoint PostgreSQL activation

Activation freezes one complete manifest of every captured PostgreSQL binding
before enabling any identity. Each member must have an original prepared inactive
credential and a sealed connection value. The manifest pins those plans, native
receipts, envelope digests and connection key IDs, sorted by source binding ID.
Reservation atomically attaches all connection rows; a subset cannot dispatch.
There is one manifest per operation, bounded at 16 MiB and by the existing
4096-credential account ledger. Restrictive foreign keys and an explicit downgrade
guard retain both planned and completed activation ownership.

Current runtime, data, SQL closure, disabled-credential, endpoint and retention
proofs are required at reservation and again before the activation claim. Only a
known committed claim may dispatch the named native intent. Its qualified adapter
may enable only the fresh prepared identities and grant only their frozen access
on the pinned datasets. It cannot create identities, change passwords, inherit
source authority, enable original jobs or publish secrets. Activation requires no
credential decryption or plaintext inputs. There is no built-in qualified adapter.

Once activation is requested, recovery observes the original intent without
redispatch. Enabling writers invalidates the old closed-roster and equal-data
proofs, so completion instead requires independently current exact grant scope,
all identities active, no inherited or source authority, disabled scheduled jobs,
private endpoints, verified TLS and pinned datasets. Partial or unknown activation
retains ownership and blocks completion. The original receipt is immutable while
health and original capture retention must cover the current worker lease. Every
write and replay remains fenced by the exact capturing worker and revision.

Compensation pins the activation request and manifest digest into each credential
retirement plan, including planned, uncertain and completed activation. The native
retirement proof must permanently fence delayed activation of that identity before
fork cleanup can proceed. Removing the owned grant delta must preserve source and
unowned SQL authority. Historical retirement plans without activation retain their
original serialized hashes. Retirement remains replayable after fork deletion and
does not depend on credential keys or a live database health horizon.

Activated identities remain private: this step creates no managed bindings or app
secret references and does not open the public full-stage clone gate. Atomic
binding/secret publication, audited retained-secret erasure and quota reclamation,
and qualified native provider adapters remain outstanding. Live R2/OVH
qualification remains deferred at the user's request.

Validation: PostgreSQL activation tests cover lost reserve/claim/native/finish
replies, worker handoff, incomplete or duplicate manifests, missing sealed values,
changed endpoints, current prerequisite loss, partial or foreign grant proofs,
health horizons, late-write recovery, empty/owned/completed downgrade guards,
immutable receipts and activation-fenced retirement through fork deletion. The
state suite includes legacy retirement hash compatibility and schema coverage.
Native effects use the protocol test driver; these tests do not establish live
provider qualification.

Connection sealing, credential retirement/preparation, SQL isolation, native
restoration and private runtime regression groups also passed. The combined API
run reached its 15-minute limit during verification; the complete verification
group then passed separately. Targeted lint reports zero issues, and SQLC,
encoding, shell-quoting and ADR-number checks pass. An initial API attempt exhausted
test-database disk space; obsolete build cache was removed before the rerun.

### Checkpoint PostgreSQL app-secret envelope conversion

The checkpoint connection journal is a private namespaced envelope containing a
plan digest and connection bytes. It is not an application secret envelope and
cannot be copied directly into `app_secrets`. A conversion seam now authenticates
its original activation-manifest member, connection key/ciphertext digest,
credential plan and preparation receipt. It opens the original password and
connection envelopes during key overlap, verifies the complete canonical URI
against the pinned identity, original password, endpoint, database and
`sslmode=verify-full`, then seals an app-readable one-value envelope to the current
recipient with the standard keyed value fingerprint.

The result retains the original account, app, target scope, environment key,
fresh binding ID, access and generation-one credential reference. Secret class is
persistent and version is one. No new native credential or password is requested.
Owned plaintext byte buffers are cleared; transient Go URI/password strings retain
the same zeroing limitation as connection preparation. Missing original keys,
changed ownership, foreign namespaces, mismatched plans, altered passwords,
source endpoints and weaker TLS options fail without disclosing private values.

This seam only prepares ciphertext in memory. It is not yet wired to a publication
writer, persists no binding or secret, and grants no publication authority. The
remaining writer must journal the complete original set, authenticate current
activation at its final commit, enforce target secret quotas and collisions,
commit bindings and secrets atomically, and provide compensation before native
retirement. The public full-stage gate and deferred live qualification are unchanged.

Validation: focused conversion tests pass application-envelope decryption, current
recipient rotation, original-password/endpoint/TLS preservation, ownership and
fingerprint checks, plus rejection of changed manifests, keys, ciphertext,
preparation receipts, unsealed values, namespaces, plans, passwords, endpoints,
TLS options and missing keys/HMAC configuration. Existing managed PostgreSQL
credential/connection helper tests also pass. SQLC and repository policy checks
are clean. These are cryptographic preparation tests, not publication or live
provider qualification.

### Atomic private checkpoint PostgreSQL binding publication

One transaction now materializes the complete original activated PostgreSQL
binding matrix and its app-readable encrypted secrets. It authenticates the frozen
activation manifest, sealed connection ownership, original credential/runtime graph,
current exact native grant scope and health, and current capture retention. Every
member must match its original account, app, target scope/key, binding identity,
access, credential reference and generation. It locks apps and secret targets,
rejects existing target secrets, and enforces the account plan's current per-app
secret quota. A collision, partial set, invalid member or late journal failure rolls
back all binding and secret writes.

The publication journal commits the original normalized secret envelopes with the
activation-plan and terminal-receipt digests. A lost reply or worker handoff reuses
that complete immutable set without credential keys or resealing. Replay still
requires independently current activation/retention proof and verifies every owned
binding and secret against the journal. Shared activation recovery accepts only
metadata authenticated by this publication journal. Foreign references, changed
ciphertext, scope, access, generation, rotation/cutover state or secret delivery
state fail closed.

Compensation first authenticates and withdraws the complete owned set atomically:
it removes its app-secret rows, tombstones its bindings and records withdrawal.
Native credential retirement cannot begin through the coordinator until withdrawal
succeeds. Lost withdrawal replies are replayable without keys; retained journals
and tombstones remain authenticatable after the original fork is deleted. Changed
or extra references block withdrawal without deleting unrelated metadata. Native
retirement still requires the permanent preparation and delayed-activation fences
before fork cleanup. Withdrawn publication cannot be republished.

There is one bounded publication journal per activation, with a 24 MiB plan cap
and the existing 4096-credential account ledger. App-readable envelopes retain the
4 KiB per-owner cap. Password, checkpoint connection, journaled app-secret
and live app-secret ciphertext together are bounded at 64 MiB per account by
the existing owner ledger; withdrawal removes the live app-secret copy.
Retained journal ciphertext continues to count as owned material; audited erasure and quota reclamation remain separate work. Restrictive
activation foreign keys and an explicit downgrade guard preserve both published
and withdrawn ownership.

This is PostgreSQL metadata publication inside the private target. Database role
remains `checkpoint`, operation resources remain the original checkpoint inventory,
and no release set or serving graph is published. The internal helper is not yet a
qualified full-stage worker. Complete object-storage publication, integration of
the common resource graph with workload/configuration materialization and final
release publication, and qualified native adapters remain required. Live R2/OVH
qualification stays deferred at the user's request.

Validation: the final PostgreSQL publication suite passes lost commit replies,
keyless worker handoff and activation replay, complete-set rollback for invalid
members, quotas, collisions, late journal writes, health/retention loss and stale
workers; withdrawal/retirement through fork deletion; immutable owned metadata;
empty/published/withdrawn downgrade guards; and withdrawal rollback/recovery.
Scope corruption is injected only in a disposable database by temporarily disabling
its owner trigger and restoring it before replay checks. An extra binding reference
is rejected by the database's unique-owner index. Initial fixtures hit these
existing guards before reaching the intended assertion and were corrected.
Activation, app-secret conversion, credential retirement and affected parent
migration regression groups also passed. State/schema tests and SQLC, encoding,
shell-quoting and ADR-number checks pass; targeted lint reports zero issues.
Native effects use the protocol test driver and do not establish live provider
qualification or complete stage publication.

### Checkpoint PostgreSQL workload-value preparation bridge

Committed private PostgreSQL publication inputs now include canonical workload
preparations indexed by the original source binding. The transaction authenticates
and locks the original activation, credential/runtime graph, publication journal
and live owned rows before projecting any preparations. Each preparation retains
its original independent target database, fresh binding/identity, target app/scope,
environment key, access, generation and committed encrypted envelope. The standard
workload-value preparation hash covers the resulting normalized metadata. The
projection copies ciphertext buffers and neither decrypts nor reseals secrets.

The bridge requires the complete original manifest, matching activation and
publication digests, and exact operation/account/project/scope/revision ownership.
It rejects withdrawn or inactive publication, missing or duplicate source owners,
and changed secret ownership. Before publication, inputs still contain only the
original connection/credential preparation material; they provide no committed
workload preparations. Keyless worker handoff recovers the same canonical set.

These preparations allow the existing workload-value calculation to substitute
fresh PostgreSQL envelopes while preserving captured customer variables. They do
not create a legacy restore ledger or provide independent resource publication
proof. Configuration materialization and final release publication remain gated;
the private helper is not yet wired to a qualified full-stage worker. Object-storage
publication, the complete common resource graph and qualified native adapters
remain prerequisites. Live R2/OVH qualification remains deferred.

Validation: focused unit tests pass committed-envelope substitution, captured
variable preservation, ciphertext buffer ownership, and rejection of inactive,
withdrawn, partial, duplicate or changed operation/account/scope/generation and
digest ownership. PostgreSQL publication tests pass original-envelope projection,
lost replies, keyless handoff and rejection of changed ciphertext, scope and
binding access, alongside the existing publication/withdrawal suite. Existing
workload-value and resource-publication fence regressions pass. Native effects
use the protocol test driver; this is not live provider qualification.

### Checkpoint PostgreSQL workload binding graph

Committed publication inputs now also return the complete PostgreSQL binding graph
for the authenticated frozen workload catalogue. Each edge ties its source app,
effective scope, binding-catalogue digest, binding and database to the original
independent target definition. Target definitions retain the captured database
spec, backend placement, environment key and access, and use the original fork's
catalogue name, owner, native/data resource identities and generation-one binding
and credential reference. They match the private live catalogue authenticated and
locked by activation/publication replay.

The projection checks the complete original binding roster and exact preparation
envelopes, and rejects missing, extra or duplicate source/target owners, source
identity reuse, changed specs/backends/data origins and replacement credentials.
Shared source databases must retain one identical independent target database;
different source databases cannot collapse into one target owner or physical
resource. Opaque physical identities are compared within their backend ID,
placement fingerprint and native/data resource kind. Identical strings in different
placements or resource namespaces do not imply shared physical authority.

Edges are sorted by original source binding, and the graph digest binds the
operation, target environment, original configuration revision and activation and
publication digests. Reordering workload views or keyless worker handoff yields
the same graph. The graph copies target definitions without changing the frozen
capture and contains no password or encrypted secret material.

This is the PostgreSQL component of the common workload resource graph. It remains
a private read projection, creates no workload specs or deployments, promotes no
database role and publishes no release. Object-storage binding publication and
its graph, complete configuration materialization and final release proof remain
required. Public full-stage cloning stays gated; live R2/OVH qualification remains
deferred at the user's request.

Validation: focused unit tests pass shared-database preservation, distinct fresh
binding ownership, stable graph digests under deterministic workload permutations,
target-definition hashing and capture-copy isolation. They reject missing, extra
and duplicate owners, modified source hashes/specs/backends/data origins, split or
merged database relationships, source and target physical identity reuse, and
changed preparation envelopes/digests. Namespace tests accept equal opaque IDs
across different backends, placement fingerprints or native/data resource kinds.
The PostgreSQL publication suite passes full target-definition equality with the
live owned catalogue, stable graph/provenance through lost replies and keyless
handoff, and the existing publication/withdrawal regressions. Workload-value and
resource-publication fence regressions pass. Native effects use the protocol test
driver and do not establish live qualification or complete stage publication.

### Private retained-object verification journal

Read-only object verification now has a separate durable `planned -> requested
-> verified` journal, bound to the original released capture, manifest, ready
private target creation receipt, placement and physical owner. A committed claim
is the sole comparison dispatch authority. Lost claim, comparison or finish
acknowledgements recover by observing the original request; an unknown request
cannot be restarted. Each claim and finish reauthenticates the capturing worker,
retained source horizon, frozen inventory and private target with no credential
or access-grant rows. No source listing, bucket creation, copy, policy change or
credential publication is authorized by this journal.

Qualified comparison must cover every original pinned body and supported
metadata field, the entire target key set, empty objects and empty buckets. Its
logical source and target digests exclude placement-specific version IDs and
ETags and must match. Unsupported metadata, missing or extra keys, partial reads
and active writers fail closed. Observe must attest current privacy, absent
credentials, closed writers and unchanged contents through the current lease.
The original comparison receipt is immutable across handoff; only its freshly
observed closure horizon may advance. Requests are limited centrally to 16 MiB
and 5 TiB of comparison reads per side. These limits grant no storage entitlement
or native write authority. Downgrade refuses any owned verification row.

Protocol tests exercise lost comparison and commit replies, unknown claim
recovery without dispatch, worker handoff, immutable verified replay, changed
contents and guarded migration round trips. Unit proof tests reject mismatched
owners, requests, digests, counts, bytes, metadata coverage, privacy, credentials,
writer closure and timestamps, and cover an empty inventory. The private
coordinator has no qualified built-in provider or public worker wiring. Native
copying, object credential/binding publication and complete stage publication
remain outstanding; live R2/OVH qualification remains deferred.

### Once-only retained-object copy authority

Private object targets now have a durable `planned -> requested -> copied`
journal. Its immutable plan contains the original inventory and creation receipt,
pinned source versions, physical source and target placement, bounded byte count,
and the original worker's UTC write deadline. Reservation refuses an existing
verification journal. Only a committed claim can dispatch a native copy, and a
changed lease cannot claim a planned request with a different write deadline. Requested
and copied recovery observes the original request without redispatching it.

A qualified provider must atomically require the originally created empty,
private target without other writers, bind every write (including delayed
requests) to the exact request and deadline, copy only the pinned bodies and
supported metadata, and permanently close all writers before issuing its
terminal receipt. A client timeout alone does not qualify as a native write
fence. Copy observations must prove complete original key/byte coverage, no
unsupported objects, privacy, absent credentials, permanent writer closure and
unchanged contents through the current lease. Completion timestamps must lie
inside the original request's write window. Terminal receipts are immutable
across handoff; only fresh closure horizons can advance.

Verification now requires an authenticated completed copy and binds its receipt
digest into the original comparison request. Existing copyless verification
requests fail closed; they cannot authorize copying or be silently relabeled.
Every copy claim/finish revalidates the frozen manifest and target, capturing
worker, source retention and absence of grants. The existing 16 MiB request and
5 TiB logical byte bounds also constrain copy inventory; these grant no storage
or IO entitlement. Downgrade refuses any owned copy journal row.

Protocol tests cover lost claim, native and finish acknowledgements, observe-only
handoff, unchanged receipts, source retention and worker replacement, transaction
rollback, deadline-extension rejection, gated verification, copy/verification
integration and guarded migration round trips. This is private coordination for
a qualified native driver, not provider qualification: no built-in R2/OVH driver
or public worker wiring is enabled. Credential/binding publication, retirement
and complete stage publication remain outstanding. Live provider tests remain
deferred at the user's request.

### Verified object credential issuance inputs

Private object credential planning now reads the complete original binding
catalogue under the capturing worker lease, original release/retention proofs,
and locked copy, verification and target journals. Every frozen object bucket
must have a completed authenticated copy and verified comparison. The projection
binds each original app, source scope and binding-definition digest to its
original bucket definition, private target identity, copy receipt and verification
plan/receipt digests. It does not reread current source credentials or decrypt
source secrets, and any failed authentication returns an empty result.

The canonical input roster preserves standalone credentials, labels, permissions,
managed app ownership/prefixes and platform API-key access grants. Managed slots
retain all six original secret key names in the target stage scope; standalone
credentials acquire no app secret slots. Missing, extra or duplicate buckets,
reused target ownership, source/target identity reuse, cross-app credential
ownership, duplicate credential IDs and colliding managed key slots fail closed.
Physical ownership is scoped by backend and placement fingerprint. Sorting app
and bucket edges makes input digests stable across worker handoff without
mutating the frozen catalogue. The existing 16 MiB checkpoint metadata bound also
limits this projection.

Unit tests cover complete managed/standalone/grant rosters, stable ordering and
copy isolation, incomplete proof matrices, source hash/scope/ownership changes,
physical aliases and backend namespaces. Database tests cover verification
prerequisites, exact frozen definitions, unchanged inputs across handoff, stale
workers, expired retention and changed target privacy. These inputs grant no
native issuance or publication authority. Durable fresh credential reservation,
qualified issuance/revocation, sealed target values, atomic binding publication,
retirement and final stage publication remain outstanding. Provider qualification
and live R2/OVH tests remain deferred; public full-stage cloning stays gated.

### Durable fresh object credential identity reservations

The private capturing path now atomically reserves the entire verified object
credential matrix before issuance. An operation-owned immutable journal stores
the complete authenticated input graph, including original access-grant policies,
and a fresh UUID for every managed or standalone source credential. Each member
binds its original app, source bucket and credential to the verified target
bucket. A plan digest authenticates the full snapshot and identity matrix; the
existing 16 MiB checkpoint metadata bound applies to the whole reservation.

Reservation and every replay rebuild the original input graph under the same
transaction locks and worker fences as verification. Retries and worker handoff
return the committed identities without regenerating them. Missing, extra or
reordered members, altered definitions, changed proof receipts, invalid or reused
identities, and pre-existing credential rows fail closed. Failed insertion or a
worker expiry before the final commit returns no identities and rolls back the
journal. A downgrade refuses any owned reservation, including an empty matrix;
an empty graph is not evidence of native issuance or final publication.

Tests cover complete managed/standalone matrices, defensive copies, stored-plan
round trips, member and grant tampering, empty graphs, lost reservation replies,
worker handoff, stale/late-expiring workers, expired retention, insert rollback,
and guarded migration round trips. These rows contain no source or target keys
and confer no native grant dispatch authority. A separate once-only issuance and
observe/revocation protocol, sealed target values, atomic object binding and grant
publication, retirement and final stage publication remain outstanding. Native
R2/OVH qualification and live provider tests remain deferred at the user's request;
public full-stage cloning stays gated.

### Private sealed object credential matrix

After verified identity reservation, private checkpoint coordination now prepares
fresh Gregale S3 gateway signing keys and all six managed runtime values. These
are local gateway credentials; native grants used outside Gregale remain under
the separate provider qualification/revocation protocol. Source signing material
is never opened. Each preparation uses its committed fresh credential ID and
preserves original labels, permissions, managed ownership, prefix and stage scope.
Standalone credentials acquire no app-secret slots. Gateway endpoint and region
are pinned with the sealed matrix; bucket values use the operation-owned deterministic stage name.

An operation-owned journal commits the complete sealed matrix atomically under
original retention, copy/verification, target privacy and worker proofs. The
reservation digest binds every member to the full original grant and credential
roster. Current target logical names and scopes are additionally authenticated
against the original operation-owned reservation before any credential preparation/replay.
The matrix digest covers credential ciphertext, public access-key IDs and every
sealed runtime envelope and ownership field. Payloads use the existing 16 MiB
checkpoint metadata bound; this preparation grants no secret-count or credential
quota entitlement for later publication.

Recovery reads the committed matrix before key generation, without decryption,
recipient or HMAC-key availability. Concurrent proposals reuse the first committed
matrix and cannot replace its keys. A failed transaction or late worker expiry
returns no values and leaves no journal. No normal credential or app-secret rows
are inserted, so the signing keys confer no usable gateway access. Owned sealed
journals prevent downgrade. Empty credential matrices require no key material
and confer no publication authority.

Unit and database tests cover matrix completeness, sealed-envelope/identity
linkage, metadata tampering, lost commit acknowledgement, first-writer recovery,
worker handoff without encryption keys, late-expiry rollback, no premature
publication, target-name changes and guarded migration round trips. Gateway
credential and binding publication, API-key grant publication, native grant
qualification/revocation, retirement and final stage publication remain separate
steps. Live R2/OVH qualification remains deferred at the user's request; public
full-stage cloning stays gated.

### Authenticated object publication plan

A private read-only publication plan now projects the complete frozen object
matrix and committed sealed values under the current worker transaction. Every
bucket remains represented, including buckets with API-key grants and no gateway
credentials. Target bucket IDs, original source edges, sealed credential and app
secret preparations, and sorted API-key grants are bound to the frozen-input,
identity-reservation and sealed-value digests. Nested ciphertext and secret slices
are copied so consumers cannot mutate the underlying authenticated inputs.

Plan reads reauthenticate retained original checkpoints, copy and verification
receipts, private target ownership and logical names, and the reserved identities.
Worker authorization is checked before and after the transaction; errors return
no plan or sealed material. Recovery derives the same plan without opening keys
or creating any normal credentials, secrets or grants. This is publication intent,
not a quota reservation or an API-key eligibility decision: those checks must
occur under locks in the future atomic publication transaction.

Tests cover the complete matrix, defensive copies, grant-only and empty graphs,
reservation linkage, stale workers, handoff without encryption keys, and tampered
sealed journals. Atomic object credential/binding/API-key grant publication and
its exact-ownership replay remain the next implementation step. Native grant
qualification/revocation, retirement and final stage publication remain required;
live R2/OVH qualification remains deferred and public full-stage cloning gated.

### Atomic private object metadata publication

The private checkpoint coordinator now publishes the complete authenticated
object publication plan in one database transaction. It inserts fresh Gregale
S3 gateway credentials, the six managed runtime secrets, and frozen API-key
access grants, together with an operation-owned publication journal. Standalone
credentials gain no secret slots; grant-only buckets remain in the matrix.
Native provider credential issuance is not implied by this local metadata step.

Admission locks current account entitlement, project apps, secret slots, target
buckets and account API keys. Current credential/secret quotas apply across the
whole matrix, including existing secrets in every scope. Occupied secret slots
are rejected rather than overwritten. Grants require same-account active/grace
keys, the requested storage scopes and no admin scope. Grant insertion checks
the exact capturing revision, worker token and live lease. Retained original
checkpoints, copy and verification receipts, reserved IDs and target privacy
are reauthenticated before publication; worker authorization is checked again
before commit. Any failure rolls back credentials, secrets, grants and journal,
and returns no sealed material.

Recovery accepts existing normal rows only through the committed publication
journal and its exact sealed plan. Every bucket's complete credential and grant
roster is checked, including unexpected revoked/rotation rows. All secrets
referencing a credential are checked across apps/scopes, with exact envelopes,
owner fields, persistent version one and pending delivery. Verification and
reservation replay permit only this proven whole-matrix ownership; a journal
cannot authorize a different source/target bucket edge. Gateway resolution and
API-key authorization continue to require final operation ready state, so this
private transaction creates no customer-visible gateway access.

Database tests cover managed/standalone credentials, grant-only buckets, lost
commit replies and worker handoff, stale workers/expired retention, changed
grants/secrets, revoked/under-scoped/admin keys, occupied slots, current quota
failure, late worker expiry, complete rollback, and guarded migration round
trips. Withdrawal/retirement and the final stage publication bridge remain
separate implementation steps. Live R2/OVH qualification remains deferred at
the user's request and public full-stage capture stays gated.

### Private object publication withdrawal

Private checkpoint compensation now atomically withdraws the complete local
object publication matrix. Only a compensating operation's current worker lease
can perform this transition. The sealed plan and all normal credential, secret
and API-key grant rows are authenticated before mutation. Managed secrets and
exact grants are removed; standalone and managed gateway credentials remain as
revoked audit rows. Every credential revocation shares the journal's immutable
transaction retirement timestamp. The original plan and sealed values remain
owned, and withdrawal grants no native-provider deletion/revocation authority.

The journal moves permanently from published to withdrawn. Replay requires the
same revoked credential payloads and retirement stamps, no secrets referencing
those credentials, and no target grants. Unexpected credentials (including
revoked rows), changed grants, foreign/missing secret owners, changed target
names and corrupt journals fail closed. Replay works after owned target buckets
enter deleting/deleted state, while preserving their operation/app/scope/name
ownership. Revived credential rows are rejected rather than silently repaired.
Unrelated app secrets and original production credentials/grants are untouched.

Worker identity, revision and live lease are checked before and after the
transaction. Late expiry rolls back the entire withdrawal; a lost commit reply
is recovered by worker handoff without decrypting or regenerating keys. An absent
publication is a no-op under the same compensation fence, not proof of native
cleanup. A capturing worker cannot withdraw or re-publish retired metadata.
Downgrade refuses owned retirement evidence. The private coordinator provides
an admission-checked, renewed-lease withdrawal entry point for use before native
target cleanup; public capture remains gated.

Database tests cover lost acknowledgement/handoff, stale workers, exact revoked
stamps, unrelated/source preservation, replay after bucket deletion, ownership
tampering, extra revoked rows, late-expiry rollback/retry, revival rejection,
absent journals, state fences and guarded migration round trips. Native object
target retirement/cleanup and final stage publication remain further steps. Live
R2/OVH qualification remains deferred at the user's request.

### Private native object retirement proof contract

The next compensation step now has a private immutable retirement plan and proof
validator. The plan pins the original target creation journal, its request state,
claim timestamp and observation digest, plus the original copy journal when one
exists. The original physical source resource is included independently of the
copy, so compensation before copying still binds source preservation. Request
digests cover the placement, owner, manifest, checkpoint, pinned copy inventory
and original write deadline; no new inventory, credential or worker token is
introduced.

A retirement receipt must name the exact retirement, creation and optional copy
requests and their digests. It must attest permanent fencing of creation and
copy, permanent closure of all writers, absence of the native target and native
grants, and preservation of the original source. A currently absent target is
insufficient evidence because a delayed creation or copy request could recreate
it. Even planned requests require permanent fencing. Copy provenance requires a
completed original creation and the same target/source/creation digest. Proofs
require a UTC microsecond timestamp after the retirement claim, which cannot
precede the original claims. Terminal replay requires the exact original proof
digest. Expired source retention or an expired copy write deadline does not
prevent cleanup.

Focused tests cover planned, requested and completed original requests, unknown
copy outcomes after deadline expiry, foreign owners/targets/sources, changed
request digests, missing permanent fences, remaining grants, source mutation,
invalid timestamps, inconsistent journal provenance and changed terminal proofs.
This is a proof contract only: frozen-journal authentication, a durable once-only
retirement journal, atomic bucket-state completion and the private compensation
coordinator are still required before dispatching any native deletion. Local
publication withdrawal is not native retirement proof. No provider adapter or
public full-stage path is enabled; live R2/OVH qualification remains deferred.

### Private durable native object retirement

Private checkpoint compensation now reserves, claims and finishes native target
retirement through an append-only SQLC journal. Only the operation's current
compensating worker lease can use it. The original released checkpoint, frozen
bindings, manifests and deterministic private target placement are authenticated
before every transition. The original creation record and optional copy record
are pinned in full, including unknown outcomes. Copy inventory must match the
original manifest and source placement; any existing comparison also witnesses
completed original copy and its unchanged digest. Local publication must already
be withdrawn with its entire revoked credential audit matrix, secrets and grants
matching exactly. Foreign credentials, including revoked rows, remain blockers.

Claim changes planned to requested and commits before granting dispatch. Failed
or lost claim acknowledgement grants no dispatch authority. A requested or
retired journal is never dispatched again, including after worker handoff. If a
claimed request has no independently available closure receipt, compensation
stops until that proof becomes available; absence does not justify retrying the
native write. Missing creation means no native request was locally authorized,
not proof of native bucket deletion. Missing or changed dependencies of an
existing creation are conflicts rather than skipped cleanup.

Finish validates the permanent-fence/source-preservation receipt defined above,
then records it and marks the exact owned bucket deleted in one transaction.
The lease is checked again after both mutations. Late expiry rolls back both
changes. Terminal replay authenticates the same receipt and requires the bucket
to remain deleted; revival or changed provenance is rejected without repair.
Compensation alone can authenticate original placement metadata after sibling
target deletion. Capture, creation, copy and publication retain their existing
live-target checks. Retained original checkpoint journals remain necessary for
provenance, but source health and renewed provider retention are not cleanup
prerequisites. Retirement request plans are bounded by
`ObjectCheckpointRetirementPlanMaxBytes` (17 MiB, including original copy
inventory and creation metadata). Downgrade refuses every owned journal state,
including completed retirement evidence.

The private coordinator withdraws local object publication before native IO,
renews the compensation lease per source, checks admission around dispatch and
observation, and processes only frozen source bindings. It accepts a qualified
retirement/observation adapter; no built-in R2 or OVH adapter is enabled. Tests
cover lost reserve/claim/native/finish replies, immutable worker handoff, partial
creation/copy, planned requests, unknown outcomes, no-creation behavior, stale
workers, admission fences, foreign placement/credentials/grants, changed copy
provenance and deadlines, late expiry before and after bucket mutation, atomic
rollback, changed terminal receipts, revival and guarded migration round trips.
Native provider qualification and the final full-stage publication bridge remain
outstanding. Public full-stage capture stays gated, and live R2/OVH qualification
remains deferred at the user's request.

### Private cleanup of unused checkpoint object reservations

Compensation now distinguishes unused local reservations from targets with any
original native creation journal. The latter still require qualified permanent
native retirement, even when the original creation is only planned. An unused
reservation can be marked deleted without native IO only after authenticating
the original released checkpoint, frozen bindings, manifest and deterministic
private target placement under the current compensating worker lease. Ordinary
bucket provisioning excludes checkpoint-owned reservations. Ready/deleting
buckets, bucket worker leases, published access, foreign credentials (including
revoked rows), corrupted provenance and unproved deletion remain conflicts.

The local completion record pins the exact reservation metadata and target UUID.
It commits atomically with bucket deletion, releases the bucket quota reservation,
and records no native absence receipt. Lost acknowledgement and worker handoff
replay the same completion; stale workers, changed records or revived targets
are rejected. Late worker expiry after either mutation rolls back both. Downward
migration refuses to discard owned completion evidence.

The private retirement coordinator uses this path when the original creation
journal is absent, allowing mixed native requests and unused reservations to
complete without dispatching native IO for unused targets. Tests cover mixed
creation states, lost completion reply, handoff/replay, placement and grant
fences, late expiry, revival and guarded migration round trips. This first path
requires a fully released checkpoint: cleanup of earlier incomplete captures
still needs a separate authenticated reservation-provenance path. Final stage
publication and native provider qualification remain outstanding; public
full-stage capture stays gated and live R2/OVH qualification remains deferred.

### Unused object cleanup before source release completes

Unused reservation compensation now authenticates complete adoption before
source release has completed. Planned and requested release journals retain
exact original receipt, frozen placement and adoption digest checks. If release
has not been recorded, compensation reconstructs the original plan from the
owned configuration hold and frozen source catalogue, and the original receipt
from retained snapshot/manifest identities. Both must match the hashes already
recorded in the captured intent, receipt and complete adoption resource roster.
This is authentication of original local provenance, not a new provider receipt.
Missing or changed capture records, replaced configuration ownership/generation,
rewound released journals and incomplete adoption remain conflicts.

Only the unused local cleanup path can authenticate an incomplete release. Native
retirement still requires the original released checkpoint; capture/adoption and
native creation writers retain their capturing-state and release prerequisites.
Compensation never changes a release request, source write/configuration holds,
or retained snapshots. Original holds remain necessary to authenticate adoption
before a release journal exists, including on replay. Local reservation evidence,
lease fencing, atomic deletion, lost-reply recovery and revival rejection remain
unchanged. The database configuration guard admits only the exact provisioning to
deleted transition backed by a committed local completion row under the
operation's own held guard and live compensation lease. Placement, policy,
source buckets and credential mutations retain the guard. The cleanup locks the
configuration clock before operation/application rows, matching acquisition
order. Downgrade refuses active completion evidence that still depends on owned
source holds. Tests cover adoption before any release journal, planned release,
requested/unknown native release, worker handoff, unchanged source authority and
corrupted receipts, snapshots, manifests and configuration provenance.

Reservations lacking complete authenticated adoption remain blocked. Source
barrier compensation and final stage publication are separate remaining work;
public full-stage capture stays gated and live R2/OVH qualification is deferred.

### Private source compensation proof contract

Source compensation now has an immutable private proof contract that pins the
original common-capture plan, capture intent, optional original receipt and
optional release journal. Planned and unknown capture or release outcomes both
require permanent fencing of their original native request keys: absence alone
cannot prove that a delayed request will never close source access again.

The receipt must cover every original source, in the original order and at the
original physical placement. Each source must be unchanged, accessible and free
of native holds, owned by this operation, with any recorded original capture
identity preserved. Claim and completion timestamps are checked, and a completed
journal accepts only identical receipt replay. Cleanup has no retention deadline;
expired capture retention must not prevent restoring source access.

This is shape validation only. It does not dispatch native work or release local
holds. The remaining durable coordinator must authenticate the frozen original
journals, claim compensation once before native IO, independently observe unknown
outcomes, and commit the receipt together with local configuration, PostgreSQL and
object hold release under the current compensation worker fence. It must preserve
original capture provenance for unfinished target cleanup after source reopening.
No native adapter or public full-stage capture is enabled by this contract.

### Private durable source compensation

Source compensation now reserves, claims and finishes through an append-only
SQLC journal. Initial reservation authenticates the supplied original capture
plan against the operation's frozen binding catalogue and recorded intent hash.
Any supplied capture receipt must match the original recorded receipt hash; an
unknown capture cannot acquire a fabricated receipt. The optional release must
match its original persisted journal exactly. Adopted datasets are authenticated
against their original complete snapshot and manifest journals, including
retired target placement metadata. Current source inventories never replace the
original capture plan.

A current compensation worker receives native dispatch authority only from the
first committed planned-to-requested transition. Lost claim replies grant no
permission to dispatch, and requested recovery observes independently without
retrying native cleanup. The private coordinator checks admission around native
IO and isolates the original plan from adapter mutation. A provider must
permanently fence queued original capture and release requests before attesting
that each exact source is unchanged, accessible and free of native holds owned
by this operation. Restoration removes this operation's original closure only;
it must preserve later owners' native holds. Completed observation reads the
original immutable closure receipt rather than replacing it with current state.

Finish validates the complete proof and atomically records it with release of
owned configuration, PostgreSQL and object write holds under the current worker
revision and lease. PostgreSQL maintenance and unsettled native object grant
retirement still block local release. A failure at the final configuration write
rolls back the receipt and every local hold change. Successful original release
requires no further local hold writes. Completed replay checks the original
receipt and operation-owned hold absence without touching another capture's
holds or depending on current source configuration.

The legacy independent abandonment methods reject common-capture operations;
only the coordinated proof can reopen those holds. Original plans remain in the
journal after source reopening, so unused fully adopted targets can still be
cleaned when no original release journal exists. Journal payloads are bounded by
`CheckpointSourceCompensationMaxBytes`; downgrade refuses all reserved,
requested and completed authority or evidence.

Tests cover original capture/release phases, unknown and lost acknowledgements,
worker handoff, stale/cancelled workers, adapter mutation, incomplete proofs,
legacy abandonment bypasses, atomic rollback, migration rollback and preservation
of a later capture's configuration hold. This is a private coordinator seam;
there is no built-in qualified R2/OVH adapter or public full-stage admission.
Final whole-stage publication and remaining target compensation are separate
work. Live provider qualification remains deferred.

### PostgreSQL target compensation proof contract

Private checkpoint target compensation now pins the original retained snapshot,
restore owner and optional isolation journal. A terminal observation must prove
permanent fencing of the original restore owner request and every recorded
isolation request, exact owned target absence, and unchanged source and snapshot.
Even unused reservations require a permanent restore fence; provider not-found
cannot settle a delayed or queued restore. Unknown restore outcomes may report an
independently authenticated owned physical target in their terminal observation,
without rewriting the original restore plan. Known physical targets must match
exactly, and source physical resources cannot be cleanup targets. Terminal proof
replay is immutable and bound to the complete original plan digest.

This is a proof contract, not a native deletion coordinator or mutation authority.
The remaining implementation must authenticate frozen journals, durably claim
cleanup dispatch once, observe unknown outcomes without redispatch, and atomically
retire owned catalogue rows only after credential retirement and this proof. It
must also block the legacy deletion-only cleanup path for common checkpoints.
Public full-stage admission remains gated; provider qualification is outstanding.

### Durable PostgreSQL checkpoint target compensation

The private compensation store now reserves an immutable plan from the original
frozen binding catalogue, released common checkpoint, retained snapshot, restore
owner and optional SQL isolation journal. It supports unused restore reservations,
unknown requests, partial restores, and isolation planned or requested before
catalogue adoption. Source recapture, current source health, replacement targets
and retention renewal supply no cleanup authority.

Only the first committed planned-to-requested claim permits native dispatch.
Lost claim replies, worker handoff and unknown native outcomes recover by observing
the original request; they do not dispatch compensation again. Qualified native
adapters must permanently fence the original restore and recorded isolation keys,
prove the entire owned target absent, and preserve the source and snapshot.
Dependent native copy targets/readers must already be retired. Every recorded
credential preparation requires its authenticated terminal retirement proof, and
published target bindings and secrets must be withdrawn before dispatch.

Terminal proof, exact owned catalogue retirement and restore quota release commit
atomically. A foreign placement, stale worker, unretired borrower or late write
failure leaves the original journal and quota owned. The restore records a foreign
key to the exact terminal proof digest, allowing unknown creation outcomes to
settle without fabricated target identities or deletion-operation IDs. Completed
replay authenticates the original journals and saved proof without fresh native
IO, including after later snapshot cleanup. Legacy deletion-only restore cleanup
is blocked for common checkpoints in both the store and SQLC mutation predicates.
The new migration refuses downgrade while any compensation authority or proof
remains recorded.

This remains an internal protocol with no built-in qualified native adapter.
Whole-stage final publication and terminal compensation reconciliation remain
outstanding, and public full-stage admission remains gated. Live R2/OVH
qualification remains deferred at the user's request.

### Checkpoint compensation reconciliation report

The private store now assembles a non-secret, read-only compensation report under
the original compensation lease and the capture-retirement clock/operation/app
locks. It authenticates terminal capture retirement and its complete original
source compensation, native borrower retirement and catalogue proof chain. Missing,
nonterminal or corrupted evidence returns no partial report. The report binds the
operation/revision, exact resource inventory digest, frozen source revision and
source/capture terminal proof digests; replay dispatches no native IO and changes
no operation or resource status.

The report exposes unverified workload/configuration scopes from frozen workload
records even when their resource labels are absent. Unsupported resource kinds,
foreign data-source identities and target release sets remain explicit blockers.
A `compensated` resource label cannot clear them. Blockers have deterministic
ordering and contain no copied settings, secret values or native credentials.

This is evidence assembly for whole-stage reconciliation, not terminal mutation
authority. Workload runtime/configuration retirement and atomic terminal proof
persistence remain outstanding. The generic checkpoint compensation transition
and public full-stage admission remain closed; native provider qualification stays
deferred at the user's request.

### Original workload retirement proof contract

The private workload retirement plan now pins the original frozen source revision
and completed source-compensation digest/time, target scope, optional original
materialization environment/digest and release set, and each original workload's
source deployment/hash, target deployment/settings hash and desired spec/hash.
The non-secret plan and native observation are each bounded by
`CheckpointWorkloadRetirementMaxBytes` (2 MiB). A missing materialization or target
deployment remains missing; an observer cannot discover a replacement deployment
and attach it to this plan. Ownership aliases to source deployments, Apps,
operation/account/project IDs, duplicate targets and noncanonical workload order
are rejected.

Native retirement must permanently fence the entire original operation's
deployment request namespace, close all queued scheduler operations and prove no
owned instances, cgroups, network resources, routes or native publication remain.
Instance absence covers parked instances and their native runtime artifacts in the
original owner namespace, rather than just currently running processes.
Each recorded target deployment also requires its original permanent fence and
complete runtime-operation closure. These checks apply to unknown instance
creation outcomes; local deployment labels and process/instance not-found are
insufficient. Source resources must remain unchanged. Proof time follows the
committed claim and original source compensation, and terminal replay requires
the exact saved observation digest.

### Durable original workload retirement journal

An append-only SQLC journal now authenticates these original records under the
current compensation lease and configuration clock/operation/app locks. It pins
the completed source-compensation proof, exact materialization receipt and desired
heads, and lossless deployment artifacts and settings pins. Foreign deployment
ownership and orphan deployments in the original operation namespace block a
claim. Pending deployments remain eligible because cleanup must cover unknown
native outcomes. Published clones are rejected until a separate authenticated
release withdrawal is available.

The first claim durably moves planned to requested exactly once. A replacement
worker observes the same request without dispatch authority. Finish stores the
validated native observation, digest and timestamp atomically; failed writes
retain requested state, and terminal replay requires the exact saved proof and
unchanged original ownership. Migration rollback refuses every journal row,
including planned and retired ownership evidence.

The journal does not delete configuration. Native closure leaves the environment
and desired settings available for later authenticated
catalogue cleanup. Catalogue retirement must separately verify removal of owned
settings, values and policies; native observations cannot assert that SQL state
was deleted. Atomic catalogue cleanup and whole-stage terminal compensation
remain outstanding. Public full-stage admission stays gated, and native
qualification remains deferred.

### Private native workload retirement coordinator

The private coordinator now renews the compensation lease before reserving and
claiming the authenticated workload journal. Admission checks guard the claim,
native dispatch, observation and final write, and all work is bounded by the
renewed lease deadline. Only the first committed claim authorizes native
retirement. After a lost claim or native reply, a replacement worker observes the
original request without dispatching cleanup again. A lost reservation reply can
still recover the unclaimed original plan.

Qualified drivers must permanently fence the entire original deployment request
namespace and close queued scheduler work, including unknown creation outcomes,
then prove all owned runtime artifacts and publication are absent while preserving
the source. Observation is read-only; local not-found and deployment labels are
insufficient. Fresh copies of the immutable workload membership isolate adapter
mutation, and returned proof membership is copied before persistence. Terminal
replay authenticates the saved proof without native calls.

PostgreSQL-backed simulated-driver tests cover lost reservation, claim, dispatch,
observation and finish replies, worker handoff, cancellation, invalid scheduler
and runtime closure, changed source/digest, and adapter mutation. They do not
qualify a scheduler/VM adapter. No built-in native adapter or public full-stage
admission is enabled; configuration cleanup and terminal compensation remain
outstanding, and live provider qualification stays deferred.

### Original materialized configuration ownership

Leased materialization now saves a non-secret original ownership receipt in the
same transaction as the environment, desired settings and copied configuration.
It hashes the complete original rows of eleven explicit tables: environment
identity, desired specs and heads, project configuration versions, feature flag
versions, variables, sealed secrets, secret references and suppressions, and
scoped route and edge policies. Full row identities and timestamps participate
in the hashes; values and sealed content are not persisted in the receipt.
`CloneConfigurationOwnershipMaxBytes` bounds the manifest to 32 KiB.

Before copying, the transaction rejects existing scoped configuration, including
rows on deleted or preview Apps. Previously prepared managed secrets remain
eligible only through the existing original preparation checks and frozen App
membership. The configuration clock is acquired before project/operation/App
locks, and the materialization context is bounded by the worker lease.

A lost materialization reply replays the original receipt without recapturing or
backfilling ownership. Changed or additional rows, or a changed manifest digest,
block replay. Workload retirement pins the receipt's original environment,
manifest digest and creation time in its materialization hash. Legacy receipts
remain readable without gaining configuration-deletion authority. Migration
rollback refuses every retained ownership receipt.

This receipt is a prerequisite for atomic configuration retirement, not a cleanup
receipt. It does not delete configuration, authorize whole-environment cascades,
clear compensation blockers or enable public full-stage admission. A later
transaction must authenticate this original evidence together with native
closure, account for separately proven managed-secret retirement, reject foreign
borrowers and persist exact catalogue removal atomically. Native qualification
remains deferred.

### Atomic copied-configuration cleanup after native closure

The private leased state transaction now removes copied variables, sealed
unmanaged secrets, secret references/suppressions, feature flag versions, project
configuration versions, and route/edge policies only after verifying the original
materialization ownership receipt and completed native workload retirement. It
persists the exact post-deletion manifest with the original ownership digest,
native plan digest and native observation digest in the same transaction. A lost
commit reply verifies that receipt and current post-state without recapturing
ownership or dispatching native work. Receipt-write failure rolls deletion back;
stale leases, legacy materializations without original ownership, foreign rows,
changed proof/time, or repopulated settings block deletion and replay.

The eleven-table manifest remains bounded by `CloneConfigurationOwnershipMaxBytes`
and contains hashes rather than configuration values. The eight removed table
hashes must be the hash of an empty array; the original environment, workload
heads and workload specs must remain byte-for-byte identical. Migration rollback
refuses every retained cleanup receipt. Frozen captures, deployment pins, original
materialization, and native ownership journals remain retained.

This transaction deliberately retains environment metadata and workload heads,
specs and pins: invocation/queue/promotion borrowers require separate retirement
before those rows can be removed safely. Managed-secret ownership or per-runtime
secret-reload observation rows, external field owners, managed fields or GitOps
sources also block this cleanup; they must not disappear
through an unproven cascade or be treated as ordinary copied configuration.
Published release withdrawal, separately deleted managed-secret normalization,
whole-stage terminal compensation and public full-stage admission remain gated.
Native provider qualification remains deferred.

### Workload configuration borrower guard

The private leased borrower report authenticates the original materialization and
completed native workload retirement before returning six bounded counts:
foreign deployment pins, promotion prepared/previous specs, queue runtime sets,
and invocation work/queue admissions. Original clone deployment pins are retained
and excluded from the foreign-pin count. Cross-environment spec references and
queue/admission rows with an inconsistent environment/spec pair still count.
Configuration cleanup now refuses to delete copied settings while any of these
borrowers remain, even when native VM retirement has completed. The same clock,
operation, App and worker locks cover authentication, inventory and deletion.

This is an inventory and deletion guard, not operational retirement authority.
It never deletes promotion history, queue projections or invocation admissions,
and does not clear whole-stage compensation blockers. Their owning protocols
must close and retire those references before workload specs/heads/pins can be
removed. A PostgreSQL foreign-key inventory test requires explicit review when
another table begins borrowing workload specs. Live qualification remains deferred.

### Atomic unborrowed workload catalogue cleanup

The private leased workload cleanup transaction authenticates completed native
retirement, original materialization ownership and the earlier copied-settings
cleanup receipt. It locks original specs before checking foreign deployment pins,
promotion references, queue projections and invocation admissions; new foreign-key
borrowers cannot race the check and disappear through a cascade. External field
owners, managed fields and GitOps sources also block deletion. Only after these
checks does it delete the original deployment pins, heads and specs and persist a
bounded, non-secret post-state receipt atomically. Receipt-write failure rolls all
three removals back. Environment metadata, deployments, source records and original
materialization/native/configuration receipts remain retained.

Recovery validates the new receipt's link to the exact earlier cleanup receipt,
its time and manifest digest, absence of original deployment pins and all workload
specs/heads, and unchanged environment identity. Native terminal replay reconstructs
the original plan from retained original materialization and frozen records, while
still rechecking deployment artifacts, layers, signals and original clone ownership.
Replacement specs or altered artifacts/receipts block replay; no native request is
redispatched. Ordinary materialization and publication still require live settings
and pins. Migration rollback refuses every retained workload cleanup receipt.

This removes unborrowed workload catalogue rows only. It does not retire operational
borrowers, delete environment metadata, authorize published-release withdrawal,
normalize independently removed managed secrets, or enable whole-stage terminal
compensation/public full-stage admission. Native qualification remains deferred.

### Authenticated managed-secret withdrawal inventory

The private leased managed-secret borrower report requires original configuration
ownership and completed native workload retirement. It returns only counts of
target-scope PostgreSQL secret envelopes, object-storage secret envelopes, managed
credential references and runtime reload observations, linked to the original
ownership digest and native plan/observation digests. Credential-reference counts
overlap provider counts. Runtime observations include unmanaged secrets and
observations from instances in other scopes; their secret scope is authoritative.
All project Apps are included, including deleted Apps. Source-scope secrets are
excluded. Missing legacy ownership, stale workers, altered original rows or native
proofs fail closed without returning partial inventory. Authenticated configuration
and workload cleanup receipts allow the empty post-cleanup inventory to replay.

This is a transactionally authenticated observation, not a persisted withdrawal
receipt or provider revocation proof. It does not remove secrets, observations or
credentials, or grant deletion authority. Configuration cleanup continues to block
on these borrowers. Linking separately withdrawn managed envelopes to the original
configuration manifest atomically remains required before cleanup can normalize
their absence; the report never backfills or adopts that ownership. Whole-stage
terminal compensation and public full-stage admission remain gated.

### Atomic PostgreSQL secret withdrawal ownership receipt

Private PostgreSQL publication withdrawal now locks the configuration clock before
operation/App locks and authenticates original materialization and its configuration
ownership before deleting managed envelopes. Runtime reload observations, including
observations from another instance scope, block withdrawal instead of disappearing
through secret deletion cascades. External field owners, managed fields and GitOps
sources also block withdrawal for materializations with original ownership.
The publication check locks its secret rows before the observation inventory, so
new foreign-key borrowers cannot race that inventory and disappear in a cascade.

The same transaction removes only the publication's authenticated PostgreSQL secret
envelopes, tombstones its bindings, marks its original publication withdrawn and
saves a bounded non-secret post-configuration manifest. This receipt pins the
original ownership digest, publication plan digest and exact withdrawal timestamp.
Receipt-write failure rolls secret removal, binding changes and publication changes
back together. Legacy materializations continue their existing withdrawal protocol
but never acquire a backfilled ownership receipt.

Recovery validates the retained publication/activation proof, absence of its owned
secret envelopes, the original ownership link and all unchanged non-secret table
hashes. It accepts only the exact saved post-state until a separately authenticated
configuration/workload cleanup receipt supersedes current rows. Original ownership
and materialization hashes remain unchanged. Missing, altered or reordered evidence
and changed remaining settings fail closed; keyless worker handoff never rewrites
the receipt. Migration rollback refuses any retained receipt. Object withdrawal now
uses the same clock-first lock order.

This records local PostgreSQL envelope withdrawal only. Native credential/grant
revocation remains governed by its existing retirement protocol. Object-storage
envelope withdrawal still needs its own linked transition receipt; independently
removed object envelopes cannot be normalized by the PostgreSQL witness. Environment
metadata retirement, operational borrower retirement, published release withdrawal
and whole-stage terminal compensation remain separate gaps. Public full-stage
admission and live qualification remain gated/deferred.

### Atomic object-storage secret withdrawal ownership receipt

Object publication withdrawal now authenticates the original materialization and
configuration ownership before removing managed envelopes. Its locked secret rows
and runtime-observation inventory prevent reload observations from disappearing
through cascading deletion. External field owners, managed fields and GitOps
sources block withdrawal for owned materializations. Legacy stages retain their
withdrawal behavior and never receive backfilled ownership.

Withdrawal saves a bounded non-secret configuration manifest in the same transaction
as envelope removal, credential revocation, grant deletion and publication withdrawal.
The receipt pins original ownership, the prior configuration manifest, the exact
object publication digest and withdrawal time, and the PostgreSQL withdrawal receipt
when present. Owned mixed stages must withdraw PostgreSQL bindings first. Recovery
normalizes these two authenticated transitions in that order without changing the
original ownership digest or native materialization hashes. A changed predecessor,
missing receipt, changed remaining configuration or altered publication proof fails
closed. Keyless worker handoff preserves the same receipt. Publications with no
managed envelopes retain an unchanged configuration manifest and still require
their saved transition receipt. Migration rollback refuses any retained evidence.

This completes the local managed-envelope ownership transitions. It records local
gateway withdrawal only; provider grant revocation still requires its existing
native retirement proof. The PostgreSQL withdrawal witness still requires a
non-empty secret list; zero-binding PostgreSQL publications need an explicit
unchanged-manifest transition before owned object-only stages can complete that
ordered protocol. Operational borrowers, environment/deployment metadata
retirement, published release withdrawal and whole-stage terminal compensation
remain separate work. Public full-stage admission remains gated and live provider
qualification remains deferred at the user's request.

### Zero-binding PostgreSQL withdrawal transition

Owned object-only stages can now activate, publish and withdraw an empty
PostgreSQL binding roster without inventing a configuration change. Reservation
and static activation replay authenticate the original frozen workload catalogue;
an empty activation journal cannot erase non-empty captured bindings. The original activation/publication journals
still authenticate the exact empty binding and secret roster. Withdrawal records
the original ownership digest, publication digest and timestamp atomically, with
an unchanged configuration manifest. A publication with managed envelopes still
requires an actual secret-table transition; an empty publication must preserve all
eleven original table hashes. The original ownership receipt is never rewritten.

Owned replay requires the withdrawal receipt even when current rows still equal
the original manifest. Missing evidence cannot be reconstructed from equality.
Receipt-write failure rolls back publication withdrawal; changed configuration
blocks the transition. Legacy stages without original ownership do not acquire a
backfilled receipt. Object withdrawal authenticates and pins this empty PostgreSQL
predecessor in the same order as a non-empty predecessor, including keyless worker
handoff and replay after object envelopes have been removed.

This closes the zero-binding PostgreSQL publication gap identified above.
Operational borrower retirement, environment/deployment metadata retirement,
published release withdrawal and whole-stage terminal compensation remain separate
work. Public full-stage admission remains gated; live provider qualification stays
deferred at the user's request.

### Authenticated environment metadata borrower inventory

The private leased environment borrower report requires original configuration
ownership and completed native workload retirement. It links its counts to the
original ownership and native plan/observation digests, plus the exact settings
and workload cleanup receipts when present. It can run before or after those
catalogue cleanups; legacy materializations without original ownership, stale
leases, protected/changed environments and altered cleanup/native evidence return
no partial inventory. Original ownership and materialization records are retained.

The fixed report covers all 21 direct foreign-key borrowers of
`project_environments`, including composite project/slug references. It counts
retained invocations, admissions, invocation domains, queue projections, custom
domains, dev-bridge sessions, GitOps sources/graphs/field ownership, workload
intents/specs, copied reference/configuration rows, release sets, qualifications
and scaling state. Expired, revoked, detached and inactive records still count.
Invocation/scaling rows also count through target App scope when the environment
UUID is missing or inconsistent. Matching both predicates counts the row once;
unrelated source-environment rows are excluded. A database catalogue test requires
explicit review when another foreign key begins borrowing environment metadata.

Scoped deployments are counted separately as original clone targets or foreign
rows. Ownership comes from the authenticated original workload/deployment pairs,
never from reason labels or environment scope alone. The query returns counts
only; it exposes no invocation content, Git definitions or credential values.

This report observes references, not operational closure or deletion authority.
Zero counts do not authorize a cascade, delete environment/deployment metadata,
withdraw published releases or clear whole-stage compensation blockers. Remaining
retirement protocols must also cover indirect and non-foreign-key references.
Public full-stage admission remains gated; live provider qualification remains
deferred.

### Atomic unborrowed environment metadata cleanup

The private leased environment cleanup requires completed native workload
retirement, original configuration ownership, settings cleanup and workload
catalogue cleanup. It locks the original environment before inventory and briefly holds SHARE writer locks on the
known scope-only borrower tables through receipt verification. The worker lease
bounds lock waits. It removes exactly that unprotected UUID/account/project/slug row. All 21 direct environment
foreign-key borrowers must be absent. Retained deployments, scope-only queue and
runtime references, external/GitOps owners, provider bindings, policies, approvals,
promotions, cleanup jobs and other clone owners also block removal. Their own
protocols must retire those rows; this transaction never cascades over them.
The first supported path therefore covers materialized stages without retained
target deployments. Deployed stages remain blocked pending deployment retirement.

A new bounded receipt links the exact workload cleanup digest, original environment
UUID, all eleven post-state table hashes and cleanup time. Receipt persistence and
environment removal commit atomically; a write failure restores the environment.
Original ownership, materialization, source captures and native/settings/workload
journals remain retained. Historical secret-revocation tombstones, runtime-change
markers and binding-policy history are retained evidence, not rows to cascade away.
Compensated clone history without a direct environment ownership claim is also
retained. Active clone operations and direct claims on the original UUID still
block deletion. Abstract account/runtime configuration scope enums are not
environment labels.

Native terminal replay reconstructs the original environment identity from retained
materialization only when an environment cleanup receipt exists. It then verifies
the entire receipt chain, unchanged other ten table hashes, exact environment
absence, time ordering and absence of new borrowers before accepting the original
native plan. A replacement with either the old UUID or the old project/slug,
repopulated settings, late scoped references, altered receipts or a missing witness
blocks replay. Settings/workload cleanup retries continue to authenticate this same
post-state and never redispatch native requests or rewrite original ownership.

Migration downgrade refuses retained environment-cleanup evidence and keeps a
restrictive link to the workload predecessor. Database inventory tests require
review of new direct foreign keys and concrete environment/scope columns before
extending deletion authority. Operational borrower retirement, deployment metadata
retirement, published release withdrawal and whole-stage terminal compensation
remain separate work. Public full-stage admission remains gated and live provider
qualification remains deferred.

### Authenticated deployment borrower inventory

The private PostgreSQL store now inventories all 44 direct deployment foreign-key
constraints for the original clone target deployments after authenticated native
retirement. It verifies the original configuration ownership and current cleanup
proof chain, rejects legacy ownership and stale leases, and retains counts for
inactive records, cascades, and SET NULL references. Constraint names distinguish
multiple references from the same table. A database schema coverage test requires
new deployment foreign keys to enter the explicit SQLC inventory.

This report does not authorize deployment deletion. Soft and scope-only references,
owner-specific retirement of operational records, and an authenticated artifact
removal transition that preserves original native replay are still required.
Full-stage admission and live provider qualification remain gated.

### Atomic clone deployment artifact cleanup

The private PostgreSQL cleanup can now remove originally copied deployment
artifacts after authenticated native retirement and workload catalogue cleanup.
It verifies the unchanged lossless artifact, original settings hashes, permanent
native fencing and the exact runtime environment identity before removal. Only
copied sidecar layers/signals and that identity may cascade; the other direct
foreign-key references and all 20 typed soft references block removal, including
retained inactive history. Other operations' frozen source/target references
remain borrowers; this operation's original target roster remains evidence.

Deletion and its receipt commit together. The receipt binds the original native
plan and observation hashes, exact workload cleanup receipt, original environment
UUID, deployment count and cleanup time. Retirement replay accepts absent target
artifacts only with this authenticated transition, rechecks their absence and
borrowers, and preserves the original native plan without dispatching native work.
Publication continues to require live artifacts. Parent receipts and cleanup
migration rollback cannot discard retained evidence.

The private transition holds the deployment table in SHARE ROW EXCLUSIVE mode
and typed soft-reference tables in SHARE mode through deletion and validation;
PostgreSQL foreign-key locking and these writer fences prevent cascade races and
replacement artifacts during commit. These brief global writer pauses are lease
bounded. This is not a native disk/image garbage collector or owner authority for
unrelated operational records. Whole-stage final compensation, published release
withdrawal, remaining operational retirement and provider qualification are still
required before full-stage admission can be enabled.

### Workload cleanup evidence in compensation reconciliation

The private compensation report now authenticates a present workload retirement
journal and its original configuration ownership, then reports the exact hashes
of each present settings, workload, deployment and environment cleanup receipt.
Missing cleanup steps remain explicit blockers. A missing native predecessor for
retained cleanup evidence, changed receipt or changed post-state rejects the
entire report rather than returning partial authenticated evidence.

Once all four cleanup receipts authenticate, the report includes a stable workload
closure digest binding original ownership, native plan/observation, source
compensation, capture retirement and the four cleanup receipts. It recognizes
only frozen configuration/resource identities and versions, independently of
claimed resource status. Foreign versions, duplicate labels hiding different
identities, unknown resource kinds and release withdrawal remain blockers. The
report retains the current operation revision and resource inventory hash; worker
handoff preserves the cleanup digest while requiring the current lease.

This read does not mutate the operation, dispatch native work or enable the
generic terminal transition. A dedicated terminal writer must still consume the
complete authenticated report and close remaining ownership protocols. Public
full-stage admission and native/provider qualification remain gated.

### Fenced compensation reconciliation

Reconciliation now acquires the deployment borrower writer fence followed by
the environment scope borrower writer fence before reading any cleanup evidence.
Both remain held through final lease validation and transaction commit, including
soft-reference partition children. This prevents scope-only writers from entering
between cleanup verification steps after the original rows have been removed.
The writer pauses remain bounded by the compensation worker lease.

The verification is a reusable transaction helper so a dedicated terminal writer
can consume the complete report and persist its receipt in the same transaction.
A returned report is still only evidence of the committed read: a subsequent
borrower invalidates a later reconciliation. It grants no terminal mutation or
native dispatch authority. The terminal receipt and writer remain pending.

### Private terminal compensation receipt

The dedicated private completion writer now consumes the complete compensation
report in the fenced transaction. Every data, native workload, original ownership
and settings/workload/deployment/environment cleanup proof must authenticate;
missing steps, unknown resources and published releases remain blockers. It saves
the report and terminal receipt, increments the operation revision once, marks
the operation compensated and clears its worker lease atomically. Original
resource inventory, error history and retirement journals remain unchanged.

`CloneCompensationReceiptMaxBytes` bounds the saved report to 4 KiB. The receipt
digest binds the report, completion time, original project/source/target identity
and completing worker token digest. That digest is private and never appears in
the returned receipt. Replay requires the same completing token and pre-terminal
revision, the terminal operation revision and unchanged original inventory. An
expired worker can replay its committed receipt but cannot authorize a new write.
Replay returns historical completion evidence; it does not revalidate a new
cleanup scope or authorize native dispatch. A failed commit leaves neither a
terminal operation nor a receipt.

Foreign keys retain the capture retirement, deployment cleanup and environment
cleanup predecessors, including their own retained proof chains. Migration
rollback refuses to discard any terminal receipt. Generic terminal transitions
remain guarded. This closes the modeled private unpublished compensation path;
worker integration, published-release withdrawal, other operational retirement
and native/provider qualification remain before public full-stage admission.

### Terminal compensation in the clone worker

Compensating operations with a common-checkpoint inventory now enter the private
metadata completion path before legacy fence abandonment. The admitted worker
uses the current renewed lease to replay settings, workload, deployment and
environment cleanup in dependency order, then invokes the dedicated terminal
writer. Each step authenticates its original native retirement and ownership
evidence; missing proofs still defer compensation. With no driver installed, this
path dispatches no native retirement. It does not alter resource labels or original
journals.

Host admission is checked before each step. A lost terminal commit response is
retried once with the original completing token and revision, without renewal or
another cleanup pass. A verified terminal receipt advances the local operation
view and clears its local lease; the queue loop then skips lease release, as it
already does after publication. Failed predecessors stop subsequent steps and
retain the ordinary lease-release/backoff behavior. Stores without this private
protocol and workers without host admission cannot use it. Public full-stage
admission and native/provider qualification remain gated.

### Explicit workload retirement driver in the worker

Private server wiring can now supply a workload retirement driver to the clone
worker. Before metadata completion, the worker runs the existing durable
reservation, claim, native dispatch, independent observation and proof-finish
protocol. The renewed compensation lease returned by that protocol becomes the
lease for every subsequent cleanup and terminal write. A failed or uncertain
native step stops metadata cleanup; requested operations recover by observation
without repeating dispatch. Already-retired journals revalidate saved proof
without calling the driver again.

The default driver is absent, preserving the existing proof-consumption path.
This wiring does not qualify an adapter: there is still no built-in native owner
adapter proving permanent closure of queued scheduler work and all original
runtime resources. Controlled-driver tests exercise ordering, unknown outcomes,
lease propagation and replay, not live native qualification. Source compensation,
capture retirement, other data-owner protocols and public full-stage admission
retain their existing gates.

### Permanent scheduler catalogue request fencing

Claiming the original workload retirement journal now serializes deployment and
instance writers before reauthenticating its frozen plan. Committing `requested`
permanently closes catalogue admission for every original target deployment UUID
and the complete `environment-clone:<operation-id>` deployment request namespace.
Database guards cover scheduler instance creation, including direct exclusive and
qualification inserts, as well as attempts to restart or reassign existing
instances. They permit draining and terminal cleanup. Deployment identity and
ownership cannot be relabelled to evade the fence, while metadata deletion remains
possible. The original journal retains the fence after metadata deletion and
worker handoff; requested ownership cannot be deleted, rewritten or moved back to
planned. Downgrading the guard migration refuses retained requested or retired
journals.

Deployment identity admissions and instance admissions or state changes require
READ COMMITTED isolation. Existing production writers use this isolation; an old
REPEATABLE READ or SERIALIZABLE snapshot must retry with a current snapshot rather
than overlook a newly committed retirement request. Concurrent tests cover an
instance insert already waiting when the request becomes durable, and a writer
holding a snapshot from before that request.

These guards close future control-plane admission only. They do not cancel an
already issued native RPC, prove absence of existing processes, cgroups, networks,
routes or publication, or qualify the native owner adapter. Independent native
observation and runtime request closure remain required before metadata cleanup.
Public full-stage admission and live provider qualification remain gated.

### Qualification dispatch closure before workload retirement

The original retirement claim now also fences qualification execution writers.
An instance admitted before that claim cannot subsequently mark its immutable
qualification execution as dispatched. The guard covers both original target
UUIDs and execution frames in the originally owned environment; retirement with
the existing cleanup capability remains available. New execution admission and
first dispatch require READ COMMITTED isolation, so a prior transaction snapshot
cannot hide a committed fence. Execution retention also rejects TRUNCATE. Qualification cleanup reserves
instance writer intent before updating its execution frame, matching the clone
fence lock order and allowing concurrent cleanup and claim transactions to finish
without a lock cycle. Native I/O remains outside these bounded state transactions.

Workload retirement accepts native observation only while all three writer
fences are held and the original scheduler inventory is closed. Any remaining
original instance row, regardless of its state, or unretired original
qualification execution blocks the receipt. Execution frames survive missing
instance/request metadata and still block acceptance. Reads and replay of a
retired workload journal recheck this closure before supplying downstream cleanup
authority. Unrelated execution records do not authorize or block this clone.

Tests reconstruct original execution frames and controlled receipts to verify
storage fencing, unknown dispatch outcomes, cleanup capabilities, orphaned
frames and queued dispatch writers. They do not run native VMs or qualify the
host adapter. An issued native RPC still requires original host retirement;
ordinary wake and migration RPC closure and complete physical resource
observation remain gaps. Public full-stage admission remains gated.

### Retaining original migration handoff evidence

The clone retirement writer fence now includes `migration_leases`. After the
original workload journal becomes requested, a migration lease for an original
target deployment cannot be inserted, renewed, replaced, reassigned or deleted.
An expired lease retains the same protection: expiry does not prove that a source
pause, destination restore or delayed resume has finished. An in-flight original
snapshot completion may record its handles once, and exact completion replay is
allowed; it cannot replace completed handles or renew handoff authority.

Instance and deployment deletion cannot cascade away an original fenced lease.
TRUNCATE likewise refuses retained clone migration ownership. Migration admission
and deletion require READ COMMITTED isolation so stale snapshots cannot overlook
a newly requested fence. Unrelated source migration leases keep their existing
reservation, completion, renewal and release behavior. Downgrading the guard
migration refuses any requested or retired original workload journal.

These guards preserve unresolved handoff evidence and block new lease authority;
they do not supply native closure. The existing instance-absence check prevents
accepting workload retirement while the retained handoff still has its original
instance. There is deliberately no generic lease-deletion exception for expiry,
Destroy success or an instance state label. A future original host-proof protocol
must close both source and destination producers before collecting this evidence.
Ordinary wake RPC closure, migration host closure and public full-stage admission
remain gated. Storage tests use no native VMs or live provider qualification.

### Durable ordinary clone wake dispatch ownership

Schedd's production VMM router now records original instance, app, deployment,
node, wake ID, request namespace and boot method before sending ordinary clone
cold boots, snapshot restores or paused warm-pool restores. The PostgreSQL
recorder verifies current instance ownership and boot state under the deployment
and instance writer locks, then rejects any requested or retired clone fence.
Queued dispatch checks run after the fence commits; stale transaction snapshots
cannot authorize dispatch. Unrelated source wakes acquire no clone journal row.

The dispatch table has no cascading parent foreign keys. Its original identity
survives instance and deployment deletion. Rows cannot be rewritten, deleted or
truncated, and a duplicate dispatch is rejected rather than treating an unknown
RPC outcome as permission to retry. Workload retirement and receipt replay check
these original dispatch rows in addition to instances and qualification frames.
Database downgrade refuses retained dispatches or requested/retired fences.

This is dispatch admission and evidence retention, not native closure. Neither a
successful wake response, a timeout, Destroy success nor a stopped instance
collects the record. A subsequent protocol must bind independent host-generation
and producer-closure evidence before releasing original wake authority. Existing
pre-upgrade RPCs are not retroactively recorded. Migration source/destination
closure, legacy wake qualification and public full-stage admission remain gated.
The tests use PostgreSQL and controlled router clients; native metal and leak
acceptance have not been run in this managed environment.

### Authenticated original wake recovery inventory

A private PostgreSQL recovery reader now pages the retained ordinary wake
journal under the current compensation lease. Before reading, it authenticates
the original source compensation, materialization and frozen workload retirement
plan and requires a requested or retired journal. Lease authority is checked
again before commit. Failed authentication returns no partial inventory.

Pages contain only non-secret original instance, app, deployment, node, wake ID,
request namespace, boot method and dispatch timestamp. Selection uses original
target deployment IDs or the complete original operation request namespace,
without joining current instance or deployment rows. Requests whose instance or
extra deployment metadata was removed remain discoverable; another operation's
requests remain excluded. UUID ordering and an exclusive cursor support stable
continuation after worker handoff. The page cap is centrally defined by
`CheckpointWorkloadWakeRecoveryBatchMax` and invalid bounds or cursors fail before
reading. Returned records are independent copies of the original journal.

This reader neither closes a producer nor releases dispatch evidence. Reading an
inventory cannot turn an unknown wake into an accepted retirement receipt.
Native host-generation correlation, independent producer-closure observations,
proof-backed collection and migration source/destination recovery still need a
qualified protocol. Public full-stage admission remains gated. PostgreSQL tests
exercise metadata absence, operation isolation, stale/foreign leases, paging,
adapter mutation, empty inventories and recovery across worker handoff without
native VMs or live provider qualification.

### Authenticated retained migration recovery inventory

A private recovery reader now pages original fenced migration holdings under the
current compensation lease. It re-authenticates original source compensation,
materialization and the frozen workload retirement plan, requires the permanent
requested/retired fence and checks worker authority again before commit. Invalid
cursors or bounds fail before reading; the page cap lives centrally in
`CheckpointWorkloadMigrationRecoveryBatchMax`. Failed authentication returns no
partial holding or cleanup capability.

Selection uses original target deployment IDs or the operation request namespace
and includes live, expired, pending and completed leases, including stopped
instances. Source-stage and foreign-operation leases are excluded. Instance and
deployment rows remain protected by the previously installed migration retention
guards. UUID ordering supports stable identity continuation across worker
handoff. An original delayed snapshot completion may still populate handles;
subsequent recovery reads observe those handles without replacing source lease
identity or granting renewal authority. Returned holdings are independent copies.

The original source node, token, creation/expiry times and snapshot handles stay
in the private lease field, which is excluded from JSON output. The separately
named scheduling node is current catalog ownership; it does not identify an
original destination launch, prove that adoption completed or authorize a resume.
Reading a holding supplies neither native closure nor permission to delete it.
Expiry, completion and terminal instance state remain insufficient evidence.

PostgreSQL tests cover paging, current worker authentication, expired/completed
holdings, delayed original completion, source-versus-scheduler identity, private
capability serialization, adapter mutation and recovery after worker takeover.
No native VM or live provider is exercised. Destination adoption dispatch
ownership, source/destination host-generation correlation and proof-backed
collection still need a qualified native protocol; public full-stage admission
remains gated.

### Retained migration destination dispatch ownership

The production scheduler router now records clone migration adoption before the
vmmd RPC. PostgreSQL authenticates the original migrating instance, completed
unexpired source lease, snapshot handles and distinct existing destination node.
The record binds original instance, app, deployment, wake and request identities
to source and destination ownership. The permanent retirement fence serializes
with dispatch admission; stale transaction snapshots cannot admit adoption.

One dispatch is admitted per original instance and source lease token. A lost RPC
reply does not authorize retry or redirection. Records are immutable, have no
catalog cascade and survive source lease and instance cleanup. Scheduler closure
checks this retained inventory independently of current catalog rows, so an
unresolved destination prevents an all-clear retirement receipt. Evidence-bearing
migration rollback is rejected. Unrelated deployments retain their existing
adoption behavior without creating clone records.

PostgreSQL tests cover ownership, pending snapshots, queued fence races, stale
snapshots, retry/redirection, evidence retention and rollback. Router tests check
record-before-RPC ordering and unknown replies. This records dispatch ownership,
not native completion. Authenticated destination recovery, source cancel/resume
closure, host-generation correlation and proof-backed release remain pending.
No native VM or live provider qualification was performed; public full-stage
admission remains gated.

### Authenticated migration destination recovery inventory

A private recovery reader now pages retained destination adoption dispatches under
the current compensation lease. It authenticates original source compensation,
materialization and the frozen workload retirement plan, requires the permanent
requested/retired fence and rechecks worker authority before commit. Requests
with invalid UUID cursors or bounds fail before reading; the centrally defined
`CheckpointWorkloadMigrationAdoptionRecoveryBatchMax` caps each page.

Selection uses original target deployment IDs or the complete original operation
request namespace without joining current catalog or source lease rows. UUID
ordering by dispatch identity preserves continuation when one instance has
multiple original source leases. Source token, snapshot handles and original
lease timestamps remain in a private source lease field excluded from JSON.
Results are independent copies of immutable evidence, recoverable after worker
handoff and source metadata deletion.

Recovery does not authorize replay, resume, evidence deletion or an all-clear
receipt. Source cancel/resume closure, destination host-generation correlation
and proof-backed release still need a qualified native protocol. PostgreSQL tests
exercise catalog absence, namespace isolation, paging, private serialization,
worker authentication and handoff. No native VM or live provider was exercised;
public full-stage admission remains gated.

### Retained source cancel/resume dispatch ownership

The production scheduler router records clone source cancellation before its
vmmd RPC, because cancellation can resume the source workload. Admission is
serialized with the permanent retirement fence and requires a current database
snapshot. The journal binds original instance, app, deployment, wake, request
namespace and source lease identity. It permits the normal durable rollback to
parked, which clears the instance token, while authenticating the retained source
lease. Pending and expired leases remain ownership evidence on this cancel path.

One dispatch is allowed per instance and original lease token. Lost replies do
not authorize redispatch. Records are immutable, survive source cleanup and
prevent an all-clear retirement receipt independently of current catalog rows.
Evidence-bearing rollback is rejected. Unrelated deployments keep their existing
cancel behavior without clone journaling; missing instance ownership fails closed
because it cannot exclude a fenced clone request.

PostgreSQL tests cover source ownership, parked rollback, pending/expired leases,
queued fence races, stale snapshots, retention and migration replay. Router tests
verify record-before-RPC ordering and rejection after an unknown reply. This is
control-plane dispatch evidence. Native host-generation correlation and
proof-backed release remain pending.
Native KVM acceptance and live provider qualification were not performed;
public full-stage admission remains gated.

### Authenticated source cancel/resume recovery inventory

A private recovery reader now pages immutable source resume dispatches under the
current compensation lease. It authenticates original source compensation,
materialization and the frozen retirement plan, requires the requested/retired
fence and rechecks worker authority before commit. Invalid cursors and bounds
fail before reading; `CheckpointWorkloadMigrationResumeRecoveryBatchMax` centrally
caps each page. Failed authentication returns no partial private source identity.

Selection uses original target deployment IDs or the complete operation request
namespace without joining current source leases, instances or extra deployment
rows. Dispatch UUID ordering preserves independent lease identities. The original
source token and timestamps remain in a private field excluded from JSON; the
source identity type makes no claim about snapshot completion or current lease
state. Returned records are independent copies, recoverable after worker handoff.

PostgreSQL tests cover original field preservation, pending/expired source
ownership, source and extra catalog deletion, namespace isolation, paging,
private serialization, invalid bounds and stale/foreign workers. A recovery read
neither permits resume replay nor proves native closure or evidence release.
Host-generation correlation, native producer closure and proof-backed release
still require a qualified native protocol. No native VM or live provider was
exercised; public full-stage admission remains gated.

### Read-only native launch incarnation evidence

The native backend now exposes a locked read of the durable launch journal and
an observation that requires an exact pinned instance, launch generation, kernel
boot ID and PID/start-time incarnation. Missing, damaged, prior-boot and
unconfigured journals fail without partial evidence. Reads preserve the original
record and return independent values. Revocation, exit and resource removal are
reported separately; no transition is inferred from another flag.

This accessor supplies physical incarnation evidence only. The serving vmmd must
still authenticate its node, and a qualified protocol must bind the original
scheduler dispatch to that native generation. The existing physical journal does
not authenticate app/deployment provenance. Observation does not close producers,
authorize replay or cleanup, release retained evidence or admit public copies.
Native actions must revalidate ownership under their own producer locks.

Pure Go journal tests exercise original identity, caller mutation, pinned identity
mismatches, revocation, canceled reads, missing/damaged records and kernel reboot.
Launch and cleanup behavior is unchanged. Dedicated native KVM acceptance and
live provider qualification were not performed; native correlation, producer
closure and proof-backed release remain pending. Public full-stage admission
remains gated.

### Exact original archived native generation evidence

The native backend now reads a retained launch archive by the exact pinned
instance, generation, kernel boot ID and PID/start-time incarnation. It takes
the same instance journal lock as replacement and validates the private archive
path, strict record shape, current kernel boot and original retirement flags.
It reads only the selected archive: a current or newer launch cannot substitute
for missing original evidence. Current instance record absence does not erase an
existing original archive. Daemon restart on the same kernel preserves access.

Archive observations preserve exit and resource removal as separate fields.
Fallback replacement may retain an exited generation whose resources were reused;
reading that archive must not infer resource closure or authorize teardown of the
new owner. Reads do not mutate archives or provide cleanup, replay or evidence
release authority. Exact archived identity is a prerequisite for binding original
scheduler requests to physical generations, not that binding itself.

Pure Go tests cover actual journal replacement, daemon reconstruction, current
metadata absence, original identity preservation, caller mismatches, canceled
reads and missing, malformed, unretired, symlinked, public or prior-boot archives.
Launch and cleanup behavior is unchanged. Native request provenance, producer
closure and proof-backed release remain pending, as does dedicated native KVM
qualification. No live provider qualification was performed; public full-stage
admission remains gated.


### Original qualification request to native generation observation

The manager now exposes read-only correlation of a qualification execution with
its already durable native generation binding. It checks the configured local
node and complete original execution frame, then reads the incoming and physical
journals under their existing incoming-before-physical lock order. The physical
generation, kernel boot and lease must match the original binding. An unbound,
missing or changed publication returns no partial evidence; a newer generation
cannot substitute for the original. Private cleanup and artifact capabilities
are omitted from the returned descriptor.

Request revocation and physical authorization, revocation, exit and resource
removal remain independent observations. Revoked requests remain observable
without granting replay, cleanup, producer closure or evidence release authority.
Daemon reconstruction on the same kernel preserves the original correlation.
This uses the existing qualification binding; ordinary wake and migration request
provenance still require their own native protocol.

Pure Go tests cover exact original frames, foreign app/deployment/wake/attempt
and cleanup capabilities, unbound requests, configured node authentication,
changed physical leases and generations, revocation and daemon reconstruction.
Launch and cleanup behavior is unchanged. Dedicated native KVM qualification,
native producer closure and proof-backed release remain pending. No live provider
qualification was performed; public full-stage admission remains gated.


### Pinned qualification process incarnation observations

Qualification recovery can now require the exact previously observed native
instance, generation, kernel boot, PID and start time in addition to the full
original execution frame and configured node. A prepared generation becoming an
authorized process changes that identity and cannot silently satisfy the earlier
pin. Foreign or changed identities and canceled reads return no partial evidence.
Revocation remains observable for the same incarnation without implying exit or
resource removal. Portable tests exercise these transitions and mismatches.

Ordinary wake deployment and wake IDs still arrive through correlation metadata;
these fields are not an authenticated original dispatch capability. A separate
scheduler-to-vmmd protocol must carry and durably bind original dispatch ownership
before ordinary native preparation. This observation API does not introduce that
protocol, change launch behavior or authorize closure or release. Native KVM and
live provider qualification remain unperformed; public full-stage admission stays
gated.

### Explicit retained wake dispatch transport contract

A private versioned metadata envelope now carries the retained ordinary clone
wake dispatch record: original instance, app, deployment, node, wake, clone
request reason, requested method and UTC dispatch timestamp. Encoding accepts
complete canonical identities only and refuses to overwrite an existing envelope.
Decoding checks the configured local node and rejects missing, duplicate, empty,
unknown and unsupported fields without returning partial provenance. Ordinary
correlation headers cannot supply any missing ownership fields. Authentication
metadata and unrelated tracing metadata are preserved.

This codec requires the existing authenticated scheduler-to-vmmd channel; it does
not itself authenticate a peer. Its input must be the retained scheduler record,
not current instance state or reconstructed trace fields. It is not yet wired
into ordinary wake RPCs. Sender-side retained record retrieval, receiver-side
payload matching, durable incoming ownership and physical generation binding
must precede granting native launch authority. Delayed-producer revocation,
closure and proof-backed evidence release also remain pending. Portable tests
cover round trips and ambiguous, incomplete and foreign-node envelopes. No native
VM or live provider was exercised; public full-stage admission remains gated.

### Transactional original wake dispatch preparation

The store now provides sender-side dispatch preparation that records admission
and reads the retained original ownership in one read-committed transaction.
Table locks follow the retirement fence's deployment-before-instance order, then
an instance row lock serializes the original-dispatch check with other producers.
A previously retained clone dispatch fails rather than becoming permission to
retry, even if current deployment metadata has changed. The returned clone frame
uses the database's original wake ID, reason and timestamp; it becomes available
only after commit. Any error, including an uncertain commit, returns no frame.
Ordinary non-clone wakes return no clone envelope.

This additive store surface is not yet wired to the router or native launch.
Transport integration, receiver payload matching, durable native incoming
ownership, physical binding and delayed-producer closure remain pending. No
schema or launch behavior changes are introduced. Public full-stage admission
remains gated, and no native VM or live provider qualification is claimed.

### Gated router transport for original wake ownership

The router has an additive retained-dispatch preparer that replaces the existing
recorder for the selected admission, verifies the returned instance, app,
deployment, node and requested method, and attaches the private ownership
envelope before cold boot, restore or paused restore. Source wakes with no clone
record carry no envelope. Subsequent correlation metadata cannot replace the
retained original wake identity. Admission errors or foreign ownership return
before the VM RPC.

This path requires a separate client capability before admission. Older clients
cannot silently drop ownership, and the production VMM client rejects support
until durable native incoming binding exists. Production schedd configuration
continues to use its current recorder. The vmmd generic wake parsers also refuse
any checkpoint ownership envelope, including malformed or future fields, before
ordinary VM effects. Tagged requests cannot fall back to generic launch on this
receiver. The sender capability remains gated until a qualified native owner can
handle incoming admission, physical binding and delayed-producer revocation.

Portable router and in-process RPC tests cover original transport, metadata
preservation, single preparation, denied or foreign admission, ordinary source
wakes, unsupported clients and rejection before VM effects. Durable native
ownership and closure, proof-backed release, native KVM qualification and live
provider qualification remain pending. Public full-stage admission remains gated.

### Durable incoming checkpoint wake claims and tombstones

The native owner now has a private incoming wake journal containing the exact
retained scheduler dispatch, an independent incoming generation, kernel boot,
acceptance timestamp and separate claim/revocation flags. Its strict record reader
rejects missing, duplicate, unknown, damaged, public, foreign-instance or prior-boot
evidence. Claims and revocation use the existing canonical incoming instance lock
shared with qualification and generic native producers. A claim never replays;
pre-dispatch revocation persists an exact tombstone that survives daemon restart.
Errors, including lost publication replies, return no partial incoming ownership.

Wake and qualification records cannot borrow the same incoming instance. A new
wake claim or tombstone also refuses an existing physical owner. Generic native
producers fail when this namespace contains a retained or damaged record. This
first version deliberately grants no native producer capability: it does not
bind a physical generation, revoke an already bound process, prove producer
closure or release evidence. It is not exposed through a serving wake handler.
Production sender and receiver support remain gated until physical binding,
request payload matching and delayed producer revocation are implemented.
Manager claim and revoke accessors require the configured local compute identity
and a journal-backed backend; their descriptors carry incoming evidence only.

Portable journal tests cover restart, pre-dispatch tombstones, duplicate and
foreign claims, publication uncertainty, damaged and prior-boot records,
concurrent claim/revoke, cancellation, physical ownership and qualification
namespace exclusion. Dedicated native KVM acceptance remains pending; no native
VM or live provider was exercised. Public full-stage admission remains gated.

### Planned checkpoint wake physical generation binding

The native manager can now bind a claimed, unrevoked original dispatch to one
planned physical generation and validated workload lease. The incoming record is
published first under the shared incoming lock; only then is the prepared physical
journal published under its own lock. Qualification ownership, existing physical
owners, changed requests, invalid workload leases and repeated binding are
rejected. A retained binding cannot be replaced after an uncertain write, even
when the physical publication is missing. Errors return no partial ownership.

The incoming schema now stores the planned native generation and lease. Strict
version-1 records remain readable; binding upgrades them without changing the
original incoming generation, dispatch, boot identity or acceptance timestamp.
Generic producers remain blocked. Incoming revocation preserves this binding and
does not imply physical revocation, process exit or resource removal. Returned
NativeGeneration is planned ownership, not physical publication or launch proof.

Portable tests cover exact generation/lease publication, restart, duplicate
binding, generic producer exclusion, foreign requests, revoked claims, invalid
leases, publication uncertainty at both writes, manager preparation and legacy
schema upgrade. Tagged serving still requires frozen request payload matching,
native producer capability validation and durable physical revocation. Native
KVM acceptance, producer closure and proof-backed evidence release remain pending.
No live provider qualification was performed; public full-stage admission remains
gated.

### Ordinary checkpoint wake request commitment

The private request-aware preparation surface now retains a domain-separated
SHA-256 commitment to the complete exported `fcvm.WakeRequest` before publishing
its planned physical generation. It checks the original instance, app,
deployment, dispatch method, workload plan and physical RAM/CPU/boost settings.
Builder, disposable execution, app-task, paused-pool and already-prepared secret
handoffs are rejected. Snapshot ownership and selectors participate in matching;
a request commitment does not attest that stored artifact bytes are immutable.

The incoming journal uses strict version 3 records. Versions 1 and 2 remain
readable, but missing commitments cannot authorize request matching. Existing
lease-only preparation retains no request commitment. Neither preparation path
supplies a launch permit. Only the digest is persisted, not environment values
or sealed ciphertext. Invalid UTF-8 and malformed probe JSON are rejected before
encoding so replacement during JSON encoding cannot hide altered input.

Read-only matching checks the exact retained dispatch, planned lease and request
commitment, and rejects revoked ownership. Publication uncertainty preserves the
original commitment and blocks replacement, including after restart. Portable
tests cover changed artifacts, snapshot selectors, resources, environment,
network and readiness policy, legacy records, lost replies and manager binding.

This is a private pre-effects primitive, not a serving capability. Trusted caller
provenance, artifact immutability, lock-held producer validation, physical
revocation and native producer closure still need implementation and native
x86_64 KVM qualification before enabling tagged wakes or full-stage admission.
Live provider qualification remains canceled.

### Release integration with the current server and migration history

The accumulated checkpoint changes now follow ADR-977's apid server relocation:
existing stage server implementation and tests live in `pkg/apid/apidserver`,
while `cmd/apid` remains the daemon entry point. Its size baseline accounts for
this move of existing stage code; extracting that domain from server internals
is separate work. Newly authored apid domains still belong in their own package.

Unmerged checkpoint migrations were regenerated after the current main history
using the migration generator's prerequisite ordering. Their relative dependency
order is preserved, while colliding versions from independently
merged qualification changes remain untouched. This renumbering applies only to
this PR's unmerged migrations, not migrations already released on main.

Cold/restore qualification and checkpoint wake ownership exclude one another
under the same incoming lock. Checkpoint binding can still read its own retained
record; competing restore claim and recovery entry points reject that record.
This integration does not enable tagged serving or qualify native closure.


The release checks also cover schema/ledger drift: all unmerged checkpoint
migrations tolerate replay of their existing tables, indexes, functions,
triggers, columns and constraints. Existing admission and retirement checks are
retained, with a named activation-owner constraint for repeatable installation.
Fresh apply-and-walk and full replay of all forty migrations pass against a
disposable PostgreSQL database; generated SQLC output remains unchanged.

The old-transaction cutover regression accepts either an app-lock wait followed
by rejection or an immediate PostgreSQL serialization rejection from the current
snapshot guard. Both paths must refuse admission. Customer-platform acceptance
retains its entire suite and existing compiler memory bounds, with a forty-five
minute cold-build budget after the thirty-minute job completed state/API tests
but expired while compiling remaining packages.

Runtime admission captures environment-owned egress, signing and scan-policy
values from the deployment pin. Those values are also used for native producer
authorization. Current application-standard enrollment, revision, expiry,
signer and log-drain sources remain authoritative. A currently materialized
standard-controlled scalar field must match its effective projection; a scoped
pin cannot override it. Uncontrolled fields may differ between environments.

## Amendment 2026-11-10: stages leave production a slot

Stages share the app's plan concurrency budget, so on a small plan busy
stages could hold every slot while production was parked and refuse
production's wake (apps/projects review 2026-11-10, P7). While production has
no instance, a non-production environment (catalog stage or app-only scope)
is admitted only below the plan budget minus one. Once production serves, the
reserve no longer applies, so stages may use the rest of the budget. A plan
whose budget is one instance keeps its only slot for whichever environment
wakes first; reserving it would leave stages unable to run. The refusal names
the reserved ceiling with the stable concurrency-limit code. Invariant 1 is
unchanged: this only narrows admission.

Verification: `TestStagesReserveTheLastSlotForProduction` (pkg/sched).

## Amendment 2026-12-09: copied workloads go live dark without a prime

The first full clone on production stalled in `copying`. Preparation created
each copied deployment `pending` and handed it to schedd's `snapshot_prime`.
imaged activates only a deployment it is `snapshotting`, so it refused every
`deployment_ready` and `snapshot_written`, and each coordinator pass primed
again: one copied request workload booted and parked about ninety VMs before
the clone hit its deadline and compensated.

Preparation now marks each attached deployment live dark itself, through the
same `MarkDeploymentLiveDark` transaction dark promotions use: live, no route
weight, no prime. The copied artifact is the one already live in the source,
with its retained layers, so the stage's first request cold boots (ADR-005)
and the stage then captures its own snapshots, as environment branches do
(ADR-20261031193635). The workload resource is `ready` once its deployment is
live; publication still waits for every data proof. A failed activation
leaves the attached deployment `pending` and the next pass retries it, so the
step stays idempotent. No schedd or imaged change is needed.

Verification: `TestProjectEnvironmentCloneDeploymentPreparationActivatesDarkWithoutPrime`,
`TestPGCloneCoordinatorResumesPreparationAcrossCommitFailure` and
`TestPGCloneCoordinatorPublishesEmptyWorkCataloguesOnceWorkloadsAreLive`
(pkg/apid/apidserver).

## Amendment 2026-12-14: a clone's first release is published unpinned

With copied workloads live dark (amendment 2026-12-09), the next production
clone stopped in `publishing` until its deadline. The clone publishes the stage
as a project release set, and its TTL was the minimum `revision_pin_ttl_seconds`
over the stage's workloads. That field is an opt-in that defaults to 0, so for
any app without revision pins the TTL was 0 and publication answered
`clone_fence_rejected`. The tests passed only because their fixture pins every
app.

A clone's first release set replaces nothing, so it needs no rollback window.
When the minimum pin TTL is 0, the clone publishes that release with
`ttl_seconds = 1` (the column's minimum, `UnpinnedCloneReleaseTTLSeconds`) and
does not require member apps to keep revision pins. When every workload is
pinned, the clone keeps the pinned TTL as before. Every other release-set
publisher still requires each member app's pin retention to cover the release
TTL. No migration is needed.

Verification: `TestPGDatalessFullClonePublishesWithoutRevisionPins`
(pkg/apid/apidserver).

## Amendment 2026-12-15: a clone copies migration logins

A rehearsal shaped like a production Compose project (windmill) found that a
data clone refused, at admission, any source whose workloads hold a managed
PostgreSQL binding with `migration` access. Binding capture accepted only
`read_write` and `read_only`, and the refusal surfaced as the generic
`conflict`. Compose projects whose release command runs DDL bind such a login
(`MIGRATION_DATABASE_URL`), so they could not be cloned.

The clone now captures `migration` bindings like the others. The stage gets its
own migration login on its restored database, issued at generation 1 with the
same access, so a release command in the stage runs its DDL against the copy
and never against the source. Only the restore path copies them: it issues
the login through the provider, which returns the direct endpoint a migration
login needs. The checkpoint path hands each stage login the one endpoint the
provider assigned, so it refuses a direct-only login before capturing
anything. `data_api`, `auth`, `session` and `replica_only` bindings are still
refused. No migration is needed.

Verification: `TestPGDatabaseFullCloneOfComposeShapedProjectPublishes`
(pkg/apid/apidserver): no revision pins, a worker, release commands, legacy
`default` scope, two live deployments and a migration binding; the stage's
`DATABASE_URL` and `MIGRATION_DATABASE_URL` both bind the restored copy;
`TestPGCheckpointCloneRefusesMigrationLogins`.

## Amendment 2026-12-15: binding refusals are named

The windmill refusal above took a per-trait rehearsal to find because a
binding the clone could not capture surfaced as the generic `conflict` at
admission and `clone_fence_rejected` in the coordinator.

- A login whose access a stage cannot copy (`data_api`, `auth`, `session`,
  `replica_only`) is an inventory blocker at admission, as the missing restore
  window is: field `resource_coverage.managed_postgres_bindings.<KEY>`, code
  `postgres_access_unsupported`. No target is created.
- Any other binding capture refusal (a binding not ready, for example while a
  credential rotates) answers 409 `full_environment_clone_unavailable` with
  field `source.resource_bindings`, code `binding_capture_refused`.
- The coordinator records `postgres_access_unsupported` or
  `binding_capture_refused` for these instead of `clone_fence_rejected`.

Verification: `TestPGDatabaseFullCloneNamesUnsupportedLogin`,
`TestCloneCoordinatorNamesBindingRefusals` (pkg/apid/apidserver).

## Amendment 2026-12-17: a clone copies session and replica-only logins

`session` and `replica_only` logins are routing variants of `read_write` and
`read_only` (ADR-20261109180000): the same privileges, reached through the
direct endpoint or the standby's endpoint. A full clone now captures them like
the others, and the stage gets its own login of the same access on its
restored copy, issued through the provider.

- Only the restore path copies them. The checkpoint path hands each stage
  login the one endpoint the provider assigned, so it refuses a session login
  (direct-only, as migration logins are) and a replica-only login before
  capturing anything.
- A replica-only login exists only on a production-class database of a
  backend with standbys. The restored copy keeps the source's spec, so it is
  issued once the copy's standby is up; until then the provider refuses it and
  the clone retries the login on its next pass, within the clone's deadline.
- `data_api` and `auth` logins are still refused at admission
  (`postgres_access_unsupported`): their privilege contracts belong to the
  environment's Data API and Auth configuration, which a clone does not copy.
- During a rollout an apid of the previous release that picks up such a clone
  fails it closed: it cannot capture the binding and the clone compensates.

Verification: `TestPGDatabaseFullCloneCopiesSessionLogins`,
`TestPGCheckpointCloneRefusesMigrationLogins` (now also session logins),
`TestPGDatabaseFullCloneNamesUnsupportedLogin` (pkg/apid/apidserver).

## Amendment 2026-12-18: a clone copies Data API and Auth logins safely

Status: accepted (decisions 2026-12-18); built in three slices.

A full clone refuses `data_api` and `auth` logins (`postgres_access_unsupported`).
The logins could be issued on the restored copy the same way session logins are,
because their privileges live in the database that the restore copies. What is
unsafe is the configuration the clone already copies with them:

- Gregale Auth signs with `AUTH_JWT_KEY_<ID>` secrets. A copied key lets the
  stage issue tokens that production accepts.
- Auth's `AUTH_EXTERNAL_URL` and `AUTH_SITE_URL`, and the Data API's
  `DATA_API_JWKS_URL`, `DATA_API_ISSUER` and `DATA_API_AUTH_URL`, name
  production hosts. The stage's Data API would trust production's Auth, and the
  stage's Auth would send its links to production.
- The restored database holds real users' addresses and phone numbers, so a
  stage Auth with production's mail or SMS provider writes to real people.
- Data API MCP keys and agent scopes are stored per app, so a stage would share
  production's.

Decisions:

1. **Fresh signing keys.** The stage gets one new ES256 key and signer instead
   of the source's `AUTH_JWT_KEY_*`/`AUTH_JWT_SIGNER_*`, and its own
   `AUTH_JWT_SECRET` (GoTrue's HS256 secret). Tokens do not cross between the
   stage and production, so users sign in again on the stage. An app is Auth
   when it holds either kind of key, so an Auth app made before signing keys
   existed gets its own secret and held providers too.
2. **In-project URLs are rewritten.** In the five keys above, a URL whose host
   is a production host of an app in the same project (its default host or one
   of its domains) is rewritten to that app's stage host
   (`gateway.BuildEnvironmentHost`). Any other URL is copied unchanged.
3. **Outbound messages are held.** The stage's Auth starts without the email
   provider (`AUTH_EMAIL_PROVIDER`, `AUTH_EMAIL_FROM`, `AUTH_EMAIL_API_KEY`) or
   an SMS provider. Flows that send fail with `email_provider_unconfigured`
   until the owner configures the stage's provider (`gregale auth email` on the
   stage). SMS is held too: it writes to real users in the same way. So is
   `AUTH_EVENTS_KEY`, the account API key Auth publishes workflow events with;
   `gregale auth create --workflows --scope <stage>` mints the stage its own.
4. **Per-environment MCP keys.** Data API MCP keys and agent scopes gain an
   environment, and the clone issues the stage its own key. Agent scopes are
   copied to the stage's key.

Slices:

- **4A, value transforms:** the materialization transaction calls a
  transform from apid once the stage environment exists (its ID names the
  stage hosts) and writes the changed values in place of the captured ones.
  The transform only computes; apid reads the production hosts beforehand.
  apid never opens a customer secret (ADR-20261110210000): it seals the new
  signing key and the rewritten URLs itself, and it rewrites a URL *secret*
  only when the secret's value fingerprint (`value_hash`) matches a production
  URL it can name: `http(s)://<host>` with no path, `/`, `/auth/v1`, or the
  JWKS document under either, the forms the CLI writes. Any other URL secret
  is copied unchanged. URL *variables* are rewritten by parsing them. The new
  key is the only plaintext apid creates, as `gregale auth keys rotate` does on
  the client. Publication checks that a stage's values are the captured ones,
  so the same transaction records, per changed app, the SHA-256 of how the
  stage's customer values differ from the capture
  (`project_environment_clone_value_transforms`); publication accepts a stage
  whose difference has exactly that digest and whose managed credentials still
  match their preparations. Production's SAML key is still copied: a new one
  would make each identity provider distrust the stage's copy of the SSO
  configuration.
- **4B, per-environment MCP keys:** a stage's key and agent scopes live in
  `data_api_mcp_environment_keys` and `data_api_mcp_environment_agent_scopes`,
  keyed by app and environment; production's stay where they are. Side tables
  rather than a new column, because `data_api_mcp_keys` is keyed by `app_id`
  alone and release N-1 upserts on it, so no contract step follows. A stage's
  MCP routes are `/v1/apps/{slug}/environments/{environment}/data-api/mcp…`:
  the key's seal namespace names the environment, and requests go to the
  stage's host. The stage is a path segment, not a query parameter, because
  an apid of the previous release would ignore an unknown parameter and act
  on production; it answers 404 for the path. The CLI takes
  `--scope <stage>` on `data-api configure --mcp` and `data-api agents`,
  storing the key's hash in the stage's scope.
- **4C, admission:** `data_api` and `auth` logins become cloneable, and the
  clone issues the stage's MCP key. Until 4C ships, both are still refused, so
  4A and 4B alone change nothing a customer can reach. Before the
  materialization apid reads which of the project's apps have MCP data tools
  on in the source environment. For each, the transform makes a new Data API
  server key, puts its SHA-256 in the stage's slot m
  (`DATA_API_SERVER_KEY_M_SHA256`) in place of the source key's hash, and
  seals the key to the stage's namespace. The materialization transaction
  stores it in `data_api_mcp_environment_keys` with the source key's subject,
  read-only and agents modes, and copies the source's agent scopes; a source
  key removed in between fails the transaction. An app whose tools are off in
  the source loses the copied slot m settings, so no key apid holds for
  another environment works on the stage. No access is refused any more; the
  `postgres_access_unsupported` code stays for a future access. The previous
  release still refuses both accesses when it decodes the captured workload
  records, which its materialization and publication do, so a copier of that
  release never copies these values untransformed. apid builds the transform
  only while the stage does not exist yet: a retry after the materialization
  committed replays its receipt, which ignores the transform, so a source
  changed or deleted since does not block it. Sealing is required only when an
  app gets a new secret value. Cloning a stage also maps that stage's own app
  hosts, so its URLs move to the new stage. Only a capture that holds a `data_api` or `auth` login is transformed:
  the previous release refuses such a capture outright, and would fail to
  publish any other capture whose values differ from it, so any other capture
  is copied exactly as captured. A fresh materialization of a capture with
  such a login and no transform is refused
  (`ErrProjectEnvironmentCloneValueTransformRequired`). The plan's secret and
  variable quotas are checked again on the transformed values. Auth delivery
  settings are held whether they are secrets or plain variables;
  `GOTRUE_SMS_TEST_OTP` and its expiry are kept so test users still sign in
  by phone. `gregale data-api configure --scope <stage>` restarts only the
  stage's copy.
