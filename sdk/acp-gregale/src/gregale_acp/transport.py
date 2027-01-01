"""One agent process as an ACP message transport.

ACP over stdio is one JSON-RPC message per line: the agent's stdout carries
its messages, its stdin ours, and its stderr is log text. The process is a
Gregale background command, so its output is polled and its input goes to
POST .../exec/{handle}/input.
"""

from __future__ import annotations

import asyncio
import contextlib
import inspect
import json
import logging
from dataclasses import dataclass
from typing import Any, Awaitable, Callable, Dict, List, Optional, Union

from gregale_sandbox_e2b import AsyncSandbox

StderrHandler = Callable[[str], Union[None, Awaitable[None]]]

STDERR_TAIL = 4096
# One stdin write takes at most 1 MiB.
WRITE_BYTES = 768 * 1024
METHOD_NOT_FOUND = -32601

logger = logging.getLogger("gregale_acp")


class ACPException(Exception):
    """The agent broke the connection, or its process ended with an error."""


@dataclass
class ACPAgentResult:
    """How the agent's process ended."""

    exit_code: int
    #: Why the agent failed, with the end of its stderr.
    error: Optional[str] = None


def _is_local(method: Any) -> bool:
    """A method that acts on the client's own machine: never served."""
    return isinstance(method, str) and method.startswith(("fs/", "terminal/"))


def _without_local_capabilities(message: Dict[str, Any]) -> Dict[str, Any]:
    if message.get("method") != "initialize":
        return message
    params = dict(message.get("params") or {})
    params["clientCapabilities"] = {
        **(params.get("clientCapabilities") or {}),
        "fs": {"readTextFile": False, "writeTextFile": False},
        "terminal": False,
    }
    return {**message, "params": params}


