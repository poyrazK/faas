# Approve or deny an agent's request

When a coding agent makes a request that needs your approval, Gregale holds
it and gives the agent a review link. You decide in the dashboard; the agent
repeats the request once if you approve. Which requests ask is up to you; see
[Choose which agent requests need your approval](agent-approval-settings.md).

## What the agent gets

Gregale answers the request with `428 approval_required` and a review link.
The agent shows you the link, and you open it signed in to the dashboard to
approve or deny.

- Only the member who connected the agent, or an owner or admin of its
  organization, can decide.
- You decide from a signed-in session, never with an API key.
- Approving a `delete`, `production`, `credentials` or `billing` request also
  needs a sign-in from the last 15 minutes (with two-factor authentication
  on, a code from the last 15 minutes). An older session signs in again and
  comes back to the same request. Denying never does.
- After you approve, the agent repeats exactly the same request once.
- A request expires 30 minutes after it was made.

## Let the CLI wait for your decision

The CLI prints the review link with the error. Put `--wait-for-approval`
before the command, or set `GREGALE_WAIT_FOR_APPROVAL=1`, to have it wait for
your decision and repeat the request once when you approve:

```sh
gregale --non-interactive --wait-for-approval app delete demo --yes
```

## Ask the agent to say why

An agent can explain a request, so you are not deciding from the method and
path alone. It sends the `Gregale-Agent-Reason` header (up to 280 characters)
with the write request. The CLI sends it with `--agent-reason` before the
command, or from `GREGALE_AGENT_REASON`:

```sh
gregale --agent-reason "remove the demo app we replaced with shop-api" app delete demo --yes
```

The reason appears on the review page, in the approval email, channel
notification and webhook events, in `GET /v1/agent-approvals` as `reason`, and
in the agent's activity log. Over MCP, the bridge sends the `reason` of the
plan you reviewed when it applies the plan. The Go SDK sets it per call with
`api.WithAgentReason(ctx, text)`.

The reason is the agent's own words, not evidence. What you approve is still
the exact method, path and body shown.

## When you deny

You can give the agent a reason when you deny. If the agent repeats a denied
or expired request within 30 minutes, it gets `403 approval_denied` (with
your reason) or `410 approval_expired` instead of a new link, so it knows to
stop and ask you. `GET /v1/agent-approvals/{id}` shows a request's status.

## Get notified when nobody is watching

Hosted inbox threads can also [read approval status and watch for a decision](agent-approval-inbox.md)
on a job run or stored workflow continuation they requested.

Subscribe an account webhook to `agent.approval.requested`,
`agent.approval.approved` and `agent.approval.denied`:

```sh
gregale webhook account add --target-url https://example.com/approvals \
  --event agent.approval.requested --event agent.approval.denied
```

Each event names the request, the key, the category, the method and path,
and, for a new request, its review link. It never includes the request body.

## Related

- [Choose which agent requests need your approval](agent-approval-settings.md)
- [Limit how much an AI coding agent can spend](agent-budget.md)
- [See what your coding agents did](agent-activity.md)
