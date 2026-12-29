# Let a coding agent upgrade your plan

When an agent reaches a plan limit, it can ask to move your account to a
higher plan. By default a person approves each upgrade. A plan mandate lets
one agent upgrade without asking, up to a plan you choose.

Agent plan upgrades are being released account by account. Until yours has
them, the commands below answer `404`.

## What the agent sees

A refusal that a higher plan lifts names the lowest such plan and its monthly
price before tax:

```json
{
  "code": "plan_limit_apps",
  "limit": 1,
  "observed": 1,
  "plan_upgrade": { "plan": "hobby", "monthly_price_cents": 1000, "currency": "usd" }
}
```

When the limit is an organization's, `plan_upgrade` also carries
`organization` with its slug. Upgrading your own account does not lift that
limit; a person has to change the organization's plan.

The CLI prints the command to run, and MCP tools return the same
`plan_upgrade` in their error. The agent then runs:

```sh
gregale billing plan hobby
```

## Without a mandate

Gregale answers `428 approval_required` with a review link. The review page
shows both plans and the price. After you approve, the agent repeats the same
command, once. This holds even if you turned the agent's other
[approvals](agent-approval-settings.md) off.

## Give an agent a mandate

```sh
gregale mcp connection list                                   # find the agent's id
gregale mcp connection mandate set ID --max-plan pro          # up to Pro, for 90 days
gregale mcp connection mandate set ID --max-plan hobby --days 30
gregale mcp connection mandate get ID
gregale mcp connection mandate set ID --clear
```

A mandate lasts 1 to 365 days, 90 unless you choose. It covers upgrades only:
an agent can never lower or cancel your plan, or change how you pay.

The most a mandate can commit you to is its plan's price every month. An
agent that follows bad instructions can reach that ceiling too, so name the
lowest plan that is enough.

Only a person can set one, with an admin credential and a verified email. An
agent cannot change its own.

## How the upgrade is paid

- **You already pay for a plan:** your payment method is charged the prorated
  difference now. If the charge is declined, nothing changes, and the agent is
  told to ask you to update the payment method. It never gets a billing portal
  link.
- **You are on Free:** the agent gets a checkout link for you to open. A
  mandate does not pay the first checkout.

You get an email each time an agent uses its mandate.

## When a mandate ends

- On its end date.
- When you clear it, or disconnect the agent.
- When you lower or cancel your plan with Gregale, in the dashboard, the CLI
  or the API. This ends the mandates of all your agents, so none can buy the
  plan back without asking.

## Agents that cannot upgrade the plan

- Agents that act in an organization. Only a person changes an organization's
  plan, so an agent's `gregale --org SLUG billing plan` is refused.
- Agents limited to some projects or bound to one app.

## Related

- [Choose which agent requests need your approval](agent-approval-settings.md)
- [Limit how much an AI coding agent can spend](agent-budget.md)
- [Plans](plans.md)
