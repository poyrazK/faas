# Run Docker in a sandbox

A sandbox session or job can run its own Docker Engine. `docker build`,
`docker run`, `docker compose up` and Testcontainers then work inside the
session as they do on a laptop: the session's VM is the boundary, so even
`--privileged` containers reach nothing the session's root cannot. The rules
in one place are under
[Run Docker in a session](sandbox-migration.md#run-docker-in-a-session); this
page walks through the common tasks.

## Start a session with Docker

```sh
gregale sandbox session create --preset ubuntu --docker
```

The session is ready once Docker Engine answers, so the first `docker`
command works at once. The `app` user is in the `docker` group:

```sh
gregale sandbox session exec <id> -- docker run --rm hello-world
```

- **Which sessions.** Agent and Ubuntu sessions ship Docker Engine with
  compose and buildx. An image or template session needs its own `dockerd` on
  `PATH`: build it `FROM` a Gregale base, or install docker-ce in it. The
  desktop and code-interpreter images have no Docker.
- **RAM.** Docker needs at least 1024 MB. Leave `--ram-mb` unset and the
  session is raised to that; a smaller `--ram-mb` is refused. The daemon and
  its containers share the session's RAM, so size it for both.
- **From code.** The API and SDKs take the same switch: `"docker": true` on
  `POST /v1/sandboxes`, Agents SDK `docker: true`, the E2B shims'
  `Sandbox.create('base', { docker: true })` (Python `docker=True`), and the
  MCP tool `gregale_create_sandbox` with `docker`.

## Bring up a stack with compose

Put the compose file in `/workspace` (import a directory, check out a repo, or
write it there), then:

```sh
gregale sandbox session exec <id> --workdir /workspace -- docker compose up -d
gregale sandbox session exec <id> --workdir /workspace -- docker compose ps
```

Images pull through the session's network mode. The default `registries` mode
reaches Docker Hub, GHCR, Quay, Google (`gcr.io`, `pkg.dev`), Microsoft
(`mcr.microsoft.com`) and public ECR, and nothing else; a service in the stack
that calls other sites needs `--network web`. Docker Hub pulls go through the
node's pull-through cache, so they do not count against Docker Hub's per-IP
limit and a second pull of the same image is fast. Private images work after
`docker login` inside the session and are never cached; to keep the
password out of the session, use the project's stored credentials instead
(next section).

## Pull private images with a project's credentials

Store the registry login on a project once, then name the project and the
registries when you create a Docker session:

```sh
gregale registry set --project shop --registry https://ghcr.io --user octo --password-stdin < token.txt
gregale sandbox session create --preset ubuntu --docker --registry-credentials shop=ghcr.io
gregale sandbox session exec <id> -- docker pull ghcr.io/octo/private-api:1.4
```

The session never holds the password. Its Docker config has a placeholder,
and the egress proxy swaps in the stored password only on requests to that
registry's hosts. `docker info`, `cat ~/.docker/config.json` or a leaked
environment show only the placeholder, which is worth nothing outside the
session.

- **Names.** Give each registry as the project stores it, without
  `https://`, comma-separated (at most 5): `shop=ghcr.io,quay.io`. Docker
  Hub is `docker.io`, whichever of its names it was stored under. A name the
  project has no credential for is refused with
  `registry_credential_not_found` before the session starts.
- **Who may.** The key needs `sandboxes:write` and `registry_credentials:read`
  (or `admin`), and must reach the project. An app key cannot use them.
- **Your own login wins.** If you run `docker login` for one of these
  registries inside the session, Gregale keeps your entry on later resumes.
  The registry logins are set when the session is created: a network update
  cannot change the session's `credentials` afterwards.
- **Usernames.** A stored username with a colon cannot be used; the session
  is refused before it starts.
- **Network.** In the default `registries` mode only the registries listed
  above can carry a credential; a private registry on another host needs
  `--network web`.
- **From code.** `"registry_credentials": {"project": "shop", "registries":
  ["ghcr.io"]}` next to `"docker": true` on `POST /v1/sandboxes` (and its
  batch form), and the same object on the MCP tool `gregale_create_sandbox`. The SDKs take
  it too: Agents SDK and E2B shim `registryCredentials: { project, registries }`
  (Python `registry_credentials={"project": ..., "registries": [...]}`). The session's
  `credentials` list each registry with its placeholder and the source
  `project:shop`, never the password.

## Reach a container's port

Publish the port on the session and expose it like any other:

```sh
gregale sandbox session exec <id> -- docker run -d -p 8080:80 nginx:alpine
```

Then expose 8080: pass `ports: [8080]` at create, call
`sandbox.exposePort(8080)` in an SDK, or `POST /v1/sandboxes/{id}/ports` with
`{"port": 8080}`. The preview URL is private behind a token by default.
Preview URLs need the installation's preview domain; where it has none,
exposing a port answers `sandbox_previews_off`. For that case, and for a
database or another TCP service,
`gregale sandbox session port-forward <id> 5432` forwards a local port over
the session's own tunnel, with no preview URL.
A port published to a container address only (`-p 172.30.0.2:8080:80`) cannot
be exposed.

## Run Testcontainers

Testcontainers finds the engine through `/var/run/docker.sock`, so tests that
start their own databases run unchanged:

```sh
gregale sandbox session exec <id> --workdir /workspace -- npm test
```

Give the session enough RAM for every container the suite starts at once.

## Keep images between runs

In an ephemeral session, images and containers live on the session's disk
(2 GB on Hobby, 4 GB on Pro, 10 GB on Scale) and end with it, so Hobby fits
small images only.

To keep them, use a persistent session:

```sh
gregale sandbox session create --preset ubuntu --kind persistent --docker
```

Images and containers then live on its volume (`volume_gb`; grow it with
`PATCH /v1/sandboxes/{id}` `{"volume_gb": 50}`). They survive pause, resume
and a restart, and a fork copies them, so the next run skips the pull. They
are kept out of the files API, workspace snapshots and exports.

## Run a job with Docker

A sandbox job takes the same switch. Docker is up before the checkout, so a
compose-based integration test is one command:

```sh
gregale sandbox job run --docker -- docker compose up --abort-on-container-exit
```

A rerun and `gregale sandbox job debug open` keep Docker. A daemon that does not
start fails the job in `provisioning` with `sandbox_docker_unavailable` and
the reason.

A job pulls private images the same way as a session: add
`--registry-credentials shop=ghcr.io` (or `"registry_credentials"` in the job
request). A rerun and a debug session keep them, and each is checked against
the key that starts it.

## When Docker does not work

`gregale sandbox session doctor <id>` reports whether the session asked for
Docker, whether the engine answers, and the end of
`/var/log/gregale/dockerd.log`.

| Symptom | Cause and fix |
|---|---|
| The session ends `failed` with `sandbox_docker_unavailable` | The image or template has no `dockerd`. Build it `FROM` a Gregale base, or install docker-ce |
| `docker: true` is refused with `validation` | The session is a desktop or code-interpreter session, or `--ram-mb` is below 1024 |
| `docker pull` times out | The registry is not in `registries` mode's list. Use `--network web` |
| `docker pull` of a private image says `unauthorized` | The session was created without `--registry-credentials` for that registry, or the stored login is wrong: check it with `gregale registry list --project <slug>` |
| `no space left on device` | The session's disk is full. Remove images with `docker system prune`, use a bigger plan, or use a persistent session with a larger volume |
| `Cannot connect to the Docker daemon` | dockerd stopped. It is restarted at most 5 times in 5 minutes; after that it stays down until the session restarts, and `dockerd.log` ends with why |
