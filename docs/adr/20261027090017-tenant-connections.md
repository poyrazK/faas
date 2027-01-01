# ADR-20261027090017 · Tenant connections: per-tenant OAuth for agents, held by the platform

- **Status:** proposed (owner decision D19, 2026-10-19). Amendment 1 (2026-12-22, proposed): the owner's choices for the first version, and its slices.
- **Date:** 2026-10-19
- **Builds on:**
  - ADR-20261027090016 (capability gateway);
  - ADR-226 (platform tenants);
  - ADR-253 (customer-sealed outbound credentials), ADR-178 (fleet sealed-secret domain), ADR-249 (platform-held authorization).
- **Related:**
  - ADR-1190 (application Auth). That is end-user *sign-in*. This ADR is server-side *API authorization*, and the two share no tokens.
  - ADR-20261027090010 (agent runs), ADR-20261027090013 (sessions).
- **Decision:**
  - A **connection** is one platform tenant's OAuth grant to one provider: for example, tenant `acme-42`'s Google Drive, read-only.
  - The seller's end user creates it through a Gregale-hosted connect flow, using the **seller's own OAuth client**.
  - Gregale seals the tokens, refreshes them, and uses them only inside outboundd, when a run for that tenant calls a provider through the capability gateway (ADR-20261027090016).
  - Tokens never reach a VM, the seller's backend, logs or the model.
- **Why:**
  - **The hardest part of multi-tenant agents.** Sellers' agents act for many end users, each with their own Slack, Drive, GitHub or CRM. Building OAuth flows, token storage, refresh, revocation and per-user scoping is the most common piece of infrastructure sellers build around agents. Dedicated products exist to provide it.
  - **Gregale already has the parts:** platform tenants (ADR-226), sealed credential custody in outboundd (ADR-253), workload identity per run (ADR-250, ADR-20261027090016).
  - **Injection safety.** A token inside the VM can be exfiltrated by injected content. A token in outboundd can only be used through policy, budget and audit.
- **Consequences:**
  - New tables, a connect flow and callback hosts.
  - A token-refresh worker in outboundd.
  - Tool packs and authenticated passthrough for a first set of providers.
  - Connection webhooks.
- **Rejected alternatives:**
  - **Gregale-owned OAuth clients for every provider in the first release.** Provider app verification, scopes review and brand liability would sit with Gregale. Sellers' end users should see the seller's name on the consent screen. Gregale-owned clients can come later for long-tail providers.
  - **Returning tokens to the seller.** The seller would then store them, and the point of custody is lost.
  - **Putting tokens in the VM environment.** Rejected for the reasons above, and by ADR-249's own reasoning.
  - **Building on ADR-1190.** Sign-in tokens prove who the user is. They are not long-lived API grants with refresh.

## Context

The capability roadmap (D19) lists connections second, after the capability gateway. Agent sellers (D1) run one agent for many tenants. The run already knows its tenant (ADR-226, ADR-20261027090016 §2); what's missing is the tenant's authority to act in their own SaaS accounts.

## Decision

### 1. Objects

| Table (owner) | Holds |
|---|---|
| `oauth_clients` (apid) | The seller's OAuth client per provider: client ID, sealed client secret, allowed scopes, redirect host |
| `connections` (apid intent; outboundd token state) | Account, platform tenant, provider, granted scopes, status (`pending`, `active`, `expired`, `revoked`, `error`), and the sealed access and refresh tokens. A CHECK covers the status column |
| `connection_events` (outboundd) | Created, refreshed, failed, revoked: audited, with no token material |

- **Sealing.** Tokens and client secrets are sealed to the fleet recipient (ADR-178), as ADR-253 does for customer credentials. They are decrypted only in outboundd's memory.
- **Ownership.** apid writes intent: clients, starting a connection, revoking. Only outboundd writes token state: exchange, refresh, expiry.

### 2. The connect flow

