# ADR-20261019120004: Server-owned safe project source releases

Date: 2026-10-12
Status: Accepted

## Context

Ordinary project apply admits and activates workloads independently. Partial
failure can expose a mixed graph. ADR-259 already provides immutable release
sets and atomic activation; ordinary source deploy does not orchestrate them.

## Decision

`gregale deploy --project --atomic --project-slug shop --path . --yes` scans the
complete source against the active production graph. The first version supports
existing HTTP source workloads with unchanged membership and configuration.
Revision retention and an active production release set are prerequisites.
Workers in service mode, image declarations, managed resource declarations,
release commands and operation declarations are refused. Secrets and triggers
are preserved; partial selection and persisted exclusions are not allowed.

Safe scan binds the previous graph ID into its plan token. The dedicated
POST /v1/projects/safe-deploy endpoint requires tracked submission identity and
forces safe admission. Older APID cannot accidentally execute ordinary apply at
this path. The CLI also requires a safe scan response before submission.

Safe apply validates the source-only diff and bypasses app reconciliation. Every
workload is rebuilt at explicit zero traffic, using the named production scope
that release sets use, rather than ordinary deploy's default-scope alias. It does
not advance project source checkpoints during enqueue. Release commands and
operation publication are rejected before those effects can execute.

The existing account-owned submission receipt contains the release baseline,
deadline and building/activated/failed/conflicted checkpoint. APID polls these
receipts independently of the CLI and rediscovers them after restart. The
readiness deadline includes one build timeout per member plus the shared grace
period, so a single builder can drain the whole graph. Interrupted admission,
incomplete or failed candidates, cancelled candidates and expired deadlines
cannot activate. A live candidate must also have completed the readiness stage,
which follows the existing HTTP smoke/hosting verification pipeline.

Ready graphs require the existing durable validator artifact preflight. State
locks the submission, project, apps and candidate deployments, compares the
previous active graph, validates complete membership and retention, and publishes
through the existing release-set primitive. The new active graph and terminal
submission checkpoint commit together. Retrying reconciliation after a lost
commit reply returns the same release ID. Operator publication, changed traffic
or ineligible members conflict instead of overwriting intent.

The CLI waits for the release checkpoint, not weighted rollout completion of the
dark candidates. --no-wait returns acceptance; saved-session resume reads the
same operation. Source and arbitrary server messages are not stored locally.
Cancelling the local wait does not cancel server-owned publication.

## Consequences

A failed candidate leaves the previous graph selected for production HTTP
requests. Successful candidates switch as one graph; the previous graph remains
available for its normal retention window and existing guarded rollback tools.
Failed batches retain candidate IDs for inspection and explicit cleanup.

This is source-only HTTP release safety, not atomic database migrations,
configuration deployment, worker activation or an automatic post-cutover rollback
policy. Those require separate execution and rollback contracts. The safe path
rebuilds all members and deliberately avoids enqueue-time source checkpoints.

The new migration adds a partial recovery index to the existing submission table;
no new operation table or VM lifecycle behavior is introduced. Deploy APID and
its worker before publishing updated CLI/SDKs. Dedicated host acceptance remains
required for production rollout; tests here verify orchestration and store
transactions without running microVMs.

## Amendment 1 (2026-12-04): Compose image services in atomic releases

The first version refused image declarations. A later change admitted
projects made only of HTTP `image:` services pinned by digest. Real Compose
projects mix `build:` and `image:` services, reference tags, run workers and
migrations, and with `deploy --local-images` supply some images from the
developer's machine. Each of these still refused the whole release.

An atomic release now selects each workload by where its artifact comes from,
and all candidates share the one cutover described above:

- **Source workloads** (`build:` or Gregale source) keep the rules above.
- **Registry image workloads** stage the image at zero traffic without a
  build. The image must stay in the app's configured registry and
  repository; only the image and source may change.
- **Local image workloads** (named in `local_images`) stage their uploaded
  image like any `--local-images` deploy. The image reference may change
  (it is a local tag); other configuration may not.

A project may mix all three. The rules for workers (`--workers`, with
ADR-20261019120008's admission gate) and release commands (`--migrate`, one
per project, ADR-20261019120007) now apply to image workloads as they do to
source workloads. An image workload's release command comes from a Compose
completion dependency or the root `Procfile`; a Gregale manifest in an
image workload's directory is still refused, because its declarations would
change configuration in the same release.

**Tags.** A registry image may be a tag. The CLI resolves every tag to a
digest when it plans the release, using the developer's registry credentials,
and sends the pins as `safe_release.image_pins` (workload → `repo@sha256:…`).
The pins are part of the release policy identity, so the plan token binds
them, and the candidate deploys the pinned digest even if the tag moves. The
server checks that each pin names the tag's registry and repository and that
every tag has a pin; it does not contact registries itself, so apid gains no
outbound registry access. A digest reference needs no pin. A CLI that cannot
resolve a tag (no credentials, registry down) refuses before submitting and
asks for a digest reference or credentials.

**Compatibility.** An apid without this amendment ignores `image_pins` and
refuses tags and mixed projects as before, so a newer CLI fails closed.
Deploy apid before the CLI. Managed resource declarations were still refused (see amendment 2).

## Amendment 2 (2026-12-05): Compose datastores in atomic releases

Amendment 1 still refused any project that declares a datastore (a Compose
`postgres`, `redis`, `mysql`, … service), so the common shape of an app plus
its database could never release atomically.

Datastores are not release members: a project deploy provides some of them
as managed databases and caches and binds their connection keys to the
services that use them, which is application configuration, not a candidate
artifact. An atomic release may therefore carry datastores only when it
leaves them exactly as they are:

- **Membership.** The Compose file declares the same datastore services as
  the project's last non-atomic production deploy. apid records that list in
  `project_compose_datastores` on every such deploy. Adding or removing a
  datastore service is refused, and so is a project with datastores whose
  last deploy predates the record.
- **Bound.** For every datastore Gregale provides (managed PostgreSQL, and
  managed Redis where enabled), the release plan would provision and bind
  nothing: every consuming service already has its connection key. A
  datastore that still needs a database, a cache or a binding is refused.
- **Not provided.** Datastores Gregale does not provide (mysql, mongo, a
  postgres the plan cannot hold) change nothing at deploy. They are admitted
  and listed with their usual warning.

Each refusal names the datastore and the remedy: deploy once without
`--atomic`, which provisions, binds or records the change, then release
atomically. The plan evaluates datastores in the default production
configuration scope a normal production deploy writes. `deploy check
--atomic` reports the membership rule; the binding rule needs the Compose
configuration, so the check reports it as decided at plan time. Service
additions (`--add-services`) follow the same rules. The migration is
expand-only; an apid without this amendment keeps refusing datastores, so
there is no ordering requirement beyond deploying apid.
