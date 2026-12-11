# Share one secret across several apps

A secret group is a named set of sealed values you keep once and link into
many apps, such as the Stripe keys every service uses or an SMTP login.
Rotating the key in the group updates every app it is linked to.

## Create a group and link it

```bash
gregale secret-group create stripe-live
printf 'STRIPE_KEY=%s\n' "$STRIPE_KEY" | gregale secret-group set stripe-live --from-stdin
gregale secret-group link stripe-live --app billing-worker
gregale secret-group link stripe-live --app checkout-api
gregale secret-group get stripe-live
```

A link reaches one app in one deployment scope: `--app A`, with `--env SCOPE`
for a scope other than `default`. Deleting an app removes its links.

A group holds one value per key. Keep live and test credentials in separate
groups (`stripe-live`, `stripe-test`) and link each where it belongs.

## Override a group's value in one app

A key the app sets itself wins over a group's value, so one service can use a
different value. The full order is in
[Where a key's value comes from](secrets.md#where-a-keys-value-comes-from).

Two groups linked to the same app may not provide the same key: the second
link, or the new key, is refused with `secret_group_key_conflict`.
Deployments that list their secrets explicitly (`env_secrets`) receive nothing
from groups.

## Change a value everywhere

Changes reach each app at its next boot, like every other secret.
`secret-group set` and `rotate` print every app the group reaches and how many
of its instances still run an older value. Pass `--restart` to restart those
apps now:

```bash
printf 'STRIPE_KEY=%s\n' "$NEW_KEY" | gregale secret-group rotate stripe-live --from-stdin --restart
```

## Undo a bad rotation

Each key keeps its earlier values, sealed, for 30 days (at most 10 per key).
`rotate --undo` restores the previous value everywhere the group reaches;
running it again swaps back. `secret-group history` lists the values'
metadata, never the values:

```bash
gregale secret-group history stripe-live STRIPE_KEY
gregale secret-group rotate stripe-live --undo STRIPE_KEY --restart
```

After a leak, rotate the key, then destroy its earlier values. The current
value stays and linked apps keep reading it:

```bash
gregale secret-group version purge stripe-live STRIPE_KEY
```

`secret-group unset` keeps the removed value for undo too; pass
`--purge-history` to destroy the earlier values along with the key.

## Delete a group

A linked group cannot be deleted. Unlink it first, or pass `--unlink`:

```bash
gregale secret-group delete stripe-test --unlink
```

Deleting a group destroys its history.

## Organizations and limits

Groups belong to your account, or to an organization with `--org ORG`. An
organization's groups link only into its own apps, and creating, changing or
linking them needs `org.manage_secret_groups` (owners and admins).

Each plan limits the groups per owner (Free 2, Hobby 10, Pro 50, Scale 200)
and the keys per group (Free 8, Hobby 25, Pro 50, Scale 100). A group has at
most 100 links.

## Related

- [Secrets](secrets.md#secret-groups)
- [Rotate a secret and undo a bad rotation](secrets-rotate.md)
- [Import secrets from another secret manager](secrets-import.md)
