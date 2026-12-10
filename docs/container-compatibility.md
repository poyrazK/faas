# Container compatibility

Gregale's container contract is:

> A stateless Linux/amd64 OCI image that starts an HTTP server on
> `0.0.0.0:$PORT` can be deployed without rewriting it as a function.

Deploy an existing image directly:

```sh
gregale deploy check --image registry.example.com/team/api@sha256:<digest>
gregale deploy --image registry.example.com/team/api@sha256:<digest>
```

For a private registry you are already logged in to with `docker login`, add
`--docker-config ~/.docker` to `deploy --image`, `deploy check` or `doctor`; see
[registry credentials](registry-credentials.md).

An image that exists only on your machine deploys without a registry:

```sh
gregale deploy --local-image team/api:dev        # runs `docker image save`
gregale deploy --image-archive api.tar           # a file from `docker save -o api.tar team/api:dev`
```

The CLI converts the saved image into a single-image Linux/amd64 OCI archive
and uploads it through the resumable upload session. The archive may be as
large as your plan's app layer (256 MB Free, 512 MB Hobby, 1 GB Pro, 2 GB
Scale); larger images fail with `source_too_large`. Nothing is built: the image
deploys exactly as saved. Set `GREGALE_DOCKER=podman` to save with a
Docker-compatible client other than `docker`. Apps that require signed images
and function apps only accept registry images. Pushing to a registry is still
faster for large images and is the better choice in CI. A redeploy of the
same app uploads only the layers its previous local image did not have, so
changing the top layer of a large image sends just that layer; the CLI prints
how many layers it reused, and falls back to a full upload if the previous
image changed meanwhile. Local image deploys are
being released gradually; an account without them gets "Local image deploys
unavailable" and can deploy through a registry instead.

### Compose projects from local images

A Compose project deploys from your local Docker with `--local-images`:

```sh
gregale deploy --local-images                    # in the directory with compose.yaml
gregale deploy --local-images --only api,web     # a subset of services
```

The CLI runs `docker compose build` for every selected service with `build:`,
and also supplies every `image:` service whose tag exists only on this machine
(it has no registry digest; Podman's `localhost/` digests count as local).
Docker's containerd image store records a digest for images you build too, so
there an `image:` tag looks pulled and Gregale pulls it from its registry;
give such a service `build:` instead. Registry images are pulled by Gregale as before,
and datastores such as Postgres or Redis stay managed services. The CLI plans
the project first and uploads nothing unless the server accepts every local
image; then it saves, converts and uploads each image, and one apply deploys
them together with the rest of the project. One deploy supplies at most 32
services this way, and each image counts against the app layer limit of your
plan. Running the deploy again after rebuilding an image deploys the new
image even when the Compose source did not change. `--local-images` cannot be combined with the other
image or source flags.

An atomic release (`--atomic`, `--safe`, `--verify`, `--migrate` and the
other release flags) works with `--local-images`: each uploaded image is
staged dark with the rest of the project and cut over together, and a
`--migrate` release command runs in the uploaded image. The release may mix
`build:` services, local `image:` tags and registry images; registry tags are
pinned to digests when the release is planned (see
[project releases](project-releases.md#release-compose-images-and-source-together)). `--dry-run` and
`--diff` show the plan, with each local-image service marked
`image=from this machine (--local-images)`, without building or uploading
anything; check the images themselves with `gregale doctor --boot`. An
`image:` service's Compose `command:` and `entrypoint:` apply to its uploaded
image as they would to a pulled one.

```sh
gregale deploy --local-images --dry-run          # the plan, nothing built
gregale deploy --local-images --atomic --verify  # one coordinated release
```

Add `--boot` to check the image on your machine first:

```sh
gregale deploy --local-image team/api:dev --boot --healthcheck-path /healthz
```

It runs the same checks as `doctor --boot` (below) before the image is saved
or uploaded, with the deployment's `--healthcheck-path`, the RAM of its
`--size` (else the app's, or a new app's default) and the app's public host
when the app exists. A crash, a listener on the wrong address or
port, an out-of-memory kill or a failing health check stops the deploy with the
findings, and nothing is uploaded; warnings are printed and the deploy goes on.
`--boot-env-file FILE` passes variables the app needs to start to the local
container only; set them on the app with `gregale env` or `gregale secrets` for
the deployment. A worker or job (`--execution-mode`, or `gregale.yaml`) is
checked without HTTP, and a `--healthcheck-grpc` deploy with gRPC health, as
described below. `--boot` is refused with `--create-only`.
Pressing Ctrl-C during the check stops the deploy.

## Boot the image locally before deploying

`doctor` and `deploy check` read image metadata only. Add `--boot` to also run
the image with your local Docker, the way Gregale starts it: as linux/amd64, with
`PORT` set to the serving port (the single exposed TCP port, otherwise 8080).

```sh
gregale doctor --image ghcr.io/acme/api:1.2 --boot
gregale deploy check --image ghcr.io/acme/api:1.2 --boot --env-file .env
```

It reports whether the container started or crashed (with its last output),
answered `GET /` on `0.0.0.0:$PORT`, and was still running 10 seconds after it
started. When nothing answers, it reads the container's listening sockets and
names the mistake, such as a server bound to `127.0.0.1` or to a port other
than `$PORT`; that diagnosis needs `cat` in the image. Pass the variables the
app needs to start with `--env-file` (docker env-file format).

A worker or job serves no HTTP. Pass `--execution-mode worker` or
`--execution-mode job` (with `--app SLUG`, an existing worker or job app is
checked as one without it) and the boot publishes no port and judges the
process as Gregale does when it first boots a deployment: a process still
running at the end of Gregale's observation window (the report shows its
length) is a working worker, a job that exited 0 has completed, and any other
exit is a startup failure. A worker that exits 0 is a warning, since it would
stop instead of working; a job still running at the end of the window passes.

The process runs for real on your machine: a job does its whole task, and a
worker takes real work until the window ends and the container is removed.
Pass env that points at test resources, never production credentials.

Pass `--healthcheck-path /healthz` (the path you deploy with) to probe the
app's readiness route instead of `/`. Gregale routes to an instance only once
that path answers 2xx (after redirects), so `--boot` keeps polling it through
the startup window and fails with `boot_health_failed` if it never passes. A
redirect within the container is followed; one elsewhere, such as to the public
`https://` URL, fails the check, as it does on Gregale. Gregale's probe sends the
app's public host and `X-Forwarded-Proto: https`; with `--app SLUG` the boot
sends that app's host too. Without it, a 400 is only a warning, because an app
that allow-lists its host names (Django `ALLOWED_HOSTS`, Rails `config.hosts`)
refuses the local address. Without a health path, any answer on `/` counts, as
it does for readiness by connection.

A gRPC service that deploys with `--healthcheck-grpc` is checked the same way
with `--boot --healthcheck-grpc [--healthcheck-grpc-service NAME]`: the boot
calls the standard `grpc.health.v1.Health/Check` over plaintext gRPC on
`$PORT`, as Gregale's readiness probe does, and passes once it answers
`SERVING`. It fails with `boot_grpc_health_missing` when the server does not
implement the health service, `boot_grpc_service_unknown` when the health
server does not know the service name, and `boot_grpc_health_failed` when it
answers but never `SERVING` within the startup window. A server that serves
only TLS is reported too: Gregale terminates TLS at its edge and probes the
app in plaintext.

An image with a `HEALTHCHECK` also gets it run by Docker, every second, with the
retries scaled so the failure budget (retries × interval) stays the image's:
an image checked every 30 s with 3 retries can fail for 90 s before it is
unhealthy, as on Gregale. The start period is unchanged. `boot-healthcheck`
reports healthy as soon as a check passes; after the startup window it reports
unhealthy, or still within its retries, with the last check's output.

The container gets the memory the app would get on Gregale, with no swap: the
RAM of the app named with `--app`, otherwise your plan's default for a new app
(512 MB when you are not signed in); `--ram MB` sets it directly. An app that
needs more memory crashes with `boot_oom_killed` here instead of after the
deploy. Give the app more RAM with `gregale app update APP --ram MB`. The guest
kernel on Gregale uses a little of the app's RAM, so leave some headroom. The container is
removed afterwards, and nothing runs on Gregale. On an Apple silicon Mac, Docker
runs the amd64 image under emulation, so startup is slower than on Gregale.
Set `GREGALE_DOCKER=podman` to use another Docker-compatible client.

An image that exists only on your machine is checked too. When the registry
cannot serve `--image`, `doctor` and `deploy check` read the image from your
local Docker store (`docker image inspect`, linux/amd64 variant first) and run
the same metadata checks on it; `--boot` then uses its serving port. The
registry failure stays as a warning, because `deploy --image` pulls from the
registry: deploy such an image with `gregale deploy --local-image`. The size
check uses the unpacked size Docker reports. A registry that has the image but
answers with the wrong platform or a malformed manifest is reported as is.

### Boot a Compose project locally

In a directory with a Compose file, `--boot` checks the whole project with
your local Docker:

```sh
gregale doctor --boot                          # every service Gregale would deploy
gregale doctor --boot --env-file boot.env      # plus values for the boot only
gregale deploy --local-images --boot           # the same check before anything is uploaded
```

It builds the `build:` services for linux/amd64, pulls the `image:` ones, and
runs each service as Gregale would start it, with the checks above per
service: it starts, listens on `0.0.0.0:$PORT`, answers its readiness probe or
`/` (a worker must keep running and a job exit 0), passes its Compose or image
HEALTHCHECK and stays up. Each service runs under its Compose memory limit,
else `--ram` (`--size` for deploy), else the plan default. Every check names
its service. A service Gregale builds from source, with no Dockerfile or
image, is skipped with a "not checked locally" note.

The project's datastores (Postgres, MySQL, Redis and the other images Gregale
treats as datastores) run as throwaway containers from their Compose
definitions, on a private network, with no volumes and no published ports.
The boot waits for a datastore's healthcheck when it has one. Every
container and the network are removed afterwards, also on failure or Ctrl-C.

Each service gets:

- its Compose environment (resolved by `docker compose config`, `env_file`
  included), less `PORT` and the `GREGALE_` keys Gregale sets;
- for a datastore it reaches only by the conventional key (`DATABASE_URL`
  with `depends_on: [db]`), a URL to the local datastore built from the
  datastore's own environment (`POSTGRES_USER`, `POSTGRES_PASSWORD`,
  `POSTGRES_DB`, the MySQL/MariaDB equivalents, or `redis://db:6379`);
