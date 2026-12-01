# Managed PostgreSQL preview degraded

This runbook covers the provider-neutral managed PostgreSQL control-plane
signals emitted by `apid`. The customer provisioning gate is fail-closed by
default; do not open it to work around an alert.

## Signals

The `/metrics` listener exposes these low-cardinality families:

| Metric | Meaning |
| --- | --- |
| `apid_managed_postgres_health_databases{status}` | Whole ready catalog by healthy/degraded/unknown/stale provider metadata. Use max across apid replicas. |
| `apid_managed_postgres_health_checks_total{outcome}` | Accepted healthy/degraded metadata observations. |
| `apid_managed_postgres_health_check_duration_seconds` | Provider observation latency. |
| `apid_managed_postgres_health_sweeps_total{outcome}` | Successful/failed/disabled catalog sweeps. |
| `apid_managed_postgres_health_last_sweep_timestamp_seconds` | Last completed sweep, including recorded provider failures. |
| `apid_managed_postgres_health_enabled` | Independent read-only health policy. |
| `apid_managed_postgres_health_stale_after_seconds` | Configured observation freshness window. |
| `apid_managed_postgres_reconcile_total{resource,operation,outcome}` | Database or binding lifecycle attempts. |
| `apid_managed_postgres_reconcile_duration_seconds{resource,operation}` | Lifecycle attempt latency. |
| `apid_managed_postgres_usage_collection_sweeps_total{outcome}` | Complete, degraded, failed, or disabled usage sweeps. |
| `apid_managed_postgres_usage_last_success_timestamp_seconds` | Freshness of the latest complete usage sweep. |
| `apid_managed_postgres_usage_collection_databases{state}` | Counts from the latest usage sweep, including `state="included_in_source"` for restore descendants covered by the source aggregate and `state="settled_unreported"` for deleted databases whose final hour the provider never reported (settled at zero; see below). |
| `apid_managed_postgres_usage_policy_enabled` | Whether usage guardrails are enabled. |
| `apid_managed_postgres_provisioning_enabled` | Current evaluated staging rollout gate. |
| `apid_managed_postgres_canary_admission_total{outcome}` | Canary allow/deny decisions. |
| `apid_managed_postgres_admission_denied_total{reason}` | Stable COGS/admission denial reasons. |

No metric label contains an account ID, app ID, provider resource ID,
credential, connection URL, or provider error text.

## Triage

1. Check the alert's `component=apid` series and the latest structured apid
   log line. Keep `FAAS_MANAGED_POSTGRES_QUALIFIED` and
   `provisioning_enabled` unchanged while investigating.
2. For reconciliation failures, inspect the resource state and retry code.
   Verify the configured backend fingerprint still matches the persisted
   database placement. Do not issue a second provider create manually;
   recovery discovers the accepted opaque resource identity.
3. For deferred work, distinguish a closed rollout gate from provider or
   parent-resource readiness. Deletion and credential revocation must continue
   even when provisioning is disabled.
4. For stale usage, confirm the collector can reach the provider and that the
   complete provider window has closed. New reservations intentionally fail
   closed until `usage_last_success_timestamp_seconds` advances.
   A deleted database's final hour that the provider reports nothing for is
   settled at zero once another database on the same backend has a report for
   that hour, or, when none exists there, three hours after it closed. Until
   then the database is deferred. A rising
   `apid_managed_postgres_usage_collection_databases_total{outcome="settled_unreported"}`
   is expected after deletions; one without deletions means the provider
   stopped reporting projects and needs a look.
5. If the provider is unavailable, leave provisioning disabled and drain
   known resources through the normal reconciler. Never delete catalog rows as
   a shortcut; account deletion requires provider-confirmed tombstones.

## Recovery validation

After the underlying issue is fixed, verify that:

- a complete usage sweep records `outcome="success"` and advances the last
  success timestamp;
- reconciliation failures stop increasing for at least one full retry window;
- the canary allowlist still contains only the intended staging accounts; and
- a disposable staging database can complete create → ready → bind → delete,
  with the provider qualification artifact still unexpired.

If any check is missing, keep the rollout gate closed and attach the metrics
snapshot plus the qualification artifact to the incident.

## Provider health alerts

`FaasManagedPostgresHealthDegraded` means a recent attempt found an API failure,
a missing resource, spec drift, an invalid observation, or unavailable backend.
Read `gregale postgres get <database>` for the stable health code and timestamps.
`backend_unavailable` requires comparing the configured backend fingerprint
with persisted placement; do not repoint a catalog row to another organization.
`resource_missing` requires checking provider metadata and ownership before any
operator recovery. Monitoring never automatically recreates missing resources.

`FaasManagedPostgresHealthStale` means checks aged beyond the configured window
or an old ready database has never been checked. Compare request backoff,
provider latency, catalog size, and the collector's bounded sweep capacity.
Freshness tracks attempts, so a fresh degraded result can be an ongoing outage.
The success timestamp tracks valid metadata responses, including degraded ones.

