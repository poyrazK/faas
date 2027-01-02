# Give a hosted agent run tools

A hosted agent run (a Codex, Claude Code or OpenCode preset, or your own
harness image) reaches its models through Gregale. It can also call tools:
read a web page, drive a browser, run commands in a sandbox, or use a Linux
desktop. Each tool runs outside the run's microVM, and no credential
enters the VM. A version's **capability policy** decides which tools its
runs get.

## The tools

| Tool | What it does | Sensitive |
|---|---|---|
| `web_fetch` | Fetch a URL and return its text | No |
| `gregale_browse` | Load a page in a headless browser, running its JavaScript, and return its title and text | No |
| `gregale_browser` | Drive a browser session, one action per call: open, navigate, click, type, select, press, scroll, wait, snapshot, tabs, network and console, close | Yes |
| `gregale_sandbox` | Open a sandbox session, run commands, read, write and list files, close | Yes |
| `gregale_desktop` | Use a Linux desktop: screenshots come back as pictures, plus mouse, keyboard, windows and accessibility tree | Yes |

A sensitive tool can send or submit something on the run's behalf. A run
treats page text and screen content as untrusted data, not instructions.

The harness finds the tools on the MCP server at `$GREGALE_OUTBOUND_URL/mcp`.
The presets are already configured to use it. Your own harness reads the
same variable. A run is offered only the tools its policy allows, and only
those Gregale has switched on for your account.

