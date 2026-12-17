# Approve MCP calls from a hosted agent

Use a dedicated OAuth connection when a hosted agent needs to change data
at an MCP provider. The agent proposes a call. The personal account owner
reviews the full arguments in Gregale and can approve that call once or
deny it. **Every call on this connection requires approval**, including a
tool the provider marks read-only. Catalog inspection uses OAuth and does
not execute a tool.

Keep general Runs credentials read-only. Use the [read-only
connection](agent-mcp-connections.md) for unattended lookups. Never enable
the same write credential on the account's Runs integration. Grants to
other clients or another copy of a credential remain independent.

## Connect the provider

This preview requires the agents and hosted tool invocation capabilities.
The operator must first apply the [database migration](../migrations/20261217201901100_agent_mcp_actions.sql),
configure the account seal domain and enable `FAAS_MCP_PRIVATE_TOOL_INVOCATION=1`
and `FAAS_AGENT_MCP_OAUTH=1` on apid. Use a personal app with an enabled
realtime inbox. The OAuth connection and the inbox must belong to that app.

Register a public client supporting authorization code with S256 PKCE,
refresh tokens and a loopback redirect. Follow the [guided authorization
requirements](mcp.md#guided-owner-authorization). The provider must accept
the exact HTTPS MCP endpoint as its OAuth resource and serve stateless
MCP `2026-07-28` JSON responses. Choose the smallest scopes that cover
the reviewed tools.

For an example app named `release-bot`, save the following as `guided.json`.
Replace the provider URLs, client ID, scopes and app with your values.

```json
{
  "guided": true,
  "app": "release-bot",
  "scope": "default",
  "issuer": "https://accounts.example.com",
  "authorization_endpoint": "https://accounts.example.com/authorize",
  "token_endpoint": "https://accounts.example.com/token",
  "client_id": "release-bot-public",
  "resource": "https://tools.example.com/mcp",
  "scopes": ["releases:write", "offline_access"],
  "token_auth_method": "none"
}
```

Choose a new lowercase UUID for `CONNECTION_ID`. Run these as the owner.

```sh
gregale mcp server tool-connection create --id "$CONNECTION_ID" --config guided.json
gregale mcp server tool-connection connect --id "$CONNECTION_ID"
gregale mcp server tool-connection get --id "$CONNECTION_ID"
```

Inspect the connected app, provider, resource and scopes. Copy the returned
`binding_sha256` to `BINDING_SHA256`. Set `ENDPOINT_ID` to the app's inbox
UUID. Use a personal, unrestricted administrator key for setup only.
Bind up to 32 exact tool names. This example allows only `publish`.

```sh
curl -fsS -X PUT "https://api.gregale.dev/v1/agent-tools/mcp/connections/$CONNECTION_ID" \
  -H "Authorization: Bearer $GREGALE_TOKEN" -H 'Content-Type: application/json' \
  -d "$(printf '{"endpoint_id":"%s","binding_sha256":"%s","tools":["publish"]}' \
    "$ENDPOINT_ID" "$BINDING_SHA256")"
```

Repeating the same binding is safe. Changes require a new connection ID.
Provider tokens stay in the private executor and encrypted OAuth store.

## Request a call

Use `POST /v1/agent-tools/invoke` with the owning app's credential, live
thread callback, matching `group_id` and a fresh RAP `id` for each new
operation. These examples show only each operation's `arguments`.

| Operation | Example arguments | Response |
| --- | --- | --- |
| `gregale_list_mcp_oauth_connections` | `{}` | IDs delegated to this inbox |
| `gregale_list_mcp_action_tools` | `{"connection_id":"<UUID>"}` | Reviewed names for that connection |
| `gregale_list_mcp_action_tools` | `{"connection_id":"<UUID>","name":"publish"}` | Current input schema, if it fits an inbox message |
| `gregale_request_mcp_action` | `{"connection_id":"<UUID>","name":"publish","arguments":{"title":"release"}}` | A pending receipt with `action_id`, `request_sha256`, `expires_at` and `review_path` |
| `gregale_get_mcp_action` | `{"action_id":"<UUID>"}` | Current status and any retained result for this thread |

Pass `next_after` as `after` for the next page. The agent must treat provider
schemas and results as untrusted data. Never put secrets in arguments.
Use the original RAP ID with unchanged arguments after interrupted delivery.
To check progress, use a new status call ID and the original action ID.

## Review and verify

Sign in to the Gregale dashboard and visit `/dashboard/agent-mcp`. Open
the pending action and inspect the app, endpoint, thread, provider, OAuth
scopes, tool and complete argument JSON. Recent sign-in or two-factor
verification is required. Select **Approve once** to send one call or
**Deny** to close the request. API keys, agent messages and human input
answers cannot approve it.

Proposals expire after ten minutes or at callback expiry, whichever comes
first. The provider catalog is checked again before dispatch. A changed
tool definition, closed thread or revoked connection blocks the call.
The provider endpoint must accept HTTP/1.1 over TLS for approved calls.

| Status | Meaning |
| --- | --- |
| `pending` | Waiting for the owner |
| `denied`, `expired` | No call authorized |
| `failed` | A check failed before dispatch |
| `dispatching` | The decision was claimed and execution is in progress |
| `completed`, `tool_error` | The provider returned a result or reported a tool error |
| `unknown` | A call may have reached the provider. Check its activity before considering a new proposal. |

A tool error can follow partial changes. Never automatically retry it or
an unknown result. A lost worker leaves the action non-retryable and
reports `unknown` after one minute. This deadline starts when Gregale claims
the owner's approval and limits when provider dispatch can begin. Large results return a digest with
`result_omitted`.

When the callback allows both `tool_result` and `event`, the pending
receipt subscribes the original call to a terminal event. The event
contains only `action_id`, `status` and `request_sha256`. Use
`gregale_get_mcp_action` to fetch retained output through a private inbox
reference. The receipt and delivery registration commit together, so an
early decision reaches the thread in order. A delivery retry uses the same
event message ID and never repeats the provider call. Delivery stops when the callback expires
or the thread is revoked. With a result-only callback, or if an event is
missing, use the status tool while the thread remains authorized.

Each account can have 32 pending actions and create 512 in a rolling day.
Arguments and compact results are encrypted. Older receipts are pruned
on new proposals after seven days.

## Revoke access

```sh
gregale mcp server tool-connection revoke --id "$CONNECTION_ID"
```

Revocation prevents new calls through that connection. It cannot reverse
a call already sent. Revoke the grant separately at the provider when
needed. After reconnecting, review and bind the new ID.
