# The upstream probe is a TCP connection, and the breaker fails open

Date: 2026-12-26
Status: Proposed
Amends: ADR-098 (probe, sample storage, salt), ADR-201 §3 and ADR-570 (egress
circuit breaker)

## Context

`data-upstreams` and `egress-circuit-breaking` are internal capabilities. Real
use before a public beta found that the breaker cut apps off from healthy
databases, and that turning it on would affect every app on a node:

- The probe did a TLS handshake with no server name, which fails for every
  host. Postgres, Redis, MongoDB and Kafka do not speak TLS first either. A
  healthy database was blocked in 70 seconds.
- A sample named the host but not the port, so one account's dead port failed
  another account's healthy database on the same host.
- The prober runs on the control plane. It dialled private and loopback
  addresses a customer's hostname resolved to. It also cannot reach a database
  that accepts only the app's address, which then looked dead.
- One name that did not resolve froze the app's whole block list, so a
  recovered database stayed blocked.
- Two names on one address and port, or one host in two scopes with different
  policies, were handled wrongly.
- vmmd refused to adopt any app guest while the breaker was on, so every
  release would drain the node again. A failed policy read refused every boot.
- meterd created daily partitions with a login that has no DDL, nothing deleted
  old samples, and no index covered the lookups.

## Decision

1. **The probe opens a TCP connection and closes it.** An open circuit rejects
   TCP connections, so that is what decides it. A private CA or a protocol that
   does not start with TLS is not a failure. `tls_handshake` stays in the SQL
   vocabulary for old rows.
2. **It dials only globally reachable addresses**, checked after DNS on every
   connection (`pkg/publicdest`).
3. **A sample names its port**, and readers match it.
4. **An upstream that never answered the prober never opens a circuit.** The
   last success is stamped on `data_upstreams.last_rtt_ms` and
   `last_probed_at`; without one, failures say nothing about the app's path.
5. **An unresolved name holds up only itself.** It keeps its last known
   addresses. When nothing of the app resolves, the resolver is down and the
   policy stays. A lookup is bounded to 2 seconds, and apps reconcile in
   parallel.
6. **An address a healthy upstream of the app uses is never rejected.** Rows
   naming one host and port share one circuit, with the policy slowest to open.
   The failure window grows with `min_samples`: the 120 s default holds four
   30 s probes, so a circuit asking for five or more could never open.
7. **The breaker never stops an app.** A guest whose policy cannot be read
   boots with the set vmmd remembers, and the next reconcile corrects it. This
   replaces ADR-570's refusal: the breaker shortens a wait, it is not a security
   boundary.
8. **vmmd adopts guests with circuits.** It registers the surviving namespace
   and applies the current set, also when that is empty.
9. **Samples stay in the default partition** and are deleted hourly after 30
   days (`api.UpstreamProbeRetention`), which row DML allows. Two indexes cover
   the readers and the purge.
10. **The per-app caps are checked under the app's lock**, and repeating an
    existing upstream does not count as a new one.
11. **The host hash salt is `/var/lib/faas/host_hash_salt`**, created once by
    Ansible and part of the control plane's backed-up state.
12. **An env change records an upstream only for an account the `data-upstreams`
    capability is released to** (added 2026-12-29). `data_placement_enabled` is
    node-wide: without this rule, turning it on to try the capability on one
    account recorded and probed the database hosts of every paid account, and
    those accounts could not see or delete the rows.

## Consequences

- A database that accepts connections but does not answer queries keeps its
  circuit closed. The app's own timeouts cover it, as without the breaker.
- A database that accepts only the app's address gets no breaker.
- Both capabilities stay internal. Moving them to beta still needs the switches
  on schedd, vmmd, apid and meterd, and a production run.
