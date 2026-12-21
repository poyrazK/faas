# Data API operator notes

Operator material for the Data API, kept out of the published
[Data API guide](../data-api.md) and [reference](../data-api-reference.md)
(ADR-20261028200304).

## Enabling and qualifying a backend

Neon backend entries require `data_api_enabled: true`. Requalify the exact
backend configuration with the existing managed PostgreSQL qualification
workflow before enabling it for accounts. Qualification must prove schema
isolation, RLS, credential recovery, rotation and retirement. Keep the existing
managed PostgreSQL provisioning and task/release gates enabled as appropriate.
See the [preview runbook](../managed-postgres-preview-runbook.md).

`make data-api-check` runs unit and TypeScript inference checks.
`make data-api-acceptance` additionally requires a disposable administrative
`DATA_API_TEST_DATABASE_URL` and the pinned PostgREST executable in
`DATA_API_POSTGREST_BIN`. The acceptance test owns a private database and login
and removes them on completion. Native VM/build deployment and live Neon
qualification are separate rollout checks; this change does not deploy services.

After qualification, run the opt-in [staging canary](../../tests/data-api/staging/README.md)
with `make data-api-staging-canary`. It deploys disposable issuer, migration and
Data API apps through the remote builder, exercises a packed typed client,
checks parking/wake, schema migration/refresh and credential rotation, and
records cleanup evidence. `make data-api-staging-check` tests its harness locally;
those portable tests do not constitute live rollout evidence.

## Local load and recovery verification

Run `make data-api-load-check` for portable verifier contracts and
`make data-api-load-verify` for disposable PostgreSQL REST/RPC traffic, pressure,
write reconciliation and recovery checks. The [load verifier guide](../../tests/data-api/load/README.md)
describes explicit configuration, workload bounds, redacted evidence and cleanup.
The acceptance workflow includes these checks. The [manual staging canary](../../tests/data-api/staging/README.md#hosted-load-and-recovery)
also includes a hosted adapter for public-edge traffic, receipt reconciliation,
managed restart and observed park/wake, with explicit unsupported coverage.
Hosted capacity and native lifecycle qualification require live evidence.

## Shared request budgets

A runtime with `--shared-budget` needs the shared-budget migration and an
updated control plane before it is deployed: the runtime finds the platform
origin through usage reporting and spends credit through the control plane.
The budget is an owner-selected guardrail, not a billing quota, and it is not
enforced against an owner who modifies their runtime. For connection-budget
observations, see [Data API connection capacity](../runbooks/DataAPIConnectionCapacity.md).