1. The seller's backend calls `POST /v1/connections:start {tenant, provider, scopes, return_url}` with its API key. It receives a single-use connect URL, bound to account, tenant, provider and scopes and valid for 10 minutes.
2. The end user opens the URL. It redirects to the provider's consent screen with the seller's OAuth client, PKCE, and a `state` bound to the connect URL.
3. The provider redirects to Gregale's callback host, where outboundd exchanges the code and seals the tokens. The connection becomes `active`.
4. The end user is returned to `return_url`, and the seller receives a `connection.created` webhook carrying no tokens.

- **The callback host** is its own registrable domain, separate from preview URLs, so the provider redirect allowlist names only Gregale's callback host.
- **An embeddable connect component** (a React button and modal) comes after the API.

### 3. Refresh and lifecycle

- **Refresh.** outboundd refreshes access tokens before expiry, and on any 401 retries once after refreshing.
- **Failure.** A refresh failure sets `expired` and sends a `connection.expired` webhook, so the seller can ask the user to reconnect.
- **Revocation.** It comes from the seller (`DELETE /v1/connections/{id}`), from tenant deletion or suspension (ADR-226), or from the provider. It wipes the sealed tokens and calls the provider's revoke endpoint when one exists.

### 4. Use inside runs

- A run's capability policy (ADR-20261027090016 §3) lists the providers it may use. outboundd uses only the connection of the run's own tenant, and only with scopes within those granted.
- **Two ways to use a connection:**
  - **Tool packs:** MCP tools for the first providers, such as `github.create_pr_comment`, `slack.post_message`, `gdrive.search` and `gdrive.read`. Each tool is marked sensitive or not.
  - **Authenticated passthrough:** `provider.request {method, path, body}` to the provider's fixed API origin, with the `Authorization` header injected by outboundd. Fixed origin only; `CONNECT` and redirects are refused.
  - The provider's own MCP server, where one exists, called with the tenant's token, is preferred over writing a new tool pack.
- **Trust.** Connections for providers that carry user-written content (email, issue trackers, chat) are marked untrusted for taint (ADR-20261027090016 §4).

### 5. Providers in the first release

GitHub, GitLab, Slack, Google (Drive, Gmail read-only, Calendar), Microsoft 365 (OneDrive, Outlook read-only), Notion, Linear, Jira and HubSpot. Others follow on demand, through passthrough, before getting a tool pack.

### 6. Security

- **Where tokens live.** Tokens are never in a VM, a response body, logs, metrics or traces. Webhooks and API reads return metadata only.
- **Tenant isolation.** A run can use only its own tenant's connections. The tenant claim comes from vmmd's assertion (ADR-20261027090016 §2), never from the guest.
- **Least scope.** The connect URL fixes the scopes. The policy can only narrow them, never widen them.
- **Audit.** Every use is a capability audit record (ADR-20261027090016 §6), with the provider, tool or path, and the decision.
- **Provider terms.** Sellers are responsible for their OAuth client's compliance with each provider's terms and verification. Gregale documents this.

### 7. Pricing and limits

Connections are a software feature and are free. Limits exist to bound abuse, not to charge.

| Name | Hobby / Pro / Scale |
|---|---|
| `ConnectionsPerAccount` | 100 / 1,000 / 10,000 |
| `OAuthClientsPerAccount` | 5 / 25 / 100 |
| `ConnectionRequestsPerTenantPerMinute` | 60 / 300 / 1,200 |

## Metrics (§12 additions)

- `connections_active{provider}`
- `connection_refresh_total{provider,outcome}`
- `connection_requests_total{provider,decision}`
- `connection_start_total{outcome}`

## Rollout

All steps stay on local branches, behind the internal `agents` capability.

1. This ADR, after ADR-20261027090016.
2. Tables, sealing, and the apid intent routes.
3. The connect flow and callback, starting with GitHub and Slack.
4. outboundd refresh, passthrough, and the first tool packs.
5. Webhooks and the embeddable component.
6. The remaining first-release providers.

