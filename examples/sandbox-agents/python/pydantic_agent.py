"""Pydantic AI, any model provider: python pydantic_agent.py "your task" """

import asyncio
import sys

from pydantic_ai import Agent
from pydantic_ai.usage import UsageLimits
from sandbox_tools import INSTRUCTIONS, SandboxTools, open_sandbox


async def ask(task, sandbox):
    tools = SandboxTools(sandbox)
    agent = Agent(
        "anthropic:claude-opus-5-6",
        instructions=INSTRUCTIONS,
        tools=[tools.run_command, tools.read_file, tools.write_file],
        model_settings={"max_tokens": 16_000},
    )
    result = await agent.run(task, usage_limits=UsageLimits(request_limit=30))
    return result.output


if __name__ == "__main__":
    with open_sandbox() as sandbox:
        print(asyncio.run(ask(sys.argv[1], sandbox)))
