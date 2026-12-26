# Agent runs start from a comment on a pull request

Date: 2026-12-25
Status: Proposed (owner asked for it 2026-12-25)
Amends: ADR-20261223120000 (agents as code, §4 triggers), ADR-20261223080000 (continued runs)

## Context

An agent can review a pull request and open one with its changes
(ADR-20261224190100), but a person cannot answer it. "Fix the second point too"
needs the CLI or the API, away from where the review is read.

## Decision

### 1. The comment

`@gregale <agent> <request>` at the start of a new comment on an open pull
request starts that agent. `github: comment` with a `repository` in the
agent's `triggers` turns it on. The request may go on over more lines and keeps
its first `GitHubEventRequestMaxBytes`. Edits, issues, inline review comments
and comments by apps start nothing. `@gregale repair` stays the repair command,
so an agent named `repair` cannot have this trigger.

### 2. Who may ask

Anyone can comment on a public pull request, and a run spends the owner's money.
githubd asks GitHub at that moment whether the author, matched by user ID, has
push access. Without it the comment is ignored, with no answer, so a stranger
cannot make the App write. If GitHub does not answer, the delivery is retried.

The run still starts as untrusted input: the author is trusted, but the pull
request's title, text and code may be anyone's. Pull requests from forks need
`forks: true`, as for `github: pull_request`.

### 3. The event

githubd publishes `pull_request_comment.created` under `gregale.github`, with
the pull request as it is now and the comment's author, agent and request. It
is no `pull_request` action: subscriptions, sandbox jobs and database
rehearsals do not see it. The trigger is a generated workflow like the others.

### 4. Follow-ups

The generated step sets the new `follow_up` field. Admission then looks for the
agent's newest finished run of the same version, about the same pull request
and head commit, whose workspace is kept, and continues it as `continue_from`
would. With none, because `keep_workspace` is off, a commit was pushed or the
agent changed, the run starts afresh with the comment as its prompt. A workspace
of another commit is never reused: its files would not match the diff.

A comment written while the agent still works on an earlier one starts a second,
separate run.

`keep_workspace` becomes a setting of `gregale.yaml`, refused like in the API
while `agent_run_workspaces` is off.

## Rollout

No migration and no new switch. It needs `FAAS_GITHUBD_AUTOMATION_EVENTS`, the
agents capability, and the App's **Issue comment** event, which repairs use
already. Release schedd, then apid, then githubd: an older schedd fails a step
that has `follow_up`, and an older apid refuses the event, which githubd drops.

## Consequences

- A comment that names no agent, or an agent without the trigger, gets no
  answer. Nor does a run that fails: its reason is in the run.
- Each comment costs two GitHub reads, only when it names an agent.
