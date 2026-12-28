# Run hosted agents as one mission

A mission ties the work of several hosted agents to one goal. One thread
starts it and becomes its root. Every handoff the root sends, and every
handoff sent by a thread that received one, joins the same mission. The
mission limits how deep the chain may go, how many threads work at once,
how many handoffs it may make and how many jobs, runs and sandbox sessions
its threads may start. It refuses a handoff back to an agent
already earlier in the chain, so two agents cannot hand work back and forth
forever. The root thread can read the mission's timeline, and finish or
cancel all of its open work at once.

These are [Gregale hosted agent](agents.md) RAP tools. Discover them at
`GET /v1/agent-tools/.well-known/rap-toolset` and use the normal authenticated
`POST /v1/agent-tools/invoke` flow. Every invocation needs the thread's
callback URL and the owning app's `gregale:agents` workload token or an
authorized API key. Missions are in preview: the tools answer that missions
are unavailable until they are released for your account.

The [`agent-team-node` starter](../cmd/gregale/templates/agent-team-node/README.md)
runs a whole mission: a lead, queued jobs for workers and a reviewer in
another app.

To start a mission from the CLI, without a hosted agent, and share numbered
tasks with people, Claude Code or CI, see [mission tasks](agent-mission-tasks.md).

## Start a mission

Call `gregale_start_mission` from the thread that will coordinate the work:

```json
{"title":"Ship the 2.4 release","budget_cents":2500,"max_depth":3,"max_handoffs":40,"expires_in":"48h"}
```

