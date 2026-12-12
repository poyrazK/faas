# Deploy a Docker Compose project or monorepo

A repository that holds several services, such as a `compose.yaml`, a
workspace, or folders like `services/api` and `services/web`, deploys as one
**project**. Gregale plans every service together, shows you the plan, and
creates nothing until you accept it.

## Plan limits

Each service in a project is an app and counts toward your plan's app limit.
A project adds no separate allowance.

| Plan | Services in one project |
|---|---|
| Free | 1 |
| Hobby and above | 2 or more, up to the apps you have left |

## Deploy from the repository root

```sh
gregale deploy
```

When the root is not itself one app, `gregale deploy` plans the whole
repository as a project. It lists every service it will create or update and
asks before it changes anything. In CI, accept the plan up front:

```sh
gregale deploy --yes
```

`gregale deploy --project` asks for a project deploy explicitly, for example
when the root also holds an app of its own. `gregale start` offers **All of
them, as one project** when it finds two or more services.

## Deploy a connected GitHub repository

A repository connected to GitHub deploys the same way, with no local checkout:

```sh
gregale deploy --repo octo/shop --ref main --project
```

## Deploy part of a project

Add `--only api,web` or `--exclude worker` to deploy part of the project, and
`--diff` to see the plan without changing anything:

```sh
gregale deploy --only api,web        # just these services
gregale deploy --exclude worker      # everything except this one
gregale deploy --diff                # show the plan, change nothing
```

Exclusions you save on the project also apply to previews. They match app
slugs as well as service names and roots. When every service named in
`--only` is excluded, the deployment stops with `project_selection_empty`:
clear or change the saved exclusions and deploy again.

## The hourly deploy limit

Every service a deploy builds or redeploys counts once against your account's
hourly deploy limit. `GET /v1/account/rate-limits` shows what is left. When a
project deploy needs more than remain, none of its services deploy, so the
project is never left half on the new release. The plan warns you first.
Deploy again after the reset, or deploy fewer services with `--only`. A GitHub
push that does not fit fails every service's check the same way.

## See what is running

```text
$ gregale project get shop
...
  services:
    NAME    APP          DEPLOYMENT  CALLS
    web     shop-web     live        api, worker
    api     shop-api     live        -
    worker  shop-worker  failed      -
```

`gregale project get` lists each service with its app, its latest deployment
and the services it says it calls. The project's dashboard page shows the same
and which services call each one.

To follow every service's logs at once, each line prefixed with its service:

```sh
gregale logs --project shop --follow
```

## Related

- [How Gregale turns a repository into services](compose-services.md)
- [Public and internal services in a project](compose-public-internal.md)
- [Environment variables and secrets in a Compose project](compose-environment-variables.md)
- [Deploy a multi-service app](multi-service-apps.md)
