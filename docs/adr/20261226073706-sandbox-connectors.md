# ADR-20261226073706: Sandboxes reach a customer's own network through a connector

- **Status:** proposed
- **Date:** 2026-12-26
- **Related:** ADR-20261223130000 (private calls, whose data path this
  extends), ADR-378 (the laptop bridge, whose tunnel this reuses),
  ADR-20261027090013 (sandbox sessions)

## Context

An agent in a sandbox often needs one database or internal page of its owner's
network. Today the owner has to give it a public address, or allowlist
Gregale's egress addresses, which other customers share.

Owner decisions, 2026-12-26:

1. A connector the customer runs comes first; a WireGuard peer may follow.
2. The connector dials out. The customer opens no inbound port.
3. TCP only, and only the hosts and ports the customer lists.

## Decision

### 1. API

- `POST /v1/sandbox-connectors {"name": "office"}` returns a token, once. Only
  its SHA-256 is stored; the token holds 256 random bits. `GET` lists the
  connectors and whether each runs. `DELETE /v1/sandbox-connectors/{name}`
  works while sessions use it, so a leaked token can be shut off at once.
- `POST /v1/sandboxes` takes `private.connectors`:
  `[{"connector": "office", "services": ["orders-db"]}]`. The session connects
  to `orders-db.office.connector.internal`.
- Naming a connector needs what `private.apps` needs: a caller that may read
  the account's apps, and no platform tenant. Such a session is protected like
  one with app access (`requires_app_read`). It stops working when the key
  that created it is revoked.
- A fork or a start from a checkpoint gets none of its source's connectors.

### 2. The connector

`gregale sandbox connector run --service orders-db=10.0.3.7:5432` runs in the
customer's network with the token in `GREGALE_CONNECTOR_TOKEN`. It opens one
WebSocket to the API and serves HTTP/2 over it; each session connection is one
stream that names a service. **The connector owns the list of addresses.** It
announces only names, and refuses a name that it does not list, so neither a
session nor Gregale can make it dial anything else. It prints one line per
connection with the session's id.

It may run in several places at once. Connections spread over them, and one
that cannot reach a service is passed over before any byte is sent.

### 3. Data path and authorization

```
process -> guest-init -> vsock 1045 -> vmmd -> gatewayd-internal
        -> apid -> bridged -> tunnel -> connector -> service
```

Up to gatewayd-internal this is ADR-20261223130000's path: vmmd attests the
session, account, node and instance. Then, for every connection:

- **gatewayd-internal** checks in one statement that the session is live there,
  its account is active, its creator's key still works and it was given the
  service. The same statement writes a ticket: a random value, stored as a
  digest, for that session, connector and service, good for 10 seconds.
- It redeems the ticket at `GET /v1/sandbox-connectors/dial`. apid proxies this
  and the connectors' `connect` to **bridged** over loopback and authorizes
  neither: bridged reads the token or ticket itself, takes a ticket once, and
  picks a tunnel of the same account that serves the name.
- bridged checks each open tunnel's token again every 5 seconds. Deleting the
  connector, or suspending the account, ends the tunnel and its connections.

bridged keeps its shape: unprivileged, loopback only, a read-only database
login, no disk. It holds tunnels in memory, so with more than one control-plane
node a dial has to reach the node that holds the tunnel; there is one today.

### 4. Groups

ADR-20261223130000 keeps a group from lending app access. The same holds here,
more strictly: a session that holds a connector's services is reachable only
from sessions that hold all of them.

### 5. Limits

In `pkg/api/limits.go`: connectors per account by plan (0/1/5/20), services per
connector (50) and per session (20), processes per connector (4), and open
connections per connector (128), per account (256) and per relay (512). A
stream buffers at most 256 KiB in the relay, which has 256 MB. The session's
own connection limits also apply.

### 6. Rollout

`FAAS_SANDBOX_CONNECTORS` on apid and bridged (`faas_sandbox_connectors`), off
by default. It goes on only once every node's vmmd, schedd, agentd,
gatewayd-internal and agent base image carry this release: an older guest
refuses the names, and the session fails with `sandbox_private_unavailable`.
bridged runs when either this or the laptop bridge is on.

## Alternatives

- **WireGuard first.** It carries UDP and whole subnets, but needs keys,
  addresses and routes on both sides, and a tunnel into tenant networking on
  every node. The owner put it second.
- **Let the session name host and port.** Untrusted code would then choose what
  is dialled inside the customer's network.
- **A signed ticket instead of a row.** It needs a key shared by every gateway
  and the relay. A row needs none and can be revoked.
- **A tunnel to each compute node.** Fewer hops, but every node would need a
  public listener for tunnels, which only gatewayd-public may be.

## Consequences

- Traffic crosses the control-plane node. A connection's speed is bounded by
  its 256 KiB window and the round trip to the connector.
- A restart of apid, bridged or the edge drops open connections. The connector
  reconnects within seconds; sessions reconnect themselves.
- A service with TLS sees the `.connector.internal` name, so its certificate
  does not match unless the client sets the server name.
- Gregale relays the bytes, so it can read traffic that is not encrypted.
- TCP only. A half-close ends the connection, as for every private call.
