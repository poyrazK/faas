# Use a sandbox from your agent framework

Give your agent a computer to work on that isn't yours. The agent loop and the
model calls stay in your process. The commands and files the model asks for
happen in a Gregale sandbox.

- [Claude Agent SDK](#claude-agent-sdk)
- [Vercel AI SDK](#vercel-ai-sdk)
- [Pydantic AI](#pydantic-ai)
- [CrewAI](#crewai)
- [Google ADK](#google-adk)

The OpenAI Agents SDK, LangChain Deep Agents and Mastra have their own Gregale
packages: see [Pick a client](sandbox-beta.md#pick-a-client). If the agent only
runs one piece of code and reads the answer, a
[code run](executions.md#run-or-sandbox) is simpler.

## Before you start

1. Create a key that can only use sandboxes, and set it:

   ```sh
   gregale key create my-agent --scopes sandboxes:write
   export GREGALE_API_KEY=...
   ```

2. Install Gregale's client, `gregale-sandbox-e2b` for Python 3.12 or newer or
   `@gregale/sandbox-e2b` for Node.js 22.10 or newer:
   [Pick a client](sandbox-beta.md#pick-a-client) has the commands.
3. Set your model provider's key. The examples use Claude and read
   `ANTHROPIC_API_KEY`.

### The Python tools

Save this as `sandbox_tools.py`. The four Python guides import it.

```python
from gregale_sandbox_e2b import CommandExitException, Sandbox, SandboxException

INSTRUCTIONS = (
    "You work in a Linux sandbox. Its files live in /workspace. "
    "Write files and run commands there, and check your work by running it."
)


def open_sandbox():
    return Sandbox.create("base", network="registries")


class SandboxTools:
    def __init__(self, sandbox):
        self.sandbox = sandbox

    def run_command(self, command: str) -> str:
        """Run a shell command in /workspace and return its exit code and output."""
        try:
            done = self.sandbox.commands.run(command, cwd="/workspace", timeout=120)
        except CommandExitException as failed:
            done = failed  # a failing command is an answer the model can act on
        except SandboxException as err:
            return f"error: {err}"
        return f"exit code {done.exit_code}\nstdout:\n{done.stdout}\nstderr:\n{done.stderr}"

    def read_file(self, path: str) -> str:
        """Read a text file from /workspace."""
        try:
            return self.sandbox.files.read(path)
        except SandboxException as err:
            return f"error: {err}"

    def write_file(self, path: str, content: str) -> str:
        """Create or replace a text file in /workspace."""
        try:
            self.sandbox.files.write(path, content)
        except SandboxException as err:
            return f"error: {err}"
        return f"wrote {path}"
```

`with open_sandbox() as sandbox:` closes the session when the block ends.

## Claude Agent SDK

```sh
pip install claude-agent-sdk
```

The SDK's own Bash, Read and Write tools act on the machine that runs your
code. `tools=[]` turns them off, and an in-process MCP server offers the
sandbox's tools instead.

```python
import asyncio

from claude_agent_sdk import ClaudeAgentOptions, ResultMessage, create_sdk_mcp_server, query, tool
from sandbox_tools import INSTRUCTIONS, SandboxTools, open_sandbox


def sandbox_server(sandbox):
    tools = SandboxTools(sandbox)

    async def answer(call, *args):
        return {"content": [{"type": "text", "text": await asyncio.to_thread(call, *args)}]}

    @tool("run_command", tools.run_command.__doc__, {"command": str})
    async def run_command(args):
        return await answer(tools.run_command, args["command"])

    @tool("read_file", tools.read_file.__doc__, {"path": str})
    async def read_file(args):
        return await answer(tools.read_file, args["path"])

    @tool("write_file", tools.write_file.__doc__, {"path": str, "content": str})
    async def write_file(args):
        return await answer(tools.write_file, args["path"], args["content"])

    return create_sdk_mcp_server("sandbox", tools=[run_command, read_file, write_file])


async def main():
    with open_sandbox() as sandbox:
        options = ClaudeAgentOptions(
            model="claude-opus-5-6",
            system_prompt=INSTRUCTIONS,
            tools=[],
            mcp_servers={"sandbox": sandbox_server(sandbox)},
            strict_mcp_config=True,
            allowed_tools=["mcp__sandbox__run_command", "mcp__sandbox__read_file", "mcp__sandbox__write_file"],
            permission_mode="dontAsk",
            setting_sources=[],
            max_turns=30,
        )
        async for message in query(prompt="Write a script that finds the 200th prime, and run it", options=options):
            if isinstance(message, ResultMessage):
                print(message.result)


asyncio.run(main())
```

`setting_sources=[]` keeps your machine's Claude Code settings, hooks and
`CLAUDE.md` out of the agent. To run Claude Code itself inside the sandbox, use
the `claude-code` preset or an
[ACP client](sandbox-migration.md#move-an-acp-agent-or-a-harbor-eval) instead.

## Vercel AI SDK

```sh
npm install ai @ai-sdk/anthropic zod
```

```js
import { anthropic } from '@ai-sdk/anthropic';
import { CommandExitError, Sandbox } from '@gregale/sandbox-e2b';
import { ToolLoopAgent, isStepCount, tool } from 'ai';
import { z } from 'zod';

const sandbox = await Sandbox.create('base', { network: 'registries' });
const agent = new ToolLoopAgent({
  model: anthropic('claude-opus-5-6'),
  instructions: 'You work in a Linux sandbox. Its files live in /workspace. Check your work by running it.',
  stopWhen: isStepCount(30),
  tools: {
    run_command: tool({
      description: 'Run a shell command in /workspace and return its exit code and output.',
      inputSchema: z.object({ command: z.string() }),
      execute: async ({ command }) => {
        const done = await sandbox.commands.run(command, { cwd: '/workspace', timeoutMs: 120_000 }).catch((err) => {
          if (err instanceof CommandExitError) return err; // a failing command is an answer
          throw err;
        });
        return `exit code ${done.exitCode}\nstdout:\n${done.stdout}\nstderr:\n${done.stderr}`;
      },
    }),
    write_file: tool({
      description: 'Create or replace a text file in /workspace.',
      inputSchema: z.object({ path: z.string(), content: z.string() }),
      execute: async ({ path, content }) => {
        await sandbox.files.write(path, content);
        return `wrote ${path}`;
      },
    }),
  },
});

try {
  const { text } = await agent.generate({ prompt: 'Write a script that finds the 200th prime, and run it' });
  console.log(text);
} finally {
  await sandbox.kill();
}
```

In a web app, keep `sandbox.sandboxId` with the conversation and call
`Sandbox.connect(id)` on the next request, instead of starting a session per
message.

## Pydantic AI

```sh
pip install "pydantic-ai-slim[anthropic]"
```

Pydantic AI builds each tool's schema from its type hints and docstring, so the
three methods work as they are.

```python
import asyncio

from pydantic_ai import Agent
from pydantic_ai.usage import UsageLimits
from sandbox_tools import INSTRUCTIONS, SandboxTools, open_sandbox


async def main():
    with open_sandbox() as sandbox:
        tools = SandboxTools(sandbox)
        agent = Agent(
            "anthropic:claude-opus-5-6",
            instructions=INSTRUCTIONS,
            tools=[tools.run_command, tools.read_file, tools.write_file],
            model_settings={"max_tokens": 16_000},
        )
        result = await agent.run(
            "Write a script that finds the 200th prime, and run it",
            usage_limits=UsageLimits(request_limit=30),
        )
        print(result.output)


asyncio.run(main())
```

## CrewAI

```sh
pip install "crewai[anthropic]"
```

CrewAI needs Python 3.13 or older. Wrap each method with its `tool` helper:

```python
from crewai import LLM, Agent
from crewai.tools import tool
from sandbox_tools import INSTRUCTIONS, SandboxTools, open_sandbox

with open_sandbox() as sandbox:
    tools = SandboxTools(sandbox)
    engineer = Agent(
        role="Software engineer",
        goal="Finish the task and check the result by running it",
        backstory=INSTRUCTIONS,
        llm=LLM(model="anthropic/claude-opus-5-6", max_tokens=16_000),
        tools=[tool(tools.run_command), tool(tools.read_file), tool(tools.write_file)],
        max_iter=30,
    )
    print(engineer.kickoff("Write a script that finds the 200th prime, and run it").raw)
```

Agents of one crew can share a sandbox: build their tools from the same
`SandboxTools`. Give agents that must not see each other's files a sandbox each.

## Google ADK

```sh
pip install google-adk anthropic
```

```python
import asyncio

from google.adk.agents import LlmAgent
from google.adk.agents.run_config import RunConfig
from google.adk.models.anthropic_llm import AnthropicLlm
from google.adk.runners import InMemoryRunner
from google.genai import types
from sandbox_tools import INSTRUCTIONS, SandboxTools, open_sandbox


async def main():
    with open_sandbox() as sandbox:
        tools = SandboxTools(sandbox)
        agent = LlmAgent(
            name="engineer",
            model=AnthropicLlm(model="claude-opus-5-6", max_tokens=16_000),
            instruction=INSTRUCTIONS,
            tools=[tools.run_command, tools.read_file, tools.write_file],
        )
        runner = InMemoryRunner(agent=agent, app_name="sandbox")
        session = await runner.session_service.create_session(app_name="sandbox", user_id="me")
        task = types.Content(role="user", parts=[types.Part(text="Write a script that finds the 200th prime, and run it")])
        async for event in runner.run_async(
            user_id="me", session_id=session.id, new_message=task, run_config=RunConfig(max_llm_calls=30)
        ):
            if event.is_final_response() and event.content:
                print("".join(part.text or "" for part in event.content.parts or [] if not part.thought))


asyncio.run(main())
```

To use Gemini, pass its model name as a string: `model="gemini-..."`.

## Before production

- **Always close the session.** The examples do it even when the agent fails.
  A session you lose track of freezes when idle, and ends at its lifetime.
- **Keep the network narrow.** `registries` reaches package registries and Git
  hosts only. Use `none` for code that needs nothing, or `web` with domain
  rules for the sites the task needs.
- **Keep secrets out of the sandbox.** The model can read its files and
  environment. Give it a key only through
  [brokered credentials](sandbox-migration.md#keep-api-keys-out-of-the-sandbox), which stay outside the VM.
- **Limit the loop, the command time and the output.** Every example caps the
  number of model calls and each command's time. The
  [complete examples](../examples/sandbox-agents/README.md)
  also shorten long output before the model reads it.
- **Start faster.** Build the packages your agent always needs into a template
  with `gregale sandbox template publish`, and pass its name to `create`.
