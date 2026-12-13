# ADR-20261211105334 · Sandbox egress rules with ports and address ranges

- **Status:** proposed (owner decisions, 2026-12-11: rule shape "Both", ports "Any TCP port", plans "Paid plans only", families "IPv4 and IPv6", with IPv6 refused by apid until sandboxes have IPv6 egress, §1)
- **Date:** 2026-12-11
- **Amends (when accepted):**
  - ADR-20261117091026 §2 and "Rejected alternatives: address or CIDR rules": a web-mode session's allow list may name a TCP port on a domain rule and may hold address-range rules. Domain rules without a port keep their meaning, ports 80 and 443.
  - ADR-20261112121456 §2: a web-mode session reaches more than ports 80 and 443, but only on the ports and ranges its own rules name.
- **Builds on:** ADR-373 (pinned DNS and timed `egress_resolved` grants), ADR-361 (port policy, rate and fan-out limits), ADR 20261026150000 (timed address . port grants for bound databases, `egress_db`), ADR-20261210094342 (live network updates).

## Context

A web-mode session reaches public names on ports 80 and 443, and only names its policy allows. Customers ask for two more things, and every other agent sandbox offers them (E2B, Vercel, Daytona, Modal, Cloudflare):

1. **Other ports on their own hosts:** SSH to a build box (22), Postgres or MySQL (5432, 3306), Redis (6379), an internal API on 8443.
2. **Hosts with no DNS name, or names they do not control:** a fixed partner range, an office VPN egress, a bare-IP device.

ADR-20261117091026 rejected address rules: CDNs move addresses, and the DNS gate already ties every connection to a granted name. That still holds for websites, so domain rules stay the default. It does not hold for hosts customers own at fixed addresses, which is the case these rules serve.

## Decision

### 1. Rule syntax

Rules stay strings in `network.allow` and `network.deny`, at create, in the account policy (`PUT /v1/sandbox-egress-policy`) and in `PATCH /v1/sandboxes/{id}/network`. Three new forms join the domain rule:

| Rule | Opens |
|---|---|
| `example.com` | `example.com` and every name below it, ports 80 and 443 (unchanged) |
| `db.example.com:5432` | the same names, port 5432 only |
| `203.0.113.0/24` or `203.0.113.7` | that range (a bare address is `/32` or `/128`), ports 80 and 443 |
| `203.0.113.0/24:22` | that range, port 22 only |
| `[2001:db8::/48]:22`, `[2001:db8::7]:22` | an IPv6 range or address with a port; brackets are required with a port |

- A port is one TCP port, 1–65535. Mail ports (25, 465, 587, 2525) are refused: mail stays blocked on every plan. So are 53 and 853: the guest's DNS is pinned to the bridge resolver, so such a rule could never be used. Unlike an app's extra ports (ADR-361), SSH, RDP and the rest stay open, because a rule names the customer's own hosts. To open several ports, write one rule per port.
- A port rule does not open 80 or 443 as well: `db.example.com:5432` alone reaches only 5432. Add `db.example.com` for the web ports.
- An address range must lie wholly in public space. A range that overlaps any range the platform denies is refused when the rule is written: RFC 1918, carrier-grade NAT, loopback, link-local, the metadata address, multicast, the platform's own ranges, and the rest of the shared lateral-movement deny set. apid checks `api.TenantEgressDenyCIDRs`, which a netns test pins to the firewall's default deny set (apid may not import pkg/netns); vmmd checks the node's own deny set again.
- **IPv6 is deferred.** The owner chose both families, and the parser, vmmd's checks and the firewall sets take IPv6. But a sandbox VM has no IPv6 address and the agent egress gateway forwards IPv4 only, so an IPv6 rule could never be used. apid refuses IPv6 ranges with a clear message until sandbox sessions get IPv6 egress; lifting that is one check in apid.
- Ranges have a minimum prefix length, `SandboxEgressRangeMinPrefixV4` (16) and `SandboxEgressRangeMinPrefixV6` (32), so one rule cannot open a port to a large share of the internet.
- `deny` takes domain rules and address ranges, without ports: a denied name or range is closed on every port. Deny wins over allow, as today.
- Rules are UDP-free. Every rule is TCP; the guest still sends no other traffic (ADR-361).

### 2. Who can write them

- **Paid plans only.** Free keeps domain rules on ports 80 and 443. A port or address rule from a Free account is refused with the standard plan-limit problem (`SandboxEgressAddressRules`, a per-plan boolean in `pkg/api/limits.go`: Free false, Hobby, Pro and Scale true).
- Every rule counts toward `SandboxEgressRulesMax` (100 per list), as today.
- **Web mode only.** `registries` keeps its fixed registry list and `none` stays closed.
- **Not with a customer egress proxy.** A session with `network.egress_proxy` sends its web traffic through the proxy, which only carries ports 80 and 443 (ADR-20261202083459). A port or address allow rule on such a session is refused with 400 `validation` (deny ranges are fine); it would leave beside the proxy, from the node's address, which is the opposite of what the proxy is for.
- **Bounded by the account policy.** When the account's allow list is empty, it bounds nothing, as for domains today. When it is not empty, a session rule must fall under one account rule:
  - a domain rule with port *p* under an account domain rule with port *p* covering the name;
  - a range with port *p* inside an account range with port *p*;
  - a rule without a port under an account rule without a port, as today.

