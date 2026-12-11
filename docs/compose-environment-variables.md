# Environment variables and secrets in a Compose project

Compose `environment:` and `env_file` tell Gregale which variables each
service needs. Values stay out of the plan, the logs and the build, so you set
them on Gregale, or opt in to importing the plain ones.

## Values the plan asks for

The plan lists every variable a service names that has no value yet under
**Needs a value**. It leaves out variables already set on the app, supplied
with `--secrets-file`, or set by Gregale itself (`PORT`, `GREGALE_*`). Set the
rest before the first request:

```sh
gregale env set --app shop-api LOG_LEVEL=info
gregale env set --app shop-api STRIPE_KEY=sk_live_…
```

`env_file` entries count the same way: Gregale reads the variable names from
the file and never its values.

## Set many values at deploy time

`gregale deploy --secrets-file` sets values as part of the deploy. Each key
goes only to the services whose Compose `environment:` names it, so one
service's credentials do not reach the others. A key no service names goes to
every selected service that has no value for it yet. Values that have not
changed are not rewritten, and every service's secret limit is checked before
anything is written.

## Set a value once for the whole project

A value every service needs, such as a shared API key or a log level, can be
set once for the project. Every service receives it at its next boot,
including services added later. A service that sets the same key itself keeps
its own value.

```sh
printf 'PAYMENTS_KEY=%s\n' "$PAYMENTS_KEY" | \
  gregale environment secrets set shop production --from-stdin
gregale environment config set shop production --file production.json --yes
```

Deployments in the `default` scope read the `production` environment's
values. See [project environment secrets](secrets.md#project-environment-secrets).

## Import plain values from Compose

To copy the plain values from `environment:` instead of typing them again, opt
in at the top of the Compose file:

```yaml
x-gregale-env-import: true
services:
  api:
    build: ./api
    environment:
      LOG_LEVEL: info                       # imported
      STRIPE_KEY: sk_test_example           # not imported: looks like a secret
      BILLING_URL: http://billing:8080/v1   # imported as http://billing.svc.gregale:10081/v1
      CACHE_URL: redis://cache:6379         # not imported: Docker address
```

A reviewed deploy (`gregale deploy`, the dashboard, or
`gregale deploy --repo … --project`) writes each imported value into the
service's app before any build starts. A value only lands where the key is
still unset: a variable or secret already configured on the app is never
replaced.

The plan lists imported names under **Imported from Compose** and gives the
reason for each value it skips. Gregale never imports:

- secret-looking keys or values;
- Docker addresses Gregale does not rewrite, such as a datastore's
  (`redis://cache:6379`) or your own machine's;
- values that use `$` interpolation or are read from the host;
- empty values;
- `env_file` values.

Values in `compose.override.yaml` are imported too, so keep local-only
settings out of an opted-in project. Without the opt-in, the plan marks
importable values as "plain value in Compose" and shows the line that imports
them.

Addresses of sibling services are rewritten even without the opt-in, because
they are never credentials and the Docker form cannot work on Gregale. See
[Call one Compose service from another](compose-service-calls.md#docker-addresses-in-environment).

## GitHub pushes

A push imports only sibling service addresses. Every other value waits for a
reviewed deploy. A push does not deploy a service whose required variable is
still unset, and its GitHub check names the variable.

## Env files Gregale cannot read

An `env_file` missing from the source, such as a git-ignored `.env`, is a
warning, or silent with `required: false`. Quoted values, including
multi-line ones, are read to their closing quote. A malformed line is reported
with its file and line number and skipped.

## Pull request previews

A preview never receives production values. It gets the service URLs Gregale
injects, the plain values its pull request's Compose file declares (under the
same opt-in), and the values you set for previews:

```sh
gregale project preview secret set shop STRIPE_KEY=sk_test_…
```

See [preview environments](preview-environments.md#configuration).

## Related

- [Environment variables](env.md)
- [Secrets](secrets.md)
- [Deploy a multi-service app](multi-service-apps.md#configuration)
