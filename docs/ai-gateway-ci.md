# AI credentials and checks for CI

Give a laptop or a CI job its own small AI budget instead of your provider key,
and make sure the test file your team approved is the one CI runs. Credentials
work through the [AI gateway](ai-gateway.md). This feature is in beta on Hobby,
Pro and Scale.

## Issue a credential

A credential is limited to one app, one [AI integration](ai-gateway.md#set-up)
bound to that app, the models you name and a budget. It expires by itself:

```sh
gregale ai dev issue --app support --name ci-replies \
  --integration <integration-id> --model gpt-5-mini \
  --budget 0.50 --hours 24 --token-out ./ai-token
```

`--token-out` writes the credential to a new private file. Without it, the
credential is printed once. Store it as a secret in your CI system, and keep it
out of Git.

See what it spent, or end it early:

```sh
gregale ai dev status --app support
gregale ai dev revoke <credential-id> --app support
```

## Call a model with it

Send the credential to `https://ai.gregale.dev/i/<integration-id>` as the API
key. Every request needs the environment it was issued for and an output
limit:

```sh
curl "https://ai.gregale.dev/i/$INTEGRATION_ID/v1/chat/completions" \
  -H "Authorization: Bearer $GREGALE_AI_TOKEN" \
  -H "X-Gregale-AI-Environment: development" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-5-mini","max_completion_tokens":300,"messages":[{"role":"user","content":"Where is my order?"}]}'
```

It works for text answers on OpenAI chat completions (`/v1/chat/completions`),
Anthropic messages (`/v1/messages`) and Gemini (`:generateContent`). Tools,
images and batches are refused.

When the budget is spent, calls answer `429 outbound_ai_development_budget`.
Issue a new credential to continue.

### Use it for a pull request preview

```sh
gregale ai dev issue --app <preview-app> --name pr-check --environment preview --approve-preview \
  --integration <integration-id> --model gpt-5-mini --budget 0.50 --hours 4
```

The credential lasts at most 24 hours and ends when the preview closes. All
credentials of one preview share the first one's budget.

## Pin the test file your team approved

Keep your AI test cases in a file in Git. After a review, approve that exact
version:

```sh
gregale ai dev approve --app support --suite replies --version 2 --file tests/ai/replies.json
```

In CI, check the file before you use it:

```sh
gregale ai dev check --app support --suite replies --version 2 --file tests/ai/replies.json
```

`check` exits with an error when the file is no longer the approved one, for
example because a pull request made a test easier. Gregale keeps only the
file's SHA-256, not its content, and does not run the tests: your CI job does.
Approve a changed file as a new version.

A key with read access is enough for `check`. Issuing, revoking and approving
need deploy access, so keep such a key away from jobs that run code from forks.

## Cite a CI run in a canary

When you launch a [task canary](ai-gateway-evaluation.md#run-a-task-canary),
add the CI run that passed the approved file:

```sh
gregale ai task-canaries launch --app support ... \
  --ci-run 1234567890 --ci-suite replies --ci-version 2 --ci-file tests/ai/replies.json
```

Gregale refuses the launch when that version was not approved for the app. That
the run passed is your statement: Gregale does not ask your CI system.

## Limits

| Limit | Value |
| --- | --- |
| Budget | USD 10 per credential |
| Lifetime | 1 to 168 hours; 24 for a preview |
| Models | 8 per credential |
| Live credentials | 20 per app |
| Calls | 1,000 per credential |
| Request | 32 KiB, 1,024 output tokens |

## Related

- [Compare AI models and promote the better one](ai-gateway-evaluation.md)
- [AI access tokens](ai-gateway.md#outside-gregale): longer-lived tokens that
  act as an app, without a budget of their own.
