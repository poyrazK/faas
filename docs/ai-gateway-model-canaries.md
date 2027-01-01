# Model canaries, evaluations and replay

Change the LLM behind your app without guessing: replay real calls on the
new model, let a judge model compare the answers, send a small share of calls
to it as a canary, and roll back a release whose AI calls get worse. Each step
goes through the [AI gateway](ai-gateway.md), with its caps and guardrails.

## Route calls across models

A route tries its targets in order across providers, and an OpenAI-format
route translates chat completions, the Responses API and embeddings for
Anthropic, Gemini, Bedrock and Vertex. Split a route's calls by weight, or send
each call first to the target with the lowest recent latency or cost that is
up:

```sh
gregale ai routes set <route-id> --target <a> --target <b> --strategy weighted --weights 70,30
gregale ai routes set <route-id> --target <a> --target <b> --strategy cost --max-ttfb-ms 1500
```

## Replay a call on other models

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

## Evaluate a model before a canary

```sh
gregale ai evaluate <route-id> --position 2 --judge <id> --judge-model gpt-5 --canary-percent 10
```

This replays 20 of your latest captured calls, or up to 200 with `--sample`
(turn on `--request-log-content` for the route's first integration), and
starts the canary only if the new model does not do worse and the judge could
score at least 80% of the calls. To compare on examples you write, with an
estimate to approve first, or to measure whole tasks instead of calls, see
[Compare AI models and promote the better one](ai-gateway-evaluation.md).

### Repeat an evaluation

One evaluation is a snapshot. To see whether a model keeps up as your traffic
changes, repeat it:

```sh
gregale ai evaluate <route-id> --position 2 --judge <id> --judge-model gpt-5 --sample 100 --every 24h
gregale ai evaluate schedules <route-id>
gregale ai evaluate list <route-id>
gregale ai evaluate unschedule <route-id> --position 2
```

- The first run starts within a minute. Each later run judges only calls captured
  since the last one, and is skipped when there are none.
- Captured calls are kept for 3 days, so with a longer interval a run judges
  the last 3 days.
- `--every` takes 6 to 168 hours. Scheduled runs count toward the 20
  evaluations a route may run per UTC day.
- Every sample is one call to the candidate and one to the judge, at your
  cost, within the integrations' caps.
- A schedule never starts a canary. It pauses when the target changes or the
  judge integration is gone; set it again to go on.

## Run a model canary

Send a share of a route's calls, such as 10 percent of traffic, to a new
model first and compare errors, latency and cost with the current one. Gregale rolls the canary back on its
own when the new model does worse; promote it when it does not:

```sh
gregale ai routes canary <route-id> --position 2 --percent 10
gregale ai routes canary <route-id> status
gregale ai routes canary <route-id> promote
gregale ai routes canary <route-id> stop
```

`--max-error-increase`, `--max-latency-increase`, `--min-calls` and `--window`
set when the canary is judged and rolled back, as for a
[prompt canary](ai-gateway-managed-prompts.md#canary-a-new-version).

## Compare deployments and gate releases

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

## Related

- [AI gateway](ai-gateway.md): integrations, caps and errors.
- [Compare AI models and promote the better one](ai-gateway-evaluation.md):
  comparisons on your examples and canaries judged by completed tasks.
- [Managed prompts](ai-gateway-managed-prompts.md): canary and evaluate a new
  prompt version.
- [Tags, traces and quality](ai-gateway-usage-quality.md): rate calls and score
  them with a judge model.
