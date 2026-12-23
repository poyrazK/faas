# AI guardrails, content policy and moderation

The [AI gateway](ai-gateway.md) checks calls before they reach the provider
and answers before your app sees them. Guardrails limit what each app may ask
for; the content policy redacts or blocks personal data, secrets and your own
terms; moderation checks requests and answers with a model.

## Limit what an app may call

Give each bound app its own per-minute limits, model allow-list and output
ceiling:

```sh
gregale ai guardrails <id> --app my-api --rpm 60 --tpm 200000
gregale ai guardrails <id> --app my-api --models 'gpt-5-mini,claude-*' --max-output-tokens 2048
```

`--models` takes model names, or prefixes ending in `*`. Pass `none` to remove
a limit. A call for a model outside the list answers
`403 outbound_ai_model_not_allowed`, and one that asks for more output tokens
than the ceiling answers `400 outbound_ai_max_tokens_exceeded`. Per-minute
limits answer `429 outbound_rate_limited` with `Retry-After`.

## Redact or block personal data and secrets

The content policy finds e-mail addresses, payment card numbers, IBANs, and API
keys, tokens and private keys in a request before it leaves Gregale. Each
detector is `off`, `redact` or `block`. Blocked terms refuse any request that
contains them, ignoring case:

```sh
gregale ai content-policy <id> --email redact --payment-card redact --iban redact --secrets block
gregale ai content-policy <id> --block-term "internal-codename" --block-term "project falcon"
gregale ai content-policy <id> --clear-terms
```

Flags you leave out keep their values. A blocked request answers
`400 outbound_ai_content_blocked`; the problem names the detector, never the
content. Request bodies the content policy inspects are limited to 4 MiB
(`413 outbound_ai_request_too_large`).

## Check the model's answers

The same detectors, your blocked terms and the moderation check can run on the
model's answer before your app sees it, streamed answers included:

```sh
gregale ai content-policy <id> --response-email redact --response-secrets block --response-terms block
```

A blocked answer returns `422 outbound_ai_response_blocked`, naming the
detector. When a response guardrail cannot check an answer, the call returns
`502 outbound_ai_response_unchecked` rather than the unchecked answer.

## Moderate requests and answers

Check requests for prompt injection, harassment, hate, self-harm, sexual
content, violence or illicit instructions, with OpenAI's moderation endpoint
or any chat model you choose, then flag or block them:

```sh
gregale ai content-policy <id> --moderation block --moderation-kind openai_moderation \
  --moderation-integration <check-id>
gregale ai content-policy <id> --moderation block --moderation-kind classifier \
  --moderation-integration <check-id> --moderation-model gpt-5-nano --moderation-categories prompt_injection
gregale ai content-policy <id> --response-moderation flag
```

- `--moderation-kind classifier` needs `--moderation-model`;
  `--moderation-categories` takes a comma-separated list.
- A blocked request answers `400 outbound_ai_content_flagged`, and
  `X-Gregale-AI-Moderation` names the category. A blocked answer returns
  `422 outbound_ai_response_flagged`.
- If the check itself fails, a `block` policy fails closed with
  `503 outbound_ai_moderation_unavailable` unless you set
  `--moderation-on-error allow`; a `flag` policy lets the call through.
- Each checked call costs one call of the check integration first, billed by
  the provider to that integration's key.

## What is not checked

- A realtime (WebSocket) session's audio cannot be checked, so an integration
  whose content policy checks requests or responses refuses realtime sessions
  with `403 outbound_ai_realtime_policy_unenforceable`.
- OpenAI batch input files are not checked by the content policy, and batches
  are not moderated.

## Related

- [AI gateway](ai-gateway.md): caps, limits and every error code.
- [Tags, traces and quality](ai-gateway-usage-quality.md): stop agent tasks
  that loop, and score answers with a judge model.
