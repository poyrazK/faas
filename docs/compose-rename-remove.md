# Rename, remove or detach a project service

Every deploy compares the repository with the project, and the plan shows
each change before anything is applied. This guide covers what happens when
a service leaves Compose, changes its name, or the project itself is deleted.

## Remove a service

Delete the service from Compose and run a reviewed deploy (`gregale deploy` or
the dashboard). Applying the plan removes its app.

- A service that still lists it in `depends_on` fails the plan. The plan
  names the dependents, so you can remove both in one deploy.
- A GitHub push never removes a service. The app keeps serving its last
  release, and the push's GitHub check says a reviewed deploy removes it.
- A service hidden by an inactive Compose `profiles:` entry counts as
  removed.

### Restore a removed service

A removed app can be restored for 7 days:

```sh
gregale app restore shop-worker
```

Until it is restored or purged, the app keeps its name. A push that brings the
service back does not deploy it; its GitHub check says to restore the app or
give the service another app name.

## Delete one service's app directly

`gregale app delete` is refused while another service of the project calls
the app (a service binding) or lists it in `depends_on`, and the error names
them. Remove the service from Compose and run a reviewed deploy instead; the
plan shows its dependents.

## Rename a service

Tell Gregale what the service was called before, and it keeps the same app:

```yaml
services:
  accounts:
    build: ./accounts
    x-gregale-renamed-from: ledger
```

The plan shows one update, and the app keeps its environment values, secrets,
domains and URL. Other services now call it by its new name, so they list
`accounts` in `depends_on` and read `GREGALE_SERVICE_ACCOUNTS_URL`.

Without the hint, a rename is a removal plus a new service, and the new app
starts without the old one's values, secrets and domains.

## Delete the project, keep the services

```sh
gregale project delete shop --dry-run
gregale project delete shop --yes
```

Deleting a project does not delete its services. Each one keeps running as a
standalone app, with its domains, environment values and cron jobs. Detached
apps are no longer one project, so they cannot call each other by service
name.

While its services call each other, `gregale project delete --yes` is refused
and names the calls that would stop working; `--dry-run` lists them too. Once
nothing depends on calling by name, add `--detach-services`:

```sh
gregale project delete shop --yes --detach-services
```

Delete the apps themselves with `gregale app delete`.

## Related

- [Roll back a multi-service project](compose-rollback.md)
- [Call one Compose service from another](compose-service-calls.md)
- [Deploy a multi-service app](multi-service-apps.md#rename-remove-or-detach-a-service)
