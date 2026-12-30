# ADR-149 · Prepare unused network namespaces before a wake

- **Status:** accepted; on by default since 2026-10-12; spare lifetime amended 2026-10-17; sandbox sessions amended 2026-12-21 (amendments below)
- **Date:** 2026-09-05
- **Amends:** spec §6.2 resource allocation timing and §7 network setup timing.
- **Decision:** vmmd may hold a bounded cache of fresh network namespaces which
  have never hosted a VM. The default was disabled until 2026-10-12 and is
  now `DefaultPreparedNetworkCacheSize` (4). `prepared_networks` in
  vmmd.toml, overridden by `FAAS_PREPARED_NETWORKS`, selects 0–16 entries.
  Each entry reserves a unique allocator slot, UID, IP, veth pair and TAP and
  contains the complete default network policy and requested egress cap.
  Reservations are counted separately from admitted VMs: they have no guest
  memory, VMM process or tenant cgroup. All limits live in `pkg/api/limits.go`.
- **Ownership:** Claim atomically transfers the reserved slot to the requested
  instance and binds the namespace to `fc-<instance>`. The former cache name
  is removed before VMM startup. An entry can be claimed only once. Normal
  VM teardown destroys it; a namespace used by a tenant never returns to the
  cache. Duplicate instance IDs cannot replace an existing lease.
- **Policy:** Initially, builders, static egress IPs, per-app allowlists and
  operator bundles use ordinary setup. Eligible entries must match the rate,
  conntrack cap and address base, and the complete resulting network config
  is compared again after request validation. A mismatch rebuilds the network
  through the ordinary setup path before starting any VMM.
  The documented default guest-port representations (`0` and `8080`) are
  equivalent for this comparison: both install the same `:8080` DNAT rule.
  All other identity and policy fields still require exact equality; invalid
  ports are not normalized into eligibility.
  *Amended 2026-09-24:* the guest port is not part of the cached policy. A
  custom port (1–65535) is eligible. When a claimed entry differs from the
  request only in its guest port, vmmd replaces the entry's `prerouting`
  chain, the only rules the port renders, with the request's DNAT rules in
  one `nft -f` transaction before any VMM starts. If that fails, vmmd
  rebuilds through ordinary setup. Before this, every app on a non-default
  port (Node's 3000, Python's 8000) rebuilt its namespace on every wake:
  prod measured 40–114 ms of `setup_network` on 24 of 24 such wakes, while
  8080 apps on the same node hit the cache every time.
- **Lifecycle:** Replenishment follows successful wakes and runs in one daemon
  worker with bounded operations. Entries expire after 60 seconds. While a
  configured cache remains enabled, the most recently observed eligible policy
  stays prepared; these host network objects have no VMM, guest memory, CPU or
  tenant cgroup. Maintenance runs every 15 seconds and
  replaces unused entries aged 30 seconds before they become unclaimable.
  This prevents an old spare in a partially consumed pool from expiring
  between maintenance ticks. Refresh uses the existing capacity and teardown
  rules. A policy change evicts obsolete unused entries.
  Shutdown drains unused networks after RPC shutdown. Failed teardown keeps
  the slot reserved and retries, rather than exposing a surviving network to
  another VM. Startup removes only UUID-qualified `fc-prepared-*` names left
  by an interrupted daemon; claimed instance names use ordinary VM recovery.
  *Amended 2026-10-17 (H10-141):* entries now stay claimable for one hour
  (`PreparedNetworkCacheTTLSeconds`) and are replaced at 30 minutes;
  maintenance still runs every 15 seconds (`PreparedNetworkMaintenanceSeconds`)
  so failed teardowns are retried as before. At 60 seconds an idle node
  rebuilt every spare each 45 seconds. Each rebuild writes about fifteen
  kernel bridge-port and networkd carrier lines, about 4,800 journal entries
  an hour with the default four spares. That was 96% of an idle production
  compute node's journal: the 512 MiB journal held four days instead of
  `MaxRetentionSec=7day`, and `FaasHostJournalNearLimit` fired continuously.
  Age was never a correctness guard: a claim re-checks namespace identity,
  veth ownership and the complete network config, and any mismatch uses
  ordinary setup.
  [ADR-460](460-prepared-network-policy-retention.md) proposes preserving fresh
  spares for other exact policies within the same global capacity, replacing
  only one oldest spare when a new target policy is absent from a full pool.
