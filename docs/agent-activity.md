# See what your coding agents did

Gregale keeps a 7-day log of every change each agent makes. Start with the
one-line summary of all your agents, then read one agent's activity in
detail.

## All your agents at a glance

```sh
gregale mcp connection status
gregale mcp connection status <id>
```

Each connected agent gets one line:

- its pending approval requests;
- the always-on cost its changes keep running, against its
  [budget](agent-budget.md);
- how many of its changes from the last 7 days
  [undo](agent-undo.md) can reverse;
- its last change.

Give an id to see one agent in detail, with the review link of each pending
request. A `?` means that part could not be read; `--json` names which.

## One agent's activity

```sh
gregale mcp connection list                 # find the agent's id
gregale mcp connection activity <id>
gregale mcp connection activity <id> --org acme   # an agent acting in an organization
gregale mcp connection activity <id> --run 12345678901   # one keyless CI run
```

Pages hold 50 rows; pass the printed `--cursor` value for older ones.

## What the log records

Gregale keeps each agent's write requests (`POST`, `PUT`, `PATCH` and
`DELETE`) for 7 days. Each row has:

- when it happened, the method and path, and the response status;
- the approval request it went through on, if any;
- the reason the agent gave for it (`Gregale-Agent-Reason`), if any.
- for a request a [keyless CI run](mcp.md) made, the run: repository,
  workflow, branch, commit, GitHub Actions run ID and attempt, and a link to
  the run. The CLI shows it as `<run id>/<attempt>` in the RUN column.

Reads are not listed, except debugger attaches (`GET /v1/apps/{slug}/debug`,
status `101`). Requests still waiting for approval are not listed either.
Request bodies are never kept.

## Who can read it

- You can read the activity of agents you connected.
- Owners and admins of an organization can read the activity of every agent
  acting in it.
- An agent reads its own with `gregale mcp connection activity --self`, for
  example to check what it already did before repeating work.

## Related

- [Undo changes made by an AI coding agent](agent-undo.md)
- [Approve or deny an agent's request](agent-approval-requests.md)
- [Give a coding agent its own API key](agent-api-key.md)
