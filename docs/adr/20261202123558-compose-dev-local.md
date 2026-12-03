# ADR-20261202123558 · Run a Compose project's containers with `gregale dev --local`

- **Status:** proposed
- **Date:** 2026-12-02
- **Scope:** `cmd/gregale` (`dev --local` in a Compose directory)
- **Related:** ADR-20261107210000 (`dev --local`: local functions and apps, developer-session resources, `--offline`), ADR-20261201213731 (boot a Compose project locally), ADR-20261130140000 (deploy a Compose project from local images), ADR-384 / ADR-576 (service bindings)

## Context

`gregale dev --local` runs one app or a set of functions on the developer's
machine, connected to the developer session's Postgres and buckets, or to
local stand-ins in Docker with `--offline`. `gregale doctor --boot` boots a
whole Compose project once, checks it and removes it.

A Compose project whose services Gregale deploys from a Dockerfile or an
image has no local edit-and-run loop. `docker compose up` runs it, but
without the values Gregale gives each service (service URLs, `PORT`, the
session's database) and without a rebuild when the source changes, so what
runs locally is not what Gregale runs.

## Decision

Owner decisions 2026-12-02.

1. **Entry point.** `gregale dev --local` in a directory whose Compose file
   has at least one service Gregale would deploy from a Dockerfile or an
   image runs the project with local Docker. A directory whose Compose file
   only holds datastores keeps today's single-app and functions behaviour.
   Function and app flags (`--watch-command`, `--workflow-sleep-scale`,
   `--postgres`, `--bucket`) are refused in a Compose project.
2. **Containers.** Every container service runs as Gregale starts it
   (linux/amd64, `PORT`, the Compose process overrides and memory limit) on
   one project network, reachable from its siblings as `<name>` and
   `<name>.svc.gregale`. Its serving port is published on 127.0.0.1, at
   `--port` for the first service and the following ports for the next
   ones, falling back to a free port. Logs are streamed with the service
   name as a prefix. Ctrl-C removes the containers and the network.
3. **Data.** By default the project uses the developer session of the
   directory (as `dev --local` does): a Compose Postgres datastore is
   replaced by the session's Postgres when the session has one, and the
   session's buckets are given to every service. Any other datastore, or
   Postgres without a session database, runs from its Compose definition as
   a local container, with a note saying so. `--offline` runs every
   datastore locally. Local datastores keep their data in a per-project
   Docker volume between runs; `--reset` wipes it. `--no-remote` skips the
   session and runs the datastores locally too.
4. **Environment.** Each service gets what the boot check gives it
   (ADR-20261201213731 §3): its Compose environment less the keys Gregale
   provides, a datastore URL under the conventional key it uses,
   `GREGALE_SERVICE_<NAME>_URL`/`_HOST` for each sibling it depends on,
   `PORT`, then the session's values, then `--env-file` (default
   `dev.env_file`), which wins. Values reach Docker through its environment,
   never its command line.
5. **Reload.** Each `build:` service's context is watched with the
   developer upload's file selection (`.dockerignore` honoured) plus its
   Dockerfile. A settled change rebuilds that image and restarts only that
   container; a failed build keeps the old container running and prints the
   error. An `--env-file` change restarts every service. Image services are
   not watched. `--no-reload` turns watching off.
6. **Source services.** A service Gregale builds from source (no Dockerfile
   or image) runs with the existing `dev --local` app loop as a local
   process. Containers reach it, and it reaches the containers and
   datastores, through loopback ports: on Docker Desktop through
   `host.docker.internal`, on a Linux engine through a relay the CLI binds on
   the project network's gateway address.
7. **Differences from Gregale.** As in the boot check, service URLs use the
   sibling's own port, not Gregale's service proxy (10081). There is no
   snapshot, pause or scale-to-zero; `gregale dev` checks those.

## Consequences

- One command runs a mixed Compose project (containers, source services,
  datastores) wired as Gregale wires it, with data from the developer
  session by default.
- The CLI depends on Docker Compose only for `config` and `build`; it runs
  containers with `docker run`, as the boot check does, so the wiring and the
  checks share code.
- A Linux engine needs the relay because loopback listeners are not
  reachable from containers there; the relay listens only on the project
  network's gateway address.

## Alternatives considered

- **A new `dev --docker` flag**, or **extending `dev --all`**: rejected by the
  owner; `--local` already means "on this machine".
- **Always local datastores** or **always the session**: rejected; the
  session is the default for parity with `dev --local`, `--offline` stays the
  way to work without it.
- **Honouring Compose `develop.watch`**: rejected for v1; most projects do not
  declare it, and rebuild-and-restart needs no configuration.
