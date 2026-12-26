# Container compatibility

Gregale's container contract is:

> A stateless Linux/amd64 OCI image that starts an HTTP server on
> `0.0.0.0:$PORT` can be deployed without rewriting it as a function.

Deploy an existing image directly:

```sh
gregale deploy check --image registry.example.com/team/api@sha256:<digest>
gregale deploy --image registry.example.com/team/api@sha256:<digest>
```

Add `--docker-config ~/.docker` for a private registry you are signed in to
([registry credentials](registry-credentials.md)). An image that exists only
on your machine deploys without a registry with
`gregale deploy --local-image` or `--image-archive`. See
[Deploy a Docker image](container-deploy-image.md).

### Compose projects from local images

`gregale deploy --local-images` builds a Compose project's images with your
local Docker and uploads them, and the atomic release flags (`--atomic`,
`--verify`, `--migrate`) work with it. Add `--boot` to check every image on
your machine first. See
[a Compose project from your machine](container-deploy-image.md#a-compose-project-from-your-machine).

## Guides

- [Deploy a Docker image](container-deploy-image.md)
- [Check that an image boots before deploying](container-boot-check.md)
- [How a container runs on Gregale](container-runtime.md)
- [Random numbers and unique IDs after a snapshot restore](container-randomness.md)
- [Docker health checks on Gregale](container-healthchecks.md)
- [Build options in a Compose file](compose-build-options.md)
- [Process, files and limits for a Compose service](compose-runtime-settings.md)
- [Which Docker Compose keys Gregale supports](compose-keys.md)
- [Fix a container that runs in Docker but not on Gregale](container-troubleshooting.md)

Deploying a Compose project or monorepo, and calls between its services, are
covered under [multi-service apps](multi-service-apps.md#guides).

## Boot the image locally before deploying

`doctor` and `deploy check` read image metadata only. Add `--boot` to also run
the image with your local Docker, the way Gregale starts it, and catch a
crash, a listener on the wrong address or port, an out-of-memory kill or a
failing health check before you deploy:

```sh
gregale doctor --image ghcr.io/acme/api:1.2 --boot
gregale deploy check --image ghcr.io/acme/api:1.2 --boot --env-file .env
```

See [Check that an image boots before deploying](container-boot-check.md)
for health paths, workers and jobs, gRPC, memory and local-only images.

### Boot a Compose project locally

In a directory with a Compose file, `gregale doctor --boot` builds and runs
every service Gregale would deploy, with throwaway datastores on a private
network. See
[boot a whole Compose project](container-boot-check.md#boot-a-whole-compose-project).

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

The process starts in the environment a container runtime provides, with a
few differences from Docker: an app Gregale builds runs as `app` (uid 1000)
when its Dockerfile has no `USER`, `/tmp` and `/dev/shm` are in memory, and
the hostname is `gregale` unless Compose sets one. See
[How a container runs on Gregale](container-runtime.md) for the full
comparison.

## Randomness after a snapshot restore

A scaled-to-zero app wakes from a snapshot of its running process, so random
generators it held in memory come back too. The kernel is reseeded on every
wake, and Gregale reseeds Node, Python and Java 16+ processes before a woken
instance serves traffic; Go programs use `crypto/rand` or the `reseed`
package. See
[Random numbers and unique IDs after a snapshot restore](container-randomness.md)
for what is covered and what you need to handle.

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

Compose `depends_on: {backend: {condition: service_healthy}}` holds the
dependent service's release until the backend's deployment is live, and a
`service_completed_successfully` dependency runs as a release command
([start order and migrations](compose-migrations.md)). Compose `healthcheck:`
and Dockerfile `HEALTHCHECK` gate new deployments and replace instances that
keep failing; a check that only curls the service's own port becomes HTTP
readiness. Image health checks are not enabled for every account yet. See
[Docker health checks on Gregale](container-healthchecks.md).

Automatic image promotion also checks for newer accepted releases in the same
app and environment scope. Older in-flight candidates become superseded, and
GitHub-triggered images recheck their recorded source branch before cutover.
Explicit rollback retains its existing behavior.

### Override an image's process

Compose `entrypoint`, `command`, `user`, `working_dir`, `stop_signal` and
`stop_grace_period` override the image's process, for prebuilt and
source-built services, and are captured per deployment. `env_file`
contributes variable names only. See
[override the image's process](compose-runtime-settings.md#override-the-images-process).

### Gregale keys in a Compose file

`x-gregale-slug-prefix` names new apps, `x-gregale-startup-deadline` sets how
long a new instance may take to become ready, and `x-gregale-public-auth`
sets a new app's public URL auth. See the
[Gregale keys](compose-keys.md#gregale-keys) table.

### Compose key reference

Every `x-gregale-*` key, and the standard Compose keys Gregale reads for RAM,
CPU, instances, migrations and readiness, are listed in
[Which Docker Compose keys Gregale supports](compose-keys.md).
`gregale guide compose-keys` prints the list in the terminal.

### Import environment values

With `x-gregale-env-import: true` at the top of the file, a reviewed deploy
imports the plain values of `environment:` where the app has no value yet.
Secret-looking values, `$` interpolation and `env_file` values are never
imported. See
[import plain values from Compose](compose-environment-variables.md#import-plain-values-from-compose).

### Build arguments and targets

Source-built services pass `build.args` and `build.target` to their
Dockerfile build, as `docker compose build` does. See
[build arguments and targets](compose-build-options.md#build-arguments-and-targets).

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

`build.secrets` mounts app secrets into `RUN --mount=type=secret` steps. The
value is opened only inside the builder VM and never stored in the image. See
[build-time secrets](compose-build-options.md#build-time-secrets).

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

`build.dockerfile_inline` writes the Dockerfile in the Compose file. See
[a Dockerfile inside the Compose file](compose-build-options.md#a-dockerfile-inside-the-compose-file).

### SSH keys at build time

`build.ssh` lets a Dockerfile clone private repositories over SSH, with each
key read from an app secret such as `BUILD_SSH_KEY`. Set the key with
`--build-only` to keep it out of the running app. See
[SSH keys for private repositories](compose-build-options.md#ssh-keys-for-private-repositories).

### Other build options

Dockerfile builds also apply `cache_from`, `network`, `extra_hosts`,
`shm_size`, `ulimits` and `labels` under `build:`. See
[cache, network and other build keys](compose-build-options.md#cache-network-and-other-build-keys).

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
line in its `/etc/hosts`. See
[hostname and extra hosts](compose-runtime-settings.md#hostname-and-extra-hosts).

### Process limits (ulimits)

A service's `ulimits` are set on its app process before it starts. See
[process limits](compose-runtime-settings.md#process-limits-ulimits).

### Secret files at runtime

A service's own `secrets` become files in `/run/secrets`. See
[secrets as files](compose-runtime-settings.md#secrets-as-files).

### Config files

A service's `configs` are written into its filesystem at deploy time. See
[config files](compose-runtime-settings.md#config-files).

### Memory and replica counts

`deploy.resources.limits.memory`, `cpus` and `deploy.replicas` set an app's
RAM, CPU share and instance count on every deploy. A new service without
`memory` starts with 128 MB. See
[memory, CPU and instances](compose-runtime-settings.md#memory-cpu-and-instances).

### extends, include and profiles

`extends`, top-level `include` and `profiles:` resolve as Compose resolves
them. See [extends and include](compose-keys.md#extends-and-include) and
[profiles](compose-keys.md#profiles).

### Keys Gregale reports instead of applying

The scan applies the keys that make sense for a microVM service and reports
every other key in the plan instead of dropping it silently. See
[Which Docker Compose keys Gregale supports](compose-keys.md#applied-ignored-and-warned)
for the full table.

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
available while worker pools are beta and companions are preview.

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
