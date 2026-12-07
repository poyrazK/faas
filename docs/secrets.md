# Secrets

Secrets are write-only to the API, sealed at rest, and delivered only to the
app they belong to. Gregale injects them into the guest at wake; plaintext
values are never returned, logged, or included in deployment receipts.

Most apps need only the first three sections: set a secret, know when a change
reaches the app, and check that it did. The rest of the page covers JSON
receipts for scripts, companions, project-wide secrets, and reloading
credentials inside a running process.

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
grant CI only `secrets:write` plus the scopes it needs to deploy.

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
them, see [Reload secrets without a restart](#reload-secrets-without-a-restart).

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
[Check reload status](#check-reload-status).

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

Creating an environment from another (`gregale environment create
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

Anything closer to the app wins. From lowest to highest: the project
environment's configuration, groups linked to the environment, the
environment's own shared secrets, groups linked to the app, and the app's own
variables, secrets and references. Two groups linked to the same target may
not provide the same key: the second link, or the new key, is refused with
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

`secret-group unset` keeps the removed value for undo too; after a leak, pass
`--purge-history` to destroy every earlier value of the key as well. Deleting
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
gregale env import aws-sm:prod/api --app api --scope production --restart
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
it again with `--overwrite` to pick them up.

## Reload secrets without a restart

This section is for apps that swap credentials inside a running process, such
as a database pool that adopts a rotated password. Without the reload label
(`com.gregale.secret-reload-signal`), snapshots and restores still deliver
current secrets (see
[Snapshots and secrets](#snapshots-and-secrets)), and a change reaches running
processes on their next cold wake or with `--restart`.

### Opt in with an image label

Apps that can reload credentials in-process may opt in via an OCI image label:

```dockerfile
LABEL com.gregale.secret-reload-signal="SIGHUP"
```

The supported signals are `SIGHUP`, `SIGUSR1`, and `SIGUSR2`; the selected
signal must differ from the image's `STOPSIGNAL`. On rotation, guest-init polls
the deployment's current secret scope, atomically replaces a JSON map at the
path in `FAAS_SECRETS_FILE`, then forwards the configured signal to the opted-in
workload. The file is mode `0400`, owned by the workload user, and lives on its
`/tmp` tmpfs. The process environment itself cannot change after
`exec`, so the application must handle the signal, reread the file, and update
its own clients or connection pools. Refresh is checked every 10 seconds; use
`--restart` when the app cannot implement that contract or when a rolling
replacement is preferred.

`FAAS_SECRETS_FILE` and `FAAS_SECRETS_SNAPSHOT_FILE` exist only in
reload-enabled images, so an `after_restore` handler must not depend on them
unless the image sets the label: a failing handler makes that wake fall back
to a cold boot.

### Wait for the app to confirm

`secrets rotate --wait-for-ack` is the in-process counterpart: after rotating,
the CLI polls the complete active authorized-runtime roster until every
reload-enabled runtime self-attests that it applied the current version. It
exits non-zero on an application-reported failure, timeout, or if a target
without a current app-applied acknowledgement has disabled/unknown reload
support. With `--restart --wait-for-ack`, the CLI waits for the correlated
restart to reach a running instance, then waits until every active authorized
runtime acknowledges the current secret version. Only reload-enabled runtimes
can acknowledge, so for an app without the reload label the command exits
non-zero as soon as the restarted instance reports reload support `disabled`,
instead of waiting out `--timeout`; it is never treated as success. Rotate
such apps with `--restart` alone. If no runtime is active without `--restart`,
the command succeeds and the rotation will be delivered on the next cold wake.

### Remove a secret from running processes

For an opted-in running workload, `secrets unset` is delivered as a replacement
projection with the deleted key omitted, followed by the configured reload
signal. The application must remove the old credential from its own clients;
removing the key from the file cannot erase values already held in process
memory. Restart-only workloads keep their existing value until the process is
replaced by a deployment that no longer grants the key. A cold wake that still
references the deleted key fails closed; remove the grant before replacing
that workload.

Deletion also writes a durable, value-free revocation record containing the
authorized runtime roster captured in the same transaction. The record keeps
its target history after the secret and runtime are removed; it stores only
the app, scope, key name, opaque revision, timestamps, closed status/error
codes, and runtime correlation IDs—never secret material. A runtime is counted
as acknowledged only after its application reports that the deleted key is no
longer in use. `gregale env unset --wait-for-ack --timeout 2m` waits for
that proof and exits non-zero on timeout, application failure, or a target
that cannot live-reload. Without the wait flag, unset returns the revocation
ID immediately; query its progress with
`GET /v1/apps/{slug}/secret-revocations/{id}`. The API preserves its legacy
`204 No Content` response unless the caller sends
`Prefer: return=representation`. A blocked target needs a
restart/redeployment path, and removing the projected file alone cannot erase
a credential already held by process memory.

### Reload in companions and sidecars

The main image and each long-running sidecar image may independently declare
the reload OCI label in the same deployment. Main receives only its explicit
`env_secrets` grants when companions are declared; legacy main-only deployments
without a grant map continue to receive their scoped secrets. A sidecar receives
only its own explicit `env_secrets` grants; init helpers and sidecars without the image
opt-in retain restart delivery. Each workload gets its own `FAAS_SECRETS_FILE`,
revision file, signal target, execution generation, status observation, and optional acknowledgement.
For sidecars, the platform stamps the workload name into the acknowledgement
endpoint URL so the self-attestation is recorded against that sidecar. Secret
projections are prepared before reload workers or workload processes start.
Process restarts preserve the current revision and use the current granted
values; revoked keys are removed from older environment layers. Projection
ownership is resolved against each workload's image, including named sidecar
users, and stays fixed for subsequent updates. Secret
reload requests are resolved against the live deployment's scope and the
requesting workload's allowlist. The main workload uses its `env_secrets`
allowlist (legacy single-workload deployments without one retain their
all-secrets-in-scope behavior). The application is responsible
for confirming to itself that it successfully reloaded.

### Check reload status

`secrets list` reports wake-time delivery and a complete roster of active
runtimes currently authorized for each key by deployment scope and
`env_secrets`. Each target shows whether reload support is enabled, explicitly
disabled, or unknown for a legacy deployment, plus whether that runtime has
reported. A missing report is unknown, not success.
`runtime_reload_targets_complete` distinguishes this complete roster from an
older server that only returned reporters. The report does not claim that the
application applied the new credentials unless its self-attestation is present.

The CLI labels live-refresh outcomes as runtime file updated/unchanged/failed
and whether the signal was sent, queued, or failed; a reported version
different from the current version is shown as stale. Text and JSON include
every active authorized target, including those with no report, and flag
disabled/unknown support separately from pending reports. Existing deployments
whose opt-in metadata predates this roster are marked unknown; redeploy with an
image reload-signal label to make the capability explicit.
A successful signal means only that guest-init's signal operation succeeded,
not that the app handled it. An explicit app acknowledgement is shown
separately from guest-init's signal result; missing acknowledgements are
unknown.

### Acknowledge a reload from the app

An opted-in app may confirm to the platform that it applied the new
credentials. After rereading
`FAAS_SECRETS_SNAPSHOT_FILE` and successfully applying its `secrets` map to its
own clients, it can POST the non-sensitive `revision` from that same JSON
envelope and its own `FAAS_SECRETS_RELOAD_GENERATION` to
`FAAS_SECRETS_RELOAD_ACK_ENDPOINT`:

```json
{"revision":"<64 lowercase hex characters>","status":"applied","generation":"<FAAS_SECRETS_RELOAD_GENERATION>"}
```

If it cannot apply the new credentials, keep the same revision and generation
and set `status` to `failed`. Older guests without the generation variable may
send revision-only ACKs; strict binding adoption treats their coverage as unknown.
The platform accepts only those closed outcomes and does not accept arbitrary
error text or secret values. The response is `202` when recorded, `409` when
the revision is stale or the calling process has been replaced, and `503` when
the host is temporarily unavailable (retry the same acknowledgement). Reread
and apply the latest projection for a stale revision, keeping your original
execution generation; never borrow a replacement process's ID. The
mode-0400 snapshot contains `{revision,secrets}` in one immutable file, so one
read binds the values to their exact revision. Guest-init publishes a complete
generation before updating restart state or signalling the workload. A failed
publication preserves the previous generation. Retry a transient missing-file
lookup during old-generation cleanup; a missing or malformed advertised
snapshot must not fall back to separate files. The initial revision is empty
until the first successful host fetch and cannot be acknowledged.

`FAAS_SECRETS_FILE` and `FAAS_SECRETS_REVISION_FILE` retain their existing paths
and formats through platform-owned symlinks for older clients. Current canonical
SDK runtimes and built-in PostgreSQL starters require the atomic snapshot plus
readiness, ACK endpoint and process generation. They never fall back to separate
files or stale process environment when a guest contract is incomplete or a
snapshot cannot be read. Upgrade older guests and redeploy updated starters.
An acknowledgement is an application self-attestation, not independent proof
of its internal state or ongoing database health.

### Startup-safe reload notifications

Set `com.gregale.secret-reload-readiness="required"` alongside the existing
reload-signal OCI label to gate reload delivery on application handler readiness.
On each process start, after installing the selected handler, write exactly
`ready\n` to the existing file at `FAAS_SECRETS_RELOAD_READY_FILE`. Its path is
platform-owned, private to that process generation, and removed when it exits.
A prior process's marker cannot unlock a restart. The
[Node starter](#starters-and-sdk-helpers) implements
this handshake before awaited database initialization. An absent marker variable
indicates an older guest; its prior signal contract still applies.

Guest-init keeps only the latest pending revision, retries failed sends with a
one-second-to-one-minute backoff, and completes queued observations after actual
delivery. A replacement process that starts with the current values avoids a
redundant signal and reports `projection=updated, signal=not_attempted` with no
error. This proves only startup environment delivery. The marker proves readiness
to receive a signal. Neither substitutes for the separate application ACK.

Images without the readiness label keep their startup-gate behavior and must
install their signal handler early; guest-init cannot infer completion of
arbitrary initialization. Redeploy an image with the readiness label to obtain
the stronger startup guarantee. Required markers that are never written leave
delivery queued.

### Process generations

Each opted-in process receives `FAAS_SECRETS_RELOAD_GENERATION`, a platform-owned
32-character opaque execution ID. Echo it as `generation` in every application
ACK alongside `revision` and `status`. The Node starter does this automatically.
Guest-init registers the ID before exec and retires it after exit; an in-VM
restart registers a new ID even when secret values and versions have not changed.
Registration clears the previous live application ACK. A late ACK or retirement
from the old process cannot overwrite the replacement's evidence. The metadata
proxy forwards the caller's ID unchanged. An ACK is still a trusted application's
self-attestation, and host knowledge of process exit can lag during a transport
outage.

Strict binding promotion requires the active process ID to match the ACK's ID.
The adoption target exposes optional `process_generation` and
`application_ack_generation` fields; missing coverage is `unknown`. Legacy guests
can still report version-only ACKs while no process generation has been registered,
but those receipts cannot satisfy strict adoption. Redeploy applications with
the updated helper and guest together. Old helpers running in new guests
receive `409` until they echo their own execution ID. Historical completed revocation operations retain their completion
history; live receipts are invalidated on restart.

### Starters and SDK helpers

The built-in `secret-reload-node` and `rest-api-postgres` templates use the same
canonical `SecretReloadCoordinator` and `PostgresPoolBinding`. Their Dockerfiles
opt into SIGHUP and required startup readiness. They validate a fresh database
pool before publication and an applied ACK; failed adoption or revocation blocks
new work while leased transactions can finish. Old pools close after their last
lease releases. TLS verification, SQL deadlines and migration isolation remain
in place. The REST starter also refreshes the latest atomic snapshot within its
existing restore budget, fencing timed-out reloads. See the
[pool runtime guide](postgres-pool-runtime.md) for ownership and draining rules.
Start with `gregale init --template secret-reload-node --path secret-reload-node`
or `gregale init --template rest-api-postgres --path rest-api-postgres`.

Async Python apps can use `AsyncSecretReloadCoordinator` with
`AsyncPostgresPoolBinding` on one main-thread event loop. Consumer adoption is
async; invalidation immediately fences work without awaiting cleanup. Await
startup before serving and drain both the coordinator and retired pools before
closing the loop. Manual reload budgets include queueing, adoption and ACK;
native task cancellation preserves `CancelledError`. See the
[async Python lifecycle](postgres-pool-runtime.md#async-python) and
[FastAPI example](../examples/postgres-pool-rotation-python/README.md).

For CLI scaffolding with pinned dependencies, migration isolation and bounded
restore recovery, use `gregale init --template rest-api-postgres-python`. The README it
generates describes schema-backed readiness and failure recovery before traffic resumes.

On initial startup the Node starters wait up to 30 seconds for a valid, nonempty
revision, polling with a 100-ms-to-two-second backoff. Only a valid secret map
with the platform's empty initial revision is pending; malformed or unreadable
projections still fail closed. It does not apply or ACK unversioned values.
The helper's `startupTimeoutMs` option configures this availability deadline;
database initialization and ACK transport are separate. The reload-handler
marker is written before waiting, but HTTP serving starts only after credentials
are applied and their ACK is accepted. Rotations and signal reloads remain
serialized behind startup. After seeing the first valid revision, all subsequent
reads use strict validation. SIGTERM/SIGINT cancel the wait and ACK work. Redeploy
the updated starter to obtain this behavior; no platform migration is required.
