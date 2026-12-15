# Rotate a secret and undo a bad rotation

Rotating a secret means giving a key a new value, for example after a
provider reissues an API key or a credential leaks. Gregale keeps the earlier
values sealed for 30 days, so a rotation that breaks the app is one command to
take back.

## Rotate and apply now

Read the new value from your shell or stdin so it does not land in your shell
history:

```bash
printf 'STRIPE_SECRET_KEY=%s\n' "$NEW_KEY" | gregale env rotate --app api --from-stdin --restart
```

`--restart` replaces running instances: new ones start with the new value
before the old ones are drained. Without it the value reaches the app at its
next cold wake.

## Check that it arrived

```bash
gregale env list --app api
```

The key shows `delivered` and `rotated today`. A
[config guard](env.md#config-guard) watches the first traffic after the change
and reports a regression.

## Undo a bad rotation

Put the previous value back and restart:

```bash
gregale env rotate --undo STRIPE_SECRET_KEY --app api --restart
```

Earlier values stay sealed for 30 days, at most 10 per key. Restoring an
earlier value keeps the age that value first had, so it never counts as a
rotation. See [config history](env.md#config-history) for the full history.

## After a leak, destroy the old values

Once the new value works, destroy the earlier ones so nothing can bring the
leaked value back. The current value stays:

```bash
gregale env version purge STRIPE_SECRET_KEY --app api
```

A key shared by every service of a project environment keeps its own history:

```bash
gregale environment env version purge shop production DATABASE_PASSWORD
```

## Rotate a key in a secret group

A key in a [secret group](secret-groups.md) rotates the same way, and
`--restart` restarts every linked app still running the old value:

```bash
printf 'STRIPE_KEY=%s\n' "$NEW_KEY" | gregale secret-group rotate stripe-live --from-stdin --restart
gregale secret-group rotate stripe-live --undo STRIPE_KEY --restart
gregale secret-group version purge stripe-live STRIPE_KEY
```

## Get reminded next time

```bash
gregale secrets rotation set STRIPE_SECRET_KEY --every 90d --app api
```

See [Get reminded when a secret is due for rotation](secrets-rotation-reminders.md).

## Related

- [Secrets](secrets.md#rotate-a-key-safely)
- [Add, change and remove secrets for an app](secrets-set.md)
- [Rotate an API key](api-keys.md#rotate-a-key)
