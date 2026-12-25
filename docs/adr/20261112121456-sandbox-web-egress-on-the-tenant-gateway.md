# ADR-20261112121456 · Sandbox web egress ships on the tenant egress gateway

- **Status:** proposed (owner decision, 2026-11-12: "start phase 1")
- **Date:** 2026-11-12
- **Amends (when accepted):**
  - ADR-20261027090014 §4.4 and its consequence "all must exist before any web-capable agent runs": a sandbox session in `web` mode may run before the dedicated agent egress gateway and the politeness proxy exist.
  - ADR-20261027090013 §6: the `web` row.
- **Amended by:** ADR-20261117185346 (accepted 2026-12-02; §1: sandbox sessions leave the tenant gateway path for the agent gateway once it ships).
- **Amendment 1 (2026-12-06):** production may run web-mode sessions from the node's own address (`egress.sandbox_node_egress`) until a gateway exists; see the end.
- **Amendment 2 (2026-12-24):** abuse detection covers sandbox VMs; see the end.
- **Builds on:** ADR-361 (default-deny tenant egress), ADR-372 (tenant egress gateway), ADR-373 (pinned DNS, blocklist, DNS-gated egress), ADR-371 (flow log), ADR-20261027090013 §6 and §10 (sandbox registries mode and the guest MAC guard).

## Context

Every other agent sandbox provider lets a sandbox reach the web, and most agent work needs it: reading documentation, calling public APIs, running a headless browser. Gregale's sandboxes refuse `network.mode: web` because ADR-20261027090014 makes a dedicated agent egress gateway, a separate address pool, a politeness proxy, tier 1 fetch and abuse detection preconditions of any web-capable agent. None of those is built.

Customer apps already reach the web under controls built after the 2026-09-24 suspension: ports 80 and 443 only, pinned DNS with a blocklist, per-plan connection rates per VM and per destination, new-destination detection with the abuse-hold kill switch, a flow log, and, where the fleet has one, the ADR-372 gateway that keeps tenant traffic off the node's own address. A sandbox in registries mode already runs on that machinery with a name allowlist.

## Decision

1. **`web` mode ships now, on the fleet's tenant egress gateway.** It is the same egress customer apps get. The dedicated agent gateway, address pool and politeness proxy (ADR-20261027090014 §4.4) follow as phase 3 and then replace this path for sandboxes.
2. **What a web-mode session reaches:**
   - TCP 80 and 443, only to addresses its resolver answered (ADR-373 DNS gating). QUIC and every other port stay dropped.
   - Its resolver is a new bridge listener, `SandboxWebDNSPort` (5357). It answers public names only: it refuses single-label names, Gregale's internal service names, and special-use names (`localhost`, `.local`, `.internal`, `.arpa` and the like), and it applies the ADR-373 blocklist.
   - The plan's ADR-361 connection rates, per VM and per destination, and the flow log, new-destination detection and abuse hold that apply to apps.
   - Nothing on the platform side: like registries mode, no bridge service ports, no managed database route, no private service addresses, and the guest MAC guard (§10), because the tenant is root in the guest.
3. **It fails closed off the gateway.** vmmd boots a web-mode session only when the host routes tenant egress through the ADR-372 interface (`FAAS_TENANT_EGRESS_IFACE`). Otherwise the wake fails and the session ends `failed`; traffic never leaves from a node's own address. `FAAS_SANDBOX_WEB_NODE_EGRESS=1` lifts this for development and test fleets only.
4. **A per-session budget of distinct domains.** vmmd counts the registrable domains (public suffix plus one label) a session has been granted. Past `SandboxWebDistinctDomains` for the plan (Hobby 200, Pro 1,000, Scale 5,000; Free has no sessions), it grants no new domain, so the guest's connections to it are dropped and the refusal is logged. A browser touches many domains per page (CDNs, fonts, analytics), so these are higher than ADR-20261027090014 §4.7's per-run fetch limits.
5. **The acceptable-use policy of ADR-20261027090014 §4.5 applies** unchanged. Gregale does not decrypt traffic, so the identifying user agent is a policy duty, not an enforced one.
6. **Rollout.** Units release independently (docs/release-compatibility.md), so:
   - first vmmd, gatewayd-internal and schedd accept `web`;
   - then apid accepts it behind `FAAS_SANDBOX_WEB_NETWORK` (default off). An operator turns it on only for a fleet whose manifest declares `egress.tenant_gateway`, after the owner's production test (the gating rule for customer features).

## Consequences

- Sandbox web traffic shares the tenant gateway's addresses with customer apps. An abusive session can get those addresses blocked for apps too. The abuse hold and the flow log map a report to one account; separation comes with phase 3.
- No per-domain fleet-wide concurrency cap yet: the per-destination connection rate per VM is the only per-domain control until the politeness proxy exists.
- Phase 2, the browser preset (ADR-20261027090014 §4.3), runs on this mode: Chromium with its DevTools port exposed through ports at create (ADR-20261027090013 §11).