class ACPTransport:
    """acp's message transport (send, receive, close) over one background command."""

    def __init__(self, sandbox: AsyncSandbox, handle: Any, *, timeout: float, stop_timeout: float, max_message_bytes: int, on_stderr: Optional[StderrHandler]) -> None:
        self._sandbox = sandbox
        self._handle = handle
        self._timeout = timeout
        self._stop_timeout = stop_timeout
        self._ending: "Optional[asyncio.Task[None]]" = None
        self._max = max_message_bytes
        self._on_stderr = on_stderr
        self._messages: "asyncio.Queue[Optional[Dict[str, Any]]]" = asyncio.Queue()
        self._line: List[str] = []
        self._line_bytes = 0
        self._stderr = ""
        self._failure: Optional[str] = None
        self._lock = asyncio.Lock()
        self._replies: "set[asyncio.Task[None]]" = set()
        # Keeps following the process to its end, whoever stops waiting.
        self._exited = asyncio.create_task(self._pump())

    @property
    def pid(self) -> int:
        return int(self._handle.pid)

    async def exited(self) -> ACPAgentResult:
        return await asyncio.shield(self._exited)

    async def send(self, message: Dict[str, Any]) -> None:
        """Sends one message; messages never interleave, however long."""
        data = (json.dumps(_without_local_capabilities(message), separators=(",", ":"), ensure_ascii=False) + "\n").encode()
        await self._lock.acquire()
        # In a task: a caller that stops waiting must not cut a message that
        # has begun, so the task finishes it and then gives up the lock.
        write = asyncio.create_task(self._write(data))
        write.add_done_callback(self._written)
        await asyncio.shield(write)

    async def _write(self, data: bytes) -> None:
        if self._failure:
            raise ConnectionError(self._failure)
        try:
            for at in range(0, len(data), WRITE_BYTES):
                await self._handle.send_stdin(data[at : at + WRITE_BYTES])
        except Exception as err:
            # A half-written message leaves the agent's input unusable.
            await self._break(f"could not write to the agent: {err!r}")
            raise ConnectionError(self._failure) from err

    def _written(self, write: "asyncio.Task[None]") -> None:
        self._lock.release()
        if not write.cancelled():
            write.exception()  # the caller may be gone; do not report it twice

    async def receive(self) -> Optional[Dict[str, Any]]:
        message = await self._messages.get()
        if message is None:
            self._messages.put_nowait(None)  # the end stays the end
        return message

    async def close(self) -> None:
        """For acp, whose connection closed: nobody is left to talk to the agent."""
        if self._ending is None:
            self._ending = asyncio.create_task(self._end())
        # The process may have ended already, so a refused write is no error.
        with contextlib.suppress(Exception):
            await self.close_input()

    async def _end(self) -> None:
        """Kills the agent if it does not exit in time, or if the loop stops first."""
        try:
            await asyncio.wait_for(self.exited(), self._stop_timeout)
        except (asyncio.TimeoutError, asyncio.CancelledError):
            with contextlib.suppress(Exception):
                await self.kill()

    async def close_input(self) -> None:
        """Ends the agent's input, which asks it to exit."""
        async with self._lock:
            await self._sandbox.commands.close_stdin(self._handle.pid)

    async def kill(self) -> None:
        await self._handle.kill()

    async def _pump(self) -> ACPAgentResult:
        result = ACPAgentResult(-1)
        try:
            async for stdout, stderr, _ in self._handle:
                if stdout:
                    await self._read(stdout)
                if stderr:
                    self._stderr = (self._stderr + stderr)[-STDERR_TAIL:]
                    await self._log(stderr)
            if not self._failure and self._line_bytes:
                await self._take("".join(self._line))  # a last message without its newline
            result.exit_code = self._handle.exit_code if self._handle.exit_code is not None else -1
            # An agent that handles the signal at its timeout exits 0.
            timed_out = self._handle.error is not None
            if timed_out or result.exit_code != 0:
                tail = self._stderr.strip()
                why = f"the agent was stopped at its timeout of {self._timeout:g} s" if timed_out else f"the agent exited with code {result.exit_code}"
                result.error = f"{why}{': ' + tail if tail else ''}"
        except Exception as err:
            result.error = f"lost the agent: {err!r}"
            # Nobody can talk to it any more.
            with contextlib.suppress(Exception):
                await self._handle.kill()
        result.error = self._failure or result.error
        self._failure = result.error or "the agent has exited"
        self._messages.put_nowait(None)
        return result

    async def _read(self, data: str) -> None:
        if self._failure:
            return
        if self._handle.stdout_truncated:
            await self._break("the agent wrote more than the session keeps between two reads, so messages were lost")
            return
        *lines, rest = data.split("\n")
        for part in lines:
            if not await self._hold(part):
                return
            line, self._line, self._line_bytes = "".join(self._line), [], 0
            await self._take(line)
        await self._hold(rest)

    async def _hold(self, part: str) -> bool:
        """Adds to the line being read; False when that broke the size limit."""
        if part:
            self._line.append(part)
            self._line_bytes += len(part.encode())
        if self._line_bytes <= self._max:
            return True
        await self._break(f"the agent sent a message over max_message_bytes ({self._max})")
        return False

    async def _take(self, line: str) -> None:
        if not line.strip():
            return
        try:
            message = json.loads(line)
        except ValueError:
            message = None
        if not isinstance(message, dict):
            # Not a message: a wrapper or a login script printed to stdout.
            await self._log(line + "\n")
            return
        if _is_local(message.get("method")):
            if message.get("id") is not None:
                error = {"code": METHOD_NOT_FOUND, "message": f"{message['method']} is not served: use your own tools in the sandbox"}
                # In a task: reading must not wait for the agent to read.
                reply = asyncio.create_task(self._reply({"jsonrpc": "2.0", "id": message["id"], "error": error}))
                self._replies.add(reply)
                reply.add_done_callback(self._replies.discard)
            return
        self._messages.put_nowait(message)

    async def _reply(self, message: Dict[str, Any]) -> None:
        with contextlib.suppress(ConnectionError):
            await self.send(message)

    async def _log(self, text: str) -> None:
        if self._on_stderr is None:
            return
        try:
            out = self._on_stderr(text)
            if inspect.isawaitable(out):
                await out
        except Exception:
            logger.exception("on_stderr failed")  # a log handler's error must not end the agent

    async def _break(self, why: str) -> None:
        """The connection cannot continue: end it and the process."""
        if self._failure:
            return
        self._failure = why
        self._messages.put_nowait(None)
        with contextlib.suppress(Exception):
            await self._handle.kill()
