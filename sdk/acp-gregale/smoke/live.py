"""Live smoke test: an ACP agent in a real Gregale session.

Run by `make sandbox-adapters-smoke` (and the TestSandboxAdapters journey)
with GREGALE_API_KEY, GREGALE_API_BASE and, optionally, GREGALE_SMOKE_LABEL
(a label the journey sweeper finds leftovers by). It runs the tests' small
ACP agent, which needs no model key, and closes the session whatever happens.
"""

import asyncio
import os
import sys
from pathlib import Path

import acp
from acp.schema import AllowedOutcome, RequestPermissionResponse, TextContentBlock
from gregale_acp import AsyncACPAgent
from gregale_sandbox_e2b import AsyncSandbox

AGENT = Path(__file__).resolve().parent.parent / "tests" / "agent.py"


def check(name: str, ok: bool, detail: object = "") -> None:
    print(f"{'ok  ' if ok else 'FAIL'} {name}{'' if ok else f': {detail!r}'}", flush=True)
    if not ok:
        raise SystemExit(1)


class Client:
    def __init__(self) -> None:
        self.said: list[str] = []

    async def session_update(self, session_id, update, **_):
        self.said.append(update.content.text)

    async def request_permission(self, session_id, tool_call, options, **_):
        return RequestPermissionResponse(outcome=AllowedOutcome(outcome="selected", option_id=options[0].option_id))


async def main() -> None:
    label = os.environ.get("GREGALE_SMOKE_LABEL")
    sbx = await AsyncSandbox.create("codex", metadata={"e2ej": label} if label else None)
    try:
        await sbx.files.write("/workspace/agent.py", AGENT.read_text())
        client = Client()
        agent = AsyncACPAgent(sbx, "python3 /workspace/agent.py", client)
        await agent.start()
        init = await agent.connection.initialize(protocol_version=acp.PROTOCOL_VERSION)
        check("initialize", init.protocol_version == acp.PROTOCOL_VERSION, init)
        session = await agent.connection.new_session(cwd="/workspace", mcp_servers=[])

        async def prompt(text: str) -> str:
            client.said.clear()
            res = await agent.connection.prompt(session_id=session.session_id, prompt=[TextContentBlock(type="text", text=text)])
            check(f"prompt {text[:12]!r} ends its turn", res.stop_reason == "end_turn", res)
            return client.said[0]

        check("update", await prompt("héllo 🎉") == "echo 7 héllo 🎉", client.said)
        check("a 2 MB prompt", (await prompt("x" * 2_000_000)).startswith("echo 2000000 "), client.said)
        check("permission", "yes" in await prompt("permission"), client.said)
        check("no access to this machine", await prompt("read my disk") == "refused -32601", client.said)
        check("stop", (await agent.stop()).exit_code == 0)
    finally:
        await sbx.kill()
    print("PASS acp-gregale")


if __name__ == "__main__":
    asyncio.run(main())
    sys.exit(0)
