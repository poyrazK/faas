# ADR-371 · Egress flow log for abuse attribution

- **Status:** accepted
- **Date:** 2026-09-29
- **Relates to:** ADR-361 (tenant egress hardening)
- **Context:** When Google suspended the production project on 2026-09-24, it gave no detail beyond "traffic from your project". The platform had no record of which tenant opened which outbound connection, so the operators could not name the workload themselves. The only flow data was schedd's conntrack snapshot: the 32 busiest endpoints per instance every 10 seconds, held in memory. Short connections and slow scans slip through it, and nothing survives a restart. Provider and abuse-desk reports name an address and a time, often weeks later.
- **Decision:**
  1. **Capture in the kernel.** Each instance netns keeps a dynamic `egress_flows` set per family, keyed by destination address and TCP port (`ipv4_addr . inet_service`, 10-minute idle timeout, 65,535 entries). Every guest-originated TCP new flow updates it. The rule runs after the per-VM rate, flood and non-TCP drops and before the allowlist accept, so it records TCP flows that passed the rate limits, including allowlisted ones; the port policy may still drop some of them.
  2. **Record new pairs.** vmmd's 15-second poll lists the set (`nft -j list set`) for every live instance and diffs it with the previous tick. It inserts the new (destination, port) pairs into `egress_flow_log` in one statement, with the time, node, account, app and instance. A pair is written again only after it has aged out of the set, i.e. after 10 minutes without a new flow to it, so steady traffic produces a few rows per destination per hour. A failed insert is logged and not retried; the log is evidence, not accounting, and must not back up the poll. Namespaces created before this change have no set and read as empty. `vmmd_egress_flow_log_rows_total` counts rows written.
  3. **Retention.** Rows are kept `EgressFlowLogRetentionDays` (30), long enough for a report that arrives weeks later. meterd deletes older rows hourly in bounded batches.
  4. **Lookup.** `GET /v1/admin/egress-flows` (operator, MFA) and `gregale admin egress-flows` filter by remote address or CIDR, account and a `[from, to)` window of at most the retention period, newest first, up to 1,000 rows. A GiST index on the address serves both exact and CIDR lookups.
- **Consequences:**
  - An abuse report ("address A hit B at time T") maps to one account and instance in one query. The node's public or egress-gateway address identifies the node.
  - Storage grows with distinct destinations per instance per 10 minutes, bounded by 30 days.
  - UDP and ICMP are not recorded; ADR-361 drops all guest-originated UDP except pinned DNS, and all ICMP.
  - The log records destinations, not payload sizes or durations.
  - A flood spread across many instances of one account is still not detected automatically. Per-destination rates are enforced per instance (ADR-361 decision 9), and this log records destinations, not rates.
- **Rejected alternatives:**
  - **NFLOG to userspace for every new flow.** Complete and precise, but it needs a per-namespace netlink listener in vmmd and a new dependency. The set-and-diff approach reuses the poll that already runs.
  - **Persisting the conntrack snapshot.** It is capped at 32 endpoints and misses short flows.
  - **Host-side logging after NAT.** It loses the instance identity.

## Addendum (2026-11-28): blocked attempts

- **Context:** The log recorded only flows that got out. When an account was investigated for abuse, its egress counters showed SMTP and RFC1918 drops, but not which addresses and ports it tried, so operators could not tell a mail-sending or internal-probing workload from a misconfigured one.
- **Decision:**
  1. Each instance netns gets a regular `egress_drop` chain per family. Its first rule records guest TCP and UDP new flows in a dynamic `egress_blocked` set keyed by destination address, protocol and port (`addr . inet_proto . inet_service`, the same 10-minute idle timeout as `egress_flows`, 4,096 entries); its second rule is an unconditional `drop`. The policy drops run before the flood and rate limits, so recording is itself rate-limited per instance (20/s, burst 100) and the set is small: a guest scanning an internal range is still dropped and counted, but only its first destinations are recorded. A full set or an exceeded record rate ends the record rule and the drop still runs.
  2. The policy drops jump to it (`goto egress_drop`) instead of dropping inline: the per-CIDR internal, link-local and metadata denies, unmatched private-network destinations, non-TCP traffic, the SMTP ports, the DNS gate, the port policy and the terminal allowlist drop. Their named counters are unchanged. Rate, flood and conntrack-cap drops stay inline and unrecorded: their destinations are usually legitimate and a flood would only churn the set.
  3. vmmd's existing poll also lists `egress_blocked` and writes new pairs to `egress_flow_log` with `blocked = true` and the protocol, at most 256 new blocked pairs per instance per poll (the rest follow on later polls). Allowed and blocked rows are separate inserts, and a pair counts as logged only after its insert succeeds, so a failed insert is retried next poll and a failed blocked batch never costs allowed flows (this replaces decision 2's "not retried"). The table gains `blocked` (default false) and `protocol` (default `tcp`), so older writers and rows read as allowed TCP flows.
  4. `GET /v1/admin/egress-flows` returns `protocol` and `blocked` and accepts `verdict=allowed|blocked`; `gregalectl accounts egress-flows --verdict blocked` filters the same way.
- **Consequences:** ICMP is still dropped without a record (it has no port). Namespaces created before the change have no set and log no blocked rows until the instance is recycled. A blocked pair is logged once and again only after 10 minutes without another attempt, so rows show what was tried, not how often; `vmmd_egress_denied_total{class}` keeps the volume.
- **Rejected:** kernel `log` rules shipped through journald (logging from instance namespaces needs the host-wide `nf_log_all_netns` sysctl, and the lines would land in a second store with its own retention and access rules) and NFLOG (rejected above).

## Addendum 2 (2026-11-29): drain at teardown

- **Context:** vmmd lists each live instance's sets every 15 seconds, so an instance that lived and died between two polls left no rows. A job, cron run or sandbox that tried to send mail and exited within seconds was invisible, as was the last stretch of every instance.
- **Decision:**
  1. `fcvm.Manager` gains an optional `EgressDrainFunc` (`SetEgressDrain`). `cleanupOwned` calls it once per instance, after the guest is confirmed dead and its HTTP forwards have drained, and before the namespace is removed. Its context is bounded to 2 seconds. A teardown that fails before the kill is confirmed does not call it; the retry that succeeds does, once.
  2. Callers that hold the live `Instance` (destroy, kill, park, operator park, process exit) go through `cleanupInstance`, which carries the instance's app and account into the retained cleanup, because most of them removed the instance from the live map first. Teardowns that have only a lease (failed boots, recovered leases, qualification runs) carry no identity and drain nothing.
  3. vmmd's hook lists `egress_flows` and `egress_blocked` concurrently and queues the result (64 entries, never blocking) for the flow logger's own goroutine, which writes the pairs its polls had not, as ordinary and blocked rows. It does no database work on the teardown path. A failed listing (the namespace is already gone) or a full queue drops the final listing; the polls' rows stay. The final write is not retried, the instance being gone.
  4. The logger keeps a departed instance's seen state for a minute, because teardown removes the instance from the live map before the final arrives, and skips an instance after its final, so a pair is never written twice.
- **Consequences:**
  - Teardown gains two parallel `nft list set` calls (a few milliseconds per family), bounded by the 2-second timeout. No netns, rule or counter changes; invariant 4 and the leak check are unaffected, since nothing outlives the namespace.
  - An instance killed outright (vmmd crash, host loss) still loses the last interval, as before.
  - The native VMM path drains when its namespace still exists after the kill; otherwise the listing fails and the polls' rows stand.
