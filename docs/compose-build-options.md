# Build options in a Compose file

Services with `build:` are built by Gregale in an isolated builder VM, with
the same `build:` keys `docker compose build` reads. Secrets and SSH keys
come from app secrets instead of your machine, and never end up in the image.

## Build arguments and targets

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

- `args` takes the map or the list form. `${VAR}` reads the source's `.env`;
  `$VAR` without braces is passed literally, with a warning.
- A name without a value (`SENTRY_RELEASE:`) also reads `.env`. When `.env`
  does not set it, the argument is left out and the Dockerfile's `ARG`
  default applies, with a warning.
- `target` must name a stage declared with `FROM … AS`; an unknown stage
  fails the scan.
- A context with no Dockerfile builds with Railpack, which ignores `args` and
  `target` with a warning.
- Up to 64 arguments, each at most 4 KiB.

Each deployment keeps the arguments and target it was planned with, and
changing either rebuilds rather than reusing a cached image. Build arguments
end up in the image history, so keep secrets out of them. Plans show the
target and the argument names, not their values.

## Build-time secrets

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

Each entry names a top-level secret declared with `environment: NAME`. The
build mounts the secret the app receives as `NAME`, under the id the entry
gives; `{source, target}` sets the id to `target`.

- The value is opened only inside the builder VM, mounted with BuildKit's
  secret mount, and never stored in the image, its cache or Gregale's
  records.
- A build whose secret is not set fails and names it.
- `file:` and external secrets are not uploaded; they are left out with a
  warning.
- A deployment with an explicit secret selection inherits no project secrets,
  at build or at run time.
- Builds with secrets run on a fresh builder. At most 16 per build.

## SSH keys for private repositories

```yaml
services:
  api:
    build:
      context: .
      ssh: [default]
```

```dockerfile
RUN mkdir -p -m 0700 ~/.ssh && ssh-keyscan github.com >> ~/.ssh/known_hosts
RUN --mount=type=ssh git clone git@github.com:acme/lib.git /src/lib
```

Docker forwards your local SSH agent. Gregale builds remotely, so each id
reads a private key from an app secret instead:

| Compose | Secret |
|---|---|
| `ssh: [default]` | `BUILD_SSH_KEY` |
| `ssh: [github]` | `BUILD_SSH_KEY_GITHUB` |

Store the whole key file, ideally a read-only deploy key:

```sh
gregale env set BUILD_SSH_KEY="$(cat ~/.ssh/deploy_key)"
```

Keys with a passphrase are refused. A local path such as
`github=~/.ssh/id_ed25519` is not uploaded; the plan names the secret to set
instead. The Dockerfile checks host keys itself, as with Docker. Keys stay in
the builder VM's memory and never reach the image, its cache or Gregale's
records. The key is an ordinary app secret, so the running app also has it in
its environment. At most 8 keys per build.

## A Dockerfile inside the Compose file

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

The service builds with this Dockerfile and the context's files, even when
the context has its own Dockerfile or a `package.json`. Compose fills in
variables in the text, so write `$$` for a `$` the Dockerfile reads itself
(`RUN echo $$HOME`). Setting both `dockerfile` and `dockerfile_inline` is
refused. The text gets the same checks as a Dockerfile in the source, and
changing it rebuilds. At most 64 KiB.

## Cache, network and other build keys

```yaml
services:
  api:
    build:
      context: .
      cache_from: [ghcr.io/acme/api:buildcache]
      network: none
      extra_hosts: ["git.corp.example:203.0.113.20"]
      shm_size: 256m
      ulimits:
        nofile: {soft: 65536, hard: 65536}
      labels:
        org.opencontainers.image.source: https://github.com/acme/api
```

| Key | Effect | Notes |
|---|---|---|
| `cache_from` | BuildKit imports cache from each registry image | Pulled with the app's registry credential. A missing image is skipped. `type=local` and `type=gha` are left out with a warning. At most 8. |
| `network` | `none` cuts `RUN` steps off the network | `host` and named networks are left out with a warning. |
| `extra_hosts` | Lines in the `RUN` steps' `/etc/hosts` | Egress rules still apply. |
| `shm_size` | Size of the `RUN` steps' `/dev/shm` | At most 1024 MB, since the build VM has 2048 MB. |
| `ulimits` | Limits for the `RUN` steps | Docker's names; `-1` is unlimited. |
| `labels` | Labels on the built image | At most 64. |

`cache_to` is left out with a warning: Gregale keeps its own build cache and
does not push to your registry.

## Related

- [Process, files and limits for a Compose service](compose-runtime-settings.md)
- [Which Docker Compose keys Gregale supports](compose-keys.md)
- [Secrets](secrets.md)
- [Container compatibility](container-compatibility.md#build-arguments-and-targets)