## Open questions

1. Gregale-owned OAuth clients for long-tail providers, and who carries their verification.
2. Whether connections may be shared across tenants of one seller (an org-wide Slack bot, for example) or stay strictly per tenant (proposed).
3. Token-encryption keys per account instead of the fleet recipient.

## Amendment 1 · The first version (2026-12-22, proposed)

### Owner decisions (2026-12-22)

1. The first version covers both a seller's own MCP servers and per-customer sign-in, released together.
2. A run reaches a provider through **the provider's own MCP server**. Tool packs and the authenticated passthrough of §4 are deferred.
3. A connection tool that can write **waits for approval** unless the agent version allows it. A tool counts as writing until the seller marks it read-only.
4. The first providers are GitHub, Slack, Google Drive and Gmail, Linear and Notion. This replaces the list in §5.

### What exists, and why this is separate

| | Holds | Used by |
|---|---|---|
| Read-only MCP connections (ADR-20261215193000) | An outbound integration's sealed key | Stateless agents, through Runs |
| Tool OAuth connections (ADR-20261113220000, ADR-20261113230000, ADR-20261215203446) | One OAuth grant of the account owner, bound to one app, held by apid | Stateless agents; the owner approves every call |
| Tenant connections (this ADR) | One OAuth grant per platform tenant, held by outboundd | Hosted agent runs, through the capability gateway |

Neither existing kind records a tenant. The second supports only public clients in its guided flow, binds one app and is immutable by design. Tenant connections therefore get their own tables. They keep that ADR's exchange rules: a lease before every exchange, and no replay of a refresh whose outcome is unknown.

`/v1/agent-connections` already means the agents connected to an account, so the API is `/v1/tenant-connections` and `/v1/oauth-clients`.

### Naming connections in a policy

`capability_policy.data`, reserved until now, takes `connections`:

```json
{"data": {"connections": [
  {"name": "github", "provider": "github",
   "tools": [{"name": "get_issue", "read_only": true},
             {"name": "create_issue"},
             {"name": "add_issue_comment", "mode": "allow"}]},
  {"name": "billing", "integration": "<outbound integration ID>", "path": "/mcp",
   "trusted": true, "tools": [{"name": "lookup_invoice", "read_only": true}]}
]}}
```

- A connection names either a `provider`, which uses the connection of the run's own tenant, or an `integration`, the seller's own MCP server with the credential sealed under ADR-253.
- Only listed tools are offered. The run sees each as `<connection>__<tool>`, at most 64 characters, which is what harnesses, approvals and decisions accept.
- **Modes.** A `read_only` tool defaults to `allow`, any other tool to `approve`. An explicit `mode` wins. The server's own `readOnlyHint` never changes a mode: it is the server's claim, not the seller's.
- **Taint.** A tool not marked `read_only` acts, so a tainted run's call to it follows `taint_mode` even when its mode is `allow`. Every result taints the run, unless the seller marked the connection `trusted`. Only an `integration` can be trusted: provider data is written by others. This answers open question 1 of ADR-20261027090016.
- Calls count against `tool_calls` and are recorded like any gateway tool.
- A run without a tenant, or whose tenant has no active connection, is not offered that provider's tools. A call made anyway says the customer has to connect.

### Calling the server

- outboundd is the MCP client. It speaks revision 2026-07-28 and the 2025 revisions, over JSON and event streams. It connects per call and refuses sampling, elicitation and redirects.
- Providers are presets in code: MCP URL, authorization, token and revocation endpoints, and client authentication. A seller cannot point a provider's token at another host. An integration keeps its registered origin and the public-destination guard.
- A server of the seller's receives `Gregale-Tenant` and `Gregale-Run`, set by outboundd from the run's lease, so it knows which customer a call is for. A run cannot set them.
- Results are cut at `TenantConnectionResultMaxBytes`. Exact echoes of the credential are removed.
- Each call, and each read of a server's tool list, takes one admission from an integration, so its rate, concurrency and daily limits apply. A provider's call has no integration: the run's tool-call budget bounds it.
- **A lost reply is not retried.** The run is told the call may have happened. The one retry is after a 401, which the server answers before acting: refresh once, then call again.

