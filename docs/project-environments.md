# Project environments

A project environment, such as staging, runs a project's services a second
time: its own deployments, URLs, variables and secrets, next to production in
the same project. Test a release there, then
[promote the same build](environment-promotion.md) to production.

Project environments are in beta on the Hobby, Pro and Scale plans. The Free
plan has [environment branches](environment-branches.md) instead: one
short-lived copy at a time.

Every project has a `production` environment. You need a
[project](multi-service-apps.md), which can hold a single service, before you
can add another.

## From staging to production

```sh
gregale environment create shop staging --from production
gregale environment env set shop staging LOG_LEVEL=debug --plain
gregale deploy --project --env staging
gregale environment get shop staging
gregale environment promote shop --from staging --to production --wait
```

1. `environment create --from` copies production's configuration into
   `staging`. It deploys nothing, so staging answers after the first deploy.
2. `environment env set` changes a variable in staging only. See
   [variables](env.md#key-by-key-gregale-environment-env) and
   [shared secrets](secrets.md#project-environment-secrets).
3. `deploy --env staging` builds the checkout and releases it to staging.
   Production does not change.
4. `environment get` prints each service's URL and live deployment.
5. `environment promote` puts staging's build live in production without
   building again. Production keeps its own variables, secrets and databases.

`gregale environment diff shop --from staging --to production` compares the two
before you promote.

## What a copy contains

| | `create --from` |
| --- | --- |
| Variables, secrets and shared configuration | copied; later changes in one do not reach the other |
| Service settings, routes and policies | copied |
| Managed PostgreSQL databases | a separate copy with the rows, and its own credentials |
| Buckets | a separate copy, where the storage provider supports it |
| Domains | not copied; staging has its own URLs |
| Redis cache bindings | not copied; `cache_variables_removed` names their variables |
| Crons, event subscriptions, API consumers, alert rules, stored workflows | not copied; the output lists them under `not copied` |
| Running deployments | not copied; deploy to the new environment |

Copied secrets are production's. Replace credentials that reach live systems,
such as a payment key, before you deploy to staging.

A database copy counts toward your plan's
[database limit](postgres.md#plans). Hobby includes one database, so copying an
environment that uses it is refused there. Either upgrade, or pass
`--share-resources` to let staging read and **write the same data** as
production.

`environment create` without `--from` makes an empty environment.

## Protect an environment

```sh
gregale environment protect shop production
```

A promotion into a protected environment needs an approval from a person
signed in with MFA, and so does removing the protection: `gregale environment
unprotect` refuses API keys, deploy tokens and agent keys. A protected
environment other than production also refuses direct variable changes and
releases; its releases arrive by promotion. Where [protected environment
approvals](release-controls.md#protected-environments) are on, a developer's
deploy waits there for an approval instead.

## Delete an environment

```sh
gregale environment delete shop staging
gregale environment delete shop staging --yes
```

Without `--yes` the command deletes nothing. It lists the deployments, and the
database and bucket copies, that a delete would destroy. A deleted
environment's data copies cannot be recovered. `production` cannot be
deleted, and an environment with branches must lose them first.

## Limits

- A project can have 50 environments, not counting branches.
- An environment name has at most 33 lowercase letters, digits and inner
  hyphens.
- A service's environments share your plan's
  [concurrent instances](plans.md#at-a-glance), and one is kept for production
  while it is asleep. Hobby has two, so only one other environment of a
  service runs at a time: a request to a second one, such as `qa` next to
  `staging`, waits until the first goes idle and can fail. Pro and Scale have
  room for several.
- Instances and database copies in every environment are billed like
  production's. A service that is idle there stops as usual.

Not in this beta: full clones (`--full`), release sets, promoting
configuration (`--sync-config`) and managing environments
from Git.
