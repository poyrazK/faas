# ADR-581: Accounting ownership through uncertain provider creation

- **Status:** Accepted
- **Date:** 2026-10-04
- **Decision:** Persist an irreversible accounting obligation before provisioning
  or restoring a resource. Recover an unknown provider identity with a read-only
  lookup and persist it under the lifecycle lease before deletion. Absence now
  does not prove that an earlier creation incurred no usage or cannot appear later.
- **Why:** A fault-injection regression creates an upstream resource and loses
  the response. The catalog retained no provider ID. Deletion rediscovered and
  destroyed it, reset its attempt counter, and left collection and admission
  reporting fresh zero usage. ADR-569 covered known IDs, so it could not settle
  this path.
- **Consequences:** `accounting_required` survives errors, retries, readiness,
  and tombstones. The database defaults it to true and conservatively backfills
  all historical rows because reset counters cannot prove that no provider call
  occurred. The new sqlc reservation explicitly records false, and the active
  provisioning lease commits true before any provider mutation. The database
  rejects clearing true. Downgrade is refused while an obligation has no identity;
  known IDs remain accountable under the previous ADR-569 implementation.
- **Rejected alternatives:** Inferring zero from an absent lookup loses both
  historical usage and late accepted creation. Returning identity only after
  deletion still loses it on a crash. Retry counters do not retain accounting
  ownership. Running all discovery during catalog preparation can exhaust quota
  before the fleet receives its recovery turns.

`ResourceDiscoverer` is a provider-neutral read-only capability. Neon resolves
stable organization-scoped project names or restore names in the recorded source
project, rejecting ambiguous matches. Providers without discovery defer unknown
resources. Customer lifecycle deletion always supplies a persisted opaque ID;
logical-name cleanup remains available for disposable adapter qualification.

The collector includes unknown obligations and, after active leases expire,
recovers nonterminal identities with owner/backend/fingerprint and immutable-ID
fences. Discovery occupies one turn in fleet recovery and the shared ceiling of
24 provider requests per database per sweep. Successful discovery is followed by
ordinary contiguous recovery and bounded correction replay. Restore descendants
retain shared-root accounting and never add duplicate quantities.

Snapshots mark unresolved identities explicitly, so even recorded observations
cannot make an unknown obligation fresh. New uncertain deletion stays pending
until identity is known and provider deletion is confirmed. A new reservation
that never began provider I/O can retire without a provider call.

Legacy unknown tombstones remain stale and are not rediscovered automatically:
their logical deletion timestamps do not prove identity-based provider shutdown.
They require explicit operator reconciliation. Missing or expired history, final
provider invoice settlement, and corrections beyond the bounded replay horizon
also remain reconciliation work. This decision does not qualify live Neon history
or credentials. Keep provisioning disabled during migration and control-plane
rollout so older admission readers cannot ignore the new obligations.

Validation covers memory and PostgreSQL: lost creation response, restart,
persist-before-delete, failed writes, expired leases, delayed discovery, unknown
legacy tombstones, ownership fences, bounded fleet scheduling, and shared restore
roots. HTTP fixtures verify read-only Neon lookup, namespace/parent selection,
and ambiguous or absent results. The migration test exercises populated upgrade,
legacy-writer defaults, irreversible flags, guarded downgrade, and replay.

## Amendment 2026-12-17: restores commit the obligation at the first mutation

**Context.** On 2026-12-16 an environment clone's restore on production failed
its point mapping on every pass. A Neon restore maps the point and looks up
its target branch with read-only calls before it creates anything, but the
worker had committed `accounting_required` at the start of each pass, and the
clone row was inserted with the column's default `true`. The obligation never
got an identity (nothing was ever created), so for more than three hours the
account's usage snapshot was stale and every create, restore and resize was
refused as `managed_postgres_usage_stale`. Deleting the clone did not help:
uncertain deletion waits for an identity that cannot appear. A second fault
hid the cause: the provider read its mapping deadline after cancelling it, so
every mapping error, permanent ones included, was reported as a retryable
"mapping before the fork timed out".

**Decision.**

1. A provider that implements `DeferredRestoreAccounting` (Neon) commits a
   restore's obligation itself, under the worker's lease, immediately before
   its first provider mutation (the branch create) and before adopting a
   branch that already exists. The service passes it the commit as a hook
   and does not commit first. Every other provider, and every provision,
   still commits before the first provider call. The rule above, "the active
   provisioning lease commits true before any provider mutation", is unchanged:
   only the read-only calls before it no longer create an obligation.
2. A pass that fails before that point owes nothing. Its reservation is not
   in the usage snapshot, does not hold admission, and retires without a
   provider call (the existing rule for reservations that never began
   provider I/O).
3. New environment clone and copy-target reservations record
   `accounting_required = false` explicitly, like other new reservations.
   Adopting a snapshot restore that may already exist upstream still records
   `true`.
4. The Neon point mapping classifies a timeout before cancelling its context,
   so a permanent mapping error keeps its own cause.

**Consequences.** A lost create reply still leaves an accountable obligation,
because the commit precedes the POST. Rows that committed under the old rule
keep their obligation; a stuck one still needs operator reconciliation.

**Tests.** `TestRestoreMappingFailureKeepsItsCauseAndCommitsNoObligation`,
`TestRestoreCommitsTheObligationBeforeTheCreate` (Neon) and
`TestDeferredRestoreAccountingOwesNothingBeforeTheCreate` (service).
