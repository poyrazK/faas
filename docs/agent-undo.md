# Undo changes made by an AI coding agent

`gregale mcp connection undo` reverses an agent's changes. It first prints
them, newest first, with what undoing each one will do, and undoes them once
you confirm.

```sh
gregale mcp connection undo <id>                  # the last 24 hours
gregale mcp connection undo <id> --since 2h
gregale mcp connection undo <id> --entry <activity-id> --entry <activity-id>
gregale mcp connection undo <id> --plan           # only show what it would do
gregale mcp connection undo <id> --org acme       # an agent acting in an organization
```

Find the agent's id with `gregale mcp connection list`, and the activity ids
with `gregale mcp connection activity <id>`; see
[See what your coding agents did](agent-activity.md).

## What undo restores

- App settings the agent changed, such as `min_instances`, `ram_mb`,
  `idle_timeout_s`, egress and CORS settings.
- Scaling changes.
- The app's env vars.
- Deploys and rollbacks. A deployment the agent started is cancelled while it
  builds; once it serves, the app is rolled back to the deployment that served
  before it.
- Promotes and traffic changes: the app's live deployments get back the exact
  traffic split they had before.
- Things the agent created (apps, buckets, crons, domains, Postgres
  databases) are deleted. An app is parked and can be restored for 7 days, a
  bucket that holds objects is left, and a database can be undeleted for 7
  days.
- Things the agent deleted come back. An app or Postgres database returns
  within its 7-day restore window; a cron or custom domain is created again as
  it was (the domain verifies again).
- Prewarms the agent asked for are cancelled.

Undo runs through the same API as any other change, with your access, so it is
validated and applied the same way.

## What undo can't reverse

The plan says which changes it can't undo, and why:

- a secret the agent set or removed. Gregale keeps no copy of a replaced
  secret, so set it again yourself.
- a few settings that cannot be set back to empty.
- an app's first deploy, since there is nothing to return to.
- kinds of change Gregale can't undo yet, such as an individual canary step
  or a deleted bucket.

A canary in progress, or a rollback the agent started that is still starting,
is left until it settles; run undo again then.

## When someone else changed it afterwards

If someone changed a resource again after the agent did, undo leaves it, and
the agent's older changes to it, as they are. Pass `--force` to undo them
anyway.

Each change is undone once, and changes are kept for 7 days.

## Who can undo

- You can undo the agents you connected.
- Owners and admins can undo every agent acting in their organization.
- Undoing needs an admin credential.

## An agent undoing its own changes

An agent can ask to undo its own changes, never another key's, with the MCP
tools `gregale_plan_undo` and `gregale_apply_undo`, or
`POST /v1/agent-connections/self/undo`. Applying waits for your approval,
whatever approval categories the agent chose, unless you connected it with
deploy access on the Connect screen. The approval covers exactly the plan the
agent showed you.

## Related

- [See what your coding agents did](agent-activity.md)
- [Choose which agent requests need your approval](agent-approval-settings.md)
- [Use Gregale from coding agents](agents.md)
