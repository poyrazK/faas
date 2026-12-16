"""A Deep Agents sandbox backend over a Gregale sandbox session.

Deep Agents (deepagents.backends.sandbox.BaseSandbox) derives ls, read,
write, edit, glob and grep from three primitives: execute, upload_files and
download_files. This module implements them with the E2B-compatible Gregale
client (gregale_sandbox_e2b), so a session made with Sandbox.create is all a
deep agent needs:

    from deepagents import create_deep_agent
    from gregale_sandbox_e2b import Sandbox
    from langchain_gregale import GregaleSandbox

    backend = GregaleSandbox(sandbox=Sandbox.create("ubuntu"))
    agent = create_deep_agent(backend=backend)
"""

from __future__ import annotations

from typing import Any, List, Optional, Tuple

from deepagents.backends.protocol import (
    FILE_NOT_FOUND,
    INVALID_PATH,
    IS_DIRECTORY,
    PERMISSION_DENIED,
    ExecuteResponse,
    FileDownloadResponse,
    FileUploadResponse,
)
from deepagents.backends.sandbox import BaseSandbox
from gregale_sandbox_e2b import CommandExitException, NotFoundException, SandboxException, SandboxNotFoundException

DEFAULT_TIMEOUT_S = 300
"""A command's default timeout in seconds: the Hobby plan's cap
(SandboxExecTimeoutMaxSec in pkg/api/limits.go), so it holds on every plan
that has sandboxes. Gregale refuses a timeout above the plan's cap rather
than shortening it."""

TIMED_OUT_EXIT_CODE = 124
"""The exit code a timed-out command reports, as timeout(1) and the other
Deep Agents backends do."""


def _output(stdout: str, stderr: str) -> str:
    """One string for the model: stdout, then any stderr in a tag."""
    output = stdout or ""
    if stderr and stderr.strip():
        output += f"\n<stderr>{stderr.strip()}</stderr>"
    return output


def _file_error(err: Exception) -> str:
    """A Deep Agents file error code where one fits, else the message."""
    if isinstance(err, SandboxNotFoundException):
        # The session has ended: not a missing file the agent should recreate.
        return f"the sandbox session has ended: {err}"
    if isinstance(err, NotFoundException):
        return FILE_NOT_FOUND
    text = str(err).lower()
    if "permission denied" in text:
        return PERMISSION_DENIED
    if "is a directory" in text:
        return IS_DIRECTORY
    if "no such file" in text or "not found" in text:
        return FILE_NOT_FOUND
    return str(err) or type(err).__name__


class GregaleSandbox(BaseSandbox):
    """A Gregale sandbox session as a Deep Agents SandboxBackendProtocol.

    Commands run through bash in the session as its unprivileged user, in
    /workspace unless they cd elsewhere. Files inside /workspace go through
    Gregale's file API; files elsewhere through a command, up to 256 KiB.
    The backend does not own the session: kill it (or let its idle timeout
    end it) when the agent is done.
    """

    def __init__(self, *, sandbox: Any, timeout: int = DEFAULT_TIMEOUT_S) -> None:
        """Wraps a session from gregale_sandbox_e2b.Sandbox.create or connect.

        timeout is a command's default limit in seconds when execute() is
        called without one; it must be within the plan's cap.
        """
        if timeout <= 0:
            raise ValueError("timeout must be a positive number of seconds")
        self._sandbox = sandbox
        self._default_timeout = timeout

    @property
    def id(self) -> str:
        """The Gregale session id."""
        return str(self._sandbox.sandbox_id)

    @property
    def sandbox(self) -> Any:
        """The wrapped gregale_sandbox_e2b.Sandbox, for calls Deep Agents has no tool for (ports, the browser, pause)."""
        return self._sandbox

    def execute(self, command: str, *, timeout: Optional[int] = None) -> ExecuteResponse:
        """Runs a shell command and answers its combined output and exit code.

        timeout is in seconds; None or 0 uses the backend's default, since a
        Gregale command always has a limit.
        """
        limit = timeout if timeout else self._default_timeout
        try:
            result = self._sandbox.commands.run(command, timeout=limit)
        except CommandExitException as err:
            result = err
        except SandboxException as err:
            return ExecuteResponse(output=f"Error: {err}", exit_code=1, truncated=False)
        output = _output(result.stdout, result.stderr)
        # The guest cut the output at the plan's cap (SandboxExecOutputMaxBytes).
        truncated = bool(getattr(result, "truncated", False))
        if result.error == "the command timed out":
            prefix = f"Command timed out after {limit} seconds"
            return ExecuteResponse(output=f"{prefix}\n{output}" if output else prefix, exit_code=TIMED_OUT_EXIT_CODE, truncated=truncated)
        if result.error and result.exit_code < 0:
            output = f"{output}\nError: {result.error}" if output else f"Error: {result.error}"
        return ExecuteResponse(output=output, exit_code=result.exit_code, truncated=truncated)

    def upload_files(self, files: List[Tuple[str, bytes]]) -> List[FileUploadResponse]:
        """Writes each file, creating its parent directories; one failure does not stop the rest."""
        responses: List[FileUploadResponse] = []
        for path, content in files:
            if not path.startswith("/"):
                responses.append(FileUploadResponse(path=path, error=INVALID_PATH))
                continue
            try:
                self._sandbox.files.write(path, content)
            except Exception as err:  # noqa: BLE001 - Deep Agents wants per-file results, not a raise
                responses.append(FileUploadResponse(path=path, error=_file_error(err)))
                continue
            responses.append(FileUploadResponse(path=path, error=None))
        return responses

    def download_files(self, paths: List[str]) -> List[FileDownloadResponse]:
        """Reads each file as bytes; one failure does not stop the rest."""
        responses: List[FileDownloadResponse] = []
        for path in paths:
            if not path.startswith("/"):
                responses.append(FileDownloadResponse(path=path, content=None, error=INVALID_PATH))
                continue
            try:
                content = self._sandbox.files.read(path, format="bytes")
            except Exception as err:  # noqa: BLE001 - Deep Agents wants per-file results, not a raise
                responses.append(FileDownloadResponse(path=path, content=None, error=_file_error(err)))
                continue
            responses.append(FileDownloadResponse(path=path, content=content, error=None))
        return responses
