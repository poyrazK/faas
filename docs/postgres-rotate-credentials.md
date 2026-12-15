# Rotate managed PostgreSQL credentials

Each app binding has its own database login. Rotate one when a connection
string may have leaked, when someone leaves the team, or on a schedule. The
app keeps working while it moves to the new password.

## Rotate a binding

```sh
gregale postgres bindings list orders
gregale postgres bindings rotate BINDING_ID --wait
```

- `bindings list` shows each binding's ID, app, key, access and state.
- `rotate` returns once the new credential is active. With `--wait` it keeps
  polling until `rotation_pending` clears, for up to five minutes. Change
  that with `--wait-timeout`.
- `gregale postgres bindings get BINDING_ID` shows `credential_generation`,
  which goes up by one with each rotation, and `rotation_pending`.

## What your app sees

- The new connection URL replaces the old one under the same key, and
  Gregale replaces the app's running instances in a rolling restart so they
  start with it.
- The previous credential stays valid until that refresh is confirmed.
- If the rotation request fails or is interrupted, the refresh is still
  queued. Retrying the rotation reuses its generation instead of starting
  another.

Read the URL from the environment at startup. Don't copy it into a file or
an image at build time, where a rotation cannot reach it.

## Rotate every binding of an app

Run `bindings rotate` once per binding. A script:

```sh
gregale postgres bindings list orders --json
```

Pick the IDs whose app is the one you are rotating, then rotate each with
`--wait`.

## Revoke instead of rotate

To cut an app's access entirely, delete the binding:

```sh
gregale postgres bindings delete BINDING_ID
```

The app stops receiving the secret.

## Related

- [Connect an app](postgres-connect-app.md)
- [Diagnose a database connection](postgres-doctor.md)
- [Secrets](secrets.md)
