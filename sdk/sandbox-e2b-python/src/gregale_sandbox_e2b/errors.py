"""Exceptions with the names E2B-style code catches.

Written for Gregale; the names alone are kept for compatibility.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Optional


class SandboxException(Exception):
    """Anything the sandbox or the API refused."""


class NotFoundException(SandboxException):
    """A session, file or command that does not exist."""


class SandboxNotFoundException(NotFoundException):
    """A session that does not exist or has ended."""


class VolumeVersionBehindException(SandboxException):
    """Gregale only: a paused session writes a named volume whose newer copy
    was lost with its node, so it resumes only from the volume's newest stored
    version, without its memory, once you accept that: connect again with
    accept_older_volume_versions=True (ADR-20261209094558 amendment 1)."""

    code = "sandbox_volume_version_behind"


class SyncConflictException(SandboxException):
    """Gregale only: the sandbox's files changed between a sync's plan and its
    apply, so nothing was applied; conflicts lists each path. Sandbox.sync
    reports these in its result rather than raising."""

    code = "sandbox_sync_conflict"

    def __init__(self, message: str, conflicts: "list" = None) -> None:  # type: ignore[assignment]
        super().__init__(message)
        self.conflicts = conflicts or []


class AuthenticationException(SandboxException):
    """The API key is missing or refused."""


class TimeoutException(SandboxException):
    """A request or a command ran out of time."""


class RateLimitException(SandboxException):
    """A plan limit or rate limit was reached."""


class InvalidArgumentException(SandboxException):
    """A request the API took as invalid."""


class NotEnoughSpaceException(SandboxException):
    """The workspace is full."""


class UnsupportedException(SandboxException):
    """A call Gregale does not support, or supports differently.

    The message names the call and what to use instead.
    """

    def __init__(self, call: str, alternative: str) -> None:
        super().__init__(f"{call} is not supported on Gregale: {alternative}")
        self.call = call


@dataclass
class CommandResult:
    """A finished command's output and exit code."""

    stdout: str
    stderr: str
    exit_code: int
    error: Optional[str] = None
    #: Gregale only: the guest cut the output at the plan's cap
    #: (SandboxExecOutputMaxBytes), so stdout and stderr are partial.
    truncated: bool = False


class CommandExitException(SandboxException):
    """A foreground command, or a waited-for background one, exited non-zero."""

    def __init__(self, result: CommandResult) -> None:
        super().__init__(result.error or f"command exited with code {result.exit_code}")
        self.stdout = result.stdout
        self.stderr = result.stderr
        self.exit_code = result.exit_code
        self.error = result.error
        self.truncated = result.truncated
