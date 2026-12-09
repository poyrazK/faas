# ADR-20261116192126: Managed Redis-compatible cache on compute nodes, with scale to zero

- **Status:** proposed. Owner decisions, 2026-11-16: self-host **Valkey**,
  **cache-only** durability, **Hobby and up**; then "Redis should work on
  compute nodes, max 512mb (can change later), and how the scale to zero
  would work?"; then data must be kept when resize, upgrade or restart
  happens. Nothing is built yet.
- **Date:** 2026-11-16
- **Owner:** apid, schedd, vmmd and gatewayd-internal maintainers
- **Builds on:** [ADR-576](576-private-tcp-service-addressing.md) (private
  TCP service addresses), [ADR-1134](1134-wake-ahead-learns-private-tcp.md)
  (wake-ahead over private TCP), ADR-155 bindings, the plan entitlements of
  [ADR-1430](1430-plan-entitlements-from-october-2026-cogs-report.md).
- **Leaves unchanged:** the stateless-only rule
  ([ADR-047](047-stateless-runtime-advisory.md)). Customers still cannot
  deploy `redis`/`valkey` images as apps (`stateless_only_violation`). A
  managed cache runs a platform-built image with platform-owned config.

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

- **Customers ask for Redis and there is none.** `docs/storage.md` sends them
  to Upstash. The microservices-demo run (2026-11-15) could not run its
  `cartservice`: Compose `redis` image services are skipped and the
  `REDIS_ADDR=redis:6379` import is dropped as a service address
  (`projectsetup.EnvSkipServiceAddress`).
- **Apps cannot hold it themselves.** An instance's memory is per-replica,
  `/tmp` is a tmpfs and there are no durable volumes.
- **Compute nodes already do almost everything a cache needs.** One
  Firecracker VM per workload, park to a memory snapshot and restore on
  demand, and since ADR-576 `<name>.svc.gregale:<port>` addresses for raw
  TCP. Their proxy authorizes the caller, wakes a parked target and holds the
  session until it is up.
- **What is missing is idleness.** vmmd counts an open stream as activity
  (ADR-576), and Redis clients keep pooled connections open and `PING` them.
  A cache behind today's TCP proxy would park only after the plan's session
  idle timeout cuts every connection, and the clients would see the cut.
- **Licensing.** Redis 8 is RSALv2/SSPLv1/AGPLv3. Valkey is BSD-3-Clause,
  speaks RESP2/RESP3, and every Redis client works with it unchanged.

## Decision

A managed cache is a **platform-owned, single-instance app on compute
nodes** running Valkey, reached at a private service address. It scales to
zero by parking to a memory snapshot, so **its data survives park and wake**.
It is still cache-only: no AOF, no replica, no backup. Data is lost when the
snapshot is lost or the cache restarts.

### Resource, API and CLI

- `Cache` is an account resource (organization-owned as in
  ADR-202610171906): name, size, eviction policy, idle policy, state
  (`provisioning`, `running`, `parked`, `restarting`, `suspended`,
  `deleting`).
- API `/v1/redis/*`: create, list, get, resize, update, restart, flush,
  delete, bindings and `info` (used memory, keys, hit/miss, evictions,
  connections, ops/s, last park and wake).
- CLI `gregale redis create|list|info|resize|update|restart|delete|bind|unbind|connect`.
- Behind the `managed_redis` capability flag until the GA gate.
- Internally apid creates a hidden app (`kind=cache`) per cache, with
  `min_instances=0`, `max_instances=1` and a platform image. Customers see
  only the cache: it is not listed, deployed, scaled or exec'd as an app.
  That gives it scheduling, placement, park/wake, billing, usage and
  deletion from the app machinery with no new node role.

### Size: at most 512 MB

- `api.ManagedRedisMaxMemoryMB = 512`, one constant, so raising it later is
  a one-line change plus a qualification run. Sizes: 32, 64, 128, 256, 512 MB.
- The size is Valkey's `maxmemory`. The VM gets size + `api.CacheVMOverheadMB`
  (guest kernel, guest-init, Valkey buffers and fragmentation; measured in
  slice 1, expected ~48 MB). That VM RAM is what admission charges and what
  is billed, like any app.
- Memory is a hard cap: Valkey evicts by policy (default `allkeys-lru`; also
  `allkeys-lfu`, `volatile-lru`, `volatile-lfu`, `volatile-ttl`,
  `noeviction`, which refuses writes with `OOM`).

### Valkey in the VM

- Platform image: a Valkey release plus guest-init's cache boot mode. Fixed
  config: `save ""`, `appendonly no`, `maxmemory` and policy from the
  resource, `protected-mode no` on the guest interface only, `requirepass`
  set to a per-cache internal secret that never leaves the platform.
- Commands blocked for clients: `CONFIG`, `DEBUG`, `MODULE`, `SHUTDOWN`,
  `SAVE`, `BGSAVE`, `BGREWRITEAOF`, `REPLICAOF`/`SLAVEOF`, `FAILOVER`,
  `CLUSTER`, `ACL`, `MONITOR`. `FLUSHALL`, Lua (`EVAL`, Functions), pub/sub,
  streams and transactions are allowed: they act only inside the tenant's VM.
- **Never more than one replica, never a clone.** Two instances would be two
  different caches, and restoring one snapshot twice would duplicate
  Valkey's random state (the reseed concern of
  [ADR-022](022-vsock-resume-hook.md)). The cache app is excluded from scale-out,
  warm pools and snapshot sharing.

### Addressing and auth

- The cache gets an ADR-576 service address. Authorized apps in the account
  connect to `redis://<name>.svc.gregale:6379`. The ADR-576 authorizer
  (account, declared bindings, allowed callers, previews) decides who may
  connect.
