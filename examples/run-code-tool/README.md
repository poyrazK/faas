# Give an agent a `run_code` tool

An agent that writes code needs somewhere safe to run it. Here each tool call
runs in its own Firecracker microVM on Gregale, with no network and nothing
kept afterwards. The model's calls stay in your process.

| File | SDK |
| --- | --- |
| [`run-code.mjs`](run-code.mjs) | The tool: its description, its parameters and the call to Gregale |
| [`claude.mjs`](claude.mjs) | Claude, with the Anthropic SDK's tool runner |
| [`openai.mjs`](openai.mjs) | OpenAI Agents SDK |
| [`vercel-ai.mjs`](vercel-ai.mjs) | Vercel AI SDK, with any model provider |

Use this for one-off code: arithmetic, parsing, checking an algorithm. When the
agent needs packages, files that persist or a network, give it a
[sandbox session](../../docs/sandbox-beta.md) instead.

## Run it

You need Node.js 22.10 or newer and a Hobby, Pro or Scale plan.

```sh
npm install
export GREGALE_API_KEY=...   # gregale key create my-agent --scopes runs:write
ant auth login               # or set ANTHROPIC_API_KEY, ant CLI: https://platform.claude.com/docs/en/cli-sdks-libraries/cli/quickstart
node claude.mjs "What is the 200th prime, and what do its digits add up to?"
```

`openai.mjs` reads `OPENAI_API_KEY`. `vercel-ai.mjs` reads `ANTHROPIC_API_KEY`;
change its `model` line to use another provider. Model calls and runs are billed
by their providers.

To keep the provider key on Gregale's [AI gateway](../../docs/ai-gateway.md#outside-gregale),
use an AI access token as the API key and set the base URL:

| File | Base URL |
| --- | --- |
| `claude.mjs` | `ANTHROPIC_BASE_URL=https://ai.gregale.dev/i/<integration-id>` |
| `openai.mjs` | `OPENAI_BASE_URL=https://ai.gregale.dev/i/<integration-id>/v1` |
| `vercel-ai.mjs` | `ANTHROPIC_BASE_URL=https://ai.gregale.dev/i/<integration-id>/v1` |

`npm test` runs all three SDKs against a local fake server. It needs no key and
makes no billed call.

## Before production

- **Treat output as untrusted.** The model wrote the code, and the code wrote
  the output. Do not execute it or render it as HTML unescaped.
- **Keep the limits on your side.** `run-code.mjs` sets the time limit; the
  model cannot raise it.
- **Expect parallel calls.** A model can ask for several runs at once, and your
  plan caps unfinished runs (Hobby 1, Pro 5, Scale 20). A refused run reaches
  the model as an error, and it can try again.
- **Use a narrow key.** `runs:write` can start and read its own runs and
  nothing else.
