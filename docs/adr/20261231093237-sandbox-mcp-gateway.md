# ADR-20261231093237: A sandbox session calls the account's MCP servers

- **Status:** proposed
- **Date:** 2026-12-31
- **Related:** ADR-20261027090016 (the capability gateway, whose amendment 4
  left "sandbox sessions as callers" as a separate step; this is that step),
  ADR-20261027090017 (agent connections, whose client this reuses),
  ADR-20261223130000 (private calls, whose access rules this follows),
  ADR-20261208174206 (brokered credentials)

## Context

An agent run reaches its seller's MCP servers through the capability gateway:
outboundd holds the credential and the run sees tool names, schemas and
results. An agent that the customer runs in a plain sandbox session has no such
way. It needs the credential inside the session, or a brokered placeholder,
which allows every request to that host and not a list of tools. E2B has
an MCP gateway in the sandbox, whose credentials are inside it.

guest-init already relays `127.0.0.1:2774` to outboundd in every session.
Nothing answered there: vmmd keeps that host port closed to sessions and had no
identity to give such a connection.

## Decision

### 1. API

`POST /v1/sandboxes` takes `mcp`:

```json
{"mcp": {"calls_per_day": 500, "servers": [
  {"name": "billing", "integration": "<outbound integration id>",
   "path": "/mcp", "tools": ["lookup_invoice", "refund"]}]}}
```

The session calls them at `http://127.0.0.1:2774/mcp`, which the session's view
shows as `mcp.url`. It sees each tool as `<name>__<tool>` and no tool that is
not listed. The address answers inside the session only and takes no token.

- A server is one of the account's own outbound integrations: enabled, with a
  sealed credential, not an AI provider. A tenant's provider sign-ins, the
  built-in tools and the catalog are not offered.
- **A listed tool runs at once.** There is no `approve` mode yet. An approval
  has to be asked for and decided outside the session, which needs its own
  table and routes; that is the next step. Taint (ADR-20261027090016
  amendment 5) does not apply: outside content reaches a session in ways the
  gateway does not see, so it could not promise anything.
- The server receives `Gregale-Sandbox: <session id>`, and `Gregale-Tenant` for
  a platform tenant's session.
- Calls are counted per session and UTC day, up to the plan's
  `SandboxMCPCallsPerDayMax` (0 / 1,000 / 5,000 / 20,000). A day, because a
  persistent session has no end. The integration's own limits apply as well.

### 2. Who may grant it

The session acts with a credential the account stored. So the caller needs what
creating an agent on the same servers needs: the personal account, `apps:read`
and `deploy:write`. A key for sandboxes alone is refused. The session is
protected like one with private access: entering it needs `apps:read`.

Each server's integration must be one an agent version could name: enabled, the
account's own, with a stored credential, and allowing POST to the path. Create
refuses it otherwise, because a session's servers cannot be changed.

The key that created the session is recorded and read again on every request.
Revoking it, letting it expire or taking away `deploy:write` ends the access at
once, as do an abuse hold, a suspended account or tenant and the session's end. A fork
and a session started from a checkpoint have no servers.

### 3. Identity

vmmd signs a relay assertion for a session's VM: `sandbox_relay:<session id>`
with the account and the instance, for the relay's audience, at most five
minutes. It goes from vmmd to outboundd and never into the guest. No other
verifier accepts it, and the token a session mints for its own OIDC identity
(ADR-20261223213000) is not accepted here.

outboundd gives a session's connection the gateway and nothing else. Every
other path answers 404, so a session reaches no integration, model or route of
the account through the relay. It checks that the session is live on the
instance that connected. vmmd does not know which sessions have servers, so it
takes at most `SandboxMCPDialsPerSecond` new connections from each, after a
burst: untrusted code cannot crowd apps and runs out of outboundd.

The gateway is a second instance of the capability gateway with a store of its
own. That store has no approvals, limits, memory or timeline, so those parts
stay off without a condition in each of them.

## Consequences

- No change to the guest, the agent base image or a protocol file. vmmd and
  outboundd must both carry it and be switched on; until then a connection is
  closed, as before.
- A prompt injection in a session can call any listed tool within the day's
  count. List read-only tools for agents that read the open web.
- outboundd caches a server's tool list per session, so an account that starts
  many short sessions reads the list once for each.
- `getMcpUrl()` in the E2B-compatible SDKs answers this address. E2B's answers
  from outside and has a token; ours does not leave the session.

## Rollout

`vmmd_sandbox_mcp` on the compute nodes, then `faas_sandbox_mcp` on the control
plane (both render `FAAS_SANDBOX_MCP`), off. vmmd opens a host port to a session
only when it is named (ADR-20261027090013 §10); this one opens with the switch,
so with it off a session reaches what it did before. Steps: runbook `SandboxSessionsSwitchOn.md` section 16.

## Not built

Approvals, an address outside the session, tenants' provider sign-ins, a CLI
flag, and changing the servers of a running session.
