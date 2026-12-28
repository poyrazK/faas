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
  A node with IPv6 has a second pool row, its own public IPv6 (§4); no other
  kind takes IPv6.
- A `sandbox_dedicated` row is an additional provider-routed IPv4 assigned to
  one account, as for apps. An address is one kind; an account's app address
  is never a sandbox address.

`GET /v1/sandbox-egress-addresses` lists the pool's addresses and the
account's dedicated ones (`{"shared": [...], "shared6": [...], "dedicated": [...]}`; `shared6` is
absent while the pool has no IPv6 row), so a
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
(`shared6`), when the node has IPv6. Placement reads only the IPv4 rows, so a
node is in the pool only with its IPv4 address. (Implemented 2026-12-24: the
first release published IPv4 only.)

### 5. Data path: dedicated address (behind the flag)

The dedicated address A is routed by the provider to one node. schedd
places the session there (§3) and sends A to vmmd in the run request
(`RunSandboxStart.dedicated_egress_ip`). vmmd routes A only when its own
read of the inventory names A as that account's `sandbox_dedicated` address
on this node; anything else refuses the session.

On that node:

- **Host.** vmmd routes A into the gateway namespace (`ip route A/32 via
  <namespace uplink address> dev agwup-h`) and answers ARP for it on the
  public interface (`ip neigh proxy`). The host policy forwards traffic from
  `agwup-h` with source A out the public interface after every deny, and
  leaves it unmasqueraded: the uplink masquerade matches only the uplink's
  own prefix. Return traffic follows the route into the namespace.
- **Gateway namespace.** vmmd adds A as a /32 on `agwup-g` with the label
  `agwup-g:sd`, and keeps its own table there, `ip faas_agent_dedicated`.
  Its source NAT runs at `srcnat - 2`, ahead of the gateway's
  `faas_agent_gw` (`srcnat - 1`), and maps the session's tunnel address to A.
  A source not in the map falls through to the gateway's own NAT. The table
  is vmmd's, so a gateway firewall reload never takes it away. vmmd
  re-applies it, the route, the ARP entry and the address on every
  registration renewal and on every host policy render.
- **agentproxyd.** The registration carries `egress: A`. agentproxyd takes
  it only if A is on one of its namespace's interfaces, and dials that
  session's proxied 80/443 connections from A. A gateway from before this
  ADR drops the field and answers without it. vmmd's client then removes
  the registration and refuses the boot (`ErrEgressIgnored`).
- **IPv6.** A dedicated session is IPv4-only, as an app with a static
  address is (ADR-20261213134629 §1). vmmd gives it no IPv6, and
  agentproxyd refuses its IPv6 destinations.
- **Lifetime.** Sessions of one account share A. A leaves the host and the
  namespace when its last session ends. Agent-gateway sessions are never
  adopted across a vmmd restart, so a starting vmmd removes every labeled
  address the previous one left.
- **Refusal.** A node that cannot carry A refuses the session with 503
  `capacity` ("Dedicated egress unavailable"). Such a node has no
  node-placed agent gateway, no registration proxy, or an inventory that
  does not match. The session is never sent out from a shared address
  instead.

A dedicated address is only available on nodes running their own agent
gateway (`egress.agent_gateway.per_node` or the named `node`), with
`FAAS_AGENT_GATEWAY_NETNS` and `FAAS_AGENT_GATEWAY_UPLINK_PEER_IFACE` in
vmmd's egress drop-in. Other fleets refuse `"dedicated"`. That path can
follow the app SNAT model later.

### 6. Charge (dedicated, behind the flag)

A reserved dedicated address is billed per day assigned to the account
(`SandboxDedicatedEgressCentsPerMonth` = 500, $5 a month, in `pkg/api/limits.go`, prorated by
day, integer cents). It starts when an operator assigns the address and
stops when it is removed or given to another account. The shared pool is
included in the plan.

The inventory row goes when the address is removed, so a trigger on
`static_egress_addresses` keeps `sandbox_dedicated_egress_assignments`
(address, account, assigned_at, released_at) in the same transaction,
whoever writes the inventory. With `FAAS_SANDBOX_DEDICATED_EGRESS` on,
apid closes each UTC month an hour after it ends into one immutable
`sandbox_dedicated_egress_billing_periods` row per account: address-days
(each UTC day an address was the account's for any part of it, once per
address and day), the rate copied in, and amount = address-days × rate ÷
days in the month, rounded down. A month missed while apid was down is
caught up from the oldest assignment; a closed month is never rewritten.
It only records, like paused sandbox storage before its delivery policy:
sending the line to the billing provider is a later step, taken when the
paid option is offered.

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
2. Dedicated data path (§5): vmmd, agentproxyd, schedd and the gateway's
   Ansible role. It stays dark: apid admits `"dedicated"` only with
   `FAAS_SANDBOX_DEDICATED_EGRESS`, and that is set only after the runtime
   release carrying it (an N-1 vmmd ignores `dedicated_egress_ip`, and an
   N-1 agentproxyd drops `egress`, which vmmd's client refuses). Metal test
   before any address is assigned.
3. Charge (§6), behind the same flag: months are recorded, not yet
   delivered to the billing provider.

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