- **No Valkey password** (owner, 2026-11-16, replacing proxy-side `AUTH`).
  The cache has no public address and is reachable only through the service
  TCP proxy, whose authorizer is the gate. A password would add a secret to
  app env without moving that boundary. Delivering one to compute nodes for
  proxy-side `AUTH` would put more secret material on compute, against the
  compute-keys work. So `REDIS_URL=redis://<name>.svc.gregale:6379` is the
  whole binding, and `host:port` clients work unchanged.
- Compose: each consumer key of a provided `redis` service is rewritten to
  the cache in the shape it had. A URL stays a URL (database index and query
  kept, credentials dropped), `host:port` becomes
  `<cache>.svc.gregale:6379`, and a bare host becomes the cache host. No
  forwarder inside the app VM is needed.
- Public access from outside Gregale (`redis-cli` on a laptop) is a later
  slice through raw TCP ingress (ADR-183) with TLS and a per-cache token.
  `gregale redis connect` goes through the authenticated CLI tunnel instead.

### Scale to zero

The service TCP proxy becomes **RESP-aware for `kind=cache` targets**. It
parses the request stream (framing only, no values kept) and does three
things.

**1. It decides when the cache is idle.** A cache is idle when, for its idle
timeout, no session has sent a *data command* and no session is in a
*pinned state*:

- Not data commands (they never keep a cache awake): `PING`, `ECHO`,
  `HELLO`, `AUTH`, `SELECT`, `CLIENT SETNAME|SETINFO|GETNAME|ID`, `QUIT`,
  `RESET`, `INFO`, `COMMAND`, `READONLY`/`READWRITE`.
- Pinned states (keep it awake while held): `SUBSCRIBE`/`PSUBSCRIBE`/
  `SSUBSCRIBE`, a blocking command in flight (`BLPOP`, `BRPOP`, `BLMOVE`,
  `BZPOPMIN`, `XREAD … BLOCK`, `WAIT`, …), an open `MULTI` or `WATCH`,
  `CLIENT TRACKING on`.
- The proxy reports activity to vmmd instead of vmmd treating every open
  stream as activity. For cache instances, vmmd's idle reaper uses only
  that signal.
- Idle timeout: default 15 minutes; settable from 5 minutes to 24 hours, or
  `never` (always on, billed as such). Plan idle timeouts for apps do not
  apply.

**2. It parks without dropping clients.** At idle the cache parks like an
app: Valkey pauses, Firecracker writes the memory snapshot, the VM stops.
Every client session to the proxy **stays open**. Only the proxy's vsock
streams to the guest close. The proxy keeps, per session, the state it must
replay: protocol (`HELLO 2|3`), selected DB, client name/info. Sessions in a
pinned state block the park, so nothing else is lost.

**3. It wakes on the next real command.** When a held session sends a
command, the proxy wakes the cache through the ADR-196 waker (trigger
`service.mesh`, coalesced with other wakers), re-dials the guest, replays
`AUTH` and the session state, then forwards the buffered command. The
client sees one slow reply, not a reset. A new connection to a parked cache
wakes it the same way, as ADR-576 already does. Wake-ahead (ADR-1134) learns
"app → cache" edges, so a cold app restores its cache alongside itself.

What survives:

| Event | Data | Client connections |
| --- | --- | --- |
| Idle park, then wake | kept (memory snapshot) | kept (held by proxy) |
| Caller app parks | kept | the caller's own sockets drop with it, as today |
| Restart | kept (snapshot restore, below) | kept |
| Resize, Valkey or guest upgrade, node drain | kept (live handoff, below) | kept |
| Crash inside the VM (guest panic, OOM kill) | **lost**; cold boot | reset |
| Node loss while running | **lost**; re-placed empty in < 60 s | reset |
| Node loss while parked | kept: the park snapshot is stored off-node like app snapshots (amendment 7) | reset |
| Snapshot evicted or expired | **lost**; next wake is a cold boot | kept |

- **Snapshot lifetime.** A parked cache's snapshot is kept for 7 days without
  a wake. After that it is dropped and the next wake cold-boots empty. That
  bounds disk for abandoned caches. `gregale redis info` shows `data:
  dropped after 7 days parked`.
- **Clock and TTLs.** The guest wall clock is corrected on restore as for
  apps. Valkey expires keys by wall clock, so keys whose TTL passed while
  parked are expired on access and by the active expire cycle right after
  wake. Parking does not stretch TTLs.
- **Wake time.** Same restore path as apps. A 512 MB cache restores lazily,
  so the first commands may fault pages in. Target, measured in slice 1:
  p95 first reply after wake under 500 ms at 64 MB and under 1.5 s at 512 MB.

### Keeping data through restart, resize and upgrade

Planned operations never cold-boot a cache that holds data. Each operation
**fails safe**: if a step fails or times out, it is abandoned and the old VM
keeps serving, so nothing is lost. `--flush` on restart or resize is the
only way to ask for an empty cache.

**Restart (same image, same size): snapshot and restore.** This is a park
and wake on purpose. The proxy holds the sessions, vmmd writes the memory
snapshot, stops the VM and restores it into a fresh VM (same node, or another
for a drain). The pause is the park plus the restore, about 1 s at 512 MB.
It fixes a wedged guest or host process without touching Valkey's data.

**Resize, Valkey or guest upgrade, node drain: live handoff by replication.**
A snapshot cannot change the VM's RAM or the Valkey binary, so these copy the
data into a new VM:

1. schedd admits VM B (new size or image, any compute node) next to the
   running VM A. While both run, only A is billed.
2. B replicates from A (`REPLICAOF` through a vmmd vsock relay, as native
   Postgres replication does in ADR-1027). Sync is diskless, because the
   guest has no disk.
3. When B's replication offset is within 1 MB of A's, the proxy holds new
   commands for the cache, sends `CLIENT PAUSE WRITE` to A, and waits for
   B's offset to equal A's.