- **Sandbox sessions (amended 2026-12-21):** registries- and web-mode
  sandbox sessions without per-session egress rule sets may claim prepared
  networks, behind the vmmd switch `prepared_sandbox_networks`
  (`FAAS_PREPARED_SANDBOX_NETWORKS`, default off; Ansible
  `vmmd_prepared_sandbox_networks`). Before this every sandbox session built
  its namespace inline: 0 of 118 networked session wakes on bhs-3 hit the
  cache while apps hit about half, and on prod (14 days, 222 cold starts) a
  registries session started in 357 ms p50 against 252 ms with no network,
  vmmd's host wake 84 ms against 23 ms. A sandbox policy adds the session's
  mode and plan (which fix its egress ports, guarded guest MAC, DNS gate and
  connection limits, ADR-20261027090013 §6/§10 and ADR-20261112121456 §2)
  and the IPv6 decision Wake makes for it; the spare is rendered by the same
  functions Wake uses, so the complete-config check still decides reuse.
  Agent-tunnel, broker and dedicated-address rules are host rules keyed by
  the lease and are installed after the claim, as before. Web sessions with
  allow/deny rule sets, sessions without a network, execution and agent-run
  VMs, quarantined forks and nodes with the DNS gate off use ordinary setup.
  Sandbox and application spares share the existing capacity under
  ADR-460's retention: the most recent policy is the refill target and a
  full pool replaces only its oldest spare. Prod sessions arrive in bursts:
  78% of registries and 64% of web cold starts (14 days) followed the
  previous start of the same mode on the same node within 30 minutes, the
  refresh age within which a spare stays claimable. Measured on the nested
  KVM test node (2026-12-21, Firecracker 1.17, registries sessions, 12 cold
  starts each, alternated): WakeSandbox took 638 ms p50 (605-656) with a
  prepared network against 664 ms (640-724) built inline; every prepared
  start claimed a spare and leakcheck stayed clean. Prod's host wake gap
  (84 against 23 ms) suggests a larger saving on the platform nodes; turning
  the switch on is the owner's decision after measuring there. **Turned on in
  the group_vars (2026-12-25):** on prod the inline build took 34-37 ms p50,
  overlapping the VM's launch, and all 342 starts in half an hour missed
  the cache (ADR-20261128180407 amendment 5). The pool grows from 4 to 12
  with it, one spare for each policy of a plan (app, registries and web, four
  plans): with four, sessions of a few plans would evict every app spare and
  apps would build their network inline. `node_join` renders the size, so it
  reaches nodes that never got the role's drop-in.
- **Refills yield to starts (amended 2026-12-30):** on the test machine
  (2026-12-26, 60 warm sandbox starts) the 18 starts that ran while a refill
  was due had a 172 ms median against 137 ms for the others, and all of the
  slowest 10% were among them. The refill was inferred from timing, not from a
  log. Before each network it builds, the refill now waits for the VM starts
  running on the host to end, for at most `PreparedNetworkRefillYieldMillis`
  (2 s). It does not wait while the pool holds no spare for the newest policy,
  since the next start would then build its network inline. A start that begins
  while a network is already being built still overlaps it.
- **Bridge identity:** Enabling the cache pins the bridge's current MAC address
  without changing its value. Automatic MAC selection from newly attached
  veth ports can invalidate running namespaces' cached gateway MACs. A first
  private hardware run exposed HTTP timeouts during replenishment on an
  automatically addressed bridge; the platform SSD bridge was already pinned.
- **Default on (amended 2026-10-12):** The Ansible `vmmd_service` role has
  set `FAAS_PREPARED_NETWORKS=4` since rollout, but compute nodes joined
  through `node_join` never received that drop-in. Their vmmd ran with the
  code default of 0, and prod restores paid `setup_network` p50 66 ms on
  every wake. The code default is now `DefaultPreparedNetworkCacheSize` (4),
  so the cache no longer depends on how the node was provisioned.
  `prepared_networks = 0` or `FAAS_PREPARED_NETWORKS=0` still disables it.
  Under `native_process_recovery`, which refuses the cache until claims are
  journaled ([ADR-568](568-environment-gitops-contract.md)), the default is 0;
  an explicit size is kept so vmmd still reports the conflict. On a host
  without the tenant bridge (`br-tenants`), a default-sized cache is skipped
  with a warning, and wakes set up their networks inline; an explicitly
  configured cache still fails vmmd startup there. Production hosts get the
  bridge from `br-tenants-up.service`, which `faas-vmmd.service` orders
  before vmmd.
  Evidence, Firecracker 1.17 with guest kernel 6.18, 1 GiB guest, nested
  KVM test node, 20 restores each: restore wall time p50/p90 fell from
  192/208 ms to 130/172 ms. Network setup ran concurrently with drive
  staging and competed with it for CPU, so `stage_drives` also fell from
  80 to 40 ms p50.
- **Fallback:** A cache miss, an unsupported policy, an expired entry or a
  failed namespace transfer uses the existing setup path. A failed transfer
  must remove its network before its slot is available again. Cache size does
  not increase admitted VM count, RAM, CPU quota or per-app concurrency.
- **Why:** The SSD prototype removed about 61 ms of combined restore and
  first-response p95 in one paired comparison. Preparing host network objects
  outside the request can recover this time without retaining parked guests.
  The prototype alone does not establish the full-wake SLO; replenishment
  contention and real gateway traffic require measurement.
- **Validation:** Race tests cover unique concurrent claims, duplicate instance
  IDs, expiry, policy changes, failed transfer, retained failed teardown and
  daemon shutdown. Linux tests verify namespace identity, existing destination
  protection, current policy, startup recovery and resource removal. Real
  restore tests must retain entropy/clock/UUID checks, quotas, cold-boot
  fallback and leak checks. Full gateway acceptance counts failures and
  delayed backend fallbacks and requires platform-only snapshot wake p95 below
  350 ms on the SSD node. Proxy first byte, Cloudflare, client network, and
  physical distance are excluded.
