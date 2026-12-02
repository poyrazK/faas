# ADR: A managed database binding opens its own port

Date: 2026-10-26
Status: Accepted
Amends: [ADR-361](361-tenant-egress-default-deny.md) (decision 5), [ADR-373](373-guest-dns-policy.md) (decision 2)
Related: [ADR 20261026131131](20261026131131-data-api-hosted-tls-roots-and-snapshot-sessions.md)

## Context

ADR-361 limits tenant egress to TCP 80 and 443; extra ports, such as 5432 for
a database, are Pro and Scale only and named in `apps.egress_ports`. Managed
PostgreSQL gives Free and Hobby one database each, and the managed-postgres and
Data API capabilities include Hobby, yet an app on those plans could not reach
its own database: `gregale data-api create` failed on
`plan_egress_ports_not_allowed` after creating the binding. Opening 5432 to the
whole internet for every binding would undo ADR-361's protection against
database scanning from cheap plans.

ADR-373 already routes every guest DNS answer through the node's bridge
resolver, which tells vmmd the answered addresses before replying.

## Decision

1. **Endpoints are recorded.** Every managed credential passes through the
   credential sink's `SealCredential` (ordinary delivery, rotation, environment
   clones and cutovers). It records each host name and port of the credential's
   database in `managed_postgres_database_endpoints` (no secret; IP literals
   are not recorded). A failed record fails the seal and the caller retries.
2. **The resolver knows bound names.** gatewayd-internal keeps an in-memory
   index of host → bound app → port, from ready or retiring bindings joined with
   their database's endpoints, refreshed every 10 s (a failed read keeps the
   previous index for another interval). Only an answered name in the index
   resolves the calling app, through the same source-address identity as
   service calls.
3. **vmmd opens that pair.** `AllowResolvedEgressRequest.database_port` carries
   the port when the name is one of the calling app's databases. vmmd refuses a
   port ADR-361 never opens, then adds `address . port` to the instance's
   `egress_db` set with the answer's clamped TTL, in the same nft transaction as
   `egress_resolved`, and remembers the pairs per app to seed new instances, as
   ADR-373 does for addresses. The per-netns rule
   `daddr . tcp dport @egress_db accept` sits just before the ADR-361 port
   drop: after the lateral-movement deny, the rate limits, the DNS gate and the
   SMTP drop. The set exists on every tenant namespace (`DatabaseEgress`,
   part of the prepared-namespace equality), independent of the DNS-gating
   switch.
4. **Plans.** This applies on every plan. `apps.egress_ports` keeps its meaning
   and plan gate; `data-api create` and `postgres attach` still try to add 5432
   and, refused for the plan, keep their other settings and rely on the binding.

## Consequences

- A Free or Hobby app reaches exactly the hosts of the databases it is bound
  to, on their port, and nothing else on that port.
- An app with an ADR-031 egress allowlist also reaches its bound databases: the
  binding is an explicit owner choice.
- A binding made ready less than 10 s before its first connection may fail
  that connection; libpq and Node resolve on every connect, so the retry
  succeeds once the index refreshes.
- Old components degrade safely: an older resolver sends no port (no change);
  an older vmmd ignores the field; an older prepared namespace lacks the set and
  is not reused.
- Unit tests cover rendering, vmmd admission and seeding, the RPC, the
  resolver index and the sink; the namespace rule still needs a metal run.

## Amendment 2026-11-10: booting guests

A guest's workload runs before vmmd publishes the instance (a cold boot waits
for readiness and characterization), but the grant above needed a live owner.
A connection made at boot got its DNS answer and then timed out at the egress
gate: a Data API reached its database 16 s late or crash-looped (prod test
2026-11-09). The same held for ADR-373 resolved egress.

vmmd now registers each booting guest's network owner once its namespace
exists (`pkg/fcvm/booting_egress.go`). It resolves as the identity the wake
fixed, under the same exclusions as a live slot (qualification, execution,
paused, builder, job), receives resolved and database grants, and hands them
and its network generation to the published instance, so an answer captured
during boot still applies after publication. Teardown drops it. Service calls
are unchanged: they still require the caller's `running` instance row, and a
booting managed probe resolves without its app-task flag, so its task lease
cannot authenticate service calls before publication.

## Amendment 2026-11-10 (2): booting guests make service calls

Requiring a `running` row left service calls and service-alias lookups made
at boot without a caller: an instance's row is `cold_booting` or `waking`, and
carries no host address, until readiness passes. A readiness check that asks
a sibling service failed the deployment, and a cold-boot wake of such an app
failed the same way. gatewayd-internal now attributes such a caller when vmmd owns the
address for a booting app guest and no serving row claims it: it reads the
instance by the id vmmd reported and requires that row to be `cold_booting`
or `waking` and to name the same app and deployment on this node
(`bootingServiceCaller`, `cmd/gatewayd-internal/service_proxy_live_identity.go`).
A serving row for the address still decides, a booting app task still has
no service identity, and any mismatch answers none.
Validation: `TestBootingServiceCallerRequiresMatchingBootingRow`.

## Amendment 2026-12-01: service DNS names booting callers

The amendment above let a booting guest call a service, but service-address
DNS (ADR-576) still required the caller's `running` row. A booting app that
opened a managed cache or TCP service at startup got the bridge address,
and the bridge resets every port but the HTTP mesh: `redis://<cache>.svc.gregale`
failed until the app was published, so an app that awaits its cache before
listening never passed readiness (found deploying a multi-service compose
project).

When no serving row claims the source address, service DNS now asks vmmd for
the booting owner and applies the same row checks (`bootingInstance`, shared
with `bootingServiceCaller`). The readiness gate uses the row's `started_at`,
which schedd stamps when it creates the row, before vmmd builds the
namespace. A serving row still decides, app tasks and job tasks still get no
booting identity, and an older vmmd or any error keeps the bridge answer.
Validation: `TestServiceAddressLookupAnswersBootingCaller`.

## Amendment 2026-12-01 (2): attach no longer widens the app's ports

Item 4 kept `postgres attach` (and `databases:` in gregale.yaml) adding 5432
to `apps.egress_ports` on plans that allow it. That opened the port toward
every host, although the binding already opens it toward its own database on
every plan (prod hunt r95). Attach and manifest bindings now leave
`apps.egress_ports` alone and say the binding carries the port; an owner who
wants 5432 toward other hosts adds it with `gregale app egress-ports add`.
`data-api create` and `auth init` still set it on the single-purpose apps they
create. Validation: `TestAnnouncePostgresEgressLeavesPortsAlone`,
`TestDeployManifestPostgresBindingsLeavesEgressPortsAlone`.
