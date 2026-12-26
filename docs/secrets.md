# Secrets

Every key an app reads from its environment is either **sealed** (the default:
encrypted at rest, write-only, never shown again) or **plain** (`--plain`:
readable settings such as `LOG_LEVEL`). Gregale injects both into the guest at
wake; sealed values are never returned, logged, or included in deployment
receipts.

A value can live in three places:

- **On the app**, per deployment scope: `gregale env set`.
- **On a project environment**, for every service in it:
  [project environment secrets](#project-environment-secrets).
- **In a secret group** you keep once and link into many projects and apps:
  [secret groups](#secret-groups).

This page is the guide: start here, follow a walkthrough, then use the sections
below for each feature. Reference detail lives in
[environment variables](env.md) (plain values, shared configuration, history,
the config guard, `env exec`), [secrets from the terminal](cli-secrets.md)
(delivery watching, required keys, templates) and
[reload without a restart](secrets-reload.md) (in-process credential reload).

## Guides

- [Add, change and remove secrets for an app](secrets-set.md)
- [Rotate a secret and undo a bad rotation](secrets-rotate.md)
- [Get reminded when a secret is due for rotation](secrets-rotation-reminders.md)
- [Import secrets from Doppler, 1Password, AWS Secrets Manager or Vault](secrets-import.md)
- [Share one secret across several apps](secret-groups.md)
- [Keep build-only tokens out of the running app](secrets-build-only.md)
- [Check that a new secret value reached your app](secrets-delivery.md)
- [Fail CI when a required secret is missing](secrets-ci-check.md)
- [Run a command locally with an app's secrets](secrets-run-locally.md)
- [Create, scope and rotate API keys](api-keys.md)
- [Make an app private: API key, password or IP allowlist](app-access-control.md)

## Start here

```bash
gregale env set --app my-api STRIPE_SECRET_KEY="$STRIPE_SECRET_KEY"
gregale env set --app my-api --plain LOG_LEVEL=info
gregale env list --app my-api
gregale env set --app my-api DATABASE_URL="$DATABASE_URL" --restart
```

A change reaches the app at its next cold wake; `--restart` applies it now.
With `--env`, `--restart` restarts only that environment's deployment, so a
staging change leaves production running; when nothing of it is running there
is nothing to restart. `env list` shows each key's kind, age and whether the
current value has been delivered. That is all most apps need.

## Walkthroughs

### Move from Doppler or 1Password

`gregale env import` copies a project's secrets from Doppler, 1Password, AWS
Secrets Manager or Vault in one step, without a plaintext file: preview with
`--dry-run`, import with `--restart`, then check delivery with `env list`. See
[Import secrets from another secret manager](secrets-import.md). To keep
following a Doppler config after the move, [sync it](#sync-from-a-provider).

### Rotate a key safely

Write the new value with `gregale env rotate --from-stdin --restart`, check
that it shows `delivered`, take it back with `env rotate --undo` if it breaks
the app, and after a leak destroy the earlier values with
`gregale env version purge`. A key shared by the
[project environment](#project-environment-secrets) keeps its earlier values
apart; destroy those with `gregale environment env version purge` (the app
command warns when the app's environment also shares the key). See
[Rotate a secret and undo a bad rotation](secrets-rotate.md).

### Share keys across apps

Pick by who needs the key:

- **Every service of one project environment**, such as the database password
  of `shop/production`: set it once on the environment.

  ```bash
  printf 'DATABASE_PASSWORD=%s\n' "$DATABASE_PASSWORD" | \
    gregale environment secrets set shop production --from-stdin
  ```

- **The same credential in many projects or apps**, such as Stripe keys or an
  SMTP login: keep it in a secret group and link the group where it belongs.

  ```bash
  gregale secret-group create stripe-live
  printf 'STRIPE_KEY=%s\n' "$STRIPE_KEY" | gregale secret-group set stripe-live --from-stdin
  gregale secret-group link stripe-live --project shop --env production
  gregale secret-group link stripe-live --app billing-worker
  ```

An app's own key always wins over a shared one, so one service can override a
shared value; see [Where a key's value comes from](#where-a-keys-value-comes-from).
Keep live and test credentials in separate groups (`stripe-live`,
`stripe-test`).

### Local dev and CI

`gregale env exec --env development -- npm run dev` runs a command locally
with a non-production app environment's variables and sealed values, without
writing a `.env` file; see
[Run a command locally with an app's secrets](secrets-run-locally.md). In CI,
`gregale env check` fails the build when a required key is missing or not
delivered, and `gregale env audit --fail-on-stale` when a key is overdue for
rotation; see [Fail CI when a required secret is missing](secrets-ci-check.md).

## Where a key's value comes from

When the same key is set in more than one place, the one closest to the app
wins. From lowest to highest:

1. the image's own environment (`ENV`) and the deployment manifest's
   environment;
2. the project environment's configuration document;
3. secret groups linked to the project environment;
4. the project environment's own shared secrets;
5. secret groups linked to the app;
6. the app's own plain variables, sealed secrets and secret references. A
   deployment scope other than `default` also inherits the app's
   default-scope plain variables, under its own keys;
7. platform identity variables, which an app cannot override.

A key holds one kind per scope, plain or sealed: setting it as the other kind
replaces it. Deployments that list their secrets explicitly (`env_secrets`)
receive only what they list, and Git-managed scheduled Jobs receive only their
reviewed definition.

## Set, rotate and remove a secret

```bash
gregale env set --app my-api STRIPE_SECRET_KEY="$STRIPE_SECRET_KEY"
gregale env set --app my-api DATABASE_URL="$DATABASE_URL" --restart
gregale env rotate --app my-api DATABASE_URL="$NEW_DATABASE_URL" --restart
gregale env list --app my-api
gregale env unset --app my-api STRIPE_SECRET_KEY
```

Secret names start with a letter and contain letters, digits and underscores
(`^[A-Za-z][A-Za-z0-9_]*$`), like [environment variables](env.md). Until a
platform has rolled out lower-case sealed names, a sealed name with lower-case
letters is refused with `secret_invalid_key`; use upper case, or store the
value with `--plain`. Rotate a
value by writing the same key; the operation is audited without recording the
value. The replaced value stays sealed for 30 days, so
`gregale env rotate --undo KEY` puts it back; see
[config history](env.md#config-history).

Use stdin or an environment variable when setting a value in automation, and
grant CI only `secrets:write`, `apps:read` and the scopes it needs to deploy.

### Secrets only the build needs

A token that only installs dependencies, such as `NPM_TOKEN` or a deploy key
for `build.ssh`, can stay out of the running app:

```bash
gregale env set --app my-api NPM_TOKEN="$NPM_TOKEN" --build-only
```

A build-only secret is sealed, versioned and rotated like any other, and
Dockerfile builds mount it through Compose
[`build.secrets`](container-compatibility.md#build-time-secrets). The app, its
companions and release tasks never receive it, even when a deployment lists it
in `env_secrets`. Setting `--build-only` on a key the app already has applies
when its instances next restart (a cold wake, a deploy or `--restart`), and
the command names the keys it affects. Set the key again with
`--class persistent` to give it back to the app. `gregale env list --class build`
lists build-only secrets.

## When a change reaches the app

By default, a running process keeps its current environment and the new value
arrives on the next cold wake. Add `--restart` to `secrets set` or `secrets
rotate` to apply immediately. Gregale durably queues a rolling configuration
refresh: it cold-boots replacements with the current environment, routes new
requests to them, waits for route convergence and in-flight requests to drain,
then destroys the old processes without snapshotting their old environment.
Gregale keeps app concurrency at or below its configured ceiling plus one
temporary slot, and a refresh can remain pending until capacity is available.
The old processes drain only after every gateway routes to the replacements.

Every mutation invalidates snapshots that already exist; the `--restart` path
additionally prevents the live process with the old value from being captured
into a replacement snapshot.

### Snapshots and secrets

An app that reads its secrets from the environment once at startup works
correctly with snapshots and needs no extra code. Gregale captures an app's
snapshot after the app has started with the secret values current at that
moment, and records which secret versions it used. A restored app therefore
has the same environment a cold boot would give it. When a secret changes,
existing snapshots are invalidated: the next wake cold-boots with the new
values and a fresh snapshot is captured from it. A restore never serves
secret values that are older than the latest change.

To apply a change to processes that are already running without restarting
them, see [Reload secrets without a restart](secrets-reload.md).

## Check that a secret was delivered

`gregale env list` reports delivery for each key:

- `pending` means the current version has not yet reached a successfully
  started runtime.
- `delivered` means that exact version was staged into the runtime identified
  by the returned wake and instance IDs.
- `failed` means a runtime start attempted that version and failed. A later
  successful wake changes it to `delivered`.

Delivery and live-refresh observations are version-fenced. If a rotation
races with a wake or refresh report, the older result cannot mark the newer
value delivered or reloaded. The API exposes only opaque versions, status,
timestamps, and runtime correlation IDs; it never places plaintext or
ciphertext in delivery metadata or audit events.

For apps that reload secrets in-process, the same listing also reports each
running target's reload status; see
[Check reload status](secrets-reload.md#check-reload-status).

## Project environment secrets

A credential every service of a project needs, such as a shared database
password or a payment API key, can be set once per project environment instead
of once per app:

```bash
printf 'DATABASE_PASSWORD=%s\n' "$DATABASE_PASSWORD" | \
  gregale environment secrets set shop production --from-stdin
gregale environment secrets rotate shop production --file ./rotated.env
gregale environment secrets shop production
gregale environment secrets unset shop production PAYMENTS_KEY
```

Every service of the environment receives the value as an environment variable
at its next boot, including services added later. Deployments in the `default`
scope read the `production` environment's secrets. A service that sets the same
key itself, as a plain variable, a secret or a secret reference, keeps its own
value. Deployments that list their secrets explicitly (`env_secrets`) receive
only what they list, and Git-managed scheduled Jobs receive only their reviewed
definition.

Creating an [environment](project-environments.md) from another (`gregale environment create
--from`) copies the source's shared secrets along with the services' own
secrets. Promotion does not copy them: each environment keeps its own. A
release qualification records the shared secrets it ran with, and promoting
that release is refused if one of them changed afterwards.

Values are write-only: listings show each key's version, sealing `kid`, value
fingerprint and timestamps, never the value. A change reaches each service at
its next boot; running instances keep the value they started with, and paused or
snapshotted instances boot again rather than resume with an old value.

Writes need the `secrets:write` scope and, in an organization, the
`org.manage_project_secrets` permission (owners, admins and developers). Each
plan limits the shared secrets per project environment (`ProjectSecretCountMax`:
Free 8, Hobby 25, Pro 50, Scale 100); a value's size limit is the plan's
per-secret limit.

## Secret groups

A secret group is a named set of sealed values you keep once and link into
many projects and apps, such as the Stripe keys every product uses or an SMTP
login. A group holds one value per key; keep live and test credentials in two
groups (`stripe-live`, `stripe-test`) and link each where it belongs.

```bash
gregale secret-group create stripe-live
printf 'STRIPE_KEY=%s\n' "$STRIPE_KEY" | gregale secret-group set stripe-live --from-stdin
gregale secret-group link stripe-live --project shop --env production
gregale secret-group link stripe-live --app billing-worker
gregale secret-group get stripe-live
```

A link reaches either every service of a project environment (`--project P
--env E`, including services added later; `default` deployments read
`production`) or one app in one deployment scope (`--app A`, with `--env SCOPE`
for a scope other than `default`). Apps outside a project use app links.
Cloning an environment links the clone to the same groups as its source, so
a stage boots with the same group keys; app links are not copied. Deleting an
app or an environment removes its links.

A key set closer to the app wins over a group's value; see
[Where a key's value comes from](#where-a-keys-value-comes-from). Two groups
linked to the same target may not provide the same key: the second link, or the new key, is refused with
`secret_group_key_conflict`. Deployments that list their secrets explicitly
(`env_secrets`) receive nothing from groups.

Changes reach each service at its next boot, like every other secret.
`secret-group set` and `rotate` print every app the group reaches and how many
of its instances still run an older value; pass `--restart` to restart those
apps now:

```bash
printf 'STRIPE_KEY=%s\n' "$NEW_KEY" | gregale secret-group rotate stripe-live --from-stdin --restart
```

A bad rotation is one command to take back. Each key keeps its earlier values,
sealed, for 30 days (at most 10 per key); `rotate --undo` restores the previous
one everywhere the group reaches. Running it again swaps back, so undo toggles
between the last two values. `secret-group history` lists them, metadata only:

```bash
gregale secret-group history stripe-live STRIPE_KEY
gregale secret-group rotate stripe-live --undo STRIPE_KEY --restart
```

After a leak, rotate the key, then destroy its earlier values; the current
value stays and linked apps keep reading it:

```bash
gregale secret-group version purge stripe-live STRIPE_KEY
```

`secret-group unset` keeps the removed value for undo too; pass
`--purge-history` to destroy the earlier values along with the key. Deleting
the group destroys its history.

Groups belong to your account, or to an organization with `--org ORG`: an
organization's groups link only into its own projects and apps, and creating,
changing or linking them needs `org.manage_secret_groups` (owners and admins).
An organization still being moved onto organization billing cannot hold groups
yet. A linked group cannot be deleted; unlink it first, or pass `--unlink` to
`secret-group delete`. Each plan limits the groups per owner
(`SecretGroupCountMax`: Free 2, Hobby 10, Pro 50, Scale 200) and the keys per
group (the plan's `ProjectSecretCountMax`); a group has at most 100 links.

## Rotation

Every sealed key records when its value last changed. Listings show that age,
and restoring an earlier value (an undo, a rollback or setting the old value
again) keeps the age that value first had, so it never counts as a rotation.

A rotation policy says how often a key should get a new value. Set one per key,
or an owner default for every key without its own:

```
gregale secrets rotation set STRIPE_KEY --every 90d --app api [--scope staging]
gregale secrets rotation set WEBHOOK_SECRET --every 30d --group stripe-live
gregale secrets rotation set DB_PASSWORD --every 12w --project shop --env production
gregale secrets rotation set --default --every 1y
gregale secrets rotation list
gregale secrets rotation clear STRIPE_KEY --app api
```

`env set` and `secret-group set` take `--rotate-every 90d` to set the written
keys' policy in the same command. Add `--org ORG` for an organization's groups,
projects and default; an app key needs no `--org`.

Policies only report. A key is due soon in the last 7 days before its interval
ends and overdue after. Overdue keys are marked in `env list` and
`secret-group list`; `gregale deploy` prints one line naming the overdue keys
the app reads; and owners can get a weekly digest email. Nothing is rotated or
blocked. For a CI gate, run:

```
gregale env audit --fail-on-stale
```

It exits non-zero when any key is overdue. Intervals are 1 day to 10 years, and
an owner keeps at most 5,000 policies (`SecretRotationPolicyCountMax`).

## Import from another secret manager

`gregale env import` copies secrets out of Doppler, 1Password, AWS Secrets
Manager or HashiCorp Vault and seals them. It runs the provider's own CLI on
your machine with your existing login, so Gregale never sees or stores a
provider credential, and no plaintext file is written.

```
gregale env import doppler:shop/prd --app api --dry-run
gregale env import op://Production/stripe --secret-group stripe-live
gregale env import aws-sm:prod/api --app api --env production --restart
gregale env import vault:secret/shop --project-env shop/staging
```

| Source | Needs | Imports |
| --- | --- | --- |
| `doppler:<project>/<config>` (or `doppler:` for the directory's `doppler setup`) | `doppler` CLI, logged in | every secret of the config |
| `op://<vault>/<item>` | `op` CLI, signed in | each labelled field of the item |
| `aws-sm:<secret-id or ARN>` | `aws` CLI with `secretsmanager:GetSecretValue` | the keys of a JSON secret; `--key NAME` imports the whole string as one key |
| `vault:<mount>/<path>` | `vault` CLI with `VAULT_ADDR` and a token | the keys of a KV v1 or v2 secret |

Region, profile and address come from each CLI's own configuration, for example
`AWS_PROFILE=prod gregale env import aws-sm:prod/api --app api`.

The target is the linked app (or `--app`/`--scope`), a project environment
(`--project-env <project>/<environment>`) or an existing secret group
(`--secret-group <name> [--org ORG]`). Every imported value is sealed.

Keys that already exist in the target are skipped and listed;
`--overwrite` replaces them, and the old value stays in history for
`rotate --undo`. Before anything is written the command checks every key:
`--only A,B` imports just those keys, `--prefix SHOP_` renames them all, a key
that is not a valid Gregale key stops the import unless you pass
`--skip-invalid`, empty values are skipped, and the import must fit the plan's
per-value size and secret limits (an overwritten plain key becomes a new sealed key). `--dry-run`
prints the plan without values, and warns when it would pass the limit; `--json` prints a
receipt without values.

An import is a one-time copy: later changes in the source are not followed. Run
it again with `--overwrite` to pick them up, or keep the app in step with a
[sync](#sync-from-a-provider).

## Sync from a provider

Secret sync is in preview on Hobby, Pro and Scale (2, 10 and 50 syncs). A sync
keeps one app scope, project environment or secret group in step with a
Doppler config or a 1Password item: values
that change, keys that are added and keys that are removed at the provider
follow on their own, every 5 minutes by default.

Unlike an import, Gregale reads the config itself, so the sync needs a Doppler
**service token**, which can read only that one config. Create one in Doppler
and pipe it in; it is sealed at once and never shown again. Personal and CLI
tokens reach every project you can see and are refused.

```
doppler configs tokens create gregale --project shop --config prd --plain \
  | gregale env sync create doppler:shop/prd --app api --env production --dry-run
doppler configs tokens create gregale --project shop --config prd --plain \
  | gregale env sync create doppler:shop/prd --app api --env production
gregale env sync list
```

`create` runs the sync once and prints what it did, and a Doppler webhook URL
and signing secret, shown only then. Add them in Doppler under the project's
Webhooks so a change syncs within a minute instead of on the next scheduled
run. The webhook only tells Gregale to run the sync; Gregale still reads the
values from Doppler's API with the service token. Lost the secret? Run
`gregale env sync webhook <id>` for a new one; the old one stops working.

A 1Password sync reads one item, `op://<vault>/<item>` (each a title or an
ID), with a 1Password **service account** token. Give the service account
read access to that one vault only: a token that can see any other vault is
refused. Fields with a label and a value become keys, as with an import;
notes are skipped. 1Password has no webhook for service accounts, so a
1Password sync follows its schedule; `gregale env sync run <id>` applies a
change now.

```
printf %s "$OP_SERVICE_ACCOUNT_TOKEN" \
  | gregale env sync create op://Production/stripe --secret-group stripe-live
```

Keys the app already has are skipped and named, as with an import; `--adopt`
takes them over (the old value stays in history). `--only` and `--prefix` work
as they do for import.
Each run that changes something is recorded as one config change in
`env history`.

**Synced keys change only at the provider.** `env set`, `env unset`, `env push`,
`env import` and `rotate` refuse a synced key with `secret_key_synced`, naming
the sync. Change the value in Doppler or 1Password, then run `gregale env sync run <id>` to
apply it now, or stop syncing that key with
`gregale env sync detach <id> --key KEY`; it keeps its value as an ordinary
secret. `env list` marks each synced key with its source, such as
`synced from doppler:<project>/<config>`.
Deleting a sync detaches every key and keeps the values.

A sync can write to a project environment's shared secrets
(`--project-env shop/staging`) or a personal secret group
(`--secret-group payments`) instead of an app. `project secrets set|unset` and
`secret-group set|unset|undo` refuse a synced key the same way, and
`project secrets list` and `secret-group get` mark it with its source. A group sync
with `--restart-on-change` restarts each app scope the group is linked to; a
project environment's services read new values at their next boot, so
`--restart-on-change` is refused there, as `env import --restart` is.

Changed values apply at the next cold wake, as `env set` without `--restart`
does. Create the sync with `--restart-on-change` to restart the scope's
workloads after a run that changed a value.

A run that would remove most of the sync's keys is held, and the sync shows
`paused_large_removal` until you apply it once with
`gregale env sync run <id> --confirm-removals`. A run that fails, because
the provider is down, the token was refused or the result would pass the plan's
secret limit, writes nothing and retries with backoff up to an hour; the
sync shows `failing` and the error code. A token refused for over an hour
disables the sync until you give it a new one with
`gregale env sync set-token <id>` (token on stdin).

An organization's syncs live under the organization: add `--org <org>` to
every `env sync` command. Members who can read the organization's projects
see its syncs; members who manage its secret groups create, run and change
them. An organization's app syncs only there.

Each run that changes keys publishes `secret.sync.applied`, and a sync that
starts failing publishes `secret.sync.failed`, to your
[event bus](events.md#platform-events), with key names and error codes but
never values. A synced key changed in Gregale some other way, such as by
`env rollback`, is put back on the next run.

## Use secrets in scripts

Use `--json` or `FAAS_JSON=1` in scripts. Successful `set`, `rotate`, and
`unset` commands print one JSON receipt to stdout; secret values are never
included. A `set` receipt includes the app, scope, updated key names, and
whether a restart was requested (plus its `wake_id` when returned). A `rotate`
receipt includes the app, scope, key, `rotated_at`, sealing `kid`, and any
restart or runtime-acknowledgement details. An `unset` receipt includes the app,
scope, key, and `deleted: true`. Any deferred-application guidance is returned
in a `warnings` array, so stdout remains parseable JSON.

```bash
gregale --json secrets set --app my-api STRIPE_SECRET_KEY="$STRIPE_SECRET_KEY"
printf '%s\n' "DATABASE_URL=$DATABASE_URL" | FAAS_JSON=1 gregale env rotate --app my-api --from-stdin
gregale --json secrets unset --app my-api OLD_API_KEY
```

## Give a secret to a companion

Grant one app secret to a single companion in the deployment's `companions`
declaration (legacy field name: `sidecars`):

```yaml
companions:
  - name: proxy
    image: registry.example.com/proxy@sha256:<digest>
    type: sidecar
    env_secrets:
      DATABASE_URL: secret:DATABASE_URL
```

The companion gets only the app secrets it declares; it does not inherit the
main workload's secret set. Each reference resolves in the deployment's scope and
must name the same secret as its environment key. Missing grants fail the
wake rather than silently creating an empty variable.
Legacy sidecar images without a baked workload manifest preserve their command
and non-sensitive `api_env` compatibility behavior, but do not inherit main
workload app secrets.

This is a per-workload delivery allowlist, not a security boundary between
hostile workloads in one VM. Workloads share the guest kernel and privileged
code may inspect shared guest resources; use separate deployments when code
must not be trusted with another workload's runtime state.

## Reload secrets without a restart

An app that swaps credentials inside a running process, such as a database
pool that adopts a rotated password, can opt in with an image label and apply
a changed value without a restart. Without it, snapshots and restores still
deliver current secrets (see [Snapshots and secrets](#snapshots-and-secrets)),
and a change reaches running processes at their next cold wake or with
`--restart`. The label, the reload file, acknowledgements and the starter
templates are described in [Reload secrets without a restart](secrets-reload.md).
