# Add, change and remove secrets for an app

A secret is a key your app reads from its environment, such as
`STRIPE_SECRET_KEY` or `DATABASE_URL`. Gregale seals it: the value is
encrypted at rest, write-only, and never returned, logged or included in a
deployment receipt.

## Add a secret

```bash
gregale env set --app my-api STRIPE_SECRET_KEY="$STRIPE_SECRET_KEY"
gregale env list --app my-api
```

`env list` shows each key's kind, age and whether the current value has been
delivered. It never shows a sealed value.

Names start with a letter and contain letters, digits and underscores
(`^[A-Za-z][A-Za-z0-9_]*$`). Until a platform has rolled out lower-case sealed
names, a sealed name with lower-case letters is refused with
`secret_invalid_key`; use upper case, or store the value with `--plain`.

## Sealed or plain

Keys are sealed by default. A setting that is not a credential, such as
`LOG_LEVEL`, can be plain, which `env list` and `env diff` show:

```bash
gregale env set --app my-api --plain LOG_LEVEL=info
```

`env set --plain` refuses a value that looks like a credential. A key holds one
kind per scope, so setting it as the other kind replaces it, and the CLI says
so (`LOG_LEVEL was sealed; it is now plain`).

## Keep values out of your shell history

In scripts and CI, pass values on stdin or from a file instead of on the
command line:

```bash
printf 'DATABASE_URL=%s\n' "$DATABASE_URL" | gregale env set --app my-api --from-stdin
gregale env set --app my-api --file secrets.env --dry-run
gregale env set --app my-api --file secrets.env
```

The file holds one `KEY=VALUE` pair per line; blank lines and `#` comments are
ignored, and values may contain `=`. Gregale checks the whole file before
writing anything, rejects duplicate keys, and reports a malformed line by
number without showing its value. A dry run makes no API requests. Keep the
file out of version control.

To type values without them appearing on screen, use
`gregale env set --app my-api --interactive`.

## Apply the change now

A running process keeps the environment it started with. A new value reaches
the app at its next cold wake, or now with `--restart`:

```bash
gregale env set --app my-api DATABASE_URL="$DATABASE_URL" --restart
```

The restart is a rolling replacement: new instances start with the new value
before the old ones are drained. See
[Check that a new secret value reached your app](secrets-delivery.md).

## Change a value

Write the same key again, or use `env rotate`, which keeps the previous value
for an undo:

```bash
gregale env rotate --app my-api DATABASE_URL="$NEW_DATABASE_URL" --restart
```

See [Rotate a secret and undo a bad rotation](secrets-rotate.md).

## Remove secrets

```bash
gregale env unset --app my-api STRIPE_SECRET_KEY
gregale env unset --app my-api OLD_TOKEN UNUSED_KEY --dry-run
```

Several keys are removed one after another from the same scope, not all at
once: a failure stops the rest and reports which keys were removed.
`--restart` requests one restart after every removal succeeds.

## Use the commands in scripts

With `--json` or `FAAS_JSON=1`, `set`, `rotate` and `unset` print one JSON
receipt to stdout with the app, scope and key names, never a value. Warnings go
in a `warnings` array, so stdout stays parseable.

```bash
gregale --json env set --app my-api STRIPE_SECRET_KEY="$STRIPE_SECRET_KEY"
```

Grant a CI token only `secrets:write`, `apps:read` and the scopes it needs to
deploy; see [Create, scope and rotate API keys](api-keys.md).

## Related

- [Secrets](secrets.md#set-rotate-and-remove-a-secret)
- [Environment variables](env.md#sealed-and-plain)
- [Share one secret across several apps](secret-groups.md)