4. B is promoted (`REPLICAOF NO ONE`). The proxy re-dials every session to
   B and replays its state, as on wake (protocol, DB, name, and subscribed
   channels and patterns). Then it releases the held commands. The target
   write pause is p95 under 100 ms.
5. A stops. The service address now routes to B.

How the switch treats sessions in a pinned state:

- **Blocking command in flight.** It cannot complete on A while writes are
  paused. The proxy unblocks it on A, drops that reply, and re-issues it on
  B with the remaining timeout.
- **Open `WATCH`/`MULTI`.** The proxy waits up to 5 s for `EXEC`. After that,
  `EXEC` returns the nil "watched key changed" reply, which clients already
  retry.
- **Client tracking.** The proxy sends a flush-all invalidation and
  re-enables tracking on B.

**Memory during the handoff.** A full sync forks Valkey inside A. Copy-on-write
can need up to the written share of the dataset again. For the handoff,
admission charges A's node an extra `min(used_memory, size) / 2`, and vmmd
raises A's cgroup limit by the same amount. This is the most likely failure,
and its outcome is the safe one: if A comes near the raised limit, the
handoff is cancelled before A is at risk, then retried at a quieter time,
with an `info` warning to the customer.

**Resize down.** If `used_memory` exceeds the new size, the API answers
`409 cache_too_full_to_shrink`, unless `--evict` is given. In that case
`maxmemory` is lowered on A first, Valkey evicts by its policy, and the
handoff follows.

**Version direction.** Replication from an older Valkey to a newer one is
supported. Rolling back to an older Valkey can fail if the RDB format
changed. That rollback is refused, and the cache stays on the newer
version.

**Upgrades in the fleet.** A new Valkey minor or guest-init makes caches
`stale`. A running stale cache is handed off with no data lost in the
account's maintenance window, or at once for a security fix. A parked stale
cache is restored from its snapshot when it wakes, then handed off in the
background. Target: patched Valkey across the fleet within 72 h of an
upstream security release, with no cache emptied by it.

Node failure and crashes inside the VM still lose a running cache's data.
This ADR keeps the owner's cache-only choice for those.

### Plans and billing

| Plan | Caches | Max size per cache |
| --- | ---: | ---: |
| Free | — | — |
| Hobby | 1 | 512 MB |
| Pro | 3 | 512 MB |
| Scale | 10 | 512 MB |

- Free answers `403 managed_redis_not_in_plan` (as ADR-20261110184700 for
  Postgres). A Compose `redis` on Free is not provisioned, and the deploy
  names the plan as the reason.
- **Running** caches are billed like apps: VM RAM per running second against
  the plan's compute allowance and overage. **Parked** caches cost snapshot
  storage only, counted in the existing snapshot storage allowance. No new
  meter.
- Counts were confirmed by the owner on 2026-12-01 (amendment 4); a cache
  does not take an app slot.
- An account that falls below its plan has its extra caches stopped
  (snapshot dropped) and deleted after 30 days through the delete grace
  period. CPU-abuse rules apply to cache VMs as to apps.

### Compose and `gregale dev`

- A Compose service whose image is `redis`, `valkey/valkey`,
  `redis/redis-stack-server` or `bitnami/redis` becomes a managed cache
  named after the service, sized from `--maxmemory` in its `command:` if
  present (capped at 512 MB), else 128 MB. Sibling services reach it by the
  Compose name.
- `gregale dev --redis` runs a local Valkey container. `--service-override-file`
  already accepts `REDIS_URL`.

## Phasing

1. **Image and VM.** Valkey image and cache boot mode. On metal: measure
   overhead MB, cold boot and park/restore at 32–512 MB, and check that keys,
   TTLs and Valkey's state are right after restore.
2. **RESP-aware proxy.** Data-command classification, pinned states,
   activity reporting to vmmd, held sessions with state replay, proxy-side
   `AUTH`. Unit tests on a recorded corpus from go-redis, redis-py, ioredis,
   Jedis/Lettuce and Sidekiq.
3. **apid and CLI.** `/v1/redis/*`, hidden `kind=cache` app, bindings,
   entitlements, 7-day snapshot lifetime, past-plan lifecycle,
   `gregale redis …`, flag `managed_redis` (dark).
4. **Compose.** Provisioning from Compose, sibling-name resolution, and the
   microservices-demo `cartservice` unchanged as the acceptance test.
5. **Handoff.** Restart through snapshot restore, live replication handoff
   for resize, upgrade and drain, and fail-safe abort. On metal, a write
   loop (go-redis, ioredis) runs through 100 handoffs at 512 MB with zero
   lost acknowledged writes, and the pause is measured. This must pass
   before GA.
6. **GA gate.** `docs/redis.md` and the `docs/storage.md` table, capability
   row, runbook (node loss, security roll), a journey in the full prod run
   covering park → held session → wake, then owner approval to release the
   flag.

## Implementation status

**Slice 1 (control plane), built dark behind the `managed-redis` capability
(preview).** It differs from the design above in these interim ways, each
closed by a later slice:

- **The cache app is visible.** It is an ordinary internal app named after
  the cache, and it counts towards the plan's app limit. It is not yet
  hidden. imaged refuses any image on it other than `api.ManagedValkeyImage`.
- **No password** (see "Addressing and auth"). A binding writes
  `redis://<name>.svc.gregale:6379`. An earlier build derived a per-cache
  password from apid's host HMAC key; it was removed with this decision.
- **Hobby's largest cache is 384 MB, not 512.** Hobby's largest instance is
  512 MB, and the VM needs 64 MB plus `maxmemory`/8 on top of `maxmemory`.
  Pro and Scale get 512 MB. `api.ManagedValkeyMaxMemoryFor` derives this
  from plan RAM.
