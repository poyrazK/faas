# ADR-20261226104500 · Sandbox UDP to listed addresses

- **Status:** proposed (owner decision, 2026-12-26: "Listed addresses only": addresses and ports the customer lists, a packet rate cap, paid plans, and no QUIC to general websites)
- **Date:** 2026-12-26
- **Amends (when accepted):**
  - ADR-20261211105334 §1 ("Rules are UDP-free") and its rejected alternative "UDP rules".
  - ADR-361 decision 1, for web-mode sandbox sessions only: guest UDP other than DNS passes when it goes to a listed address and port.
- **Builds on:** ADR-20261210094342 (live network updates), ADR-371 (egress flow log).

## Context

A sandbox session sends TCP only. Some of what customers run needs UDP to a server of their own: TURN and other media relays, game servers, syslog and StatsD collectors, some VPN clients.

ADR-20261211105334 turned UDP rules down for two reasons. Open UDP lets a guest use DNS and other amplifiers, and QUIC goes around the DNS gate. Both come from UDP to destinations nobody named. A single address and port that the customer lists has neither problem.

## Decision

### 1. The rule

One more form in `network.allow`, at create, in the account policy and in live updates:

| Rule | Opens |
|---|---|
| `203.0.113.7:3478/udp` | UDP port 3478 of that address |
| `[2001:db8::7]:3478/udp` | the same for IPv6, where the session has IPv6 egress |

- One address and one port. A name, a range or a rule without a port cannot be UDP. An address is not checked against DNS, so the customer states exactly where the packets go.
- The address and port limits of ADR-20261211105334 hold: public space only, and no mail or DNS port.
- A UDP rule opens no TCP port, and a TCP rule opens no UDP one. An account policy with an allow list must hold the same UDP rule. A deny range closes UDP too.
- Like any rule, it makes the allow list non-empty, so the websites the session needs must be listed as well.
- Paid plans, `SandboxEgressUDPRulesMax` (20) rules a policy, and not on a session that leaves through a customer's proxy, which carries TCP only.

### 2. The firewall

Three additions to a web-mode VM's namespace, in both families:

- `egress_rule_udp` (`addr . port`) holds the listed addresses.
- **Packet rate.** Guest packets to that set over `SandboxEgressUDPPacketsPerSec` (1,000 a second, burst 2,000) are dropped and counted. The limit covers all of the session's listed addresses together. The rule sits before the established accept, because a UDP flood is one long flow that the new-flow limits do not see.
- **Accept.** A new flow to the set that no deny range holds is accepted, after the private-range deny and the new-flow limits and just before the non-TCP drop.

Accepted flows are recorded in `egress_udp_flows`. vmmd reads it for sessions that list UDP addresses and writes the flows to the egress flow log as `udp`, so an abuse report can be traced as for TCP.

The agent egress gateway already forwards UDP from the session's address, and agentproxyd is not involved.

### 3. Live updates and rollout

- An update replaces the set in the same transaction as the other sets, and cuts the open flows of removed addresses.
- `FAAS_SANDBOX_EGRESS_UDP_RULES` on apid admits the form. It goes on only after every vmmd runs this. An older vmmd does not parse the rule and refuses the session.
- A session whose VM was built by an older vmmd has no UDP set. An update that adds a UDP rule to it fails, and the session ends with `network_update_failed`. Wait until such sessions have ended or been resumed before setting the switch. Updates without UDP rules do not touch the set, so they keep working on those sessions.

## Consequences

- A session can send about 12 Mbit/s of full-size UDP packets to addresses its owner listed. That is far below what TCP already allows it.
- WireGuard and similar tunnels to a listed peer work. What goes through one is as visible to Gregale as TLS to a listed host is.

## Rejected

- **UDP to names.** Resolved addresses change and are often shared by a CDN, so this would open QUIC to general websites past the DNS gate.
- **UDP ranges.** A range is a target for scans and reflection. A customer with several servers lists each one.
- **A rate for each address.** Twenty addresses would then carry twenty times the traffic.
- **A separate field.** An older vmmd would ignore it and run the session without the rule. It refuses a rule string it cannot parse.
