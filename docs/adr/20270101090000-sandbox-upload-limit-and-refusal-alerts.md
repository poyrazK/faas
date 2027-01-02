# ADR-20270101090000 · Upload limits and refusal alerts for sandbox sessions

- **Status:** proposed (owner decisions, 2027-01-01: refusals go to an event and to an alert-rule metric; 20 refusals in 10 minutes unless the account changes it; a limit is set on a session or a named policy and the lower wins; at the limit the internet is cut and the session keeps running). Limits are off until the operator turns on `FAAS_SANDBOX_UPLOAD_LIMIT`.
- **Date:** 2027-01-01
- **Builds on:** ADR-20261228185458 (traffic log), ADR-20261230143000 (named network policies), ADR-20261210094342 (live network updates), ADR-20261210083328 (sandbox events).

## Context

An account can see what a web session reached and was refused, but only by reading the log. Nobody is told that an agent keeps trying hosts it may not reach. And a session with an open host can send any amount of data there: rules say where, not how much.

## Decision

### 1. The limit

- `network.upload_limit_mb` at create, and `upload_limit_mb` on a named policy, in MiB. A policy may hold only a limit. None is set by default. The most is `SandboxUploadLimitMBMax`.
- The lower of the two is in force. A policy that only reports its rules still limits: what was sent cannot be taken back.
- `PATCH /v1/sandboxes/{id}/network` takes `upload_limit_mb` *beside* `network`, because `network` replaces the rules whole and a change of the limit must not drop them. `0` lifts the session's own limit; its policy's stays.
- It holds for the life of the session, pauses included. A fork or a start from a checkpoint keeps the limit and starts its own count at 0.
- Only `web` sessions are counted. `registries` sessions reach package registries only.

### 2. The firewall holds it

- The session's namespace has its own table, `faas_upload`, hooked after the policy chains. It sees only packets the policy accepted, IPv4 and IPv6.
- A counter holds the bytes that left and an nft quota holds the limit. At the limit every packet the guest sends on a connection it opened is refused, acknowledgements too, so running downloads stop as well.
- Not counted: answers on connections others opened to the session (previews, public ports), private ranges (private calls, and the platform resolver) and what the guest receives. Gregale's own public addresses are counted, since any account's app answers there.
- Packet headers and retransmissions count. The number is a little above what an application wrote.
- A quota also counts the packets it refuses, so the counter, not the quota, says what was sent. A change of the limit is one nft transaction that starts the quota again from the counter. The kernel refuses a quota used past its limit, so a limit below what was already sent starts full.

### 3. The node counts, agentd stores

- vmmd reports the count to agentd through schedd: every 10 seconds while a limit holds, once a minute otherwise, only when it changed, and once more before the VM stops. The limit itself never waits for a report.
- It is sent only when agentd asked, because an older reader ends a session on a frame it does not know.
- **It fails closed.** A node says in its boot answer that it holds the limit. A session with a limit on a node that does not say so ends with `upload_limit_unavailable`, and a live change to one ends the way a failed network update does.
- The count is passed back at resume, so a pause or a move to another node does not reset it. A pause reads it once the guest has stopped, since the network is up until then. A node that dies loses at most the last report.
- A session with a limit, or one that already sent data, does not take a prepared network; a session that is only counted takes a spare that counts.

### 4. `sandbox.upload_limit_reached`

Published when the limit is first reached, with `sent_bytes` and `upload_limit_mb`. Only raising or lifting the limit clears it, so reaching the new one publishes again and a resume does not. Until the node has applied a change, its reports that the limit is reached are about the old limit and are not taken.

### 5. Refused connections

- `sandbox.connections_refused` is published when a session was refused 20 connections in 10 minutes, at most once an hour for each session, with up to five destinations. `GET` and `PUT /v1/sandbox-network-alerts` `{"refusals": N}` read and change the number for the account; `0` turns it off.
- Counted: hosts the rules refuse, private addresses, requests without a host name and requests a credential's rules refuse. Not counted: a session at its connection limit or its name budget, which was only busy. Past the 1,000 refusals a session's log holds, `sandbox_traffic.not_allowed` counts the ones that count here; refusals the node itself left out of its report have no reason and do not count.
- The alert-rule metric `sandbox_refused_connections` counts the same refusals over all the account's sessions, for a threshold, a window (up to 24 hours, the shortest traffic log) and any notification channel. A rule on any app counts the account, like `job_failures`.
- Both read the traffic log, so they work where it is on and have no switch of their own.

### 6. Rollout

Turn `faas_sandbox_upload_limit` on only after every vmmd, schedd and agentd run the release: an older node would end a limited session. With the switch on, every web session is counted, so `network.upload.sent_bytes` is there without a limit; a session already running is counted from when agentd takes it over after the switch. Turned off, limits already set stay in force and can be lifted.

## Consequences

- One more nft table and two rules for a web session; a prepared network for counted sessions is its own kind of spare.
- `network.upload` is up to a minute old without a limit and ten seconds with one.
- The far side of a connection cut at the limit is not told and times out on its own.
- DNS questions to the platform resolver are not counted. They are a slow way to send data out, and the resolver already limits names.

## Rejected

- *Counting in the egress gateway*: it sees only ports it relays, and not the addresses a rule opens directly.
- *Pausing or ending the session at the limit*: it loses the work in progress for a limit that only concerns the network.
- *A plan-wide default limit*: it would cut customers who never asked for one.
