# ADR-20261105115244: Pipeline check contention and pilot refresh

- **Status:** implemented for local/staging qualification; production disabled
- **Date:** 2026-11-05
- **Amends:** ADR-1591

## Context

Connection checks share one catalog row per source. A manual check for a
separate target could replace a running setup check and the setup could replace
it back, repeatedly discarding leased work. Valid UUID spellings in operator
configuration and CLI input could fail literal string comparisons. Poll failures
could also discard the CLI's last known resource, and the independent alert
worker retained an old pilot account scope after configuration changes.

## Decision

Serialize checks on a connection without a schema migration. A pending or
running check with the current credential revision cannot be displaced by a
check for another target. While a setup is working through its source and
mirror checks and pipeline creation, reserve its required check scope under the
account, connection and setup locks. Conflicting external requests receive a
specific retryable conflict; the setup waits for a previously claimed check
instead of becoming blocked. Matching requests still coalesce. Credential
rotation can invalidate old-revision work as before.

Compare operator and CLI UUIDs by canonical identity. Preserve the last known
pipeline or check on a polling error. The alert process reloads its pilot scope
and identity paths on demand, with a bounded shared cache; invalid or disabled
configuration suspends new monitoring and delivery until a successful reload.
An HTTP request already in flight can still finish.

## Validation and rollout

PostgreSQL contention tests, UUID and CLI regressions, alert config refresh and
fail-closed tests cover these paths. No new database migration is required.
The existing staging-only admission and provider qualification gates remain.

## Amendment 1 (2026-12-26): an unreadable configuration does not hide incidents

An unreadable configuration stopped monitoring, and the only trace was a repeated
warning. Customers with a broken pipeline then heard nothing.

- A configuration that turns the pilot off still stops monitoring and delivery at
  once.
- While the configuration cannot be read, deliveries wait, because an account may
  have been removed. Monitoring keeps the last scope for 10 minutes
  (`api.DataPipelineAlertScopeGrace`): it only writes incidents to the control
  catalog, and they are sent when the configuration can be read again.
- After that the worker exits. Its unit restarts it every 30 seconds without a
  start limit, so it recovers by itself and `FaasRepeatedRestart` reports it.
