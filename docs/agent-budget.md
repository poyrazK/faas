# Limit how much an AI coding agent can spend

An agent can raise your monthly bill without any traffic, by adding capacity
that runs all the time. Each agent has a monthly budget for this always-on
capacity. Within the budget its changes go through; past it, a person
approves each one.

## What counts as always-on capacity

- Keeping instances warm: `min_instances`, a scaling policy's floor or
  schedule windows, or a deployment's own `min_instances`.
- Running services and workers, whose replicas run whatever the traffic.
- Raising the RAM of warm instances.
- Prewarming.

A change is priced by how much it adds before it is made, at the overage rate:
$0.05 per GB-hour, RAM plus 8 MB per instance, 730 hours a month.

Traffic-driven usage is not counted. Your account's spend cap still bounds
it.

## What happens past the budget

Gregale answers `428 approval_required` with a review link, as for other
[approvals](agent-approval-requests.md). The review page shows the change's
added monthly cost, and approving lets that one change through.

Lowering cost never asks, and gives the budget back.

## How the budget is counted

The budget holds the total always-on cost the agent's changes keep running,
not what it added this month.

- It does not reset on the 1st: capacity an agent added last month still
  counts.
- A prewarm must fit the budget when it is made, but stops counting once
  made, since its window ends on its own.
- Two changes sent at once cannot both fit into the same headroom: each
  reserves its cost before it is written.

## How much an agent can spend by default

Without a budget of its own, an agent gets half its plan's default spend cap:

| Plan | Default agent budget |
|---|---|
| Free | $0 (Free cannot keep instances warm) |
| Hobby | $5 a month |
| Pro | $25 a month |
| Scale | $75 a month |

## Set an agent's budget

```sh
gregale mcp connection budget <id>             # budget and the always-on cost in use
gregale mcp connection budget <id> --set 40    # $40 a month
gregale mcp connection budget <id> --unlimited
gregale mcp connection budget <id> --default
```

Find the agent's id with `gregale mcp connection list`. Setting a budget needs
an admin credential.

## Cap every agent in an organization

An organization can put a ceiling on every agent acting in it. The lower of
the agent's budget and the ceiling applies:

```sh
gregale org agent policy set --org acme --agents allow --max-budget 100
```

## Let the agent plan within its budget

An agent reads its own budget with `gregale mcp connection budget --self`
(MCP: `gregale_agent_budget`). Before a change it can ask what the change
would cost and whether a person would be asked first. See
[Which agent changes count against its budget](agent-budget-pricing.md).

## Related

- [Which agent changes count against its budget](agent-budget-pricing.md)
- [Billing](billing.md)
- [Use Gregale from coding agents](agents.md)
