# ADR-20261130140000 · Deploy a Compose project from local images

- **Status:** proposed
- **Date:** 2026-11-30
- **Scope:** `cmd/gregale` (`deploy --local-images`), apid upload sessions, project scan and apply, `pkg/api`
- **Related:** ADR-20261127120000 (deploy a local image without a registry), ADR-678 (Compose prebuilt image workloads), ADR-682 (Compose image healthchecks), ADR-1337 (Compose process overrides), ADR-003 (builds run in builder microVMs)

## Context

`gregale deploy --local-image NAME` deploys one app from an image that exists
only in the customer's local Docker, with no registry
(ADR-20261127120000). A Compose project cannot do the same. Its services
either build from source in Gregale builder VMs (`build:`) or are pulled from
a registry by imaged (`image:` with no `build:`, ADR-678). A service whose
`image:` tag exists only on the customer's machine fails when imaged tries to
resolve it. A customer whose `docker compose build` already works locally
must still wait for Gregale to build every `build:` service again.

A project apply is one request. It carries one source tarball and a plan
token, creates any apps the plan adds, and releases the selected services
together, in dependency order, under one deploy group and one
protected-environment approval. An upload session today belongs to one
existing app (`/v1/uploads` requires `app_slug`), and committing it deploys
that app on its own.

## Decision

1. **Opt in with `gregale deploy --local-images`.** The flag is valid only
   when the deploy resolves to a Compose project. Without it, a project
   deploy behaves exactly as before. The `local_image_deploys` flag that
   gates `--local-image` gates this too.
2. **Two kinds of service use local images.** Among the services the deploy
   selects (after `--only`, `--exclude` and profiles):
   - A service with `build:` is built by local Docker: the CLI runs
     `docker compose -f <file> build <services>`, so Compose's own handling of
     build args, targets, secrets and contexts applies. Its image is the
     service's `image:` value, or Compose's default `<project>-<service>`.
   - A service with `image:` and no `build:` uses the local image when the tag
     exists locally and has no repository digest, meaning it was never pulled
     from or pushed to a registry. A tag with a repository digest, or one
     that is missing locally, is pulled by imaged as before.
   Datastore images on the ADR-678 denylist stay managed requirements and are
   never uploaded. Everything ADR-20261127120000 refuses is refused here too:
   images that aren't Linux/amd64, function apps, apps that require signed
   images, and images over the plan's image cap.
3. **The plan names local-image services.** The scan request lists the
   services the CLI will supply as local images. The plan marks each one
   `image_source: local_upload` and shows no build or registry pull for it.
   The plan token covers the list, so a protected-environment approver sees
   which services come from the customer's machine. An apid that does not
   know the field returns no marker. The CLI then stops before uploading
   anything and says the server does not support `--local-images` yet.
4. **Images upload before the apply, staged for the project.** For each
   local-image service, the CLI converts and uploads the image as
   `--local-image` does (`pkg/ociarchive`, an `oci_image_archive` upload
   session). The session is opened on a project route,
   `POST /v1/projects/_image-uploads` (and its `/v1/orgs/{org}/projects/...`
   form), naming `project_slug` and `workload` instead of an app, because the
   service's app may not exist until the apply creates it. Chunks, status and
   cancel use the same path with `?upload_id=`, which keeps the path literal
   so it cannot overlap the `/v1/projects/{slug}/...` routes. Being project routes, they
   resolve the same resource account and organization role as scan and
   apply. The session stores `<project>/<workload>` in
   `upload_sessions.app_slug`. No app slug contains `/`, and the column has
   no foreign key, so no migration is needed. The open-session cap and the
   account spool budget apply unchanged. The size cap is the account plan's
   image cap. The app upload routes (`/v1/uploads/{id}...`) treat a staged
   session as not found, so only the apply commits it.
