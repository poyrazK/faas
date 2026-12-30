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

- **Traffic:** one row for each session, minute, host, port, protocol and result (`allowed`, or `failed` when the destination could not be reached), with the connections opened, the bytes sent and received in that minute, and up to `SandboxTrafficAddressesMax` of the addresses behind the name.
- **Refusals:** one row each, with the time, host, port and protocol when known, and reason: `policy`, `budget`, `platform`, `no_hostname`, `connection_limit` or `request_rule`.
- A session adds at most `SandboxTrafficHostsPerMinute` traffic rows a minute. agentd applies the cap over everything the session already has in that minute, because the gateway and the firewall count apart. Traffic past it is added to one row with an empty host and port 0, so totals stay right. It keeps at most `SandboxTrafficRefusalsMax` refusals; those past it are counted in one row a minute with result `refused` and an empty host.
- Code in the sandbox chooses the names it sends, so a name is kept only when it is plain text (letters, digits, `.`, `_`, `-`, `:` and `*`, at most 253 bytes). Otherwise a refusal has an empty host, and traffic shows the address.

### 2. Web ports: the gateway counts

agentproxyd keeps the groups in memory for each registered session. A connection counts in the minute it opened, and its bytes in the minutes they were carried: for an open connection the proxy reads the socket's `TCP_INFO` counters when asked, so a long download or a WebSocket shows while it runs, and `splice` is not given up.

vmmd asks on its registration channel, `GET /v1/traffic/{address}?ack=<sequence>`. Only the node that registered the session may ask. The gateway keeps a batch until the next request acknowledges it, so a lost answer is sent again and never counted twice. A vmmd that restarted acknowledges whatever batch is outstanding, since its predecessor had reported it. The gateway counts a session only once its node has asked, and stops when the node has not asked for fifteen minutes, so a node with the log off costs nothing.

vmmd asks for the first time right after it registers a VM, before the VM boots, so a template's start and ready commands are counted. Fifteen minutes covers the longest ready command, which ends before the session's first report. If that request fails, the session starts anyway and its log begins with the first report.

An answer sent again holds only the old batch. vmmd then asks once more at once, so the last report before a close or a pause also has what came since.

A brokered connection is `allowed` once its host, or the service a forward names, was reached, and `failed` when neither was: the gateway answers the VM's TLS itself, so the VM connecting proves nothing.

### 3. Lookups and other ports: vmmd counts

vmmd adds the lookups its DNS grant refuses.

Connections to ports other than 80 and 443, and UDP to any port, which a port or address rule opened, do not pass the proxy. Each web-mode VM's namespace gets a second forward chain, after the policy chain, so it sees only packets the policy accepted. Its rules leave TCP 80 and 443 to the gateway. They count new flows and the bytes each way by remote address, protocol and port in three sets, and drop nothing. A flow is counted at its first packet only, so UDP that gets no answer is one connection however many packets it sends. vmmd reads them each minute and reports their growth.

- The host is the name the session resolved to that address. An address with no name, or with several, is shown as the address, and so is every UDP destination, because UDP is opened by address only.
- Private addresses are the platform's own services and are left out.
- Bytes here are IP packets, headers included.
- These rows are always `allowed`: the firewall does not know whether the far side answered. Zero bytes received means it did not.
- A destination the firewall blocked becomes a refusal: `platform` for private addresses and mail ports, `policy` for the rest. It is listed when first blocked, and again only after ten quiet minutes, because the firewall remembers destinations and not attempts.
- UDP to ports 80 and 443 that no rule opened is not listed. It is HTTP/3, which a name rule never opens, and a client goes on over TCP: listing it as `policy` would read as if the name were refused.

A VM started before this has no such chain, so it reports only its web traffic and its blocked destinations. A new VM's counters start at zero, so its first report has everything since it booted. The first reading after a vmmd restart is a starting point, so up to a minute is lost and nothing is counted twice.

### 4. Transport and storage

- vmmd sends a `traffic` frame on the session's stream each minute and once at the end. It sends it only when the start frame asks (`traffic_log`), because an older reader ends a session on a frame it does not know. schedd relays both.
- vmmd keeps a report until the stream takes it. When a stream breaks, the session's next stream sends that report, and one still being collected, first. A report the stream had taken but not delivered when it broke is lost.
- agentd writes the rows under the session's lease. A failed write loses a minute of the log, never the session.
- agentd deletes rows past the plan's retention, in bounded batches.

### 5. Reading it

`GET /v1/sandboxes/{id}/traffic` answers a page of traffic, newest first, and `GET /v1/sandboxes/{id}/traffic/refusals` one of refusals. Both need `sandboxes:read`.

### 6. Report-only rules and suggestions (slice 3)

`network.enforcement: "report"` keeps the session's own `allow` and `deny` from being enforced: only the account's policy is. The rules are stored beside the enforced ones, in `egress_report_allow` and `egress_report_deny`, and forks and checkpoints keep them. `PATCH /v1/sandboxes/{id}/network` turns a running session from one to the other.

The log already holds everything the session reached, so apid compares it with the reported rules when it is read and marks each entry `would_refuse`. Nothing on the node changes. An apid from before this either refuses the unknown field or enforces the rules, which is never wider than what the customer asked for.

`GET /v1/sandboxes/{id}/egress/suggestion` answers an allow list that covers what the session reached, and those destinations with their totals. Past `SandboxEgressRulesMax` rules it joins names under their registrable domain and says so (`widened`), and past it still it keeps the busiest and says `incomplete`.

The comparison follows what enforcing the rules would do:

- Rules that only deny keep the enforced allow list, and a credential that only holds request rules opens no host.
- A denied range marks a name when one of its logged addresses is in it. A name on a port that only an address range opens is marked when a logged address is outside the ranges, and not when none was logged.
- An address on a TCP port that a domain rule opens is not marked. The log shows an address when several names share it, and one of them may be the rule's.

## Consequences

- A hostname can hold a customer or bucket name. The log is visible to whoever may read the account's sandboxes, and it is deleted by plan.
- Bytes are TCP payload on the VM's side of the proxy, so they are a little below the metered interface bytes. The log is not used for billing.
- The host is the name the client gave (SNI or `Host`), which code in the sandbox can choose. A suggested allowlist is a draft for a person to read, never applied on its own.
- A gateway restart or reload loses what it had not handed over, at most about a minute, and the rest of the connections a reload lets finish.
- Nodes without the agent egress gateway do not record web traffic, only the rest.

## Rejected alternatives

- **vmmd marks what the reported rules would refuse.** It needs two more fields on every start and network frame, and an older node would silently not mark. The log answers the same question.
- **One row for each connection.** An agent can open thousands a minute, and a scan would fill the table.
- **Shipping the operator log.** It holds other accounts' lines and has its own retention.
- **Counting bytes in the proxy's copy loop.** It gives up `splice`, on every byte of every session.
- **Report-only for the account's policy.** A leaked sandbox key could then step around the account's rules.

## Rollout

1. Release. The gateway, vmmd, schedd and agentd can be updated in any order; without the switch nothing is asked for.
2. When every node runs it, set `FAAS_SANDBOX_TRAFFIC_LOG=1` on agentd and apid.
- **Rollback:** unset it. Rows already kept are hidden with the API and deleted when they expire.
