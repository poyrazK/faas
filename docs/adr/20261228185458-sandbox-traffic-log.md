# ADR-20261228185458 · Sandbox traffic log, report-only rules and suggested allowlists

- **Status:** proposed, dark (`FAAS_SANDBOX_TRAFFIC_LOG`, off)
- **Date:** 2026-12-28
- **Extends:** ADR-20261117091026 (egress domain policy and domain log), ADR-20261117185346 (agent egress gateway), ADR-20261211105334 (port and address rules)

## Context

`GET /v1/sandboxes/{id}/egress` lists each registrable domain a session was granted, once, and each name it was refused. It does not say which host was contacted, on which port, how often, when, or how much was sent. A customer who wants a strict allowlist has to guess it, and learns what is missing when an agent fails.

The data exists. agentproxyd writes one operator log line for each web connection, with its host, port, bytes and outcome. vmmd's DNS grant knows every refused name. The VM's firewall keeps the other ports.

## Owner decisions (2026-12-28)

- Traffic that got out is grouped by minute. Every refusal is listed on its own, up to a cap.
- Full hostnames are shown, never paths or query strings.
- Every plan has the log: 1, 7, 30 and 90 days on Free, Hobby, Pro and Scale.
- Report-only covers a session's own rules. The account's default policy and the platform's blocks stay enforced.

## Decision

### 1. What is recorded

- **Traffic:** one row for each session, minute, host, port, protocol and result (`allowed`, or `failed` when the destination could not be reached), with the connections opened and the bytes sent and received in that minute.
- **Refusals:** one row each, with the time, host, port when known, and reason: `policy`, `budget`, `platform`, `no_hostname`, `connection_limit` or `request_rule`.
- A session adds at most `SandboxTrafficHostsPerMinute` traffic rows a minute. Traffic to further hosts is added to one row with an empty host, so totals stay right. It keeps at most `SandboxTrafficRefusalsMax` refusals; those past it are counted in one row a minute with result `refused` and an empty host.

### 2. Web ports: the gateway counts

agentproxyd keeps the groups in memory for each registered session. A connection counts in the minute it opened, and its bytes in the minutes they were carried: for an open connection the proxy reads the socket's `TCP_INFO` counters when asked, so a long download or a WebSocket shows while it runs, and `splice` is not given up.

vmmd asks on its registration channel, `GET /v1/traffic/{address}?ack=<sequence>`. Only the node that registered the session may ask. The gateway keeps a batch until the next request acknowledges it, so a lost answer is sent again and never counted twice. A vmmd that restarted acknowledges whatever batch is outstanding, since its predecessor had reported it. The gateway counts a session only once its node has asked, and stops when the node has not asked for five minutes, so a node with the log off costs nothing.

### 3. Lookups and other ports: vmmd counts

vmmd adds the lookups its DNS grant refuses. Connections to ports opened by a port or address rule do not pass the proxy; the VM's flow set counts them, and vmmd names the host from its own DNS grants (slice 2). Until then they are not in the log, and its documentation says so.

### 4. Transport and storage

- vmmd sends a `traffic` frame on the session's stream each minute and once at the end. It sends it only when the start frame asks (`traffic_log`), because an older reader ends a session on a frame it does not know. schedd relays both.
- agentd writes the rows under the session's lease. A failed write loses a minute of the log, never the session.
- agentd deletes rows past the plan's retention, in bounded batches.

### 5. Reading it

`GET /v1/sandboxes/{id}/traffic` answers a page of traffic, newest first, and `GET /v1/sandboxes/{id}/traffic/refusals` one of refusals. Both need `sandboxes:read`.

### 6. Report-only rules and suggestions (slice 3)

`network.enforcement: "report"` keeps the session's own `allow` and `deny` from being enforced. The policy enforced is the account's alone, and vmmd marks what the session's rules would have refused. `GET /v1/sandboxes/{id}/egress/suggestion` answers the smallest allow list that covers what the session reached.

An older vmmd enforces the account's policy and reports nothing, so skew never opens more than the customer asked for.

## Consequences

- A hostname can hold a customer or bucket name. The log is visible to whoever may read the account's sandboxes, and it is deleted by plan.
- Bytes are TCP payload on the VM's side of the proxy, so they are a little below the metered interface bytes. The log is not used for billing.
- The host is the name the client gave (SNI or `Host`), which code in the sandbox can choose. A suggested allowlist is a draft for a person to read, never applied on its own.
- A gateway restart loses what it had not handed over, at most about a minute.
- Nodes without the agent egress gateway record refused lookups only.

## Rejected alternatives

- **One row for each connection.** An agent can open thousands a minute, and a scan would fill the table.
- **Shipping the operator log.** It holds other accounts' lines and has its own retention.
- **Counting bytes in the proxy's copy loop.** It gives up `splice`, on every byte of every session.
- **Report-only for the account's policy.** A leaked sandbox key could then step around the account's rules.

## Rollout

1. Release. The gateway, vmmd, schedd and agentd can be updated in any order; without the switch nothing is asked for.
2. When every node runs it, set `FAAS_SANDBOX_TRAFFIC_LOG=1` on agentd and apid.
- **Rollback:** unset it. Rows already kept are hidden with the API and deleted when they expire.
