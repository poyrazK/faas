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

## Alternatives

- **Build the dependency again inside the dependent's builder VM.** No
  ordering, but every dependent rebuilds the base and doubles the VM's time.
- **Push built images to a registry and pull them by reference.** Would need
  a per-project registry namespace and credentials in every build; the stored
  archive already exists.
- **Keep warning.** Leaves `FROM <name>` silently pulling a public image of
  the same name.