- **Amendment 1 (2026-11-28): fragmentation headroom scales with size.**
  A flat 64 MB was too little: a 128 MB cache filled with 1 MB values was
  OOM-killed in its 192 MB VM at 138 MB RSS and restarted empty (prod hunt).
  The VM is now `maxmemory + 64 + maxmemory/8` MB
  (`api.ManagedValkeyVMRAMMB`): 128 → 208 MB, 512 → 640 MB. Billing and
  admission follow the VM RAM, so a cache costs more per advertised MB; the
  alternative, keeping the VM size and lowering Valkey's `maxmemory` below
  the size the customer chose, would advertise memory the cache can't use.
  Existing caches move to the new VM size on their next `redis update` or
  resize (the handoff recomputes RAM).
- **Amendment 2 (2026-11-30): usage samples and cache alerts.** Owner asked
  for usage stats in `redis get` and alerts on memory, evictions and a cache
  restarting empty. A sampler that opened its own connection would wake
  parked caches and count as activity, so sampling rides on client sessions:
  a `redisSession` whose leg is attached, with nothing outstanding and no
  MULTI, WATCH or subscription, sends one `INFO server memory stats clients
  keyspace` before forwarding the client's command, at most once a minute per
  cache per gatewayd-internal, and reads that reply itself
  (`pkg/gateway/redis_stats.go`). Samples go to
  `managed_valkey_cache_samples` (7 days), written off the session path; a
  full queue drops them. A cache nobody uses has no samples and its memory
  cannot change. Each sample stores the eviction delta against the previous
  sample of the same Valkey `run_id`, and marks a reset when a new `run_id`
  appears on a deployment that already had another: a snapshot wake keeps
  the `run_id`, and a resize or update is a new deployment. `GET
  /v1/redis/{name}` returns the latest sample as `usage`. Alert metrics
  `cache_memory_used_pct` (highest sample), `cache_evicted_keys` and
  `cache_resets` are app-scoped on the cache's app, webhook action only, with
  route-alert windows; presets `cache_memory_high` (≥ 90% over 15 min) and
  `cache_reset` (any in 1 h). The cache guard allows the alert rule and
  preset routes on a cache's app, and those routes accept only the cache
  metrics there (and the cache metrics only on a cache), so no rule can roll
  back, demote or promote a cache. The first sample of a run counts no
  evictions (it has no baseline), an out-of-order insert re-bases the run's
  next sample, and the memory metric reads only the newest deployment's
  samples, so a resize clears it at once. The gateway picks where a reply
  goes only once it starts arriving, so the INFO reply can never reach the
  client.
- **Amendment 3 (2026-12-01): caches declared in gregale.yaml.** A cache
  bound only to an existing app, so a new app that needed Redis took deploy,
  bind, deploy again, and its first deploy failed its health check. Owner
  decisions: a `caches:` list in gregale.yaml shaped like `databases:`
  (`cache`, `env` default `REDIS_URL`, `app`, `create` with `memory`,
  `eviction_policy`, `idle_timeout`); a missing cache fails the deploy unless
  its entry has `create:`; `create:` applies only at creation, so an existing
  cache with other settings is left as it is and the deploy prints the
  `gregale redis resize` that applies them (a resize moves the cache to a new
  VM and closes its connections, which a deploy should not do silently); and
  removing an entry unbinds the cache at the next deploy. A production deploy
  applies the list after the app exists and before the upload, as it does
  databases, so the first deployment starts with the URL. To remove only
  what the manifest added, `managed_valkey_cache_grants` records each
  binding's variable and source (`cli`, `compose`, `manifest`). A hand
  binding takes a manifest one over, but a manifest bind never takes a hand
  or Compose binding over: the row keeps its source, and the deploy leaves
  such a binding alone (it warns when gregale.yaml asks for another
  variable). The deploy first creates the missing caches, so a refused
  create changes no binding; then it unbinds its app's `manifest` bindings
  that the manifest no longer declares, or declares under another variable,
  and asks apid to remove the variable too (`DELETE
  …/bindings/{app}?unset_env=true`), which apid does only while the variable
  still holds that cache's URL, and before it removes the grant, so a failed
  unset leaves the binding listed for a retry; then it binds. A bind sets the
  variable before it records the grant, so a refused bind records nothing.
  Hand and Compose bindings are never removed by a deploy, and a deploy
  without a gregale.yaml changes nothing. `gregale add redis` writes the
  entry (and creates the file when missing), leaving out `create:` when
  another app's entry already creates the cache, and, when the app exists,
  creates and binds the cache at once: as a manifest binding in the app's
  own checkout, as a hand binding otherwise, since another app's deploys
  never read this gregale.yaml. The CLI sends `source` only for a manifest
  binding and, against an apid from before this amendment (which refuses
  unknown fields), binds again without it. The deploy plan shows a `redis:`
  line. Caches bind the default scope, so environment deploys do not apply
  the list.
- **Server commands are blocked with `rename-command`,** not an ACL user,
  because the server is configured on the command line only.
- **Idle (slice 2, built).** The service TCP proxy runs a RESP-aware session
  for cache targets (`pkg/gateway/redis_session.go`). After 30 s with no
  data command, no outstanding reply and no pinned state, it closes the
  upstream leg, and vmmd's idle timeout then parks the cache. It keeps the
  client connection open and answers `PING`, `QUIT` and `RESET` itself. It
  re-attaches on the next command, replaying `HELLO`, `AUTH`, `SELECT` and
  `CLIENT SETNAME` (`AUTH` only if the client sent one).
- **Compose (slice 3, built).** `redis`/`valkey` services in a project deploy
  become caches named `<project>-<service>` (other environments add the
  environment and a hash), when the `managed-redis` capability is on for the
  account and the plan has room. A key that is already set keeps its value.
  The deploy plan lists each provision or the reason there is none.
