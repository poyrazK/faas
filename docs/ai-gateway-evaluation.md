# Compare AI models and promote the better one

Check that a cheaper or newer model does your job before your customers depend
on it. Compare two models on your own examples, send a measured share of real
tasks to the new one, and promote it when those tasks end as well and cost
less. Each step goes through the [AI gateway](ai-gateway.md), with its caps and
guardrails. This feature is in beta on Hobby, Pro and Scale.

| Step | Traffic it changes | What it answers |
| --- | --- | --- |
| [Model comparison](#compare-two-models-on-examples) | None | Are the new model's answers as good on my examples? |
| [Task study](#measure-tasks-without-changing-traffic) | None; your app picks the route | What does a completed task cost on each route? |
| [Task canary](#run-a-task-canary) | About 5% of new tasks | Do real tasks end as well on the new route, for less? |

Every call is paid to your own provider account. Gregale's cost figures come
from your price list or the built-in catalog.

## Before you start

You need [AI integrations](ai-gateway.md#set-up) bound to your app, with a
price for each model, and an AI route for each choice:

```sh
gregale ai routes list
gregale ai integrations list
```

## Compare two models on examples

A comparison sends up to 10 examples to the first target of a route and to
another of its targets, and a judge model picks the better answer of each
pair. First ask for the estimate; it calls no provider:

```sh
gregale ai routes compare <route-id> --position 2 \
  --judge <integration-id>:gpt-5-mini --budget 0.50 --max-loss-rate 20 \
  --fixture "Where is my order?" --fixture-file refund.txt
```

Then run exactly what was estimated, with the quote that command printed:

```sh
gregale ai routes compare <route-id> --position 2 \
  --judge <integration-id>:gpt-5-mini --budget 0.50 --max-loss-rate 20 \
  --fixture "Where is my order?" --fixture-file refund.txt --approve <quote>
gregale ai routes compare <route-id> show <comparison-id>
```

`--yes` skips the separate approval, for a script that trusts its budget. The
comparison passes when at least 80% of the cases could be scored and the
candidate lost at most `--max-loss-rate` percent of them. An error counts as a
loss, and so does a failed check: `--require-json` wants a JSON object, and
`--expect status='"ok"'` wants that value in it. `show` exits 1 when the
comparison did not pass, so a CI job can stop there.

To compare on real calls instead, turn on `--request-log-content` for the
route's first integration and pass `--app <slug>`. The estimate lists the calls
it can use; choose them with `--capture`. The recorded answers are reused, so
only the candidate and the judge are paid for.

A comparison reads text only: tools, images and provider state are left out.

### Start a model canary from a passed comparison

Within 30 minutes, a passed comparison can start a 5% canary of the route:

```sh
gregale ai routes canary <route-id> --position 2 --comparison <comparison-id>
gregale ai routes canary <route-id> status
```

A model canary judges each call by errors, latency and cost
([Model canaries](ai-gateway-model-canaries.md#run-a-model-canary)). When what
matters is how the whole task ends, use a task canary.

## Run a task canary

A task is one piece of work your app finishes with AI, such as one support
reply, in one or more calls. A task canary measures about 10% of new tasks and
splits those in half between today's route (the control) and the new one (the
candidate). The other 90% stay on the control route.

You need:

- a live production deployment of the app;
- a [managed prompt](ai-gateway-managed-prompts.md) whose live version calls
  the control route;
- two `openai`-format routes with the `ordered` strategy. Every target names
  its model and uses an integration that is bound to the app and has a price.

### Launch it

```sh
gregale ai task-canaries launch --app support \
  --deployment <deployment-id> --prompt <prompt-id> --prompt-version 3 \
  --control <route-id> --candidate <route-id> \
  --task-type support-reply --success-rule resolved-without-escalation \
  --min-completion 80 --min-quality 90 --max-p95-ms 30000 \
  --enrollment-minutes 1440 --deadline-minutes 60
```

`--success-rule` names the rule your app uses to call a task completed; your
app applies it. `--comparison` cites a passed comparison of the two routes, and
the `--ci-*` flags cite [a CI run of an approved test file](ai-gateway-ci.md#cite-a-ci-run-in-a-canary).
Neither one promotes anything.

### Call it from your app

Your app does its tasks through the canary, at the relay Gregale gives each
instance in `GREGALE_OUTBOUND_URL`. No API key is needed. Use a new UUID for
each task, and enroll every task before you know which route it gets:

```js
const base = `${process.env.GREGALE_OUTBOUND_URL}/ai-rollouts/${process.env.CANARY_ID}/tasks/${taskId}`;
const send = async (path, method, body) => {
  const res = await fetch(base + path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: body && JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`task canary: HTTP ${res.status}`);
  return res.status === 204 ? undefined : res.json();
};

await send('', 'PUT');                                    // enroll
const answer = await send('/call', 'POST', { variables: { question } });
await send('/outcome', 'PUT', {                           // report, once you know
  event_id: outcomeId, status: 'completed', quality_passed: true,
});
```

- `/call` runs the managed prompt on the task's route. Pass the prompt's
  `variables`, or `messages` for a follow-up. A task takes up to 64 calls.
- Report `status: "failed"` without `quality_passed` when the task did not
  complete. Save `event_id` (a UUID) with the result, so that a retry sends the
  same one.
- A `GET` on the task returns its receipt: status, calls and AI cost.
- Keep your normal code path as the fallback, and use it on both `404` and
  `409`. After a redeploy, the new instances get `404`: a canary belongs to the
  deployment it was launched for, so launch a new one. A new live prompt version
  or a changed route answers `409`. Do not resend a call whose result you did
  not see: it may already have been paid for.

### Read the review and decide

```sh
gregale ai task-canaries show <canary-id> --app support
gregale ai task-canaries promote <canary-id> --app support --revision <n>
gregale ai task-canaries stop <canary-id> --app support
```

The review compares both halves by tasks completed, quality, time and cost per
completed task. It suggests the candidate only when:

- enrollment and the last task's deadline have passed;
- each half has at least 50 tasks and 10 completions, so plan for about 1,000
  tasks;
- the candidate meets your completion, quality and time limits;
- the saving is larger than the measurement's uncertainty.

`promote` works only when the review suggests the candidate, and needs the
revision that review printed. It sends **new tasks of this canary** to the
candidate; it changes no route, prompt or deployment. To finish, point the
prompt at the candidate route and deploy as usual.

If a Gregale gateway stops unexpectedly during a task's call, the call's real
cost is unknown. The review leaves such tasks out, up to 2% of each half, and
shows how many. You still pay for their calls. Above 2% it keeps them and says
`incomplete_spend`, and you cannot promote the candidate.

A call that Gregale refuses before it reaches your provider, for example at a
rate limit, costs nothing and does not stop a promotion. If every call of a task
was refused and your app still reports it completed, the review says
`incomplete_spend`: something it cannot see did the work.

Gregale stops a canary by itself when 3 of the last 10 candidate calls fail,
are slower than your limit or have no known cost. After a stop, new tasks use
the control route. Evidence that arrives after a promotion also stops it.

A canary ends after 30 days. Tasks sent to it later still work but are not
measured: on the control route, or on the candidate if you promoted it.

## Measure tasks without changing traffic

A task study gives the same report for tasks your app routes itself:

```sh
gregale ai studies create --app support --task-type support-reply \
  --control <route-id> --candidate <route-id> \
  --min-completion 80 --min-quality 90 --max-p95-ms 30000 --deadline-minutes 60
gregale ai studies show <study-id> --app support
```

Your server calls the API with an [API key](api-keys.md): `PUT
/v1/apps/{slug}/ai-task-studies/{study}/tasks/{task}` starts a task and answers
its `route_id` and `trace_id`. Send the task's AI calls to that route with the
trace in `X-Gregale-AI-Trace`, then `PUT …/outcome`. Half of the tasks get each
route.

## Let an agent do it

Agents connected over [MCP](mcp.md#compare-ai-models-and-run-task-canaries) can
read reviews and prepare a launch, promotion or stop. With an API key that may
read AI content (`secrets:read` or `admin`) they can also run comparisons. By
default a person approves anything that spends money or changes production.

## Limits

| Limit | Value |
| --- | --- |
| Comparison | 10 examples of 8 KiB, 1,024 output tokens per answer, USD 10 budget |
| Comparisons of one route | 20 a day; results are kept 30 minutes |
| Task canaries | 20 per app in 30 days, one running per prompt |
| Tasks in one canary | 50,000; 64 calls per task |
| Tasks a review leaves out after a gateway failure | 2% of each half |
| Task studies | 20 per app, 5,000 tasks each, kept 30 days |

## Related

- [AI credentials and checks for CI](ai-gateway-ci.md)
- [Model canaries, evaluations and replay](ai-gateway-model-canaries.md)
- [Managed prompts](ai-gateway-managed-prompts.md)
