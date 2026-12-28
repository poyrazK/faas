# Let only some apps call a service

By default, any app in your account can call a service, and in a project any
of the project's services can. A service can narrow that down: name the apps
allowed to call it, and limit each one to certain methods and paths. Gregale
checks these rules before it routes the call or wakes the service.

## Allow only some callers

In Compose, list the callers on the service being called:

```yaml
services:
  public-api:
    build: ./public-api
    depends_on: [billing]
  billing:
    build: ./billing
    x-gregale-allow-callers: [public-api]
```

`billing` now accepts calls from `public-api` only, even if another app also
lists `billing` in its `depends_on`.

| `x-gregale-allow-callers` | Who may call |
|---|---|
| Left out | Every app the default rules allow |
| `[public-api]` | Only the listed apps (up to 100) |
| `[]` | No app |

In a project, a name in the list means the project's own service of that
name. An app outside the project matches by its slug only when no service in
the project has that name. List app names, not the generated names of PR
previews.

## Limit a caller to methods and paths

For least privilege, give each caller only the methods and path prefixes it
needs:

```yaml
services:
  billing:
    build: ./billing
    x-gregale-allow-call-scopes:
      public-api:
        methods: [GET, POST]
        path_prefixes: [/v1/invoices, /v1/checkout]
```

- The map is also an allowlist: an app missing from it cannot call
  `billing`. When `x-gregale-allow-callers` is set as well, a caller must
  pass both.
- Methods match exactly (in upper case). `*` allows every method.
- A prefix matches the path itself and anything below it: `/v1/invoices`
  allows `/v1/invoices/42` but not `/v1/invoices-archive`. The query string
  is ignored.
- Ambiguous paths, such as ones with `..` or doubled slashes, are refused.

`gregale app binding verify` still works against a scoped service, because
its probe does not call your routes.

## For a standalone app

Put the same rules in a JSON file and apply it to the service being called:

```json
{
  "allowed_service_callers": ["public-api"],
  "allowed_service_call_scopes": {
    "public-api": {
      "methods": ["GET"],
      "path_prefixes": ["/invoices"]
    }
  }
}
```

```sh
gregale app binding service configure billing --file policy.json --dry-run
gregale app binding service configure billing --file policy.json
```

The fields also work on `POST /v1/apps` and `PATCH /v1/apps/billing`:

| Field | Left out | `null` | Empty |
|---|---|---|---|
| `allowed_service_callers` | No change | Any app in the account | `[]` refuses every caller |
| `allowed_service_call_scopes` | No change | Clears the scopes | `{}` refuses every caller |

An app managed by a project, and a PR preview, refuse these fields on PATCH:
set `x-gregale-allow-callers` and `x-gregale-allow-call-scopes` in the source.

## The caller's side

These rules belong to the service being called. A caller can also restrict
itself to the services it declares: see [Limit which services a service may
call](compose-service-calls.md#limit-which-services-a-service-may-call) for
Compose, and [Choose a policy](internal-services-without-compose.md#choose-a-policy)
for a standalone app.

## Sandbox sessions

This policy covers apps. A sandbox session is not an app: it reaches a service only when the service lists the environment in `sandbox_caller_environments` and the session names it. See [Call apps and other sandboxes privately](sandbox-private-calls.md).

## Related

- [How calls are authorized](internal-services.md#how-calls-are-authorized)
- [Reach other services from a PR preview](pr-preview-service-calls.md)
- [Internal services](internal-services.md)
