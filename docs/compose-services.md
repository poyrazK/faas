# How Gregale turns a repository into services

When you deploy a repository as a project, Gregale reads it to decide which
parts become services. Each service becomes an app. Run
`gregale deploy --diff` to see the result before anything is created.

## Where services come from

Gregale looks for services in this order and uses the first source it finds:

| Source | What becomes a service |
|---|---|
| **Compose** (`compose.yaml` or `docker-compose.yml`, plus `compose.override.yaml` as `docker compose up` applies it) | Each service with `build:` or a stateless `image:` |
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
already used by another account's app or another project's app. In a project called `shop`, a service named `api`
becomes the app `shop-api`.

To give every new app a common prefix, set it at the top of the Compose file:

```yaml
x-gregale-slug-prefix: shop-    # new apps are shop-ui, shop-cart, ...
```

`gregale deploy --project --prefix shop-` does the same and wins over the
file. Apps that already exist keep their names.

### Bring a standalone app into the project

If you already run a standalone app with the same name as a new service, the
deploy stops with `project_app_adoption_required` instead of giving the
service another name. Add `--adopt` to move that app into the project:

```sh
gregale deploy --project --adopt
```

The plan lists the app under "Moves into the project". It keeps its URL,
custom domains, secrets, variables, crons and deployment history, and this
deploy builds it from the Compose service. A moved app cannot leave the
project yet. An app with deployments in other environments (`--env staging`)
must stop them first with `gregale release stop APP --env staging`.
`--adopt` works on a production deploy, not with `--env staging`. To move one
app without deploying, run `gregale project add-app PROJECT APP`. In a company
project it needs the role that configures the project.

### Add an app to a project that already has releases

You can also add an app to a project that is linked to a repository or has
published a release, with `--adopt`, `gregale project add-app` or by creating
the app with `--project`. The app is part of the project at once, but it is
**pending** until a production release includes it:

- It keeps serving its own deployment, and you can still deploy it and roll it
  back by itself.
- Releases that do not name it go ahead without it.
- It joins with the first production release whose Compose file names it.
  From then on it ships and rolls back with the project.
- If you roll the project back to a release from before it joined, it is
  pending again and serves its own deployment.
- A full clone of production copies it in both states.

A deploy never removes an app you added this way while your Compose file has
not named it. Once it has, removing the service from the file removes the app,
as for any other service. To delete an app yourself, run
`gregale app delete APP`.

With `--atomic --adopt`, the app is built with the other services and starts
serving the new version only when the whole release does. If the release fails,
the app stays in the project, pending, on its old deployment; run the deploy
again to retry. The app must be an HTTP service built from source, without a
schedule or a release command. `--add-services`, `--migrate`, `--workers`,
paired configuration and progressive releases cannot take in a pending app:
deploy it once without them first.

In a project linked to a repository, `--adopt` works when you run
`gregale deploy --project --adopt` yourself. A push to the repository never
moves your standalone apps.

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
