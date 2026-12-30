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
5. **Limits.** Each agent VM reaches the edge from an address of its own in
   `10.79.248.0/22`, taken from the low bits of its tunnel address, so the edge's
   per-address limits (connections, handshakes, requests, uploads, the overload
   cut-off) count each sandbox apart, as they did before. vmmd routes the range
   between the host and the gateway's namespace and names the VM's address in its
   registration. The range exists only on that link, so every node uses the same
   one. No address is exempt from any edge limit.
6. **Domain cap.** `agentproxyd`'s cap of 512 connections to one domain across all
   agents keeps the fleet polite to other people's sites. It does not count calls
   to Gregale's own edge, where every app would share it. The caps per VM and per
   account and domain still apply. A session with a customer proxy keeps the cap
   everywhere: that proxy connects by name, whatever address the sandbox dialed.

## Consequences

- Request rules, credentials and forwards hold on `*.gregale.app` and on custom
  domains.
- An app sees an address in `10.79.248.0/22` for a sandbox on its own node, where
  it saw the sandbox's bridge address. A session with a dedicated egress address
  arrives from that address.
- An `agentproxyd` or vmmd from before this, or a namespace rebuilt since vmmd's
  last renewal (100 s), sends a node's sandboxes from the gateway's one address.
  They then share the edge's limits for one address until it is repaired. When
  only the host lost its route back, each call waits 2 s before it does so.
- `agentproxyd`'s caps now count these calls: 64 open connections to
  `gregale.app` per account on a node.
- The connection log names the stand-in as the address of a call to this node.
- An agent VM's IPv6 call to the node's own address is refused. No app host
  publishes AAAA records.
- With the gateway on a dedicated host (no node has one today), a call to this
  node's edge goes to the first peer's edge instead, so it fails while that peer is
  down, and every sandbox behind one gateway address shares the edge's limits for
  one client. Before moving a fleet to a dedicated gateway, give it a way to choose
  a serving peer and to tell its sandboxes apart.
- A node without an IPv4 entry address has nothing to send into the tunnel, so its
  sandboxes cannot reach apps whose names resolve to the node itself. vmmd warns at
  startup. Every edge that serves clients directly has an entry address.
- A private entry address, such as one behind 1:1 NAT, is left out of what the
  proxy is told.
- With the gateway on another host and no peer, there is no way back to the edge,
  so the call is refused.

## Rejected alternatives

- **Exempting the gateway's address from the edge's limits.** `agentproxyd` caps
  open connections only, so one sandbox could spend the node's CPU on handshakes or
  hold the shares of handshakes and uploads its neighbors need.
- **Moving the kernel's local rule behind the agent rule.** systemd-networkd may
  remove rules it did not create, and a host that loses that rule loses all its
  networking.
- **Refusing rules on platform hosts.** apid cannot know every custom domain, and
  customers want rules on their own apps.
