# @gregale/acp-sandbox

Run a coding agent that speaks the [Agent Client Protocol](https://agentclientprotocol.com) (ACP) in a Gregale sandbox session, with your ACP client connected to it. The agent and its tools run in a Firecracker microVM; your editor, bot or service shows its messages and answers its permission requests.

> Not published yet. Sandbox sessions are behind the internal agents capability until launch (ADR-20261027090013).

```ts
import { client, methods, PROTOCOL_VERSION } from '@agentclientprotocol/sdk';
import { Sandbox } from '@gregale/sandbox-e2b';
import { ACPAgent } from '@gregale/acp-sandbox';

const sandbox = await Sandbox.create('opencode', { network: 'web' }); // GREGALE_API_KEY
const app = client()
  .onNotification(methods.client.session.update, ({ params }) => console.log(params.update))
  .onRequest(methods.client.session.requestPermission, ({ params }) => ({
    outcome: { outcome: 'selected', optionId: params.options[0].optionId },
  }));

try {
  const agent = new ACPAgent(sandbox, 'opencode acp', app, { cwd: '/workspace', onStderr: console.error });
  await agent.start();
  const remote = agent.connection.agent;
  await remote.request(methods.agent.initialize, { protocolVersion: PROTOCOL_VERSION, clientCapabilities: {} });
  const { sessionId } = await remote.request(methods.agent.session.new, { cwd: '/workspace', mcpServers: [] });
  await remote.request(methods.agent.session.prompt, { sessionId, prompt: [{ type: 'text', text: 'Fix the failing test' }] });
  await agent.stop();
} finally {
  await sandbox.kill(); // ends the agent too
}
```

The command is whatever starts your agent in ACP mode, such as `opencode acp`, `goose acp`, or an ACP adapter for Claude Code or Codex. Install it in the session first, or in a template.

## What to know

- **Your machine stays out of reach.** The agent uses its own tools inside the session. `initialize` always tells it that your client offers no files or terminal, and an `fs/*` or `terminal/*` request is refused without reaching your client.
- **Permission requests reach you.** The example approves everything. Answer them yourself if the agent can push code or spend money.
- **Time limit.** The agent's process ends after `timeoutMs`, 300,000 ms by default. The plan caps it: 300 s on Hobby, 1,800 s on Pro, 3,600 s on Scale.
- **Stopping.** `stop()` ends the agent's input, waits 5 seconds (`{ timeoutMs }`) and then kills it. `kill()` does not wait. Neither closes the session.
- **When it breaks.** `await agent.wait()` answers `{ exitCode, error }`, with the end of the agent's stderr in `error`. The connection fails rather than skipping a message if output was lost or a message is over `maxMessageBytes` (32 MiB).
- **An agent must keep reading.** A message larger than about 64 KB, such as a prompt with an image, waits for the agent to read it. If the agent reads nothing for 5 seconds in the middle of one, the message is cut, so the connection fails and the agent is killed. Agents that read their input in the background, as most do, are not affected.

## Tests

`make test-acp-sandbox` runs a real ACP client against a real agent process, through the real `@gregale/sandbox-e2b` client and a fake API.