- **Restart, resize and upgrade (slice 4, code written, not yet run on metal).**
  - `POST /v1/redis/{name}/restart` is schedd's ordinary restart, which
    snapshots the running VM and wakes from the snapshot. `fresh` is never
    used for a cache.
  - `PATCH /v1/redis/{name}` (size, eviction policy; shrinking needs
    `evict`) and `POST /v1/redis/{name}/upgrade` deploy
    `api.ManagedValkeyHandoffCommand`. Within a 15-minute window from
    creation, the new VM starts with TCP closed, replicates from the cache's
    own service address (which reaches the running VM, because the new
    deployment has no traffic), pauses writes there (`CLIENT PAUSE WRITE`,
    at most 300 s), waits for its offset to match, promotes itself, then opens
    port 6379. Readiness passes, the ordinary rollout moves traffic, and the
    old VM stops. Client sessions re-attach to the new VM on their next
    command. Any failure exits before the port opens and lifts the pause, so
    the old VM keeps serving. After the window, a cold boot of that
    deployment starts empty, like any cache cold boot.
  - This replaces the vsock replication relay above. Replication goes
    through the cache's own service address instead. The proxy passes a
    cache's calls to itself raw, because replication bytes are not commands.
    For every customer session it refuses `CONFIG`, `REPLICAOF`, `SLAVEOF`,
    `SYNC`, `PSYNC`, `REPLCONF` and the renamed commands. Valkey keeps these,
    because the handoff needs them.
  - Verified on metal by `TestManagedRedisMetal`, run
    redis-20261118T234819:
    - the service authorizer admits a cache calling its own address;
    - the rollout runs the new VM next to the old one under the cache's
      `max_instances: 1`;
    - `CONFIG SET port` opens TCP on a running Valkey 8.1.4.
  - Still open before release: the 100-handoff no-lost-writes test from the
    phasing list.
  - Metal runs added three requirements:
    - A resize first wakes the cache and waits up to 60 s for a running
      instance, while the RAM still matches. A parked cache's snapshot
      cannot restore once the app's RAM changes, so the source would
      cold-boot empty. If it does not wake in time, the call returns 503
      `cache_waking` and the cache is unchanged.
    - The handoff replicates from the cache's service IP, not its DNS name,
      and the cache app gets the plan's whole startup window.
    - A cache deployment counts as a raw TCP listener. Readiness is TCP
      accept, and there is no plan-default HTTP liveness probe, which had
      killed a woken cache about 50 s in. schedd recognises a cache by its
      image (`api.ManagedValkeyImage`), so the wake path needs no lookup.
- **Park keeps a cache's memory (slice 5, an exception to the snapshot
  rule).** The platform's snapshots are deployment cache, not the memory of
  the last run. Park reuses a healthy init capture, and a VM that served
  requests is discarded for a clean recapture (ADR-20261115113000).
  - Metal run redis-20261118T060901 showed what this does to a cache:
    SET, park, then a wake from the primed init capture, and GET returned
    nil.
  - For a managed cache only, schedd's park now always captures the
    running VM (`keepsMemoryAtPark`). It never reuses a capture and never
    queues a clean recapture.
  - imaged publishes that capture in place of the deployment's live row
    (`isManagedCacheDeployment`). For any other app it keeps the older row
    and drops the new capture.
  - Wake restores the newest live row, as before.
  - The old row is retired in the same transaction that publishes the new
    one (`state.WithReplacedSnapshot`), so a wake always finds a row.
    Retiring the old row in a separate statement left a window, and a wake
    120 ms after park cold-booted the cache empty (run
    redis-20261118T230904).
  - Clean recapture exists so one request's state cannot reach later
    requests. That concern does not apply here: the cache's memory is the
    customer's own data, and it is restored only into the same cache.
- **A handoff never goes live without its snapshot.** An ordinary
  deployment whose prime capture fails goes live without a snapshot, and its
  first request cold boots (deploy-path review P13). A handoff deployment
  cannot do that. Its prime VM holds the copied data, and a cold boot runs the
  copy again from the cache's own address, which after cutover is the new VM
  itself, so port 6379 never opens. In the soak run redissoak-20261121T120457
  the cache was down, and its data lost, after one failed capture.
  - schedd now fails such a prime instead (`isManagedCacheHandoff`). The
    rollout aborts and the running VM keeps serving with its data.
  - Its writes stay paused until the handoff's `CLIENT PAUSE` expires, at most
    300 s. They are delayed, not lost.
- **A handoff cuts over at once, never by canary.** The safe-by-default
  release policy (ADR-1446) gives a production deploy of an app that already
  serves a 4-step canary. On prod (2026-11-23, first run with
  `service_tcp` on) a resize's handoff deployment got one, so the old VM
  kept serving for 7m40s beside the new one. That outlasts the 300 s write
  pause, so the old VM could acknowledge writes that were dropped with it. A
  canary or 5xx rollback has nothing to offer a cache anyway: the old VM's
  copy goes stale as soon as the handoff starts. `release.ApplyDefault` now
  leaves every deploy of a cache app immediate (ADR-1446 amendment of
  2026-11-23), and the prod journey fails a resize whose handoff takes over
  3 minutes.
- **Unchanged:** the stateful-image deny-list. `valkey` is not on it today,
  and adding it would break customers who deploy Valkey themselves. Owner
  decision 2026-11-25: it stays off the list; managed Redis is the easy path,
  not the only one.