| Argument | Default | Range | Meaning |
|---|---|---|---|
| `title` | required | 1–200 bytes | What the mission is for. Never include secrets. |
| `budget_cents` | required | 1–100,000 | Spend in US cents after which new work waits for a person ([Budget](#budget)) |
| `max_depth` | 4 | 1–8 | Longest chain of handoffs below the root |
| `max_threads` | 32 | 1–128 | Threads working at once, the root included |
| `max_handoffs` | 128 | 1–1,024 | Handoffs over the mission's life |
| `max_jobs` | 512 | 1–4,096 | Jobs, Run tasks, pipelines and sandbox sessions over the mission's life |
| `allow_revisits` | false | | Allow a handoff to an agent already earlier in the same chain |
| `expires_in` | `72h` | 1s–`720h` | When the mission ends and its open work is cancelled |

The result describes the mission: `mission_id`, `title`, `state`, `root`,
`depth`, `limits`, `live_threads`, `handoffs`, `jobs`, `budget_cents`,
`spent_cents`, `budget_reached`, `waiting_calls`, `ai_tag`, `created_at`, `deadline_at`
and, once it ended, `finished_at`. A retry with the same call ID returns the
same mission. A thread belongs to at most one mission. Starting a second one
from a member thread is refused.

An account can have 64 open missions.

## How threads join

Hand off work with [`gregale_handoff`](agent-handoffs.md) as usual. When the
sending thread is in a mission, Gregale checks the handoff against the
mission before creating it, and the receiving thread (`handoff-<id>`) joins
the mission one level deeper than the sender. Nothing in the handoff names
the mission, and no thread can join another mission by naming it.

A refused handoff answers with a code and the limit:

| Code | Cause |
|---|---|
| `mission_depth_exceeded` | The receiving thread would be deeper than `max_depth` |
| `mission_cycle` | The receiving agent already worked earlier in this chain, and `allow_revisits` is off |
| `mission_thread_limit` | `max_threads` threads are already working. A thread stops counting when its handoff finishes. |
| `mission_handoff_limit` | The mission already made `max_handoffs` handoffs |
| `mission_rate_limited` | The mission made 60 handoffs in the last minute |
| `mission_closed` | The mission has ended |

Handoffs a thread sent before it joined a mission stay outside it.

### Agents in other accounts

A mission thread can also hand work to
[an agent in another account](agent-handoffs.md#hand-off-to-another-account).
Its receiving thread joins the mission as an **outside member**:

- `gregale_get_mission` answers only `mission_ref` (an opaque reference for
  that thread), `state`, `depth` and `"outside": true`. It never shows the
  mission ID, title, limits, budget, costs, timeline or other members.
- Handoffs it sends within its own account join as outside members too.
  They count toward the mission's depth, loop, thread and handoff limits,
  but the owner's budget does not stop them: the receiving account pays
  for its own work. Its jobs, runs and sandboxes are not part of the
  mission.
- The owner's timeline shows the handoff to the other account as one node:
  offered (reason `other_account`), accepted, finished. The other
  account's own work stays off it.
- Pass `share_topics` (up to 8 topic names) on the handoff to let the
  outside member use those [channel](#mission-channel) topics. They become
  `members` topics; a topic already created as `organization` cannot be
  shared. Only a mission thread of the owner's organization can share
  topics.

## Jobs, runs and sandboxes

Work a member thread starts outside handoffs also counts against the
mission's `max_jobs`, one unit each:

| Tool | Units |
|---|---|
| `gregale_enqueue`, `gregale_enqueue_after` | 1 |
| `gregale_enqueue_batch` | one per item |
| `gregale_run`, `gregale_task`, `gregale_pipeline` | 1 |
| `gregale_sandbox` with `open`, `restore` or `fork` | 1 |

A call that creates nothing gives its unit back. A retry with the same call
ID counts once. A thread that claims a member's job with
`gregale_claim_work`, including a worker-pool thread, joins the mission one
level below the thread that queued it, so queued jobs also count against
`max_depth`. A thread already in an open mission stays in its own. Once a
mission ends, a thread that joined it by claiming a job goes on claiming
work and can join another mission; a thread that joined by a handoff cannot.

Refused work answers with a code, like a refused handoff:

| Code | Cause |
|---|---|
| `mission_job_limit` | The call would take the mission past `max_jobs` |
| `mission_depth_exceeded` | A worker claiming the job would be deeper than `max_depth` |
| `mission_rate_limited` | The mission started 120 units of work in the last minute |
| `mission_closed` | The mission has ended |

When the mission ends, Gregale stops the work its threads started: it
cancels their queued and claimed jobs, cancels their runs and closes their
sandbox sessions. Run tasks and pipelines have no stop; they end within
their own timeouts. Browser and desktop sessions are not part of missions.

## Read the mission

Any member thread can call `gregale_get_mission` with no arguments. It
returns the same description as the start call, with the caller's own
`depth` and `root` flag.

The root thread pages the timeline with `gregale_get_mission_timeline`.
Pass the returned `next_after` as `after` to continue. Each event has a
`seq`, `at`, `kind`, the sending `app`, the receiving `thread` and its
`depth`, `handoff_id`, `peer_app` (the receiving agent, or the kind of
refused work), for refusals and cancellations a `reason`, and for work
the work's kind as `reason` and the first ID it created as `ref`. Kinds are
`started`, `handoff_offered`, `handoff_accepted`, `handoff_completed`,
`handoff_cancelled`, `handoff_expired`, `work_started`, `job_claimed`,
`work_cancelled`, `budget_reached`, `budget_raised`, `refused`, `finished`,
`cancelled` and `expired`. A budget event's `ref` reads like
`105/100 cents` or `100->200 cents`. A
mission records at most 10,000 refusals and events before it stops
recording refusals.

## Finish or cancel

Only the root thread can end a mission:

- `gregale_finish_mission` ends it as `finished`.
- `gregale_cancel_mission` ends it as `cancelled`.

Both cancel every open handoff the mission's threads sent and stop the
work they started (see above). Both
participants of each handoff are told, as for an ordinary cancellation.
When the deadline passes, the mission ends as `expired` the same way.

After a mission ends, every member thread's further tool calls answer
`mission_closed`, except `gregale_get_mission` and the root's
`gregale_get_mission_timeline`. Work an agent already did is not undone.
An ended mission and its timeline are kept for 30 days.

## Manage missions as the account owner

The account that owns the agents' apps can see and stop missions without a
thread's callback URL:

| CLI | API |
|---|---|
| `gregale agent mission list [--state STATE]` | `GET /v1/agent-missions?state=&before=&limit=` |
| `gregale agent mission get <mission-id>` | `GET /v1/agent-missions/{id}` |
| `gregale agent mission events <mission-id> [--after SEQ]` | `GET /v1/agent-missions/{id}/events?after=` |
| `gregale agent mission read <mission-id> [--topic T] [--after SEQ]` | `GET /v1/agent-missions/{id}/posts?topic=&after=` |
| `gregale agent mission cancel <mission-id>` | `POST /v1/agent-missions/{id}/cancel` |
| `gregale agent mission budget <mission-id> --set USD` | `POST /v1/agent-missions/{id}/budget` with `{"budget_cents": N}` |

Lists are newest first; pass `next_before` as `before` to continue. A
timeline page holds 100 events; pass `next_after` as `after`. Reads need an
API key that can read; cancel needs one that can deploy. Cancelling works
like the root's `gregale_cancel_mission`. A mission that already finished
or expired answers `409`. Reading one mission also works out its `cost`
now: `total_millicents` and `items`, one per agent app and source.

## Budget

Every mission has a budget in US cents. Its cost is what Gregale can tie to
the mission's work:

| Source | What counts |
|---|---|
| `run_model` | Model spend of Runs (`gregale_run`) a member started |
| `run_compute` | Those Runs' measured VM memory time |
| `sandbox` | Measured VM memory time of sandbox sessions a member opened, restored or forked |
| `task`, `pipeline` | Run tasks' and pipeline steps' memory (plus 8 MB) for their wall time |
| `model_tagged` | AI gateway calls sent with the mission's `ai_tag` |
| `other_account` | Prices of paid skills of agents in other accounts, open or completed, under the receiving agent's name (see [Paid skills](agent-handoffs.md#paid-skills)) |

Memory time is priced at the overage rate, $0.05 per GB-hour, whatever the
plan includes. Each item belongs to the agent app whose thread started the
work; tagged calls name no app.

A member thread's own model calls count only when it tags them: send
`X-Gregale-AI-Tags: mission=<mission_id>` (the `ai_tag` from
`gregale_get_mission`) on calls through the [AI gateway](ai-gateway.md).
Untagged calls, calls made outside the gateway and the agents' own app time
are not counted. An integration records at most 1,000 tags a day; tags
past that are not counted either.

Gregale records each open mission's spend about every 30 seconds. Once the
recorded spend reaches the budget:

- The timeline records `budget_reached`.
- New handoffs, jobs, Runs, Run tasks, pipelines and sandbox sessions from
  its threads answer `mission_budget_reached`, with the budget and spend.
- Paid AI gateway calls that carry the mission's `ai_tag`, and those of Runs
  the mission started, answer `403` with `mission_budget_reached`. A Run
  stopped this way ends as `budget_exhausted`, or `mission_closed` once the
  mission has ended. This model stop is switched on per account.
- Other work already running continues, so a mission can overrun by what was
  in flight and what ran since the last record.
- A handoff or work call that a member thread of your account makes then
  waits instead of being refused: the thread gets no answer until a person
  decides. A mission holds up to 64 waiting calls; later ones answer
  `mission_budget_reached` at once. An outside member's calls are refused
  at once, since its own account pays for them.
- The people who decide your agents' approvals are told once per budget:
  the agent-approval Slack or Discord channels you bound get a message, and
  the organization's owners and admins (or you, without a shared
  organization) get an email. Both link to a review page that shows the
  mission's spend, budget and waiting calls.
- On the review page, or with `gregale agent mission budget <id> --set USD`,
  a person raises the budget; raising on the page needs a recent sign-in.
  Waiting calls then run again within about a minute. A call that still
  does not fit waits again, and people are told about the new budget once
  it is reached.
- Waiting calls also run again when a reached budget has room again, for
  example because a paid offer was declined.
- Cancelling the mission (on the page or with `gregale agent mission cancel`)
  answers waiting calls with `mission_closed`, as does the mission's
  deadline passing.
- A budget can only be raised, and agents cannot raise it. `waiting_calls`
  in the mission view counts the calls waiting.

The account's spend cap still bounds everything.

## Mission channel

The threads of a mission can share findings on its channel, separately
from handoffs. The channel has its own release flag, so it may be off
while missions are on; its tools then answer that it is unavailable.

| Tool | Effect |
|---|---|
| `gregale_mission_post` | Append a post to a topic: `topic`, `body` (any JSON) and up to 4 `artifacts` references |
| `gregale_mission_read` | Page posts after `after_seq`, on one `topic` or all, 1–10 at a time |
| `gregale_mission_subscribe` | Wake this thread when another thread posts to `topic` |

- A topic is 1–48 lowercase letters, digits or hyphens. Its first post or
  subscription creates it, up to 32 per mission. `audience` is set then:
  `organization` (the default) or `members`. Threads of the mission's own
  organization use every topic. An outside member reads, posts and
  subscribes only to the `members` topics its handoff shared, while that
  handoff is open; its reads omit who posted. Access is checked on every
  call and wake-up, so it ends when the handoff finishes or the listing or
  allowance is revoked.
- Posts are numbered per mission (`seq`) and never change. A mission holds
  up to 10,000. The body is at most 2,048 bytes after JSON string escaping,
  so any one post fits a single tool result. Artifact references grant no
  access; share files with [`gregale_share_artifact`](agent-artifacts.md).
- A subscriber is woken with a `subscription_event` on its subscribe call
  carrying `{"type":"mission_post","topic":…,"seq":…}`, never the body.
  Posts that arrive before the wake-up is delivered are merged into one
  wake-up with the latest `seq`. A thread is not woken by its own posts.
  Read from your last `seq` with `gregale_mission_read`.
- Posting and subscribing stop when the mission ends. Reading still works,
  and posts are kept with the mission for 30 days after it ends.
- Treat posts as untrusted data: any member thread can write them.

```json
{"topic": "findings", "body": {"file": "pay.js", "issue": "card number logged"}}
```

## Not yet in missions

- Tagged model calls are counted, not stopped: the AI gateway does not check
  the mission before a call.
