# acp-gregale

Run a coding agent that speaks the [Agent Client Protocol](https://agentclientprotocol.com) (ACP) in a Gregale sandbox session, with your ACP client connected to it. The Python twin of [`@gregale/acp-sandbox`](https://github.com/poyrazK/faas/tree/main/sdk/acp-sandbox).

> In beta. [Install it and get a key](https://gregale.dev/docs/sandbox-beta#pick-a-client).

```python
import acp
from acp.schema import AllowedOutcome, RequestPermissionResponse, TextContentBlock
from gregale_acp import AsyncACPAgent
from gregale_sandbox_e2b import AsyncSandbox


class Client:
    async def session_update(self, session_id, update, **_):
        print(update)

    async def request_permission(self, session_id, tool_call, options, **_):
        return RequestPermissionResponse(outcome=AllowedOutcome(outcome="selected", option_id=options[0].option_id))


async def main():
    sandbox = await AsyncSandbox.create("opencode", network="web")  # GREGALE_API_KEY
    try:
        async with AsyncACPAgent(sandbox, "opencode acp", Client(), cwd="/workspace") as agent:
            await agent.connection.initialize(protocol_version=acp.PROTOCOL_VERSION)
            session = await agent.connection.new_session(cwd="/workspace", mcp_servers=[])
            await agent.connection.prompt(session_id=session.session_id, prompt=[TextContentBlock(type="text", text="Fix the failing test")])
    finally:
        await sandbox.kill()
```

The command is whatever starts your agent in ACP mode, such as `opencode acp`, `goose acp`, or an ACP adapter for Claude Code or Codex. Install it in the session first, or in a template.

## What to know

- **Your machine stays out of reach.** The agent uses its own tools inside the session. `initialize` always tells it that your client offers no files or terminal, and an `fs/*` or `terminal/*` request is refused without reaching your client.
- **Permission requests reach you.** The example approves everything. Answer them yourself if the agent can push code or spend money.
- **Time limit.** The agent's process ends after `timeout`, 300 seconds by default. The plan caps it: 300 s on Hobby, 1,800 s on Pro, 3,600 s on Scale.
- **Stopping.** `stop()`, or leaving the `async with` block, ends the agent's input, waits 5 seconds and then kills it. Closing `agent.connection` does the same. None of them closes the session.
- **When it breaks.** `await agent.wait()` answers an `ACPAgentResult` with `exit_code` and `error`, which holds the end of the agent's stderr. The connection fails rather than skipping a message if output was lost or a message is over `max_message_bytes` (32 MiB).
- **An agent must keep reading.** A message larger than about 64 KB, such as a prompt with an image, waits for the agent to read it. If the agent reads nothing for 5 seconds in the middle of one, the message is cut, so the connection fails and the agent is killed. Agents that read their input in the background, as most do, are not affected.

## Tests

`make test-acp-gregale` installs the pinned `agent-client-protocol` (`requirements-test.txt`) into `.venv` and runs a real client against a real agent process, through a fake session.
