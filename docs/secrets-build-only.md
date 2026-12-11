# Keep build-only tokens out of the running app

Some tokens are only needed while the image builds, such as `NPM_TOKEN` for a
private package registry or a deploy key for `build.ssh`. Set them build-only
and the running app never receives them.

## Set a build-only secret

```bash
gregale env set --app my-api NPM_TOKEN="$NPM_TOKEN" --build-only
```

`--build-only` is the same as `--class build`. The secret is sealed, versioned
and rotated like any other. The app, its companions and release tasks never
receive it, even when a deployment lists it in `env_secrets`.

## Use it in a Dockerfile build

Dockerfile builds mount it through Compose `build.secrets`:

```yaml
services:
  api:
    build:
      context: ./api
      secrets: [npm_token]          # RUN --mount=type=secret,id=npm_token ...
secrets:
  npm_token:
    environment: NPM_TOKEN
```

The value is opened only inside the builder VM, mounted with BuildKit's secret
mount, and never stored in the image, its cache or Gregale's records. A build
whose secret is not set fails with its name. A build can use at most 16
secrets. The full rules are in
[Build-time secrets](container-compatibility.md#build-time-secrets).

## Make an existing key build-only

Setting `--build-only` on a key the app already has applies when its instances
next restart (a cold wake, a deploy or `--restart`). The command names the keys
it affects.

## Give the key back to the app

Set the key again as a normal secret:

```bash
gregale env set --app my-api NPM_TOKEN="$NPM_TOKEN" --class persistent
```

## List build-only secrets

```bash
gregale env list --app my-api --class build
```

## Related

- [Secrets](secrets.md#secrets-only-the-build-needs)
- [Add, change and remove secrets for an app](secrets-set.md)
- [Container compatibility](container-compatibility.md#build-time-secrets)
