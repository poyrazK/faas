# ADR-20261128150000 · outboundd hands off on reload and keeps its caches

- **Status:** accepted
- **Date:** 2026-11-28
- **Extends:** [ADR-1736 zero-downtime daemon restarts](20261018072701-zero-downtime-daemon-restarts.md),
  [ADR-20261123110000 gateways hand off on converge](20261123110000-gateway-hand-off-on-converge.md).

## Context

outboundd carries every app's outbound and AI gateway call. It is one process
on the control plane and restarted 40 times in the week to 2026-11-28, mostly
for releases. Each restart:

- drained for 25 s, then cut every call still running. AI calls run up to
  30 minutes (streams, reasoning models, realtime sessions); #8198 made a
  stopping outboundd settle them at their reservation, but the caller still
  lost the answer;
- emptied the response cache and the semantic cache index, both process
  memory, so hit rates restarted at zero after every release.

Admission, leases, circuit breakers and provider cooldowns already live in
Postgres, so two outboundd processes can serve side by side without
double-spending a budget.

The owner chose (2026-11-28) to fix restarts on the control plane host
rather than run outboundd on several hosts or every compute node, to hand
the caches over across restarts rather than move them to Postgres or a
platform Valkey, and to keep preview deployments outside the gateway.

## Decision

1. **outboundd hands off on reload** like the gateways, apid and realtimed:
   `wire.HandoffDaemon`; unit `Type=notify`, `NotifyAccess=main`,
   `ExecReload=/bin/kill -USR2 $MAINPID`, `OOMPolicy=continue`,
   `WatchdogSec=60s`. Every listener (control, app relay, public access-token
   listener, metrics) binds through `wire.ListenInherited` / `wire.Share`
   before `RequireInheritedListenersClaimed`, so the successor claims the same
   sockets. The control plane role's handler runs `faas-reload-or-restart`,
   and deployctl reloads it because its unit hands off
   (`daemonunitspec.HandsOffOnReload`).
2. **A handed-off generation drains for up to `api.HandoffDrainMaxSeconds`**
   (1,800 s), which covers the longest AI call. Its workers (replays, canary
   evaluation, batches, evaluations, pruning) stop at the hand-off: they run on
   the generation context and the successor runs them. A stop during that
   drain ends its AI calls at once (`Handler.EndAICalls`), so they settle at
   their reservation within one grace.
3. **The caches cross restarts and hand-offs as one snapshot** in the unit's
   private runtime directory, `/run/faas-outboundd` (tmpfs, mode 0700,
   `RuntimeDirectoryPreserve=restart`, `FAAS_OUTBOUNDD_CACHE_SNAPSHOT_DIR`):
   - a hand-off writes it once the hand-off's cgroup memory check has passed
     (`wire.HandoffOptions.Prepare`), so the tmpfs file does not use up the
     headroom the check measures, and before starting the successor, which
     loads and deletes it before it serves; a failed hand-off deletes it;
   - once the successor serves, the old generation drops its own caches
     (`Handler.DropCaches`) rather than hold a second copy through its drain;
   - the file is a header followed by one gob value per entry, so writing it
     never buffers a second copy of the whole cache;
   - a plain stop writes it after its drain, and the next start loads it;
   - the snapshot holds the response cache's key secret (keys are HMACs
     under it), its live entries in LRU order and the semantic index entries
     whose answers are still cached. It is ignored and deleted when older
     than `api.OutboundCacheSnapshotMaxAgeSeconds` (600 s) or of another
     format version (`cacheSnapshotVersion`, bumped when the key derivation
     or the shape changes).
4. **MemoryMax rises from 256M to 512M**: two generations share the unit's
   cgroup during a hand-off, and the snapshot (at most ~96 MB: 32 MB of
   responses, 64 MB of semantic index) is tmpfs charged to it until loaded.
5. **AI access tokens follow the public host.** apid lists `ai-access-tokens`
   as `runtime_unavailable` and refuses creating one while the edge does not
   serve the AI gateway's public host (`FAAS_AI_ACCESS_TOKEN_HOST_ENABLED`);
   a plan denial keeps its own reason and detail.

## Consequences

