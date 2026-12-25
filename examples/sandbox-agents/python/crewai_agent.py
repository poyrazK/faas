"""CrewAI: python crewai_agent.py "your task" """

import asyncio
import sys

from crewai import LLM, Agent
from crewai.tools import tool
from sandbox_tools import INSTRUCTIONS, SandboxTools, open_sandbox


async def ask(task, sandbox):
    tools = SandboxTools(sandbox)
    agent = Agent(
        role="Software engineer",
        goal="Finish the task and check the result by running it",
        backstory=INSTRUCTIONS,
        llm=LLM(model="anthropic/claude-opus-5-6", max_tokens=16_000),
        tools=[tool(tools.run_command), tool(tools.read_file), tool(tools.write_file)],
        max_iter=30,
    )
    return (await agent.kickoff_async(task)).raw


if __name__ == "__main__":
    with open_sandbox() as sandbox:
        print(asyncio.run(ask(sys.argv[1], sandbox)))