### Sign-in

1. `POST /v1/tenant-connections` with tenant, provider, scopes and `return_url` returns a single-use URL, valid for 10 minutes. `return_url` must match an origin registered on the OAuth client.
2. The URL opens a Gregale page that names the seller, the provider and the access asked for. It sets a `__Host-` cookie bound to this attempt, then sends the browser to the provider. The page is there so that a link forwarded to someone else does not silently connect that person's account.
3. The callback is one fixed path on the API origin. It requires the state, the cookie and PKCE. apid seals the code and hands it over; it never exchanges it.
4. outboundd takes the lease, exchanges the code, checks the granted scopes, and seals the tokens. The connection becomes `active` and the browser returns to `return_url`.

This replaces the separate callback domain of §2. The callback serves no customer content, and a `__Host-` cookie cannot be set by another host.

**States:** `pending`, `active`, `refreshing`, `reconnect_required`, `revoked`. An exchange that fails, a refresh the provider answers with `invalid_grant`, and either with an unknown outcome end in `reconnect_required`, with a webhook to the seller. A refresh refused for another reason, such as a wrong client secret, keeps the grant and is tried again. Suspending a tenant stops use at once. Deleting one revokes.

### What each provider requires

Read from the providers' documentation on 2026-12-22. No provider has been tested yet.

| Provider | MCP server | OAuth client | Limits on the seller |
|---|---|---|---|
| GitHub | `api.githubcopilot.com/mcp/`; `/readonly` variants | The seller's GitHub App or OAuth App, with a secret; no dynamic registration | A customer's organization may have to approve the app |
| Slack | `mcp.slack.com/mcp` | The seller's Slack app, with a secret | **Only Marketplace apps and internal apps may connect; unlisted apps cannot** |
| Google | `drivemcp.googleapis.com/mcp/v1`, `gmailmcp.googleapis.com/mcp/v1` | The seller's Google client, with a secret | The seller configures the consent screen; confirm the verification needed for Gmail and Drive scopes |
| Linear | `mcp.linear.app/mcp`; `/readonly` variant | An existing Linear OAuth app's token is accepted | None found |
| Notion | `mcp.notion.com/mcp` | Registered with Notion's MCP issuer, dynamically or by a metadata document | None found |

For Slack, a seller with many customers needs a Marketplace listing, or each customer creates an internal app and its client is stored for that tenant. `oauth_clients` therefore has an optional tenant.

### Limits

Those of §7, and:

| Name | Value |
|---|---|
| `AgentPolicyConnectionsMax` | 8 per version |
| `AgentPolicyConnectionToolsMax` | 32 per connection |
| `TenantConnectionStartTTLSec` | 600 |
| `TenantConnectionExchangeTimeoutSec` | 20 |
| `TenantConnectionRefreshAheadSec` | 1800, how early a grant is renewed |
| `TenantConnectionRefreshWaitSec` | 300 between refused refreshes |
| `TenantConnectionRenewWaitSec` | 25, how long a refused run waits for a renewed grant |
| `TenantConnectionRenewQuietSec` | 60, the age below which a refused grant is not renewed |
| `TenantConnectionRevocationKeepSec` | 86400, how long revoking at the provider is tried |
| `TenantConnectionPageMissesPerMinute` | 60 links per address that match no sign-in, and as many provider answers |
| `TenantConnectionReturnWaitSec` | 8, how long the browser waits for the exchange |
| `TenantConnectionCallTimeoutSec` | 60, connecting included |
| `TenantConnectionListTimeoutSec` | 10 for reading the servers' tool lists |
| `TenantConnectionCatalogTTLSec` | 60 for reusing a server's tool list |
| `TenantConnectionResponseMaxBytes` | 8 MiB read from a server in one session |
| `TenantConnectionResultMaxBytes` | 1 MiB of text given to the run |