- Binary-only releases no longer cut outbound or AI calls, and caches survive
  them. A release that changes outboundd's unit, drop-ins or env files still
  restarts it; the caches still survive (the stop writes the snapshot).
- Cached provider responses sit in a root-and-outboundd-only tmpfs file for
  the seconds between write and load. The runtime directory is removed when
  the unit stops, so they never outlive the service; a reboot clears it.
- The control plane host stays a single point for outbound calls; host-level
  HA (instances on several control planes, or per compute node) is left for
  ADR-1237's multi-control-plane phase.
- Preview deployments still call providers directly, outside the gateway's
  caps, logging and redaction (ADR 20261027132936 amendment 2).
- Tests: `pkg/outbound` cache snapshot round trip, stale and foreign
  snapshots, `EndAICalls`; `cmd/outboundd` stop and hand-off drains;
  `pkg/daemonunitspec` hand-off daemons.

## Alternatives

- **Instances on several control planes, or one per compute node.** Real
  host-level HA, but prod has one control plane, and per-node instances put
  provider keys on compute nodes. Deferred.
- **Caches in Postgres or a platform Valkey.** Shared and durable, but a
  database read per cacheable call or a new platform service to run, for a
  cache whose loss costs only hit rate.
- **Carrying the snapshot over the hand-off pipe.** Avoids the file, but a
  plain restart has no pipe; one mechanism covers both.

## Amendment 1 (2026-11-29): off until verified

The hand-off and the cache snapshot have not run on a systemd host, and the
owner asked for everything AI-gateway related to stay dark until tested. Both
sit behind `faas_outboundd_handoff_enabled` (control_plane_service, default
`false`), delivered as `FAAS_OUTBOUNDD_HANDOFF_ENABLED` by the
`98-faas-outboundd-handoff.conf` drop-in.

- Off: the converge restarts outboundd with `systemctl try-restart` as before
  this ADR; outboundd neither loads nor writes a cache snapshot (one left
  from while it was on is deleted at start), and a `systemctl reload` (USR2)
  starts no successor: it is logged and reported as a failed hand-off
  (`STATUS=hand-off failed at …`), so deployctl and faas-reload-or-restart,
  which reload every hand-off-capable daemon, restart outboundd at once. The unit keeps `Type=notify`, the watchdog and 512M: outboundd
  notifies readiness and pings the watchdog either way.
- On: everything above. The binary answers `--handoff-capable` in both
  states; only the converge's choice of handler and the daemon's own check
  of the variable differ.

Turning it on: verify a hand-off on a systemd host (reload during a long AI
stream, caches loaded by the successor), then set the variable in the
manifest's control plane vars and converge.

## Amendment 2 (2026-12-08): verified on a systemd host; on by default

The check amendment 1 asks for passed on a systemd 255 host with a unit that
mirrors `faas-outboundd.service`
(`docs/ops/evidence/20261208-outboundd-handoff-systemd/`).

- **`systemctl reload` during a 20 s AI stream:** the successor became the main
  process in 0.3 s. The stream finished with every chunk and `[DONE]`, and its
  usage settled. The old generation exited after its stream.
- **Through `faas-reload-or-restart`:** the converge handler's path gave the
  same result.
- **Caches:** each generation wrote its cached responses for the successor.
  The successor loaded them, and a repeat call right after the change was a
  cache hit.
- **`systemctl restart`:** stopping waited for the stream, wrote the caches
  for the next start, and the new process loaded them.
- **Production unit, full caches:** the shipped unit (`User=faas-outboundd`,
  `ProtectSystem=strict`, `LoadCredential`, the role's drop-in) with a full
  32 MiB response cache handed off through `faas-reload-or-restart`. Cgroup
  memory peaked at 191 MiB of the 512 MiB `MemoryMax`, with no OOM kill.
  Two full 64 MiB semantic indexes would add at most 128 MiB to that.

`faas_outboundd_handoff_enabled` now defaults to `true`. The first converge
that carries this change renders the drop-in with `1`. A changed drop-in
forces a restart, so that one converge restarts outboundd; later ones hand
off. Setting the variable to `false` returns to the amendment 1 behaviour.