A turn of a [conversation](agent-conversations.md#when-the-agent-asks-a-question)
also has `gregale_ask_user`, which asks the user a question. You do not name it in
the policy, and it does not count against `tool_calls`.

## The default for presets

A new preset agent whose first version has no `capability_policy` gets the
reviewed default, read-only web. Each tool in it is allowed, and runs make
at most 100 tool calls:

```json
{"tools": [
  {"name": "web_fetch", "mode": "allow"},
  {"name": "gregale_browse", "mode": "allow"}
],
 "budgets": {"tool_calls": 100}}
```

The default lists only the tools Gregale has switched on for agent runs.
While none are on, there is no default and a run reaches only its models.

The default is saved in the version, so reading the version shows it. Send
your own `capability_policy` to change it. Send `"capability_policy": {}`
for a run that reaches only its models. A preset version without a policy
reads back as `"capability_policy": {}`. An agent built from your own image
gets no default: without a policy it reaches only its models.

A new version that has no `capability_policy` keeps the latest version's
policy, so changing a prompt never changes which tools a run gets. Name a
policy in the new version to change them.

## Set a policy

Give each tool a mode:

- `allow`: the run calls it freely, within its budget;
- `approve`: each call waits until you approve or deny it;
- `deny`: the run is not offered the tool. Leaving a tool out of the policy
  has the same effect.

```json
"capability_policy": {
  "tools": [
    {"name": "gregale_browse", "mode": "allow"},
    {"name": "gregale_browser", "mode": "approve"},
    {"name": "gregale_sandbox", "mode": "approve"}
  ],
  "budgets": {"tool_calls": 200}
}
```

## Decide by a call's arguments

A rule changes a tool's mode for the calls whose arguments match. This agent refunds
up to $50 alone, asks you up to $500, and never goes above that. In one run it
refunds at most $200 in total.

```json
"capability_policy": {
  "caller_tools": [{"name": "refund", "description": "Refunds an order.", "mode": "approve"}],
  "rules": [
    {"tool": "refund", "when": [{"argument": "amount", "op": "at_most", "value": 50}], "mode": "allow"},
    {"tool": "refund", "when": [{"argument": "amount", "op": "more_than", "value": 500}], "mode": "deny",
     "reason": "refunds over $500 are made by hand"}
  ],
  "limits": [{"tool": "refund", "sum": {"argument": "amount", "max": 200}, "over": "approve"}]
}
```

- **Conditions.** All conditions of a rule must match. `op` is `equals`, `not_equals`,
  `in`, `not_in`, `less_than`, `at_most`, `more_than`, `at_least`, `starts_with`,
  `ends_with`, `contains` or `present`. Text must match exactly, including upper and
  lower case. Write `customer.country` for an argument inside another one.
- **Several rules.** The strictest matching rule decides. If none matches, the tool
  keeps its own mode.
- **Lists.** When the argument is a list, an `allow` rule needs every entry to match.
  Other rules need one.
- **Calls that cannot be checked.** If the argument is missing or is not what the rule
  expects, the call waits for your approval.
- **Limits.** `calls` bounds the number of calls in one run, and `sum` the total of one
  number argument. A call past the limit is refused, or waits for you with
  `"over": "approve"`. A call counts even if the tool then fails. A rewound or
  continued run counts from zero.

Do not use `starts_with` on an address without its host's end: `https://shop.example`
also matches `https://shop.example.evil.com`. Write `https://shop.example/`.

Try your rules before you deploy them:

```sh
gregale agent rule check support --tool refund --args '{"amount": 70}'
gregale agent rule check support --runs 20
```

The second command shows what the rules in your `gregale.yaml` would have done with the
calls of the last 20 runs. It can check a call only if the run recorded its arguments
(`record_content`). After a call without them, it cannot tell whether a `sum` was passed.

In a test case or a replay nobody can approve, so a call that would wait is refused.

## After a run reads outside content

A web page can contain instructions aimed at your agent. Once a run has read
content someone outside may have written, its sensitive tools stop acting on
their own, even in `allow` mode:

- it can still read: snapshots, screenshots, scrolling, files in a sandbox,
  `web_fetch` and `gregale_browse`;
- a call that acts, such as a click, typed text, a navigation, a sandbox
  command, or opening a browser session that accepts every dialog, waits for
  your approval.

A run counts as having read outside content after any web, browser or
desktop result, or after it opens a sandbox with `network: web`. A run
started on a GitHub issue or pull request counts from the start. So does
one you create with `"input_untrusted": true`; set that when the prompt or
inputs come from people you do not trust.

Two policy fields change this:

- `"taint_mode": "deny"` refuses those calls instead of asking you. Use it
  when nobody is there to approve.
- `"sensitive": ["web_fetch"]` puts more tools under the same rule, for every
  call.

An approval's `reason` says why it waits: `policy` for a tool in `approve`
mode, `taint` for this rule, and `rule` or `limit` when a
[rule or limit](#decide-by-a-calls-arguments) holds the call; `detail` then says which.
A rule that allows a call does not lift the hold described here.

This limits what an injected instruction can do. It does not detect one, and
a run can still put data in the address of a page it opens.

## Let your own code answer a tool

A `caller_tools` entry is a tool that your code runs, so it needs no MCP server:

```json
"capability_policy": {
  "caller_tools": [{
    "name": "find_order",
    "description": "Finds an order by its number.",
    "input_schema": {"type": "object", "required": ["id"], "properties": {"id": {"type": "integer"}}},
    "read_only": true,
    "timeout_sec": 60
  }]
}
```

When the agent calls it, the run waits and Gregale sends the signed webhook
`agent_run.tool_call_requested` to your account webhooks that listen for it:

```json
{"call_id": "CALL_ID", "run_id": "RUN_ID", "agent_id": "AGENT_ID", "tool": "find_order",
 "arguments": {"id": 7}, "tainted": false, "expires_at": "2026-12-27T12:05:00Z"}
```

Post the answer once:

```sh
curl -X POST "$API/v1/agent-runs/RUN_ID/tool-calls/CALL_ID" \
  -H "Authorization: Bearer $TOKEN" -d '{"content": "Order 7 has shipped."}'
```

Send `"is_error": true` when the call failed; the agent reads `content` as the reason.
If your code has no public address, poll `GET /v1/agent-tool-calls`, which lists every
call that waits.

- **Check the arguments.** The agent chose them, and content it read can have misled
  it. `tainted` is true when the run has read outside content.
- **Expect a call twice.** A webhook can arrive more than once. Use `call_id` to act
  once. A second answer gets `409 agent_run_tool_call_closed`.
- **Answer in time.** A call waits 5 minutes, or `timeout_sec` up to 30 minutes, and
  never past the run's deadline. After that the agent is told that nobody answered.
- **Sizes.** Arguments take up to 64 KiB. Above 16 KiB the webhook has
  `arguments_omitted`, and you read them from the API. An answer takes up to 256 KiB.
- **What is kept.** Gregale removes the arguments and the answer when the call ends. A
  webhook attempt after that has `arguments_omitted`.

A tool that is not `read_only` can act, so it waits for your approval after the run has
read outside content. Its results count as outside content unless you set `trusted`.
Set `mode` to `approve` to approve every call. A run has at most 16 calls waiting.

## Call your internal apps

A run can call your internal apps and services of your own network. Any code in the run
can do it: a script, an SDK, or `curl`. Nothing needs a public URL or a token.

1. Let agents call the app. Use `none` to stop:

   ```sh
   gregale app orders --agent-callers production
   ```

2. Name the app in the agent's version:

   ```json
   "capability_policy": {
     "private": {
       "apps": [{"app": "orders", "trusted": true},
                {"app": "reviews", "environment": "staging", "read_only": true}],
       "connectors": [{"connector": "office", "services": ["orders-db"], "read_only": true}]
     }
   }
   ```

3. Call it from the run: `http://orders.internal`, `http://reviews.staging.internal`, or
   `orders-db.office.connector.internal` on any TCP port. An agent preset's model is told
   these names.

A parked app wakes for the call. The app sees the run's ID in `X-Faas-Caller-Agent-Run`
and the agent's name in `X-Faas-Caller-Agent`. Gregale removes these headers from
everybody else, so the app can trust them. A connector is the one that
[sandboxes use](sandbox-private-calls.md#reach-your-own-network).

These calls never wait for your approval. Gregale makes them or refuses them:

- **`read_only`** allows only `GET`, `HEAD` and `OPTIONS`.
- **After outside content, a run only reads.** Once it has read
  [something an outsider may have written](#after-a-run-reads-outside-content), a `POST` to
  any app is refused. An open connection that could change something is closed within
  5 seconds.
- **`trusted`** says that no outsider writes what the app returns. Without it, the app's
  answers are outside content: the run can read the app and then change nothing. Set it
  for an app the agent reads first and changes later. Leave it out for customer messages,
  reviews and tickets.
- **A connector** needs `read_only`, `trusted` or both, because Gregale cannot see what a
  database connection does. Say `read_only` only if the service itself refuses changes,
  such as a database user that can only read.

A refused call gets `403 agent_private_denied`, and `detail` says why. A run that has made a
call that could change something is not started again when its machine is lost.

Test cases and replays only read: every app is `read_only`, and connectors that are not
are closed. Runs for your platform's customers have no private access. An organization's
shared apps cannot be named.

Gregale does not stop a leak. A run that can open web pages can put an internal answer
into an address. An app that changes something on `GET` is not protected.

## Approve a call

While a call in `approve` mode waits, the run's microVM is paused and the
paused seconds are not billed. This does not apply to a version that
sets `pause_during_model_calls: false`: its wait is billed. List what is
waiting with `GET /v1/agent-runs/{id}/approvals`. Decide with
`POST /v1/agent-runs/{id}/approvals/{approval_id}` and a body of
`{"decision": "approve"}` or `{"decision": "deny"}`. An approval covers that
one call with exactly those arguments. A call nobody decides fails after an
hour (`AgentRunApprovalTimeoutSec`), or sooner at the run's deadline.

`arguments_summary` shows at most the first 2,048 bytes of the arguments.
`gregale agent run approval list` prints them below its table. When
`arguments_incomplete` is true, the call sends more than you can see.
Deny it unless you know what the rest is: content that misled the agent may
have put its instructions past the cut.

## Sessions a run opens

A browser, sandbox or desktop session a run opens belongs to that run. Only
that run can act on it, and it is closed when the run ends or is cancelled.
Each session counts against your plan's concurrent agent runs, the same as
a run.

What a run's tools leave out, compared with the same tools in the API and in
the hosted MCP server:

- no screenshots, PDFs or recordings as URLs (`gregale_desktop` returns its
  screenshots inline instead);
- no `credentials` for a sandbox, and no typed secrets on a desktop;
- no sandbox checkpoints, restores or forks;
- no extract or form actions in the browser, and no `request_help`, `steps`,
  `find_text` or `choose_file` on the desktop.

## Large results

When Gregale has switched this on, a result over 16 KiB is not returned whole.
The run gets the first 4 KiB, the last 1 KiB and an ID, and reads more with
`gregale_read_result`: a part from an offset, or the places that contain a
text. This keeps a long page out of every later model call, so the run costs
less. Browser and desktop results are always whole.

A run has `gregale_read_result` with any other tool, so you do not name it in
the policy, and reads do not count against `tool_calls`. Only the run that got
a result can read it, and only while it runs. Gregale keeps the result in
memory and may drop it early to make room; the run is then told so.

## Follow a run

`GET /v1/agent-runs/{id}/events` returns what the run has done so far, oldest
first: state changes, tool calls, approvals, model calls and how much output it
wrote. Continue with `after` set to the last page's `next_after`, until
`finished` is true. To follow a run live, ask for server-sent events:

```bash
curl -N -H "Authorization: Bearer $GREGALE_TOKEN" -H "Accept: text/event-stream" \
  https://api.gregale.dev/v1/agent-runs/$RUN_ID/events
```

An `end` event means the run is over. A stream closes after 5 minutes;
reconnect with the last event's ID in `Last-Event-ID` and nothing is missed.

Events hold metadata only, such as the tool's name, how long a call took and
what a model call cost. They never hold prompts, tool arguments, results or
output text. `GET /v1/agent-runs/{id}` also returns `usage`, the run's totals:
model spend and cap, model and tool calls, boot time and peak memory.

The CLI reads the same timeline:

```bash
gregale agent run list --agent pr-triage --state failed
gregale agent run get "$RUN_ID"               # outcome, spend and calls
gregale agent run trace "$RUN_ID" --follow    # every step, until the run ends
```

To see a finished run in your own tracing tool, export it as one OpenTelemetry
trace. Its trace ID is the run ID without dashes, and exporting twice gives the
same spans:

```bash
gregale agent run trace "$RUN_ID" --otlp |
  curl -H "Content-Type: application/json" --data-binary @- "$OTLP_ENDPOINT/v1/traces"
```

The export has names, times, tokens and cost, and no recorded content.

### From a run to the requests it made

When a tool of the run calls one of your own apps, the request joins the run's
trace, so its logs, spans and database queries are one lookup away. This covers
`web_fetch` to an app's `gregale.dev` hostname or verified custom domain, and
the MCP servers you connect with a stored credential. `gregale agent run trace`
lists the requests, and `gregale debug trace` with the run ID without dashes
shows their logs and spans. No other site gets the header.

It works the other way too: when a request to your app starts a run with
`POST /v1/agents/{agent}/runs`, pass on its `traceparent` header. The run then
has it as `caller`, `gregale debug trace` of that request lists the run, and the
OpenTelemetry export links the two traces.

Agents read it over MCP with `gregale_list_agent_runs` and
`gregale_get_agent_run_trace`, in the opt-in `sandbox` toolset.

A tool call that goes through Gregale has events of its own. Tools the harness
runs inside its own machine, such as shell commands and file edits, are part of
the `model_call` events instead:

| Field of a `model_call` | Meaning |
|---|---|
| `duration_ms`, `first_byte_ms` | how long the call and its first byte took; the event's time is the call's end |
| `cached_input_tokens` | input the provider read from its prompt cache |
| `cached` | Gregale's response cache answered, at no cost |
| `tool_calls` | `id` and `name` of each tool the model called |
| `tool_results` | `id` of each result the harness sent back, with `error` when it marked the tool as failed |
| `thread` | calls with the same value belong to one conversation, so a subagent's calls stand apart |
| `loop` | the conversation ended in a [loop](#runs-that-loop) when it made this call: its `repeats` and `calls` |

A result has the ID of the call it answers. The tool ran between the two model
calls, which gives the longest it can have taken. At most 16 tools of each are
listed, Gemini results may have no ID, and only the Anthropic and Bedrock
formats mark failures. A harness that shortens its history starts a new `thread`.

### Model calls Gregale refused

A model call that Gregale refuses, mostly over a limit, never reaches the
provider. The timeline has a `model_call_refused` event for it, with the
`provider`, the `model` when it is known, and the `reason`, such as `daily_cost_limit` for the integration's
daily cost limit or `agent_run_budget` for the run's own cap. Most harnesses try
again and wait, so a run over a daily limit looks slow until it times out.
`gregale agent run get` shows how many calls were refused, and the API has
`usage.refused_model_calls`. When a [route](ai-gateway.md) goes on to its next
model, the refusal of the one before is not listed.

### Runs that loop

A run loops when it makes the same tool calls 5 times in a row and gets the same
results. A cycle of up to 4 different calls counts too, such as an edit, a test
and a revert. Gregale then adds a `loop_detected` event to the timeline, for the
tools inside the run's own machine as well:

| Field | Meaning |
|---|---|
| `tool` | the tool, or the last one of the cycle |
| `calls` | how many different calls the cycle has |
| `repeats` | how many times in a row it was made when the event was written |
| `thread` | the conversation it happened in |
| `stopped` | the version's `loop_limit` stopped the run |

A run is only marked. To stop it, set `loop_limit` on the agent version, from 5
to 100 repeats:

```yaml
agents:
  - name: pr-triage
    loop_limit: 20
```

Gregale then refuses the run's model calls, and a run that fails because of it
ends with `loop_stopped`. An agent that polls for something slow repeats its
calls on purpose: give it a higher limit, or none.

Times and durations in a result are ignored. Results that differ in any other
way are progress, not a loop. A new user message starts the count again. A loop
is not seen when the harness keeps its conversation at the model provider
instead of sending it with each call. Gregale compares the calls in memory and
stores the tool's name and the counts, never the arguments or results.

To hear about it, use the
[`agent_run_loops` alert](alerts.md#hosted-agent-failures-loops-spend-scores-and-missed-schedules).

### Send every run to your tracing tool

A telemetry destination receives each finished run as one OpenTelemetry trace,
within about a minute. Keep the tool's API key in a
[secret group](secret-groups.md) and name it as `GROUP/KEY`:

```bash
gregale secret-group create observability
printf 'HONEYCOMB_KEY=%s\n' "$HONEYCOMB_KEY" | gregale secret-group set observability --from-stdin
gregale agent telemetry create honeycomb --preset honeycomb --secret observability/HONEYCOMB_KEY
gregale agent telemetry list
```

| Preset | `--region` | `--project` | The secret |
|---|---|---|---|
| `braintrust` | `us` (default), `eu` | needed | API key |
| `grafana` | your stack's, such as `prod-us-east-0` | | `INSTANCE_ID:TOKEN` |
| `honeycomb` | `us` (default), `eu` | | ingest API key |
| `langfuse` | `eu` (default), `us`, `jp`, `hipaa` | the project ID | secret key (`sk-lf-…`) |
| `langsmith` | `us` (default), `eu`, `apac` | optional | API key |

Any other OTLP/HTTP receiver with a public HTTPS address works by its base URL,
to which Gregale adds `/v1/traces`. The secret is sent as a bearer token unless
`--auth` says `basic` or `header`:

```bash
gregale agent telemetry create collector --endpoint https://otel.example.com \
  --secret observability/OTEL_KEY --auth header --auth-header X-Api-Key
```

A destination receives steps, times, tokens and cost. With `--content` it also
receives [what a run read and wrote](#record-what-a-run-read-and-wrote), for
versions that record it. Gregale cannot delete what your tool has received.

Runs that finished before you added the destination are not sent. While the
endpoint fails, Gregale retries for 24 hours and `list` shows the last error. A
run the endpoint refuses is dropped and counted. A run can arrive twice, with
the same trace and span IDs. A trace has at most the run's first 5,000 events;
a longer one has `gregale.agent_run.steps_truncated` on its first span.

To see agents that run elsewhere in Gregale, [send their traces](agent-traces.md).

### Compare an agent's versions

```bash
gregale agent stats pr-triage --days 30
```

It shows each version's success rate, model spend per successful run and time,
and which tools fail. Runs that a person cancelled or that Gregale ended do not
count against a version. It covers the latest 5,000 finished runs of up to 90
days, and tools the latest 100 runs. Over MCP, use `gregale_get_agent_stats`.

### Score runs

> Scores are off until Gregale turns them on for your account.

A score says how good a run was, from 0 to 1. Give one from your own check, a
review by a person, or another agent:

```bash
gregale agent score set "$RUN_ID" --name accuracy --value 0.4 --comment "missed the second file"
gregale agent run list --score-below 0.5
```

`gregale agent stats` then shows each version's average. Over the API, use
`PUT /v1/agent-runs/{id}/scores/{name}`, and over MCP `gregale_score_agent_run`.
A run holds up to 100 scores. `rater` is your own ID of who scored: each rater
has one score of a name, and a new one replaces it.

To let a visitor of your site vote on a run, create a token on your server and
give it to the page:

```bash
curl -X POST "https://api.gregale.dev/v1/agent-runs/$RUN_ID/score-tokens" \
  -H "Authorization: Bearer $GREGALE_TOKEN" \
  -d '{"rater": "user_42", "allowed_origins": ["https://app.example.com"]}'
```

```js
await fetch("https://api.gregale.dev/v1/agent-score", {
  method: "PUT",
  headers: { Authorization: `Bearer ${scoreToken}`, "Content-Type": "application/json" },
  body: JSON.stringify({ value: 1, comment: "This solved it" }),
});
```

The token can only set and read that one score. It lasts 24 hours unless you set
`ttl_seconds`, up to 30 days, and works only on pages of its `allowed_origins`.
`DELETE /v1/agent-runs/{id}/score-tokens` ends every token of a run. Scores from
a token have the source `user`, so you can tell them from your own.

Credentials and personal data are removed from comments. Comments are deleted
after your plan's output retention; the values stay with the run. `rater` is
stored as you send it, so use an ID and not a name or email address.

#### Let a model grade runs

> Automatic scoring is off until Gregale turns it on for your account.

A model you choose can grade a sample of an agent's succeeded runs. Add `scoring`
to the agent in `gregale.yaml`, or to its version in the API
(`monthly_budget_millicents` in place of `monthly_budget_usd`):

```yaml
agents:
  - name: pr-triage
    scoring:
      model: gpt-5-mini
      provider: openai           # a key of models; left out when there is one
      sample: 10                 # percent of succeeded runs; 10 when left out
      monthly_budget_usd: "5.00" # required
      criteria:                  # 1 to 5
        - name: accuracy
          rubric: "Does the label match what the issue asks for?"
        - name: tone
          rubric: "Is the reply polite and short?"
```

Each criterion becomes a score from 0 to 1 with source `auto`, and the model's
reason as its comment. The scores count in `gregale agent stats` and
`--score-below` like any other.

- **What the model reads:** the agent's instructions, the run's prompt and
  inputs, and its result or reply. It reads the steps in between only when the
  agent has `record_content`. Long texts are shortened. Deleting a conversation
  deletes the model's reasons for its runs too.
- **What it costs:** the calls run on your own model integration, so its caps and
  guardrails apply. Grading stops for the month at the agent's budget; the call
  that reaches it can go slightly over. The model needs a known price.
- **How many:** 50 runs a day on Hobby, 500 on Pro and 5,000 on Scale, for the
  whole account. Free has no automatic scoring.
- Development, test and unsuccessful runs are not graded. Neither is a run that
  leaves nothing to read, or that waited over a day.

```bash
gregale agent scoring get support    # spend, and what became of the runs
```

A run can contain text from outsiders that tries to talk the model into a good
grade. The model is told to ignore it, but treat grades as a signal and not as
proof. To act on them, [send a worse version back](agents-as-code.md#roll-out-a-new-version-gradually)
or [get an alert when the average falls](alerts.md#hosted-agent-failures-loops-spend-scores-and-missed-schedules).

### Record what a run read and wrote

Set `"record_content": true` on an agent version to also keep the content of its
runs. Events with `has_content` then have it at
`GET /v1/agent-runs/{id}/events/{seq}/content`:

| Event | `input` | `output` |
|---|---|---|
| `tool_started` | the tool's arguments | |
| `tool_finished` | | its result |
| `model_call` | the messages added since the model's last answer | the answer and its tool calls |
| `output` | | the text the harness printed |

`gregale agent run trace "$RUN_ID" --content` prints it below each event.

It is off by default, and versions are immutable: create a new version to turn
it on or off. Anyone who can read the run can read its content.

Gregale replaces known key formats, values with secret names, email addresses,
card numbers and IBANs before it stores anything. This is best effort: a recorded
text can still hold personal data in other forms. Pictures and files are never
kept, only their type or size. System prompts and tool declarations are left out.

Content is deleted after 7 days, even when the timeline stays longer. Each side
of an event is shortened to 32 KiB, and one run keeps 4 MiB. Past a limit the
events continue without content, and `content_dropped` counts them.

## When a run's machine is lost

If the machine under a run fails, Gregale starts the run again from the beginning,
once, after about 30 seconds and on another machine when there is one. The run keeps its ID, `attempt` becomes 2,
and its timeline shows a second `queued` event with the `reason`. It gets its full
timeout again. Both attempts share its model spend cap and its tool call budget.

This happens only if the run cannot have changed anything outside its machine. A
run that has clicked in a browser, run a sandbox command, called a connection's tool
that you have not marked read-only, or made a model call with a remote MCP server
fails with `transport_failed` or `lease_lost` instead, and you decide whether to start
it again. So does a workflow step's run when a whole new attempt no longer fits in the
step's timeout.

A run that ends by itself, times out or runs out of memory is not started again.
To pick it up from its files, continue it.

## A run that succeeded without a result

A run succeeds when its harness exits normally, even if it did nothing. When it wrote
neither `result.json` nor a file to `output/`, the run and its `agent_run.finished`
webhook have `"no_result": true`. That is expected for an agent that works through its
tools, such as one that posts a comment. For any other agent, read `log_tail` in the
run's outputs to see why.

To make a missing result a failure, set `result_schema` on the agent version.

## Results of a run that did not succeed

When partial results are available, a run that failed, timed out or was cancelled
still returns what it had written to `output/`.
`GET /v1/agent-runs/{id}/outputs` then has `"partial": true`: the result and files
may be incomplete. A `result.json` that is not valid JSON and files over the limits
are left out. Partial results are never delivered or passed to a workflow step.

## Continue a run

A run starts from nothing and its machine is destroyed when it ends. Set
`"keep_workspace": true` on an agent version to keep what its runs leave behind,
so a new run can carry on from there: answer its question, ask for a change, or
pick up after a failure or a timeout.

```bash
curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/agents/triage/runs \
  -d '{"continue_from": "'$RUN_ID'", "prompt": "The tests still fail. Fix them."}'
```

The new run gets the working directory, `output/` (without `result.json`) and the
checkout as the earlier run left them. With a preset harness and its own command
it also resumes the conversation, and your prompt is sent as the next message. With an
image or a command of your own it starts a new conversation on the same files, with the
version's prompt template; `GREGALE_CONTINUED_FROM` holds the earlier run's ID.
The same happens with a preset when the earlier run ended before it called a model.

- `continue_from` needs a `prompt`. The version, tenant, checkout and GitHub
  target come from the earlier run, and so do its inputs unless you send new ones.
- If the earlier run ended with `budget_exhausted`, send a larger
  `ai_budget_millicents` too. It is the new run's own cap.
- The earlier run must have ended; how does not matter. It can be continued more
  than once, and each new run works on its own copy.
- If the earlier run had read untrusted content, the new one starts tainted.
- The new run returns and delivers only the files in `output/` that it writes or changes. The
  others are on its disk, but count as the earlier run's.
- If the earlier run did not succeed, its files were never delivered. The new run then also
  returns those it leaves as they were, after its own and as far as they fit its output
  limits; its log names the rest. A preset's agent is told to finish or delete what is
  incomplete. A turn of a conversation does not return them.
- Anything outside those directories is lost: installed system packages,
  running processes and caches. So are files whose names are not valid UTF-8.
- When the run started from a commit, only what it changed counts toward the size
  limit, not the repository. The commit itself, compressed, and the changes together can
  be at most 256 MiB.
- Removing the GitHub App afterwards does not delete kept files, and the run can
  still be continued until they expire.

`GET /v1/agent-runs/{id}` shows `continued_from`, and `workspace` once the run has
ended: `kept` with its size and `expires_at`, `expired`, or `not_kept` with a
`reason`. A workspace that cannot be kept never changes how the run ended. Runs
with an agent `context` keep none.

Kept files are deleted after 7 days, or sooner when your account holds more than its
plan allows: the oldest go first. They are stored as the run left them and are not
redacted, so leave the option off if your agent writes secrets to disk.

## Run a task several times

An agent can solve a task on one run and miss it on the next. A fan-out runs the
task several times side by side, drops the tries that fail, and keeps one. Only
that one's result is delivered.

```sh
gregale agent run start fixer --variants codex,claude-code --test "npm test" --fanout-budget 2
gregale agent run start fixer --variants codex,claude-code --test "npm test" --pick escalate   # one at a time
gregale agent run get RUN_ID   # the candidates, their cost and the winner
gregale agent run compare RUN_ID   # what each try returned and changed
```

The same in the API, as `fanout` on a run or on an agent version:

```bash
curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/agents/fixer/runs \
  -d '{"prompt": "Fix issue 12", "fanout": {"count": 3, "test": "npm test", "pick": "judge"}}'
```

| Field | Meaning |
|---|---|
| `count` | How many tries. Left out: one for each variant |
| `variants` | Presets the tries take turns on. The agent needs a model integration for each, for example `openai` for `codex` and `anthropic` for `claude-code` |
| `checks` | Conditions on `result.json`: a `pointer` with `equals`, `contains` or `exists` |
| `test` | A shell command that must exit 0 on a copy of the try's files, in the checkout if there is one |
| `pick` | `cheapest` (default), `first`, `escalate` or `judge` |
| `retry` | With `escalate`, what a later try hears of the ones that failed: `feedback` (default) or `fresh` for nothing |
| `judge` | `preset` and `instructions` of the run that compares the tries. It needs a model integration too |
| `ai_budget_millicents` | Most that all the runs together may spend on models |

- `escalate` makes one try at a time and starts the next only if the one before
  did not pass, so an easy task costs one run. List `variants` from cheap to
  strong. It needs a `test` or `checks` to tell a bad result from a good one;
  without them only a run that fails counts as not passed.
- A later try under `escalate` starts from the original files and is told why the
  ones before it failed: the reason, their results and the end of what the test
  printed, in `/input/earlier-tries/`. It starts as untrusted if one of them had
  read untrusted content. Set `retry: fresh` when an agent must not see the test
  or its output, for example because it could write its answer to fit the test.
- `cheapest` stops a try as soon as it has cost more than one that passed. Its
  verdict is `stopped`.
- `first` takes the first try that passes and cancels the rest. `judge` starts
  one more run that reads the results and gives a reason. If it gives no usable
  answer, the cheapest try wins.
- If no try passes, the run fails with `no_candidate_passed` and nothing is
  delivered.
- Each try, test and judge is a run that you pay for and that counts toward your
  daily runs. Without a shared budget, each has the agent's own spend cap.
- The test has no models and no tools. It gets the files the try left behind, so
  a try whose files are too large to keep fails it.
- In the API, `fanout` on a run replaces the agent's own as a whole. With
  `"extend": true` it changes only the fields it names, as the CLI's flags do.
- `"fanout": {"count": 1}` on a run turns off the agent's own fan-out. It takes
  no other field: one run is not a fan-out.
- A run with an agent `context` keeps no files to test, so it ignores an agent's
  own fan-out that has a `test`.
- A run of an agent you sell to your customers, charged to one of them, always
  runs once.
- Continuing the run continues the winner. For `test`, Gregale keeps every try's
  files until the fan-out ends, also when the agent keeps none. The winner's then
  count toward your kept workspaces. The others' are deleted after 24 hours and
  do not count.
- If your account reaches its spend cap, no test, no judge and no further try
  start: a try without its test does not pass, and the cheapest try that passed
  wins. `escalate` also stops when the shared budget leaves too little for
  another try, when you cancel a try, when the run's context is deleted, or when
  the workflow step waiting for it has no time left for another whole try.
- A workflow step without a `timeout` waits up to 4.5 hours for a fan-out,
  instead of 90 minutes.
- `gregale agent dev` and release test cases run the task once.

### Choose another winner

If you like another try better once the run has ended, make it the winner:

```sh
gregale agent run compare RUN_ID
gregale agent run choose RUN_ID 2            # result, output files and follow-ups
gregale agent run choose RUN_ID 2 --deliver  # and send its result
```

In the API, send `{"run_id": "TRY_RUN_ID", "deliver": true}` to
`POST /v1/agent-runs/{id}/winner`. The run then shows `picked_by: person`, and the
replaced winner as `automatic_winner_run_id`.

- You can choose any try that ran to its end, also one that failed your `checks`
  or `test`, and in a run where none passed. With `--deliver` its result is sent
  without passing them, nor the agent's outcome checks.
- Without `--deliver` nothing is sent again. With it, a pull request comment or
  check is updated in place. An email, review or pull request is a new one, and
  files in a bucket are written again; what the first winner sent stays. The
  deliveries are listed on the try's own run.
- Over the API, repeat a request that got no answer with the same
  `Idempotency-Key`, or its result is sent twice.
- The run's `state` does not change, and neither its webhook nor a workflow step
  that waited for it hears of the new winner. A run where no try passed stays
  `failed`, with the chosen try's result.
- A follow-up can continue from a try that did not win for 24 hours after the run
  ended. Choosing it in that time keeps its files as long as a winner's.
- Statistics keep counting the winner that the fan-out picked itself.
- Choosing the first winner again takes your choice back.

### From another agent

Over MCP, in the opt-in `sandbox` toolset:

| Tool | Does |
|---|---|
| `gregale_start_agent_run` | Starts a run, with `tries` or `presets`, `test`, `checks`, `pick` and `budget_usd` for several tries |
| `gregale_compare_agent_run_tries` | Each try's verdict, time, cost, result, files and changed paths |
| `gregale_choose_agent_run_winner` | Makes try `try` the winner, and sends its result with `deliver` |

Starting and choosing need write access with `deploy:write`, on a connection to
your own account that covers every app. `deliver` needs a `dedupe_key`: the same
call with the same key sends the result once. A result over 8 KiB is cut to its
start, and earlier when many long tries would not fit one answer.

### Compare presets

To see which preset is worth its cost, compare them over the agent's runs:

```sh
gregale agent stats fixer --days 30
```

```
Presets in runs with several tries
PRESET       TRIES  PASSED  WON            SPEND PER PASS  MEDIAN
codex        40     78%     21 of 40 runs  USD 0.12        1m4s
claude-code  40     91%     16 of 40 runs  USD 0.31        1m22s
```

- `PASSED` leaves out tries that were stopped, cancelled or ended by Gregale.
  `SPEND PER PASS` includes what the failed tries spent, and not what a test or
  the judge took.
- With `cheapest`, the preset that costs less wins more often. Compare `PASSED`
  to see which one solves more tasks.
- With `escalate`, a later preset is told why the ones before it failed, unless
  `retry` is `fresh`, and only gets the tasks that the ones before it
  failed, so its share looks worse than it is. To compare presets fairly, run
  them side by side.

## Go back to a step

A run that took a wrong turn early can be taken back to that point instead of
being continued from its end. Set `"checkpoints": true` next to
`"keep_workspace": true` on an agent version. Gregale then keeps the files and
the conversation as they were before each model call. It works with a preset
harness and its own command only. In `gregale.yaml`, write `checkpoints: true` and
`keep_workspace: true` on the [agent](agents-as-code.md).

List the steps of a finished run, then start a new run from one of them:

```bash
gregale agent run steps $RUN_ID
gregale agent run rewind $RUN_ID --step 5 --prompt "Keep the old API and add a new one"
```

For a run that did not succeed, or failed its outcome checks, `steps` suggests
one and puts it in the command:

| It suggests | When |
|---|---|
| the step where a loop began | the run ended in a [loop](#runs-that-loop) |
| the last step | Gregale refused the run's last model calls. Raise the limit or fix the reason first, or the new run stops there too |
| the step that called a tool which failed | the tool did not work again before the run ended |
| the last step | nothing stands out |

It reads the timeline, not what the agent thought, so a wrong decision whose
tools all worked is not found. It suggests nothing once the timeline is gone or
has reached its 50,000 events, because the run's end is not in it. Only the Anthropic and Bedrock formats mark
failures of tools inside the run's own machine.

Afterwards, see whether the second run did better:

```bash
gregale agent run compare $NEW_RUN_ID            # with the run it went back in
gregale agent run compare $RUN_ID $OTHER_RUN_ID  # any two runs
```

It shows state, time, spend, the values of `result.json` that differ, output
files and changed paths, and what the first run used from that step on. That is
the part the second run did again, so compare those two.

Through the API, `checkpoints.steps` on `GET /v1/agent-runs/{id}` lists them, and
`from_step` picks one:

```bash
curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" -H "Content-Type: application/json" \
  https://api.gregale.dev/v1/agents/triage/runs \
  -d '{"continue_from": "'$RUN_ID'", "from_step": 5, "prompt": "Keep the old API and add a new one"}'
```

A step is a model call, numbered from 1. Going back to step 5 gives the new run
the files and the conversation from just before call 5 was answered; that answer
and everything after it is gone, and your prompt is the next message. `model_call`
events carry the same number as `step`. The earlier run does not change, so you can
try one step with several prompts. Everything else works as in
[Continue a run](#continue-a-run).

**Only the run's own files and conversation go back.** Messages it sent, pushes,
database writes and other tool calls made after the step stay done. The CLI lists
the tool calls made through Gregale and asks before it starts. The new run has their number as
`tool_calls_after_step`, or leaves it out when the timeline is incomplete. Neither
includes what the agent did with commands inside its own machine.

- Steps 0 and 1 have no conversation yet, so the harness starts a new one with
  your prompt. Step 0 is the run's start.
- The model calls of subagents are no steps to go back to. What a subagent changed is
  part of the main agent's next step. A subagent still at work at the step you go back
  to does not go on: its files so far are there, and the main agent can start it again.
- A call whose results the harness has not written to its session within a second is no
  step either.
- Each model call waits while its changes are copied, usually about a tenth of a
  second.
- The turns of a [conversation](agent-conversations.md) take none.
- When the run started from a commit, its checkpoints hold only what changed since. A
  large repository does not use up your plan's size.
- A run stops taking checkpoints when they reach your plan's size, after 500
  steps, or when a copy takes longer than 2 seconds. The run goes on, the earlier
  steps stay usable, and `checkpoints.stopped` says why.
- Steps are deleted together after 7 days, or sooner when newer runs with
  checkpoints pass your plan's number of kept workspaces.

### Go back from another agent

Over MCP, in the opt-in `sandbox` toolset:

| Tool | Does |
|---|---|
| `gregale_list_agent_run_steps` | The steps, a suggested one, and with `step` the tool calls that going back there does not undo |
| `gregale_start_agent_run` | Goes back with `continue_from`, `from_step` and a `prompt` |
| `gregale_compare_agent_runs` | How a run differs from the one it went back in, or from any other |

## Explain an issue

A [Gregale issue](issues.md) can be explained by an agent run. The run gets the
issue's evidence and, when the app is connected to a Git repository, the source
at the commit that failed. It has no tools and changes nothing.

```sh
gregale debug issue explain ISSUE_ID --app my-api --wait
gregale debug issue explanation list ISSUE_ID --app my-api
```

You need an OpenAI or Anthropic [AI integration](ai-gateway.md) with your own
key. If you have several, name one with `--integration`. Your provider bills
the model calls, at most $0.50 for each explanation, and Gregale bills the run
like any other agent run. Pass `--no-source` to keep the repository out of it. If GitHub no longer has the
failing commit, the run uses the issue's evidence alone.

The answer gives a cause, the evidence for it, a confidence level, next steps
and what stays unknown. A model writes it after reading your app's error text,
which your callers can influence, so check it before you act on it.

- One explanation runs for an issue at a time. Asking again returns that one.
- An account can start 20 a day on Hobby, 100 on Pro and 500 on Scale.
- Gregale keeps an agent named `gregale-issue-explainer-…` for each
  integration. It counts toward your agents.
- Deleting the issue erases its explanations, and they expire with your plan's
  issue retention.

The API is `POST` and `GET /v1/apps/{slug}/issues/{issue_id}/explanations`.

### Draft a fix

When an explanation has read your source, another agent run can draft a fix
from it. You see the diff first, and nothing reaches GitHub until you ask for
the pull request.

```sh
gregale debug issue fix start ISSUE_ID --app my-api --wait
gregale debug issue fix list ISSUE_ID --app my-api
gregale debug issue fix get ISSUE_ID FIX_ID --app my-api
gregale debug issue fix open-pr ISSUE_ID FIX_ID --app my-api
```

The run edits a copy of the commit that failed. Gregale compares the files and
shows you the diff. **No tests are run**, and an AI model wrote the change, so
review it as you would any pull request.

`open-pr` shows the diff again and asks before it pushes a new branch. Your CI
then runs on that branch. The pull request is always a draft, to your
production branch, and Gregale never merges it. In a script, pass `--yes` with
`--changes-sha256`, the digest `get` shows.

- Your provider bills the model calls, at most $1.00 for each fix.
- One fix runs for an issue at a time. An account can start 5 a day on Hobby,
  25 on Pro and 100 on Scale.
- The Gregale GitHub App needs write access to contents and pull requests. A
  fix cannot change GitHub Actions workflows.
- The commit that failed must be in your production branch. A fix for a failure
  in another branch shows its diff, but Gregale does not open it: the pull
  request would also bring that branch's other commits.
- A file that `.gitattributes` leaves out of source archives, or rewrites in
  them, shows `source_differs` instead of a diff. A fix that changes one cannot
  be opened.
- GitHub has no draft pull requests in private repositories on its free plan.
  The changes are then left on the branch, and the error names it.
- Deleting the issue erases its fixes. A pull request stays on GitHub.

The API is `POST` and `GET /v1/apps/{slug}/issues/{issue_id}/fixes`, `GET
.../fixes/{id}` and `POST .../fixes/{id}/pull-request`.

## Limits

| Limit | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| Tool calls per run (`AgentToolCallsPerRunMax`) | 0 | 1,000 | 5,000 | 20,000 |
| Rules and limits per version (`AgentPolicyToolRulesMax`) | 0 | 64 | 64 | 64 |
| Sessions one run holds open (`AgentRunToolSessionsMax`) | 0 | 1 | 2 | 4 |
| Largest kept workspace, compressed (`AgentRunWorkspaceMaxBytes`) | 0 | 64 MiB | 128 MiB | 128 MiB |
| Tries in one fan-out (`AgentFanoutRunsMax`) | 0 | 2 | 3 | 8 |
| Test command of a fan-out, in KiB (`AgentFanoutTestMaxBytes`) | 0 | 4 | 4 | 4 |
| Judge instructions of a fan-out, in KiB (`AgentFanoutJudgeInstructionsMaxBytes`) | 0 | 8 | 8 | 8 |
| All checkpoints of a run, compressed (`AgentRunCheckpointsMaxBytes`) | 0 | 64 MiB | 128 MiB | 128 MiB |
| Kept workspaces (`AgentRunWorkspacesKept`) | 0 | 10 | 50 | 200 |
| Runs followed live at once (`AgentRunEventStreamsPerAccount`) | 0 | 5 | 20 | 50 |
| Telemetry destinations (`AgentTelemetryDestinationsMax`) | 0 | 1 | 3 | 10 |
| Days a run's events are kept after it ends (`AgentOutputRetentionDays`) | 0 | 7 | 30 | 90 |
| Recorded content of the last day's runs, in MiB (`AgentRunContentDayMaxBytes`) | 0 | 32 | 256 | 1,024 |
| Longest `gregale_sandbox` command, in seconds (`AgentRunToolExecTimeoutSec`) | 0 | 45 | 100 | 100 |

One tool result is at most 256 KiB, and longer results are shortened. A
desktop picture is at most 1 MiB.

## See why runs fail

`GET /v1/agents/{agent}/failures` groups an agent's failed runs of the last 7 days.
Runs are in one group when they ended the same way, with the same exit code, and
the same tool call was the last to go wrong. `days` takes up to 30.
`gregale agent failure list <agent>` shows the same groups.

Each group has its number of runs and tenants, the versions it was seen in, the
newest error message and the IDs of its 5 newest runs, so you can open their
timelines. `status` is `resolved` after 20 runs of a newer version have finished
without that failure, and `open` again if it returns. Cancelled, dev and test runs
are not counted.

### Ask why a group fails

`gregale agent failure explain <agent> <group> --wait`, or `POST
/v1/agents/{agent}/failures/{group}/explanations`, starts an agent run that reads up
to 5 of the group's runs and the prompt they used. It has no tools. It uses your own
OpenAI or Anthropic integration, up to $0.50 of model spend, and counts as an agent run.

The answer has a cause, its evidence and a confidence, and a new prompt when a prompt
change can fix the failure. Nothing applies that prompt by itself. The run reads what the failed runs read and wrote only if their version sets
`record_content`; otherwise `metadata_only` is true and the answer rests on outcomes
and tool names. `untrusted_samples` is true when one of the runs read outside content,
which can have shaped the answer. The copy of that content is deleted after the
explaining run ends.

An explanation that fails with `model_unavailable` got only errors from the model
provider: check your integration's key and its credit.

### Test the suggested prompt

`gregale agent failure fix create <agent> <group> --wait`, or `POST
/v1/agents/{agent}/failures/{group}/fixes`, runs up to 5 of the failed runs and up to
5 recent successful ones again with the new prompt. Runs that failed for a reason no
prompt changes, such as a delivery, are left out. These replays can only use tools
that read, and they deliver nothing. A replay reads the web and your data as they are
now, not as they were.

The replays use your own model integration and count as agent runs. Together they stop
at $2 of model spend; `--budget` or `budget_millicents` changes that, up to $20.

A prompt that fixes more runs than it breaks goes on:

- when an app's `gregale.yaml` manages the agent, Gregale opens a draft pull request
  that changes the prompt file on the production branch, with the test results;
- otherwise the fix waits, and `gregale agent failure fix apply <agent> <fix>` makes it
  the agent's next version.

`gregale agent failure fix list <agent>` shows each replayed run's result. `changed`
means that a successful run succeeded again with another result: compare the two runs
before you accept the prompt. A fix ends as `rejected` when the prompt did not help,
and as `failed`, with the reason, when it could not be tested or proposed.

Over MCP, an agent reads the groups with `gregale_list_agent_failures` and
`gregale_get_agent_failure`. `gregale_plan_agent_improvement` prepares an explanation, a
test or the switch to a tested prompt, and `gregale_apply_reviewed_change` runs it.

## Remember between runs

Give an agent version `memory` to let later runs know what earlier ones learned:

```json
{"record_content": true, "integrations": {"openai": "INTEGRATION_ID"}, "memory": {"model": "MODEL"}}
```

After a run succeeds, that model reads its recorded content and keeps up to 5
short facts. The call uses the version's own integration, so it counts against
its limits and is billed to it. Set `memory.provider` when the version has more
than one integration.

When a customer runs the agent on their own model key, this call still uses your
integration, so you pay for it and your provider reads that run's content.

A new run is told the most recent facts and can find others with
`gregale_search_memory`, which needs no entry in the capability policy and does
not count as a tool call. Facts belong to one agent and one tenant: a run for
one tenant never sees another's.

A run that read content someone else may have written, such as a web page or a
GitHub issue, does not change what the agent knows. Its facts wait as `pending`
until you accept them:

| Request | Result |
|---|---|
| `GET /v1/agents/{agent}/memories?state=pending` | Lists facts. `tenant` takes a tenant ID, or `none` for your own runs. |
| `PATCH /v1/agents/{agent}/memories/{memory}` | `{"state": "active"}` accepts a fact and `{"text": "..."}` edits it. |
| `DELETE /v1/agents/{agent}/memories/{memory}` | Forgets or rejects one fact. |
| `DELETE /v1/agents/{agent}/memories?tenant=TENANT` | Forgets everything about one tenant. |

From the command line, use `gregale agent memory list`, `accept`, `update`, `delete`
and `clear`. An agent you connect over MCP can list facts, but cannot accept them.

A fact is deleted after 180 days if no run confirms it again, and after 30 days
if you never decide on it. An agent keeps 100 (Hobby), 500 (Pro) or 1,000 (Scale)
facts per tenant.
