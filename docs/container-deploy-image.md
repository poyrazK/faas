# Deploy a Docker image

Gregale runs an existing container image without rewriting it as a function.
The image needs to be Linux/amd64, stateless, and start an HTTP server on
`0.0.0.0:$PORT`. You can deploy it from a registry, or straight from your
machine without pushing it anywhere.

## From a registry

Check the image first, then deploy it:

```sh
gregale deploy check --image registry.example.com/team/api@sha256:<digest>
gregale deploy --image registry.example.com/team/api@sha256:<digest>
```

Pinning a digest (`@sha256:…`) deploys exactly the image you checked. A
multi-platform tag resolves to its Linux/amd64 image; an image without an
amd64 variant is refused.

### Private registries

If you are already signed in with `docker login`, pass your Docker config:

```sh
gregale deploy --image ghcr.io/acme/api:1.2 --docker-config ~/.docker
```

`--docker-config` works with `deploy --image`, `deploy check` and `doctor`.
To store a credential on the app instead, see
[registry credentials](registry-credentials.md).

## From your machine, without a registry

```sh
gregale deploy --local-image team/api:dev        # runs docker image save
gregale deploy --image-archive api.tar           # from docker save -o api.tar team/api:dev
```

The CLI converts the saved image into a single-image Linux/amd64 OCI archive
and uploads it. Nothing is built: the image deploys exactly as saved.

- **Size:** the archive may be as large as your plan's app layer: 256 MB on
  Free, 512 MB on Hobby, 1 GB on Pro and 2 GB on Scale. Larger images fail
  with `source_too_large`.
- **Redeploys** upload only the layers the previous local image did not
  have, so changing the top layer of a large image sends just that layer. The
  CLI prints how many layers it reused.
- **Podman:** set `GREGALE_DOCKER=podman` to save with another
  Docker-compatible client.
- **Not accepted:** apps that require signed images, and function apps, take
  registry images only.

Pushing to a registry is still faster for large images and the better choice
in CI. Local image deploys are being released gradually; an account without
them gets "Local image deploys unavailable" and can deploy through a registry.

## A Compose project from your machine

```sh
gregale deploy --local-images                    # in the directory with compose.yaml
gregale deploy --local-images --only api,web     # some of the services
```

The CLI runs `docker compose build` for each selected service with `build:`.
It also uploads each `image:` service whose tag exists only on your machine.
Registry images are pulled by Gregale, and datastores such as Postgres stay
managed services.

The CLI plans the project first and uploads nothing unless every local image
is accepted. One deploy uploads at most 32 services this way, and each image
counts against your plan's app layer limit. Running the deploy again after
rebuilding an image deploys the new image, even when the Compose file did not
change. `--local-images` cannot be combined with the other image or source
flags.

With Docker's containerd image store, images you build also get a digest, so
an `image:` tag looks pulled and Gregale tries to pull it from its registry.
Give such a service `build:` instead.

### Release every service together

The atomic release flags (`--atomic`, `--safe`, `--verify`, `--migrate`) work
with `--local-images`. Each uploaded image is staged with the rest of the
project and cut over together, and a `--migrate` release command runs in the
uploaded image:

```sh
gregale deploy --local-images --dry-run          # the plan, nothing built
gregale deploy --local-images --atomic --verify  # one coordinated release
```

See [project releases](project-releases.md#release-compose-images-and-source-together).

## What Gregale takes from the image

The image's entrypoint, command, environment, working directory, user, health
check, stop signal and exposed ports carry over. A deployment can override the
start command, port and readiness settings. An explicit port wins; otherwise
a single exposed TCP port is the default, and 8080 after that.

Go, Rust, Java, .NET, Node, Python, nginx and custom binaries all run this
way. Images that do not share a Gregale-optimized base deploy as a
self-contained root filesystem. Paid plans turn that on automatically; Free
plans need an explicit opt-in.

## Related

- [Check that an image boots before deploying](container-boot-check.md)
- [How a container runs on Gregale](container-runtime.md)
- [Fix a container that runs in Docker but not on Gregale](container-troubleshooting.md)
- [Container compatibility](container-compatibility.md)
