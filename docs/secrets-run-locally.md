# Run a command locally with an app's secrets

`gregale env exec` runs a command on your machine with an app environment's
variables and sealed values, without writing a `.env` file. The values exist
only in memory and in the command's environment, so there is no file to copy
around or leak.

```bash
gregale env exec --env development -- npm run dev
gregale env exec --app api --env staging -- python manage.py shell
```

The command's exit code is `env exec`'s exit code.

## Who can use it

- Owners and admins, signed in with `gregale login`.
- Every run asks for a current code from your authenticator app. Set one up
  with `gregale account mfa enroll`, and pass `--mfa-code` when there is no
  terminal.
- Deploy tokens, agent connections and keys limited to an app or project are
  refused.
- A person can open values 30 times an hour.

## What it refuses

Production, the default scope and protected environments are always refused.
Their values never leave the platform.

## What the command sees

It sets what the app sees at runtime from its own configuration: the app's
default-scope plain variables, then the environment's own variables and sealed
values over them, all over your shell's own variables.

It does not open sealed default-scope values (they are production's) or
[secret group](secret-groups.md) values. Set those yourself if the command
needs them.

## Every run is recorded

Each run is recorded as `secrets.exec_opened` in the account's security log,
with the key names, never the values.

## Related

- [Environment variables](env.md#run-locally-with-an-environment)
- [Fail CI when a required secret is missing](secrets-ci-check.md)
- [Add, change and remove secrets for an app](secrets-set.md)