- **Valkey upgrades (2026-11-25):** a cache deployment may run any image in
  `api.ManagedValkeyImages()`; imaged refuses any other image on a cache app.
  schedd gives the raw TCP probes to a deployment that runs one of them with
  the command apid gives a cache (`api.IsManagedValkeyCommand`). A customer's
  own app on the official Valkey image keeps its own probes. A new Valkey image
  ships in two releases. The first adds it to the list. The second makes it
  `api.ManagedValkeyImage`, which apid deploys. A schedd that did not know
  the image would give the cache the HTTP liveness probe, which kills a cache
  about 50 s after it starts, so apid must never deploy an image the previous
  release does not accept. Existing caches keep their image until their
  next handoff moves them: `gregale redis update`, a resize and an
  eviction-policy change all deploy `api.ManagedValkeyImage`, so a resize
  also upgrades the cache. An image leaves the list
  only once no cache deployment runs it. A cache whose image left the list
  would get the HTTP liveness probe on its next wake and be killed. Before
  removing an image, this query on the control-plane database must return no
  row for it:
  `SELECT d.image_digest, count(*) FROM managed_valkey_caches c JOIN apps a ON a.id = c.app_id JOIN deployments d ON d.app_id = c.app_id WHERE a.status <> 'deleted' AND d.status IN ('imaging', 'live') GROUP BY 1;`
  (A deleted cache app can keep a `live` deployment row, but it never wakes.)
  First use: 8.1.4 → 8.1.12 (9 live caches on 8.1.4 on 2026-11-25).
  Step 1 (#8091) added 8.1.12 to the list; step 2 makes it the image apid
  deploys and keeps 8.1.4 accepted for the caches that still run it.
  Checked before step 2 (2026-11-26): `TestManagedRedisMetal` passes on
  8.1.12 (create, park and wake, restart, resize handoff; native run
  redis-20261126T072526, leakcheck clean). The real handoff script also copied
  an 8.1.4 cache (apid's server command, 5,000 keys, a writer running) into
  8.1.12 in containers: the new VM promoted itself, opened 6379 after 5 s and
  held every acknowledged write (127 of 127).
  Rolled out 2026-11-27: prod (rc.382+) created a new cache on 8.1.12, and
  `gregale redis update` moved the two remaining 8.1.4 caches in about 45 s
  each, keeping their data. With no 8.1.4 cache left outside deleted apps,
  8.1.4 left the list.
- **Cross-account isolation verified on prod (2026-11-25):** an app in
  another account cannot reach a cache. Service addresses are indexes within
  each account, so the proxy resolves a foreign cache's address in the
  caller's own account and refuses it (`unknown_service`). DNS gives a
  foreign cache's name and a name that does not exist the same answer, so it
  does not reveal which caches exist. The authorizer requires the same owner
  (`servicebinding.NewAuthorizer`) before any cache grant applies.

- **Amendment 4 (2026-12-01): GA product calls.** Owner decisions:
  - **Availability.** The `managed_redis` flag goes to every Hobby, Pro and
    Scale account as a preview once the merged Redis work (#8205, #8219,
    #8251, #8294, #8327) is released and passes the prod checks.
  - **Name.** The CLI noun stays `redis` and the binding variable
    `REDIS_URL`, which is what people and agents look for. The product is
    titled "Redis-compatible cache (Valkey)", not "Managed Redis", in the
    docs, the capability catalog, CLI help and error titles. The
    `managed-redis` capability id, the `managed_redis` flag and the
    `managed_redis_*` error codes are identifiers and stay. Legal looks at
    the wording before GA.
  - **Counts.** Hobby 1, Pro 3, Scale 10 stay, now `api.RedisCachesMax` in
    pkg/api/limits.go. A cache no longer takes one of the plan's app slots:
    like sandbox templates, its app counts in its own pool. Admission marks
    the cache's app (`App.ManagedCache`), so `CreateAppIfUnderQuota` checks
    it against the cache limit inside its transaction, and the app counts
    leave out every app with a `managed_valkey_caches` row. On a smaller
    plan the oldest caches within the new limit keep waking; the rest are
    refused with `managed_redis_limit` (`state.AppsOverPlan`).
  - **Billing.** Unchanged: a running cache is billed as its VM's RAM plus
    8 MB per second against the plan's GB-h, like an app. The cost report
    (`gregale billing costs`, `GET /v1/billing/costs`) names caches
    (`redis_cache_app_ids`) and shows them on their own lines with a
    subtotal, and `redis create` and `redis get` print the VM size and the
    GB-h a month if the cache never parks (`api.ManagedValkeyAlwaysOnGBHours`).
    Invoices carry totals only, with no line items, so a cache line on the
    invoice waits for invoice line items.
- **Amendment 5 (2026-12-05): environments, idleness and read access.**
  Prod bug hunts 3–5 (rc.391–rc.394) found that a project environment
  copied production's `REDIS_URL`, so staging read and wrote the production
  cache. Owner decisions:
  - **A binding serves one environment.** `managed_valkey_cache_grants`
    gains `scope` (default `default`, expand-only migration). `redis bind
    --environment ENV` writes the variable in that environment's scope and
    grants only its deployments; without it the binding is production's.
    The service TCP proxy checks the calling deployment's scope against the
    grant (`environment_denied`); a caller without a grant is held to
    production. An environment copy drops the copied cache URLs
    (`cache_variables_removed`), so a new environment has no cache until one
    is bound to it. Deleting an environment revokes its bindings; Compose
    caches made for it (`<project>-<env>-<service>`) are left unbound and
    named in the delete preview, for `redis delete`.
  - **Idle means no data commands.** Unchanged in code (the gateway's
    Redis session already detaches idle connections); documented, with the
    pub/sub, tracking, `MULTI` and `WATCH` exceptions.
  - **Read keys see command names only.** `redis exec` tasks returned to a
    caller without `deploy:write` keep the command name and drop its
    arguments, reply and error text.
  - **Restoring a deleted cache is allowed** and says the cache starts
    empty; its data snapshots go at delete.
  - Smaller fixes in the same change: error replies reach the CLI
    (`redis_error`), `redis exec --json`, a history table
    (`managed_valkey_cache_history`) keeps billing's cache labels after
    delete and purge, `redis update` of a current cache answers
    `up_to_date`, `redis restart` waits for a running change, `redis get`
    shows running/starting/parked, Compose caches take the service's
    `--maxmemory`, memory limit and `--maxmemory-policy` (and `valkey`
    images), `project export` writes cache services, and MCP gains
    `gregale_plan_redis`.
- **Amendment 6 (2026-12-06): `gregale redis connect`.** Interactive app
  task sessions (ADR-1037) are on in production, so the interactive client
  planned after `redis exec` is built the way `postgres connect` is. Owner
  decisions:
  - **The session rides a bound app.** `POST /v1/redis/{name}/sessions`
    (`{app, environment, read_only}`) admits one interactive, non-tty task
    of an app bound to the cache for that environment (default production;
    `--app` picks among several), running the ADR-1037 port-forward
    built-in to `<cache>.svc.gregale:6379`. A cache with no binding for the
    environment is refused (`redis_not_bound`) with a `redis bind` hint.
    The task is the bound app's: same VM size, billing, per-plan session
    cap and audit row as any session. No new VM kind.
  - **Full or read-only.** A `deploy:write` caller gets full access, the
    same as `redis exec` with arguments. `--read-only`, and every caller
    holding only a read scope (`apps:read`), gets a read-only session: the
    task's attach record carries `redis_read_only` (expand-only migration),
    the service proxy looks it up for the caller's address with the same
    lease fences as its caller lookup, and the proxy's Redis session answers
    every command outside `api.ManagedValkeyReadOnlyCommands` (Valkey's
    `@read` commands plus connection, pub/sub receive and `MULTI`/`WATCH`)
    with `-NOPERM`. Scripts are left out, even the `_RO` ones: a script can
    keep the cache busy for every client, and `SCRIPT KILL` is not a read.
    `CLIENT REPLY` is left out too. The check is in the proxy, so no client
    can lift it. The gateway's attach endpoint accepts a read scope only for
    a task marked `redis_read_only`; every other attach still needs
    `deploy:write`.
  - **Rollout.** A node whose gatewayd-internal predates the check would let
    a read-only session write, and release N-1 runs beside N. apid admits
    read-only sessions only with `FAAS_REDIS_READ_ONLY_SESSIONS=1`, set once
    every gatewayd-internal carries the check. Until then `--read-only` is
    refused (`redis_read_only_unavailable`) and a session needs
    `deploy:write`. The check shipped in v0.1.18-rc.400; prod turned the
    gate on by hand on 2026-12-08, and the release after rc.400 makes it the
    default (`FAAS_REDIS_READ_ONLY_SESSIONS=0`, `false`, `off` or `no` turns
    it off for an installation whose nodes run an older gatewayd-internal).
    Release compatibility covers N beside N-1 only, and apid upgrades before
    the nodes, so an installation that upgrades past rc.400 in one step sets
    the gate off until every node runs the new gatewayd-internal. apid does
    not check node versions itself: the gate is an operator switch, and an
    automatic check would only cover an upgrade path we do not support.
  - **Carrier app on Postgres.** Through rc.400 the Postgres store listed a
    cache's grants without their `app_id`, so `redis connect` found no
    carrier and answered "not bound" (or "no such app" with `--app`) on
    every Postgres installation; only the in-memory store filled it. The
    release after rc.400 reads `app_id` with the grant.
  - **Ending a session.** `DELETE /v1/redis/{name}/sessions/{id}?app=APP`
    ends a session task of that cache; the CLI calls it when the attach
    fails so the VM does not run on. A read key may end a read-only
    session, which the app task route's `deploy:write` would refuse.
  - **Open question.** A read key reading the cache through a read-only
    session sits beside the 2026-12-05 decision that `redis exec` output is
    hidden from read keys. The owner's decision for this amendment admits
    read keys; the rollout switch keeps that off until confirmed.
  - **Client.** The CLI runs a local `valkey-cli` or `redis-cli` against
    the tunnel (arguments after `--` go to it). Without either it opens a
    built-in prompt: redis-cli quoting, line editing and history, replies
    printed as `redis exec` prints them. `--proxy` keeps only the tunnel
    open for another client. No password exists to print: the proxy
    authorizes the task VM.
  - Opening the tunnel never wakes the cache; the first command sent through
    it does, and an idle session detaches like any client.
  - The reply reader and formatter `redis exec` used in guest-init move to
    `pkg/rediscli`, shared by guest-init and the CLI prompt.
- **Amendment 7 (2026-12-06): a crash comes back empty, never older.** The
  durability table promised that a crash or node loss while running loses
  the data. In code it rolled back instead: nothing retired a cache's
  capture after a wake, so the next wake after a crash restored the last
  park, bringing back keys deleted since. Live rows are also kept per CPU
  platform (ADR-20261024225612 amendment 1), so a wake on another CPU type
  could restore an even older capture. Owner decision: come back empty.
  - Once a VM of the cache is RUNNING, however it booted (restored, cold
    booted, or a restore that fell back, including the node-local fallback
    that keeps its capture for other nodes), schedd retires exactly the
    captures the wake read before booting it, both tiers and all
    platforms. It names them by ID, with no clock compared, so a park's
    newer capture is never touched. It does so after the wake answers, off
    the app lock, so wake latency is unchanged, and schedd's shutdown waits
    for it like the wake's other bookkeeping.
    A crash or node loss while running then cold-boots the
    cache empty. A clean park captures again, so park and wake still keep
    the data. A restore from a lineage parent's capture
    (ADR-20261031193635 slice 5b) is left alone: that capture is no
    snapshots row of the cache's own.
  - When imaged publishes a cache's park capture it retires the
    deployment's other live captures, so only the newest capture can ever
    be restored. A capture that publishes late, while a live VM of the
    deployment other than its source exists, is older than that VM's data:
    imaged retires the capture itself instead. What remains is a narrow
    race (a wake that read the snapshots, then inserted its instance after
    a late capture's publish and check); the next park replaces that
    capture.
  - A cache takes no warm capture. Its park keeps one capture, the init
    capture of its final memory; a warm capture taken earlier in the park
    would be an older second copy, and a park that fresh traffic cancels
    after the warm capture would leave it live beside the running VM.
  - A cache parked on a node that is then lost keeps its data: park
    captures are written to object storage before their row is published
    (`node_join` forbids node-local `snap/`). That the capture restores on
    a node of another CPU model is checked by a two-node metal test, not
    assumed.
  - A handoff deployment (live handoff above) restored and then crashed
    cold-boots its handoff command; after its deadline that starts an empty
    server, as any cache crash does.
- **Amendment 8 (2026-12-06): `gregale redis export` and `import`.** Owner
  decisions: an RDB file, moved by the CLI, with no platform change.
  - **Through the session tunnel.** Both commands open the amendment 6
    session (same binding, `--app`, `--environment`, billing and audit) and
    talk RESP over it. The proxy refuses `SYNC` to customer sessions, so
    Valkey never streams its own RDB. Export instead runs `SCAN`, then
    pipelined `DUMP` and `PTTL`, and writes the payloads as an RDB file:
    a `DUMP` payload is a key's RDB value encoding plus a version and
    crc64, so the values are copied as raw bytes, never decoded. Import
    reads the file (`pkg/redisrdb`: every value type except modules and Redis 7.4 hash
    field expiry, with LZF and integer keys) and replays each key with `RESTORE`
    (`ABSTTL` for expiries), batched. Export asks for a read-only session
    and falls back to a full one while those are switched off.
  - **Import refuses a non-empty cache** unless `--merge` (`RESTORE
    REPLACE`) or `--replace` (`FLUSHALL SYNC` first, typed confirmation
    or `--yes`; from standard input only `--yes`). Nothing is written until
    the file is known to load: a probe `RESTORE` with a 1970 expiry checks
    that the cache reads its RDB version, and a regular file is read whole
    (records and checksum) first. `--replace` from standard input copies
    the stream to a temporary file and checks it whole the same way before
    emptying the cache; a stream merged or loaded into an empty cache is
    checked as it loads. A key the cache refuses later stops the
    import; the keys already loaded stay and are counted.
  - **Best effort, not point in time.** The cache keeps serving during an
    export; each key is consistent, the file as a whole is not. Documented;
    no `CLIENT PAUSE`, which would stall every writer.
  - Not loaded: databases other than 0, module values, function
    libraries (counted and reported), keys already expired. A file of
    Redis 7.4+ (RDB 12) is refused by `RESTORE` with the version named.
  - The export file is written beside the target and renamed into place
    only after the last key, so a failed export leaves no partial dump.
    An export to standard output cannot be taken back; its error says the
    redirect holds a partial dump. With `--json` the result goes to
    standard output when `--output` is set, to standard error otherwise.
  - The file header follows the dumped version: `REDIS` and four digits,
    or `VALKEY` and three from RDB 80 (Valkey 9), which loads only its own.
- **Amendment 9 (2026-12-07): a replaced VM stops at the switch.** The
  100-handoff soak (2026-11-22) found reads reaching the replaced VM for up
  to one reaper interval (about 80 s) after a resize went live. Its writes
  stay paused, so no acked write was lost, but every read it answered was
  stale. Cause: schedd drained it like an app's superseded instance, with
  the 30 s request grace and then a park, and a cache's pooled clients keep
  both busy, so the reaper's repair stopped it.
  - A managed cache's superseded or ended deployment gets no request grace,
    and its VMs are stopped, never parked. The new VM already holds the
    data, and a park would capture an older copy that amendment 7 retires
    anyway. Client sessions re-attach to the new VM on their next command.
  - The same applies on the reaper's repair path.

- **Beta (2026-12-09).** ADR-20261208222405 (proposed) moves caches to
  beta on Hobby, Pro and Scale with pricing, size cap and counts unchanged;
  the flip waits for `TestManagedRedis` on production on the release with
  #8603 and #8617.

## Rejected alternatives

- **Database nodes (first draft of this ADR).** Owner chose compute nodes.
  They already have scale to zero, placement, billing and private TCP, and
  a cache needs no volume.
- **Close connections at park and let clients reconnect.** Simpler, but
  many clients surface the first failed command as an error (Jedis without
  pool validation, redis-py without `retry_on_error`). Holding sessions in
  the proxy costs one per-session state record.
- **Treat any byte as activity (today's ADR-576 rule).** A pooled client's
  `PING`s would keep every cache awake forever, so it would never scale to
  zero.
- **Cold-boot on resize, upgrade or restart.** Rejected by the owner
  (2026-11-16): planned operations must keep data.
- **Resize by virtio-mem only.** It would avoid a copy for size changes, but
  it is still a proposal (ADR-20261027090015 §7) and cannot change the
  Valkey binary. The handoff covers every case with one mechanism. virtio-mem
  can later make growth copy-free.
- **Move data by `SCAN` + `DUMP`/`RESTORE` from the proxy.** No fork, but
  writes during the copy need dual-writes and ordering rules. Replication
  already solves that.
- **Cold-boot on wake (no memory snapshot).** Wake would empty the cache
  every time, so an idle cache would be worthless.
- **Provider adapter (Upstash), native KV over HTTP, shared multi-tenant
  Valkey.** Rejected earlier for latency and margin, incompatibility, and
  cross-tenant blast radius.
- **Redis 8, Dragonfly, KeyDB.** Licences (RSAL/SSPL/AGPL, BSL) or
  maintenance. Valkey is BSD.

## Open questions

- Product name: decided in amendment 4 (`redis` noun, "Redis-compatible
  cache (Valkey)" title); legal still confirms before GA.
- The 7-day parked snapshot lifetime is provisional.
- Park snapshots of caches are stored off-node (amendment 7); a two-node
  metal test still has to show one restoring on another node.
