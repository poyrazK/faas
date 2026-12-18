# Run hosted agents as one mission

A mission ties the work of several hosted agents to one goal. One thread
starts it and becomes its root. Every handoff the root sends, and every
handoff sent by a thread that received one, joins the same mission. The
mission limits how deep the chain may go, how many threads work at once
and how many handoffs it may make. It refuses a handoff back to an agent
already earlier in the chain, so two agents cannot hand work back and forth
forever. The root thread can read the mission's timeline, and finish or
cancel all of its open work at once.

These are [Gregale hosted agent](agents.md) RAP tools. Discover them at
`GET /v1/agent-tools/.well-known/rap-toolset` and use the normal authenticated
`POST /v1/agent-tools/invoke` flow. Every invocation needs the thread's
callback URL and the owning app's `gregale:agents` workload token or an
authorized API key. Missions are in preview: the tools answer that missions
are unavailable until they are released for your account.

## Start a mission

Call `gregale_start_mission` from the thread that will coordinate the work:

```json
{"title":"Ship the 2.4 release","max_depth":3,"max_handoffs":40,"expires_in":"48h"}
```

| Argument | Default | Range | Meaning |
|---|---|---|---|
| `title` | required | 1–200 bytes | What the mission is for. Never include secrets. |
| `max_depth` | 4 | 1–8 | Longest chain of handoffs below the root |
| `max_threads` | 32 | 1–128 | Threads working at once, the root included |
| `max_handoffs` | 128 | 1–1,024 | Handoffs over the mission's life |
| `allow_revisits` | false | | Allow a handoff to an agent already earlier in the same chain |
| `expires_in` | `72h` | 1s–`720h` | When the mission ends and its open work is cancelled |

The result describes the mission: `mission_id`, `title`, `state`, `root`,
`depth`, `limits`, `live_threads`, `handoffs`, `created_at`, `deadline_at`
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

## Read the mission

Any member thread can call `gregale_get_mission` with no arguments. It
returns the same description as the start call, with the caller's own
`depth` and `root` flag.

The root thread pages the timeline with `gregale_get_mission_timeline`.
Pass the returned `next_after` as `after` to continue. Each event has a
`seq`, `at`, `kind`, the sending `app`, the receiving `thread` and its
`depth`, `handoff_id`, `peer_app` (the receiving agent) and, for refusals
and cancellations, a `reason`. Kinds are `started`, `handoff_offered`,
`handoff_accepted`, `handoff_completed`, `handoff_cancelled`,
`handoff_expired`, `refused`, `finished`, `cancelled` and `expired`. A
mission records at most 10,000 refusals and events before it stops
recording refusals.

## Finish or cancel

Only the root thread can end a mission:

- `gregale_finish_mission` ends it as `finished`.
- `gregale_cancel_mission` ends it as `cancelled`.

Both cancel every open handoff the mission's threads sent. Both
participants of each handoff are told, as for an ordinary cancellation.
When the deadline passes, the mission ends as `expired` the same way.

After a mission ends, every member thread's further tool calls answer
`mission_closed`, except `gregale_get_mission` and the root's
`gregale_get_mission_timeline`. Work an agent already did is not undone.
An ended mission and its timeline are kept for 30 days.

## Not yet in missions

Queue jobs, worker pools, Run tasks and sandboxes do not join missions yet,
and missions have no budget yet. Both are planned
([ADR-20261218143724](adr/20261218143724-agent-missions.md), slices 1b and 1c).
