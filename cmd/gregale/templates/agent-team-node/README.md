# agent-team-node

Several stateless agents on one mission (ADR-20261218143724). You send a
task with a list of items. A lead agent starts a mission, queues one job per
item, collects the workers' results, hands them to a reviewer in another app
and finishes the mission. While an agent waits, its function parks and uses
no CPU or RAM.

This starter is a preview. Your account needs agents, missions and the agent
directory.

## The roles

You deploy the same code as two apps. Each thread has one role:

| Role | Thread | Code |
|---|---|---|
| Lead | A thread your backend starts in the first app | `roles/lead.js` |
| Worker | `pool-worker-…`: the lead's worker pool starts one per job, in the first app | `roles/worker.js` |
| Reviewer | `handoff-…`: a handoff starts it in the second app | `roles/reviewer.js` |

The roles are scripted, so the starter runs with no model key: a worker
counts words and the reviewer rejects empty findings. Replace `work`,
`review` and the lead's steps with your model loop, and keep the tool calls.
`agent.js` runs one step of a thread per message, as in
`agent-stateless-node`.

## Deploy

Deploy twice, with a different name for each app. The commands after that
call the two names `<lead>` and `<reviewer>`.

```sh
gregale deploy --template agent-team-node --name <slug>   # the lead
gregale deploy --template agent-team-node --name <slug>   # the reviewer
gregale postgres create <lead>-db
gregale env set --app <lead> AGENT_READ_TOKEN=<a long random string>
gregale env set --app <reviewer> AGENT_READ_TOKEN=<a long random string>
gregale postgres attach <lead>-db <lead> --env DATABASE_URL
gregale postgres attach <lead>-db <reviewer> --env DATABASE_URL
gregale app <lead> restart --fresh
gregale app <reviewer> restart --fresh
```

The two apps can share a database: every thread has its own name.

The lead finds the reviewer by its agent card in `gregale.yaml`. An agent
never finds its own app, and the lead skips agents of other accounts. To choose the reviewer yourself, set
`REVIEW_AGENT=<reviewer>` on the lead.

## Send a task

Find the ID of the lead's `handoffs` endpoint with `gregale realtime list
<lead>`, then publish from your backend with an API key that has
`deploy:write`:

```sh
curl -X POST https://api.gregale.dev/v1/apps/<lead>/realtime/endpoints/<endpoint-id>/channels/agent-inbox/publish \
  -H "Authorization: Bearer $GREGALE_TOKEN" -H "content-type: application/json" \
  -d '{"data":"{\"text\":\"Count words\",\"items\":[\"one two\",\"three\"],\"budget_cents\":100}","metadata":{"thread_id":"t-1","message_id":"m-1","kind":"user"}}'
```

A task takes up to 8 items, each text of up to 240 bytes. Read the thread with `GET /threads/t-1` and
`Authorization: Bearer $AGENT_READ_TOKEN`. Its last message has
`"final": true` and the result.

## Watch and stop it

```sh
gregale agent mission list
gregale agent mission events <mission-id>
gregale agent mission budget <mission-id> --set 5
gregale agent mission cancel <mission-id>
```

When the mission's spend reaches its budget, the lead's next job or handoff
waits until you raise the budget. Cancelling stops the queued jobs and open
handoffs, and the lead writes that the mission stopped.

A job that fails three times is listed under `failed` in the result, and the
reviewer rejects an incomplete report.

If a step is refused, the lead cancels the mission and writes the reason. If
a thread fails five times on one message, it closes, and its mission ends at
its two-hour deadline.

Your own model calls count against the budget only when you send them
through the AI gateway with the header `X-Gregale-AI-Tags: <ai_tag>`. The
`gregale_get_mission` tool returns the `ai_tag`.

## Settings

| Setting | |
|---|---|
| `DATABASE_URL` | The thread store: an attached Postgres database |
| `AGENT_READ_TOKEN` | Turns on `GET /threads/:id` for this bearer token |
| `REVIEW_AGENT` | Optional: the app that reviews |
| `AGENT_MAX_ATTEMPTS` | Attempts before a failing message closes its thread; default 5. Keep it equal to `max_attempts` in `gregale.yaml` |
| `GREGALE_API_URL` | The Gregale API; defaults to `https://api.gregale.dev` |

## Test

```sh
npm ci
npm test
```

The tests run the whole team against a fake Gregale.
