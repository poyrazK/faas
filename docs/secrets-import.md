# Import secrets from Doppler, 1Password, AWS Secrets Manager or Vault

`gregale env import` copies secrets out of another secret manager and seals
them in Gregale, without exporting a plaintext file. It runs the provider's
own CLI on your machine with your existing login, so Gregale never sees or
stores a provider credential.

## Before you start

Sign in to the provider's CLI:

| Source | Needs | Imports |
| --- | --- | --- |
| `doppler:<project>/<config>` (or `doppler:` for the directory's `doppler setup`) | `doppler` CLI, logged in | every secret of the config |
| `op://<vault>/<item>` | `op` CLI, signed in | each labelled field of the item |
| `aws-sm:<secret-id or ARN>` | `aws` CLI with `secretsmanager:GetSecretValue` | the keys of a JSON secret; `--key NAME` imports the whole string as one key |
| `vault:<mount>/<path>` | `vault` CLI with `VAULT_ADDR` and a token | the keys of a KV v1 or v2 secret |

Region, profile and address come from each CLI's own configuration, for
example `AWS_PROFILE=prod gregale env import aws-sm:prod/api --app api`.

## 1. Preview the import

```bash
gregale env import doppler:shop/prd --app api --env production --dry-run
```

Nothing is written and no value is shown. The plan lists the keys it would
create, the keys that already exist (kept unless you pass `--overwrite`), and
any key it cannot import, such as a name with a dash. It also warns when the
import would pass the plan's limits.

Fix what the plan reports before importing:

- `--prefix SHOP_` renames every key.
- `--only A,B` imports just those keys.
- `--skip-invalid` leaves out keys that are not valid Gregale names; without
  it, one invalid key stops the import.

Empty values are skipped.

## 2. Import and restart

```bash
gregale env import doppler:shop/prd --app api --env production --restart
```

From the other providers:

```bash
gregale env import op://Production/api --app api --env production
gregale env import aws-sm:prod/api --app api --env production --restart
gregale env import vault:secret/shop --app api
```

To import into a [secret group](secret-groups.md) instead of one app, pass
`--secret-group <name>` (with `--org ORG` for an organization's group).
`--json` prints a receipt without values.

## 3. Check delivery

```bash
gregale env list --app api --env production
```

Imported keys show `pending` until the restarted instances are running, then
`delivered`.

## Keys that already exist

Existing keys are skipped and listed. `--overwrite` replaces them, and the old
value stays in history for `rotate --undo`. An overwritten plain key becomes a
new sealed key.

## Later changes in the source

An import is a one-time copy: Gregale does not follow later changes in the
source. Run the import again with `--overwrite` to pick them up.

## Related

- [Secrets](secrets.md#import-from-another-secret-manager)
- [Add, change and remove secrets for an app](secrets-set.md)
- [Check that a new secret value reached your app](secrets-delivery.md)
