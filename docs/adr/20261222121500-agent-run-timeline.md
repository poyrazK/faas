# ADR-20261222121500: An agent run has one live timeline

Date: 2026-12-22
Status: Accepted (owner 2026-12-22)
Related: [ADR-20261027090010](20261027090010-agent-runs-and-agent-step.md) (agent
runs), [ADR-20261027090014](20261027090014-agents-service-boundary-and-web-access.md) (agentd),
[ADR-20261027090016](20261027090016-agent-capability-gateway.md) (capability
gateway)

## Context

While an agent run works, its owner sees only its state. The log tail and
the result arrive after it ends, model spend and tool counts sit in internal
tables no route returns, and approvals have a list of their own. Nothing
answers "what is it doing now", "why did it stop" or "what did it cost".

The facts already exist, spread over three writers: agentd (state, boot,
output), outboundd (tool calls, approvals, model spend) and apid (cancels).

## Decision

1. **One ordered history per run.** `agent_run_events` holds
   `(run_id, seq, type, data, created_at)` and is append-only.
   `agent_run_timelines` holds each run's last `seq`. Every writer goes
   through the SQL function `append_agent_run_event`, which takes the
   timeline row's lock, so `seq` starts at 1, has no gaps, and commits in
   order. A reader that continues after the last `seq` it saw misses
   nothing.
2. **State changes come from a trigger on `agent_runs`.** About ten
   statements move a run, in two daemons, and releases N and N-1 run side by
   side. A trigger covers all of them in the same transaction as the change.
   A run going back to the queue adds no event, and only its first start is
   recorded, so a run that cannot be placed does not fill its timeline.
3. **Every other event is best effort.** outboundd adds `tool_started`,
   `tool_finished`, `tool_refused`, `approval_requested`, `approval_closed`,
   `tainted` and `model_call`; agentd adds `output` while it holds the run's
   lease. A failed write (2 s
   limit) changes no answer, budget or outcome. The spend and tool ledgers
   stay the source of truth.
4. **Metadata only.** An event never holds a prompt, a tool's arguments or
   result, a model's answer or output text; `output` carries a byte count.
   Recording content will be an opt-in of the agent version, with redaction,
   under an amendment.
5. **`GET /v1/agent-runs/{id}/events`** returns pages (`after`, `limit`). With
   `Accept: text/event-stream` it follows the run: the event ID is the `seq`,
   `Last-Event-ID` resumes (the later of it and `after` applies), and an `end` event closes the stream once the run
   has ended. apid polls the table each second instead of listening, so any
   apid serves any run. A stream lasts 5 minutes, and reconnecting checks the
   key again.
6. **`GET /v1/agent-runs/{id}` gains `usage`**: model spend and cap, model and
   tool calls, boot time and peak memory.

The route belongs to the internal `agents` capability, like the other run
routes.

## Limits

| Limit (`pkg/api/limits.go`) | Value |
|---|---|
| `AgentRunTimelineEventsMax` | 50,000 events per run; later tool, model and output events are counted in `dropped`, state changes are kept |
| `AgentRunEventStreamsPerAccount` | 0 / 5 / 20 / 50 per apid, by plan |
| `AgentRunOutputEventSec` | one `output` event per 10 s at most |
| `AgentRunEventStreamPollSec`, `AgentRunEventStreamMaxSec` | 1 s, 300 s |
| `AgentOutputRetentionDays` | timelines are deleted 7 / 30 / 90 days after the run ends (a plan without agents keeps them a day) |

One event's `data` is at most 4 KiB.

## Consequences

- A tool call costs two more small writes on the control-plane database, and
  a model call one.
- A gateway event can commit just after the run ends. A follower that already
  received `end` does not see it; a later page read does.
- `output` is recorded when output arrives, so a run that writes a little and
  goes quiet reports the rest at its next output or at its end.
- agentd prunes hourly in its own loop, one replica at a time, in
  transactions of at most `AgentRunTimelinePruneBatch` (5,000) events.
- `AgentOutputRetentionDays` now applies to timelines. Stored outputs are
  still not deleted by it; that gap predates this ADR.

## Rejected

- **Deriving the timeline at read time from the existing tables.** They keep
  totals and refusals, not each call, and have no common order.
- **`NOTIFY` for followers.** It adds a listener per apid for a delay users do
  not notice; the poll reads an indexed range.
