# Reload secrets without a restart

Reference for apps that apply a changed secret inside a running process. The
[secrets guide](secrets.md) covers setting, rotating and delivering secrets;
most apps never need this page.

This section is for apps that swap credentials inside a running process, such
as a database pool that adopts a rotated password. Without the reload label
(`com.gregale.secret-reload-signal`), snapshots and restores still deliver
current secrets (see
[Snapshots and secrets](secrets.md#snapshots-and-secrets)), and a change reaches running
processes on their next cold wake or with `--restart`.

## Opt in with an image label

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

## Wait for the app to confirm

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

## Remove a secret from running processes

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

## Reload in companions and sidecars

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

## Check reload status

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

## Acknowledge a reload from the app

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

## Startup-safe reload notifications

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

## Process generations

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

## Starters and SDK helpers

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
