"""Google Agent Development Kit: python adk_agent.py "your task" """

import asyncio
import sys

from google.adk.agents import LlmAgent
from google.adk.agents.run_config import RunConfig
from google.adk.models.anthropic_llm import AnthropicLlm
from google.adk.runners import InMemoryRunner
from google.genai import types
from sandbox_tools import INSTRUCTIONS, SandboxTools, open_sandbox


async def ask(task, sandbox):
    tools = SandboxTools(sandbox)
    agent = LlmAgent(
        name="engineer",
        # For Gemini, give its model name as a string: model="gemini-..."
        model=AnthropicLlm(model="claude-opus-5-6", max_tokens=16_000),
        instruction=INSTRUCTIONS,
        tools=[tools.run_command, tools.read_file, tools.write_file],
    )
    runner = InMemoryRunner(agent=agent, app_name="sandbox")
    session = await runner.session_service.create_session(app_name="sandbox", user_id="me")
    message = types.Content(role="user", parts=[types.Part(text=task)])
    answer = ""
    async for event in runner.run_async(
        user_id="me", session_id=session.id, new_message=message, run_config=RunConfig(max_llm_calls=30)
    ):
        if event.is_final_response() and event.content:
            answer = "".join(part.text or "" for part in event.content.parts or [] if not part.thought)
    return answer


if __name__ == "__main__":
    with open_sandbox() as sandbox:
        print(asyncio.run(ask(sys.argv[1], sandbox)))
