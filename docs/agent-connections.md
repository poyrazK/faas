# Connect your customers' accounts to an agent

Your agent can work in a customer's own GitHub, Slack, Google Drive, Gmail,
Linear or Notion. The customer signs in once. Gregale keeps the access,
renews it, and uses it only for runs you start for that customer. The token
never enters the run's microVM, your backend or the model.

A run can also call your own MCP server, with a credential you stored.

You need an agent, and a [platform tenant](platform-tenants.md) for each
customer. A run uses a customer's connection only when you start it with that
customer's `tenant`.

## 1. Register your OAuth client

Customers see your product's name at the provider, so you use your own OAuth
app there. Read the redirect URI first:

```sh
gregale agent oauth client list
```

Create the app at the provider with exactly that redirect URI, then register
it. The secret is read from a variable, sealed, and never shown again.

```sh
gregale agent oauth client create --provider linear --name "Example App" \
  --client-id "$LINEAR_CLIENT_ID" --secret-env LINEAR_CLIENT_SECRET \
  --return-origin https://app.example.com
```

`--name` is what customers read when they connect. `--return-origin` is your
site; a customer can only be sent back to an origin you list.

| Provider | ID | What to create | Know before you start |
|---|---|---|---|
| Linear | `linear` | OAuth application | Every connection must ask for `read` |
| GitHub | `github` | GitHub App or OAuth App, with a secret | A customer's organization may have to approve the app |
| Slack | `slack` | Slack app, with a secret | Slack accepts only Marketplace apps and a workspace's own internal apps |
| Google Drive | `google_drive` | Google OAuth client, with a secret | Google may have to verify your app for these scopes |
| Gmail | `gmail` | Google OAuth client, with a secret | As for Google Drive; register the client under both IDs to use both |
| Notion | `notion` | Client registered with Notion's MCP server | The customer picks one workspace |

**GitHub.** With a GitHub App, set the permissions on the app and ask for the
single scope `app_permissions`. With an OAuth App, ask for scopes such as
`repo`. If a customer approved your OAuth App for more before, GitHub can
grant that again.

**Slack without a Marketplace listing.** Each customer creates an internal app
in their workspace. Register it for that customer only, with
`--tenant "$TENANT_ID"`. A client with a tenant is used before one without.

## 2. Send the customer to sign in

When the customer clicks "Connect" on your site, make a link on your backend
and redirect their browser to it:

```sh
curl -fsS -X POST https://api.gregale.dev/v1/tenant-connections \
  -H "Authorization: Bearer $GREGALE_TOKEN" -H 'Content-Type: application/json' \
  -d '{"tenant":"'"$TENANT_ID"'","provider":"linear","scopes":["read","write"],
       "return_url":"https://app.example.com/connected"}'
```

The answer has the `url` and the connection's `id`. The link works once and
for 10 minutes.

**Whoever opens the link connects their account as this customer.** Redirect
the signed-in customer to it. Do not email it or show it to anyone else.

The customer sees who is asking and for what, continues to the provider, and
comes back to your `return_url` with `connection_id` and `connection_state`
added. Anyone can type that address, so confirm the state on your backend:

```sh
gregale agent connection get "$CONNECTION_ID"
```

Ask for the least access that does the job. The customer's page lists each
scope in plain words.

## 3. Let the agent use it

Name the provider and each tool in the agent version's `capability_policy`:

```json
"capability_policy": {
  "data": {"connections": [
    {"name": "linear", "provider": "linear", "tools": [
      {"name": "get_issue", "read_only": true},
      {"name": "save_comment"}
    ]}
  ]}
}
```

Use the tool names in the provider's MCP documentation. The run sees each as
`<connection>__<tool>`, here `linear__get_issue`. Tools you do not list are
not offered.

- A tool marked `read_only` runs freely. **Mark it only if it changes
  nothing:** Gregale does not check, and does not trust what the server says.
- Any other tool [waits for your approval](agent-run-tools.md#approve-a-call).
  Add `"mode": "allow"` to let it run without asking.
- What a provider returns was written by other people. After reading it, the
  run's tools that act wait for approval even in `allow` mode. See
  [After a run reads outside content](agent-run-tools.md#after-a-run-reads-outside-content).

If the customer has not connected, the run is not offered the tools.

### Your own MCP server

Create an [outbound integration](outbound-integrations.md) that allows `POST`
to your server's path, store its credential, and name it in place of a
provider:

```json
{"name": "billing", "integration": "INTEGRATION_ID", "path": "/mcp",
 "trusted": true, "tools": [{"name": "lookup_invoice", "read_only": true}]}
```

Your server receives the `Gregale-Tenant` and `Gregale-Run` headers, which a
run cannot set. Use the tenant to decide whose data to return. Set `trusted`
only when nobody outside your company can write what the server returns.

## 4. Handle reconnects

Access ends when a customer removes your app, changes their password at some
providers, or stays away too long. Subscribe to both events:

```sh
gregale webhook account add --target-url https://app.example.com/gregale \
  --event tenant_connection.connected \
  --event tenant_connection.reconnect_required
```

Each carries `connection_id`, `tenant`, `provider`, `scopes`, `state` and,
when the customer has to connect again, a `reason`. On
`tenant_connection.reconnect_required`, show the customer a "Reconnect"
button that makes a new link as in step 2. The new connection replaces the
old one once the customer finishes.

| `state` | Meaning |
|---|---|
| `pending` | The customer has not finished signing in |
| `active` | Runs can use it |
| `refreshing` | Gregale is renewing it; runs wait a few seconds |
| `reconnect_required` | The customer has to connect again |
| `revoked` | It was ended or replaced |

| `reason` | What happened |
|---|---|
| `access_denied` | The customer declined |
| `scopes_not_granted` | The provider gave less access than you asked for |
| `provider_rejected`, `provider_error` | The provider refused the sign-in. Check the client ID, secret and redirect URI |
| `provider_unreachable` | The provider did not answer |
| `exchange_uncertain`, `refresh_uncertain` | The provider's answer was lost, so the access cannot be trusted |
| `grant_ended` | The provider ended the access |
| `internal_error` | Gregale failed; connecting again is safe |
| `expired` | The access ran out and could not be renewed |

## End a connection

```sh
gregale agent connection revoke "$CONNECTION_ID"
```

Gregale deletes the tokens at once and tells the provider for up to a day.
Google ends Drive and Gmail access for the same client together. Suspending a
tenant stops use at once, and deleting one revokes its connections. Customers
can also remove access in the provider's own settings.

## Limits

| Limit | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| Connections (`ConnectionsPerAccount`) | 0 | 100 | 1,000 | 10,000 |
| OAuth clients (`OAuthClientsPerAccount`) | 0 | 5 | 25 | 100 |

A version names at most 8 connections with 32 tools each. One call takes at
most 60 seconds and returns at most 1 MiB of text. A call whose answer is
lost is not repeated, because it may have happened; the run is told so.
