# ADR-20261220090000 · Static egress addresses for sandbox sessions

- **Status:** proposed (owner decisions, 2026-12-19)
- **Date:** 2026-12-20
- **Builds on:** ADR-20261128090000 (static egress inventory and placement), ADR-20261117185346 (agent egress gateway, per-node placement amendment 2026-12-06), ADR-20261112121456 (sandbox web egress from the node), ADR-20261213134629 (tenant IPv6)
- **Scope:** `pkg/api` (limits, sandbox network), `pkg/state` (inventory kinds), apid sandbox create and a published address list, schedd sandbox placement, agentd, vmmd and agentproxyd (dedicated addresses only), `gregalectl static-egress-ips`

## Context

A sandbox session leaves from the address of the node it runs on: through
node egress or, on bhs-2 and bhs-3, through the node's agent egress gateway,
whose uplink the host masquerades to the node's address. Which node a
session lands on depends on capacity, so a customer cannot allowlist "the
address my sandboxes use" on their database or API. Modal and E2B sell this.

Apps already have static egress (ADR-119, ADR-20261128090000): an operator
inventory of provider-routed addresses, each on one node, and schedd places
a pinned app only on its address's node. The production inventory is empty.

## Decision

Owner decisions (2026-12-19):

- Two models. A **shared pool** that paid plans use, and a **dedicated
  address** per account, built with its charge but behind a flag and not
  offered yet.
- The pool is the **compute nodes' own addresses**: no purchase. It is
  published, so customers can allowlist it. It changes only when an operator
  adds or removes a node from it.
- A session asks for it **per session**.
- A session with a static address is **placed on the address's node(s)**,
  and its traffic leaves there.

### 1. Asking for it

`POST /v1/sandboxes` takes `network.static_egress`: `"shared"` or
`"dedicated"` (absent = today's behaviour). It needs mode `web` or
`registries`; mode `none` is refused (400), and so is a session that leaves
through a customer egress proxy (`egress_proxy`, ADR-20261202083459), whose
address is the proxy's. The choice is recorded on the session
(`sandbox_sessions.static_egress`) and holds for every admission: start,
resume, fork and reattach. The session view and `GET
/v1/sandboxes/{id}/egress` report it, with the address the running VM
leaves from (`egress_address`).

Plans (`pkg/api/limits.go`):

- `SandboxStaticEgressShared`: Hobby, Pro, Scale. Free answers 403
  `agent_limit`.
- `SandboxStaticEgressDedicated`: Hobby, Pro, Scale, and only while apid's
  `FAAS_SANDBOX_DEDICATED_EGRESS=1`. Without it `"dedicated"` answers
  `sandbox_unsupported`.

### 2. The inventory

`static_egress_addresses` gains `kind`: `app` (today's rows), `sandbox_pool`
or `sandbox_dedicated`.

- A `sandbox_pool` row is a node's own public IPv4. It has no account. vmmd
  adds no alias and no SNAT for it: the node already leaves from it. An
  operator adds it with `gregalectl static-egress-ips set --ip A --node N
  --kind sandbox_pool`; apid refuses a pool row whose node already has one.
- A `sandbox_dedicated` row is an additional provider-routed IPv4 assigned to
  one account, as for apps. An address is one kind; an account's app address
  is never a sandbox address.

`GET /v1/sandbox-egress-addresses` lists the pool's addresses and the
account's dedicated ones (`{"shared": [...], "dedicated": [...]}`), so a
customer can allowlist them. Docs name the endpoint as the source of truth:
the list changes when an operator changes the pool, and every change is
audited.

### 3. Placement

schedd restricts a static-egress session to the nodes holding its address
or addresses (`Request.StaticEgressPinned` / `StaticEgressNodeIDs`, the gate
apps use). With none available the session is refused for capacity and
queues like any session no node can place; it never runs elsewhere and
leaves from an address it was not promised. A resume or fork whose capture
sits on a node outside the set restores from the shared store on a pool
node, or waits as for a draining node when the capture is node-only. A
volume's preferred node is ignored when it is outside the set.

### 4. Data path: shared pool

Nothing changes. A session on a pool node leaves from that node's address,
through node egress or the node's agent gateway. IPv6 stays as configured
for the node: the pool is an IPv4 list, and IPv6 egress (ADR-20261213134629)
leaves from the node's IPv6 address, which the published list also names
(`shared6`), when the node has IPv6.

### 5. Data path: dedicated address (behind the flag)

The dedicated address is routed by the provider to one node. On that node:

- **Host.** vmmd routes the address to the gateway namespace (`ip route A/32
  dev agwup-h`), accepts forwarded traffic from `agwup-h` with source A, and
  leaves it unmasqueraded; the uplink network's masquerade rule does not
  match it. Return traffic to A follows the route into the namespace.
- **Gateway namespace.** vmmd adds A as a /32 on `agwup-g` (nodad), and
  keeps an nft map `agent_static_egress` (session tunnel address → A). The
  forwarded-port SNAT rule picks A from the map before falling back to the
  uplink address.
- **agentproxyd.** A registration carries the session's egress address.
  agentproxyd dials that session's proxied 80/443 connections from A (it
  must be one of `-addresses` or a registered dedicated address); a
  registration naming an address the namespace lacks is refused, so vmmd
  fails the boot closed.
- **IPv6.** A dedicated session is IPv4-only, as an app with a static
  address is (ADR-20261213134629 §1).
- **Adoption** rebuilds the route, the namespace address and the map entry
  from the session's journaled pin.

A dedicated address is only available on nodes whose sessions leave through
the agent gateway. A fleet on node egress refuses `"dedicated"` (503
`static_egress_node`); that path can follow the app SNAT model later.

### 6. Charge (dedicated, behind the flag)

A reserved dedicated address is billed per day assigned to the account
(`SandboxDedicatedEgressCentsPerMonth` = 500, $5 a month, in `pkg/api/limits.go`, prorated by
day, integer cents). The charge is a usage line like other sandbox charges.
It starts when an operator assigns the address and stops when it is
removed. The shared pool is included in the plan. While the flag is off no
address is assigned, so nothing is billed.

### 7. Abuse

The shared pool addresses are allowlisted by many customers, so abuse from
one session harms all of them. Sessions on the pool keep every agent-egress
control (caps, blocklist, connection log, abuse hold). The connection log
and `egress_flow_log.source_ip` record the address each flow left from.

## Rollout

1. Inventory kind, API, plan gate, placement, published list: behind apid's
   `FAAS_SANDBOX_STATIC_EGRESS=1`, set only after schedd and agentd run the
   release (an N-1 agentd or schedd drops the field and would place the
   session on any node). With the flag on, the pool is still empty until an
   operator adds pool rows; adding bhs-2 and bhs-3's addresses turns it on.
2. Dedicated data path and charge: behind `FAAS_SANDBOX_DEDICATED_EGRESS`;
   metal test before any address is assigned.

## Consequences

- Customers on paid plans can allowlist a short, published list.
- A static-egress session is as available as the pool's nodes. With two
  nodes in the pool that is the normal fleet; a dedicated session is as
  available as its address's one node.
- Removing a node from the pool changes what customers allowlisted. The
  runbook says to announce it first.

## Rejected alternatives

- **New provider addresses for the pool:** the owner chose the nodes' own
  addresses (no purchase). A later move to purchased addresses keeps the
  API; only the inventory rows change.
- **Tunnel to the address's node from any node:** cross-node traffic and
  more failure modes; placement is the existing, tested mechanism.
- **Account-wide default:** the owner chose a per-session flag, so other
  sessions keep running on any node.