## Rejected alternatives

- **Waiting for the full ADR-20261027090014 §4.** It blocks a capability every competitor has behind four unbuilt components.
- **Opening web mode from the node's address.** That is the configuration that led to the 2026-09-24 suspension.
- **The app resolver for sandboxes.** It answers Gregale service names and bound databases, which a sandbox must not learn.

## Amendment 1 (2026-12-06): node egress on production until a gateway exists

**Owner decision (2026-12-06):** "we would use existing ips and nodes, make it changable later for dedicated host and ips."

**Context.** Production (OVH, rc.398) has neither the ADR-372 tenant gateway nor the ADR-20261117185346 agent gateway. Customer apps already leave from their nodes' own addresses. §3 kept web-mode sessions off production until a gateway existed.

**Decision.**
- A fleet may let web-mode sessions leave from their compute node's own address. The manifest declares `egress.sandbox_node_egress: true`, and the converge renders vmmd's `FAAS_SANDBOX_WEB_NODE_EGRESS=1` into its egress drop-in on compute hosts.
  - The setting was dev-only; it is now a manifest-rendered drop-in.
  - The production manifest sets it.
- The session controls of §2 and §4 apply unchanged: DNS gating, ports 80 and 443 only, the ADR-361 deny ranges and connection rates, the flow log, the abuse hold, and the domain budget.
- **Changing later is configuration only.** Declare `egress.agent_gateway` (or `tenant_gateway`) and turn on vmmd `FAAS_AGENT_EGRESS_GATEWAY`. vmmd routes sessions through the agent tunnel whenever that switch is on (ADR-20261117185346 §3), whatever this setting says. Then drop `sandbox_node_egress`. No code changes.
- apid still admits `web` only behind `FAAS_SANDBOX_WEB_NETWORK` (§6).

**Consequences.**
- Sessions share their node's address with that node's customer apps. On production today sandboxes run only on bhs-3, which runs no apps. So a block against a session's traffic hits bhs-3's address, which serves no customer app traffic in or out. A pool node that also runs apps would share the risk, which is the case ADR-20261117185346 exists for.
- An OVH abuse action against the node's address affects the whole server.
- There are no fleet-wide per-domain caps and no blocklist proxy until agentproxyd runs (ADR-20261117185346 §4). With one pool node, the per-VM and per-destination rates are the only per-domain controls.

**Evidence (production, 2026-12-06).** A web-mode session on bhs-3 fetched `https://api.ipify.org` and got 200 with bhs-3's address (15.235.50.109), and `https://example.com` returned 200. From the same session, TCP to SMTP 587, 10.20.0.1:5432, 169.254.169.254:80 and port 8080 were all blocked.

## Amendment 2 (2026-12-24): abuse detection covers sandbox VMs

**Context.** §2 says that new-destination detection and the abuse hold apply to a session as they do to an app. They did not. vmmd counts and reports the ADR-361 signals of every VM, but schedd joins those reports with `instances` rows, and a sandbox VM has none. A session could pass its plan's fan-out or flood ceiling for its whole life with no stop, no strike and no page. Only the connection rates limited it.

**Decision.**
- schedd also reads the signals of sandbox VMs, against the same plan ceilings (`EgressNewDestinationsPerMinute`, `EgressFloodDropsPerMinute`).
- At a ceiling it stops the session. One that keeps nothing is asked to close, with outcome `egress_fanout` or `egress_flood` and a message that names the observed value and the limit. A persistent one is asked to pause, so its disk stays.
- Each stop is a strike against the account, in the same window and with the same threshold as an app recycle (ADR-361 decision 6). It is audited as `sandbox.egress_abuse` and counted on `schedd_egress_abuse_recycles_total{app="sandbox"}`, so `FaasTenantEgressAbuse` pages.
- vmmd refuses to pause a session while a call runs in it. A persistent session still over a ceiling `SandboxEgressAbuseRepeatSeconds` (90) after the request is a second strike, which places the hold. The held account's pause then ends the call (ADR-20261224160500 decision 5).
- schedd acts through one conditional update on the session row, so two schedds that see one signal count it once.
- The stop, its strike and the hold it reaches are one transaction. If any of them fails, the session keeps running and the next signal tries all of them again, so a database error cannot cost a strike or a hold.

**Consequences.**
- An ephemeral session that sweeps closes seconds after schedd sees it reach the ceiling. A second one within the hour holds the account.
- The hold is an account state. Stopping the account's other sessions is ADR-20261224160500's pass.
- The sustained-CPU signal (ADR-20261112120603) and hosted agent runs are not covered.
