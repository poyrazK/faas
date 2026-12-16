# Give a coding agent its own API key

An agent that runs the `gregale` CLI, or runs Gregale's MCP server on your
machine, needs a credential. Create a dedicated agent key for it instead of
sharing your own login.

```sh
gregale key create coding-agent --agent
```

## Why the agent flag matters

`--agent` makes an agent key: it carries the `agent` scope plus `apps:read`
and `deploy:write`. Only a key with the `agent` scope:

- asks a person before risky requests (see
  [Choose which agent requests need your approval](agent-approval-settings.md));
- counts the always-on cost it adds against an agent budget (see
  [Limit how much an AI coding agent can spend](agent-budget.md)).

A key without the `agent` scope gets neither, so don't give one to a coding
agent. When the CLI runs inside Claude Code, Codex, Cursor or Gemini CLI,
`key create` warns if the key it creates lacks the `agent` scope.

## What the default scopes allow

- `apps:read` lets the agent inspect apps, deployments, logs and metrics.
- `deploy:write` lets it create apps, deploy, roll back, and add custom
  domains and crons. It can also change app settings, including turning off an
  app's request authentication, and delete apps. Deleting is a soft delete
  that `gregale app restore` reverses within the grace period.

To put deletes and production changes in front of a person, add
`--approvals delete,production` when you create the key.

## Giving the agent more access

List the scopes you want with `--scopes`; `--agent` adds the `agent` scope to
them.

| Add | When the agent should |
|---|---|
| `env:write` | Set non-secret variables through the MCP tools |
| `secrets:write` | Store secrets itself with `gregale env push` (only if it must) |
| `storage:manage` | Create and manage buckets |
| `postgres:manage` and `postgres:read` | Create and manage databases |

A key created without `--scopes` is a full-access `admin` key.

## Give the key to the agent

Put the key in the agent's environment as `GREGALE_TOKEN`. It overrides the
saved login for every `gregale` command and for the MCP server. Don't paste it
into a prompt, a command argument or a committed file.

Remove it when the agent no longer needs it:

```sh
gregale key delete KEY_ID
```

## A key for one app only

For an agent that should work on one existing app, create an app-bound
credential:

```sh
gregale app deploy-token create --app my-api --agent \
  --label app-inspector --scopes usage:read
```

It works only for that app, and always includes `agent` and `apps:read`.
`--scopes usage:read`, as in the example, lets the agent see what the app
costs. It still can't see your account's billing or other apps, and the
figures are the usage Gregale recorded for the app, not an invoice estimate.

Used with the MCP server's `provision` toolset, the same credential can also
list the app's domains, crons, buckets and databases. It sees their settings
only: no object contents, no SQL access and no database passwords.

## Check before a change

Before a change, an agent using the MCP server can call `gregale_preflight`
with `deploy`, `restart`, `scale` or `env_change` to learn whether its
credential and connection allow it. A yes isn't a guarantee: quotas and the
exact request are checked again when the change runs.

## Related

- [API keys and scopes](auth.md#api-keys)
- [Run the Gregale CLI from a coding agent](agent-cli.md)
- [Use Gregale from coding agents](agents.md)
