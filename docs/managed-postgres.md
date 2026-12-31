# Managed PostgreSQL operator guide

> Customers: see [Managed PostgreSQL](postgres.md). This page covers
> qualification, rollout, accounting and the provider adapter.

> Managed PostgreSQL is generally available
> ([ADR-20261031091607](adr/20261031091607-managed-postgres-ga.md)). In
> production it reaches customers once an operator approves the backend and
> the `managed_postgres` capability flag releases it; [GA rollout](#ga-rollout)
> lists the steps.

Managed PostgreSQL has a customer-facing, provider-neutral API. The API
exposes account-scoped database
CRUD/status, restore-to-new-database, and workload bindings under
`/v1/postgres/*`. Provider IDs, passwords, connection URLs, and secret
ciphertext never cross that API boundary. `provisioning_enabled` must remain
false until an isolated provider qualification, or in production an operator
approval, opens it; reads and durable deletion reconciliation remain safe while
provisioning is disabled.

Plan entitlements are enforced before provider work and again at the atomic
database reservation boundary:

| Plan | Databases | Pooled storage | Compute per month | Restore window | Classes |
| --- | ---: | ---: | ---: | ---: | --- |
| Free | — | — | — | — | — |
| Hobby | 1 | 1 GiB | 25 CU-hours | 7 days | development |
| Pro | 3 | 5 GiB | 75 CU-hours | 7 days | development, burstable |
| Scale | 10 | 20 GiB | 200 CU-hours | 7 days | development, burstable, production |

The Free plan includes no managed PostgreSQL
([ADR-20261110184700](adr/20261110184700-free-plan-includes-no-managed-postgres.md)):
`gregale postgres create`, `gregale dev --postgres`, pipeline mirrors and
restores answer `403 managed_postgres_not_in_plan` on Free, whatever the cap
enforcement mode, and a Compose `postgres` service is not provisioned (the
deploy names the plan as the reason). An account that falls to Free from a
paid plan keeps its databases suspended as past the plan
([Databases past a lowered plan](#databases-past-a-lowered-plan)).

Storage is pooled across the account's databases: one database may use the
whole pool. Storage and compute are limits unless a paid account turns
overage on ([Compute overage](#compute-overage)):

- compute above the allowance costs $0.2331 per CU-hour, up to twice the
  allowance;
- the pool doubles, and storage past the plan's pool, averaged over the
  month, costs $0.50 per GiB-month.

Each database has its own monthly egress allowance of 500 GB (10^9 bytes), as
Neon includes per project. It is separate from your apps' egress allowance
(see [plans](plans.md)). A database that reaches it stops and refuses
connections until the month ends; your other databases and your apps keep
running. With egress overage on (`gregale billing egress-overage on`), a
database's egress past its 500 GB is billed at $0.105 per GB, and it stops
only at twice its allowance.

All current plans use provider-managed compute suspension. Always-on database
compute is not included in the bundled plans, and requests that disable
scale-to-zero are rejected until a separately priced entitlement exists.

The operator registry can set a lower global database or provider ceiling;
customer limits never raise it. API keys use `postgres:read` for read/status
operations and `postgres:manage` for create, restore, delete, and binding
operations. Binding credentials are delivered through the existing app-secret
surface after the binding saga reaches `ready`.

Outside production ([below](#production)), keep `provisioning_enabled` false
except in an isolated provider qualification environment. The lifecycle service and background discovery also require all
of the following runtime gates before they will provision: `FAAS_ENVIRONMENT`
must be `staging`, `FAAS_MANAGED_POSTGRES_QUALIFIED=true`,
`FAAS_MANAGED_POSTGRES_QUALIFIED_VERSION=8`,
`FAAS_MANAGED_POSTGRES_QUALIFIED_UNTIL` must be a future RFC3339 timestamp,
and the exact qualified backend ID and fingerprint must be supplied through
`FAAS_MANAGED_POSTGRES_QUALIFIED_BACKEND` and
`FAAS_MANAGED_POSTGRES_QUALIFIED_FINGERPRINT`. A single default backend is
required during this preview. Deletion intents are still reconciled, so
disabling rollout cannot strand known paid resources.

For a narrower first rollout, set `FAAS_MANAGED_POSTGRES_CANARY_ACCOUNTS` to a
comma-separated list of exact account IDs. Database creation, restore, and
binding provisioning then run only for those staging accounts; an empty value
keeps all qualified staging accounts eligible. Empty entries, entries longer
than 255 characters, or lists larger than 100 accounts fail closed. Reads and
all deletion/revocation paths remain available outside the allowlist so an
operator can drain a canary safely before expanding it.

### Production

In `FAAS_ENVIRONMENT=production` no qualification artifact is used
([ADR-20261028103115](adr/20261028103115-managed-postgres-production-provisioning.md)).
Provisioning opens while all of the following hold:

- `provisioning_enabled` is true;
- usage metering (`usage.enabled`) is on;
- the `fleet` block sets both `max_databases` and
  `max_monthly_cost_millicents`;
- `max_databases_per_account` allows every plan its databases (at least 10,
  Scale's limit). apid takes the lower of it and the plan's limit, so a smaller
  value would sell Scale fewer databases; unset, production uses 10. A smaller
  value keeps provisioning closed with `database_limit_below_plan`;
- an operator approval pins the single default backend:
  `FAAS_MANAGED_POSTGRES_PRODUCTION_BACKEND` and
  `FAAS_MANAGED_POSTGRES_PRODUCTION_FINGERPRINT`, approved from
  `FAAS_MANAGED_POSTGRES_PRODUCTION_APPROVED_AT` until
  `FAAS_MANAGED_POSTGRES_PRODUCTION_UNTIL` (RFC 3339, at most 90 days).

`managed-postgres-qualify --check-production` prints the readiness codes and
the configured backend's fingerprint without contacting the provider.

#### Changing the policy without a restart

The operator policy is hot runtime configuration, key
`managed_postgres_policy`
([ADR-20261121120000](adr/20261121120000-managed-postgres-live-policy.md)).
apid applies a change within seconds and reports a receipt; nothing restarts.
A field left out keeps the provider registry file's value, or for the
approval, the `FAAS_MANAGED_POSTGRES_PRODUCTION_*` environment:

```sh
gregalectl config set -key managed_postgres_policy -yes -reason "launch limits" -value '{
  "provisioning_enabled": true,
  "max_databases_per_account": 10,
  "fleet": {"max_databases": 80, "max_monthly_cost_millicents": 50000000},
  "usage": {"max_monthly_cost_millicents": 50000000, "compute_unit_hour_millicents": 10600},
  "production_approval": {"backend_id": "neon-production-canary",
    "backend_fingerprint": "<64 hex>", "approved_at": "2026-11-21T10:23:57Z",
    "until": "2027-02-19T10:23:57Z"}
}'
```

- `usage` holds the ceilings and provider rates only. Whether usage metering
  runs, and its collection interval, window and staleness, stay in the file:
  the collector, metrics and cap enforcer are built from them at start.
- Backends stay in the file too: a backend's settings are each database's
  placement fingerprint.
- apid refuses to store a value its registry would reject (an approval naming
  an unknown backend, an invalid merged usage policy). A stored value that
  stops fitting after a file change is logged at start and the file's values
  serve until it is fixed.
- `suspend_timeout_seconds` (60..604800, default 120) is how long a
  scale-to-zero database's compute stays up after its last activity; every
  wake bills at least this much compute. New databases and compute-policy
  changes use it at once. A customer may give a database its own value
  (`gregale postgres suspend-timeout`, 1 min to 1 h); the default covers the
  rest. A sweep every 5 minutes on each apid, independent of usage metering,
  moves existing Neon databases onto their value, writing only an endpoint
  that is suspended and not held, so a running compute is never touched and
  a busy database converges the next time it is idle. It reads Neon only for
  databases whose row or value changed since it last confirmed them, or that
  it had to defer.
- `gregalectl config set -key managed_postgres_policy -value '{}'` goes back
  to the file's values; `gregalectl config rollback` restores an earlier
  version.

The `managed-postgres` capability flag decides which accounts may create
databases. The staging canary list is not read in production. Until
`FAAS_MANAGED_POSTGRES_CAP_ENFORCEMENT` and
`FAAS_MANAGED_POSTGRES_STORAGE_CAP_ENFORCEMENT` are both `on`, only an account
a flag rule names, or one that opted in, is released: the flag's default, the
GA tier included, releases nobody while databases would run uncapped. apid
logs `managed postgres release held to accounts a flag rule names` at start.

The approval gates new databases only
([ADR-20261103091657](adr/20261103091657-managed-postgres-existing-databases-outlive-approvals-and-config-changes.md)).
When it ends, or the backend's fingerprint changes and awaits a new
approval, creating a database closes. Work on databases that exist follows
`provisioning_enabled` alone and keeps going:

- restores and rollbacks that restore the database;
- resizes;
- new bindings and credential rotation;
- finishing a database that was already reserved.

Set `provisioning_enabled` to false to stop all of it.

The fleet ceilings apply across every account:

- At `max_databases`, new databases, restores and snapshot copies answer
  `503 managed_postgres_new_databases_paused`.
- The last `paid_reserve_databases` of `max_databases` are for paid plans: a
  Free account cannot add a database once the fleet holds `max_databases`
  minus the reserve, and its refusal suggests upgrading. Unset, the reserve is
  20% of `max_databases`; 0 reserves none.
- Once this UTC month's provider cost reaches `max_monthly_cost_millicents`,
  cost-raising resizes pause as well, until the next month. Storage growth is
  cost-raising even when the same request reduces the compute class.

Size `max_databases` to the Neon organization behind the backend. Every
database is its own Neon project; restores are branches inside their source's
project. Neon allows 100 projects on its Launch plan and 1,000 (a soft limit)
on Scale, and the SQL probe's canary database is one of them. Keep
`max_databases` below the organization's limit with room to spare: Neon keeps
a deleted project recoverable for 7 days, and its docs don't say whether those
count. Past about 1,000 databases the fleet needs a second Neon organization
(another backend) or an agreement with Neon.

A purge cannot be undone through Gregale. Within 7 days Neon can still recover
the project (`POST /projects/{id}/recover`), but Gregale's catalog already
records the database as deleted. Rescuing it is a manual operator task: recover
the project in Neon, copy the data out, and import it into a new database.

### GA rollout

`managed-postgres`, `postgres-bindings` and `postgres-restore` are `ga`, so
their flags are on for every account that has no stored definition. Keep
customers out until the owner has tested production
([ADR-20261031091607](adr/20261031091607-managed-postgres-ga.md)):

1. Before the release reaches production, close the flag except for the
   owner's account:

   ```bash
   gregalectl flags default --key managed_postgres --value false --reason "GA rollout" --yes
   gregalectl flags allow --key managed_postgres --account-id <owner-account-uuid> --reason "GA rollout" --yes
   ```

2. Qualify the backend in an isolated Neon project with
   `managed-postgres-qualify --compute-cap` and `--storage-cap`. The deletion
   hold check runs with every qualification.
3. Turn on enforcement after each shadow readout (until both caps are `on`,
   step 6's default releases nobody):
   `FAAS_MANAGED_POSTGRES_CAP_ENFORCEMENT=on`,
   `FAAS_MANAGED_POSTGRES_STORAGE_CAP_ENFORCEMENT=on`, the cap emails
   (`FAAS_INTERNAL_MAIL_MANAGED_POSTGRES_CAP_OUTBOX_ENABLED=1` on apid and
   maild), and the restore slot emails
   (`FAAS_INTERNAL_MAIL_MANAGED_POSTGRES_RESTORE_SLOT_OUTBOX_ENABLED=1` on apid
   and maild). Without the latter, a one-database plan's restored copy loses
   its bindings and has its delete scheduled at `restore_slot_until` with no
   warning. Create the [SQL probe](#sql-availability-probe) canary databases.
   Set `FAAS_MANAGED_POSTGRES_PLAN_EXCESS_ENFORCEMENT=on` once the release
   shows [databases past a lowered plan](#databases-past-a-lowered-plan) to
   the customer.
4. Approve the production backend ([Production](#production)) with fleet
   ceilings sized to the Neon plan.
5. Run the customer journey with the owner's account:

   ```bash
   scripts/e2e-journeys.sh --tier full --run TestManagedPostgres
   ```

6. At the public release, once the ADR's public-release gate (the P0
   workstreams of [#6146](https://github.com/poyrazK/faas/issues/6146)) is
   green, open it to every account:

   ```bash
   gregalectl flags default --key managed_postgres --value true --reason "GA" --yes
   gregalectl flags default --key database_rollbacks --value true --reason "GA" --yes
   ```

   `database_rollbacks` is GA as well, but a stored definition wins over the
   tier default: a platform that closed it during the preview keeps it closed
   until this second command.

`gregalectl flags disable --capability managed-postgres --reason "<why>" --yes`
hides managed PostgreSQL again. Existing databases keep running, and the
credentials apps already hold keep working.

Rollbacks that restore the database and `gregale postgres restore --switch`
belong to `database-rollbacks`, which is GA
([ADR-20261031091607 amendment 1](adr/20261031091607-managed-postgres-ga.md)).
An account that used them through a `postgres_restore` rule needs
`database_rollbacks` allowed as well while that flag stays closed.

## Provider health

`gregale postgres get <database>` and database GET/list responses include cached
`health`: `healthy`, `degraded`, `stale`, `unknown`, or `disabled`. Lifecycle
`state` stays separate. A provider outage or deleted upstream resource does
not turn a ready catalog row into a provisioning request.

Health reads provider metadata only. Suspended compute is healthy when the
resource is ready and its configuration matches. A Neon branch that Neon
archived for inactivity is healthy too while its read-write compute is idle or
active; the first connection after archiving takes longer while Neon restores
it. Resize, restore and maintenance still wait for a `ready` branch. A healthy signal does not
prove SQL connectivity; use `gregale app binding verify <app> --postgres DATABASE_URL`
for the existing application connection check. Monitoring does not wake compute,
retrieve credentials, repair roles, or recreate resources. API GET/list never
contact the provider.

The optional registry policy is:

```json
"health": {
  "enabled": true,
  "interval_seconds": 60,
  "stale_after_seconds": 300
}
```

These are the defaults when the policy is omitted. Collection continues for
existing ready databases with provisioning disabled. Set `enabled` to false to
opt out; the API then reports disabled and suppresses retained observations.
Intervals must be 60–3600 seconds; freshness must be 120–86400 seconds and at
least twice the interval. Restart `apid` after changing the configuration.
Apply the health migration before starting the updated binaries.

`checked_at` is the latest attempt, including provider API failures. `fresh`
means that attempt is recent. `last_success_at` is the latest valid metadata
response, which may itself describe a degraded resource. `last_error_code`
is sanitized; provider IDs and credentials stay private. Without an observation,
health is unknown. Non-ready databases are not polled; mutation responses may
omit health until the next GET/list.

Collectors share durable per-database leases across replicas. Each process
checks at most 20 rows per sweep with one-second spacing and a ten-second
provider timeout. Provider request failures back off to fifteen minutes, so a
persistent outage can become stale. Replicas do not share a global provider
rate limit. Monitor stale counts and sweep age when growing the catalog; do
not interpret cached observations as a guaranteed real-time availability SLO.
See [ADR-463](adr/463-managed-postgres-provider-health.md) and the
[health runbook](runbooks/FaasManagedPostgresDegraded.md).

## SQL availability probe

Provider health reads metadata only, so it cannot see a database that refuses
connections or writes. The canary SQL probe can
([ADR-20261029172812](adr/20261029172812-managed-postgres-sql-availability-probe.md)):

1. Create one managed database per backend under the operator account, with
   the normal API, and bind a read-write credential to it.
2. Put its connection string in apid's sealed environment, in a variable of
   your choice.
3. Point `FAAS_MANAGED_POSTGRES_SQL_PROBE_CONFIG` at a JSON file:

   ```json
   {"interval_seconds": 60, "timeout_seconds": 10,
    "targets": [{"backend": "neon-eu", "dsn_env": "FAAS_MANAGED_POSTGRES_PROBE_DSN_NEON_EU"}]}
   ```

Each interval, apid opens a new connection to each canary, writes a row to
`gregale_availability_probe` and reads it back. It never connects to a
customer database. The interval is 30–3600 s (default 60) and the timeout
1–30 s (default 10), below the interval. An invalid file or connection string
fails apid startup; the error never quotes the connection string.

`FaasManagedPostgresSQLProbeFailing` pages when no apid has had a successful
probe of a backend for five minutes, and `FaasManagedPostgresSQLErrorBudgetBurn`
warns when the backend spends its 99.95% availability budget six times too
fast. See the [runbook](runbooks/FaasManagedPostgresSQLProbeFailing.md). The
canary's compute setting decides whether probes include a wake.

## Provider qualification

Qualification is a separate operator action and is never started by `apid`.
Build and run `cmd/managed-postgres-qualify` only against an isolated staging
organization. Set `FAAS_ENVIRONMENT=staging`,
`FAAS_MANAGED_POSTGRES_QUALIFY_LIVE=true`,
`FAAS_MANAGED_POSTGRES_QUALIFY_RESOURCE_ID` to a disposable logical identity,
and point `FAAS_MANAGED_POSTGRES_CONFIG` at the provider configuration. The
command provisions one resource, retries the same idempotency key to exercise
ambiguous-create recovery, inspects it, reads a complete usage window, issues
and revokes a read/write credential, and deletes the resource. When the
qualification spec advertises a point-in-time restore window, it also writes
a marker in the disposable source, captures a database-clock timestamp after
that commit, changes the marker, and restores to the captured point. It waits
for target readiness, issues a target credential, and verifies the earlier
marker through PostgreSQL before revoking that credential and deleting the
target. The source fixture is removed before its owner credential is revoked.
It waits for asynchronous deletion to complete and always
attempts cleanup after an intermediate failure and emits a JSON report with
only stable check codes and restore evidence (without provider IDs). The
command also emits a versioned `approval`
envelope, an `approval_env` block when all rollout checks pass, and a
machine-readable `readiness` result. Version 7 requires SQL permission probes,
data recovery, rejection of inherited source logins on the restore target,
and read-only credential evidence when the adapter advertises that access mode.
Reader qualification exercises existing and future object access, write/DDL
denials with client read-only settings disabled, RLS, password recovery on retry,
data-preserving rotation, and rejection of retired sessions and fresh logins.
Version 7 also requires independent proof of the exact source and requested
restore point, and replay of the same physical target. Versions 1–7 must be
replaced by a new qualification run.

A provider that holds databases for the delete grace period
([ADR-20261029174950](adr/20261029174950-managed-postgres-delete-grace-period.md))
must also pass `deletion_hold_probe` on the disposable resource. Neon documents
the endpoint `disabled` flag only in its API schema, so the run checks what it
does:
- With the hold set, the compute suspends and a new connection is refused.
- After the release, the next connection wakes it.

The report carries this as `deletion_hold` evidence. An approval made before
the check existed has no `deletion_hold` and still validates until it expires;
run qualification again to prove the hold before customers can delete.
The [2026-10-07 live acceptance](ops/evidence/20261007-managed-postgres-qualification/REPORT.md)
passed the version-7 PostgreSQL 18 provider and lifecycle contract. Snapshot
capture and native copy remain unqualified; the evidence does not enable
production provisioning or qualify every placement and PostgreSQL major.
The approval is bound to the report digest, exact backend fingerprint, expiry,
and the current canary allowlist. A provider-only run remains useful evidence
but is not rollout-ready until the durable SQL lifecycle has passed. Version 8
requires restart recovery, encrypted secret delivery, SQL workload preservation
through rotation, and cleanup verification. Version-7 evidence remains a
historical provider result; it cannot authorize new provisioning under v8.

The separate [deployed SQL acceptance](ops/managed-postgres-native-acceptance.md)
exercises release/runtime credential separation, retained writer/reader pools,
the application's restore reconnect hook, real guest SQL, rotation, snapshot
restore and cleanup using a disposable PostgreSQL fixture. Run
`make test-managed-postgres-native` on a designated isolated acceptance host.
Provider management is simulated; a nested-node run remains diagnostic and
does not replace fresh provider v8 and supported native-host qualification.
The probe verifies writer and reader readiness in parallel within the bounded
restore callback; both must succeed before it accepts traffic.

The [combined rollout verifier](ops/managed-postgres-native-acceptance.md#combined-rollout-verification)
joins provider v8 evidence with a versioned report from actual execution of all
twenty guest phases (suite version 4), including both shipped Node and Python
starters and the Node frozen-thaw recovery witness.
`managed-postgres-qualify --verify --rollout` checks the
approved qualification-bundle manifest, PostgreSQL major, native host class,
cleanup and expiry without making provider or SQL calls. Before a staging
canary, opt in with `FAAS_MANAGED_POSTGRES_REQUIRE_GUEST_QUALIFICATION=true`
and configure the guest report and expected manifest paths. Partial inputs
cannot fall back to environment-only approval; production admission stays
closed. Provider-only verification remains useful for isolated diagnostics.

Save the JSON output as an operator-owned artifact and verify it without making
provider calls:

```sh
FAAS_ENVIRONMENT=staging \
FAAS_MANAGED_POSTGRES_CONFIG=/etc/faas/managed-postgres.json \
FAAS_MANAGED_POSTGRES_CANARY_ACCOUNTS=acct_demo \
FAAS_MANAGED_POSTGRES_QUALIFY_APPROVAL_PATH=/var/lib/faas/managed-postgres-qualification.json \
go run ./cmd/managed-postgres-qualify --verify
```

Verification compares the artifact with the configured single default
backend, its non-secret placement fingerprint, the provider-neutral spec, and
the current canary allowlist. It exits non-zero with stable blocking reasons
when the approval is missing, expired, tampered with, or not lifecycle
qualified. When the approval path is configured on `apid`, the same artifact
is loaded at startup and is authoritative for staging provisioning; invalid,
expired, tampered, or mismatched artifacts keep the gate closed. The legacy
`FAAS_MANAGED_POSTGRES_QUALIFIED*` variables are only a fallback when no
approval path is configured. Restart `apid` after replacing the artifact.
Provisioning remains disabled until the operator deliberately enables it.

Set both `FAAS_MANAGED_POSTGRES_QUALIFY_LIFECYCLE=true` and
`FAAS_MANAGED_POSTGRES_QUALIFY_DURABLE=true` for the second, durable lifecycle
run. It uses an explicitly marked disposable PostgreSQL catalog, the production
encrypted app-secret sink, fresh service instances, and actual SQL connections.
It loses acknowledgements after successful provision, credential and secret
writes, then reconstructs the services and verifies recovery. Migration
credentials create a disposable workload; runtime credentials read and update
it before and after rotation. Cleanup verifies durable tombstones and secret
absence with provisioning disabled. See the
[preview runbook](managed-postgres-preview-runbook.md#durable-lifecycle-fixture)
for fixture inputs and the remaining deployed-app acceptance requirements.
The lifecycle flag alone retains the in-memory diagnostic but cannot emit a
version-8 approval. These flags remain staging-only and independent of the
customer provisioning gate.

The binding catalog, credential saga, and encrypted-secret ownership boundary
are durable. Reserving a binding claims one `(app, scope, environment key)`
target globally, so two databases cannot both own `DATABASE_URL`. A customer
secret write racing that reservation is serialized in PostgreSQL; exactly one
wins. Once claimed, customer PUT, rotate, and DELETE operations return a
conflict until the binding reaches its deleted tombstone. Host-key maintenance
can still re-seal the ciphertext without changing the managed owner.

The binding reconciler issues a deterministic provider identity, builds a
percent-encoded PostgreSQL URL, and seals it under the host age recipient before
marking the binding ready. The catalog stores only the provider's opaque
identity ID and an opaque deterministic secret reference. If `apid` stops after
the provider call or secret write, the expired lease is rediscovered and the
same identity and secret reference are retried. Deletion revokes the upstream
identity first, removes the owned secret, and only then writes the binding
tombstone.

Binding provisioning follows `provisioning_enabled`; binding deletion runs even
while the flag is false. A missing host age recipient or HMAC key leaves the
binding failed with a retry rather than storing plaintext or marking it ready.

Rotate a binding with `POST /v1/postgres/bindings/{id}/rotate`. The operation
creates the next deterministic provider identity and replaces the sealed app
secret, which invalidates old runtime snapshots. It keeps the previous provider
identity valid until the scheduler completes the rolling runtime refresh, then
the binding reconciler revokes that identity with retry-safe cleanup. The
response sets `rotation_pending` while the previous identity is still retained;
retries during that interval reuse the same generation and wake ID. If the app
has no live deployment or resident instances, the previous identity is queued
for cleanup immediately. The refresh's outbox row stays closed to replay for
`api.ManagedPostgresRotationRefreshWakeDelay` (5 s), like every other runtime
restart, so the app's owning scheduler claims the live notification before a
peer scheduler's replay worker can take it.

## Neon backend configuration

Set `faas_managed_postgres_config` (the shape of
`deploy/managed-postgres.example.json`, as YAML) in the control plane's Ansible
vars and converge: the `managed_postgres_config` role renders
`/etc/faas/managed-postgres.json`, sets `FAAS_MANAGED_POSTGRES_CONFIG` in an
apid drop-in, and refuses a config under which existing databases would no
longer resolve (`deploy/ansible/roles/managed_postgres_config/README.md`).
Expose the API key through the `sealed.env` variable named by
`secret_env.api-key`. The API key itself must never appear in the config.

`namespace` is the immutable Neon organization ID. `region` is Gregale's
portable region name; `settings.region_id` is the current Neon placement for
that region. Existing database rows contain a fingerprint of this non-secret
placement. Changing the organization, physical region, or limits fences those
rows instead of silently moving provider operations to a new destination.

To change `max_storage_bytes` or `max_restore_window_seconds` without fencing
the existing databases, add the backend's old `settings` to
`previous_settings` in the same change:

```json
"settings": {"region_id": "aws-us-east-1", "max_storage_bytes": "214748364800", "max_restore_window_seconds": "604800"},
"previous_settings": [
  {"region_id": "aws-us-east-1", "max_storage_bytes": "107374182400", "max_restore_window_seconds": "604800"}
]
```

Databases created under an entry keep resolving to the backend, which applies
its current limits. An entry that differs in any other setting fails startup:
that is a placement change. The backend's fingerprint still changes, so in
production renew the approval for the new fingerprint before new databases
open again ([ADR-20261103091657](adr/20261103091657-managed-postgres-existing-databases-outlive-approvals-and-config-changes.md)).

The adapter requires explicit `max_storage_bytes` and
`max_restore_window_seconds` settings. Set them to promises supported by the
Neon organization plan. A value of `0` disables the point-in-time-restore
promise. The storage ceiling must be positive.

The service-class mapping is:

| Gregale class | Neon autoscaling range |
| --- | ---: |
| `development` | 0.25–1 CU |
| `burstable` | 0.25–2 CU |
| `production` | 0.5–4 CU (1–4 CU accepted) |

Production moved from 1–4 to 0.5–4 CU over two releases
([ADR-20261124221402](adr/20261124221402-neon-production-class-half-cu-floor.md)).
New production databases start at 0.5 CU; one created at 1–4 CU before stays
there and still reads as `production` until its class changes.

Only `single_zone` is advertised. Gregale does not claim a portable
high-availability promise merely because Neon storage has internal redundancy.
`scale_to_zero=true` suspends after the database's own suspend timeout
(`gregale postgres suspend-timeout set`, 1 minute to 1 hour), or the
`managed_postgres_policy.suspend_timeout_seconds` default (120 s) when it has
none; false disables compute suspension. Customer requests cannot currently select `false`; the adapter
retains the provider-neutral field for a future always-on entitlement.

A customer can opt a scale-to-zero database into starting when an app bound
to it wakes (`gregale postgres app-wake set DB on`,
[ADR-20261125105038](adr/20261125105038-managed-postgres-wake-with-app.md)).
Every apid listens to schedd's `instance_changed`; on an instance entering
`waking` or `cold_booting` it claims the app's opted-in databases (one
replica per start, at most once a minute each; 10 seconds when the claim
found the compute running or the start failed) and calls Neon's endpoint
start through neond, unpaced. Closing managed PostgreSQL operations stops
these starts too. Roll out neond, which allows the `start endpoint` route,
before apid; an older neond refuses the call and the database starts on the
app's first query as before. On native databases apid asks schedd to wake the
parked database instead, and neond is not involved.
`apid_managed_postgres_wake_starts_total{outcome}` counts claims (`started`,
`running`, `failed`, `unsupported`).

The usage sweep's idle-tail read also records each `start_compute` and
`suspend_compute` it sees in `managed_postgres_compute_starts`, with a cause
picked in SQL from `managed_postgres_wake_with_app`, `cron.fired` and
`wake.admitted` events and live instances of the apps bound at the start
([ADR-20261125231222](adr/20261125231222-managed-postgres-activity.md)). It
sends no extra Neon requests, so a window the idle-tail budget skips leaves a
gap. Rows are pruned after 30 days, at most hourly. `gregale postgres
activity` and `GET /v1/postgres/databases/{id}/activity` read them; roll out
the migration before apid.

PostgreSQL majors 15 through 18 are enabled. PostgreSQL 14 reached upstream
end of life in November 2026 and is not supported (owner, 2026-11-12); Neon
has no in-place major upgrade, and no upgrade path from 14 is offered.

The mutating qualification run also proves the runtime behavior: it connects
to the disposable database, closes the connection, waits for Neon to report
the endpoint as idle, reconnects, records wake latency, and only then allows
the backend fingerprint to be approved. Configuration inspection alone is not
sufficient evidence for a scale-to-zero promise.

## Application recovery rehearsal qualification

With PostgreSQL 16 binaries on PATH, run the portable witness.

```sh
scripts/test-native-postgres-restore-timeline.sh
```

The script creates disposable clusters on private Unix sockets, promotes a
standby and restores two distinct points from the same backup and WAL. The same
compiled HTTP fixture runs against each restored copy. Its only database access
uses a fixture reader and a read-only transaction. The check verifies the rows
expected at the selected point and rejects the rows expected at the other
point. It also checks the unavailable-SQL response and removes the HTTP socket
after each run. The script destroys the test clusters on exit.

The native database-node journey, `TestManagedPostgresDatabaseNodeMetal`,
adds the managed API, an expiring restore copy and a freshly issued read-only
binding for a separate fixture app. Its private HTTP check observes the row
from before the restore point. The run records the point, copy, expiry,
elapsed time and confirmed purge. Set `FAAS_DBNODE_E2E_WORKDIR`,
`FAAS_GUEST_INIT` and `FAAS_E2E_BIN_DIR` on the qualified x86_64 Linux/KVM
host before running the test as root.

```sh
go test -json -tags metal ./cmd/e2e -run '^TestManagedPostgresDatabaseNodeMetal$' -count=1
```

These exercises qualify the disposable HTTP fixture. A hosted rehearsal for
customer releases needs a runtime that can pin the release, inject only the
copy credential and fence the app's other side effects.

## Native backend configuration

The native backend (driver `firecracker`, ADR-1027) runs each database in
its own Firecracker VM on the fleet's database nodes. Deploy those first:
`database` hosts and `managed_postgres` in the manifest, then
`database_node.yml` (see `deploy/manifest/README.md`). Then copy
`deploy/managed-postgres.native.example.json` to the operator-owned
configuration path. It is the same file as Neon's: to keep Neon databases
serving, list both backends. apid loads a native backend only while
`FAAS_MANAGED_POSTGRES_NATIVE_ENABLED=1` is in its environment; without it,
apid refuses the configuration, so no database lands on database nodes by
accident. A region's `defaults` entry picks the backend
new databases get. Existing databases stay on the backend that created
them.

| Setting | Meaning |
| --- | --- |
| `host_suffix` (required) | The `managed_postgres.host_suffix` of the manifest. Clients connect to `<database-id>.<suffix>`. |
| `schedd_target` | Where apid reaches schedd: the manifest's schedd address as `tcp://schedd.faas:<port>`. schedd serves one address, and with database nodes that is TCP, so the default `unix:///run/faas/schedd.sock` works only where schedd still listens on it. |
| `schedd_client_cert_path`, `schedd_client_key_path`, `schedd_client_ca_path` | apid's client certificate for a TCP `schedd_target`: `/etc/faas/tls/apid/githubd-client.crt`, `/etc/faas/tls/apid/githubd-client.key` and `/etc/faas/tls/ca/ca.crt`. The first is apid's one client identity (`apid.faas`), whatever its file name says. apid reads the certificate again for every new connection, so a renewed one needs no restart. Leave them empty on the unix socket. |
| `max_storage_bytes` | The largest volume a spec may ask for. Default 100 GiB, minimum 1 GiB. |
| `max_restore_window_seconds` | Point-in-time restore, on when positive. Set it only where every database node runs dbbackupd. |
| `postgres_majors` | Comma-separated majors offered. Default `14,15,16,17,18`. |
| `port`, `tls_mode`, `database_name` | Connection details in issued URLs. Defaults `5432`, `verify-full`, `gregale`. |

`data_api_enabled` issues Data API logins and `session_enabled` session
logins, as on Neon. Service classes have
fixed shapes:

- `development`: 1 vCPU and 512 MiB.
- `burstable`: 2 vCPU and 1 GiB.
- `production`: 2 vCPU and 2 GiB, plus a synchronous standby on a second
  database node.

`secret_env.credential-key` names the environment variable, sealed in
apid's env, that holds the credential key: at least 32 random bytes.
Every password is a keyed HMAC of the database, identity and access, and
only verifiers are stored. Re-issuing a credential is byte-identical only
under the same key. Keep it, and seal it like the other provider secrets:
whoever holds it can derive every password.

Qualify the backend like Neon's (above). `--verify` and the rollout check
read only the configuration. A live run also needs
`FAAS_MANAGED_POSTGRES_QUALIFY_NATIVE_DATABASE_URL`, the control-plane
database where pgproxyd reads role verifiers. The database nodes'
monitoring and recovery are in the runbook
`docs/runbooks/FaasDatabaseNodes.md`.

With an off-site archive mirror configured, retention honors snapshot holds
in both buckets. If either hold inventory cannot be verified, destructive
pruning waits while primary uploads continue. A snapshot release can retain
archive data until the mirror applies the release. Recovery also checks the
mirror when the primary returns an empty catalog or lacks a backup consistent
at the requested time. See
[ADR-20261105120854](adr/20261105120854-managed-postgres-mirror-retention-safety.md).

### Check extension compatibility before an in-place upgrade

For an account in the in-place major-upgrade preview, check the installed
extensions against the target PostgreSQL image.

```sh
gregale postgres upgrade orders --major 18 --check
```

The check lists incompatible extension names and installed versions.
Gregale checks again before stopping a running database for an upgrade.
PostgreSQL runs its full `pg_upgrade --check` before modifying the cluster.

## Safety boundary

Schema-generated application APIs use the separately qualified `data_api`
credential mode and the dedicated `api` schema. See the
[Data API guide](data-api.md) for JWT authentication, RLS policies, type export
and schema refresh. Neon advertises this mode only when the backend explicitly
sets `data_api_enabled: true` and passes fresh qualification for that configuration.
The direct `session` mode follows the same rule with `session_enabled: true`;
its qualification probe proves that a session advisory lock outlives its
statement, LISTEN receives NOTIFY, and revocation ends the login
(ADR-20261110120000).

Neon's create-project operation is non-idempotent. The adapter never retries
that POST at the HTTP layer. It assigns a deterministic, hashed project name,
discovers that exact name before creation, and returns the Neon project ID as
soon as the POST is accepted so the durable reconciler can use `Inspect` from
then on. If the create response is lost, it performs discovery without issuing
a second POST. Deletion also searches by Gregale's stable resource ID when the
opaque Neon ID was never persisted, closing the ambiguous-create cleanup path.
Ambiguous duplicate names fail closed.

Before any provider delete call, the PostgreSQL catalog takes an exclusive row
lock and atomically rejects databases with an active binding or restore
descendant. Binding reservations take a key-share lock on their target database,
and restore reservations take the same lock on their source. Consequently, a
concurrent reservation either commits first and blocks deletion, or observes the
database in `deleting` and fails without creating a dependent. The provider is
never contacted after a dependency conflict.

Each binding uses a deterministic SQL-created Neon login with a random password.
Repeating issuance verifies its privileges and recovers the stored password
without resetting it. The control plane keeps `gregale_owner` credentials
private; they never reach the app-secret sink. Provider errors contain stable
codes without response bodies, connection strings, endpoint hosts, or API keys.

| Binding access | Connection | Permissions |
| --- | --- | --- |
| `read_write` (default) | Pooled, with direct fallback | Public-schema SELECT, INSERT, UPDATE, DELETE; sequence usage; RLS enforced |
| `migration` | Direct required; release tasks only | Schema changes through a stable non-login schema owner; no role/database administration or replication |
| `read_only` | Replica when available, otherwise pooled/direct primary | Public-schema SELECT and sequence inspection; no sequence advancement, DML, DDL, administration or RLS bypass |
| `data_api` | Pooled, with direct fallback | `api`-schema DML only for the [Data API](data-api.md); RLS enforced |
| `session` | Direct required; serving instances; role `CONNECTION LIMIT 42` | Same as `read_write`; for LISTEN/NOTIFY, session advisory locks, `SET` and SQL `PREPARE` (ADR-20261109180000, ADR-20261110120000) |

The pooled connection is a transaction pool: each transaction may run on a
different server session, and a session goes back to the pool between
transactions without being reset. Keep session state inside a transaction:
use `SET LOCAL` rather than `SET`, transaction-level advisory locks
(`pg_advisory_xact_lock`) rather than session ones, and protocol-level
prepared statements (drivers' defaults) rather than SQL `PREPARE`. `LISTEN`
needs the direct connection. Settings, roles and locks a session sets outside
a transaction stay on that server session, and other connections of the same
credential may pick them up.

Runtime logins cannot create tables, temporary objects, schemas, or roles,
truncate tables, or bypass row-level security. Runtime grants cover existing
public tables/sequences and future objects created by the schema owner.
`read_write` and `session` logins, and custom roles, can also run the
functions and procedures the schema owner has in `public`, now and later
(ADR-20261123112326), so an app can call the functions its migrations made.
Read-only, Data API and Auth logins cannot: new owner functions do not receive
PUBLIC execution privileges. Custom schemas, and functions for those other
logins, require explicit migration-owner grants.
Existing PUBLIC-executable SECURITY DEFINER functions block credential issuance;
review their execution grants before adoption.

Reader issuance and cutover verification reject observed write grants through
columns, PUBLIC, other customer schemas, sequences, SECURITY DEFINER functions,
or default privileges. They preserve customer grants and return a conflict
instead of weakening or silently rewriting them. Owners must keep their grants
compatible: a later privileged migration can change permissions after issuance.
Read-only primary connections have primary consistency; this access mode does
not promise replica compute or offload. Attach a separate reader URL with:

```sh
gregale postgres attach DATABASE APP_SLUG --access read_only --env READ_DATABASE_URL
```

Discover configured support for your plan and the region's default placement:

```sh
gregale postgres capabilities --region eu-central-1 --json
# API/SDK: GET /v1/postgres/capabilities?region=eu-central-1
```

The versioned response lists PostgreSQL versions, service classes, access modes,
availability, pooling, scale-to-zero and restore/storage limits. PostgreSQL 14 is
not supported: it reached upstream end of life in November 2026. A request for
it is refused with `422 managed_postgres_unsupported`, naming the offered
versions, and discovery does not list it. `Capabilities.RetiringMajors` stays
for a later major that existing databases keep while new ones cannot pick it.
It exposes no
backend identity, credentials or provider costs. `provisioning_enabled` describes
the qualification/canary gate separately from configured support; usage, budget
and current quota admission are checked when reserving a resource. Discovery
does not contact the provider. Existing databases and bindings stay pinned to
their original backend, whose capabilities remain authoritative for operations.

Use a separate environment key for migration tooling:

```sh
gregale postgres attach DATABASE APP_SLUG --access migration --env MIGRATION_DATABASE_URL
```

Managed migration bindings are injected only into the persisted release task.
Serving instances, companions, ordinary manual tasks, and cron tasks cannot
receive them through default delivery, an explicit secret reference, or runtime
secret reload. Access is read from the binding catalog, so changing an environment
key cannot change the delivery boundary. Release tasks receive migration bindings
even when a serving `env_secrets` allowlist selects only runtime credentials.
A plain customer secret with the same name has ordinary secret semantics.

Use a Procfile `release: npm run migrate` or `release.command` in the manifest.
Release execution requires `FAAS_RELEASE_PHASE_ENABLED=1` on imaged and
`FAAS_APP_TASK_DISPATCH=1` on schedd. A disabled release gate fails the candidate
with `release_phase_unavailable` instead of skipping its migration.
The existing release gate waits for successful completion before booting the
candidate. Failure leaves the preceding deployment live; it does not roll back
committed database changes. The PostgreSQL starters use direct
`MIGRATION_DATABASE_URL`, advisory transaction locks, a 30-second lock timeout,
and a 120-second statement timeout. Serving startup performs no DDL. For other
frameworks, declare your migration tool as the release command and configure it
to use the migration connection.

A rollback never undoes a migration. A rollback to a release that has not
served since a later release command ran is refused with
`rollback_crosses_release`, which gives the `gregale postgres restore`
command for each database the release commands can migrate, at the moment
before the earliest of them
([ADR-1448](adr/1448-releases-that-change-the-database.md); see
[Releases that change the database](releases.md#releases-that-change-the-database)).

Migration sessions automatically switch to the schema owner. `SET ROLE NONE`
removes DDL access until that owner is selected again, so normal migrations do
not assign ownership to a disposable login. Both runtime and migration
credentials rotate through the existing binding workflow. Migration rotation
publishes the new generation without restarting serving workloads; old-login
retirement waits for all restoring/running app tasks in that app and scope to
finish. Queued tasks load the new generation when dispatched. Retirement disables
login and terminates sessions before deleting grants and the role. It refuses
to delete a role that owns objects, preserving application data for operator
repair. Stable schema objects survive migration credential retirement.

Migration owners may create custom schemas in their customer database. SQL
verification accepts that database `CREATE` privilege only for migration access;
runtime credentials still reject it. The administrative `CREATEDB` role
attribute, temporary-object access, and unsafe owner memberships remain denied.

Existing preview administrator bindings require deliberate rotation to adopt
restricted credentials. Existing table ownership is preserved; an operator may
need to transfer application objects to the stable schema owner before migration
credentials can alter them. A restored branch disables inherited managed logins
before reporting ready; target bindings receive branch-scoped identities.

Gregale checks backend-supported access before reserving a binding and again
during reconciliation. Provider-supplied root-certificate PEM fails closed
until the binding contract can deliver a separate sealed certificate file.
The new privilege and Neon SQL password-recovery behavior require live version
3 qualification before enabling a staging canary.

Neon's consumption-history API maps compute and network transfer directly to
Gregale's `compute_unit_seconds` and `egress_bytes` meters. Neon reports root
and child branch storage, instant-restore history, and snapshot storage as
byte-months normalized to a fixed 744-hour billing month. The adapter multiplies
those values by 2,678,400 to produce Gregale's canonical `storage_byte_seconds` and
`history_byte_seconds` meters only after summing each complete provider window;
it rejects arithmetic overflow rather than recording a wrapped quantity.
The adapter validates returned time boundaries and billing-period coverage,
rejecting gaps, overlaps, duplicate periods/meters, and malformed values.
Zero-valued metrics may be omitted when time coverage is complete. A project
pagination cursor is valid with the exact single-project filter. These rules
follow Neon's [consumption API](https://neon.com/docs/guides/consumption-metrics)
and [unit definitions](https://neon.com/docs/introduction/usage-calculations).
See [ADR-492](adr/492-managed-postgres-consumption-contract.md) before upgrading
an installation with an existing Neon usage ledger.

## Usage collection and admission guardrails

The provider-neutral usage ledger is disabled by default. An operator may turn
it on with the `usage` block in the example configuration, after replacing the
zero-valued caps and rates with approved commercial limits. The collector
imports only complete provider windows and records them idempotently by
database, window, and meter. Enabled policies require monthly caps for compute,
storage, and egress; history is optional because providers may not expose
point-in-time or snapshot storage. Rates use integer millicents per CU-hour,
GiB-hour of storage/history, or GiB of egress.

`managed_postgres_usage_coverage` commits a contiguous completed-window
checkpoint atomically with each window's meter readings. Collection begins in
the window containing database creation and resumes from that checkpoint after
an outage or process restart. Each sweep backfills at most 24 windows per
database; remaining backlog is deferred to the next sweep. Missing advertised
meters or a failed window do not advance coverage. After recovering missing
windows, remaining budget refreshes previously collected windows within the
last three completed policy windows, newest first. With the hourly policy this
replays the last three hours, including corrections across UTC month boundaries.
A database's tail is replayed at most once per policy window: a sweep skips it
while the tail's oldest observation is less than one window old. Neon's
consumption API allows about 50 requests a minute per account, so each database
costs about four requests an hour (one new window, three corrections), and
forward collection keeps priority when the limit is reached.
Newly fetched windows are not fetched again in the same sweep; replay never
precedes established coverage. Newer corrections replace values, including zero,
and older observations cannot overwrite newer readings. Failed replay retains
prior evidence and is reported as deferred. Coverage freshness does not imply
provider settlement; older revisions still require explicit reconciliation.
See [ADR-516](adr/516-managed-postgres-usage-correction-replay.md).

Recovery runs across the known provider-resource fleet before any correction request: one missing
window per eligible database per round, then one correction per database per
round. Work is ordered by the oldest successful observation, with unmetered
databases first and catalog order breaking ties. Durable observations preserve
that preference across collector restarts. Discovery remains paginated; a sweep
retains one work item per discovered database. A failed database is deferred
without stopping recovery for others. This prevents earlier correction replay
or one database's long backlog from consuming all capacity before later
recovery gets a turn. See [ADR-565](adr/565-managed-postgres-fleet-usage-recovery.md).

Neon HTTP 429 responses defer further requests through that provider instance
until `Retry-After` expires (positive seconds or a future HTTP date), with a
one-minute fallback for invalid or absent guidance. Consumption cooldowns cover
the consumption endpoints and leave lifecycle and credential requests available;
general API cooldowns cover both. Deferred calls return unavailable immediately.
The adapter does not sleep or retry mutations. Cooldowns are local, reset on
restart, and do not coordinate other backends or processes sharing the provider
account. Shared request budgets and durable attempt scheduling remain open;
repeatedly failing requests do not advance their successful observation and can
retain priority. Fleet recovery rounds do not establish an account-wide budget.
See [ADR-500](adr/500-managed-postgres-provider-rate-limit-cooldowns.md).

Background sweeps get a budget of their own, so that a 429 never comes from
them. Usage collection, health checks and the cap sweep mark their requests as
background, and the Neon client spaces those requests 200 ms apart: at most 300
a minute per process, whatever the fleet's size.
- Customer actions and the lifecycle reconciler are never paced or queued
  behind them.
- A background request whose deadline passes while it waits is not sent.
- At about 100 databases, the minute-by-minute health checks (three requests
  each) fill that budget. Checks then space out past a minute and the cap
  sweep takes longer; customer requests are unaffected.

The migration does not infer coverage from old ledger rows, because those rows
may contain gaps. Existing databases replay from creation, replacing identical
window keys without increasing totals. Admission stays stale until recovery
reaches the latest completed policy window for every active known provider resource. Provider
history that is no longer available must be reconciled by an operator; it is
never silently skipped. Keep `usage.window_seconds` unchanged for databases
with recorded usage: changing its duration fails closed to prevent overlapping
windows from counting consumption twice and requires an accounting migration.
Enabled policies and ledger writes accept only whole-hour windows dividing a
UTC day: 1, 2, 3, 4, 6, 8, 12, or 24 hours. This keeps complete windows inside
one UTC billing month and avoids provider boundary rounding. Invalid duration
integers are rejected before conversion. Reconcile unsupported existing window
sizes before adopting a different size; there is no automatic prorating.
Known provider resources remain in collection and admission completeness during
provisioning, updating, failure, and deletion. Deletion retains recorded monthly
consumption and a finite accounting endpoint: the policy window containing the
provider-confirmed shutdown, rounded up only when shutdown is inside that window.
The collector waits for an open final window to close, then recovers through that
endpoint and replays its final three-window tail. Every tail window must have an
observation at or after the endpoint plus three policy windows. Admission waits
for the coverage through the endpoint, not for the tail: the tail revises windows
that already have a reading, so it blocks admission only once it is overdue by
`usage.stale_after_seconds` past that deadline. A failed final replay then leaves
admission stale; a newer successful window cannot hide it. With hourly windows a
deletion pauses new databases, restores and resizes until the hour it happened in
has closed and been collected, not for the three hours after
([ADR-20261104143000](adr/20261104143000-managed-postgres-deletion-does-not-wait-for-corrections.md)).

After that bounded evidence is complete, the tombstone needs no provider calls
and never ages into staleness merely because it has been deleted. Restore
children inherit their root's accounting lifecycle and endpoint without duplicate
consumption. Deleting a branch of a live root keeps the root's active freshness
requirement; the branch introduces no separate final-window wait.
Ready counts remain lifecycle counts, so usage can be stale with zero ready
databases. This protects the guardrail; it does not establish final invoice
settlement or qualify Neon history after project deletion. Operators can recover
unavailable history using the audited retained-usage import described below.
Before a provisioning or restore call, the catalog commits a permanent accounting
obligation. If its response is lost, collection can recover the identity after
an active lifecycle lease expires. Deletion discovers and persists identity
before destroying the resource; an absent lookup keeps deletion pending. Legacy
unknown tombstones remain stale because their old timestamps do not establish
provider-confirmed shutdown. Newly reserved resources that never reached provider
I/O can be deleted without an upstream call. An obligation whose provider call is
still running (the database is provisioning, a worker holds its lease, and it was
reserved in the current usage window) does not block admission, so creates on
one account can run in parallel; once the lease lapses or the window closes
without an identity, it blocks as above
([ADR-20261104203253](adr/20261104203253-managed-postgres-in-flight-create-does-not-pause-account.md)). Discovery uses a fleet recovery turn
within the existing per-database request budget.
See [ADR-569](adr/569-managed-postgres-terminal-usage-coverage.md) and
[ADR-581](adr/581-managed-postgres-uncertain-accounting-intent.md).

When enabled, a new database reservation is admitted only if the account has a
complete usage coverage for every provider resource and no unresolved accounting
obligation, with fresh active observations and bounded final correction evidence
for deleted resources and has not crossed its
monthly cost, compute, storage, history (when configured), or egress ceiling. A live
resource created inside the current, still-open window owes no completed window yet,
so its missing first observation does not block; once that window closes it needs
coverage like any other resource. Missing or stale observations fail
closed; an existing named database remains idempotent and can still be
reconciled. The plan's pooled storage, held for a whole billing month, becomes
the canonical byte-second ceiling, and its monthly compute units the
compute-unit-second ceiling; both are intersected with the operator ceilings,
while history, egress, and spend remain operator-configured COGS ceilings. This keeps the
admission path provider-neutral and prevents a plan or provider adapter from
raising the operator's safety budget.

The billing seam emits stable internal line-item codes
(`managed_postgres.compute`, `managed_postgres.storage`,
`managed_postgres.restore_history`, and `managed_postgres.egress`) with
normalized quantities and provider-cost millicents. They are COGS/invoice
mapping inputs only: customers never see provider costs. The only customer
charge is compute overage, which an account turns on itself, or which is on
by default on Scale ([Compute overage](#compute-overage)).

Customers can inspect the current account snapshot with
`GET /v1/account/managed-postgres-usage` (the `usage:read` scope) or
`gregale postgres usage`. The response reports normalized compute,
storage/history, and egress meters, ready-database count, the bundled storage
headroom, and a `guardrail_state` of `disabled`, `healthy`, `stale`, or
`reached`. `fresh=false` is informational for this read surface; admission
continues to fail closed when observations are stale. Provider IDs, provider
rates, internal cost line items, credentials, and connection URLs never appear
in the customer response.

Operators can diagnose stale accounting with
`GET /v1/admin/managed-postgres/accounting/{account_id}` or
`gregalectl billing postgres diagnostics --account-id ACCOUNT_ID --json`. The route
requires an MFA-completed operator session. Pages default to 50 resources, with
`limit` capped at 100 and `after` set to the preceding page's `next_cursor`.
Each page is a current local snapshot; a multi-page read does not freeze the
account. The report reads the catalog and ledger without provider calls or writes.

Each resource includes its accounting root, required/collected ranges, observation
times, lease expiry, and stable stale-admission reasons: `identity_unknown`,
`legacy_identity_unknown`, `coverage_missing`, `window_mismatch`,
`shutdown_unconfirmed`, `coverage_incomplete`, `observation_stale`, or
`final_correction_pending` (the final correction tail is overdue: its deadline,
`correction_required_at`, passed more than `usage.stale_after_seconds` ago).
`final_window_pending` is advisory and leaves the resource non-blocking: a deleted
database owes only the window it was deleted in, which closed less than
`usage.stale_after_seconds` ago. Admission waits for it only while the account's
recorded month is at or above 90% of any monthly ceiling
([ADR-20261115190000](adr/20261115190000-managed-postgres-final-window-headroom-grace.md)).
`latest_window_pending` is advisory in the same way: a live database's only
uncollected window is the one that just closed (the provider publishes an hour's
usage some minutes after it ends), or it was created in that window. A second
uncollected window is `coverage_incomplete` (or `coverage_missing`) and blocks
(amendment 1).
Shared restores use their root's evidence. Unknown
legacy tombstones have no confirmed terminal deadline. A disabled policy reports
no blockers, while retaining identity and coverage metadata. Empty reasons do not
establish budget headroom or final provider settlement. Provider IDs and credential
material are excluded. See [ADR-582](adr/582-managed-postgres-accounting-diagnostics.md).

Operators can repair unavailable historical usage with retained evidence:

```sh
gregalectl billing postgres usage-import --account-id ACCOUNT_ID --file retained-usage.json --json
# Review the costs/coverage; put the returned revision in expected_revision.
gregalectl billing postgres usage-import --account-id ACCOUNT_ID --file retained-usage.json --apply --json
```

Preview makes no provider calls or writes. Apply requires an allowlisted operator
session with a recent MFA step-up (`gregalectl auth login`, then `gregalectl auth step-up`).
The session file contains the opaque `faas_sid` cookie value and must be a private
regular file (mode 0600). It is never saved in the normal CLI token store.
Go SDK callers can use an empty bearer token and a cookie jar on `HTTPClient()`;
other SDK callers must likewise use an operator session for apply.

The JSON input has `import_id` (a UUID preserved across retries), `database_id`,
`evidence_reference`, `evidence_sha256`, `reason`, and `windows`. Each window has
RFC3339 `from`, `to`, and `observed_at`, plus `readings` containing `{ "meter":
"compute_unit_seconds", "quantity": 60 }` entries for **every** meter advertised
by the backend, including explicit observed zeros. Supply normalized integer
quantities, without costs. Windows must be complete, contiguous, aligned to the
configured policy window, and have source observations at or after their end.
Times cannot be in the future or finer than microsecond precision. Submit at most
256 windows and 1 MiB per request. Import shared restores against the accounting
root shown by diagnostics.

Retain and verify the source export's resource identity, completeness, units,
observation time and SHA-256 before normalizing it. The API records the operator's
attestation and does not fetch or authenticate source artifacts. References must
contain no credentials or signed URLs. Preview reports previous/imported costs,
their signed delta, resulting coverage and a revision. Concurrent accounting,
policy or lifecycle changes require another preview. Apply atomically commits
usage, coverage and immutable before/after evidence with the operator, reason,
source reference/hash and price policy. Identical committed requests by the same
actor return their original response; changed requests with the same import ID
conflict. Schema rollback refuses to discard receipts. Final account erasure
cascades them after confirmed resource deletion.

Imports preserve source observation times. They cannot establish missing provider
identities or shutdown, bypass freshness/budget checks, replace newer evidence
with older readings, overlap daily and hourly accounting, or establish final
invoice settlement. See [ADR-583](adr/583-managed-postgres-retained-usage-import.md).

Legacy deleted rows whose accounting identity is unknown need identity and
shutdown evidence before usage recovery. An allowlisted operator can preview
and apply that repair:

```sh
gregalectl billing postgres reconcile --account-id ACCOUNT_ID --file retained-shutdown.json --json
# Review the confirmed shutdown; put the returned revision in expected_revision.
gregalectl billing postgres reconcile --account-id ACCOUNT_ID --file retained-shutdown.json --apply --json
```

The file contains the following fields; replace the illustrative IDs, times,
fingerprint, and digest with verified retained evidence:

```json
{
  "reconciliation_id": "00000000-0000-0000-0000-000000000001",
  "database_id": "00000000-0000-0000-0000-000000000002",
  "backend_id": "primary",
  "backend_fingerprint": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "provider_resource_id": "verified-project-or-branch-id",
  "shutdown_at": "2026-10-01T12:17:00Z",
  "observed_at": "2026-10-02T09:00:00Z",
  "evidence_reference": "retained/provider-shutdown-export",
  "evidence_sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
  "reason": "Repair lost legacy identity using confirmed provider shutdown"
}
```

Confirm the resource's ownership, backend mapping, restore lineage, actual
shutdown, and source observation before submitting. An absent provider lookup
or the catalog's old logical deletion time does not prove shutdown. The API
records the operator's attestation without fetching or authenticating artifacts.
Keep references free of credentials and signed URLs. Requests are limited to
32 KiB; times require microsecond precision or coarser, with observation at or
after shutdown and no future time.

Preview uses the operator read policy and changes nothing. Apply uses the same
recent MFA session policy and private session file as usage import. It accepts
only accountable deleted rows with no provider ID or active lifecycle lease,
and rejects an identity already claimed under the same backend fingerprint.
The preview revision fences concurrent catalog, policy, coverage, and ledger
changes. Preserve `reconciliation_id`, revision, and the exact request for retries
by the same operator; a committed replay returns the original result.

Apply attaches the identity and replaces the logical deletion timestamp with
the confirmed shutdown in one transaction. Its immutable receipt retains both
catalog versions, the old coverage, actor, policy, and evidence reference/hash.
Recorded quantities and costs stay intact. Derived coverage is reset, so the
account remains stale until the collector or retained-usage import establishes
complete history and final correction observations. Shared restore children
continue to use their root's aggregate; import quantities against that root.
Recheck `gregalectl billing postgres diagnostics --account-id ACCOUNT_ID --json` after recovery. A repair
receipt reports the committed repair, not current admission or final invoice
settlement. See [ADR-591](adr/591-managed-postgres-legacy-accounting-reconciliation.md).

Operators with the admin scope and MFA can inspect the same account through
`GET /v1/admin/managed-postgres/usage/{account_id}`. This bounded view adds the
effective normalized safety ceilings and internal millicent COGS line items;
it still omits provider resource IDs, credentials, and connection URLs.

Account deletion is fail-closed until all managed databases reach their
provider-confirmed `deleted` tombstone. A self-service deletion that a live
database blocks returns `409 account_deletion_managed_postgres_databases` with
the number of databases; delete them with `gregale postgres list` and
`gregale postgres delete <database> --purge`, then retry. A database whose
delete is only scheduled still blocks it until the window ends. A non-payment deletion includes the
account's databases and deletes them when the 30-day grace ends
([ADR-20261024150500](adr/20261024150500-account-deletion-includes-managed-postgres.md)). The final GDPR deletion transaction
then removes usage, binding, and database tombstones before deleting apps and
the account, so a stale catalog row cannot block deletion or remain after the
account is gone. Lifecycle actions emit audit events without credentials,
connection strings, or provider IDs.

The adapter contract is based on Neon's maintained
[v2 OpenAPI specification](https://neon.com/api_spec/release/v2.json). A live
qualification run against an isolated organization is still required before
enabling provisioning.

## Compute caps on running databases

Admission only stops new work. A running database is held to its account's
monthly compute ceiling by apid's cap sweep
([ADR-20261025094915](adr/20261025094915-managed-postgres-compute-caps-on-running-databases.md)).

After each usage sweep, apid runs one enforcement sweep. Only one apid at a
time runs the two, under the `managed-postgres-usage-sweep` session advisory
lock: replicas would otherwise send duplicate provider requests and overwrite
each other's quota writes. Each write reads the project first and rewrites the
whole quota. A replica that cannot take the lock skips that tick.

- The ceiling is the plan's monthly compute allowance (`pkg/api/managed_postgres.go`),
  capped by `usage.max_monthly_compute_unit_seconds`.
- The account's use is the ledger, which still counts databases deleted this
  month, plus each Neon project's compute in Neon's consumption report since
  the ledger last collected it, the open hour included. The report is current
  to about a minute.
- Each Neon project gets `settings.quota.compute_time_seconds` set to its
  `compute_time_seconds` counter plus what the account has left. A restore is
  a branch inside its source's project, so the two share one quota.
- Neon checks a quota only when that counter moves. In production it moved
  15, 86 and 52 minutes apart under continuous use, so the quota is only a
  backstop. The sweep stops the databases itself
  (ADR-20261025094915 amendment 2026-11-05): when nothing is left, when the
  subject is inactive, or when a database is past its plan, it holds each
  ready or failed database's compute, as the delete grace period does. Neon
  suspends the compute and refuses new connections. When room returns, the
  next sweep releases the hold, and the next connection wakes the compute.
  A busy account can overshoot its ceiling by its databases' largest sizes
  for one sweep, about five minutes.
- When nothing is left, every quota equals its project's counter. A cap never
  deletes a database.
- A database being created or changed is held or released by the first sweep
  after it settles. One in its delete grace period is not in the sweep, so a
  cap never releases a deletion hold.

`FAAS_MANAGED_POSTGRES_CAP_ENFORCEMENT` selects the mode:

- `shadow` (the default) logs `managed postgres compute cap (shadow)` with the
  quota it would set and `managed postgres compute hold (shadow)` with each
  hold it would place or release, and writes nothing.
- `on` writes the quotas, and requires the usage ledger.
- `off` does nothing.

Quotas and holds written earlier stay on the projects in every mode, so
switching to `off` or rolling back never lifts a suspension.

Customers see the cap in `GET /v1/account/managed-postgres-usage` and
`gregale postgres usage`:

- `compute_allowance_unit_seconds`
- `compute_ceiling_unit_seconds`
- `compute_cap_state`: one of `healthy`; `warning` (at 80% of the allowance);
  `overage` (past the allowance with overage on, once the overage setting
  ships); or `suspended`, which is reported only while enforcement is `on`.

The state is judged from the ledger, which can trail Neon by up to two hours.
`guardrail_state` is unchanged; it still describes admission of new work.

### Compute overage

`GET` and `PUT /v1/postgres/overage` read and set a paid account's overage
choice, `{"enabled": true|false}`:

- Off is the default on Hobby and Pro, and the databases are suspended at the
  allowance. On Scale it is on until the account turns it off
  (`api.ManagedPostgresPlanLimits.OverageOnByDefault`), so a busy production
  database does not stop mid-month. An explicit choice either way is kept.
- On, they keep running until twice the allowance (the ceiling), then are
  suspended.
- A suspended, abuse-held or pending-deletion account's databases are
  suspended whatever their usage, as its apps are stopped. Their data is kept,
  and the next cap sweep after the account is reactivated resumes them
  ([ADR-20261025094915 amendment](adr/20261025094915-managed-postgres-compute-caps-on-running-databases.md)).
- Compute above the allowance costs $0.2331 per CU-hour
  (`api.ManagedPostgresOverageMillicentsPerComputeUnitHour`): Neon Scale's
  $0.222 plus 5% ([ADR-20261102072425](adr/20261102072425-managed-postgres-overage-at-provider-price-plus-5.md)).
  It is charged only past the allowance and only up to the ceiling, so a
  month of overage costs at most one allowance: $5.83 on Hobby, $17.48 on
  Pro, $46.62 on Scale. It appears on the next invoice as its own line.
- With overage on the storage pool doubles. Storage held past the plan's pool,
  averaged over the UTC month, costs $0.50 per GiB-month
  (`api.ManagedPostgresStorageOverageMillicentsPerGiBMonth`). At most one more
  pool is charged a month: $0.50 on Hobby, $2.50 on Pro, $10 on Scale. It is
  part of the same charge. A month that charged storage keeps charging it
  after overage is turned off, so the month's total never drops.
- Free accounts get `403 managed_postgres_not_in_plan`.

The charge does not count toward the account's spend cap: the overage
setting has its own ceiling.

apid delivers the charge after each compute cap sweep
([ADR-20261031110037](adr/20261031110037-managed-postgres-overage-invoicing.md)):

- It charges subjects that reached their allowance in the month (the
  `allowance` cap event) with overage on at the time, or turned on later,
  subjects with overage on (for storage past the pool), and subjects already
  charged in the month.
- The month's total is cumulative. Each step sends only the difference from
  the last delivered total, keyed by that total, so a retry is a duplicate,
  never a second charge.
- A step is reserved in `managed_postgres_overage_pending` before it is sent
  and recorded with the reservation cleared in one transaction. A step that
  was sent but not recorded, after a failed write, a crash or a second apid,
  is sent again unchanged rather than replaced by a new one, so the provider's
  duplicate holds exactly what is recorded and usage that grew meanwhile is
  charged by the next step
  ([ADR-20261101143527](adr/20261101143527-billing-settles-free-hours-and-reserves-postgres-steps.md)).
- For seven days after a month ends
  (`api.ManagedPostgresOverageCloseWindow`), late provider usage windows still
  add to that month.
- Compute and storage allowances follow the largest plan recorded for the
  billed month. The current plan also counts during the month in progress;
  a later downgrade cannot turn a closed month's included usage into overage.
  Compute also preserves any larger allowance recorded by a cap event.
- A closed month with usage but no recorded plan history is deferred and
  reported as a billing failure, rather than priced using today's plan.
  An already reserved charge step is still retried unchanged.

Delivery is off until an operator sets `FAAS_POLAR_MANAGED_POSTGRES_BILLING_MODE`
to `shadow` (record each step, send nothing) or `live`, with
`FAAS_POLAR_MANAGED_POSTGRES_BILLING_FROM` (a UTC month) and
`FAAS_POLAR_MANAGED_POSTGRES_METER_ID`. That meter sums
`metadata.charge_millicents` for the event `faas_managed_postgres_usage`, and
each paid product carries a metered price of $0.00001 per unit on it.
Receipts live in `managed_postgres_overage_deliveries`. Charges need cap
enforcement on, because the cap sweep records the `allowance` event.

Restore history and snapshot storage past the plan's included history (its
storage pool) are charged on the same step from
`FAAS_POLAR_MANAGED_POSTGRES_HISTORY_BILLING_FROM` (a UTC month;
ADR-20261123062111). Until then, or while it is empty, nothing is charged
(at debug level apid logs `managed postgres restore history not billed yet`
with what each subject would have been charged). Before setting it, compare
a whole month of the ledger's `history_byte_seconds` and
`snapshot_byte_seconds` with Neon's invoice. Set it to a month that starts
after the release reached production: windows recorded before the release
hold snapshot storage in `history_byte_seconds`, which would bill it at the
restore-history price. The event metadata carries the history and snapshot usage,
the included history, the billed byte-seconds and both prices.

The setting is the `postgres-overage` capability, at maturity `ga` since
2026-11-22 (ADR-20261031110037 amendment 2026-11-22). Access still follows its
`postgres_overage` platform flag: an account the flag does not enable reads as
off, and the route answers as unknown.

The choice is stored per usage subject in `managed_postgres_account_overage`:
the organization when it owns resources, else the namespace. The usage
ledger, the compute cap sweep and admission of new databases all read it.
Withdrawing the capability makes every stored choice read as off again.

The environment-clone and pipeline workers admit new databases without
overage, so they apply the plain allowance.

A sweep skips an account, without failing it, when its provider has no quota
support, or when the provider's consumption period does not start within an
hour of the UTC month start. Metrics:

- `apid_managed_postgres_cap_accounts{state}`
- `apid_managed_postgres_cap_quota_decisions_total{outcome}`
- `apid_managed_postgres_cap_held_databases`
- `apid_managed_postgres_cap_hold_decisions_total{outcome}`, where `outcome`
  is `held`, `released` or `shadowed`
- `apid_managed_postgres_cap_last_sweep_timestamp_seconds`
- `apid_managed_postgres_cap_enforcement_mode{mode}`
- `apid_managed_postgres_egress_quota_decisions_total{outcome}`: the Neon
  `data_transfer_bytes` quota the sweep sets at each database's egress hold
  as a backstop (ADR-20261110160000 slice 4); `outcome` is `applied`,
  `shadowed`, `unchanged` or `failed`

### Qualifying compute caps

`on` refuses to start without a compute cap qualification, read from
`FAAS_MANAGED_POSTGRES_CAP_QUALIFICATION_PATH`. It must be made against a
configured backend's ID and fingerprint, with every check passed and complete
evidence. Produce the qualification in staging with the same environment as a
live provisioning qualification (`FAAS_ENVIRONMENT=staging`,
`FAAS_MANAGED_POSTGRES_QUALIFY_LIVE=true` and a disposable
`FAAS_MANAGED_POSTGRES_QUALIFY_RESOURCE_ID`):

```bash
managed-postgres-qualify --compute-cap > compute-cap-qualification.json
```

The run creates a disposable database, probes it, and deletes it. The probe
checks what enforcement relies on (ADR-20261025094915 amendment 2026-11-05):

1. Neon's consumption period starts within an hour of the UTC month start.
2. The consumption report is current. The probe keeps the compute active for
   12 minutes and reads the report, open hour included, 3 and 11 minutes in.
   It must grow between the two readings by the compute's size times the
   time between them. The ratio, `compute_unit_ratio_permille`, must be at
   least 800 and at most the largest-to-smallest size ratio plus a quarter,
   so the sweep and the ledger count the same compute-unit seconds.
3. The hold stops the compute: once held, it suspends and a new connection
   is refused; once released, the next connection wakes it.
4. A quota write leaves `logical_size_bytes` as it was.

The probe takes about 20 minutes, and the run defaults to a 120-minute
timeout (`FAAS_MANAGED_POSTGRES_QUALIFY_TIMEOUT` overrides it). It does not
wait for Neon to enforce a quota: Neon checks one only when its project
counter moves, which can take over an hour. The artifact is version 2, and
`on` refuses version 1.

The command exits non-zero, and `on` refuses the file, if any observation
fails. The file is separate from the provisioning approval on purpose: an
older apid decodes that approval strictly. Re-run it after a Neon plan or API
change. A shadow week whose logged quotas and holds match the ledger then
completes ADR-20261025094915 decision 10.

### Storage pool

A plan's storage is pooled per account (ADR-1430), but each database may grow
to its own spec limit, so an account with several databases could store more
than its pool. The same sweep also works out, for each Neon project, the
`settings.quota.logical_size_bytes` that keeps the usage subject inside its
pool (decision 9):

- The pool is the plan's storage limit, or twice it with overage on.
- What remains is the pool minus the subject's current logical size.
- Neon applies the limit to each branch of a project, not to their total. A
  restore is a branch in its source's project, so the limit is set so that
  the project's branches together can grow by at most what remains. A project
  with one database gets its size plus what remains.
- The limit is never above the smallest spec limit among the project's
  databases, and never zero, which is no limit to Neon.
- At the pool, writes that would grow a database fail; reads, deletes and
  `VACUUM` keep working. Nothing is suspended or deleted.

`FAAS_MANAGED_POSTGRES_STORAGE_CAP_ENFORCEMENT` selects the mode:

- `shadow` (the default) logs `managed postgres storage cap (shadow)` with the
  limit it would set, and writes nothing.
- `on` writes the limits that changed, and requires a storage pool
  qualification (below). A limit the pool lowered reads as the database's
  spec everywhere apid compares the two, so it is not `spec_mismatch`.
- `off` does nothing.

Limits written earlier stay on the projects in every mode, so switching to
`off` or rolling back never lifts a write block. A limit is rewritten when it
moves by at least 1/64 of the pool (at least 1 MiB), or when it starts or
stops blocking a branch.

The storage pass is counted apart from the compute sweep: a subject it cannot
observe is logged and counted as `failed`, and never marks the compute sweep
stale or holds back a compute cap email. Metrics:

- `apid_managed_postgres_storage_cap_accounts{state}`
- `apid_managed_postgres_storage_cap_limit_decisions_total{outcome}`
- `apid_managed_postgres_storage_cap_enforcement_mode{mode}`

### Qualifying the storage pool

Neon's documentation disagrees on what happens at the limit: the API reference
says writes fail and the compute keeps running, while the consumption-limits
guide says the compute is suspended. Storage `on` refuses to start without a
qualification that settles it, read from
`FAAS_MANAGED_POSTGRES_STORAGE_CAP_QUALIFICATION_PATH`, made in staging with
the same environment as the compute cap qualification:

```bash
managed-postgres-qualify --storage-cap > storage-cap-qualification.json
```

The run creates a disposable database, probes it, and deletes it. The probe:

1. Writes about 2 MB and waits for Neon to report the branch's size growing.
2. Sets the limit to that size, then retries a growing write until Neon
   refuses it with its size-limit error (`53100`). A refused connection does
   not count.
3. Checks that reads work and, for a minute, that the compute is never
   reported suspended.
4. Raises the limit by 1 GiB and retries the write until it succeeds.
5. Checks that the compute quota did not change, and puts the original limit
   back.

The command exits non-zero, and `on` refuses the file, if any observation
fails. If the compute is suspended at the limit, the pool would stop
databases rather than block writes, and must not be turned on as specified.

### Restore history limit

Restore history is billed only with overage on
([ADR-20261123062111](adr/20261123062111-managed-postgres-restore-history-billing.md)).
For a subject with overage off, the cap sweep bounds it instead (D2):

- The limit is twice the subject's included history (its plan's storage
  pool) held for Neon's 744-hour month. Restore history and snapshots count
  together, from the usage ledger.
- Past it, every ready database of the subject keeps a 24-hour restore window
  (`history_retention_seconds` on its Neon project). Neon drops older
  history, so the cost stops growing. Writes, reads and data are untouched.
- The next month's usage starts under the limit, and overage on never
  limits, so the next sweep after either writes the spec's window back.
  History dropped while limited stays dropped.
- A restore to a point older than the limited window is refused before a
  target is reserved, with the reason. `gregale postgres usage` and the usage
  API report `history_state: limited` (or `normal`) only while the limit is
  `on`.
- The 24-hour window reads as the database's spec wherever apid compares the
  two, so it is not `spec_mismatch`. A window that is neither the spec's nor
  the limited one is drift: the pass logs
  `managed postgres restore window differs from its spec; history limit leaves it`
  and does not touch it.

`FAAS_MANAGED_POSTGRES_HISTORY_LIMIT` selects the mode:

- `shadow` (the default) logs `managed postgres history limit (shadow)` with
  the window it would set, and writes nothing.
- `on` writes the windows that changed and logs
  `managed postgres restore window limited` or `... restored`.
- `off` does nothing. Windows written earlier stay; set `on` again, or write
  the spec's window back by hand, to lift them.

Before `on`: release the `postgres-overage` capability, because turning
overage on is a limited customer's way back, and read a month of shadow
logs.

The first sweep in `on` that shortens one of a subject's windows records the
month's row in `managed_postgres_history_limit_notices` and emails the
account once that month, through the same path as the compute cap emails:
the platform mailer while the runtime flag
`managed_postgres_notice_email_enabled` is on, retried each sweep for a day
until sent. It names the time the window was shortened, the
restore points before it that are gone, the 1st on which the window grows
back, and `gregale postgres overage set on`. A subject whose spec window is
already 24 hours or less loses nothing and gets no email; an organization
subject gets none yet, like the other cap emails.

### Databases past a lowered plan

A downgrade the customer asks for is refused while their databases do not fit
the target plan. A plan can also drop without that check: a subscription ends
and the account falls to Free, or the plan changes in the billing portal or by
an operator. The compute and storage caps follow the new plan at the next
sweep. The same sweep suspends the databases the plan no longer includes
([ADR-20261102125208](adr/20261102125208-managed-postgres-databases-past-a-lowered-plan-are-suspended.md)):

- The subject's databases rank oldest first. A database ranked past the
  plan's database limit, or in a service class the plan does not include, is
  past the plan.
- A restore holding the restore slot, a deleting database and one without a
  provider resource are not ranked.
- A database past the plan has its project's compute quota held at its own
  use, so Neon suspends it and it cannot start. Its data, credentials,
  bindings and restore history stay, and its storage still counts toward the
  pool.
- A project that also holds a database inside the plan (a restore inside its
  source's project) is left running and logged as shared.
- Each sweep recomputes the set. Once the subject fits (an upgrade, a deleted
  database, or a resize to an included class), the next sweep restores the
  ordinary quota.
- A database that stays past the plan for 30 days
  (`api.ManagedPostgresPlanExcessDeleteAfter`, counted from its first
  suspension) is deleted
  ([ADR-20261110184700](adr/20261110184700-free-plan-includes-no-managed-postgres.md)):
  the sweep revokes its bindings and schedules its delete through the delete
  grace period, so the owner can still recover it for 7 days. Fitting the
  plan again clears the clock. A suspended, abuse-held or deleting account's
  databases are never deleted this way.

`FAAS_MANAGED_POSTGRES_PLAN_EXCESS_ENFORCEMENT` selects the mode:

- `shadow` (the default) logs `managed postgres plan excess (shadow)` for each
  project it would suspend, and writes nothing.
- `on` writes the quota, only while `FAAS_MANAGED_POSTGRES_CAP_ENFORCEMENT` is
  `on` too; it logs `managed postgres plan excess suspended` when it does.
- `off` does nothing.

`FAAS_MANAGED_POSTGRES_PLAN_EXCESS_DELETE` selects the deletion pass. It acts
only on databases the sweep suspends, so only while both modes above are `on`:

- `shadow` (the default) logs `managed postgres plan excess due for deletion
  (shadow)` for each database past its 30 days.
- `on` deletes them and logs `managed postgres plan excess delete scheduled`.
  The suspension email then names the deletion date, and a database is
  deleted only once the date its queued email named has come. A suspension
  mailed earlier without a date, or never mailed, starts again when `on`
  first sees it, so its owner gets a full 30 days' notice. A week before the
  date (`api.ManagedPostgresPlanExcessDeleteReminder`) the sweep queues one
  reminder naming the same date (ADR-20261110184700 amendment 2026-11-12).
  apid refuses `on`
  unless `FAAS_INTERNAL_MAIL_MANAGED_POSTGRES_PLAN_EXCESS_OUTBOX_ENABLED=1`
  and the producer outbox are on. Turn it on only once every apid runs the
  release that added it: an older apid cannot read that email's payload.
- `off` does nothing.

While it is `on`, `GET /v1/postgres/databases` and the read show
`plan_excess` (`database_limit` or `service_class`) on each such database, as do
`gregale postgres list` and `get` and the dashboard. With
`FAAS_INTERNAL_MAIL_MANAGED_POSTGRES_PLAN_EXCESS_OUTBOX_ENABLED=1` on apid and
maild, the account that owns each suspended database is mailed once per
suspension ([internal mail](ops/internal-mail.md#managed-postgresql-plan-excess-notices)).
Turn both on in the release that publishes this. Metrics:

- `apid_managed_postgres_plan_excess_databases`
- `apid_managed_postgres_plan_excess_scopes{state}`, where `state` is
  `suspended`, `shadowed` or `shared`

## Restore-to-new-database safety

The control plane exposes restore as a new logical database intent. A restore
requires a ready source, a point in time inside its configured restore window,
and a new target name. The source database and its bindings are never changed;
the target receives its own provider resource and can be bound explicitly
after it is ready. The source database ID, provider resource identity, and
requested timestamp are written before provider I/O so an expired worker lease
can resume the same restore instead of creating a second target.

Neon's adapter implements this using a deterministic point-in-time branch in
the source project. The opaque target ID is encoded inside the adapter as
`project_id/branch_id`; the provider-neutral catalog never interprets that
format. Credentials, inspection, usage, and deletion route to the branch.
Neon reports consumption at project scope rather than per branch. With usage
guardrails enabled, Gregale therefore collects that project aggregate once
against the source database and skips direct usage collection for every restore
descendant. Descendants share the root source's coverage; a source with missing
windows keeps its targets stale. This keeps account-level COGS ceilings effective without claiming
per-target usage isolation; the usage collector exposes skipped descendants as
`included_in_source` rather than as independently metered databases. Providers
that can meter restores independently may instead declare that capability.
Neon stops reporting a deleted project at the last hour that closed before the
deletion, and may report nothing for the hour a project was created in when it
was created in that hour's last seconds. The collector settles such a final
hour, or a first hour the database was created in the last ten minutes of, at
zero once the provider has published the hour for another database on the same
backend, or three hours after it closed when no other database exists there.
Other hours, a first hour the database spent longer in included, always wait
for a report. Neon bills from the same consumption data, so the hour is
zero on both sides; the correction tail asks again, and a late report replaces
the zeros. The collector exposes these databases as `settled_unreported`.
If a create response is lost, branch-name discovery recovers the accepted
branch without a second POST. Deleting a restore target removes only its
branch. A source with an active restore descendant can be deleted
([ADR-20261103091657](adr/20261103091657-managed-postgres-existing-databases-outlive-approvals-and-config-changes.md)):
- its undo window runs as usual;
- its purge then keeps the project, holds it, and leaves the row in `deleting`
  with `last_error_code` `restore_copies_remain`;
- an hourly retry deletes the project once no undeleted descendant remains.

Past the undo window it no longer counts toward the owner's database limit;
its usage, which includes the descendants', is still metered. Cutover remains
an explicit binding operation; restore never silently rewires an app.

## Restore cutover preparation and verification

After restoring to a ready target, stage every runtime and migration binding
for one app and scope, then request SQL verification:

```sh
gregale postgres cutover prepare orders orders-copy api --env production
gregale postgres cutover get CUTOVER_ID
gregale postgres cutover verify CUTOVER_ID
gregale postgres cutover get CUTOVER_ID
```

Preparation and verification are asynchronous. `prepared` means target
credentials are privately sealed. `verified` means the control plane successfully
authenticated each staged credential and checked database identity, PostgreSQL
version, and role ACLs in a read-only transaction. `verification_fresh` requires
every member's evidence to be no older than five minutes. Request `verify` again
to refresh it. These checks do not prove application VM reachability, data
correctness, or application compatibility.

To inspect the remaining activation blockers, send
`POST /v1/postgres/cutovers/{id}/preflight`, then poll
`GET /v1/postgres/cutovers/{id}/preflight`. The request starts `pending` and
finishes `blocked`, with affected source binding IDs, target and binding checks,
credential verification findings, and the remaining runtime safety requirements.
Manage scope is required to request a check; read scope can inspect it.

Preflight requests survive control-plane restarts and work while provisioning is
disabled. Repeating a pending request preserves its revision; requesting a
completed check starts a new revision. Findings describe the catalog at
`checked_at`. Inspect `stale` and `expires_at` before relying on those findings;
positive fields remain historical after expiry or cutover changes. An HTTP
idempotency replay returns the original response; use GET for latest progress.

Completed checks include `runtime_drain`, a historical observation of the existing
scheduler drain plan. It reports captured workload counts and each instance's
deployment, scope, mode, retirement state and blocker. `not_fenced` means admission
has not been fenced; `missing` means no drain plan exists. These checks initiate
neither operation. A `stopped` instance without a matching native retirement
receipt remains pending. Unsupported workloads retain specific blockers.

GET also checks current runtime authority and receipts. Changes mark the saved
report `stale`; request a new preflight to refresh its counts and findings.
Reports created before runtime observations were supported require a new check.
`catalog_retired` covers only the captured instance catalog and does not establish
complete writer isolation, SQL-session drainage or permission to switch bindings.

Completed reports also include `source_sessions`, a historical observation of
an explicitly requested internal SQL fence. It reports connection-admission
closure, selected database count, active sessions, prepared transactions and
unselected database count. Missing requests, incomplete coverage, failed refresh
and expired evidence retain specific blockers. GET marks the report stale after
SQL evidence changes; request a new preflight to refresh the saved findings.
Database names, OIDs and private ownership tokens are never returned. Preflight
reads the durable journal and makes no provider calls.

`source_sessions.writer_isolation` adds the SQL writer inventory and optional
provider evidence. Client, background, replication and unknown backend counts
cover the observed source cluster; hidden or unrecognized backend types remain
unknown and prevent confirmation. `catalog_matches` compares the complete native
catalog with an immutable original fingerprint. Detected drift is permanent for
the operation, including when settings later return to their original values.
Cancellation and a new cutover are required to establish a new baseline.

An unchanged fingerprint and zero counts do not prove future isolation.
`confirmed` additionally requires fresh provider evidence that a durable guard
covers database creation/replacement and all write paths across the dataset's
endpoints. Its expiry also bounds the parent report. This is an internal provider
contract, not deployed-provider qualification or permission to activate. Neon
currently lacks that stronger guarantee and remains blocked; its SQL inventory
is diagnostic. Preflight never acquires these guards. Private owner tokens,
catalog fingerprints and provider receipts remain in the operational journal.
See [ADR-1335](adr/1335-managed-postgres-source-writer-isolation.md).

`activation_allowed` is always false. Preflight does not install admission
fences, drain writers, publish credentials or resume workloads. See
[ADR-1333](adr/1333-managed-postgres-activation-preflight.md).

Preparation, verification and preflight keep bindings on the source. The cutover API has
no activation operation. Only a rollback that restores the database activates its
own cutover: it fences and drains the app, then moves the bindings in one
transaction, and the cutover becomes `activated`, which is final. It accepts the
loss of writes made after the restore point, so it does not need the writer
isolation above; see [Rollbacks that restore the database](releases.md#rollbacks-that-restore-the-database)
and [ADR-20261023181931](adr/20261023181931-rollbacks-that-restore-the-database.md).
For other cutovers, both databases and the selected source bindings stay pinned until
`gregale postgres cutover cancel CUTOVER_ID` finishes revoking every staged role.
Cancellation and status remain available when provisioning is disabled. Required
host age/HMAC keys must remain available while envelopes are staged; cancel and
reprepare before retiring those keys. See [ADR-465](adr/465-managed-postgres-cutover-verification.md).

An internal, durable app-wide admission fence
([ADR-466](adr/466-managed-postgres-cutover-admission-fence.md)). It requires fresh
verification and blocks new instance admission and running-state publication,
including worker, job, mirror, and warm-pool paths. It persists through retries
and credential verification refresh, and completed cancellation releases it.
Release, manual and command-cron task claims and command dispatch also honor this
barrier. Queued tasks wait, subject to their usual start deadlines; a task fenced
during restoration is destroyed before command dispatch and records
`database_cutover_fenced`. VM destruction now cancels
and waits for boots already inside vmmd, including snapshot restores and task VMs.
On nodes configured with the authoritative control-plane DB URL, vmmd also
checks this durable fence inside the registered boot flight before allocating
resources. Delayed boot RPCs must read the fence again, including after a daemon
restart. Warm and migration resume/capture operations use the same admission check
and destruction join. Default-local nodes honor a configured `db_url` or
`FAAS_VMMD_DBURL`; DB-less nodes cannot participate in cutover drains.

Internal scheduler plumbing can now explicitly request retirement of one fenced
VM incarnation and persist a native drain receipt ([ADR-993](adr/993-managed-postgres-cutover-drain-receipts.md)).
The frame pins its cutover, fence timestamp, app owner/revision, deployment, node,
instance and wake ID. vmmd holds authoritative database locks while joining boot
and stopping the original native generation. Process exit and resource cleanup
must both be confirmed in the host journal. schedd commits the receipt with the
terminal state before releasing capacity. Lost replies, failed cleanup and
failed database writes leave work pending for bounded recovery. Missing journal
records, DB-less/legacy hosts, changed ownership and migrated lineage fail closed.
These per-instance receipts do not prove all app writers, cached routes or
external SQL sessions stopped. Complete writer coverage and customer activation
remain pending, as does physical native KVM qualification for this step.

An explicit internal scheduler request can now capture a durable app-instance
drain plan across every deployment, scope and mode
([ADR-1153](adr/1153-managed-postgres-durable-drain-plans.md)). Capture and native
member reservations commit atomically under the current owner and admission
fence; the existing bounded recovery worker resumes the same members after
restart. The atomic inventory limit is 512 members. Empty or oversized catalogs
queue no partial drain. Parked, undispatched, migrated, private qualification,
unsupported-kind and incomplete-identity members remain visible blockers.
While the plan's epoch is current, catalog guards reject late instance insertion,
incarnation changes and deletion without a matching native receipt. Confirmed
retirement evidence survives ordinary terminal retention. Completed cancellation
releases the catalog fence along with the existing admission barrier.

Read-only plan status reports each member and its pending, retired or blocked
condition. `catalog_retired` requires matching native receipts for the entire
captured catalog and current ownership/fence authority. It does not prove
external SQL-session isolation, empty host inventory, route convergence or
permission to publish target credentials. Prepare/Verify do not create plans;
there is still no customer activation operation. Production provisioning and
customer cutover activation remain disabled.

An explicit internal controller can reserve a durable source SQL connection
fence after the complete native catalog has retired
([ADR-1334](adr/1334-managed-postgres-cutover-source-fences.md)). It requires
fresh credential verification, independently recorded dataset identity and
exclusive source bindings for the selected app/scope. Private maintenance and
operation owners, the exact database selection and possible close dispatch are
persisted before provider I/O. Recovery observes the same operation after lost
replies or restart. Existing sessions and prepared transactions remain visible;
the controller does not forcibly terminate them. Clone and cutover fences cannot
hold the same source dataset concurrently.

Cancellation retains the source pin and admission fence until SQL cleanup is
confirmed. Once close dispatch is possible, an authenticated remote terminal
tombstone must fence delayed requests before the local hold is released. Cleanup
and observation continue with provisioning disabled. Maintenance owners persist
for reuse. `selected_databases_drained` describes the frozen selection at the
observation time; stronger writer isolation requires separate provider evidence
and qualification.
There is no customer SQL-fence endpoint, and activation remains disabled pending
complete isolation, route convergence, snapshot invalidation and controlled
publication/resume qualification.

See [ADR-468](adr/468-managed-postgres-vmmd-admission.md). Teardown now retains
live and failed-boot ownership until process exit and cleanup are confirmed;
concurrent stops wait, failed cleanup blocks reuse, and Destroy can retry the
original resources ([ADR-469](adr/469-managed-postgres-confirmed-teardown.md)).
Scheduler watchdog, liveness, OOM, operator restart and pressure-recycling paths
also retain their resident state, admission and host-port ownership when Destroy
fails; a schedd restart rebuilds those reservations. Read failures and state races
cannot free another operation's resident capacity
([ADR-470](adr/470-managed-postgres-scheduler-teardown-accounting.md)). Remaining
boot/migration cleanup paths need further work. Liveness and workload OOM reports
now persist on vmmd and retry failed delivery/cleanup; schedd distinguishes
acceptance from applied outcomes, including across-node relays. Source node
binding refuses reports delayed past a completed migration
([ADR-471](adr/471-managed-postgres-failure-report-redelivery.md)).
This proof is local to the running daemon. Crash recovery, all-node
capability/ownership checks and durable drain receipts remain pending.
Operators must keep `/var/lib/faas/vmmd-failures` on persistent storage. Pending
report logs include instance ID, kind, attempt and retry delay; a growing backlog,
unsupported RPC, missing durable row or persistence error needs investigation.
Committed reports survive process exit. A recovered report with unknown Manager
ownership stays pending until guest inventory is reconciled; do not delete the
spool or treat a cold instance row as fleet teardown proof.

Linux vmmd now inventories surviving Firecracker/jailer processes, links,
namespaces and jails before allocating prepared networks or serving RPCs. It
quarantines observed allocator slots and rejects boot/stop/resume requests for
their instance IDs ([ADR-472](adr/472-managed-postgres-restart-resource-quarantine.md)).
Startup logs report the observed slot, instance and process counts. An incomplete
required inventory fails startup. Quarantine persists for that Manager's lifetime;
even a later orphan sweep does not release those slots. Reattachment, durable
resource cleanup and resumed report delivery remain pending. Investigate through
the owning vmmd and scheduler; an observed quarantine is not a drain receipt.
The internal nested-node [diagnostics](ops/evidence/20261002-managed-postgres-restart-quarantine/README.md)
cover real guests with UUID, builder-prefixed and compact IDs; supported native
lifecycle acceptance remains pending.

Linux vmmd also commits lease intent before creating new resources and records
kernel boot ID, PID and process start ticks before guest boot returns
([ADR-473](adr/473-managed-postgres-resource-intent-journal.md)). Keep
`/var/lib/faas/vmmd-resources` on persistent storage alongside the failure outbox.
The generated service provisions it with mode 0700. A `resource_journal_dir`
TOML override requires a private, writable persistent directory and an existing
parent hierarchy; provide any necessary service filesystem permissions.
vmmd also reads tmpfs copies of the records from `/run/faas/vmmd-resources`
(`resource_journal_volatile_dir`), which hold each record's newest version on
the current boot. With `resource_journal_volatile_writes` on, writes for
resources a reboot destroys go only to those copies and skip the disk fsync
([ADR-20261026113920](adr/20261026113920-resource-journal-volatile-tmpfs.md)).
Turn it on only where the rollback target is that release or later.
Unknown versions, corrupt records, another journal writer or persistence errors
fail closed. Live cleanup retires a record only after physical cleanup is confirmed,
and commits removal before releasing the slot.

Startup logs include `journal_records` and `journal_process_matches`. Guest and
ambiguous journal records hold their slot and instance ID, even without a visible
guest or when process provenance differs. A matching process still does not authorize
adoption, recovered report application or teardown by a replacement Manager.
Verified restart cleanup and complete namespace incarnations remain pending;
do not delete records to reclaim capacity or treat them as durable drain receipts.
The nested-node [journal diagnostics](ops/evidence/20261002-managed-postgres-resource-journal/README.md)
passed the real guest checkpoint/reopen regression and three leak checks.
Native lifecycle and filesystem power-loss qualification remain pending.

Version-2 records additionally persist temporary materialization/reflink intent
and image-bind provenance ([ADR-474](adr/474-managed-postgres-resource-assets.md)).
Intent precedes creation or source chmod; inode checkpoints precede copying or
mounting. Bind records include the target placeholder, source/original mode,
read-only policy and vmmd mount namespace plus mount ID. The running owner
refuses observed file/mount replacements and retains failed cleanup or fsync for
retry. Shared sources keep their permissions until the final owned reference
can restore and fsync them; unknown journal owners protect those permissions.
Version-1 records remain conservative observations, and older binaries reject
version 2. This does not authorize replacement-daemon cleanup or adoption.
Child TUN, loop/parent mounts, jail-local links/copies, snapshot publication and
complete jail/network namespace incarnations are not covered by this asset list.

Version-3 records add the instance/inner jail directories and named nsfs binding
observations ([ADR-475](adr/475-managed-postgres-resource-placement.md)). Intents
precede mkdir/namespace creation; checkpoints precede staging and policy setup.
The running owner refuses changed directory or namespace bindings, checks for
remaining jail mounts, and retains failed retirement for retry. Prepared alias
transfer preserves the namespace inode and captures its new mount ID before
policy retarget or guest launch. ADR-477 adds durable handoff intent;
complete resource incarnations and verified restart cleanup remain pending.
These observations do not grant a replacement daemon lifecycle ownership.
The final nested-node [asset diagnostics](ops/evidence/20261002-managed-postgres-resource-assets/README.md)
passed 31 selected top-level tests and three leak checks. Native lifecycle and
filesystem power-loss qualification remain pending.

Version-4 assets record host-veth creation addresses, interface indices and vmmd's
boot/network namespace context ([ADR-476](adr/476-managed-postgres-resource-links.md)).
Intent precedes atomic tagged creation; checkpoints precede topology changes.
Ordinary/prepared cleanup preflights all host links, deletes by checked index and
retires their records before namespace deletion. Renamed or foreign links retain
the slot. Live private-link replacement uses the same fence, including failed
attachments not yet published to Config. Prepared claims persist observations
before policy or guest start. The creation address is not privileged-process
authentication, and Linux has no atomic address compare-and-delete. Reopened journals still grant
no cleanup authority.

The [link diagnostics](ops/evidence/20261003-managed-postgres-resource-links/README.md)
passed 49 selected top-level tests, full macOS fcvm/vmmd race suites, bounded Linux
regressions and three leak checks. Native lifecycle acceptance remains pending.

Version-5 prepared-network records commit a network-only spare before creation
and its target before namespace alias movement
([ADR-477](adr/477-managed-postgres-prepared-network-journal.md)). One stable source
filename survives guest adoption, which atomically commits the validated guest
lease and transferred checkpoints before staging, policy or launch. Spares have
no VM admission or process state. Live cleanup retires the record before returning
the slot. Restart quarantines both identities and the slot, including interrupted
alias movement, and skips name-based spare deletion. Reopened records never grant
physical cleanup authority or return spares to the ready pool. Same-boot
reclamation, serving recovery and physical alias power-loss qualification remain pending.

The [handoff diagnostics](ops/evidence/20261003-managed-postgres-prepared-handoff/README.md)
passed 71 selected top-level tests, five real process-crash checkpoints,
full Linux/macOS race suites and three lifecycle leak checks. Native lifecycle
acceptance remains pending.

Startup also reports `reclaimed_prepared_records`
([ADR-478](adr/478-managed-postgres-prior-boot-spare-retirement.md)). It may retire
an unclaimed, network-only spare with complete namespace/veth checkpoints from
one earlier kernel boot when its current names and all process UID claims are
absent. Journal removal and directory fsync precede allocation. Any current
name/UID collision, same-boot crash, incomplete version-5 record, pending transfer or adopted
guest keeps its quarantine. This path performs no physical deletion or guest
adoption and does not establish scheduler drain. Real host-reboot and power-loss
qualification remain pending. See the
[reclamation diagnostics](ops/evidence/20261003-managed-postgres-restart-reclaim/README.md).
They passed 79 selected top-level tests (255 including subtests), full Linux/macOS
race suites and three leak checks with injected prior-boot provenance and real
foreign resources. They do not perform an actual host reboot.

Version-6 prepared records now commit the creator kernel boot in the initial
lease intent before setup ([ADR-479](adr/479-managed-postgres-prepared-boot-intent.md)).
Absent unclaimed reservations from a different boot can retire even with missing
creation checkpoints or retired assets, using the same inventory, collision and
fsync gates. All later namespace/mount/process provenance must agree with the
initial boot; contradictory records fail startup. Same-boot crashes, transfers
and guests remain quarantined. Version 5 retains its complete-checkpoint rule.
Rollback to a binary that does not understand version 6 requires a stopped,
drained journal; records must not be downgraded to bypass recovery checks.

The [boot-intent diagnostics](ops/evidence/20261003-managed-postgres-prepared-boot/README.md)
passed 83 selected top-level tests (347 including subtests), 11 real process-crash
stages, 35 injected prior-boot collision cases, full Linux/macOS race suites and
three lifecycle leak checks. Lint, egress and deployment checks passed. The node
uses nested virtualization; native reboot/power-loss qualification is pending.

Prepare and Verify never install the customer-cutover fence. Existing VMs and SQL
sessions still require scheduler drain; atomic publication and customer activation remain
unavailable. Lifecycle acceptance requires native x86_64 KVM tests and leakcheck.

## Customer usability

The implementation ADRs are now numbered 461–479 after integration with the
current main branch. Historical validation captures retain their original
387–405 numbering and source paths; add 74 to map those references to the current
ADRs. Captured logs, patches and source manifests remain unchanged.

The [main integration verification](ops/evidence/20261003-managed-postgres-main-integration/README.md)
records fresh/upgrade schema parity, lost-ledger migration replay, SCRAM role
checks, SQL preparation, full race suites and 99 selected nested metal tests.
It includes the journal close/reopen regression and preserves failed attempts
with their source revisions. Native lifecycle acceptance remains pending.

The customer guide, [Managed PostgreSQL](postgres.md), covers the `gregale
postgres` and `gregale add postgres` commands, `gregale.yaml` database
dependencies, binding egress
([ADR-20261026150000](adr/20261026150000-managed-database-binding-egress.md)),
delete and undelete
([ADR-20261029174950](adr/20261029174950-managed-postgres-delete-grace-period.md)),
and the read-only `/dashboard/postgres` page.

## Cutover staging and cancellation

The internal `CutoverService` can reserve preparation for every source binding
in an app and scope, stage encrypted target credentials, and cancel preparation
with retry-safe provider revocation. The binding reconciler resumes persisted
work after crashes and performs cancellation with provisioning disabled.

A `prepared` intent has sealed credentials for runtime and migration access.
The public API and CLI support preparation, status, SQL verification, and
cancellation, as described above. A `verified` intent has fresh SQL identity and
ACL evidence; application configuration still points to the source. Staged
envelopes remain outside `app_secrets`. Activation still requires proof that
affected writers have drained, atomic binding publication, snapshot invalidation,
and workload restart/health verification before allowing traffic again.

Source and restored target databases stay pinned while preparation is active.
Conflicting rotation, deletion, and new binding reservations return a conflict.
Cancellation revokes every possibly issued identity before erasing staging and
releasing pins. Recovery cancels intents belonging to already-deleted owners;
the existing app/account deletion guards still require live resources to be
cleaned up first. Cancel
all active intents before migration rollback or retiring a host age identity;
the existing secret re-sealer does not cover these staged envelopes.
See [ADR-464](adr/464-managed-postgres-cutover-preparation.md) and
[ADR-465](adr/465-managed-postgres-cutover-verification.md).

The [October hardening audit](ops/managed-postgres-hardening-20261003.md)
records reproduced bugs, current capability limits, and the next hardening work.

## Compute resizing

A qualified backend may advertise `class_resize` in capability contract version 2.
Change compute on an ordinary, ready database with a pinned dataset:

```sh
gregale postgres resize DATABASE --class burstable --request-id REQUEST_UUID
gregale postgres resize-status DATABASE REQUEST_UUID --json
```

Generate one canonical, nonzero UUID and keep it with the request. Repeating
that UUID with the same database and class returns current progress, including
after admission closes. Reusing it for a different target conflicts. The POST
`/v1/postgres/databases/{id}/resize` accepts `request_id` and `service_class`;
GET `/v1/postgres/databases/{id}/resizes/{resize_id}` reports `pending` or
`succeeded`, target generation and safe diagnostics.

Clients may disconnect during the change; reconnect with existing credentials.
Region, PostgreSQL major, retention, availability and scale-to-zero settings
stay fixed; the same request can also grow storage (see [Storage](#storage)). While `updating`, the catalogue retains the last confirmed
class. The reconciler changes the recorded primary's compute configuration and
commits the new class only after observing provider readiness on the same dataset.
Timeouts preserve pending intent for recovery. Conflicting deletion, another
resize, unfinished bindings/restores, clone snapshot/write holds and cutovers
are blocked. Published environment-clone targets and legacy databases without
a recorded dataset identity are currently unsupported. No automatic rollback or
zero-downtime promise is made.

Version 7 qualification requires a live compute resize, unchanged dataset and
marker, reconnection with existing writer/reader credentials, stable request
replay and restoration of the original class whenever resizing is advertised.
Requalify Neon before reopening provisioning; prior approvals cannot prove this
new capability. Local tests do not replace live Neon qualification.

### PostgreSQL starter credential adoption

New `rest-api-postgres` and `secret-reload-node` scaffolds use the canonical pool
binding and secret coordinator. They validate fresh credentials before applied
ACKs, drain pools after leased transactions release their driver connections,
and block new work on failed adoption or revocation. The REST starter preserves
TLS verification, migration isolation and its bounded restore hook; restores read
the latest atomic snapshot rather than stale startup environment values. Existing
apps need redeployment to adopt these changes. See the
[pool runtime and starter guide](postgres-pool-runtime.md#built-in-postgresql-starters).

Python applications can start with
`gregale init --template rest-api-postgres-python --path notes-api`. This
self-contained FastAPI/psycopg starter uses the canonical async runtime, verified
TLS, schema-backed readiness, managed release-only migration credentials and a
two-second restore hook with a 1.5-second application budget. It fences captured
SQL work, rereads current credentials even at the same revision, validates a new
pool and drains old resources before reopening readiness. A failed hook stays
unready for the existing cold-boot fallback. See the
[Python deployment and recovery guide](../cmd/gregale/templates/rest-api-postgres-python/README.md).
