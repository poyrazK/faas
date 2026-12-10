# Check that an image boots before deploying

`gregale doctor` and `gregale deploy check` read an image's metadata. Add
`--boot` and they also run it with your local Docker, the way Gregale starts
it, so a crash, a wrong port or an out-of-memory kill shows up before you
deploy.

## Boot one image

```sh
gregale doctor --image ghcr.io/acme/api:1.2 --boot
gregale deploy check --image ghcr.io/acme/api:1.2 --boot --env-file .env
```

The container runs as linux/amd64 with `PORT` set to the serving port (the
single exposed TCP port, otherwise 8080). The check reports whether the
container started or crashed (with its last output), answered `GET /` on
`0.0.0.0:$PORT`, and was still running 10 seconds after it started.

When nothing answers, it reads the container's listening sockets and names
the mistake, such as a server bound to `127.0.0.1` or to a port other than
`$PORT`; that diagnosis needs `cat` in the image.

Pass the variables the app needs to start with `--env-file`, in Docker's
env-file format. Use test values: the process runs for real.

## Check your readiness path

Pass the health path you deploy with:

```sh
gregale doctor --image ghcr.io/acme/api:1.2 --boot --healthcheck-path /healthz
```

Gregale only routes to an instance once that path answers 2xx, so the boot
keeps polling it through the startup window and fails with
`boot_health_failed` if it never passes. A redirect inside the container is
followed; one elsewhere, such as to your public `https://` URL, fails, as it
does on Gregale.

Gregale's probe sends the app's public host and `X-Forwarded-Proto: https`.
With `--app SLUG`, the boot sends that app's host too. Without it, a 400 is
only a warning, because apps that allow-list their host names (Django
`ALLOWED_HOSTS`, Rails `config.hosts`) refuse the local address.

## Workers and jobs

A worker or job serves no HTTP. Pass the mode:

```sh
gregale doctor --image ghcr.io/acme/worker:1 --boot --execution-mode worker
```

With `--app SLUG`, an existing worker or job app is checked as one without the
flag. No port is published, and the process is judged as Gregale judges a
first boot:

| Mode | Passes | Warns | Fails |
|---|---|---|---|
| Worker | Still running at the end of the window | Exits 0, since it would stop instead of working | Exits with any other code |
| Job | Exits 0, or still running at the end of the window | | Exits with any other code |

A job does its whole task and a worker takes real work, so point them at test
resources, never production credentials.

## gRPC services

```sh
gregale doctor --image ghcr.io/acme/orders:1 --boot --healthcheck-grpc
```

The boot calls `grpc.health.v1.Health/Check` over plaintext gRPC on `$PORT`,
as Gregale's probe does, and passes once it answers `SERVING`. Add
`--healthcheck-grpc-service NAME` to check one service.

| Failure | Meaning |
|---|---|
| `boot_grpc_health_missing` | The server does not implement the health service. |
| `boot_grpc_service_unknown` | The health server does not know the service name. |
| `boot_grpc_health_failed` | It answered, but never `SERVING` within the window. |

A server that serves only TLS is reported too: Gregale ends TLS at its edge
and probes the app in plaintext.

## Image HEALTHCHECK

An image with a `HEALTHCHECK` gets it run by Docker every second, with
retries scaled so the image's failure budget stays the same: an image checked
every 30 s with 3 retries can fail for 90 s, as on Gregale. The report says
healthy as soon as a check passes.

## Memory

The container gets the memory the app would get on Gregale, with no swap: the
RAM of the app named with `--app`, otherwise your plan's default for a new app
(512 MB when you are not signed in). `--ram MB` sets it directly. An app that
needs more crashes here with `boot_oom_killed` instead of after the deploy.
Give it more with `gregale app update APP --ram MB`, and leave some headroom,
since the guest kernel uses a little of the app's RAM.

## Images that exist only on your machine

When the registry cannot serve `--image`, the checks read the image from your
local Docker store instead, linux/amd64 first. The registry failure stays as a
warning, because `deploy --image` pulls from the registry. Deploy such an
image with `gregale deploy --local-image`.

## Check while deploying a local image

```sh
gregale deploy --local-image team/api:dev --boot --healthcheck-path /healthz
```

The same checks run before the image is saved or uploaded. A crash, a
listener on the wrong address or port, an out-of-memory kill or a failing
health check stops the deploy with the findings, and nothing is uploaded;
warnings are printed and the deploy goes on.
`--boot-env-file FILE` passes variables to the local container only. Pressing
Ctrl-C stops the deploy.

## Boot a whole Compose project

In a directory with a Compose file:

```sh
gregale doctor --boot                          # every service Gregale would deploy
gregale doctor --boot --env-file boot.env      # plus values for the boot only
gregale deploy --local-images --boot           # the same check before uploading
```

It builds the `build:` services for linux/amd64, pulls the `image:` ones and
runs each service with the checks above. Each runs under its Compose memory
limit, else `--ram`, else the plan default. A service Gregale would build from
source with no Dockerfile is skipped with a "not checked locally" note.

Datastores such as Postgres and Redis run as throwaway containers on a private
network, with no volumes and no published ports. Every container and the
network are removed afterwards, also on failure or Ctrl-C.

Each service gets its Compose environment, a URL to a local datastore it
reaches by the usual key (`DATABASE_URL` with `depends_on: [db]`),
`GREGALE_SERVICE_<NAME>_URL` for each dependency, `PORT`, and the values from
`--env-file`, which win. A service that only works because of values Gregale
would not import, such as `env_file` values or secrets, gets a `boot-env`
warning naming them.

The local boot does not reproduce managed datastore versions and extensions,
scale-to-zero, snapshots or private HTTPS. Service URLs point at each
service's own port instead of Gregale's proxy port 10081; an app that reads
the injected variable works either way.

## Before you rely on it

On an Apple silicon Mac, Docker runs the amd64 image under emulation, so
startup is slower than on Gregale. Set `GREGALE_DOCKER=podman` to use another
Docker-compatible client. The container is removed afterwards, and nothing
runs on Gregale.

## Related

- [Deploy a Docker image](container-deploy-image.md)
- [Docker health checks on Gregale](container-healthchecks.md)
- [Fix a container that runs in Docker but not on Gregale](container-troubleshooting.md)
- [Container compatibility](container-compatibility.md)
