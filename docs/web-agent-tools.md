# Connect your agent to your tools

Let your website's agent use your booking system, shop or other service. You
name an MCP server or an OpenAPI file and pick what the agent may do. You write
no code, and visitors get it within seconds.

## See what a service can do

```bash
gregale agent tools inspect --mcp https://mcp.example.com/mcp
gregale agent tools inspect --openapi ./openapi.yaml
```

This lists the actions and says which of them change something. It calls none of
them. Run it in the agent's directory, or name the agent with `--app`.

`--openapi` takes a file or its `https://` address, in OpenAPI 3.0 or 3.1. If
the file does not say where the API is, add `--server https://api.example.com`.

## Connect it

```bash
gregale agent tools connect calendar \
  --mcp https://mcp.example.com/mcp \
  --allow free_slots --allow book
```

If the service needs a key, the command asks for it without showing it. In a
script, use `--key-env NAME`, `--key-stdin` or `--key-file PATH`. The key goes to
Gregale's gateway, which adds it to the agent's calls and lets only the calls you
picked through. The agent never has it.

`--allow-reads` allows everything that the service says changes nothing.

Running the command again with the same name replaces what was connected.

## What visitors see

Before an action that may change something, the chat shows the visitor what will
be sent, and waits for **Allow**. An action counts as a read if the MCP server
says so, or if it is a GET request.

| Flag | What it does |
|---|---|
| `--read-only ACTION` | Does not ask, because the action changes nothing although the service does not say so |
| `--ask ACTION` | Asks before a read too |
| `--signed-in ACTION` | Offers the action only to visitors your site signed in |

Slack, Discord and MCP have no button to approve with, so actions that ask are
not offered there.

## Keep each visitor to their own data

An agent that can look up orders must not show one visitor the orders of
another. Set the customer from the signed-in user:

```bash
gregale agent tools connect shop \
  --openapi ./openapi.yaml --allow-reads \
  --user-field customer_id=user.id
```

The agent neither sees nor chooses `customer_id`. An action with such a field is
offered to signed-in visitors only. Use `user.claims.NAME` for another value of
the sign-in, and `body.NAME` for a field in the request's body. The README in
your agent's directory explains how your site says who is signed in.

Check on your side too that the key you give the agent can do no more than the
agent should.

## See and remove

```bash
gregale agent tools list
gregale agent tools disconnect shop
```

`disconnect` also deletes the key that was stored for the service.

## Limits

- 5 services for an agent, and 20 actions from each.
- A service must have a public `https://` address.
- The key must go into the `Authorization` header. APIs that want it in another
  header or in the address cannot be connected.
- Uploads, and MCP servers that only speak the old SSE transport, do not work.
- An action's description and inputs stay as they were when you connected it.
  Connect again when the service changes.

For anything else, write a function in `tools.js`.

## If the agent does not use it

An agent from before this feature needs one update:

```bash
gregale agent update
gregale deploy --rollout immediate
```

If Gregale deployed the agent itself, run `gregale agent update --app NAME`.

## Over the API

| Call | What it does |
|---|---|
| `POST /v1/apps/{app}/web-agent/services/inspect` | Lists what a service can do. Send `mcp`, `openapi_url` or `openapi`, and `authorization` if it needs a key |
| `PUT /v1/apps/{app}/web-agent/services/{name}` | Connects it. Send the same fields and `actions`, a list of `{"name": ...}` with `read_only`, `ask`, `signed_in` or `fill` |
| `DELETE /v1/apps/{app}/web-agent/services/{name}` | Disconnects it and deletes its key |

For an OpenAPI service you can send `integration_id` instead of `authorization`,
to use an [outbound integration](outbound-integrations.md) you have.
