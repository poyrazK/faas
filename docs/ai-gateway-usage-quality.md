# Tags, traces and quality

See what your AI calls cost by your own dimensions, follow an agent's calls as
one task, and know when answers get worse. All of it runs on the
[AI gateway](ai-gateway.md)'s request log and usage records.

## Tag calls and cap a tag's cost

Tag a call with `X-Gregale-AI-Tags: feature=search,tier=free` to see its
usage by tag, and cap one tag's daily cost:

```sh
gregale ai tags <id> --key feature
gregale ai tag-limits <id> --set feature=search:20     # USD per UTC day
gregale ai tags export <id> --since 2026-10-01 --until 2026-10-31 > ai-tags.csv
```

## Trace an agent's calls

Send `X-Gregale-AI-Trace: <task-id>` on every call of one agent task (or just
your usual `traceparent`) to see the task as one trace, and limit each task:

```sh
gregale ai traces <id>
gregale ai traces <id> <trace-id>
gregale ai policy <id> --trace-max-calls 50 --trace-max-cost 2 --trace-max-repeated-tool-calls 3
```

## Rate calls and watch quality

Each response carries `X-Gregale-AI-Call: <call-id>`. With the request log on,
your app can rate the call through the gateway, the same way it calls the
model:

```sh
curl -X POST "$GREGALE_OUTBOUND_URL/i/$INTEGRATION_ID/_gregale/feedback" \
  -H 'Content-Type: application/json' \
  -d '{"call_id": "<call-id>", "rating": "bad", "label": "wrong_answer"}'
```

Score a sample of calls with a judge model of your choice, and get
`outbound.ai_quality.drift` webhooks when a model's quality drifts:

```sh
gregale ai policy <id> --request-log-content on --online-eval-percent 5 \
  --online-eval-judge <openai-id> --online-eval-model gpt-5-mini --quality-alerts on
gregale ai usage <id>            # QUALITY and SCORE columns
gregale ai quality-alert list <id>
```

## See it in the dashboard

`/dashboard/ai` lists your AI integrations with today's calls, cost, error
rate and quality. Open one to see a UTC day by model and app, the most
expensive tags and end users, latency and errors by model, drift alerts and
recent traces. Its **Traces** page lists agent tasks, newest first; open one
to see its calls on a timeline with their models, tokens, cost, requested
tools, quality flags, ratings and scores.

Latency and the trace timeline come from the request log, so turn it on with
`gregale ai policy <id> --request-log on`.

## Related

- [AI gateway](ai-gateway.md): integrations, caps and errors.
- [Track and cap AI spend per customer](ai-gateway-customer-spend.md).
- [Model canaries, evaluations and replay](ai-gateway-model-canaries.md).
