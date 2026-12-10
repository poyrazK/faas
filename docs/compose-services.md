# How Gregale turns a repository into services

When you deploy a repository as a project, Gregale reads it to decide which
parts become services. Each service becomes an app. Run
`gregale deploy --diff` to see the result before anything is created.

## Where services come from

Gregale looks for services in this order and uses the first source it finds:

| Source | What becomes a service |
|---|---|
| **Compose** (`compose.yaml` or `docker-compose.yml`) | Each service with `build:` or a stateless `image:`. A `compose.override.yaml` is applied, as `docker compose up` would. |
| **Workspaces** | Members of `package.json` workspaces, `pnpm-workspace.yaml`, `go.work`, Cargo, Nx or Turborepo that have a Dockerfile or a language marker. |
| **Folders** | Each member of `services/`, `apps/`, `packages/` or `cmd/` that has a Dockerfile or a language marker. |
| **Go commands** | In a Go module with `go.mod` at the root and no `main` package there, each `cmd/<name>` main package, once there are two or more. |

Datastore images in Compose, such as `postgres`, `redis`, `mysql` and `mongo`,
are not run as apps. See
[Databases, caches and buckets in a Compose project](compose-databases.md).

## Go commands

Each `cmd/<name>` service builds from the module root, so shared `internal/`
packages are included, and runs only its own binary. The plan shows it as
`builds=cmd/<name>`. A `main` package at the root, a single command, or a
Dockerfile at the root keeps the repository as one app.

## Service and app names

A service keeps its name inside the project. Its app slug is the same name,
or `<project>-<name>` when the name is reserved (`api`, `admin` and others) or
already used by another app. In a project called `shop`, a service named `api`
becomes the app `shop-api`.

To give every new app a common prefix, set it at the top of the Compose file:

```yaml
x-gregale-slug-prefix: shop-    # new apps are shop-ui, shop-cart, ...
```

`gregale deploy --project --prefix shop-` does the same and wins over the
file. Apps that already exist keep their names.

## Which files a change redeploys

Gregale redeploys a service when its build context changes:

- Workspace and folder builds, and Compose builds that use Railpack (no
  Dockerfile), include the whole repository. Editing a root lockfile or a
  shared package redeploys every service that uses it.
- Compose builds with a Dockerfile use the build context they declare.

## Build one workspace member

```sh
gregale deploy --app --path services/api
```

If the member's Dockerfile copies only files from its own directory, such as
`COPY pom.xml .` or `COPY .mvn .mvn`, the build runs from that directory, as
`docker build services/api` would. If it copies the root lockfile or sibling
packages, the build runs from the repository root.

The check reads the files the deploy uploads: the committed `HEAD`, unless you
pass `--worktree`. The deploy prints which context it chose and why. To see it
without deploying:

```sh
gregale deploy --path services/api --dry-run --explain-files
```

## Related

- [Deploy a Docker Compose project or monorepo](compose-deploy.md)
- [Which Docker Compose keys Gregale supports](compose-keys.md)
- [Deploy a multi-service app](multi-service-apps.md#what-becomes-a-service)
