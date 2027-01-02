# ADR-20261227160000 · Longer agent runs, tools in the customer's code, and tested prompt fixes

- **Status:** proposed (owner decisions 2026-12-27: the run lengths of §1, webhook and polling in §2, test first under a small cap in §3)
- **Date:** 2026-12-27
- **Extends:** ADR-20261027090010 (agent runs), ADR-20261027090016 (capability gateway), ADR-20261224201600 §4 (failure insights)
- **Amended:** 2027-01-02 (amendment 1: one second try)

## Context

Three gaps showed when hosted agents were compared with AWS Bedrock AgentCore. A
run lasts at most an hour, where AgentCore allows eight. A tool that lives in the
customer's own code needs a public MCP server. And an explained failure ends with
a suggested prompt that somebody has to copy, try and hope for.

## Decision

### 1. Runs of up to 15 minutes, 2 hours and 8 hours

1. `AgentRunTimeoutMaxSec` becomes 900 / 7,200 / 28,800 seconds for Hobby, Pro and
   Scale. `AgentRunTimeoutShortMaxSec` keeps the old 300 / 1,800 / 3,600.
2. apid accepts the longer timeouts only with `FAAS_AGENT_LONG_RUNS=1`
   (`faas_agent_long_runs`, off). A version accepted while it was on keeps its
   timeout, because every other part takes the longer one without a switch.
3. A version without a timeout gets the default, which is at most the plan's
   longest. On Hobby it grows from 300 to 600 seconds with the switch.
4. A run still dies with its VM's machine. A longer run is more likely to meet a
   daemon restart, so turn on run hand-over (ADR-20261225190100) first. A vmmd
   restart ends runs that its VM adoption does not cover.
5. `WorkflowAgentStepDefaultTimeout` grows from 90 minutes to 12 hours, so a
   workflow waits for the longest run and its queue.

### 2. Tools the customer's own code runs

1. A version declares `capability_policy.caller_tools`: name, description, JSON
   Schema for the arguments, `read_only`, `trusted`, `mode` and `timeout_sec`. The
   run sees each as a normal MCP tool.
2. A call is written to `agent_run_caller_calls`, and the signed account webhook
   `agent_run.tool_call_requested` is queued in the same transaction. outboundd
   holds the call. An account without a public address polls
   `GET /v1/agent-tool-calls` instead.
3. The account answers once, with `POST /v1/agent-runs/{id}/tool-calls/{call_id}`.
   apid writes the answer, and outboundd takes it. When the call closes, a trigger
   removes the answer and the arguments, also from the stored webhook delivery, so a
   later attempt of that webhook has `arguments_omitted`. A call whose outboundd was
   killed is closed by agentd's sweep, a minute after its expiry or when its run ends.
   Until then the API still accepts an answer that no agent will read.
4. A call waits 5 minutes unless the tool says otherwise, at most 30, and never past
   the run's deadline. That deadline counts only the credit that approvals have earned
   so far, because a caller tool's wait earns none. The run is then told that nobody answered and that the call
   may still have run. The wait is a silent relay connection, so a run that pauses
   during model calls pauses here too.
5. Arguments over 16 KiB are left out of the webhook, which says so; the API has
   them.
6. A tool that is not `read_only` acts. It follows the rules of a connection's tool:
   it waits for approval once the run has read outside content, and its own results
   count as outside content unless it is `trusted`.
7. The switch is `faas_agent_caller_tools` (off), for apid and outboundd.

### 3. A suggested prompt is tested, then proposed

1. `POST /v1/agents/{agent}/failures/{group}/fixes` tests the prompt that the
   group's newest explanation suggested. It replays up to 5 of the group's runs and
   up to 5 recent successful ones, in turn, one at a time. A run that failed for a
   reason no prompt changes, such as a delivery or a lost machine, is left out: its
   replay would seem to fix it. So are the members of a fan-out, which all have one
   input. A fix that could not be applied, because the agent has a newer version, is
   refused before it costs anything.
2. A replay is a run of the hidden agent of dev runs. It has only the tools that
   read, delivers nothing and keeps nothing. It counts as an agent run, and the
   customer's integration pays for its model calls.
