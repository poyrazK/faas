"""Claude Agent SDK: python claude_agent.py "your task" """

import asyncio
import sys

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


async def ask(task, sandbox):
    options = ClaudeAgentOptions(
        model="claude-opus-5-6",
        system_prompt=INSTRUCTIONS,
        # No built-in tools: Bash, Read and Write would act on this machine.
        tools=[],
        mcp_servers={"sandbox": sandbox_server(sandbox)},
        strict_mcp_config=True,
        allowed_tools=["mcp__sandbox__run_command", "mcp__sandbox__read_file", "mcp__sandbox__write_file"],
        permission_mode="dontAsk",
        # Leave out this machine's Claude Code settings, hooks and CLAUDE.md.
        setting_sources=[],
        max_turns=30,
    )
    result = None
    async for message in query(prompt=task, options=options):
        if isinstance(message, ResultMessage):
            result = message
    if result is None or result.is_error:
        raise RuntimeError(f"Claude did not finish: {result and (result.result or result.subtype)}")
    return result.result


if __name__ == "__main__":
    with open_sandbox() as sandbox:
        print(asyncio.run(ask(sys.argv[1], sandbox)))
