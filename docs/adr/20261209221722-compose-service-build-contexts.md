# ADR-20261209221722 · Compose build contexts from other services (`service:<name>`)

- **Status:** accepted (owner, 2026-12-09: "1" from the Docker capabilities
  list; order builds and reuse the built image; a service used only as a
  base is built and not deployed; an unknown name or a cycle refuses the
  apply)
- **Date:** 2026-12-09
- **Related:** [ADR-20261209090000](20261209090000-compose-build-additional-contexts.md)
  (named build contexts; `service:` was its slice 2),
  [ADR-1666](1666-migration-build-dependency-waits.md) (build dependency
  gates), ADR-003 (builds in builder microVMs).

## Context

Compose's `build.additional_contexts` can name another service's image as
`service:<name>`: `docker compose build` builds that service first and the
Dockerfile reads it with `FROM <context>` or `COPY --from=<context>`. Teams use
it for a shared base image built once in the same project, or to copy files
out of a tool image another service runs. Gregale ignored the entry with a
warning.

Each Compose service is its own app and builds on its own; builds of one apply
run in parallel on any builder node. A Dockerfile build's result is an OCI
image archive that builderd stores under the deployment's app-layer key, not a
registry image, so a build on another node can fetch it but cannot pull it by
reference. ADR-1666 already holds a queued build behind other deployments of
the same project without using a builder slot, and every claim path honours
it.

## Decision

1. **Image-backed services** (slice 1). `service:<name>` naming a service that
   runs a registry image (`image:` and no `build:`) becomes the
   `docker-image://` context of that image, interpolated as the scan reads the
   service. It joins the build's registry scope like any image context, so a
   private image pulls with the app's registry credential.
2. **Refused references.** A name the project does not declare, a service its
   active profiles leave out, or the service itself fails the scan with the
   name: the Dockerfile would otherwise read another image under that name.
   Cycles between built services refuse the apply in slice 2, when such
   references become valid.
3. **Built services** (slice 2). `service:<name>` naming a service built from
   source orders the builds: the referenced service's deployment is created
   first, and the dependent's deployment captures an ADR-1666 gate with an
   *image* pin on it. An image pin is ready when that deployment's build has
   succeeded (not when it is live), fails when it fails or is cancelled, and
   keeps the 30-minute deadline. Builderd then fetches the dependency's stored
   OCI archive, stages it beside the source, and the builder guest passes it to
   BuildKit as `oci-layout://`. The dependency's archive digest partitions the
   build cache. Until slice 2 ships, such an entry is left out with a warning,
   as before.
4. **Base-only services** (slice 3). A built service that only other services
   reference as a build context, and that would not otherwise run (no ports,
   no command of its own, or `deploy.replicas: 0`), is built and not deployed:
   it gets a build-only deployment that stops after its image is stored, with
   no VM, snapshot or route.

## Consequences

- Slice 1 needs no builder change: it reuses the image contexts of
  ADR-20261209090000 and its builder gate.
- Slice 2 adds a pin kind to ADR-1666 gates and relaxes them to the scopes and
  deployment kinds project apply uses; it serializes a dependent build behind
  its dependency, so the apply takes as long as the longest chain.
- A dependency that fails fails its dependents with its name, without running
  them.

## Amendment 1 (2026-12-10): the image archive is kept on purpose

Decision 3 assumed builderd keeps every build's OCI archive in object storage.
It does not: the archive stays in the builder node's export directory until
imaged converts it, and only the ext4 app layer is stored. Owner decision
(2026-12-10): keep the archive of a build other services read.

- The scan marks each built service another service names as `service:<name>`
  with `export_image` in its build options. The flag changes the service's
  build options, so the next apply rebuilds it once and keeps its image.
- Builderd strips the flag before the guest sees the options and, after a
  successful build or cache hit and before the build is marked succeeded,
  stores the archive at `apps/<slug>/<deployment-id>.oci.tar` beside the app
  layer. A build that cannot store it fails. Imaged deletes the archive with
  the deployment's layers.
