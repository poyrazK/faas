"""An Agent Client Protocol agent in a Gregale sandbox session, with your ACP
client connected to it: goose, OpenCode, or Claude Code and Codex through
their ACP adapters.
"""

from __future__ import annotations

import asyncio
import contextlib
from typing import Any, Dict, Optional

import acp
from gregale_sandbox_e2b import AsyncSandbox, InvalidArgumentException

from .transport import ACPAgentResult, ACPException, ACPTransport, StderrHandler

__all__ = ["DEFAULT_MAX_MESSAGE_BYTES", "DEFAULT_STOP_TIMEOUT", "DEFAULT_TIMEOUT", "ACPAgentResult", "ACPException", "AsyncACPAgent"]

DEFAULT_MAX_MESSAGE_BYTES = 32 * 1024 * 1024
#: The longest a command may run on every plan; Pro and Scale allow more.
DEFAULT_TIMEOUT = 300.0
DEFAULT_STOP_TIMEOUT = 5.0


class AsyncACPAgent:
    """An ACP agent in a sandbox session, connected to your client.

    The agent works with its own tools inside the session. The client's file
    and terminal capabilities are switched off in initialize, and an agent's
    fs/* or terminal/* request is refused without reaching your client, so it
    cannot touch the machine your client runs on.

        sandbox = await AsyncSandbox.create("codex")
        async with AsyncACPAgent(sandbox, "goose acp", client) as agent:
            await agent.connection.initialize(protocol_version=acp.PROTOCOL_VERSION)
            session = await agent.connection.new_session(cwd="/workspace", mcp_servers=[])

    timeout is how long the agent's process may run, in seconds. A plan caps
    it (Free and Hobby 300 s, Pro 1,800 s, Scale 3,600 s), and Gregale ends
    the process at that time.
    """

    def __init__(
        self,
        sandbox: AsyncSandbox,
        command: str,
        client: acp.Client,
        *,
        cwd: Optional[str] = None,
        envs: Optional[Dict[str, str]] = None,
        user: Optional[str] = None,
        on_stderr: Optional[StderrHandler] = None,
        max_message_bytes: int = DEFAULT_MAX_MESSAGE_BYTES,
        timeout: float = DEFAULT_TIMEOUT,
    ) -> None:
        if max_message_bytes <= 0 or timeout <= 0:
            raise InvalidArgumentException("max_message_bytes and timeout must be positive")
        self._sandbox = sandbox
        self._command = command
        self._client = client
        self._run = {"cwd": cwd, "envs": envs, "user": user, "timeout": timeout}
        self._transport_opts: Dict[str, Any] = {"timeout": timeout, "max_message_bytes": max_message_bytes, "on_stderr": on_stderr}
        self._started = False
        self._transport: Optional[ACPTransport] = None
        self._connection: Any = None

    async def start(self) -> None:
        """Starts the agent's process and connects the client to it."""
        if self._started:
            raise RuntimeError("start() was already called; make a new AsyncACPAgent to start again")
        self._started = True
        launch = asyncio.ensure_future(self._sandbox.commands.run(self._command, background=True, stdin=True, **self._run))
        try:
            handle = await asyncio.shield(launch)
        except asyncio.CancelledError:
            # The process starts anyway, so stop it once it has a handle.
            with contextlib.suppress(Exception):
                await (await launch).kill()
            self._started = False
            raise
        except BaseException:
            self._started = False
            raise
        self._transport = ACPTransport(self._sandbox, handle, stop_timeout=DEFAULT_STOP_TIMEOUT, **self._transport_opts)
        self._connection = acp.connect_to_agent(self._client, self._transport)

    def _running(self) -> ACPTransport:
        if self._transport is None:
            raise RuntimeError("the agent has not started; call start() first")
        return self._transport

    @property
    def connection(self) -> Any:
        """acp's connection: initialize(), new_session(), prompt()."""
        self._running()
        return self._connection

    @property
    def pid(self) -> int:
        return self._running().pid

    async def wait(self) -> ACPAgentResult:
        """Waits for the agent's process to end, and says how it did."""
        return await self._running().exited()

    async def stop(self, timeout: float = DEFAULT_STOP_TIMEOUT) -> ACPAgentResult:
        """Ends the agent's input, waits for it to exit, and kills it if it does not."""
        transport = self._running()

        async def ask() -> ACPAgentResult:
            # The process may have ended already, so a refused write is no error.
            with contextlib.suppress(Exception):
                await transport.close_input()
            return await transport.exited()

        try:
            result = await asyncio.wait_for(ask(), timeout)
        except asyncio.TimeoutError:
            await transport.kill()
            result = await transport.exited()
        except asyncio.CancelledError:
            # Nobody waits for it to exit any more.
            with contextlib.suppress(Exception):
                await asyncio.shield(transport.kill())
            raise
        with contextlib.suppress(Exception):
            await self._connection.close()
        return result

    async def kill(self) -> ACPAgentResult:
        """Kills the agent's process at once."""
        transport = self._running()
        await transport.kill()
        return await transport.exited()

    async def __aenter__(self) -> "AsyncACPAgent":
        await self.start()
        return self

    async def __aexit__(self, *_: Any) -> None:
        await self.stop()
