# Managed prompts

Keep prompts on Gregale instead of in code. Push a prompt file as an immutable
version, call it by name with variables, and roll a new version out, canary it,
evaluate it or roll it back without a deploy. Each version's calls, cost and
feedback are counted apart. Managed prompts run through the
[AI gateway](ai-gateway.md), so its caps and guardrails apply.

## Write and push a prompt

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

## Canary a new version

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

## Evaluate a version against the live one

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

## Call a prompt from your app

Apps call a prompt with a `POST` to `$GREGALE_OUTBOUND_URL/p/<name>`, which
is what `aiPrompt` and `ai_prompt` do. The body carries `variables`, optional
extra `messages`, `stream`, and `version` to pin one version instead of the
live or canary one.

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

## Limits

A version holds 1 to 32 messages and at most 50 variables; its messages,
defaults and parameters are at most 64 KiB, and a prompt keeps at most 200
versions.

## Related

- [AI gateway](ai-gateway.md): integrations, caps and errors.
- [Model canaries, evaluations and replay](ai-gateway-model-canaries.md):
  change the model behind a route the same careful way.
- [Tags, traces and quality](ai-gateway-usage-quality.md): rate calls and watch
  quality drift.
