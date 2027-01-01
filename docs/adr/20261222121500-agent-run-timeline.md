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

## Amendment 1 (2026-12-22): a version can record content

Metadata shows that a run went wrong, not why. The owner approved full content
as an opt-in of the agent version.

1. **`record_content` on an agent version**, off by default. The SQL function
   `append_agent_run_event_content` checks the run's version itself, so no
   writer can record a run that did not opt in.
2. **What is kept**, in `agent_run_event_contents`, beside the event it belongs
   to: a tool call's arguments and result, a model call's new messages and
   answer, and the text the harness printed. A harness resends its whole
   conversation with every call, so a model call keeps only the messages since
   the model's last answer. System prompts, tool declarations, thinking, pictures and
   files are left out.
3. **Always redacted, before it is bounded** (`pkg/agentcontent`): credentials
   by `pkg/redact`'s rules, and emails, cards and IBANs by ADR-997's detectors.
   JSON is redacted value by value. IP addresses and phone numbers stay. It
   cannot be switched off, and it is best effort.
4. **Read one event at a time**: `GET /v1/agent-runs/{id}/events/{seq}/content`,
   with the run's read scope, as the log tail has. The timeline only says
   `has_content`, so following a run stays light.
5. **Stored in Postgres in plain form**, as the run's prompt, result and log
   tail are, and deleted after `AgentRunContentRetentionDays` (7) on every plan.

| Limit (`pkg/api/limits.go`) | Value |
|---|---|
| `AgentRunContentPartMaxBytes` | 32 KiB for each side of an event |
| `AgentRunContentRunMaxBytes` | 4 MiB per run |
| `AgentRunContentDayMaxBytes` | 0 / 32 MiB / 256 MiB / 1 GiB held by an account's runs of the last 24 hours, by plan, before a further run starts recording |
| `AgentRunContentCaptureMaxBytes` | 1 MiB of a model's response read to find its answer |

Past a limit events continue without content and `content_dropped` counts them.
The daily limit is checked when a run records its first content, so runs already
recording can pass it by at most one run's limit each.

Consequences: a model answer served from the AI cache makes no `model_call`
event, so it has no content either. A run's output waits for the end of its line
before it is recorded, so a secret is seen whole.

Rejected: recording on every run with an opt-out (content can hold a customer's
personal data), and content inside the event (a follower would receive it all).

## Amendment 2 (2026-12-26): a model call names the tools around it

The timeline showed the tool calls that go through Gregale. A harness runs most
of its tools, such as shell commands and file edits, inside the run's own
machine, so the trace of a coding agent was mostly gaps.

1. **The gateway reads the harness's tools from the model calls.** An answer
   names each tool call with an ID, and the harness's next request returns the
   result under that ID. `model_call` events carry both: `tool_calls` (`id`,
   `name`) and `tool_results` (`id`, `error`). A reader links them, so the
   timeline is a tree without a parent column, any outboundd replica can write
   any event, and the guest does not change.
2. **More about the call itself:** `duration_ms`, `first_byte_ms`,
   `cached_input_tokens`, and `thread`, which tells a run's conversations apart.
   It is a digest of the conversation's first user message, salted with the run.
3. **An answer from Gregale's response cache is a `model_call` too**, with
   `cached` and no tokens or cost. This replaces the consequence noted in
   amendment 1. The run's `usage` still counts provider calls only.
4. **Still metadata.** Arguments and results stay in recorded content. A tool's
   name is kept, as the AI request log already does.

Limits: 16 calls and 16 results per event (`OutboundAIToolCallsPerResponseMax`),
IDs of 48 bytes, so an event stays under 4 KiB. A tool's time is an upper bound,
because the gateway sees only the model calls around it. The Chat, Responses and
Gemini formats do not mark a failed tool. A request too large to buffer has no
results or thread.

No migration: `data` has no fixed fields, and readers ignore those they do not
know. outboundd alone writes them.

