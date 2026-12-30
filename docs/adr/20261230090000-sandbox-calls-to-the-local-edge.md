# ADR-20261230090000: Sandbox calls to Gregale apps pass the agent proxy

- Status: accepted (owner decision 2026-12-30)
- Date: 2026-12-30
- Amends: ADR-20261117185346 (agent egress gateway), ADR-20261123100000 (app
  calls to entry addresses stay on the node), ADR-20261224200000 (request rules)

## Context

`agentproxyd` enforces a sandbox's request rules, credentials and forwards. A
sandbox's calls to an app served by Gregale's own edge never reached it. Found on
production on 2026-12-29: a host with a POST-only rule on `*.gregale.app` still
took a GET. Custom domains point at the same addresses.

- The kernel looks up a host's own addresses before any routing rule. An entry
  address is the node's own, so the rule that sends marked agent traffic to the
  tunnel never sees a call to it.
- A call to another node's entry address is redirected to the local edge
  (ADR-20261123100000) before that rule.
- The edge listens on every address of the node, so any other address of the
  node was a second way in.

A deny list still held, because the sandbox's resolver applies it.

## Decision

All of it is in vmmd's host ruleset, and only while an agent VM is live. Other
VMs' calls are unchanged.

1. **Out.** An agent VM's TCP 80 and 443 to this node's IPv4 entry address is
   rewritten to a stand-in address, so it is routed to the tunnel. The stand-in is
   a peer's entry address, which means the same since every edge serves every app.
   A node without peers uses `192.88.99.1`, from the retired 6to4 relay range.
2. **Peers.** An agent VM's call to a peer's entry address skips the local
   redirect and takes the tunnel.
3. **Back.** `agentproxyd`'s call to a stand-in or a peer comes out of the uplink
   and is rewritten to this node's entry address, so it stays on the node.
4. **Fail closed.** An agent VM reaches ports 80 and 443 on no address of the host
   directly.
5. **Limits.** All agent VMs on a node now reach the edge from the gateway's one
   address. The host's per-source backstop and the edge's per-address connection
   limits skip that address (`FAAS_EDGE_LOCAL_PROXY_CIDRS`, private ranges only).
   `agentproxyd` caps each VM instead.

## Consequences

- Request rules, credentials and forwards hold on `*.gregale.app` and on custom
  domains.
- An app sees `10.79.255.6` for a sandbox on its own node, where it saw the
  sandbox's bridge address. Both are private and neither named the sandbox.
  Rules an app keys on the client address now treat a node's sandboxes as one
  client, and they share the edge's request rate for one address.
- `agentproxyd`'s caps now count these calls: 64 open connections to
  `gregale.app` per account on a node.
- The connection log names the stand-in as the address of a call to this node.
- An agent VM's IPv6 call to the node's own address is refused. No app host
  publishes AAAA records.
- With the gateway on another host and no peer, there is no way back to the edge,
  so the call is refused.

## Rejected alternatives

- **Moving the kernel's local rule behind the agent rule.** systemd-networkd may
  remove rules it did not create, and a host that loses that rule loses all its
  networking.
- **Refusing rules on platform hosts.** apid cannot know every custom domain, and
  customers want rules on their own apps.