5. **The apply consumes the uploads.** `ProjectApplyRequest.local_images` maps
   each workload name to its upload ID. The names must equal the plan's
   local-image services, or the apply fails with `project_submission_mismatch`
   before it changes anything. For each such service in the release loop,
   apid checks that the session belongs to the account, project and workload,
   is open and complete, and passes its checksum. It inspects the archive with
   the same checks as a single-app commit, then enqueues a Dockerfile-kind
   deployment with the uploaded image. It does not stage a source tarball or
   queue a builder VM, and builderd places the archive as it does for
   `--local-image`. The session's commit outcome records the deployment, so a
   retried apply attaches to it instead of deploying twice. Admission, rate
   reservation, freeze, approval and dependency order are the same as for
   every other service in the apply.
6. **Compose runtime settings carry over.** A local-image service keeps the
   contract a prebuilt `image:` service has. The main port is the first
   published TCP container target (ADR-678), falling back to the image's
   single exposed port. `command:` replaces CMD and keeps ENTRYPOINT.
   `healthcheck:` (ADR-682) and process settings (ADR-1337) apply. These
   settings are captured into the deployment's inferred profile beside the
   uploaded image.

## Consequences

- A Compose project deploys without a registry, and services the customer has
  already built are not built a second time in a builder VM.
- Release order: apid (scan, staging and apply) must reach every control
  plane before a CLI that sends `--local-images` is useful. The CLI's
  pre-upload marker check makes an older apid fail safely, before any bytes
  move.
- Layer reuse (ADR-20261127120000 amendment 1) applies per service: when a
  service's app exists, the CLI asks for its image base and stages a thin
  archive with `reuse_image_base`. The apply rebuilds the full archive from
  that app's base before it inspects and deploys it, and an accepted archive
  becomes the app's next base. If the base changed between the CLI's lookup
  and the apply, that service's result is refused ("previous image changed")
  and the next deploy uploads against the new base. A first deploy, or a
  service with no shared layer, uploads the full archive.
- An abandoned staged upload expires after 24 hours and the existing reaper
  removes it.
- The upload session's 1 GiB `total_size` check still bounds a single image,
  below the Scale plan's 2 GB image cap. This limit already applies to
  `--local-image`.

## Amendment 1 (2026-12-03): atomic releases, previews and image commands

The first version refused three things the user decided to allow:

- **Atomic project releases.** `--local-images` now combines with
  `--atomic`, `--safe`, `--verify`, `--migrate`, `--workers`, `--stabilize`
  and `--progressive`. The atomic path hands the staged uploads to the same
  release loop, so each local-image service is staged dark
  (`traffic_percent_explicit`, 0%) and cut over with the rest of the project.
  A release command runs in the uploaded image, as it would in a built one.
  The plan token still binds both the safe-release ID and the local-image
  list. An atomic release still takes source workloads only, so this covers
  `build:` services; an `image:` service is refused there whether its image
  is local or in a registry, as before.
- **Previews.** `--dry-run` and `--diff` scan with the local-image names and
  show the plan, marking each such service, but do not run
  `docker compose build` and upload nothing. A preview fails, as a deploy
  does, when the server does not mark every named service. `--boot` is
  refused with a preview, because nothing is built.
- **Compose `command:` and `entrypoint:` on `image:` services.** apid keeps
  the Compose command and process on the uploaded-image deployment and
  freezes them into its profile (`image_command`, ADR-686/1337). imaged's
  local-OCI path applies them to the uploaded image's config with the same
  rules as a pulled image: a command replaces CMD, and an entrypoint replaces
  ENTRYPOINT and drops the image CMD.

Release order: apid and imaged ship in the same control-plane step. While
apid is new and imaged is not, an older imaged ignores the frozen command and
starts the image's own. The whole path stays behind the `local_image_deploys`
flag, which is off for customers until the release is out.

## Slices

1. apid and API: project-staged uploads, the scan marker, `local_images` on
   apply, Compose runtime capture for uploaded images, OpenAPI and SDKs.
2. CLI: `--local-images` (Compose build, local tag detection, conversion,
   staged uploads, apply), docs and CLI reference.
3. Image-base reuse for existing apps, and a journey in `tests/journeys`.
