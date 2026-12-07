# ADR-20261207190000 · Compose build.dockerfile_inline in the build options

- **Status:** accepted (owner decision 2026-12-07)
- **Date:** 2026-12-07
- **Related:** [ADR-20261019142544](20261019142544-compose-build-args-and-target.md)
  (Compose build args and target), [ADR-20261207173000](20261207173000-compose-build-ssh.md)
  (build.ssh), ADR-003 (builds in builder microVMs).

## Context

`build.dockerfile_inline` puts the Dockerfile in the Compose file. The scan
refused it with a warning ("commit the Dockerfile"). Every Dockerfile reader
on the host works on the uploaded source archive: the Dockerfile-or-Railpack
choice (apidsource's profile, builderd's framework detection), the private
base-image pull scope (`frameworkprofile.DockerfileRegistryScope`), the
accept-time stateless check (`scanDockerfileForStatefulShape`, which applies
`statefuldenylist`), and preflight.

## Decision

The inline text travels in the deployment's build options; the source archive
is never changed.

- `DockerfileBuildOptions.Inline` (`omitempty`, at most 64 KiB,
  `api.DockerfileInlineMaxBytes`, no NUL). Setting both `build.dockerfile` and
  `build.dockerfile_inline` is refused, as Compose refuses it. Compose
  interpolation applies to the text, as under `docker compose`.
- Its presence makes a Docker build whatever the context holds. Every source
  deploy path (Compose apply, git push, tarball, source ref, upload session,
  multipart) freezes the app's inline options into the deployment when the
  source declares no gregale.yaml `build:` of its own
  (`resolveSourceDockerfileBuild`), and apidsource writes a docker profile.
  builderd picks Docker from the frozen options; it reads the app's only for
  a deployment without a persisted profile, so a rebuild or rollback of a
  deployment frozen without the inline Dockerfile never switches engine. A
  reviewed environment source keeps its own build selection.
- guest-init writes it to `/tmp/gregale-inline-dockerfile/Dockerfile` on the
  builder's RAM-backed `/tmp` and runs `buildctl` with
  `--local dockerfile=` that directory and the source as the context.
- The registry scope adds the inline Dockerfile's `FROM` repositories to the
  source's. The accept-time stateless check (`scanForAppStatefulShapeAtRoot`)
  runs on the text instead of the source's Dockerfile, which the build does
  not read, on every deploy path; the source's data files are checked as
  before. Preflight reports a docker profile, gives a root inline service its
  own verdict, and applies the Dockerfile rules to the text, not to the
  context's Dockerfile. A Go command found for the service is dropped, as for
  any Dockerfile build.
- Build options are part of the build cache recipe and of the options SHA the
  guest acknowledges, so changing the text rebuilds.

## Alternatives rejected

- **Inject a file into the source archive** (`.gregale/inline/<service>`):
  every reader would work unchanged, but it rewrites the customer's archive,
  changing the digest that source provenance and attestations bind.
- **CLI-only** (the CLI writes the file before upload): git-push and GitHub
  builds would not get it.

## Release skew

An older guest-init does not know `inline` and acknowledges a different
options SHA, so builderd fails the build closed rather than building the
source's Dockerfile or Railpack. An older builderd drops the field before
the guest sees it: the build fails for a missing Dockerfile, or, when the
context has its own Dockerfile, builds that one. This window lasts only while
a release rolls apid out ahead of the compute nodes (deploy order: control
plane before edge/node), and needs a service that declares both an inline
Dockerfile and a context with its own.
