# AI gateway

The AI gateway lets your apps call LLM providers through a managed outbound
integration. Your app uses the provider's own SDK with a Gregale base URL; the
gateway holds the provider key, enforces token and cost caps before a call
reaches the provider, and records usage and cost per app, model and end user.

The AI gateway and managed prompts ([SDK helpers](#sdk-helpers)) are in
**beta** on Hobby, Pro and Scale. `gregale feature list` (or
`GET /v1/capabilities`) shows whether they are on for your account. Access
tokens ([Outside Gregale](#outside-gregale)) are still in preview and are
enabled per account; contact support to have them turned on.

## What you get

- **Providers.** OpenAI (and any OpenAI-compatible API), Anthropic, Google
  Gemini, Azure OpenAI, AWS Bedrock and Google Vertex AI.
- **Hard caps.** Daily token limits, daily and monthly cost limits, per-app
  token limits and per-end-user limits. A call is refused before it reaches the
  provider when its reservation would pass a cap. A call that sets no
  `max_tokens` (and an app with no output-token ceiling) reserves the
  longest response its model can return, or 32,768 output tokens for a model
  Gregale has no price for, so concurrent calls cannot run past a cost cap.
  When that does not fit the budget left, Gregale sets the largest
  `max_tokens` (`max_completion_tokens`, `maxOutputTokens`) that does, at
  least 256, and names it in `X-Gregale-AI-Output-Capped`; an answer that
  reaches it ends with `finish_reason: "length"`. A `max_tokens` you set is
  never changed. A capped call counts its ceiling against per-minute token
  limits and fits under them. Set `max_tokens` to reserve less; per-minute
  token limits count 4,096 output tokens for a call that sets none and is not
  capped.
- **Guardrails.** Per-app requests and tokens per minute, model allow-lists and
  output-token ceilings.
- **Content guardrails.** Redact or block e-mail addresses, payment card
  numbers, IBANs and API keys or tokens before a request leaves Gregale, and
  block requests containing your own terms.
- **Response guardrails.** Apply the same detectors, your terms and the
  moderation check to the model's answer before your app sees it, streamed
  answers included.
- **Moderation.** Check requests for prompt injection, harassment, hate,
  self-harm, sexual content, violence or illicit instructions with OpenAI's
  moderation endpoint or any chat model you choose, then flag or block them.
- **Fallback routes.** Try targets in order across providers. An
  OpenAI-format route translates chat completions, the Responses API and
  embeddings for Anthropic, Gemini, Bedrock and Vertex.
- **Managed prompts.** Keep prompts on Gregale instead of in code: push a
  prompt file as an immutable version, call it by name with variables, and
  roll a new version out, canary it, evaluate it or roll it back without a
  deploy. Each version's calls, cost and feedback are counted apart.
- **Route strategies.** Split a route's calls by weight, or send each call
  first to the target with the lowest recent latency or cost that is up.
- **Model canaries.** Send a share of a route's calls to a new model first and
  compare errors, latency and cost with the current one. Gregale rolls the
  canary back on its own when the new model does worse; promote it when it
  does not.
- **Evaluations.** Before a canary, replay your latest real calls on the new
  model and let a judge model compare its answers with the current ones. A
  passing evaluation can start the canary for you.
- **Access tokens (preview).** Call the gateway from your laptop, CI or a notebook as one
  of your apps, with the same caps and usage, using an expiring token in place
  of the provider key.
- **Batches.** OpenAI, Azure OpenAI and Anthropic batch jobs are capped before
  they are created and settled at the batch price when they finish.
- **Key pools.** Extra provider keys with per-key cooldown after a 429.
- **Automatic prompt caching.** For Claude on Anthropic, Vertex and Bedrock,
  the gateway marks repeated system prompts and tool lists and continuing
  conversations for the provider's cache, so repeated input is billed at the
  cache-read price.
- **Response cache.** Identical calls, streamed or not, can be answered from
  the gateway's cache. Usage shows cache hits and what the response cache and
  prompt caching saved.
- **Semantic cache** (Pro and Scale). A call that asks the same thing in
  other words can be answered from the response cache too. See
  [Semantic cache](#semantic-cache).
- **Visibility.** Usage and cost by app, model and end user, budget alerts at
  80% and 100%, an opt-in request log, opt-in capture of request and response
  bodies, and replay of a captured call against other models.
- **Deploys.** See each deployment's AI calls, errors, flagged answers and
  cost per call with `gregale ai deployments`, and roll back a release whose
  AI calls get worse with an `ai` release gate.
- **Dashboard.** See each integration's cost by model, app, tag and end user,
  its latency, error rate, quality and drift alerts, and every agent trace
  as a timeline of its calls, at `/dashboard/ai`.
- **Quality signals.** Every call returns its ID in `X-Gregale-AI-Call` and is
  marked when its answer stopped at the token limit, was refused or filtered,
  was empty, or broke the JSON it was asked for. Apps rate calls by ID, a judge
  model can score a sample of them, and you can be alerted when a model's
  quality drifts from its last week.
- **AI traces.** Group an agent's calls into one task with
  `X-Gregale-AI-Trace` or your existing `traceparent`, see each task's calls,
  cost and requested tools in order, and stop a task that makes too many
  calls, costs too much or asks for the same tool call again and again.
- **Usage tags.** Name up to five `key=value` tags per call, such as
  `feature=search` or `tier=free`, to see and export cost by your own
  dimensions, and cap one tag's daily cost with alerts at 80% and 100%.
- **Log export.** Send each call's metadata to your app's log drains, HTTP or
  OpenTelemetry, as one JSON line. Prompts and completions are never
  exported.
- **Media.** Image generation, transcription, speech and Veo video generation
  are metered and capped like chat.
- **Tool fees.** Web search, file search, code-interpreter containers and
  Gemini search grounding are counted, priced and capped like tokens.
- **Realtime voice.** OpenAI and Azure OpenAI Realtime sessions, and Gemini
  and Vertex AI Live sessions, run through the gateway over WebSocket. Each
  response or model turn is checked against your caps and settled from its
  usage, with audio tokens at audio prices.
- **No unmetered spend.** Calls the gateway cannot meter, such as realtime
  client secrets, Live ephemeral tokens, vector stores or fine-tuning, are
  refused unless you allow them for the integration.

## Set up

One command sets up an app:

```sh
OPENAI_API_KEY=sk-... gregale add ai --app my-api --provider openai
```

It creates an AI integration for the provider (or reuses the one of the same
name), stores the key, binds the integration to the app and sets the app's
`OPENAI_BASE_URL` and a placeholder `OPENAI_API_KEY`, so the official SDK
calls the gateway with no code change. Anthropic gets `ANTHROPIC_BASE_URL`
and `ANTHROPIC_API_KEY` the same way; every provider gets
`GREGALE_AI_BASE_URL`. The app sees the settings on its next deploy or
restart.

- The key is read from the provider's usual variable (`OPENAI_API_KEY`,
  `ANTHROPIC_API_KEY`, `GEMINI_API_KEY`, `AZURE_OPENAI_API_KEY`, the `AWS_`
  variables for Bedrock), `--key-env`, `--key-stdin` or `--key-file`; never a
  flag value.
- Azure OpenAI takes `--origin https://<resource>.openai.azure.com`; Bedrock
  and Vertex take `--region`; Vertex takes its service-account key with
  `--key-file`.
- `--no-env` leaves the app's settings alone.
- The gateway serves **production** deployments only. `--scope` other than
  `default` is refused: previews and other environments call the provider
  directly with their own key (`gregale env set --env pr-preview
  OPENAI_API_KEY=...`), outside the gateway's caps and reports.

To do the same through the API:

1. Create an integration for the provider, with the AI provider set
   (`POST /v1/outbound/integrations`):

   ```json
   {
     "name": "llm",
     "origin": "https://api.openai.com",
     "allowed_methods": ["POST"],
     "allowed_path_prefixes": ["/v1"],
     "ai_provider": "openai",
     "ai_daily_token_limit": 2000000
   }
   ```

2. Store the provider key (`PUT /v1/outbound/integrations/{id}/credential`
   with `{"authorization": "Bearer sk-..."}`). Gregale seals it; it is never
   returned.
3. Bind the integration to your app
   (`PUT /v1/apps/{slug}/outbound-bindings/{id}`).
4. Point the SDK at the integration from inside the app. The key value is a
   placeholder; the gateway replaces it:

   ```sh
   OPENAI_BASE_URL="$GREGALE_OUTBOUND_URL/i/$INTEGRATION_ID/v1"   OPENAI_API_KEY=unused
   ANTHROPIC_BASE_URL="$GREGALE_OUTBOUND_URL/i/$INTEGRATION_ID"   ANTHROPIC_API_KEY=unused
   ```

### Gemini

```sh
GEMINI_API_KEY=... gregale add ai --app my-api --provider gemini
```

Gemini has no base-URL variable its SDK reads, so `gregale add ai` sets
`GREGALE_AI_GEMINI_BASE_URL` and the app calls the Gemini REST API under it.
Use that variable rather than `GREGALE_AI_BASE_URL`, which keeps pointing at
another provider's AI integration when the app already has one. The app sends
no key; the gateway adds the stored one:

```js
const base = process.env.GREGALE_AI_GEMINI_BASE_URL;
const res = await fetch(`${base}/v1beta/models/gemini-3.5-flash-lite:generateContent`, {
  method: 'POST',
  headers: { 'content-type': 'application/json' },
  body: JSON.stringify({
    contents: [{ role: 'user', parts: [{ text: 'Say hello' }] }],
    generationConfig: { maxOutputTokens: 64 },
  }),
});
const answer = (await res.json()).candidates[0].content.parts.map((p) => p.text).join('');
```

Streaming works the same way on
`/v1beta/models/<model>:streamGenerateContent?alt=sse`. Without
`maxOutputTokens`, the gateway sets the largest output your caps allow and
answers with `X-Gregale-AI-Output-Capped`.

### Timeouts

The integration's request timeout bounds the wait for a response's headers,
and it is the plan's ceiling for a new AI integration: 60 s on Hobby, 120 s
on Pro and 300 s on Scale. Once a streamed answer starts, it may run for up
to 30 minutes, as long as the provider sends something at least every 10
minutes. A non-streamed answer has to arrive within the timeout, so stream
long answers. `gregale ai request-policy <id>` shows and sets the timeout,
rate and concurrency. Calls from outside Gregale with an access token wait at
most 90 s for headers, whatever the timeout, because the public host sits
behind a proxy that gives up at 100 s.

A realtime (WebSocket) session holds one of the integration's concurrent
calls for as long as it stays open.

With retries on (`max_retries`), the gateway retries an AI call only when the
provider cannot have run it: a connection that failed before the request was
sent, or a `425`, `429`, `502` or `503` answer. A call the provider received
is never sent twice.

A call the provider received but never answered, because the timeout ran out
or your app went away, counts toward your caps at its reservation: the
provider may still bill it.

Then set limits and policies with the `gregale ai` commands:

```sh
gregale ai policy <id> --daily-tokens 2000000 --daily-cost 25 --request-log on
gregale ai policy <id> --user-daily-tokens 200000      # per end user (X-Gregale-AI-User)
gregale ai guardrails <id> --app my-api --rpm 60 --max-output-tokens 2048
gregale ai content-policy <id> --email redact --secrets block
gregale ai content-policy <id> --response-email redact --response-secrets block --response-terms block
gregale ai content-policy <id> --moderation block --moderation-kind classifier \
  --moderation-integration <check-id> --moderation-model gpt-5-nano --moderation-categories prompt_injection
gregale ai policy <id> --log-export on                  # to the app's log drains
gregale ai policy <id> --prompt-cache on                # cache repeated Claude prompts
gregale ai policy <id> --semantic-cache on --semantic-embedding-integration <openai-id> \
  --semantic-embedding-model text-embedding-3-small      # answer reworded questions from the cache
gregale ai routes set <route-id> --target <a> --target <b> --strategy weighted --weights 70,30
gregale ai routes set <route-id> --target <a> --target <b> --strategy cost --max-ttfb-ms 1500
gregale ai routes canary <route-id> --position 2 --percent 10
gregale ai usage <id>
```

Costs are counted in millicents (USD 0.00001) at your price list, exactly: a
call worth less than a whole millicent keeps the rest, and the day counts a
millicent each time those remainders fill one. One call's logged cost is
therefore its whole millicents or one more, and a day's total is within a
millicent of the price list per caller and model.

Name the end user of a call with the `X-Gregale-AI-User` header (an opaque ID,
not an e-mail address) to get per-user usage and limits.

### Spend per customer

If you resell to your own customers, name the customer a call serves with
`X-Gregale-AI-Customer: ref:<external-ref>` (or the tenant's UUID) and see AI
spend per customer. The Node, Python and Go SDKs fill the header in for you
when your app handles a signed-in customer's request: use `createGregaleFetch`
or `withAIGatewayHeaders` (Node), `GregaleReleaseTransport` (Python) or
`NewGregaleReleaseTransport` (Go) for the AI client's HTTP calls. A header you
set yourself wins.

```sh
gregale ai customers <id>
gregale ai customers <id> --customer ref:acme --date 2026-12-01
```

Cap what each customer can spend per UTC day, and give a paying customer more
than a trial one:

```sh
gregale ai policy <id> --customer-daily-tokens 500000 --customer-daily-cost 5
gregale ai customer-limits <id> --set ref:acme:tokens=2000000 --set ref:acme:cost=20
gregale ai customer-limits <id> --remove ref:acme
```

A customer's own limit replaces the integration's for that kind; at most
1,000 customers per integration have their own. A call for a customer that
reached a limit is refused before the provider with `429
outbound_ai_customer_limit`, whose body carries `limit`, `observed` (the
customer's settled use today) and `docs_url`; `Retry-After` points at the next
UTC midnight. A call too large for what is left answers
`outbound_ai_reservation_exceeds_budget` instead: set a smaller `max_tokens`.
While the customer's calls in flight hold the rest of a limit, a call answers
`429 outbound_ai_customer_limit_held` with a short `Retry-After`: the limit is
not reached yet, and it frees as those calls settle. Batches count against the
customer they were created for until they settle, and their usage is the
customer's. Calls without the header are not limited per customer.

Each limit also publishes [platform events](events.md) on source `gregale.ai`:
`ai.customer_limit_threshold` when a customer's day first reaches 80% of a
limit, and `ai.customer_limit_reached` on its first refused call of the day.
Subscribe a workflow to email the customer or move them to a bigger plan.

The customer overview (`gregale api tenant overview`) shows the month's AI
spend per integration and app, and adds it to the customer's estimated cost
and margin (see [Platform tenants](platform-tenants.md)).

Bill the spend on: a USD tenant rate card with `ai_markup_basis_points`
(`--ai-markup-basis-points 2000` for cost plus 20%) adds an AI line per
integration and app to that customer's statements, in tokens, at your
provider cost with the markup. The customer's own usage endpoint shows their
tokens, never your cost. See
[Bill AI gateway use to the customer](platform-tenants.md#bill-ai-gateway-use-to-the-customer).

Tag a call with `X-Gregale-AI-Tags: feature=search,tier=free` to see its
usage by tag, and cap one tag's daily cost:

```sh
gregale ai tags <id> --key feature
gregale ai tag-limits <id> --set feature=search:20     # USD per UTC day
gregale ai tags export <id> --since 2026-10-01 --until 2026-10-31 > ai-tags.csv
```

Send `X-Gregale-AI-Trace: <task-id>` on every call of one agent task (or just
your usual `traceparent`) to see the task as one trace, and limit each task:

```sh
gregale ai traces <id>
gregale ai traces <id> <trace-id>
gregale ai policy <id> --trace-max-calls 50 --trace-max-cost 2 --trace-max-repeated-tool-calls 3
```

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

### SDK helpers

Gregale's SDKs build the gateway URL and headers for you, and send
feedback:

```ts
import OpenAI from 'openai';
import { aiGatewayURL, aiGatewayHeaders, aiGatewayFeedback } from '@gregale/sdk-node/preview';

const openai = new OpenAI({ baseURL: `${aiGatewayURL({ integration: id })}/v1`, apiKey: 'unused' });
const { data, response } = await openai.chat.completions
  .create({ model: 'gpt-5-mini', messages }, { headers: aiGatewayHeaders({ user, tags: { feature: 'search' }, trace: taskId }) })
  .withResponse();
await aiGatewayFeedback({ integration: id, callId: response.headers.get('x-gregale-ai-call')!, rating: 'good' });
```

```python
from gregale.preview import ai_gateway_url, ai_gateway_headers, ai_gateway_feedback

client = OpenAI(base_url=ai_gateway_url(integration=id) + "/v1", api_key="unused")
headers = ai_gateway_headers(user=user, tags={"feature": "search"}, trace=task_id)
ai_gateway_feedback(integration=id, call_id=call_id, rating="bad", label="wrong_answer")
```

`opaqueAIUserId` / `opaque_ai_user_id` turns an e-mail address into an
end-user ID that is not personal data.

`aiPrompt` / `ai_prompt` calls a managed prompt by name. The result carries
the answer text, the version that served it and the call ID for feedback:

```ts
import { aiPrompt } from '@gregale/sdk-node/preview';

const { text, version, callId } = await aiPrompt('support-reply').run({ question }, { caller: { user } });
const stream = await aiPrompt('support-reply').stream({ question }); // OpenAI chat completions SSE
```

```python
from gregale.preview import ai_prompt

result = ai_prompt("support-reply").run({"question": question}, user=user)
print(result.text, result.version)
```

### Managed prompts

A prompt file names the prompt, its messages with `{{variable}}`
placeholders, default values, the integration and model it calls, and model
parameters. YAML or JSON both work:

```yaml
# support-reply.yaml
name: support-reply
description: Answers a support question in two sentences.
messages:
  - role: system
    content: You answer support questions for {{product}} in at most two sentences.
  - role: user
    content: "{{question}}"
defaults:
  product: Acme
target:
  integration_id: <integration-id>
  model: gpt-5-nano
params:
  temperature: 0.2
  max_tokens: 200
note: first version
```

Each push stores a new immutable version. A prompt's first version goes live
at once; later versions wait until you promote them:

```sh
gregale ai prompts push support-reply.yaml          # v1, live
gregale ai prompts push support-reply.yaml          # v2; v1 stays live
gregale ai prompts push support-reply.yaml --live   # push and make it live
gregale ai prompts diff support-reply 1 2
gregale ai prompts render support-reply --var question="How do I reset my password?"
gregale ai prompts promote support-reply 2
gregale ai prompts rollback support-reply           # back to the previous live version
gregale ai prompts get support-reply                # live version, call path, version list
gregale ai prompts list
gregale ai prompts rm support-reply
```

`render` prints the messages and parameters a call would send, with the
defaults and your `--var` values filled in, without calling the model;
`--version` renders another version. `target` may name a `route_id` instead
of an integration, so the prompt follows that route's strategy and canaries.

Try a new version on part of the traffic before promoting it:

```sh
gregale ai prompts canary support-reply 2 --percent 10 --min-calls 50 --window 30
gregale ai prompts stats support-reply
gregale ai prompts canary support-reply promote
gregale ai prompts canary support-reply stop
```

The canary version serves `--percent` (1 to 50) of the calls that do not pin
a version. Once it has `--min-calls` calls in the last `--window` minutes,
Gregale rolls it back on its own when its error rate is more than
`--max-error-increase` points (default 5) worse than the live version's, or
its time to first byte more than `--max-latency-increase` percent slower.
`stats` shows each version's calls, errors, time to first byte, cost and
feedback for the last day.

To check a version against the live one first, list variable sets to try
(a JSON array or JSON lines, up to 50) and let a judge model compare the
answers:

```sh
gregale ai prompts evaluate support-reply 2 --cases cases.json \
  --judge <integration-id> --judge-model gpt-5 --canary-percent 10
```

The evaluation passes when losses and errors are at most `--max-loss-rate`
percent of the cases (default 20). With `--canary-percent`, a passing
evaluation starts the canary.

Apps call a prompt with a `POST` to `$GREGALE_OUTBOUND_URL/p/<name>`, which
is what the SDK helpers above do. The body carries `variables`, optional
extra `messages`, `stream`, and `version` to pin one version instead of the
live or canary one.

A version holds 1 to 32 messages and at most 50 variables; its messages,
defaults and parameters are at most 64 KiB, and a prompt keeps at most 200
versions.

### Outside Gregale

To call the gateway from your laptop, CI or a notebook as one of your apps,
create an access token and use it as the SDK's API key:

```sh
gregale ai tokens create --app my-api --name laptop --expires-in-hours 24
OPENAI_BASE_URL="https://ai.gregale.dev/i/$INTEGRATION_ID/v1"   OPENAI_API_KEY="$GREGALE_AI_TOKEN"
```

The token is shown once. Revoke it with `gregale ai tokens revoke --app my-api
<token-id>`.

### Before a canary

```sh
gregale ai evaluate <route-id> --position 2 --judge <id> --judge-model gpt-5 --canary-percent 10
```

This replays up to 50 of your latest captured calls (turn on
`--request-log-content` for the route's first integration) and starts the
canary only if the new model does not do worse.

### Replay a call on other models

To see how one real call would have gone elsewhere, resend it to up to five
other integrations or models and compare the results side by side:

```sh
gregale ai policy <id> --request-log-content on
gregale ai replay <id> <call-id> --target <other-id> --target <id>:gpt-5-mini
gregale ai replay show <replay-id>
```

The call must have been captured, so turn on `--request-log-content` for the
integration first; captured content and replays are kept for 3 days. The
call ID is the `X-Gregale-AI-Call` header of the original response. Each target
is `<integration-id>` or `<integration-id>:<model>`. The replay compares
status, tokens, cost, latency and output. It waits up to 3 minutes for the
results (`--timeout`); `--no-wait` prints the replay at once, and `show`
reads it later.

Replayed calls go through each integration as ordinary calls, so their caps,
guardrails and content policy apply and their cost counts toward your usage.
They are recorded under the replay, not under a deployment.

### By deployment

Each call from one of your app's instances counts toward the deployment that
instance runs. List the last 14 days by deployment:

```bash
gregale ai deployments --app my-api
```

```
DEPLOYMENT                            LAST CALL             CALLS  ERRORS  FLAGGED  COST           PER CALL       MEAN TTFB
6f1c0e1e-6c1b-4c7a-9c8e-2f0b7c1d9a10  2026-10-22T15:41:00Z  4210   0.40%   1.10%    USD 4.21000    USD 0.00100    380
2b9d4c55-1f0e-4a3b-8d6e-5a7c9e0b1f22  2026-10-21T09:12:00Z  9877   0.35%   1.05%    USD 7.90160    USD 0.00080    365
```

Calls through an access token, a Run, a replay or the response cache have no
deployment and are not counted. An `ai` release gate stops a canary, or rolls
back a release, whose error rate, flagged rate, cost per call or time to first
byte rises past a bound over the previous release's:

```bash
gregale release gate create --app my-api --name ai-cost --ai cost_per_call --max-increase 30
```

### In the dashboard

`/dashboard/ai` lists your AI integrations with today's calls, cost, error
rate and quality. Open one to see a UTC day by model and app, the most
expensive tags and end users, latency and errors by model, drift alerts and
recent traces. Its **Traces** page lists agent tasks, newest first; open one
to see its calls on a timeline with their models, tokens, cost, requested
tools, quality flags, ratings and scores.

Latency and the trace timeline come from the request log, so turn it on with
`gregale ai policy <id> --request-log on`.

### Semantic cache

With the semantic cache on, a call the exact cache misses can still be
answered from it when its last user message means the same as a cached
call's. Everything else must match exactly: the model, system prompt,
earlier turns, tools and parameters, and the calling app. By default each
end user (`X-Gregale-AI-User`) has their own answers;
`--semantic-share-users on` lets end users share them.

- It needs the response cache (`response_cache_ttl_seconds` above 0) and a
  Pro or Scale plan.
- The gateway embeds the last user message through one of your OpenAI or
  Gemini integrations, on that integration's key. Each candidate call the
  exact cache misses costs one embedding call, shown in usage as
  "Semantic cache embeddings".
- A hit needs a cosine similarity of at least the threshold: 0.95 by
  default, 0.85 to 0.99 with `--semantic-threshold`. Higher is safer. Two
  differently worded questions can still need different answers, so turn
  this on only where that risk is acceptable.
- Chat completions, Responses, Claude messages and Gemini
  `generateContent` calls are candidates when the last message is the
  user's, is text only (no images, audio, files or tool results), is at most
  8 KiB, and the conversation has at most 3 user messages. Batch calls and
  calls sent with `Cache-Control: no-cache` are not.
- A hit is billed like an exact cache hit and carries
  `X-Gregale-AI-Cache: semantic` and `X-Gregale-AI-Similarity`. If the
  embedding call fails or takes longer than 1 second, the call goes to the
  provider.
- The index is kept in memory; a gateway restart empties it.

## Example repository

[gregale-dev/ai-gateway-chat-node](https://github.com/gregale-dev/ai-gateway-chat-node)
is a chat API with no SDK that calls the gateway through its
OpenAI-compatible URL, attributes spend to each user with an opaque ID,
tags requests by feature, sends feedback, and turns per-user budget
refusals into a clear error.

## Limits and errors

| Response | Meaning |
| --- | --- |
| `403 outbound_ai_model_unpriced` | A cost cap applies to the call and its model has no price, so the cap could not count it. Add the model to the integration's price list (`gregale ai prices`), or let such calls through outside the cost caps with `--allow-unmetered on`. |
| `429 outbound_budget_exhausted` | A token or cost cap is spent; `Retry-After` says when it resets. When calls in flight hold the rest of the budget, `Retry-After` is a few seconds. Trace limits (`trace_call_limit`, `trace_cost_limit`, `trace_tool_loop`) never reset: start a new trace. `X-Gregale-Outbound-Rejection` names the cap. |
| `429 outbound_ai_reservation_exceeds_budget` | The budget is not spent, but this call's reservation does not fit what is left. A call reserves its output ceiling for every answer it asks for (`n`, `best_of`, `candidateCount`), or its model's longest response when it names none, and its model's context window when it continues stored context (`previous_response_id`, a conversation, cached content, an uploaded file). A call that names no output ceiling is given one that fits instead (see Hard caps), so this answers one that named its own or whose budget left covers fewer than 256 output tokens. A cap that is already spent, or a budget held by calls in flight, is refused as `outbound_budget_exhausted` instead. Set a smaller `max_tokens` or fewer answers; there is no `Retry-After`, as the same call would be refused until the cap resets. |
| `429 outbound_rate_limited` | A rate, concurrency, requests-per-minute or tokens-per-minute limit was reached; retry after `Retry-After`. |
| `429 outbound_provider_cooldown` | The provider is cooling down after failing calls or asked the gateway to wait; retry after `Retry-After`. |
| `404 outbound_ai_call_not_found` | Feedback named a call that is not in the integration's request log, or that another app made. |
| `400 outbound_ai_trace_invalid` | `X-Gregale-AI-Trace` is empty, longer than 64 characters or has a character outside `A-Z a-z 0-9 . _ : @ + = / \| -`. |
| `400 outbound_ai_content_blocked` | The content policy blocked the request. The problem names the detector, never the content. |
| `402 plan_feature_gated` | From the API: your plan does not include the AI gateway. |
| `403 outbound_ai_gateway_unavailable` | From the gateway: the AI gateway is not enabled for your account yet, or your plan does not include it. |
| `503 outbound_ai_gateway_disabled` | The AI gateway is turned off on the platform. |
| `403 outbound_account_suspended` | The account is suspended or being deleted. |
| `403 outbound_stage_not_allowed` | The caller is a preview or staging environment. The gateway serves production deployments; previews inherit the SDK settings `gregale add ai` writes, so give a stage its own provider key (a scoped secret) instead. |
| `403 outbound_ai_model_not_allowed` | The app's guardrails do not allow this model. |
| `400 outbound_ai_max_tokens_exceeded` | The request asks for more output tokens than the app's guardrails allow. |
| `413 outbound_ai_request_too_large` | The body is larger than the gateway can check or sign (4 MiB), for a guarded app or a Bedrock integration. |
| `400 outbound_ai_user_invalid`, `400 outbound_ai_tags_invalid` | `X-Gregale-AI-User`, `X-Gregale-AI-Session` or `X-Gregale-AI-Tags` is malformed. |
| `400 outbound_ai_customer_unknown` | `X-Gregale-AI-Customer` does not name one active customer of your account. Use the tenant's UUID or `ref:<external-ref>`. |
| `429 outbound_ai_customer_limit` | The customer reached its daily AI limit on this integration. `Retry-After` points at the next UTC midnight. |
| `429 outbound_ai_customer_limit_held` | The customer's calls in flight hold the rest of its daily limit. Retry shortly. |
| `503 outbound_ai_customer_unavailable` | The gateway could not look the customer up. Retry. |
| `422 outbound_ai_response_blocked` | A response guardrail blocked the answer. The problem names the detector, never the content. |
| `422 outbound_ai_response_flagged` | The response moderation check found a blocked category. |
| `502 outbound_ai_response_unchecked` | A response guardrail could not check the answer. |
| `400 outbound_ai_feedback_invalid`, `403 outbound_ai_feedback_not_authorized` | Feedback was malformed, or did not come from an app. |
| `400 outbound_ai_translation_unsupported` | A route cannot translate this request for its target. |
| `400 outbound_ai_prompt_variable_missing` | A prompt call set no value for a `{{variable}}` and the version has no default for it. The problem names the variable. |
| `400 outbound_ai_prompt_request_invalid` | A prompt call's body is not JSON, its `version` is not a positive number, or an extra message has no role. |
| `404 outbound_ai_prompt_not_found` | The account has no prompt with this name, the prompt has no live version yet, or the pinned version does not exist. |
| `409 outbound_ai_prompt_target_unavailable` | The version's route was deleted or is no longer an openai-format route. Push a version with another target. |
| `429 outbound_ai_prompt_limit` | From the API: the account has as many prompts as its plan allows (see Plans). |
| `400 outbound_ai_content_flagged` | The moderation check found a blocked category. `X-Gregale-AI-Moderation` names it. |
| `503 outbound_ai_moderation_unavailable` | The moderation check failed and its policy blocks on failure. A `block` policy fails closed unless set with `--moderation-on-error allow`; a `flag` policy lets the call through. |
| `429 outbound_ai_account_rate_limited` | The account's AI calls per second across all its integrations reached the plan limit (see Plans). Retry after a second. |
| `401 outbound_access_token_invalid` | The access token is missing, unknown, revoked or expired. |
| `403 outbound_ai_endpoint_unmetered` | The gateway cannot meter this call against your caps. `gregale ai policy <id> --allow-unmetered on` lets such calls through, outside the caps. |
| `400 outbound_ai_batch_unreadable` | The gateway could not read the batch's requests to size them against your caps. |
| `413 outbound_ai_batch_too_large` | The batch is larger than the gateway can size. |
| `403 outbound_ai_realtime_policy_unenforceable` | The integration's content policy checks requests or responses, which a realtime session's audio cannot be checked against. |
| Realtime `error` event, then close code `1008` | A cap or limit refused the session's next response (the codes of the `429` rows above), the session reached its one-hour limit, or the provider sent a message the gateway could not read. |

The OpenAI and Anthropic SDKs retry a 429 twice by default. A refusal that cannot clear until the cap resets carries `X-Should-Retry: false`: `outbound_ai_reservation_exceeds_budget`, `outbound_budget_exhausted` with a `Retry-After` of 60 seconds or more, and `outbound_budget_exhausted` with no `Retry-After` (the trace limits, which never reset). Those SDKs honor it, so the error reaches your code at once instead of after the retries.

A model with no price in the integration's list or the built-in catalog
costs nothing in usage reports; under a cost cap it is refused (above).
Request bodies a content policy must inspect are limited to 4 MiB.

Retention: daily usage and budget alerts 90 days, per-end-user and per-tag
usage and quality alerts 31 days, evaluations 30 days, usage by deployment 14
days, the request log, traces and batches 7 days, captured content and replays
3 days.

## Plans

The AI gateway is included on **Hobby**, **Pro** and **Scale**. Your plan's
outbound request policy (rate, burst and concurrency per integration) applies
to AI calls too, and each account may make at most 40 (Hobby), 200 (Pro) or
1,000 (Scale) AI calls per second across all its integrations, with bursts
of twice that. Accounts keep up to 25 (Hobby), 100 (Pro) or 500 (Scale)
managed prompts. Provider charges are billed by your provider to your own key;
Gregale's cost figures are estimates from your price list or the built-in
catalog, used for budgets and reports.

Some models cost more for long prompts, and Claude's one-hour cache writes
cost more than five-minute ones. Estimates include both: `gregale ai catalog`
shows each model's long-context tier and one-hour cache-write price, and
your own price list can set them per model, for example
`--price model=claude,input=3,output=15,cache-write-1h=6,long-context=200000:200:150`
(above 200,000 input tokens, input costs 2x and output 1.5x).

## Beta notes

- Calls for one integration share its admission state, so very high call rates
  are better spread across integrations, up to the account's AI rate.
- Budget alerts are sent to the app's webhooks (`outbound.ai_budget.threshold`).
  To get them by email, Slack or another notification channel, add an
  `ai_budget_alerts` alert rule ([AI budget alerts](alerts.md#ai-budget-alerts)).
- Captured content is redacted and kept for 3 days; turn capture on only for
  traffic you may store. Reading it needs an API key with `secrets:read`;
  replays and evaluations leave out answer texts for other keys and say so
  with `content_withheld`.
- The response cache keys a call by its body and headers, leaving out
  per-call telemetry such as `traceparent`, `baggage` and `user-agent`.
- A moderation check costs one call of the check integration before each
  checked call; the provider bills it to that integration's key.
- Evaluation calls (the new model and the judge) are billed by your providers
  too, and count toward your caps.
- OpenAI batch input files are not checked by the content policy, and
  batches are not moderated.
- Free tool allowances, such as Gemini's free search grounding, are charged
  like the rest, so costs can read high for low-volume use.
- Feedback and incidents: contact support with the integration ID and request
  ID from `gregale ai logs`.
