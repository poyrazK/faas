# ADR: Managed PostgreSQL production provisioning

Date: 2026-10-28
Status: Accepted
Amended by: [ADR-20261103091657](20261103091657-managed-postgres-existing-databases-outlive-approvals-and-config-changes.md) — the approval gates new databases only; restore, resize, bindings, rotation and switches on existing databases follow `provisioning_enabled` alone.
Related: [ADR-155](155-provider-neutral-managed-postgres.md) (staging qualification and canary), [ADR 20261023115741](20261023115741-every-capability-behind-a-platform-flag.md) (capability flags), [ADR 20261027123814](20261027123814-data-api-capability-tree.md) (the Data API sits under managed PostgreSQL)

## Context

Customer provisioning opens only when the daemon runs with
`FAAS_ENVIRONMENT=staging`. It also needs a signed provider qualification
artifact that names a canary account list and expires within 90 days. No
staging environment exists. Production is therefore closed by construction:
neither managed PostgreSQL nor the Data API built on it can reach a customer.
The one production canary (2026-10-14) ran on a hotfix build for about three
hours.

The staging design also does not fit production operations:

- Widening the canary list means a new qualification run and an apid restart.
- An expired artifact closes provisioning with no signal.
- Nothing bounds what all released accounts together can cost the platform at
  the provider.

## Decision

1. **Production approval: a backend pin, not a qualification artifact.** In
   `FAAS_ENVIRONMENT=production` the gate opens only while all of these hold:
   - provisioning is switched on in the configuration;
   - provider usage metering (`usage.enabled`) is on;
   - both fleet ceilings (point 4) are set;
   - there is exactly one default backend;
   - an operator approval pins that backend:
     `FAAS_MANAGED_POSTGRES_PRODUCTION_BACKEND` and
     `FAAS_MANAGED_POSTGRES_PRODUCTION_FINGERPRINT`, approved from
     `…_APPROVED_AT` until `…_UNTIL` (RFC 3339).

   The fingerprint covers the backend's placement configuration, so changing
   it closes provisioning until an operator approves the new one. No provider
   qualification run is required in production; staging keeps its
   qualification gate unchanged.
2. **Approval window.** The window is at most 90 days
   (`ManagedPostgresProductionApprovalMaxWindow`). When it ends, the gate closes
   new databases, bindings, restores, resizes and snapshots. Existing
   databases and credentials keep working, and deletion and revocation stay
   open, as with any closed gate. The approval's end is exported as
   `apid_managed_postgres_production_approval_until_timestamp_seconds`:
   - `FaasManagedPostgresProductionApprovalExpiring` warns 14 days ahead
     (`ManagedPostgresProductionApprovalWarning`);
   - `FaasManagedPostgresProductionApprovalExpired` pages once it has ended.
3. **Accounts by capability flag.** In production the `managed-postgres`
   capability flag decides each account, for its plan and organization: per
   account, plan and org rules, ramps and the kill switch, changed at runtime
   with an audit trail. The staging canary list is ignored in production.
   Workers that only continue work apid already admitted (data pipelines,
   environment clones) do not re-check the flag.
4. **Fleet ceilings.** The configuration's `fleet` block sets
   `max_databases` and `max_monthly_cost_millicents`, bounded by
   `ManagedPostgresFleetDatabasesCeiling` and
   `ManagedPostgresFleetMonthlyCostCeilingMillicents`.
   - **Database cap.** It counts what reservation limits count: undeleted
     databases plus pending clone restores. At the cap, work that adds a
     database (create, restore, snapshot copy target) answers
     `503 managed_postgres_new_databases_paused`.
   - **Spend breaker.** It sums this UTC month's provider cost from the usage
     ledger, one primary-key range per database. At the breaker, any work that
     adds provider cost also pauses: new databases, cost-raising resizes and
     snapshot copy readers. It reopens at the next month.
   - **Precision.** Concurrent reservations can overshoot the cap by the
     number in flight; these are safety ceilings, not quotas. The customer
     message names no fleet sizes or costs.
   - **Alerts.** Fleet totals are exported after every usage sweep.
     `FaasManagedPostgresFleetNearCeiling` warns at 80%, and
     `FaasManagedPostgresFleetPaused` pages at the ceiling.

## Consequences

- An operator can open production provisioning without a staging environment
  or a provider qualification run. The trade is that nothing proves a
  provider's lifecycle, restore and credential behaviour before customers
  depend on it. The fingerprint pin, the capability flag's ramps and the fleet
  ceilings bound the exposure instead.
- Releasing an account is a flag change, not a deploy.
- Production fails closed without metering or fleet ceilings.
- The approval needs renewing at least every 90 days; forgetting pages before
  it closes.
- Multi-region production waits for an approval that pins more than one
  backend.

## Rejected alternatives

- **Production qualification artifact.** It keeps provider evidence, but it
  adds a provider run per renewal, and the artifact's canary list duplicates
  the capability flag.
- **Build a staging environment first.** It is the most rigorous option, but
  it means weeks of infrastructure before any customer gets a database.
- **No expiry in production.** It removes the renewal burden, but provider or
  configuration drift would go unreviewed indefinitely.
- **Plan limits only.** Worst-case provider spend would be every plan ceiling
  times the number of released accounts.

## Amendment 1 (2026-12-11): new databases in us-east-1

Production stays single-region: one default backend, one approval. New
databases move from Neon us-east-2 (Ohio) to us-east-1 (N. Virginia), which
is closer to the compute nodes in OVH Beauharnois. IPv4 TCP connects measured
2026-12-11 from bhs-2 and bhs-3 took 15.6 and 16.2 ms to us-east-1 and 22.8 ms
to us-east-2. Guests have no IPv6 egress, so they already connect over IPv4.
A Data API request makes about 4.5 database round trips and holds its
engine connection for them. The move therefore cuts about 30% of the
database time per request, and each instance serves about 30% more requests
from the same pool and RAM (ADR-20261021180534 amendment 1).

- The new backend `neon-production-use1` uses the same driver, organization
  and settings, except `region_id: aws-us-east-1`. It is the only default,
  so its fingerprint is the one the production approval pins.
- `neon-production-canary` (us-east-2) leaves `defaults` but stays in
  `backends`, unchanged. Databases resolve their backend by the ID and
  fingerprint they were created with, so existing databases keep working
  where they are. Nothing moves customer data.
- Compute nodes count us-east-1's regional host as internal egress, as they
  already do for us-east-2's.
- The DPA and the sub-processor list name both regions. Neon stays the same
  sub-processor in the same country.

Changing the default closes production provisioning until an operator
approves the new backend's fingerprint (the procedure above). Before that
approval, the provider contract and lifecycle checks run against disposable
us-east-1 projects; the evidence is kept in `docs/ops/evidence/`.
