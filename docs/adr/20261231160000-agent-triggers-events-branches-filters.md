# Agents start from any event, on a branch, for the pull requests that matter

Date: 2026-12-31
Status: Proposed (owner asked for more agent scenarios 2026-12-31; the choices below are the author's defaults)
Amends: ADR-20261223120000 (agents as code, §4 triggers), ADR-20261027090010 (§3 checkouts), ADR-181 (event filters)

## Context

An agent of `gregale.yaml` starts on a schedule, on a pull request, on a
comment or on a webhook. Common agents did not fit:

- A nightly dependency update needs the repository. A schedule gave it no
  checkout, because a checkout names a commit and nobody knows tomorrow's.
- A fixer for new issues, failed deploys or alerts had to be a stored workflow,
  although the account's event bus already carries those events.
- A release reviewer started on every pull request, and paid for each.

## Decision

### 1. A checkout may name a branch

`checkout` takes `branch` instead of `commit`, in a run request, in an agent
step and, as `owner/name@branch`, in a trigger. agentd asks githubd for the
branch's head when the run starts and stores it as the run's `checkout_commit`
under the run's lease. From there the run is like any other.

- A run that starts again keeps its commit.
- The runs of a fan-out share one commit, that of the first to start. Their
  results are compared, so they must have worked on the same code. The commit is
  kept on the run that fanned out, whose row lock decides who is first.
- A branch that does not exist fails the run with `checkout_failed`.
- A `github_pull_request` delivery opens its pull request against that branch,
  not the default one.
- A conversation still needs a commit, which all its turns share. So does a
  test case, which must see the same code each time.

schedd does not resolve the branch: it has no githubd client, and the head could
move while the run waits in the queue.

### 2. Filters on pull requests

`github` triggers take `branches` (the base; `release/*` is a prefix), `labels`,
`authors` and `skip_drafts`. Each list needs one value that matches, and all
that are set must pass. They become the event filter of the generated workflow,
so an event that does not match starts no workflow run and costs nothing.

The filter language gets two operators, for every event trigger:

- `$or: [..]` matches when one of the alternatives does. An alternative is a
  value or a filter.
- `$has: X` matches a list with an element that matches X.

An event has no list of changed files, so there is no filter on paths yet.

### 3. Events

`event: <source>` starts the agent on events of the account's bus: a
`gregale.*` source or one the customer's own code publishes to. `events` narrows
it by type and `filter` by content. The run's inputs are `event_id`,
`event_source`, `event_type` and `data`, and it starts as untrusted input,
because events quote text that outsiders wrote.

The source is exact. A pattern that covers more than was meant would start paid
runs. `gregale.github` and inbound endpoints keep their own triggers, which
also set the checkout or claim the endpoint.

### 4. Loops

An agent that writes to a bucket and starts on that bucket's objects would start
itself for ever. An agent with a bucket delivery may have a `gregale.storage`
trigger only with a `$prefix` on `data.key` outside the delivery's own prefix.
Loops through the customer's own code cannot be seen here. The plan's limit on
runs per day and the agent's budget bound them, as they do for a stored workflow.

## Consequences

- `agent_runs.checkout_branch` is new, and `checkout_commit` may be empty until
  a run with a branch starts. Readers of a finished run see no difference. A run
  that failed before it started has no commit.
- agentd must be released before apid and schedd accept branches: an older
  agentd fails such a run with `checkout_failed`. apid and schedd must have the
  new operators before an app with these filters is deployed. All three are on
  the control plane and are released together.
- Teams take the filters and `event`, but no `checkout`: their runs get a
  checkout from a pull request only.

## Not in this decision

Runs for one platform tenant from an event, files handed to a run by a storage
event, triggers for GitHub issues and pushes, a trigger on the end of another
agent, and more pull request actions such as `labeled`.
