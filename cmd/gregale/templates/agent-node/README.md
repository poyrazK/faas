# An agent in TypeScript

`agents/support.ts` answers questions about orders. Gregale hosts the whole
agent: the model loop, its tools, its limits and its history. There is no
server to run.

| File | What it is |
|---|---|
| `gregale.yaml` | names the agent and its file |
| `agents/support.ts` | the agent: model, tools, result, limits and test cases |
| `agents/orders.ts` | sample orders; replace it with your own data |
| `test/support.test.ts` | runs the agent with a scripted model, without a key |
| `ask.ts` | calls the deployed agent with its types |

Agents in TypeScript must be enabled for your account, and hosted agents need
the Hobby plan or above. You need Node 22.18 or later.

## Try it on your machine

```sh
npm install
npm test            # no model key, no cost
npm run check       # types
ANTHROPIC_API_KEY=sk-ant-... gregale agent dev support --local \
  --input '{"question": "Who delivers order A-1001?"}'
```

Commit the lockfile that `npm install` writes: the deploy installs from it.

## Deploy

```sh
gregale agent validate
gregale deploy --create-only --name <slug>
ANTHROPIC_API_KEY=sk-ant-... gregale add ai --app <slug> --provider anthropic --name anthropic --no-env
gregale deploy --name <slug>
```

The deploy builds the agent and runs its two test cases first. Each one is a
real run that you pay for. If one fails, the version that is live stays.

## Call it

Give your server an API key that may start runs, then:

```sh
GREGALE_API_KEY=... node ask.ts "Who delivers order A-1001?"
```

`agentClient<typeof support>('support')` knows what the agent takes and returns,
so a wrong input is a type error. Keep the key on your server.

## Next

- To call your own API from a tool, add `network` and `secrets` to the agent.
- A tool that changes something must not be `readOnly`. With
  `requiresApproval: true` a person decides on each call.
- Guide: https://gregale.dev/docs/agents-typescript