- `GREGALE_SERVICE_<NAME>_URL` and `_HOST` for each service it depends on;
- `PORT`, the serving port (the first Compose `ports:` target, else the
  image's exposed port, else 8080);
- the values from `--env-file` (`--boot-env-file` for deploy), which win over
  the Compose ones. Env values are passed to Docker through its environment,
  never on its command line, and nothing in the file is uploaded.

A service that booted with Compose values Gregale does not import (values
without `x-gregale-env-import: true`, `env_file` values, secrets) gets a
`boot-env` warning naming them, so a project that works only because of local
values says so. Set them with `gregale env set --app APP KEY=VALUE`.

The local boot differs from Gregale in a few ways. `GREGALE_SERVICE_<NAME>_URL`
points at the service's own port (`http://api.svc.gregale:8080`) instead of
Gregale's service proxy port 10081, and `_HTTPS_URL` is not set; an app that
reads the injected variable works either way. Each service also answers as
`<name>` and `<name>.svc.gregale` on the boot network. Managed datastore
versions and extensions, scale-to-zero, snapshots and private HTTPS are not
reproduced.

Gregale preserves the OCI/Docker process model. Image metadata supplies the
entrypoint, command, environment, working directory, user, health check, stop
signal, and exposed ports. Deployment overrides can replace the start command,
port, or readiness settings. An explicit port wins; otherwise a single exposed
TCP port seeds the default.

This makes existing Go, Rust, Java, Spring, .NET, Node, Python, nginx, custom
binaries, and Docker applications portable. Images can come from a Dockerfile
or an OCI registry. A multi-platform index resolves to its Linux/amd64 image.

Images that do not share a Gregale-optimized base can use a self-contained
full-rootfs deployment. Paid plans enable that path automatically; Free plans
currently require an explicit opt-in. The resulting workload still uses the
same Firecracker isolation, snapshots, metering, routing, and scale-to-zero
lifecycle.

The portability boundary is intentionally small: Linux/amd64, a stateless HTTP
listener reachable on `0.0.0.0`, and a process that honors `PORT` (default
`8080`). The root filesystem is ephemeral. OCI volumes and host mounts do not
create durable storage, and privileged mode, host devices, host networking, and
the Docker socket are not supported.

Persistent container disks are outside Gregale's service contract. Store durable
application state in object storage or an external database. Snapshot reuse is a
startup optimization and does not guarantee filesystem persistence across
instances, cold fallback, redeployment, or node failure. The ephemeral disk
allowance includes application content and filesystem overhead, rather than
guaranteeing that amount of free scratch space.

While an image is assembled, its layers may write at most twice the plan's
ephemeral disk allowance in file content (`LayerExtractionBudgetMultiple`).
Content that a later layer replaces or deletes still counts toward this
budget. The layers may also apply at most 2,000,000 entries in total (files,
directories, links and whiteouts, `LayerExtractionMaxEntries`), twice the
1,000,000 entries the runtime scan accepts. An image that exceeds either
limit fails with `app_layer_too_large` before assembly finishes. A registry blob download may wait up to 60 seconds for
headers or for its next bytes, and may take up to 30 minutes in total.

Direct OCI images use TCP listener readiness by default; Gregale does not
invent a `/healthz` endpoint that the image never declared. An explicit
deployment health-path override selects HTTP readiness instead.

For an image with TCP readiness and no HTTP health path, the post-readiness
public smoke checks candidate route connectivity at `/`. A candidate-authored
2xx, 3xx, 401, 403, or 404 response can verify connectivity; an API does not
need to implement a successful root route. Gateway errors, missing candidate
response evidence, a different revision, 429, and 5xx still fail verification.
An explicit HTTP health path (including `/`) continues to require 2xx.

The deployment's `hosting_receipt.smoke.verification` records `http_health`
or `route_connectivity`, alongside the actual response status.
`authentication: platform_challenge` means the platform probe bypassed Gregale
customer access gates; it does not prove anonymous access or bypass
application-owned authentication. Connectivity probes record redirects without
following them.

Both candidate verification contracts require an authenticated candidate
response, including explicit HTTP health checks. A deployment header alone,
gateway error, or missing/invalid response proof cannot verify the candidate.
Candidate redirects are never followed; HTTP health requires a proven 2xx on
the configured path.

If challenge publication, the public gateway response, or the verification
transport remains unavailable, the candidate stays `snapshotting` and retries
through the durable notification outbox. A transport failure does not establish
whether the app or platform caused it. The existing serving deployment keeps
traffic. Recovery progress is
available in `stage_state.hosting_verification`: `attempts`, `deadline_at`,
`last_error_code`, and `retry_not_before` (the earliest eligible retry, not a
promised delivery time). `last_error_code` distinguishes publication, gateway,
transport, missing-proof and wrong-deployment failures. The five-minute
recovery window survives platform restarts and changes of outage reason. If it
expires, the deployment fails with `deployment_verification_unavailable`;
inspect deployment and gateway diagnostics before retrying. A proven candidate
response with an unhealthy status retains `deployment_smoke_failed`.

Roll out response-proof support to all gateways before enabling this verifier
for HTTP health checks; an older gateway cannot verify a candidate.

Gregale adds the managed infrastructure around that process: TLS, readiness,
logs and metrics, snapshots, autoscaling, and scale-to-zero.

## Runtime environment

The process starts in the environment a container runtime provides:

| | Gregale | Docker |
|---|---|---|
| Process user | The image's `USER`; without one, a registry image runs as root, and an app Gregale builds from a Dockerfile or from source runs as `app` (uid 1000) | The image's `USER`, else root |
| `HOME` | The image or deployment value; else the user's passwd home when the user can write there; else `/tmp` | The image value, else the passwd home |
| `PATH` | The image or deployment value, else `/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin` | Same |
| Working directory | `WORKDIR`, created for the process user when missing | Same |
| Open files (`ulimit -n`) | 65,536 soft, 1,048,576 hard, unless the Compose `ulimits` set it | Varies by host; Kubernetes gives 1,048,576 |
| Other limits (`ulimit`) | The kernel defaults, or the Compose `ulimits` | The daemon defaults, or `ulimits` |
| Hostname | The Compose `hostname`, else `gregale` | The `hostname`, else the container ID |
| `/etc/hosts` | The image's file, plus `127.0.0.1 localhost` and `10.0.0.2 <hostname>` when it lacks them, then the Compose `extra_hosts` | Generated, with `extra_hosts`; image entries ignored |
| `/tmp` | RAM-backed tmpfs, up to half the instance's RAM, starting with the image's `/tmp` files | The image's directory on the container disk |
| `/dev/shm` | tmpfs, up to half the instance's RAM | 64 MB tmpfs |
| `/dev/pts` | Mounted | Mounted |

Files in `/tmp` and `/dev/shm` use the instance's memory: filling them hits
the plan's RAM limit, not a disk-full error. Write large scratch files under
the home directory or the working directory instead; that space counts against
the ephemeral disk allowance.

An app that runs as `app` cannot change files its image installed as root. A
startup script that edits a config file in place, for example `sed -i` on a
file under `/usr/local/etc`, fails with `Permission denied`, although the same
image works under Docker, where it runs as root. Write the edited copy to
`/tmp` or the home directory and start from that copy, or add `USER root` to
the Dockerfile.

## Randomness after a snapshot restore

A scaled-to-zero app wakes from a snapshot of its running process, so any
random generator the process held in memory is restored with it. The guest
kernel is reseeded on every wake, so anything that reads the kernel on each
call is always safe: `/dev/urandom`, `getrandom(2)`, Go `crypto/rand`, Python
`secrets`, `os.urandom` and `uuid.uuid4`, and Node `crypto.webcrypto`.

For Node and Python, Gregale also reseeds the process itself before a woken
instance serves traffic. It covers Node `crypto` (and the OpenSSL
state behind TLS), `crypto.randomUUID`, `crypto.randomInt` and `Math.random`,
and Python `random`, `ssl`, and numpy's global `numpy.random` functions. If a
process cannot confirm the reseed, the instance cold-boots instead of waking
from the snapshot.

Java on Java 16 or newer is reseeded the same way:
Gregale adds a small agent to `JAVA_TOOL_OPTIONS`, which resets `Math.random`,
`ThreadLocalRandom`, `SplittableRandom` and the seed that a `new Random()`
draws from. Every JVM then prints `Picked up JAVA_TOOL_OPTIONS: …` on stderr
when it starts. Java's default `SecureRandom` reads the kernel and needs
nothing.

A JVM built with `jlink` cannot load any agent unless it includes the
`java.instrument` module, and it would not start with one named. When the
image holds such a JVM, Gregale leaves the agent out, so the app starts but
its JVMs are not reseeded and Gregale warns on each wake. Add
`--add-modules java.instrument` to the `jlink` command to keep the reseed.

Go cannot be reseeded from outside the program. Use `crypto/rand` for anything
that must be unique. To reseed generators your program owns, import
`github.com/gregale-dev/gregale-go/reseed` and register a callback with
`reseed.OnRestore`; Gregale runs it after each restore, before the instance
serves traffic.

Reseed these yourself, or avoid keeping them across a snapshot:

- Go `math/rand` and `math/rand/v2` global functions, Ruby `Random`, and PHP
  `mt_rand`. Two restores of one snapshot return the same Go values
  (measured);
- a Java `Random` object, or a `SecureRandom` you seed yourself or create as
  `SHA1PRNG`, that your code created before the snapshot, and any JVM older
  than Java 16;
- generator objects your code created before the snapshot, such as Python
  `random.Random()` or `numpy.random.default_rng()`;
- values your code generated before the snapshot, such as a secret, nonce or
  instance ID drawn once at startup: every instance restored from that snapshot
  holds the same value. Draw them per request or per use, and take the serving
  instance from the `X-Faas-Instance-Id` request header or, outside a request,
  from the file named by `FAAS_INSTANCE_IDENTITY_FILE`, which Gregale rewrites
  on every wake ([trace propagation](runtimes/trace-propagation.md#deployment-identity));
- `Math.random` inside Node worker threads;
- sidecars that run from their own root filesystem;
- Bun and Deno, which do not load the Node reseed (in Bun, `Math.random`
  returns the same sequence after every wake, measured, while
  `crypto.randomUUID` and `crypto.getRandomValues` do not repeat); Python started with `-S`,
  `-E` or `-I`, which skips the Python reseed; and any Node, Python or Java
  process started with a cleared environment. Gregale logs a warning on each
  wake when it finds such a process running, or a Go program that does not
  import the `reseed` package;
- OpenSSL copies bundled inside Python packages, such as `psycopg2-binary` and
  `cryptography` wheels: the reseed reaches only the standard library's `ssl`;
- ID libraries that keep a random pool or per-process state, other than the
  ones Gregale resets: instances restored from one snapshot can generate the
  same IDs. Gregale resets npm `uuid` (its random pool and its v1, v6 and v7
  state), `nanoid` and `bson` `ObjectId` in Node, and `bson` `ObjectId` in
  Python, on every restore.
  Copies bundled into one file by esbuild or webpack, ES modules on Node older
  than 22.15, and Go libraries are not reset: Go `rs/xid`, the MongoDB Go
  driver's `ObjectID` and the OpenTelemetry Go SDK's trace IDs repeat, and
  Gregale logs a warning on each wake of a Go app that uses them.

A restore moves the app's clock forward by the time it spent parked. gunicorn
would read that as hung workers and restart one on every wake; Gregale's
Python preload stops that, and a worker that really hangs is still restarted
after `--timeout`. Set `GREGALE_GUNICORN_FREEZE_GUARD=off` to turn this off.

Setting `GREGALE_RESTORE_RESEED=off` in the app's environment disables the
Node, Python and Java reseed. Only do that for an app that never generates tokens,
keys, nonces or identifiers.

## Support boundaries

Compose project services may use prebuilt `image:` references without a build
context. Stateless images join the deployment and dependency graph; database
and cache images remain managed-resource requirements. Scan plans display the
image declaration, and the image worker resolves tags to immutable references
before materialization. The first published TCP container target selects the
main port, and Compose commands retain the image ENTRYPOINT. Image workloads
return a deployment ID without a build ID. Source-defined operations on these
workloads currently require an atomic image admission path and are rejected.
After CI pushes an image, the [image-published trigger](image-published-deployments.md)
deploys its exact digest with durable per-workload and scope deduplication.
New project image deployments also capture their accepted Compose CMD contract;
queued images and retries retain it after app configuration changes. Historical deployments without
that record keep their existing command behavior.

### Service dependencies and healthchecks

Compose `depends_on: {backend: {condition: service_healthy}}` now holds the
dependent workload's initial release until the captured backend deployment is
live with traffic in the same environment. A failed dependency or a fixed
15-minute wait deadline fails the candidate while the previous release keeps
serving. `gregale release get` and the dashboard stage summary show the
blocker. This gates release activation; candidate processes can boot while
waiting. Declarations allow at most 100 dependency conditions per workload.
Optional healthy dependencies and healthy job targets are rejected. A healthy
gate on a Compose datastore such as `postgres` is accepted as a plain
dependency, and a `service_completed_successfully` dependency runs as the
release command of the waiting web service (or, when only workers wait, the worker) that shares its build
([multi-service apps](multi-service-apps.md#start-order-and-migrations)).

Compose `healthcheck:` overrides are also retained for prebuilt image workloads:

```yaml
services:
  api:
    image: ghcr.io/team/api:production
    healthcheck:
      test: [CMD-SHELL, 'curl -f http://localhost:$${PORT}/ready || exit 1']
      interval: 15s
      timeout: 250ms
      start_period: 20s
      start_interval: 500ms
      retries: 3
```

String tests use `CMD-SHELL`; list tests accept `CMD`, `CMD-SHELL`, or `NONE`.
`disable: true` disables an inherited image check. Omitted or zero timing/retry
values and empty tests inherit image settings. Durations preserve exact timing;
positive values must be at least 1ms. `$$` preserves a dollar for the guest
command; scanning does not read the host environment to interpolate variables.
The check runs inside the image and requires its executable or shell to exist.
Accepted overrides, including the choice to inherit, survive app edits, retries,
and rollback. JSON scan plans expose them as `image_healthcheck`.

Newly assembled image deployments require a fresh successful command check
before serving readiness, alongside the existing network or worker readiness
and public-route verification. Startup grace, retries, and command timeouts
apply within the startup deadline. A failed or missing result blocks promotion;
boot, restore, and warm-pool resume cannot reuse a previous pass. `NONE` and
absent checks retain ordinary readiness. Redeploy to add this gate to an
existing deployment. Compose dependency release gates are described above. A Compose
healthcheck on a source-built service is merged onto the built image's
HEALTHCHECK and enforced the same way.
A Dockerfile `HEALTHCHECK` on its own is enforced too:
a source build's next deployment waits for its command check to pass, and
recovers from repeated failures, like a pushed image. The check runs inside the
built image, so the tools it calls (`curl`, `wget`) must be installed there. To
keep ordinary readiness, use `HEALTHCHECK NONE`, drop the instruction, or set
`healthcheck: {disable: true}` on the Compose service. Deployments built before
this change keep their readiness until they are redeployed.

A Compose healthcheck that only fetches the service's own serving port with
`curl` or `wget` (`curl -f http://localhost:8080/actuator/health || exit 1`,
or the `CMD` list form) runs from the platform instead: it becomes the
service's HTTP readiness check on that path, with the same interval, timeout,
retries and start period, and the command check (including an inherited image
`HEALTHCHECK`) is set to `NONE`. The image then needs no `curl` or `wget`. A
check of another port, with headers, a method other than GET, or any other
shell syntax stays a command check. The plan notes each conversion.

Required primary image checks also drive runtime recovery. Each serving
instance executes fresh command attempts using the effective interval, timeout,
startup grace, and consecutive failure threshold. Repeated command failures
request scheduler-owned teardown and cold recovery, even if HTTP stays open.
The declared command replaces implicit HTTP liveness, so the image does not
need a /healthz endpoint. Explicit HTTP/gRPC liveness remains additional.
Successful checks clear the failure streak; process replacement and serving
resume start fresh monitoring. Missing or invalid transport proof requests
infrastructure recovery without consuming the app's permanent restart budget.
The existing restart circuit limits repeated confirmed failures. Failure
diagnostics use image_healthcheck_unhealthy without publishing command output.
Image health checks are not enabled for every account yet.

Automatic image promotion also checks for newer accepted releases in the same
app and environment scope. Older in-flight candidates become superseded, and
GitHub-triggered images recheck their recorded source branch before cutover.
Explicit rollback retains its existing behavior.

### Override an image's process

Prebuilt image services can also override the image's process:

```yaml
services:
  api:
    image: ghcr.io/team/api:production
    entrypoint: [tini, --]
    command: [node, server.js]
    user: "1000:1000"
    working_dir: /srv/app
    stop_signal: SIGINT
    stop_grace_period: 20s
    env_file: [.env.production]
```

`entrypoint` replaces the image ENTRYPOINT and, as in Docker, drops its CMD, so
`command` supplies the arguments; `entrypoint: []` clears the ENTRYPOINT and
needs a `command`. String entrypoints are split on spaces; anything with quotes
or shell syntax must use the list form. `user` takes a name or id with an
optional `:group`, resolved against the image's `/etc/passwd` and `/etc/group`.
`working_dir` must be an absolute path. `stop_signal` accepts the signals
guest-init delivers (SIGTERM, SIGINT, SIGQUIT, SIGHUP, SIGUSR1, SIGUSR2), and
`stop_grace_period` is capped by the plan. guest-init signals the process it
started. A source-built Node or Python app whose start command (or npm script)
is one simple command runs it with `exec`, so the app itself gets the signal; a
compound command such as `cd src && node server.js` stays under `/bin/sh`,
which does not forward it, so write `cd src && exec node server.js` if the app
drains on SIGTERM. Like commands, these overrides are
captured per deployment, so queued deployments and rollbacks keep them.
Source-built services take the same overrides:
an `entrypoint` is folded into the service's start command (the entrypoint,
then the command), and `user`, `working_dir` and the stop contract are applied
to the built image as a Dockerfile's USER, WORKDIR and STOPSIGNAL would be.

`env_file` contributes variable names only. The scan lists them as required
environment keys, exactly like `environment:`; values never leave the source,
so set them with `gregale env set` or secrets. The project plan shows, per
service, each name that will have no value in the target environment under
**Needs a value**: names already configured on the app, supplied by
`--secrets-file`, or set by Gregale itself (`PORT`, `GREGALE_*`) are left out.

### Gregale keys in a Compose file

Three more Gregale keys shape the apps a Compose file creates:

```yaml
x-gregale-slug-prefix: shop-    # new apps are shop-ui, shop-cart, ...
x-gregale-public-auth: open     # or bearer; per service too
services:
  ui:
    build: ./ui
    x-gregale-startup-deadline: 90s
```

- `x-gregale-slug-prefix` (top level) names each new app `<prefix><service>`,
  so short service names need not be unique across Gregale. Service names, and
  the `<service>.svc.gregale` addresses built from them, do not change; an app
  that already exists keeps its name. `gregale deploy --project --prefix P`
  does the same and wins over the file.
- `x-gregale-startup-deadline` (seconds or a duration, at most 120 s) is how
  long a new instance may take to become ready. Without it, a healthcheck with
  a `start_period` sets it to `start_period` plus `retries` × `interval`
  (Docker's defaults: 3 and 30 s) when that is longer than the default 30 s. A
  `lifecycle.startup_deadline_s` in `gregale.yaml` takes precedence over the
  derived value. Either is capped at the plan's maximum (Free and Hobby 30 s,
  Pro 60 s, Scale 120 s).
- `x-gregale-public-auth` (`open` or `bearer`, top level or per service) sets
  who may call a new app's public URL instead of the plan default; `bearer`
  needs Hobby or above.

The deadline and auth keys apply when an app is created; change an existing
app with `gregale app update`.

### Compose key reference

Every `x-gregale-*` key a Compose file can carry. Other Compose tools ignore
them; `gregale project export` writes them back. `gregale guide compose-keys`
prints this list in the terminal.

| Key | Where | Values | Effect |
| --- | --- | --- | --- |
| `x-gregale-access` | service | `public`, `key` | `public`: the URL needs no Gregale API key, on every production deploy ([multi-service apps](multi-service-apps.md)). |
| `x-gregale-allow-call-scopes` | service | map of caller to `methods`, `path_prefixes` | Methods and path prefixes each caller may call ([internal services](internal-services.md)). |
| `x-gregale-allow-callers` | service | list of service names | Only these services may call it; `[]` denies all ([internal services](internal-services.md)). |
| `x-gregale-app-protocol` | service | `http1`, `http2`, `grpc` | Wire protocol the service speaks ([multi-service apps](multi-service-apps.md)). |
| `x-gregale-env-import` | top level | `true` | Import plain `environment:` values on a reviewed deploy (above). |
| `x-gregale-platform-tenant-required` | service | `true`, `false` | Refuse traffic without a verified tenant ([platform tenants](platform-tenants.md)). |
| `x-gregale-preview-calls` | service | `allow`, `deny` | Whether preview apps may call this production service ([internal services](internal-services.md)). |
| `x-gregale-public-auth` | top level or service | `open`, `bearer` | Public URL auth of a new app (above). |
| `x-gregale-renamed-from` | service | previous service name | A renamed service keeps its app ([multi-service apps](multi-service-apps.md)). |
| `x-gregale-service-policy` | top level or service | `project` (default), `declared`, `account` | Which apps this service may call ([internal services](internal-services.md)). |
| `x-gregale-service-reliability` | service | map of dependency to `timeout_ms`, `max_attempts`, … | Timeout and retries for calls to a `depends_on` target ([internal services](internal-services.md)). |
| `x-gregale-service-transport` | service | `http`, `https` | Scheme of the service URLs injected into callers ([internal services](internal-services.md)). |
| `x-gregale-slug-prefix` | top level | a prefix | New apps are named `<prefix><service>` (above). |
| `x-gregale-startup-deadline` | service | seconds or a duration, ≤ 120 s | How long a new instance may take to become ready (above). |
| `x-gregale-streaming` | service | `true`, `false` | Response streaming, as `gregale app <app> --streaming-enabled`. |
| `x-gregale-wake-ahead` | service | `true`, `false` | Wake-ahead, as `gregale app wake-ahead <app> on`. |

Some settings use standard Compose keys instead of an `x-gregale-*` key:

- **RAM and CPU:** `deploy.resources.limits.memory` (or `mem_limit`) and
  `cpus`; see [Memory and replica counts](#memory-and-replica-counts). A
  service without `memory` starts with 128 MB.
- **Instances:** `deploy.replicas` (or `scale`).
- **A migration before each release:** a service the others wait for with
  `depends_on: {migrate: {condition: service_completed_successfully}}`, or
  `release:` in a `Procfile` (or `release.command` in `gregale.yaml`) in the
  service's own directory
  ([start order and migrations](multi-service-apps.md#start-order-and-migrations)).
  The dry run prints it under the service as `release:`.
- **Readiness:** `healthcheck:`; see [Service dependencies and healthchecks](#service-dependencies-and-healthchecks).

### Import environment values

A Compose file can opt in to importing the plain values of `environment:`:

```yaml
x-gregale-env-import: true
services:
  api:
    build: ./api
    environment:
      LOG_LEVEL: info                   # imported
      STRIPE_KEY: sk_test_example       # not imported: looks like a secret
      BILLING_URL: http://billing:8080  # not imported: Docker service address
```

A reviewed project apply (`gregale deploy`, the dashboard, or
`gregale deploy --repo … --project`) writes each imported value into the
service's app, in the deploy's environment, before any build starts; a GitHub
push imports only the addresses of sibling services. Values are written only where the key is still unset: a
value configured on the app, as a variable or a secret, is never replaced. The
plan lists imported names under **Imported from Compose** and gives the reason
for each value it skips: a secret-looking key or value, an address of another
Compose service or the local machine, `$` interpolation, an entry read from the
host, or an empty value. Values never appear in the plan, logs or audit events.
`env_file` values are never imported. `compose.override.yaml` is part of the
Compose model, so its values are imported too; keep local-only settings out of
an opted-in project. Without the opt-in the plan marks importable values as
"plain value in Compose" and shows the line that imports them. An env file missing from the
source (for example a git-ignored `.env`) is a warning, or silent with
`required: false`. Quoted values, including multi-line double- or
single-quoted ones, are read to their closing quote; a malformed line is
reported with its file and line number and skipped.

### Build arguments and targets

Source-built services pass `build.args` and `build.target` to their Dockerfile
build, as `docker compose build` does:

```yaml
services:
  api:
    build:
      context: ./api
      target: production
      args:
        NODE_VERSION: 22
        APP_VERSION: ${APP_VERSION:-dev}
        SENTRY_RELEASE:
```

`args` takes the map or the list form. `${VAR}` reads the source's `.env`, like
the rest of the file; `$VAR` without braces is passed literally and warns. A name
without a value (`SENTRY_RELEASE:`, or `- SENTRY_RELEASE` in the list form) also
reads `.env`; when `.env` does not set
it, the argument is left out and the Dockerfile's `ARG` default applies, with a
warning. `target` must name a stage the Dockerfile declares with `FROM … AS`;
an unknown stage fails the scan. A service whose build context has no Dockerfile
builds with Railpack, so its `args` and `target` are warned and ignored. Up to
64 arguments of at most 4 KiB each are accepted (`DockerfileBuildArgsMax`,
`DockerfileBuildArgValueMaxBytes`).

Each deployment keeps the arguments and target it was planned with, and changing
either rebuilds instead of reusing a cached image. A public build URL with the
same name as an argument wins. Build arguments end up in the image history, so
keep secrets out of them and set those with `gregale env set`. Plans show the
target and the argument names, not their values.

### Build on a Gregale runner base

A Dockerfile can build on the same runner base Gregale boots, so the app's layer
holds only what the Dockerfile adds. Declare `ARG GREGALE_RUNNER_<RUNTIME>`
before the first `FROM` and build from it:

```dockerfile
ARG GREGALE_RUNNER_NODE24
FROM ${GREGALE_RUNNER_NODE24}
WORKDIR /app
COPY . .
RUN npm ci --omit=dev
CMD ["node", "server.js"]
```

The builder fills the argument with the runner base's digest-pinned reference.
`GREGALE_RUNNER_NODE22` (Alpine), `GREGALE_RUNNER_NODE24`,
`GREGALE_RUNNER_PYTHON312` and `GREGALE_RUNNER_PYTHON313` are available. When the
image's final stage builds on that base, the base stays on the node's shared
drive. The app layer, which counts against your plan's app layer limit, then
holds only your files: an app that adds a few MB to Node fits the Free plan's
256 MB. A final stage on another image builds and deploys as any other image.

Declare one runner base per Dockerfile. A name Gregale doesn't know, such as
`GREGALE_RUNNER_NODE18`, fails the build and lists the names that work.
`GREGALE_RUNNER_*` arguments are reserved: setting one in `build.args` fails the
scan.

### Build-time secrets

Build-time secrets use `build.secrets`:

```yaml
services:
  api:
    build:
      context: ./api
      secrets: [npm_token]          # RUN --mount=type=secret,id=npm_token ...
secrets:
  npm_token:
    environment: NPM_TOKEN          # gregale env set NPM_TOKEN
```

Each entry names a top-level secret declared with `environment: NAME`; the
build mounts the secret the app receives as `NAME` at runtime, under the id the
entry gives (`{source, target}` sets the id to `target`). That is the app's own
secret in the deployment's scope, an environment reference that points `NAME`
at another secret, or a project environment secret the app inherits.
A deployment with an explicit secret selection inherits no project secrets, at
build or at runtime. `file:` and
external secrets are not uploaded and are left out with a warning. The value is
opened only inside the builder VM, mounted with BuildKit's secret mount, and
never stored in the image, its cache or Gregale's records; a build whose
secret is not set fails with its name. Builds with secrets run on a fresh
builder. At most 16 secrets per build (`DockerfileBuildSecretsMax`).

A token only the build needs can stay out of the running app, as with
Docker: set it build-only.

```sh
gregale env set NPM_TOKEN="$NPM_TOKEN" --build-only
```

Builds read a build-only secret by its name, even when the deployment selects
other secrets explicitly; the app, its companions and release tasks never
receive it. Flagging a secret the app already has takes effect when its
instances next restart (a cold wake, a deploy or `--restart`); the command
says which keys that affects. `gregale env list` shows the class.

### Inline Dockerfiles

`build.dockerfile_inline` writes the Dockerfile in the Compose file instead of
the source:

```yaml
services:
  api:
    build:
      context: ./api
      dockerfile_inline: |
        FROM node:22-alpine
        WORKDIR /app
        COPY . .
        RUN npm ci --omit=dev
        CMD ["node", "server.js"]
```

The service builds with this Dockerfile and the context's files, as with
`docker compose build`, even when the context holds a `package.json` or its
own Dockerfile. Compose interpolates the text, so write `$$` for a `$` the
Dockerfile itself reads (`RUN echo $$HOME`). Setting both `build.dockerfile`
and `build.dockerfile_inline` is refused. The text gets the same checks as a
Dockerfile in the source: a datastore base image or a `VOLUME` is refused,
and private base images pull with the app's registry credential. Changing it
rebuilds. At most 64 KiB (`DockerfileInlineMaxBytes`).

### SSH keys at build time

`build.ssh` lets a Dockerfile clone private repositories over SSH:

```yaml
services:
  api:
    build:
      context: .
      ssh: [default]                # RUN --mount=type=ssh git clone git@github.com:acme/lib.git
```

```dockerfile
RUN mkdir -p -m 0700 ~/.ssh && ssh-keyscan github.com >> ~/.ssh/known_hosts
RUN --mount=type=ssh git clone git@github.com:acme/lib.git /src/lib
```

Docker forwards your local SSH agent; Gregale builds remotely, so each id
reads a private key from an app secret instead: `default` reads
`BUILD_SSH_KEY`, any other id reads `BUILD_SSH_KEY_<ID>` (upper-cased, other
characters as `_`), so `ssh: [github]` reads `BUILD_SSH_KEY_GITHUB`. Store the
whole key file, for example
`gregale env set BUILD_SSH_KEY="$(cat ~/.ssh/deploy_key)"`; a read-only
deploy key is best. Keys protected by a passphrase are refused. A local path
(`github=~/.ssh/id_ed25519`) is not uploaded and is reported with the secret to
set. The Dockerfile checks host keys itself, as with Docker (the
`ssh-keyscan` line above, or a committed `known_hosts`). Keys are opened only
inside the builder VM, kept in its memory, and forwarded through BuildKit's
SSH mount, so they never reach the image, its cache or Gregale's records.
Like build secrets, the key is an ordinary app secret, so the running app
also has it in its environment unless you set it with `--build-only`.
Builds with SSH keys run on a fresh builder. At most 8 keys per build
(`DockerfileBuildSSHMax`).

### Other build options

Dockerfile builds also apply these `build:` keys, as `docker compose build`
does:

```yaml
services:
  api:
    build:
      context: .
      cache_from: [ghcr.io/acme/api:buildcache]   # or type=registry,ref=ghcr.io/acme/api:buildcache
      network: none                               # RUN steps get no network
      extra_hosts: ["git.corp.example:203.0.113.20"]
      shm_size: 256m
      ulimits:
        nofile: {soft: 65536, hard: 65536}
        memlock: -1
      labels:
        org.opencontainers.image.source: https://github.com/acme/api
```

| Key | Applied as | Notes |
|---|---|---|
| `cache_from` | BuildKit imports cache from each registry image | Pulled with the app's registry credential, like `FROM` images. A missing cache image is skipped. Gregale's own per-app build cache still applies. Other cache types (`type=local`, `type=gha`) are left out with a warning. At most 8 (`DockerfileBuildCacheFromMax`). |
| `network` | `none` cuts the RUN steps off the network | `default` is the normal build network. `host` and named networks are left out with a warning. |
| `extra_hosts` | Lines in the RUN steps' `/etc/hosts` | Same forms and limits as the service key. Egress rules are unchanged. |
| `shm_size` | Size of the RUN steps' `/dev/shm` | At most 1024 MB (`DockerfileBuildShmSizeMaxMB`), since it is memory inside the 2048 MB build VM. |
| `ulimits` | Resource limits of the RUN steps | Docker's names (`nofile`, `nproc`, `memlock`, …); a number or `{soft, hard}`; `-1` is unlimited. |
| `labels` | Labels on the built image | Mapping or `key=value` list; at most 64 (`DockerfileBuildLabelsMax`). |

`cache_to` is left out with a warning: Gregale keeps its own build cache, and
builds do not push to your registry.

### Named build contexts

`build.additional_contexts` gives a Dockerfile build more named contexts,
which `FROM <name>` and `COPY --from=<name>` read, as `docker compose build`
does:

```yaml
services:
  web:
    build:
      context: ./web
      additional_contexts:
        shared: ../libs/shared                          # a directory of the source
        base: docker-image://ghcr.io/acme/base:1.4      # a registry image
        docs: https://github.com/acme/docs.git#v2:site  # an HTTPS Git repository or tarball
```

The list form (`- shared=../libs/shared`) works too.

| Source | Applied as | Notes |
|---|---|---|
| A directory | Staged with the service's build context | Relative to the build context. It must be inside the uploaded project or the connected repository; a path outside it is left out with a warning. Together with the build context it must fit the plan's source upload limit (100 MB, 250 MB on Pro and Scale). |
| `docker-image://<image>` | BuildKit pulls the image | Pulled with the app's registry credential, like `FROM` images. |
| `https://…` | BuildKit fetches the Git repository or tarball | Public sources only: a URL with credentials is left out with a warning, and `git@` (SSH) URLs are not supported. Pin a tag or commit (`#v2`), since an unchanged source does not refetch a moved branch. |
| `service:<name>` | The image that service runs | For a service with `image:`, the build pulls that image, as with `docker-image://`. For a service built from source, its build runs first and this build reads the image it produced (see below). A name that is not an active service of the project, the service itself, or two services naming each other refuses the plan. |

At most 8 contexts per build (`DockerfileBuildContextsMax`). Names are
lowercase image names, such as `shared` or `alpine:3.20`.

A shared base image built in the same project works as under
`docker compose build`:

```yaml
services:
  base:
    build: ./base
  api:
    build:
      context: ./api
      additional_contexts:
        base: service:base   # FROM base in api/Dockerfile
```

The deploy queues `base` first. `api`'s build waits, without holding a
builder, until `base` has built, then reads that exact image. Gregale keeps
the image of a service another build reads (at most 4 GB,
`DockerfileBuildServiceImageMaxBytes`), so the first deploy after you add
`service:base` rebuilds `base` once. When `base` is unchanged, `api` reads the
image of `base`'s live deployment in that environment. If `base` fails to
build, `api` fails with its name and does not build. Waits end after 30
minutes.

`base` above never runs. Gregale builds it, keeps its image and ends its
deployment as `built`, with no VM, snapshot, URL or billed time, when
another build reads it and either it sets `deploy.replicas: 0` (or
`scale: 0`) or it has no `ports`, `expose`, `command` or `healthcheck`, no
schedule, and no service `depends_on` it. A service that does any of those
deploys and runs as well. When `base` is unchanged, `api` reads the image of
its newest `built` deployment. An hour after a newer deployment of `base`
replaces one, and once no unfinished build reads it, Gregale deletes the older
image.

### Hostname and extra hosts

`hostname` names the service's guest, and each `extra_hosts` entry becomes a
line in its `/etc/hosts`, as under Docker:

```yaml
services:
  api:
    image: ghcr.io/acme/api:1
    hostname: api-1
    extra_hosts:
      - "billing.partner.example:203.0.113.10"   # or billing.partner.example=203.0.113.10
      - "ldap.corp:2001:db8::5"
```

The hostname resolves to the guest's own address. List and mapping forms
are accepted, and an entry may name several addresses. `host-gateway` (often
`host.docker.internal:host-gateway`) is left out with a warning: a service has
no host machine to reach, so call other services through `depends_on`. The
names only resolve; the address must still be one the service may reach,
and private and link-local ranges stay blocked for egress. Snapshots carry
both, and changing either deploys the service again. At most 64 entries
(`ExtraHostsMax`); a hostname is at most 64 characters.

### Process limits (ulimits)

A service's `ulimits` are set on its app process before it starts, as under
Docker:

```yaml
services:
  search:
    image: docker.elastic.co/elasticsearch/elasticsearch:8.15.0
    ulimits:
      memlock: -1                       # soft and hard; -1 is unlimited
      nofile: {soft: 65536, hard: 65536}
```

Names are Docker's (`memlock`, `nofile`, `nproc`, `stack`, `core`, …); a
number sets soft and hard, `{soft, hard}` sets each, and `-1` is unlimited.
Without `ulimits`, an app already gets 65,536 open files (1,048,576 hard).
`nofile` can be at most 1,048,576 and never unlimited, which the kernel
refuses. A value that cannot be applied is reported as a warning and left out.
The limits apply to the service's main process and what it starts, not to
sidecars, jobs or `gregale app exec` sessions.

### Secret files at runtime

A service's own `secrets` become files in `/run/secrets`:

```yaml
services:
  db-client:
    image: example/app:1
    environment:
      DB_PASSWORD_FILE: /run/secrets/db_password
    secrets:
      - db_password                 # /run/secrets/db_password, mode 0444
      - source: api_key
        target: api.key             # /run/secrets/api.key
        mode: 0400
secrets:
  db_password:
    environment: DB_PASSWORD        # gregale env set DB_PASSWORD
  api_key:
    environment: API_KEY
```

Each entry names a top-level secret declared with `environment: NAME`; the file
holds the secret the app receives as `NAME`, which is also in its environment.
`target` is a file name in `/run/secrets` (an absolute path there is the same);
a target elsewhere, a `file:` or external source is left out with a warning,
and an undeclared name fails the scan. `mode` defaults to `0444`; the file is
owned by the user the service runs as, and `uid`/`gid` are ignored. The files
live in a memory-backed `/run/secrets` written before the service starts. An
image that opts into live secret reload gets them rewritten with each new
value; otherwise they change on the next start. A secret that is not set has
no file. Only the service's main process gets the files, not sidecars, jobs or
app tasks. At most 16 files per service (`SecretFilesMax`).

### Config files

A service's `configs` are written into its filesystem at deploy time:

```yaml
services:
  proxy:
    image: nginx:1.27
    configs:
      - source: nginx_conf
        target: /etc/nginx/conf.d/default.conf
      - motd                        # /motd, mode 0444
configs:
  nginx_conf:
    file: ./nginx/default.conf      # a file in the deployed source
  motd:
    content: |
      hello
```

Each entry names a top-level config declared with `file:` (a path in the
uploaded source, relative to the Compose file that declares it) or `content:`;
both take `${VAR}` values like the rest of the file, and configs declared in
an included file work too. `target` is an absolute path and defaults to
`/<source>`; it replaces a file the image has there. A target under `/proc`,
`/sys`, `/dev`, `/tmp`, `/run/secrets`, `/run/faas` or `/etc/faas` is left out
with a warning, and one that is a directory in the image fails the build.
`mode` defaults to `0444`; the files are owned by root and `uid`/`gid` are
ignored, so give a service that does not run as root a mode it can read. `environment:` and
`external:` configs, and a `file:` outside the source or missing from it, are
left out with a warning. The files are part of the app's image, so changing
one deploys a new version, and they are not secret: use `secrets` for
credentials. At most 32 configs per service (`ConfigFilesMax`), 64 KiB each
(`ConfigFileMaxBytes`) and 256 KiB together (`ConfigFilesTotalMaxBytes`).

### Memory and replica counts

A service's size and count set its app's settings:

```yaml
services:
  api:
    image: example/api:1
    deploy:
      replicas: 3                   # max_concurrency 3 (instances still park when idle)
      resources:
        limits:
          memory: 512M              # ram_mb 512
          cpus: "0.5"               # cpu_millicores 500
```

`memory` (or `mem_limit`) takes bytes or a `k`, `m`, `g` suffix in powers of
1024 and is rounded up to whole MiB; more than the plan's RAM per app fails the
plan. `cpus` (or the service-level `cpus`) is rounded up to an app CPU share,
0.25, 0.5 or 1, with a warning; more than 1 is lowered to 1. `replicas` (or
`scale`) caps a request-mode app's instances and fixes a worker's or service's
replica count, within the plan's cap for that mode; it does not apply to jobs,
and `replicas: 0` is ignored with a warning. Declared values are written on
every apply and replace values set with `gregale app <slug> --ram` and the like; settings the
file does not declare keep the app's. Reservations and the other `deploy` keys
are warned.

A new service whose file declares no memory starts with 128 MB
(`ProjectWorkloadDefaultRAMMB`), not the default a standalone app gets (the
plan's RAM, at most 512 MB). The
project plan marks such services `memory=128MB (default)` and lists them under
"Starts with the default 128 MB". Node and Python services often need more, so
declare `memory`, or raise it with `gregale app <slug> --ram` after the deploy.

### extends, include and profiles

`extends` and top-level `include` are resolved as Compose resolves them:

```yaml
include:
  - services/api/compose.yaml        # build: . there builds services/api
services:
  worker:
    extends: {file: common/base.yaml, service: node}
    command: [node, worker.js]
```

A service is merged onto its base with the override-file rules: mappings merge,
`ports`, `env_file`, `profiles`, `depends_on` and `environment` append, and
other values are replaced. Build contexts and `env_file` paths in another
directory stay relative to their own file. Included services join the project;
a service defined in two files, an unknown base, a cycle or a missing file fails
the scan, as in Compose. Remote includes are not loaded and warn. An included
file is interpolated with its own values: the
including project's, overlaid by the files its `env_file` option names (from
the including file's directory; a missing one fails the scan), or else by the
`.env` beside the included file. `COMPOSE_PROFILES` is read from the root `.env`
only. An include's `project_directory` is not applied and warns; paths resolve
from the included file's directory. At most 32 files are linked in one scan.

A service with `profiles:` is deployed only when one of its profiles is active.
Activate profiles with `COMPOSE_PROFILES` in the source's `.env`, as Compose
reads it there: comma-separated names, or `*` for every profile. Other services
are skipped with a warning naming their profiles.

### Keys Gregale reports instead of applying

The scan reports every other Compose key instead of dropping it silently:

| Keys | Result |
|---|---|
| `build` (`context`, `dockerfile`, `dockerfile_inline`, `args`, `target`, `secrets`, `ssh`, `cache_from`, `network`, `extra_hosts`, `shm_size`, `ulimits`, `labels`, `additional_contexts`), `command`, `cpus`, `depends_on`, `deploy` (`replicas`, `resources.limits.memory`, `resources.limits.cpus`), `entrypoint`, `expose`, `extra_hosts`, `healthcheck`, `hostname`, `image`, `mem_limit`, `ports`, `profiles`, `scale`, `secrets` (`environment:` sources), `configs` (`file:` and `content:` sources), `stop_grace_period`, `stop_signal`, `ulimits`, `user`, `working_dir`, `x-gregale-*` | Applied. |
| `environment`, `env_file` | Names applied: the plan lists each one without a value under **Needs a value**. Plain `environment:` values are imported only with `x-gregale-env-import: true`, on a reviewed deploy; `env_file` values are never imported. See above. |
| `container_name`, `init`, `stdin_open`, `tty`, `platform: linux/amd64`, `x-*` extensions | Ignored without a warning; they have no effect on a microVM service. |
| `volumes`, `tmpfs` | Warning: no persistent volumes or bind mounts; each start gets a fresh filesystem. |
| Other `deploy` keys (`restart_policy`, `placement`, `update_config`, `resources.reservations`, …), `cpu_shares`, `cpu_quota`, `cpuset`, `mem_reservation`, `memswap_limit` | Warning, with the reason for each. |
| `restart` | Warning: the platform starts, parks and restarts services. |
| `networks`, `network_mode`, `links`, `external_links` | Warning: services reach each other through `depends_on` service bindings. |
| `cap_add`, `privileged`, `devices`, `security_opt`, `sysctls` and other kernel controls | Warning: each service runs in its own microVM. |
| `dns`, `dns_search`, `domainname`, `mac_address` and other guest networking keys | Warning: guest networking is managed by the platform. |
| `extra_hosts: name:host-gateway` | Warning: left out; a service has no host machine to reach. |
| `labels`, `logging`, `pull_policy`, any other `platform` | Warning. |
| `build.cache_to` | Warning: Gregale keeps its own build cache. |
| Other `build.*` keys | Warning: the builder uses only the `build` keys listed as applied above. |
| Any other service key | Warning: not supported. |

Managed database and cache services (for example `postgres`) do not report
their keys: the managed resource replaces the container.

| Concern | Current contract | Qualification boundary |
|---|---|---|
| Image platform | Linux/amd64; compatible child selected from an OCI or Docker index. A lone child without a platform annotation is selected and its config's platform checked. | Other architectures and operating systems are rejected. |
| Process | Image ENTRYPOINT + CMD, environment, working directory, and user. As under Docker, a registry image without `USER` runs as root, and a numeric UID absent from the image's passwd runs with GID 0. An app Gregale builds from a Dockerfile or from source without `USER` runs as `app` (uid 1000). Root-owned image files stay root-owned in the guest. | Metadata inspection cannot prove executables or users exist in the layers. Numeric or named `USER user:group` is preserved; explicit missing identities fail launch. Supplementary memberships are not imported. Redeploy older deployments to pick up root ownership. |
| Main listener | Explicit deployment port, otherwise one exposed TCP port, otherwise 8080. Port 80 is supported: when a workload in the VM declares it, the in-guest metadata endpoint moves from `169.254.169.254:80` to `169.254.169.254:8775`. | Multiple TCP declarations do not select the main port. Bind to `0.0.0.0`. Read the metadata URLs from `FAAS_EVENT_PUBLISH_ENDPOINT`, `FAAS_METADATA_ENV_ENDPOINT` and `FAAS_SECRETS_RELOAD_ACK_ENDPOINT` instead of hardcoding the address. |
| Additional listeners | Declared TCP listeners use `<slug>--port-<name>.<apps-domain>` selectors through the gateway | These are HTTP gateway selectors. Raw TCP uses separately configured app-owned listeners; UDP uses the separate opt-in listener service below. |
| Raw TCP ingress | Opt-in public edge binds stable app-owned TCP listener ports and forwards bytes to the app; optional per-listener TLS termination | Not enabled for every account yet. TLS defaults to passthrough; termination requires a verified app-owned hostname. |
| Private TCP between services | Same-account services dial `<name>.svc.gregale:<port>`, or the bare Compose name (`orders:8080`, which the guest resolver searches under `svc.gregale`), on any declared TCP listener or the serving port; compose `expose:` declares internal-only listeners | Not enabled for every account yet; until it is, service names answer HTTP only. Internal listeners never get public selectors or raw TCP listeners. Ports 10080, 10081 and 443 stay on the HTTP mesh. See [networking](networking.md#private-tcp-between-services). |
| Raw UDP ingress | Opt-in public edge reserves app-owned UDP endpoints and forwards framed datagrams to the app | Not enabled for every account yet; requires IPv4 source CIDRs. |
| Host ports | Durable per-node TCP/UDP lease allocation | A lease does not bind a socket or enable direct ingress. |
| Readiness | TCP by default for direct images; explicit health path selects HTTP | Image HEALTHCHECK metadata is separate from verifying public-route readiness. |
| Image healthchecks | CMD/CMD-SHELL polling with image identity, environment, working directory, and exact nanosecond timing; StartInterval is retained | CMD-SHELL requires the image to contain its shell. Not enabled for every account yet. |
| Filesystem | Compatible shared-base layering or full-rootfs fallback; ephemeral writable state | VOLUME does not provision persistent storage; no host mounts or Docker socket. |
| Lifecycle | Request, service, worker, and job modes with validated restart policies | Free is request-only; quotas and availability remain plan-controlled. |
| Companions | Separate image roots and resource controls, shared guest kernel and loopback | Use separate deployments for mutually untrusted workloads. |
| Snapshot restore | Restorable cache with cold-boot fallback; optional lifecycle callbacks | External connections and durable state require application recovery handling. |

Availability is defined by the [capability matrix](capabilities.md), not by this
compatibility table. In particular, container deployment is generally
available while companions and worker pools are preview.

## Image preflight

During self-contained full-rootfs assembly, Gregale checks the effective startup
command after applying all image layers and deployment command overrides. An
explicit command path must resolve to a regular file with an execute bit;
relative paths resolve from the image working directory. Shell-form startup
commands therefore require their selected shell (usually `/bin/sh`) in the
image. Missing commands, invalid symlinks, directories, and non-executable files
fail the deployment with `image_manifest_invalid` before ext4 publication or VM
boot. The failure identifies the command without exposing arguments or
environment values.

For bare commands, assembly uses the image/deployment `PATH` plus the current
scoped app environment, with the same absolute-directory lookup as guest-init.
A sealed `PATH` or unavailable runtime environment defers that lookup to the
guest. Assembly never decrypts secrets or copies runtime `PATH` into the image.
Later environment changes remain subject to guest launch validation.
Commands under guest-provided mounts (`/dev`, `/proc`, `/sys`, `/tmp`, and
companion roots), including image symlinks to those paths, also defer to launch
because their contents are supplied or replaced at boot.

This check does not run image code or prove ELF/script interpreter compatibility,
user permissions, healthcheck execution, shell command contents, or readiness.
It applies to the complete full-rootfs main image; the shared-base upper-layer
path cannot prove whether a command exists in its base and retains its guest
validation. The metadata-only doctor command below retains its fast path.

`gregale deploy check --image REF --json` reports `image.serving_port` as inferred
from image metadata before deployment overrides. Human output shows the same
port. A listener finding warns when multiple TCP ports leave the default
ambiguous or when only UDP ports are declared. `--strict` makes those warnings
fail the preflight; normal mode reports them without rejecting the image.
An image exceeding the workload listener cap fails runtime-contract validation.
Declared volume paths appear in `image.volume_paths` and human output, with an
explicit warning that they remain ephemeral and do not provision durable storage.
UDP-only images receive guidance for configuring app-owned UDP endpoints and
source CIDRs; a declaration alone does not enable ingress or
provide the main HTTP readiness listener.

Preflight does not download layers, execute image commands, prove that the
server binds its port, or validate account policy. A successful metadata check
does not prove the image runs.
