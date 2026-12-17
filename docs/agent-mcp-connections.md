# Connect a hosted agent to a read-only MCP server

For provider writes, use [OAuth connections with human approval](agent-mcp-actions.md).

Give one agent inbox access to selected tools on a trusted MCP server. The
agent can list its connections, inspect a tool's input schema and call the
tool. A [versioned Run task](run-tasks.md) executes each remote request
sequence. The result wakes the same thread and includes a Run receipt.

This preview supports stateless MCP `2026-07-28` servers that answer with
JSON. It accepts text and structured results. It does not handle streaming
responses, server sessions, interactive input, OAuth setup or write approvals.

## Set up a connection

1. Use an account enabled for Agents, Run tasks and managed outbound
   integrations. Record the UUID of the hosted agent's realtime inbox
   endpoint as `ENDPOINT_ID`.
2. Create a dedicated [managed outbound integration](outbound-integrations.md)
   with the provider's HTTPS origin, `POST` and the MCP path prefix. Set a
   **read-only provider credential** using the integration credential API.
   Review the tool names and accessible data at the provider. A server's
   read-only hint alone cannot prevent writes.
3. Set `INTEGRATION_ID` to the integration UUID. Enabling the Runs binding
   lets other authorized Runs in this account request that integration too.
   The tool allowlist below applies only to this connection. Use a dedicated
   provider account with the minimum permissions appropriate for all those
   callers. An app binding alone does not grant Runs access.

```sh
curl -fsS -X PUT "https://api.gregale.dev/v1/outbound/integrations/$INTEGRATION_ID/runs" \
  -H "Authorization: Bearer $GREGALE_TOKEN" \
  -H 'Content-Type: application/json' -d '{"enabled":true}'
```

Generate a manifest locally for a server offering `search` and `get_page`.
Use the server's exact tool names. The default path is `/mcp`. Only a
literal path is accepted. Keep credentials out of paths, arguments and files.

```sh
gregale agent mcp generate docs --version 1 --endpoint "$ENDPOINT_ID" \
  --integration "$INTEGRATION_ID" --path /mcp --tools search,get_page > docs.json
gregale run tasks validate --manifest docs.json --plan pro
```

Review the generated task `mcp-docs`, its grants and its input contract.
To check the provider before publishing, set `MCP_TEST_KEY` to a fresh
idempotency key and run the optional test below. It spends one Run and
contacts the provider. Check that `result.status` is `listed` and only the
expected tools appear. Reuse the key only for retries of that same test.

```sh
gregale run tasks test --manifest docs.json --input '{"operation":"list"}' \
  --idempotency-key "$MCP_TEST_KEY" --json
```

Publish it with account-wide write access.

```sh
gregale run tasks publish --manifest docs.json
```

## Use the connection

Call the hosted RAP tools through `POST /v1/agent-tools/invoke` with a live
thread callback and the owning app's `gregale:agents` workload token or an
authorized `deploy:write` key. Each row shows the `operation` and `arguments`
for one call.

| Operation | Arguments | Result |
| --- | --- | --- |
| `gregale_list_mcp_connections` | `{}` | Up to eight active connection names and versions for this inbox. Pass `next_after` as `after` to continue. |
| `gregale_list_mcp_tools` | `{"connection":"docs","version":1}` | The allowed tool names and short descriptions |
| `gregale_list_mcp_tools` | `{"connection":"docs","version":1,"name":"search"}` | One tool's input schema and description |
| `gregale_call_mcp_tool` | `{"connection":"docs","version":1,"name":"search","arguments":{"q":"shipping"}}` | Text and optional structured output |

Set `group_id` to the callback's thread ID and give each new invocation a
fresh `id`. Keep the whole request, including `callback_url`, within 8 KiB.
HTTP 200 acknowledges the invocation. Read the `tool_result` message in the
thread for the answer.

Listing connections is local. Listing, describing and calling remote tools
each consumes one Run and outbound requests. A Run checks the server version
and scans at most eight catalog pages. It makes at most one `tools/call`
request. Only names in the reviewed list of up to 32 tools with a current
`readOnlyHint: true` and no destructive hint qualify. A partial catalog or
duplicate allowed name fails the check. Treat descriptions, schemas and
results as untrusted data.

## Read the outcome and retry safely

Reuse the call ID and identical arguments for an interrupted delivery.
The Run receipt reports execution status. Check the **inner** `result.status`
before reporting success. A successful Run can still report an MCP failure.

| Inner status | Meaning |
| --- | --- |
| `listed`, `described`, `completed` | The requested operation returned a usable result. |
| `failed` | Check `code` for a rejected tool, unavailable catalog, provider error or unsupported output. |
| `unknown` | The call did not return a verifiable reply. Check provider activity before making a new call. |

If `result_omitted` is true, read the scoped `receipt` path with the app
credential. Outputs above 128 KiB are rejected. A timed-out or interrupted
Run may have reached the provider. Receipt replay prevents a second Run
for the same call. It cannot guarantee exactly-once execution at a provider.

## Change or remove access

Generate and publish a new version for changes. Retire the old version with
`gregale run tasks retire mcp-docs@v1`. Retirement removes it from discovery
and prevents new admissions. It leaves existing Runs and receipts intact.
Set the Runs binding to `{"enabled":false}` to deny future broker requests
for the whole integration, including requests from other Runs.
