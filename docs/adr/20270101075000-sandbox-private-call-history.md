# ADR-20270101075000 · History of sandbox sessions' private calls

- **Status:** accepted (owner decisions 2027-01-01), dark (read behind `FAAS_SANDBOX_TRAFFIC_LOG`, off)
- **Date:** 2027-01-01
- **Extends:** ADR-20261223130000 and ADR-20261225075804 (private networking), ADR-20261226073706 (connectors), ADR-20261228185458 (traffic log)

## Context

The traffic log shows what a sandbox session reached on the internet. Its private calls, to apps, to other sessions and through connectors, and apps' calls into it, are in no log. A customer whose agent got a 403 or a closed connection cannot see why, and an app's owner cannot see which sessions call it.

## Owner decisions (2027-01-01)

- Both sides see it: a session's log has the calls it made and those made to it, and an app lists the sessions that called it or that it called.
- Calls are totals by minute with their results. Every refusal is listed on its own, up to a cap.
- As the traffic log: names, never paths, for 1, 7, 30 and 90 days on Free, Hobby, Pro and Scale.

## Decision

### 1. What is recorded

- **Calls** (`sandbox_private_calls`): one row for each session, minute, direction, peer, environment, port and result, with the number of calls, the HTTP responses by class and the bytes each way. A call is an HTTP request when it goes to an app, and a connection otherwise. The result is `allowed`, or `failed` when a connection was let through but did not reach its target. A gRPC call is classed by the status in its trailers, as in request logs. A request whose caller left before an answer has no response class. An app that cannot answer shows as a 5xx response.
- **Refusals** (`sandbox_private_refusals`): one row each with the reason: `not_granted`, `app_refuses`, `not_running`, `not_connected`, `port`, `rate_limit`, `connection_limit` or `unavailable`. A session that paused or moved after it was looked up is `not_running`; `unavailable` covers access that could not be checked and a connector relay that could not be reached. Equal refusals within one report are one row with `attempts`.
- Rows are from the session's side. A call between two sessions writes one in each history. A name the session was not given is recorded only for the caller: nobody else may learn of the attempt.
- A hosted agent run's calls (ADR-20261230130000) take the same path and are not recorded: a run is not a session.
- An app's attempt to reach a session that did not let it in is not recorded, because the gateway then knows no session. Nor is one to port 443, which the private TCP proxy refuses before it looks up where it goes.

### 2. gatewayd-internal counts

It carries every private call and is the only one that sees the HTTP status. It counts in memory and writes every `SandboxPrivateCallsReportSec` seconds, and once more when it has drained. A connection or request counts in the minute it began, and a connection's bytes in the minutes they were carried, so an open one shows while it runs.

A session's own code chooses the ports and names it calls. Past `SandboxPrivateCallGroupsPerReport` groups in a report its calls are counted without their port, and past `SandboxPrivateRefusalsPerReport` different refusals the rest are counted together. The store lists a session's newest `SandboxTrafficRefusalsMax` refusals and counts older ones in their minute with result `refused`. Refusals counted together lose their port and, when access to it was not checked, their peer: an app still finds its own by its id. Totals stay right.

A failed write, or a gateway that crashes, loses at most one report. History never delays or fails a call.

Recording has no switch: the rows exist only where private calls do. agentd deletes expired rows with the traffic log's sweep.

### 3. Reading it

- `GET /v1/sandboxes/{id}/private-calls` and `/private-calls/refusals`, with `sandboxes:read`; `gregale sandbox session calls list <id> [--refusals]`.
- `GET /v1/apps/{slug}/sandbox-calls` and `/sandbox-calls/refusals`, for whoever may read the app; `gregale app <slug> network sandbox-calls [--refusals]`. Directions and bytes are turned to the app's side. It names sessions by id only. Each row is kept for the days of the session's plan, which in an organization can differ from the app's.

Both answer `sandbox_unsupported` while `FAAS_SANDBOX_TRAFFIC_LOG` is off.

## Alternatives

- **vmmd or the guest counts.** They see connections, not HTTP results, and the guest is not trusted.
- **One row for each call.** Exact times, but a busy session would write a hundred rows a second.
- **Add the calls to `sandbox_traffic`.** Its rows are keyed by host and written under agentd's lease on the session. Calls into a session arrive on other nodes, and need a direction, a peer id and HTTP results.
