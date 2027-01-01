# Trace agents that run anywhere

> Outside traces are off until Gregale turns them on for your account.

Send OpenTelemetry traces of an agent that runs in your own app, on another
cloud or on a laptop, and read them beside your hosted runs. To follow a run
that Gregale hosts, use
[`gregale agent run trace`](agent-run-tools.md#follow-a-run) instead.

## Send traces

Create an API key that can only write telemetry, and point your OpenTelemetry
SDK at Gregale:

```bash
export OTEL_EXPORTER_OTLP_ENDPOINT="https://api.gregale.dev/v1/agent-traces"
export OTEL_EXPORTER_OTLP_PROTOCOL="http/protobuf"
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer%20$GREGALE_TOKEN"
export OTEL_SERVICE_NAME="support-bot"
```

The key needs the `metrics:write` scope. The endpoint takes OTLP over HTTP, as
protobuf or JSON, with or without gzip. It does not take gRPC.

Gregale understands these attribute names:

- the OpenTelemetry GenAI conventions (`gen_ai.*`);
- OpenInference, which Arize Phoenix instrumentations use;
- OpenLLMetry (Traceloop);
- the Vercel AI SDK's telemetry.

Spans with other names are kept as plain steps, so a trace stays whole.

## Read traces

```bash
gregale agent trace list --agent support-bot --failed
gregale agent trace get 4bf92f3577b34da6a3ce929d0e0e4736
gregale agent trace stats --days 30
```

A trace has failed when its first step or an agent in it failed. A tool call
that failed and that the agent recovered from is counted under `ERRORS`. Tokens
are the sum of the model calls.

`EST. COST` is what the model calls cost at the public list price. What you pay
may differ, and Gregale does not bill it. A `+` means that some calls are not in
it, because their model has no known price or they reported no tokens.

A trace is named after the agent of its first step (`gen_ai.agent.name`), or
else after your `service.name`. Over the API, use `GET /v1/agent-traces`. Over
MCP, use `gregale_list_agent_traces` and `gregale_get_agent_trace`.

To find a trace by what happened in it, add `--tool`, `--model`, `--min-cost`,
`--min-duration`, `--since`, `--until`, `--looped`, `--score-below` or `--text`:

```bash
gregale agent trace list --tool web_search --since 7d
gregale agent trace list --agent support-bot --text "permission denied"
```

`--text` looks in recorded text, so it finds only what you
[chose to keep](#choose-what-is-kept). If a search takes too long, narrow it with
`--agent` or `--since`. `gregale agent trace stats --agent support-bot` also shows
each day.

When the agent calls an app on Gregale with the same trace,
`gregale debug trace <trace-id>` shows the app's requests, logs and queries.

## Choose what is kept

By default Gregale keeps steps and no text: names, times, models, tokens, tool
names and error types. Prompts, answers, tool arguments, results and error
messages are dropped when they arrive, and so is every attribute that Gregale
does not know.

To keep the text of later steps too:

```bash
gregale agent trace settings --record-content on
gregale agent trace get 4bf92f3577b34da6a3ce929d0e0e4736 --content
```

Credentials and personal data that Gregale recognizes are removed before the
text is stored. It is deleted after 7 days. Redaction is best effort, so turn
this on only when you may store what your users write.

Names are kept as you send them, apart from what redaction finds. Do not put
personal data in an agent, tool, step or conversation name.

`gregale agent trace delete <trace-id>` deletes a trace at once.

## Find agents that loop

When an agent makes the same tool calls 5 times in a row and gets the same
results, its trace is marked with the tool and the number of repeats. `--looped`
lists such traces. Gregale looks about two minutes after a trace's last step, and
only at recorded text. It cannot stop an agent that runs elsewhere.

## Score traces

> Scores are off until Gregale turns them on for your account.

Give a trace a score from 0 to 1, as you do for
[hosted runs](agent-run-tools.md#score-runs):

```bash
gregale agent score set 4bf92f3577b34da6a3ce929d0e0e4736 --name solved --value 0.4
```

Over the API, use `PUT /v1/agent-traces/{trace}/scores/{name}`.

### Let a model grade traces

> Automatic scoring is off until Gregale turns it on for your account.

A model of yours can grade a sample of an agent's traces that did not fail:

```bash
gregale agent trace scoring set support-bot --integration openai --model gpt-5-mini \
  --criterion "solved=Did it solve what the customer asked?" --monthly-budget 5
gregale agent trace scoring get support-bot
```

The model reads the recorded text of the trace's steps, through your own AI
integration, which is billed for it. So this works only while
[text is recorded](#choose-what-is-kept), and nothing is sent unless you turn on
both. The daily limit, and how to
[check the model against your own scores](agent-run-tools.md#check-the-model),
are the same as for hosted runs. To stop, use `gregale agent trace scoring delete`.

## Get alerts

Four [alert metrics](alerts.md#outside-agents) watch traces: failures, loops,
estimated cost and average score.

## Limits

| | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| Steps a month | none | 50,000 | 300,000 | 1,000,000 |
| Recorded text a month | none | 100 MB | 500 MB | 2 GB |
| Traces are kept | – | 7 days | 30 days | 90 days |

Traces do not add to your bill. When the month's steps are used, new traces are
refused with `agent_trace_quota` until the first day of the next month (UTC),
and traces that already began can still add up to 10% of the month's steps. When the recorded text is
used, steps are kept without it. `gregale agent trace settings` shows both.

A trace holds up to 5,000 steps. One export has at most 5,000 steps and 4 MB.
