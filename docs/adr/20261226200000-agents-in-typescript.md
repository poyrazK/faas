# ADR-20261226200000: Agents written in TypeScript, hosted by Gregale

Date: 2026-12-26
Status: Accepted for build (owner decisions D1–D5 below, 2026-12-26)
Amends (when accepted):

- [ADR-20261027090010](20261027090010-agent-runs-and-agent-step.md) and
  [ADR-20261030125501](20261030125501-stateless-agents-on-functions.md), which
  say Gregale builds no agent SDK and no loop;
- [ADR-20261223120000](20261223120000-agents-as-code.md) §1, §2, §5 and §6: an
  agent may be defined in code, and its definition is then known after the
  build;
- [ADR-20261224110000](20261224110000-restart-lost-agent-runs.md): when a lost
  run of such an agent may start again (§5).

Builds on: [ADR-20261211080000](20261211080000-workflow-agent-loop.md) (the
SDK's agent loop), [ADR-20261027090016](20261027090016-agent-capability-gateway.md)
(capability gateway), [ADR-20261208174206](20261208174206-sandbox-credential-brokering.md)
(secrets the guest never sees), [ADR-20261117185346](20261117185346-agent-egress-gateway.md)
(agent egress), [ADR-20261224213000](20261224213000-agent-conversations.md)
(conversations)

## Context

A developer who wants an agent with tools of their own has two ways today, and
neither is a hosted agent they simply write:

| Way | What is missing |
|---|---|
| `defineAgent` and `runAgent` in the Node or Python SDK | It needs an app with a workflow handler around it. No test cases that hold a release, no replay, no gradual rollout, no GitHub trigger |
| `agents:` in `gregale.yaml` | A prompt for Codex or Claude Code. Own tools need an MCP server hosted elsewhere, or a Dockerfile and a program that follows the file contract |

Two facts in the code shape the answer:

- **An agent run has no network device.** Its VM reaches only the capability
  gateway, so a tool in it cannot call an API today.
- **A deployment pins its agent versions when it is created**, and the pins
  never change. A definition written in code is known only after a build.

## Owner decisions

- **D1.** Gregale hosts the whole agent: loop, tools and access. An app is not
  needed. This reverses "no harness by Gregale". Harness presets, own images
  and stateless agents stay as they are.
- **D2.** Tools run on Gregale, in the agent's own microVM, not in the
  customer's app.
- **D3.** Node first, then Python with the same shape.
- **D4.** A secret may be put into the agent's VM when the definition says
  `exposed: true`, so that database drivers work (§6). It is the first exception
  to "no credential enters a VM" (ADR-20261027090016).
- **D5.** This comes before test results on pull requests.

## Decision

### 1. What a developer writes

```ts
// agents/support.ts
import { defineAgent, defineTool, anthropic } from '@gregale/sdk-node/preview/agents';
import { z } from 'zod';

const refund = defineTool({
  name: 'refund',
  description: 'Refunds an order.',
  inputSchema: z.object({ id: z.string() }),
  requiresApproval: true,
  run: async ({ id }, { idempotencyKey }) => {
    const response = await fetch('https://api.stripe.com/v1/refunds', {
      method: 'POST',
      headers: {
        authorization: `Bearer ${process.env.STRIPE_KEY}`,
        'idempotency-key': idempotencyKey,
      },
      body: new URLSearchParams({ payment_intent: id }),
    });
    if (!response.ok) throw new Error(`Stripe answered ${response.status}`);
    return { refunded: true };
  },
});

export default defineAgent({
  model: anthropic({ model: 'claude-sonnet-5-5', maxTokens: 2048 }),
  system: 'You answer questions about orders. Refund only when asked.',
  tools: [refund],
  platformTools: ['sandbox', 'browse'],
  secrets: { STRIPE_KEY: { from: 'payments/STRIPE_KEY', hosts: ['api.stripe.com'] } },
  output: z.object({ answer: z.string(), refunded: z.boolean() }),
  timeout: '5m',
  budgetUsd: '0.50',
  triggers: [{ schedule: '0 7 * * 1' }],
  tests: [{
    name: 'no-surprise-refund',
    inputs: { question: 'Where is order 7?' },
    expect: [{ pointer: '/refunded', equals: false }],
  }],
  rollout: { share: 20, runs: 10 },
});
```

```yaml
# gregale.yaml
agents_only: true
agents:
  - name: support
    code: agents/support.ts
```

- **One agent API.** `defineTool` is the function `@gregale/sdk-node/workflows`
  already has, with the same fields, so a tool works in both places.
  `defineAgent` takes the same `model`, `system`, `tools` and `maxTurns`, plus
  the hosted settings. Schemas may be a JSON Schema or a Zod 4 schema, in both.
- **The name is in `gregale.yaml`, everything else is in the code.** The deploy
  must know an agent's name before it builds, to check its owner and pin its
  version. `name` and `code` are the only keys of such an entry; any other key
  is refused, so that no setting has two homes. `gregale.yaml` stays the one
  list of what a project has (ADR-20261107180000).
- The settings mean what the yaml keys of the same purpose mean, and pass the
  same checks. Yaml agents keep working, and both kinds may be in one file.
- The input of a run is its prompt when it has one, otherwise its inputs as
  JSON. `prompt: (inputs) => string` in the definition replaces that.

### 2. One run

- A run is an ordinary agent run: own VM, queue, budget, timeline, billing and
  deliveries. The command is a small runner that ships in the SDK. It imports
  the agent, runs the loop and writes `output/result.json`.
- The loop is `runAgent`'s, taken out of the workflow journal: model call, tool
  calls, repeat, until the model stops or a limit is reached. The journal
  behind it becomes an interface with two implementations, workflow and run.
- `output` becomes the version's `result_schema`. The model must answer through
  a tool of that shape, which the runner adds. When the schema changes the
  value, the tool has the shape that goes in and `result_schema` the one that
  comes out; a transform must say what it returns. Without `output`, the result is
  `{ "reply": <text> }`, which conversations already read.
- The runner saves the messages in the workspace after each turn. A
  conversation's next turn, or `continue_from`, goes on from them. When no
  workspace is left, the transcript is used, as for every agent.
- Model calls go through the gateway, so no model key enters the VM. A
  definition names an AI integration when the account has more than one for
  that provider.

### 3. The build and the definition

- Gregale builds the folder of the nearest `package.json` at or above the file
  and inside the source root, in a builder VM (ADR-003). It uses the lockfile,
  and refuses a project without one. No Dockerfile is needed: Gregale makes one
  and then follows the path of images built from the repository.
- **The builder also reads the definition.** It imports the file and writes the
  settings as JSON next to the image. That process has no secrets and no
  network, and at most `AgentDefinitionReadSec`. Code that needs a secret or a
  connection when it is imported fails there, and the error says to move it
  into the tool.
- **The JSON is untrusted**, like all output of a build. apid parses it with
  the parser and the checks of the yaml section.
- **The version is created before its definition is known.** The deploy creates
  a version with the digest of the folder and pins it, so pins stay unchangeable.
  When the image is ready, one transaction fills in the definition, once. A
  version without one is `pending`: it takes no run and is in no list. A deploy
  that carries pins forward, a rollback and a preview work as they do now.
  `gregale agent get` shows the newest version that is ready. A version that
  only previews pinned leaves the agent's description as it is; the first other
  deploy that pins it brings its own.
- Names of integrations, buckets and endpoints, and the plan's limits, are
  checked at that moment and not when the deploy is created. A mistake fails
  the release with `agent_definition_invalid`, naming the setting. The live
  release stays.
- **A refused definition is not final.** The same content deployed again is
  checked again: an integration that was missing may exist now, or the plan may
  have changed.
- **A full image list makes room.** Every change of the code is a new image, so
  an account reaches `AgentImagesPerAccount` in normal work. The image unused
  the longest then goes, when no run, deployment or rollout needs it and it was
  not used for `AgentImageEvictIdle`. Otherwise the limit error stays.
- **An unrelated change must not cost test runs.** In an agents-only repository
  the folder is the whole repository, so a new README is a new version. The
  build therefore also records a digest of the bundle, its native packages and
  the definition. When it equals that of the version that takes all runs, the
  test results of that version count and no rollout starts.
- **One bundle.** The agent, its packages and the SDK's program around it become
  one file, from an entry that Gregale generates (`pkg/agentcode`). The image
  holds that file and not `node_modules`: the SDK alone has 34,791 files. The
  CLI bundles the same way. Packages with native code do not work yet; the build
  says so.
- `gregale agent validate` builds the bundle and reads the definition on the
  developer's machine.

**All settings (amendment 2027-01-02).** `defineAgent` takes every setting of
a yaml agent, in camel case: `sensitive`, `toolRules`, `toolLimits`,
`loopLimit`, `webSearch`, `connections`, `callerTools`, `privateAccess`,
`memory`, `scoring`, `outcomeChecks`, `fanout` and `pauseDuringModelCalls`. The
same checks and account gates apply as for yaml. Rules and limits also govern
the agent's own tools, because the gateway decides about those too (§5). An
own tool may not have the name of a caller tool or a connection's tool.

Left out: `checkpoints`, and a judge or other presets in `fanout`, which need a
preset's own session or command; and `offer`, which is not decided.

What a run is told beside its prompt (facts of earlier runs, why an earlier try
failed) is in `/input/notes.txt`, and the runner adds it to the first message.
In `prompt.txt` it would take the place of the run's inputs.

One file, `sdk/node/test/fixtures/agent-definition.json`, holds the names of
all of them. The SDK's tests compare it with what `agentDefinition` writes, and
the server's tests with the same agent in yaml.

### 4. Two machines when the agent needs a shell

- **Text from a model is never run as code in the agent's own VM.** There is no
  built-in shell or file tool there. The SDK documents that a tool must not
  offer one.
- `platformTools: ['sandbox']` gives the model `gregale_sandbox`: commands and
  files in a second microVM, with its own network rules and none of the agent's
  secrets. It starts at the first use and is billed as a session.
- `browse` and `browser` are the gateway's tools of the same purpose. Tools of
  `connections` appear next to the agent's own.
- So the boundary between secrets and model-written commands is a VM, not a
  process or a user inside one.

### 5. The gateway admits every tool call

Before a tool of the agent runs, the runner asks the gateway, over the relay it
already has: `admit(tool, input)`. The gateway answers with an ID for the call,
after a person's decision when one is needed, or refuses with the reason. It
gets the input and not only a digest, because a person reads it before deciding.
Input the tool's schema refuses is never sent, and retries of a tool are one call. After the tool, the runner
reports how it ended. One call therefore gives these agents what gateway tools
have:

| | |
|---|---|
| Budget | counts toward `tool_calls` |
| Approval | `requiresApproval` uses the existing approvals, notifications and decision route, and the run waits as it does now |
| Taint | once the run has read untrusted content, a tool that is not `readOnly` follows `taint_mode` (`taintMode` in the code). A tool whose results an outsider may have written says `untrusted: true`, and the gateway marks the run when it admits the call, so a lost report changes nothing |
| Test, dev and replay runs | a tool that is not `readOnly` is refused unless allowed by name (`allowTools` in a test case, `--allow-tool` for `agent dev` and `agent replay`). In a dev run a tool with `requiresApproval` also runs when a person agrees |
| Timeline | `tool_started`, `tool_finished`, `tool_refused` |

- Tools are not `readOnly` unless they say so.
- If the gateway cannot be reached, the tool does not run.
- **What this does not promise.** The runner asks from inside the VM, and the
  tool is the customer's code. The gateway stops a model that was talked into
  something, not a program that skips the question. The network rules (§6) hold
  for both.
- **Lost runs.** The gateway cannot see what a tool did outside. A run in which
  a tool that is not `readOnly` was admitted counts as having acted, and is not
  started again.
- Each call has a stable `idempotencyKey` for the API it calls.

### 6. Network and secrets

- **Default: none.** An agent without `network` or `secrets` has no network
  device, as today.
- `network: { allow: ['api.example.com'] }` opens the listed names, and
  the names below them, on ports 80 and 443. Placeholders are only replaced on 443.
  The run's VM then gets the network path of a `web` sandbox session: the agent
  egress gateway, its own addresses, the platform's deny ranges, connection
  caps and the connection log. There is no "allow everything".
- **A secret does not enter the VM unless it is exposed.** `secrets` names a value in a secret group and
  the hosts it may go to. The tool sees a placeholder in its environment, and
  the egress proxy puts the value into requests to those hosts. The hosts join
  the allow list. secretd opens the value when the run starts, so a rotation
  applies to the next run.
- **The group must be linked** to the agent's app or to an environment of its
  project (`gregale secret-group link`). Otherwise code alone could send any
  group of the account to a host of its choice. The release fails with
  `agent_secret_not_linked`, and secretd checks the link again at each run.
- **secretd decides live or test**, not agentd. agentd sends only the run and
  its lease. secretd reads the run, picks the value, makes the placeholders and
  the run's certificate authority, writes the audit row, and seals all of it so
  that only vmmd can open it. A run gets the live value only if the agent is
  active and all of these hold:
  - Its trigger is not dev or test.
  - No workflow of a preview or of another environment started it. A member of
    a fan-out counts as the run that fans out.
  - Its version was released: a rollout released its content, or a production
    deployment that serves or served pins it, as a canary does. A version that
    a rollout took back is not released.

  A run that a caller starts with an account key counts as a customer's run,
  whatever the caller is, because the key does not say.
- The definition is stored with the version (`agent_versions.egress`), so a
  rollback also brings back the old hosts and secrets.
- A component that is older than this fails closed: the run ends when vmmd does
  not confirm the network, or when the guest does not know the trust settings.
- A run whose program is replaced (another preset, a test command, a judge)
  gets no network and no secrets.
- A brokered secret works in a header or a query field over HTTPS. It does not
  work for a signature that the tool computes, or for a protocol that is not
  HTTPS. Those need an exposed secret.
- **Exposed secrets (D4).** `DATABASE_URL: { from: 'payments/DATABASE_URL',
  exposed: true }` puts the value itself in the environment of the agent's
  process. `hosts` cannot be set next to it. A database's address is opened with
  `network: { allow: [{ host: 'db.example.com', port: 5432 }] }`, under the
  rules sandbox sessions have for other TCP ports: a public name with one port,
  no mail or DNS port, and a paid plan. The deploy log and `gregale agent
  validate` name the secrets that are exposed. An agent whose secrets are all
  exposed and that lists no names has no network device.
- **Where an exposed value is replaced.** The value never goes to the second
  machine (§4). The SDK replaces it with `***` in what a tool returns or throws,
  so it does not reach the model, the timeline, recorded content or the saved
  conversation. vmmd replaces it in the log, the result and the output files,
  also when a log line arrives in pieces. Both look for the value as it is and
  as JSON writes it, so it must have at least 8 bytes. What this does not
  catch: a value the code encodes or takes apart, a file the code writes into a
  kept workspace, and whatever the code sends to a host it may reach. The guide
  says so.
- **An exposed secret without a value is not set.** A run that may not have the
  live value and has no `testFrom` finds the variable missing, and its log
  names it. A stand-in value would only fail later and less clearly.
- **Previews, `agent dev`, test cases and replays never get the live value.** A
  secret group holds one value per key, so the definition names a second one:
  `testFrom: 'payments/STRIPE_KEY_TEST'`. The key's name differs because two
  groups that are linked to one app cannot both have a key of the same name. Without it, such a run has no value
  for that secret, and the host of a brokered one answers as it does to a wrong
  key.
- **Operators must bind secrets to accounts first.** secretd gives a proxy only
  values that apid bound to their account (`FAAS_RUNTIME_SECRET_BINDING=account`,
  ADR-20261023173624). A value that was stored before that is refused, and the
  run fails with `secrets_unavailable`, until it is saved again or migrated.
- **Cost:** a VM with a network device or secrets is not paused while it waits
  for the model, as pausing is built for runs without them, and it always cold
  boots.
  Such a run is billed for those seconds. The guide states the cost.

### 7. Developing

| Command | Does |
|---|---|
| `gregale init --template agent-node` | an agent with one tool, one test and `gregale.yaml` |
| `gregale agent dev <name> --local` | runs the agent in Node on the developer's machine, with keys from its environment. Prints that Gregale's network rules and approvals do not apply |
| `gregale agent dev <name>` | builds and runs it on Gregale |
| `gregale agent test`, `replay`, `rollout`, `gregale deploy` | as for yaml agents |

`runAgentLocally(agent, { model, inputs })` runs an agent in a unit test with a
scripted model, as `runWorkflowLocally` does.

Callers use the existing doors: the API, conversations, triggers, workflows and
other agents. A client with types from the definition,
`agentClient<typeof support>('support').run({ question })`, comes with slice 5.

### 8. Gating

An internal capability of its own, `agent-sdk`, below `agents-as-code`. Without
it, `code` is an unknown key on every deploy path. The SDK is on npm already, so
its entry point is `@gregale/sdk-node/preview/agents` until launch and
`@gregale/sdk-node/agents` after it.

## Limits

New values for `pkg/api/limits.go`:

| Limit | Value |
|---|---|
| `AgentDefinitionReadSec` | 10 |
| `AgentDefinitionMaxBytes` | 256 KiB |
| `AgentCodeToolsMax` | 64 |
| `AgentToolAdmitTimeoutSec`, without a person's wait | 5 |

Secrets and hosts use the sandbox limits (`SandboxCredentialsMax`,
`SandboxCredentialHostsMax`). Run time, memory, tool calls and test cases use
the agents' limits by plan.

`AgentImagesPerAccount` (10 on Hobby) was set for hand-written Dockerfiles.
Today a full pool refuses the deploy, and an unused image stays for 24 hours.
Here each change makes an image, so ten changes in a day would block a Hobby
account. Slice 1 makes a full pool remove the longest unused image that no
release or run needs, and refuse only when there is none.

## Slices

1. **Write and run.** The SDK entry point, the runner, the build, the
   definition and `agent dev`, also `--local`. Tools that compute, platform
   tools and model calls work. Tools that call the internet do not yet.
2. **Admission of tool calls** (§5). Before the network, so that no tool can act
   outside without approvals, taint and the test policy.
3. **Network and secrets** (§6), with metal tests and `leakcheck`.
4. **Exposed secrets and TCP ports** (D4), with metal tests.
5. **Launch parts:** typed client, starter, guide and a production journey.
6. **Python.**

Slices 1 to 3 are the smallest useful product. Nothing is offered to customers
before slice 3.

## Tests that must exist

- A settings object in code and the same settings in yaml give equal versions.
- A definition with an unknown key, a bad value or too many bytes fails the
  release, and the live one stays.
- A pending version takes no run, and its definition is written only once.
- A change outside the bundle runs no test case and starts no rollout.
- A tool that is not `readOnly` does not run without the gateway's answer, in a
  test run, or while an approval is open.
- A run in which such a tool was admitted is not started again.
- Metal: a run reaches a listed host and no other; its memory, environment and
  disk never hold the value of a secret that is not exposed; a run without `network` has no device.
- The sandbox of a run holds none of the run's placeholders.
- A preview, dev, test or replay run never gets a live secret.
- `runAgent` in workflows behaves as before, on its existing tests.

## Consequences

- Gregale now owns an agent loop customers build on. Changes to it need the
  care of a public API, and an agent keeps the SDK version in its lockfile.
- A mistake in a setting is found after the build, about a minute later than in
  yaml. `agent validate` finds most of them before.
- Each agent change builds an image. These runs cold boot, which was about 1.4 s
  to the first command in an earlier test, against 0.7 s for a restored preset.
  Conversations will be slower than the presets' until that changes.

## Rejected alternatives

- **Tools in the customer's app.** Every agent would need an app, and tools
  would run beside unrelated secrets (D2).
- **A Dockerfile and the file contract.** It works today and stays. It leaves
  the loop, approvals and conversation state to each customer.
- **A shell in the agent's VM under another user.** One kernel bug or one
  mistake in a tool puts the placeholders and the open hosts in the hands of
  text from a model.
- **Reading the definition without running it.** Settings are ordinary code:
  imports, shared constants, schemas. A parser would accept only some of it.
- **Reading the definition on the developer's machine at deploy.** A git push
  has none.
- **An HTTP proxy over the relay instead of a network device.** It would keep
  pausing, but clients that ignore proxy settings would fail, and it would be a
  second egress path to secure. Look at it again if the measurement in §6 is bad.
