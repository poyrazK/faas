# ADR-20261209090000 · Compose build.additional_contexts

- **Status:** accepted (owner, 2026-12-09: "1" from the Docker capabilities
  list; all four source types; a path outside the source warns and is left
  out; contexts count toward the source upload limit)
- **Date:** 2026-12-09
- **Related:** [ADR-20261208130000](20261208130000-compose-build-options.md)
  (build-time options and their builderd gate), ADR-003 (builds in builder
  microVMs), [ADR-20261205140000](20261205140000-project-registry-credentials.md)
  (registry credentials), the 2026-11-28 build-context narrowing in
  `githubdBridge.spoolBuildSource`.

## Context

Monorepos give a service's Dockerfile more than its own directory: Compose's
`build.additional_contexts` names extra contexts that `FROM <name>` and
`COPY --from=<name>` read. A context is a directory, a registry image
(`docker-image://`), a Git repository or tarball URL, or another service's
image (`service:<name>`). The scan ignored the key with a warning, so such a
Dockerfile failed on Gregale, and worse, a `FROM shared` silently pulled
`docker.io/library/shared` when the name happened to exist there.

A Compose service built from source is staged with its build context as the
archive root (`stageApplyTarball` for the CLI, `narrowTarGz` for GitHub), so a
sibling directory is not in what reaches the builder VM. BuildKit 0.32's
Dockerfile frontend takes named contexts as `context:<name>=` frontend
options: `local:<name>` with a `--local` directory, `docker-image://`, Git and
HTTPS URLs, and `oci-layout://`.

## Decision

`api.DockerfileBuildOptions.Contexts` holds the named contexts, sorted by
name, each with exactly one source:

| Compose source | Stored as | BuildKit |
|---|---|---|
| a directory, relative to the build context | `Local`, relative to the source root | `--local gregale-context-<i>=<dir>` + `context:<name>=local:gregale-context-<i>` |
| `docker-image://<ref>` | `Image` | `context:<name>=docker-image://<ref>` |
| `https://…` | `URL` | `context:<name>=<url>` |

Bounds live in pkg/api/limits.go: at most `DockerfileBuildContextsMax` (8)
contexts, URLs up to `DockerfileBuildContextURLMaxBytes`. Names are lowercase
image names (they travel in a frontend option key).

1. **The scan fails soft**, as for the other build options: a path outside the
   uploaded project or repository, a missing directory, an `http://`, `git@`
   or credential-carrying URL, `service:` and a context over the cap are each
   left out with a warning; the scan never fails on them.
2. **Local contexts travel with the narrowed build context.** Both stagers
   copy context `i` under `.gregale-build-contexts/<i>/` of the service's
   archive (`api.DockerfileBuildContextsDir`); a context inside the build
   context is copied too, so the guest never has to map source paths into the
   narrowed tree. The builder guest moves that directory out of the build
   context right after unpacking, before flattening, so the main context
   neither ships nor exposes it. An archive that was not narrowed (a build
   context at the source root, or GitHub's fallback) holds the whole source,
   and the guest reads the context in place.
3. **The size counts toward the upload limit.** A staged archive with local
   contexts must still fit the plan's `SourceTarballMaxMB`; over it, the CLI
   deploy reports the workload's error and a GitHub build is refused, each
   with the limit, the observed size and the docs URL. No new quota.
4. **Image contexts join the build registry scope** with `build.cache_from`
   (`DockerfileBuildOptions.RegistryRepositories`), so a private image is
   pulled with the app's registry credential as `FROM` images are.
5. **URL contexts are public only.** BuildKit fetches them over the build's
   egress; credentials in a URL would land in the manifest and build logs, so
   they are refused. An unchanged source does not refetch a moved branch, as
   with a moving `FROM` tag; the docs say to pin a tag or commit.
6. **Release skew.** Contexts ride the `FAAS_BUILDER_COMPOSE_BUILD_OPTIONS`
   gate of ADR-20261208130000, but unlike the other build-time options they are
   never stripped: without them `FROM shared` would read a registry image. With
   the gate off, a build that declares contexts fails as a user error naming
   the reason. A builder guest from before this change drops the field, and its
   acknowledgement of the options hash fails the build, as before.

### Slice 2: `service:<name>`

A service's built image exists only as the builder's node-local `image.tar`
handoff, so `service:<name>` needs build ordering and a way to hand one build's
image to another. The likely shape is to build the referenced service first in
the same builder VM and pass it as an `oci-layout://` context, which needs no
cross-build storage; it gets its own decision before it is built. Until then
`service:` contexts warn and are left out.

## Consequences

- Monorepo Dockerfiles with `COPY --from=shared` build as under Docker Compose.
- A build archive with local contexts is larger by those directories; nothing
  is kept after the build beyond the usual source retention.
- Operators turn on `FAAS_BUILDER_COMPOSE_BUILD_OPTIONS=1` once the runtime
  release reaches the builder images; until then, builds that declare contexts
  fail with a clear message instead of building something else.