### Slices

The release is one; the pull requests are not. Everything stays behind the internal `agents` capability and `FAAS_OUTBOUND_AGENT_CONNECTIONS`, off by default. `faas_agent_connections` in `group_vars/control_plane/agent_runs.yml` sets it on outboundd and apid together.

1. **Own MCP servers** (built 2026-12-22, switched off). The policy, the MCP client, modes, taint and approvals, using an integration's sealed credential.
2. **OAuth clients and sign-in** (built 2026-12-22, switched off; not yet tried against Linear). Tables, sealing, the connect page and callback, the exchange in outboundd. Linear first, as the least restricted.
3. **Lifecycle** (built 2026-12-22, switched off). Refresh, revocation, tenant suspension and offboarding, the CLI, and account webhooks. The events are `tenant_connection.connected` and `tenant_connection.reconnect_required`; they replace the `connection.created` and `connection.expired` named above.
4. **Providers** (built 2026-12-23, switched off). Runs use their tenant's grant, with one renewal after a 401. Presets for GitHub, Slack, Google Drive, Gmail and Notion join Linear. **The live check of each is still to come**; a preset that has not passed one is removed before the switch is turned on.
5. **Release evidence.** The journey `TestAgentConnections` is written and has not run yet. It uses a fixture MCP server and stops at the connect page: a preset cannot point at a fixture provider, so the live checks of slice 4 cover sign-in. Metal acceptance of own MCP servers passed 2026-12-30 (`TestMetalAgentRunConnections`): a run in a microVM read through the seller's server, an acting tool waited for approval, and a refused credential was reported. It found that a Postgres admission did not say when its lease ends, so no call to a seller's server was ever sent; fixed with the test.

### Limitations

- A tool is known by its name. If a server changes what a tool does, its mode stays. Approvals show the actual arguments.
- Approval controls what is sent, not what the provider then does with it.
- An allowed read-only tool can still carry data out in its arguments.
- A server's tool descriptions and schemas reach the model before any call and do not taint the run. A server the seller did not mark `trusted` could put instructions there; tools that act still wait for approval by default.
- GitHub grants an OAuth App every scope the customer approved for it before, so a connection can hold more than it asked for. The policy still limits which tools are offered.
- One browser holds one sign-in at a time. Starting a second ends the first, which then has to be started again.

### Security review (2026-12-23)

After the slices merged, before any release. Links, state, cookie, tenant isolation, sealing, revocation during an exchange and credential echoes held up. Changed:

- **An approval says when it does not show everything.** The summary is cut at 2,048 bytes, so a misled agent could put the harmful part past the cut. `arguments_incomplete` is set on the approval and its webhook, and the CLI warns. The CLI also prints a pending call's arguments in full below its table, which cuts them at 60 characters.
- **The three browser pages are limited per address.** Only a well-formed link or answer that matches no sign-in counts; anything else is refused without a database read. The provider's answers have their own limit, so reloaded or hostile links cannot stop a customer who is coming back.
- **The customer's name is cleaned on the connect page.** Tenant names may hold characters that hide or reorder text.
- **gatewayd-internal no longer adds its Content-Security-Policy beside apid's.** Browsers enforce both, and the edge's forbids a form that leads to a provider. Production's public edge reaches apid directly and was not affected.
- **Turning the switch off no longer stops connections from ending.** outboundd keeps revoking at the providers and deleting expired tokens, and `GET` and `DELETE /v1/tenant-connections` keep working. New sign-ins, renewals and use in runs stop.

### Open questions

1. Whether a seller with many customers will list a Slack app, or have each customer create one. This decides how much work Slack is in slice 4.
2. Whether one connection may serve several tenants (§ Open questions 2). This version keeps connections strictly per tenant.