3. All replays share one cap, $2 unless the request names another, at most $20. The
   last one gets what is left. A replay that stopped at that smaller cap says
   nothing about the prompt and is not judged.
4. A prompt goes on only if it fixed more runs than it broke. A changed result of a
   successful run is reported and does not stop it: only a person can say which one
   is right. When no failed run could be judged, the fix ends as `failed` with the
   reason, and not as `rejected`.
5. An agent that an app manages gets a **draft pull request** that changes its prompt
   file. The file must be named by a `gregale.yaml` on the production branch and
   still hold exactly the prompt that was tested. Any other agent gets a draft,
   which `…/fixes/{id}/apply` makes the next version. apply refuses when the agent
   has a newer version.
6. The suggestion must use the same `{{...}}` values as the prompt. It can change
   nothing else: no tool, budget, integration or `taint_mode`.
7. The pull request has the test results and not the explanation, because an
   explanation can quote what a run read and more people may read the repository.
   It says when outside content may have shaped the prompt.

The routes are behind the internal capability `agent-insights`.

| Limit (`pkg/api/limits.go`) | Value |
|---|---|
| `AgentPolicyCallerToolsMax`, `AgentCallerToolCallsPendingMax` | 32 tools per version, 16 calls waiting per run |
| `AgentCallerToolTimeoutDefaultSec`, `…MaxSec` | 300 and 1,800 |
| `AgentCallerToolArgumentsMaxBytes`, `AgentCallerToolAnswerMaxBytes` | 64 KiB and 256 KiB |
| `AgentPromptFixesPerDay` | 0 / 2 / 10 / 50 by plan |
| `AgentPromptFixReplaysPerKind` | 5 |
| `AgentPromptFixMaxSec`, `AgentPromptFixOpenMaxSec` | 24 hours for the tests, 6 more to reach GitHub |
| `AgentPromptFixBudgetDefaultMillicents`, `…MaxMillicents` | $2 and $20 |

## Rollout

1. Release with every switch off. The migrations only widen checks and add tables.
2. Longer runs: on the reference hosts, one 2-hour and one 8-hour run, with an agentd
   and an outboundd restart in between. Then the switch.
3. Caller tools: one run that is answered by webhook and one by polling.
4. Prompt fixes: with `agent-insights`, one fix that opens a pull request.

## Rejected

- **A tunnel or socket for caller tools.** It is faster per call, but the customer has
  to keep a process connected, and Gregale has to know which one is alive.
- **Opening the pull request without a test.** The owner chose test results first.
- **Replaying with acting tools and fake answers.** The agent would be judged on
  answers that nobody checked.
- **Applying a prompt by itself after good replays.** Ten runs are too few, and
  outside content can have shaped the prompt.

## Amendment 1 (2027-01-02): one second try

The first trials with a real model ended with a good diagnosis and a rejected
prompt: it told the agent to write "exactly these fields" and so dropped one that
successful runs had. The replays showed that, and nobody read them.

1. When the tests speak against the first prompt (none of the failed runs was
   fixed, or as many successful ones broke), one more explanation reads the
   agent's prompt, the one that was tried, every verdict, the results that
   differ and the last events of up to `AgentInsightSamplesMax` failed replays. It
   may suggest a second prompt, which is tested on the same runs by the same rules.
2. Everything stays under the fix's one cap. The second try needs
   `AgentPromptFixRetryMinMillicents` ($0.20) left. Its explanation may spend at
   most half of what is left, and never more than any explanation.
3. There is no third try. Each more prompt fitted to the same ten runs says less
   about the next run.
4. It is a normal explanation: without tools, with the integration of the first,
   listed with the others, counted by `AgentInsightExplanationsPerDay`, and its
   input is deleted when it ends. At that limit there is no second try.
5. A fix that ends as `rejected` says whether there was a second try, and if not,
   why. The fix shows both prompts, and each replay its `attempt`. The pull request
   says that its prompt is the second one and counts only that one's tests.
6. A prompt whose failed runs could not be judged is still `failed` without a
   second try: there is nothing to learn from.
