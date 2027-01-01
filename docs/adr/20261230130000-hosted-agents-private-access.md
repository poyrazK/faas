# ADR-20261230130000 · Hosted agents call internal apps and connected services

- **Status:** proposed (owner decisions 2026-12-30: direct calls with a read-only guard, apps and connectors, a separate app setting for agents), off
- **Date:** 2026-12-30
- **Extends:** ADR-20261027090010 (agent runs), ADR-20261027090016 (capability gateway), ADR-20261223130000 (sandbox private calls), ADR-20261226073706 (connectors)

## Context

A hosted agent run has no network card. It reaches the outside only through the
capability gateway's tools and the model relay. A customer whose agent must read an
order from their own internal app had to give that app a public MCP server or answer a
caller tool from code of their own. Sandbox sessions can already call internal apps and
the customer's network, over a path that needs no network card.

## Decision

### 1. Both sides agree

1. A version names what its runs reach in `capability_policy.private`: `apps`
   (`app`, `environment`) and `connectors` (`connector`, `services`). Each entry may be
   `read_only`, `trusted` or both. In `gregale.yaml` it is the agent's `private` section.
2. An app lists the environments that accept agents in `agent_caller_environments`
   (`gregale app <app> --agent-callers`). The lists for sandbox sessions do not let an
   agent in: an agent acts without a person, so its owner decides it apart.
3. Only the account's own apps count. An organization's shared app is not reachable.
4. A run for a platform tenant has no private access: its prompt is the customer's
   customer's. A fan-out's judge and test command have none either.
5. Limits are the sandbox session's (`SandboxPrivate*` in `pkg/api/limits.go`).

### 2. The path is the sandbox session's

agentd sends the version's names with the run's request (`private_hosts`). guest-init
resolves them to local addresses and sends each connection over vsock to vmmd, which
names the run, account, node and instance from its own records. gatewayd-internal reads
the run's access from the database for every connection and every HTTP request, so a
cancelled or finished run loses it at once. Nothing the guest sends identifies it.

A connector's service is reached with a one-use ticket, as a session's is.
`sandbox_connector_dials` holds either a session or a run.

A run's VM may be paused while it waits on the model (ADR-20261027090012). Its private
connections' bytes count as activity and resume it, as the model's do. Waiting on an app
alone never pauses it.

The app sees `X-Faas-Caller-Agent-Run` and `X-Faas-Caller-Agent`. The gateway sets them
and removes any a guest or a client sent.

### 3. After outside content, a run only reads

Any code in the VM can make these calls, so there is no tool call to hold for approval.
The gateway refuses instead:

1. A read is `GET`, `HEAD` or `OPTIONS` without an upgrade. Everything else acts.
2. A `read_only` app takes reads only.
3. A run that has read outside content may not act at any app. "Outside content" is the
   capability gateway's own record (`taint_source`), an untrusted input or a GitHub
   event.
4. The answers of an app that is not `trusted` count as outside content, as a
   connection's and a caller tool's do. The run is marked before the request is sent.
5. Gregale cannot see what a TCP connection does, so a connector entry must say
   `read_only` (the services refuse changes themselves), `trusted`, or both. One that is
   not `read_only` is closed to a run that has read outside content.
6. A call that is still open can carry what the run reads later. An acting connection,
   an upgrade and a request with a body are checked again every
   `AgentPrivateRecheckSec` (5 s) and ended once the run may not act.
7. The first acting call is recorded (`acted_at`) before it is made, so a run whose
   machine is lost afterwards is not started again (ADR-20261224110000).

A refusal is a 403 problem with the code `agent_private_denied` and a detail the agent
can act on.

### 4. Tests and replays only read

A test case, an experiment and a replay of a failure run with every app `read_only` and
only the `read_only` connectors.

### 5. Rollout

`faas_agent_private_access` (`FAAS_AGENT_PRIVATE_ACCESS`, off) makes apid accept
`capability_policy.private`. agentd, bridged, schedd, vmmd, gatewayd-internal and the
agent base image need no switch, but all must run this release first: an older agentd
drops the names and an older guest does not resolve them. Turning it off refuses new
versions; stored ones keep working.

## What this does not do

- It does not stop a leak. A run that may open web pages can put what an internal app
  answered into an address. Give an agent with web tools only what may leave.
- It trusts HTTP's rules. An app that changes something on `GET` is not protected.
- A run already sending when it reads outside content has up to 5 seconds left.
- The timeline shows the outside content's source, not each private call.

## Alternatives

- **A `gregale_http` tool that waits for approval.** Refused: code in the run, such as a
  test suite or an SDK, could not use it, and the model would have to build each request.
- **The sandbox list for both.** Refused by the owner: an app that takes a developer's
  session need not take an agent that runs alone.
