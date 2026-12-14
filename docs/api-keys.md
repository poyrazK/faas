# Create, scope and rotate API keys

An API key lets a script, CI job or agent act for your Gregale account. Give
each one the narrowest scope that does the job, and rotate it before it
expires.

## Create a key

```bash
gregale key create ci-deploy --scopes deploy:write
```

The key is shown once; store it in your CI's secret store. Without `--scopes`
the key gets `admin`, which can do everything your account can.

## Pick the scopes

| Scope | Allows |
|---|---|
| `admin` | Everything, including billing, key management and deleting the account. |
| `apps:read` | Read apps, deployments, logs, instances, crons, domains and audit events. |
| `deploy:write` | Create, change and delete apps, deploy, roll back, invoke, wake and park. |
| `apps:invoke` | Call an app through `POST /v1/apps/APP/invoke` and `/invoke/async`, without deploy access. Add `apps:read` to read the result with `gregale invocation get`. |
| `secrets:read` / `secrets:write` | Read or change secrets. |
| `env:read` / `env:write` | Read or change configuration variables. |
| `usage:read` | Read usage and cost. |

A CI job that sets secrets and deploys needs `secrets:write`, `apps:read` and
`deploy:write`. The full list, including run, sandbox and agent scopes, is in
[API keys](auth.md#api-keys).

## Scopes don't limit calls to your apps

Scopes limit what a key can do through the Gregale API, not traffic to your
apps. An app that requires an API key accepts any active key of the owning
account, whatever its scopes. Keys of other accounts get `403`. Give keys that
must not reach your apps' data to a separate account.

Your code never sees the Gregale key: once the app's key check has verified
it, Gregale strips the `Authorization` header.

## List and revoke keys

```bash
gregale key list                 # ID, label, status, created, expires
gregale key delete KEY_ID        # revoke it now
```

## Expiry

Every new key expires one year after it is made. Agent keys expire after 90
days, and the keys a browser-approved `gregale login` makes after 30 days. The
EXPIRES column of `gregale key list` shows when.

A request with an expired key fails with `401 api_key_expired`, and a revoked
key with `401 api_key_revoked`.

## Rotate a key

Rotation returns a new key and keeps the old one working for the account's
grace window, 7 days unless you change it, so you can update every place that
uses it:

```bash
gregale key rotate KEY_ID                  # old key works for the grace window
gregale key rotate KEY_ID --revoke-old     # the key leaked: old key stops now
gregale key grace-window set --days 3      # 0 to 30 days, for future rotations
```

Creating or rotating a key emails you, so a key you did not make is noticed.

## How many keys you can have

3 on Free, 10 on Hobby, 50 on Pro and 200 on Scale. Keys still inside a
rotation grace window count. Past the limit, creating a key fails with
`409 api_key_limit_exceeded`. For keys an organization owns, see
[Create API keys for an organization](account-org-api-keys.md).

## Related

- [API keys](auth.md#api-keys)
- [Make an app private](app-access-control.md)
- [Add, change and remove secrets for an app](secrets-set.md)