`FaasManagedPostgresHealthCollectorStalled` means an enabled process has not
completed a sweep within its freshness window, with an additional five-minute
alert hold. Check apid logs, migration application, and catalog connectivity.
Provider failures alone should advance the heartbeat with degraded checks;
store failures prevent completion. Check every enabled replica, even with an
empty catalog. An explicitly disabled collector does not alert.

After recovery, verify the sweep timestamp advances, stale counts fall, and
health reaches healthy for the intended resources. Suspended compute is healthy
and monitoring must leave it suspended. So is a Neon branch Neon archived for
inactivity (`current_state: archived`) while its read-write compute is idle or
active: Neon restores it on the next connection, more slowly. Use the existing application connection
probe when SQL reachability is needed; provider metadata does not prove it.
Keep the provisioning gate closed until the separate staging qualification is
valid. Disable `health.enabled` and restart apid to pause monitoring during a
rollback; no provider resources need to be mutated.

## Compute caps

`FaasManagedPostgresCapEnforcementStale` means the compute cap sweep
([ADR-20261025094915](../adr/20261025094915-managed-postgres-compute-caps-on-running-databases.md))
has not finished without a failed account for more than 45 minutes. The sweep
runs after every usage sweep, while `FAAS_MANAGED_POSTGRES_CAP_ENFORCEMENT` is
`shadow` or `on`.

Running databases keep the Neon quotas and holds last written, so a stalled
sweep neither lifts a suspension nor imposes a new one. Customers who upgraded,
or who reached a new month, stay suspended until a sweep succeeds: Neon resets
its counters on the 1st by itself, but only a sweep releases a hold.

1. If `FaasManagedPostgresUsageCollectionStale` is also firing, recover the
   usage collector first; the cap sweep runs on its goroutine.
2. Read `apid_managed_postgres_cap_accounts{state}`:
   - `failed` counts accounts whose provider read or quota write failed. The
     apid log line `managed postgres compute cap sweep failed` names them.
   - `period_mismatch` means Neon's consumption period does not start at the
     UTC month. Those accounts are skipped rather than capped; compare
     `consumption_period_start` on one project before changing anything.
3. `apid_managed_postgres_cap_quota_decisions_total{outcome}` and
   `apid_managed_postgres_cap_hold_decisions_total{outcome}` show whether
   writes are happening (`applied`, `held`, `released`) or only computed
   (`shadowed`). `apid_managed_postgres_cap_held_databases` counts the
   databases held now. `apid_managed_postgres_egress_quota_decisions_total`
   counts the egress quota backstop's writes; `failed` there means a Neon
   project has no egress backstop until a later sweep writes it.

The sweep stops a database by holding its compute: it disables the branch's
read-write endpoint, as the delete grace period does (ADR-20261025094915
amendment 2026-11-05). Holds outlive apid, and Neon's month reset does not
lift them, so customers stay held until a sweep succeeds. To lift one
customer's suspension by hand during an outage, enable that database's
endpoint in the Neon console (Computes, Edit, untick "Disabled"), and raise
the project's `settings.quota.compute_time_seconds` if Neon has also tripped
the backstop quota. Never set the quota to 0, which means unlimited. Never
enable the endpoint of a database in its delete grace period (`deleting`).
The next successful sweep rewrites both. Switching enforcement to `off`
stops new writes but leaves every quota and hold in place.

## Production approval and fleet ceilings

These alerts cover production provisioning
([ADR-20261028103115](../adr/20261028103115-managed-postgres-production-provisioning.md)).
None of them affects existing databases or credentials.

`FaasManagedPostgresProductionApprovalExpiring` means the operator's backend
approval ends within 14 days. When it ends, new databases, bindings, restores
and resizes close for every account (`managed_postgres_provisioning_not_enabled`).
To renew:

1. Review the backend: provider status, the usage collector, recent
   reconcile failures.
2. Confirm the pinned fingerprint still matches the configured backend
   (`managed-postgres-qualify --check-production`).
3. Set a new window: `FAAS_MANAGED_POSTGRES_PRODUCTION_APPROVED_AT` (now) and
   `FAAS_MANAGED_POSTGRES_PRODUCTION_UNTIL` (at most 90 days later).
4. Restart apid.

`FaasManagedPostgresProductionApprovalImminent` pages when the approval ends
within 48 hours. Renew as above now.

`FaasManagedPostgresProductionApprovalExpired` pages because provisioning is
already closed. Renew as above.

`FaasManagedPostgresFleetNearCeiling` warns at 80% of the fleet database cap
or of the monthly provider-spend breaker (`fleet.max_databases`,
`fleet.max_monthly_cost_millicents` in the managed PostgreSQL configuration).
Compare `apid_managed_postgres_fleet_databases` and
`apid_managed_postgres_fleet_cost_millicents` with the ceilings. Either raise
a ceiling deliberately, within the provider budget, and restart apid, or
review the largest consumers with `gregalectl billing postgres diagnostics`.

`FaasManagedPostgresFleetPaused` pages at the ceiling. Every account gets
`managed_postgres_new_databases_paused` for new databases; at the spend
breaker, restores and compute increases pause as well. The database cap
reopens as databases are deleted. The spend breaker reopens at the next UTC
month, or earlier if you raise it.