- Project apply pins each `service:<name>` context with an *image* pin
  (`kind: "image"`) to the deployment it queued for that service in the same
  apply, or to the service's live deployment in the environment when the apply
  leaves it unchanged. A service the apply selected but did not queue refuses
  the dependent. Image pins work in any environment; API pins keep the
  default-scope rule. An image pin is ready once that deployment has a
  succeeded build, and fails when the deployment ends without one. It does not
  follow a later deployment of the service.
- Builderd downloads each pinned archive (at most
  `DockerfileBuildServiceImageMaxBytes`, 4 GiB) and stages it on the builder
  drive at `/build/service-contexts/<index>.tar`; the guest unpacks it and
  passes `--oci-layout` with `oci-layout://<store>@<digest>`. Such a build
  neither restores nor leaves a warm builder and exports its cache inline. A
  missing archive fails the build as the customer's, naming the service.
- Cycles between services' build contexts join `depends_on` in the plan's
  dependency check, so the plan refuses them.
- Release skew: an older builderd fails a `service:` context as invalid
  options, and an older guest fails the options acknowledgement; neither
  reads another image under the name. The builder gate
  (`FAAS_BUILDER_COMPOSE_BUILD_OPTIONS`) still holds every named context.

## Amendment 2 (2026-12-10): build-only deployments end as `built`

Owner decision (2026-12-10): a base-only service keeps its app, and its
deployment gets a new terminal status instead of a separate build record.

- The scan marks a service other services name as `service:<name>` with
  `build_only` (beside `export_image`) when Compose would not keep it
  running: `deploy.replicas: 0` or `scale: 0`, or no `ports`, no `expose`, no
  `command`, no `healthcheck`, no schedule, and no service that `depends_on`
  it. A service that serves keeps the slice 2 behaviour.
- Builderd strips `build_only` with `export_image` before the guest sees the
  options, keeps the image archive as in amendment 1, and completes the build
  with `BuildOnly`. `CompleteBuild` then ends the deployment in the same
  transaction as `built` with zero traffic, and builderd sends no imaging
  notification. Imaged lists only pending or building deployments for
  imaging, so nothing images, snapshots, routes or bills a `built`
  deployment. `built` is terminal; clients treat it as success.
- Migrations `20261210170017100`–`300` replace `deployments_status_check`
  with the wider `deployments_status_v2_check` (added `NOT VALID`, validated,
  then the old check dropped). Every deployment trigger ignores the new status: none acts
  on a change to anything but live, failed or cancelled.
- When project apply leaves such a service unchanged, an image pin falls back
  from its live deployment to its newest `built` one in the environment.
- A `built` deployment never snapshots, so the rollback-window GC never
  reaches it. Imaged's GC tick deletes the archive and layer of a `built`
  deployment once a newer built, live or superseded deployment of its app and
  environment is older than `BuildOnlyRetireAfter` (1 h) and no pending or
  building deployment's build gate pins it, then soft-deletes the row.
- A build no project apply queued (a push deploy, a preview, a retry) has no
  pin. Builderd reads the service's live deployment in the build's
  environment, or else its newest `built` one; with neither the build fails
  as the customer's, naming the service.
- Image pins read only the build, so their target may be a job or a
  deployment an environment holds, and the reader may itself be held. API
  pins keep their rules.
- Builderd refuses to keep an image larger than
  `DockerfileBuildServiceImageMaxBytes`, failing the service that built it,
  and stages at most `DockerfileBuildServiceImagesMaxBytes` (6 GiB) of
  service images for one build.
- Imaged deletes a kept image with its deployment's layers only when every
  layer was actually deleted and no pending or building deployment's build
  gate pins it.
- Known limit: a service that served before it became base-only keeps its
  last live deployment until that is retired by other means; the new `built`
  deployment does not supersede it.

## Alternatives

- **Build the dependency again inside the dependent's builder VM.** No
  ordering, but every dependent rebuilds the base and doubles the VM's time.
- **Push built images to a registry and pull them by reference.** Would need
  a per-project registry namespace and credentials in every build; the stored
  archive already exists.
- **Keep warning.** Leaves `FROM <name>` silently pulling a public image of
  the same name.
