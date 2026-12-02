# ADR-20261201213731 · Boot a whole Compose project locally before deploying it

- **Status:** proposed
- **Date:** 2026-12-01
- **Scope:** `cmd/gregale` (`doctor --boot` in a Compose directory, `deploy --local-images --boot`)
- **Related:** ADR-20261130140000 (deploy a Compose project from local images), ADR-20261127120000 (deploy a local image), ADR-678 (Compose prebuilt images), ADR-682 (Compose healthchecks), ADR-1337 (Compose process overrides), ADR-384 / ADR-576 (service bindings), ADR-20261104221217 (sibling addresses import without opt-in)

## Context

`gregale doctor --image REF --boot` runs one image with local Docker as
Gregale would start it (linux/amd64, `PORT`, the app's RAM as a hard limit)
and checks that it starts, listens on `0.0.0.0:$PORT`, answers its readiness
probe and stays up. `deploy --local-image --boot` runs the same check and
stops before the upload when it fails.

A Compose project has no such check. Its services call each other and its
datastores, so booting one image alone fails on the first database
connection. Customers find out on the platform, one failed release at a
time, often only for the service that depends on the one that is wrong.

## Decision

1. **Entry points.** `gregale doctor --boot` in a directory with a Compose
   file boots the whole project. `gregale deploy --local-images --boot` runs
   the same check after the local build and before anything is staged or
   uploaded, and stops on any error. `--env-file` (doctor) and
   `--boot-env-file` (deploy) add values for the boot only; they override the
   Compose values and are never uploaded. Per-image probe flags
   (`--healthcheck-*`, `--execution-mode`) are refused: a Compose project
   declares those per service.
2. **What boots.** Every service the project scan deploys (after `--only`,
   `--exclude` and profiles for deploy):
   - a `build:` service is built by `docker compose build` for linux/amd64
     (as `--local-images` does) and its image is booted;
   - an `image:` service runs that image, pulled for linux/amd64 when it is
     not local;
   - a service Gregale builds from source with no Dockerfile is skipped with
     a "not checked locally" note; the rest still boot.
   Datastore services (the scan's managed datastores) are not checked: they
   run as throwaway locals (3).
3. **Throwaway datastores.** Each Compose datastore service is started from
   its own definition (image, environment, command, healthcheck) on a
   private Docker network, with no volumes and no published ports, and is
   given the service name as its network alias. The boot waits for its
   healthcheck when it has one. Every container and the network are removed
   when the check ends, on failure and on Ctrl-C too; containers carry the
   `dev.gregale.doctor=boot` label.
4. **Environment.** Each service gets, lowest precedence first:
   - its resolved Compose environment (`docker compose config`), less the
     platform-provided keys Gregale owns;
   - for a datastore it uses through the conventional key only
     (`projectsetup.ManagedConsumers`, e.g. `DATABASE_URL` with
     `depends_on: [db]`), a URL to the local datastore built from the
     datastore's own Compose environment (Postgres, MySQL/MariaDB,
     Redis/Valkey);
   - `GREGALE_SERVICE_<NAME>_URL` and `_HOST` for each service it depends
     on;
   - `PORT`, the serving port Gregale would use (the first Compose `ports:`
     target, else the image's single exposed port, else the default);
   - the boot env file.
   Values the boot used that Gregale will not import (not opted in,
   secrets; `projectsetup.PlanEnvImport`) are listed as a warning, so a
   project that boots only because of local Compose values says so.
5. **Service addresses differ by one documented detail.** On Gregale,
   `GREGALE_SERVICE_<NAME>_URL` is `http://<name>.svc.gregale:10081`, the
   service proxy port. Locally it is `http://<name>.svc.gregale:<its PORT>`,
   since there is no proxy. Each service container carries the aliases
   `<name>` and `<name>.svc.gregale`, so Compose-style addresses and the
   `_HOST` value resolve as they do on Gregale. The HTTPS alias
   (`_HTTPS_URL`, `<name>.internal`) is not set locally.
6. **Checks.** Every service is started in `depends_on` order without
   waiting, then all are checked at once with the single-image checks
   (`boot-start`, `boot-listener`, the HTTP or gRPC readiness probe from the
   service's `x-gregale` readiness check or `/`, the Compose or image
   HEALTHCHECK, `boot-stay-up`; a worker must keep running and a job exit 0).
   Each check names its service. Each service runs under its Compose
   memory limit, else `--ram`/`--size`, else the plan default for a new app.

## Consequences

- One command answers "will this project come up on Gregale?" before any
  upload, with the cause (crash log, wrong listen address, OOM, failing
  readiness) per service.
- The boot uses local Docker only; it costs nothing on the platform.
- Fidelity limits, documented in `docs/container-compatibility.md`: the
  service proxy port, private HTTPS, managed datastore versions and
  extensions, scale-to-zero and snapshots are not reproduced. Compose values
  Gregale will not import are used locally and flagged.

## Alternatives considered

- **`docker compose up` with an override file.** Simpler, but it mounts the
  project's volumes and bind mounts (a "throwaway" datastore would write to
  the customer's data directory), publishes the customer's host ports, and
  cannot apply Gregale's platform, memory limit and env without rewriting
  most of the file. Rejected.
- **A socat sidecar on port 10081 per service.** Exact URLs, but one more
  image to pull and one more moving part; apps that read the injected
  variable work either way. Deferred.
- **Booting only the selected service with stubs for its dependencies.**
  Misses the failures customers hit most: wrong datastore URLs and sibling
  addresses. Rejected.
