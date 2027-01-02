# Write an agent in TypeScript

Write an agent as a TypeScript file, and Gregale hosts all of it: the model
loop, the tools, the limits and the history. You do not run a server.

Agents in TypeScript must be enabled for your account.

## Start from an example

```sh
gregale init --template agent-node --path ./support
cd support
npm install
npm test
```

The test runs the agent with a scripted model, so it needs no key. The
`README.md` has the few commands to deploy it.

## Write the agent

```yaml
# gregale.yaml
agents_only: true
agents:
  - name: support
    code: agents/support.ts
```

```ts
// agents/support.ts
import { anthropic, defineAgent, defineTool } from '@gregale/sdk-node/preview/agents';
import { z } from 'zod';

const lookupOrder = defineTool({
  name: 'lookup_order',
  description: 'Looks up an order by its number.',
  inputSchema: z.object({ id: z.string() }),
  readOnly: true,
  run: async ({ id }) => {
    const response = await fetch(`https://api.example.com/orders/${encodeURIComponent(id)}`, {
      headers: { authorization: `Bearer ${process.env.SHOP_KEY}` },
    });
    if (!response.ok) throw new Error(`the shop answered ${response.status}`);
    return response.json();
  },
});

export default defineAgent({
  model: anthropic({ model: 'claude-sonnet-5-6', maxTokens: 1024 }),
  system: 'You answer questions about orders. Look the order up first.',
  tools: [lookupOrder],
  secrets: { SHOP_KEY: { from: 'shop/SHOP_KEY', testFrom: 'shop/SHOP_KEY_TEST', hosts: ['api.example.com'] } },
  prompt: (inputs: { question: string }) => inputs.question,
  output: z.object({ answer: z.string() }),
  timeout: '2m',
  budgetUsd: '0.10',
});
```

`gregale.yaml` holds the name and the file. Every other setting is in the code.
The project needs a `package.json` and a committed lockfile. The model key stays
in an [AI integration](ai-gateway.md) of your account.

## Say what a tool may do

| Setting | Meaning |
|---|---|
| `readOnly: true` | The tool changes nothing. It also runs in test cases |
| `requiresApproval: true` | A person decides on each call |
| `untrusted: true` | The tool returns text an outsider may have written. After it, tools that act need a person |

Gregale is asked before each call of a tool. If it cannot be reached, the tool
does not run.

A tool that is not `readOnly` runs in a test case only when the case lists it in
`allowTools`.

### Decide by the input

```ts
toolRules: [
  { tool: 'refund', when: [{ argument: 'amount', op: 'more_than', value: 100 }], mode: 'approve', reason: 'over 100' },
],
toolLimits: [{ tool: 'refund', calls: 5, sum: { argument: 'amount', max: 200 }, over: 'approve' }],
```

A rule changes the mode of the calls whose input meets every condition, and a
limit bounds what one run may do. Both work for your own tools, platform tools,
and the tools below. They apply outside your code, so the model cannot talk its
way around them.

### Use tools that run elsewhere

| Setting | Gives the agent |
|---|---|
| `platformTools` | Gregale's sandbox, browser and desktop |
| `webSearch` | a web search, with the key in one of your integrations |
| `connections` | the tools of an MCP server: your own, or one your customers sign in to |
| `callerTools` | tools that your own server answers |

[Keep agents in your repository](agents-as-code.md) explains each of them. The
settings are the same there, written `web_search` instead of `webSearch`.

## Reach your own services

A run has no network until the agent asks for it.

- `network: { allow: ['api.example.com'] }` opens a host and the names below it,
  on ports 80 and 443.
- `secrets` names a value of a [secret group](secret-groups.md). Your code sees
  a placeholder, and Gregale puts the value into requests to `hosts`. The value
  never enters the agent's machine.
- `{ host: 'db.example.com', port: 5432 }` opens another port, on a paid plan.
- `exposed: true` gives the code the value itself, for what a request header
  cannot do, such as a database password. Gregale then cannot limit where the
  code sends it.

- `privateAccess` opens your internal apps and the services behind a connector.

Previews, tests, replays and `agent dev` get the value of `testFrom`, never the
live one.

A run with a network or secrets is also billed while it waits for the model.

## Keep results good

| Setting | Does |
|---|---|
| `tests` | test cases that a new version must pass before it is released |
| `rollout` | gives a new version a share of the runs first |
| `outcomeChecks` | fails a run unless a query, a file or a page shows the work was done |
| `scoring` | has a model grade a sample of the runs |
| `memory` | gives later runs the facts that earlier ones found |
| `fanout` | tries each task several times and keeps the best result |
| `loopLimit` | stops a run that repeats the same tool calls |

Each works as described for
[agents declared in YAML](agents-as-code.md). Some must be enabled for your
account; a deploy with one that is not fails and says which.

Three settings exist only in YAML: `checkpoints`, `offer`, and comparing
results with a judge or with other presets in `fanout`.

## Try it

```sh
gregale agent dev support --local --input '{"question": "Where is order 7?"}'   # on your machine
gregale agent dev support --input '{"question": "Where is order 7?"}'           # one run on Gregale
gregale agent test support                                                      # the test cases
```

`--local` takes the model key from your environment. Gregale's network rules and
approvals do not apply there.

In a unit test, `runAgentLocally(agent, { model, inputs })` runs the agent with a
scripted model. The example has one.

## Call it from your server

```ts
import { agentClient } from '@gregale/sdk-node/preview/agents';
import type support from './agents/support.js';

const { output } = await agentClient<typeof support>('support').run({ question: 'Where is order 7?' });
console.log(output.answer);
```

The client takes the types of the agent: its inputs from `prompt`, its result
from `output`. It reads the key from `GREGALE_API_KEY`. Keep that key on your
server.

| Method | Does |
|---|---|
| `run(inputs, options)` | starts a run and waits for its result |
| `start(inputs, options)` | starts a run and returns its ID |
| `result(runId)` | waits for a run that you started |
| `cancel(runId)` | asks Gregale to end a run |

- A run that does not succeed throws an `AgentRunError` with its `runId` and the
  reason as `code`.
- `dedupeKey` starts at most one run per key, for example per incoming message.
- Set `untrusted: true` when the input is text from an outsider, such as an
  email. Tools that act then need a person.
- To stop waiting, pass a `signal`. The run goes on until you cancel it.

Schedules, webhooks, GitHub, conversations and other agents start these agents
in the same way as agents declared in YAML: see
[Keep agents in your repository](agents-as-code.md#start-runs-with-triggers).