Rejected: events from guest-init (it sees processes, not the harness's tools,
and would need a release of every node), and hooks inside each harness (they
differ, and an image of the customer's own has none).

5. **A run is one OpenTelemetry trace.** `pkg/agenttrace` builds spans from the
   run and its timeline, with the GenAI conventions' names. The trace ID is the
   run's UUID and span IDs are digests of the step, so nothing new is stored and
   an export can be repeated. `gregale agent run trace --otlp` prints it as
   OTLP/JSON. Amendment 4 sends finished runs by itself.

## Amendment 3 (2026-12-26): statistics of an agent's versions

`GET /v1/agents/{agent}/stats` and `gregale agent stats` compare an agent's
versions: runs, successes, failures, model spend, median and p95 time, and each
tool's calls and failures.

1. **Read when asked, from the runs and timelines.** Nothing is aggregated in
   advance. The read is bounded instead: 90 days, the latest 5,000 finished
   runs, and for tools the timelines of the latest 100 (`AgentStats*` in
   `pkg/api/limits.go`).
2. **A failure is one the agent caused**, by the rule release tests and
   rollouts use. Cancelled runs and those Gregale ended count as runs alone.
3. **Tools need timelines**, which are deleted 7 / 30 / 90 days after a run ends.
   Before amendment 2 a timeline has no harness tools.

Rejected: a rollup table, until an agent has enough runs for the read to be
slow, and writing runs to product analytics, which is the customer's own data
about their users and has its own quota.

## Amendment 4 (2026-12-27): finished runs go to the customer's tracing tool

The owner decided on 2026-12-27: Hobby, Pro and Scale; ready-made setups for
common tools and any public HTTPS endpoint; the credential is an existing
Gregale secret; steps only, with recorded text as an opt-in.

1. **An account has telemetry destinations.** `/v1/agent-telemetry` and
   `gregale agent telemetry` create, change and delete them. A preset fills in the
   endpoint, region and headers of Braintrust, Grafana Cloud, Honeycomb,
   Langfuse or LangSmith. Any other OTLP/HTTP receiver is added by its URL.
2. **The credential is a secret group's value**, named as `GROUP/KEY`, because
   an agent belongs to an account and an app's secret does not. The destination
   never holds it. secretd opens it for each delivery, through
   `OpenA2ACredential` and apid's `a2a-credentials` leaf: sending an account's
   own secret to an outside endpoint it chose is the act that RPC exists for. A
   rotated value is used by the next delivery.
3. **A trigger on `agent_runs` queues a run when it ends**, once per enabled
   destination, so every writer that ends a run is covered. The run waits 15 s,
   because the gateway's last events can commit just after the end. Runs that
   ended before a destination existed are not sent.
4. **apid sends.** Any replica claims a due destination under a 5-minute lease,
   sends each run as gzip OTLP protobuf through the egress-guarded client, and
   settles. It follows no redirect, which would carry the credential to another
   host. 400, 413, 422 and rejected spans drop the run and count it. Everything
   else is retried each minute, and every 5 minutes after 10 minutes of failure.
5. **At least once.** A lease that ends early sends a run again, with the same
   trace and span IDs as amendment 2's export.
6. **Content needs two choices:** the version records it (amendment 1) and the
   destination asks for it. It is the redacted, shortened copy. Once sent,
   Gregale's 7-day deletion does not reach it.

| Limit (`pkg/api/limits.go`) | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| Destinations (`AgentTelemetryDestinationsMax`) | 0 | 1 | 3 | 10 |

On every plan a run waits at most 24 hours, an export reads 5,000 events of a
run, and a request holds 512 spans or 1 MiB.

Rollout: release the migration and apid, turn on secretd's
`faas_a2a_group_credentials_enabled` (without it only destinations with no
secret work), then `FAAS_AGENT_TELEMETRY=1` on apid. Rollback: unset the
switch. Queued runs then wait and are not sent. The trigger keeps queueing for
existing destinations, and nothing expires while apid's sender is off, so
set `enabled = false` on them in SQL for a long rollback.

Rejected: sending from outboundd (it does not see a run end, and holds no
secret group credentials), a queue row written by each code path that ends a
run (one would be missed), and a credential sealed in the destination itself (a
second place to rotate).

## Amendment 5 (2026-12-28): a run that loops is marked, and may be stopped

An agent that repeats one failing step spends its whole budget and time and then
fails with nothing to show. The owner decided on 2026-12-28 that a loop is shown
and can alert, and that stopping the run is an opt-in of the agent version.

1. **A loop is the same tool calls with the same results, 5 times in a row.** A
   cycle has 1 to 4 calls. Arguments are compared as JSON, whatever the order of
   their keys. Times and durations in a result are ignored, because a failing
   test prints its own. Any other difference is progress, so an agent that polls
   a changing status does not loop.
2. **The gateway reads it from the model request.** A harness sends its whole
   conversation with each call, so the request already holds every call and its
   result, including those of tools inside the VM that no other part of Gregale
   sees. Nothing is kept between calls and no digest of an argument is stored.
   The search stops at a user message without tool results: what is before it
   belongs to another request, such as the run this one continues.
3. **`agent_run_loops` holds one row per run and tool** with the name and counts,
   and the timeline gets a `loop_detected` event when a row is new or stops the
   run.
4. **`loop_limit` on a version (5 to 100) stops the run.** The gateway answers 403
   `outbound_agent_run_loop` to the model call and to every later one of the run,
   as it does when the spend cap is reached, so the harness ends and its files
   are kept. A run that then does not succeed ends with `loop_stopped`. Without
   a limit, a failure to record a loop changes nothing.
5. **Two alert metrics** (ADR-045 amendment 4): `agent_run_loops` and
   `agent_run_spend_usd`.

Limits: `AgentRunLoopRepeatsMin`, `AgentRunLoopLimitMax`, `AgentRunLoopCallsMax`
in `pkg/api/limits.go`, the same on every plan.

Not seen: a loop of a harness that keeps its conversation at the provider
(OpenAI's `previous_response_id`), sends less than 5 repeats of history, or
changes the arguments a little each time.

Rejected: a digest of each call's arguments on the timeline, which would let
anyone who reads it test guesses of a secret; counting only the gateway's own
tools, which misses most of a coding agent's work; and stopping by default,
which would break agents that poll.

## Amendment 6 (2026-12-28): a run is linked to the requests it makes, and to the one that started it

A run's timeline ended at the tool call. What the call did inside the seller's
own app was in another place, and nothing said which request had started a run.

1. **Calls to the account's own apps join the run's trace.** The gateway sends
   `traceparent` with the run's trace ID (its UUID, amendment 2) and the span of
   the tool call. The trace lookup already joins requests, logs, spans and
   invocations by trace ID, so nothing else has to change on the app's side.
2. **Only the account's own.** The header names the run, so it goes to a host
   that is a verified custom domain or the default hostname of one of the
   account's apps, and to an MCP server the seller connects with their own
   credential, which already gets the run's ID. `web_fetch` decides again at
   each redirect. A host that cannot be checked gets no header. Pages a browser
   or sandbox session loads are not covered: they leave from the session's VM.
3. **`agent_run_callers` keeps the caller's trace context** when a run is started
   over the API with a valid `traceparent`. IDs only. The run shows it as
   `caller`, and its OpenTelemetry export has a span link to it.
4. **The trace lookup lists runs** (`agent_runs`): the run whose own trace it is,
   and the runs its requests started.

The run keeps its own trace ID instead of continuing the caller's: a request may
start many runs, a run may outlive its request by hours, and exports already
sent use the run's ID.

## Amendment 7 (2026-12-28): runs have scores

A run that succeeded may still have given a wrong answer, and nothing recorded
that. The owner decided that both the seller's code and the seller's end users
can score a run.

1. **A score is a number from 0 to 1 with a name**, and optionally a comment and
   a rater, which is the seller's own ID. A run has one score per name, source
   and rater; a new one replaces it. One scale lets every score be averaged.
2. **Two sources, never mixed up.** `api` is a caller with a key. `user` is a web
   page's visitor. A visitor cannot write or read a score of the other source.
3. **A visitor needs a token** (`gsc_…`) that the seller's server creates for one
   run, name and rater. Only its hash is stored. It lasts 24 hours, at most 30
   days, and works only from its web origins. `PUT /v1/agent-score` sets that one
   score and `GET` reads it back. Both say nothing else of the run or account,
   and are paced per token like conversation tokens.
4. **Comments are treated as recorded content**: redacted before they are stored
   and cleared after the plan's output retention. Values stay as long as the run.
5. **Used where runs are compared**: each version's average per name in the
   statistics, and `score_below` in the run list. A run's own scores are averaged
   first, so a run with many votes counts once.

Off until the platform flag `agent_run_scores` is on for the account. Limits:
`AgentRunScore*` in `pkg/api/limits.go`.

Rejected: a public link without a token, which lets anyone who learns a run's ID
vote; and free text labels, which cannot be averaged or compared.

## Amendment 8 (2026-12-29): a model grades a sample of runs

Scores need someone to give them, and most runs get none. The owner decided that
a model the account chooses grades a sample of runs, and that Gregale acts on the
grades: an alert, and a gradual rollout that goes back.

1. **`scoring` on an agent version**, off by default: `model`, `provider` (one of
   the version's own integrations), 1 to 5 `criteria` (a score name and a rubric),
   `sample` (percent of succeeded runs, 10 by default) and a required monthly
   budget. Dev and test runs are not graded.
2. **Queued with the run's end, graded in outboundd**, like agent memory
   (ADR-20261224201500): one leased row per run in `agent_run_gradings`, one call
   to the account's own integration under the caller `agent_scoring`. A grader
   agent run was the first design. It would start a VM for every grade and show
   up among the customer's runs, for a task that needs one model call.
3. **What the model reads** (owner decision): the version's instructions, the
   run's prompt and inputs, and its result or reply; the steps between only when
   the version records content. In a rollout both versions must record it, or the
   grades would compare different evidence. Of a fan-out these are the winner's
   steps. Deleting a conversation erases the reasons given for its runs.
4. **A grade is a score with source `auto`**, so statistics, `score_below` and
   alerts use it without a second system. A key or a visitor cannot write that
   source.
5. **Two limits.** `AgentScoringRunsPerDay` (0/50/500/5 000 per account) bounds
   our work, and the monthly budget bounds the customer's bill. An account has
   one run leased at a time, held by an advisory lock while it is claimed, so the
   budget is exceeded by about one call. Accounts take turns, `AgentScoringWorkers`
   at once in each outboundd, and a run whose call failed waits
   `AgentScoringRetrySec` without holding up the others. A model
   without a price is refused, because no budget could hold it.
   `agent_scoring_days` counts both apart from the runs. `GET
   /v1/agents/{agent}/scoring` shows them, and why runs were not graded.
6. **Rollouts** (ADR-20261223120000 §11) gain `max_score_drop`. While one runs,
   every run of both versions is graded by the new version's scoring: the same
   rubric on the same days is the only fair comparison. The version goes back when
   the average of any criterion fell by more than the drop, with at least
   `AgentRolloutScoreRunsMin` graded runs on each side. The version does not take
   all runs while grades of the runs that decided it are due, for at most
   `AgentScoringSettleSec`; runs that end later extend nothing. Without
   enough grades, scores decide nothing: a missing grade must not block a release.
7. **Alert `agent_run_score_avg`**: the average of the runs scored in the window,
   of every source, `lt` or `lte`, silent below `AgentRunScoreAlertRunsMin` runs.

**Security.** Run content may tell the grader what to answer. The prompt marks it
as data and the grader has no tools, so the worst result is a wrong score. That is
why a grade never starts, stops or changes a run by itself; only an agent that
sets `max_score_drop` lets grades choose between two versions its owner released.
Reasons are redacted before they are stored and expire like other comments.

Off until `faas_agent_scoring` (`FAAS_OUTBOUND_AGENT_SCORING`) and the platform
flag `agent_auto_scoring` are on, with `agent_run_scores`. While outboundd's switch
is off, queued runs end as `expired` once it is on again.

Rejected: grading failed runs, whose failure is already counted; and a fixed
Gregale model at our cost, which reads customer content the customer did not send
there.

## Amendment 9 (2027-01-01): runs are found by what happened in them, and shown by day

Owner request 2027-01-01.

1. `GET /v1/agent-runs` and `GET /v1/agent-traces` take `tool`, `model`,
   `min_cost_millicents`, `min_duration_ms`, `since`, `until`, `looped`, and `q`
   for text, beside `score_below`; runs also `version`. All that are given must
   match. A run with several tries matches by what any of them did.
2. **Text search reads what is stored**: a run's prompt, inputs, result and recorded
   content, for as long as each is kept. It is not an index. An index over
   customer text would hold words after the text itself expired, and would cost
   every run a write for a search that few make. Instead a search runs read-only
   under `AgentTraceSearchTimeout` and answers 422 with what to narrow when it
   does not finish.
3. `GET /v1/agents/{agent}/stats?daily=true` and `GET /v1/agent-trace-stats?agent=`
   add totals by UTC day, over the latest `AgentStatsDailyRunsMax`. When that bound
   cuts a day, the day is left out instead of shown too low.

## Amendment 10 (2027-01-01): the grader is checked against people

Owner request 2027-01-01. A grade is only useful when it says what a person would.

1. `GET /v1/agents/{agent}/scoring` and `GET /v1/agent-trace-scoring` compare, per
   criterion, the model's grades with the scores that people gave the same runs
   under the same name in the last `AgentGradeAgreementDays`: how many agree
   within `AgentGradeNear`, both averages, the mean difference and the runs
   furthest apart.
2. Only grades of the model and criteria in use count. After a new rubric the
   comparison starts again; another budget, sample or provider keeps it.
3. The answer lists some graded runs that nobody scored. Gregale makes no
   judgment of its own: it does not correct grades or turn grading off.

Rejected: a correlation coefficient. With the few runs that people score it jumps
with each one, and it calls a model good that is always 0.3 too kind.
