# Fail CI when a required secret is missing

A deploy that is missing a secret fails at runtime, often only when the code
path that reads it runs. `gregale env check` catches it in CI instead: it
compares the key names your app needs with the sealed secrets set on the app,
and exits 1 when one is missing or was not delivered.

## Declare the keys the app needs

Create `.gregale/required-secrets.json` at the project root with key names
only, never values:

```json
["DATABASE_URL", "API_KEY"]
```

`env check` finds the file at the nearest linked project root, otherwise the
Git root, otherwise the current directory. The `.gregale/` directory is
normally ignored by Git; to keep the list in the repository, put it somewhere
tracked and pass `--required-file config/required-secrets.json`.

You can also name keys on the command line, which replaces the file:

```bash
gregale env check --app api --required DATABASE_URL --required API_KEY
```

## Run the check

```bash
gregale env check --app api --env production
```

It exits 1 when a required key is missing, or its current value is pending,
failed or unconfirmed. It reads metadata only: no values, no writes, no
restarts. `--json` prints each key's status without values.

Two things to know:

- It checks the app's own sealed secrets in that one scope. A key the app gets
  from a [secret group](secret-groups.md) or a plain variable is reported
  missing, so list only keys sealed on the app itself.
- A key set while the app is parked stays `pending` until the next wake, so
  run `env check` after the deploy, not before it.

## Get a template for the missing keys

```bash
gregale env check --app api --missing-template missing.env
```

This writes a new private file (mode 0600) with an empty line for each missing
name. Fill in the values locally, then preview and upload:

```bash
gregale env push -f missing.env --dry-run
gregale env push -f missing.env
```

Keep the filled file out of version control.

## Fail on keys overdue for rotation

```bash
gregale env audit --fail-on-stale
```

It covers every app on the account and exits non-zero when any key is past
its [rotation interval](secrets-rotation-reminders.md). Run it as a separate
scheduled job so one stale key elsewhere does not block every build.

## The CI token

Give the CI token `secrets:write` and `apps:read` (which `env check` and
`env audit` need) plus the scopes it needs to deploy, and pass values on
stdin. See [Create, scope and rotate API keys](api-keys.md).

## Related

- [Secrets and required configuration](cli-secrets.md#check-required-secret-configuration)
- [Check that a new secret value reached your app](secrets-delivery.md)
- [Run a command locally with an app's secrets](secrets-run-locally.md)
