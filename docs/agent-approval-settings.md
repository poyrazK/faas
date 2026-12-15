# Choose which agent requests need your approval

By default an agent key, and an agent you connect to Gregale's hosted MCP
server, asks a person only before it changes billing. Everything else it does
without waiting. Approvals are opt-in: you can require more categories for
every agent of your account, or for one agent.

## Approval categories

| Category | Covers |
|---|---|
| `delete` | Deleting something |
| `production` | Deploying or rolling back a production app, and changing a production app's variables, secrets, secret references or settings |
| `credentials` | Creating or rotating credentials |
| `billing` | Billing changes |
| `undo` | Undoing an agent's changes (an undo also asks when `production` or `delete` is chosen) |

Previews are not gated.

## What counts as production

- Project deploys count as production on every environment, because an
  environment does not say whether it serves production.
- A production app's variables, secrets and settings count as production
  because the app runs with them at its next wake. The same writes in a stage
  do not ask.
- Project environment configuration, shared secrets and workload policies ask
  on every environment.
- A change the categories don't name otherwise asks as `production`: for
  example renaming or parking a production app, adding a domain, webhook or
  log drain, or changing account and network settings.

Building inside your account never asks: creating apps, buckets, jobs, crons
and alerts, uploading, sending queue and realtime traffic, and plans,
previews and checks.

## Require approval before deletes and production changes

```sh
gregale mcp approval get                          # what applies now
gregale mcp approval set delete,production,credentials,billing
gregale mcp connection approval set CONNECTION_ID all       # one agent
gregale mcp connection approval set CONNECTION_ID --reset         # back to the default
gregale mcp approval set --reset                   # billing only again
```

The account default covers every agent that did not choose its own,
including agents connected before you set it. Only a person signed in with
two-factor authentication can change these settings; an agent can't change
its own.

You can also choose the categories when you create a key:

```sh
gregale key create ci-agent --scopes agent,deploy:write --approvals delete,billing
```

`--approvals` takes `delete`, `production`, `credentials`, `billing`, `undo`,
`all` or `none`. Without it, the key follows your account's default.

## Organization floor

An organization can require categories for every agent acting in it:

```sh
gregale org agent policy set --org acme --agents allow --approvals delete,production
```

That floor applies whatever an account or agent chose.

## Budgets still ask

An agent past its monthly budget still asks before each change that adds
always-on capacity, whatever its categories. See
[Limit how much an AI coding agent can spend](agent-budget.md).

## Agents connected with deploy access

An agent you connect through the hosted MCP server with **Deploy and manage
apps** works differently. Approving its sign-in on the Connect screen is your
approval of its deploys, promotions, checked rollbacks, restarts,
configuration changes, domain and cron removal, and undo of its own changes.
Those requests go through without a review link, and each is recorded in your
audit log as `agent_approval.connect_grant`. Its other risky requests still
ask, and so does anything your organization requires approval for. See
[MCP: deploy access on the Connect screen](mcp.md#deploy-access-on-the-connect-screen-is-your-approval).

## Related

- [Approve or deny an agent's request](agent-approval-requests.md)
- [Give a coding agent its own API key](agent-api-key.md)
- [Use Gregale from coding agents](agents.md)