### 3. Enforcement in the VM's firewall

Both forms reuse the shapes the platform already runs for bound databases.

- **Domain rules with ports.** When the bridge resolver answers a name for the guest, vmmd matches the name against the policy as it does today (`AllowResolvedEgressNamed`), and now also collects the ports of matching port rules. It adds each answered address with each such port to a new timed set, `egress_rule_pairs` (`addr . port`, one per family, same TTL and refresh as `egress_resolved`). The address joins `egress_resolved` only when a rule without a port matched, so a port rule never opens 80 or 443.
- **Address ranges.** vmmd renders the session's ranges into a static interval set, `egress_rule_ranges` (`addr . port`, `flags interval`, one per family). A range without a port gives two elements, for 80 and 443. Deny ranges go into `egress_rule_deny`.
- **Rule order** in each family's forward chain:
  1. the shared lateral-movement deny (private, metadata, platform ranges) — unchanged, first;
  2. fan-out, flood and rate limits, the non-TCP drop and the flow record — unchanged;
  3. **new:** drop new flows to `egress_rule_deny`;
  4. **new:** accept `daddr . dport` in `egress_rule_pairs` or `egress_rule_ranges`;
  5. the DNS gate, the mail-port drop, the database accept and the port policy — unchanged.

  Step 4 sits before the DNS gate because a range has no name to resolve. It cannot open a mail port or a private address: those elements are refused when the rule is written (§1), vmmd checks them again before rendering, and the lateral-movement drop runs first in any case.
- **Live updates** (ADR-20261210094342 §4) replace both sets in the same atomic `nft -f` transaction that swaps the domain policy. Pairs no allowed rule still holds leave `egress_rule_pairs` at once. Open flows to removed pairs and to addresses in removed ranges are cut with `conntrack -D` (`--mask-dst` for ranges), as for revoked addresses today.
- **Logs and abuse.** New flows accepted by step 4 count in the existing flow record, fan-out and rate limits. The blocked-attempts log (`network blocked`) shows drops by port. The web-domain log (`GET /v1/sandboxes/{id}/egress`) keeps listing names; it does not list range traffic.
- **Restarts and resumes.** A resumed session rebuilds both range sets from its row's rules when its namespace is built, before the guest runs. A session vmmd adopts across a restart (ADR-20261122132055 amendment) keeps the kernel's sets; vmmd rebuilds its range config from the journaled rules, and, as for its unnamed `egress_resolved` grants, flushes `egress_rule_pairs` at the first policy change, adding back the pairs granted since the restart. Nothing new is journaled.

### 4. Rollout and skew

- apid refuses the new forms while `FAAS_SANDBOX_EGRESS_ADDRESS_RULES` is off (`sandbox_unsupported`, naming the rule). The switch is set only after vmmd, schedd and agentd from this release run on every node.
- A vmmd from before this ADR checks every rule with the old domain-only validator, so a session that reaches one anyway fails at start, or ends on its live update (`network_update_failed`), never runs without the rule. No new boot flag is needed.
- No schema change: rules stay in `sandbox_sessions.egress_allow`/`egress_deny` and the account policy's lists. apid of the previous release shows them as stored.

### 5. Surfaces

- API: the same fields; `GET /v1/sandboxes/{id}` and the account policy show the rules as written.
- CLI: `--allow` and `--deny` take the new forms on `sandbox session network`, and sandbox job definitions accept them in `network.allow` and `network.deny`. The account policy has no CLI command; it is set through the API.
- SDKs: unchanged types (string lists); docs and examples gain port and range rules.
- Docs: `docs/sandbox-migration.md` (network section), limits table.

## Consequences

- Customers reach their own databases, SSH hosts and fixed partner ranges from a sandbox without opening the web ports to them, and can narrow or widen them live.
- A paid sandbox can now open TCP to arbitrary public ports in ranges it names. The minimum prefix length, the existing rate and fan-out limits, the mail-port block and the abuse hold bound how much of that a single session can use for scanning.
- Range traffic leaves from the node's address, like web traffic. A static egress address is a separate decision.
- Range rules are not DNS-gated. A customer who names a range trusts every host in it on that port.

## Rejected alternatives

- **Port ranges (`:8000-8100`).** One port per rule keeps coverage checks and the 100-rule budget simple; no customer request needs a range yet.
- **UDP rules.** The guest sends TCP only (ADR-361). UDP opens DNS amplification and QUIC paths the DNS gate does not see.
- **Bare ranges meaning every port.** It makes `203.0.113.0/24` silently open SSH and databases. A bare rule keeps the web ports, as for domains.
- **Separate `cidr_allow` / `ports` fields.** Strings in the existing lists need no schema, proto or SDK type change, and an older vmmd refuses them by itself.
- **Free plan access.** Arbitrary-port egress from anonymous signups is the most common abuse path for scanning and brute force.

## Implementation slices

1. `pkg/api`: rule parsing, validation against the shared deny set, coverage, limits; apid create, PATCH and account policy behind the switch; docs and CLI help.
2. `pkg/netns`: the three sets and their rules in both families; vmmd: pairs on DNS grants, range rendering, live-update swap and conntrack cuts; adoption journal.
3. Metal test: a port rule reaches only its port, a range rule reaches its range, a deny range wins, removing a rule cuts its flow; `leakcheck`.
