"""Sandbox.run_synced: send the local edits, run one command in the synced
directory, and bring back the files it changed (ADR-20261218140941 amendment
14)."""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any, Callable, Dict, List, Optional, Union

from .commands import Commands
from .connection import Connection
from .errors import CommandExitException, CommandResult
from .sync import SyncResult, sync_workspace


@dataclass
class RunSyncedResult:
    #: The sync that sent your edits. When its applied is false nothing ran.
    before: SyncResult
    #: What the command answered; a non-zero exit code is here, not raised.
    command: Optional[CommandResult] = None
    #: The sync that brought the command's files back; its planned pulls name
    #: them. applied is false when a conflict or held deletes stopped it.
    after: Optional[SyncResult] = None
    #: Why the second sync failed. The command ran: call sync() for its files
    #: rather than run it again.
    after_error: Optional[Exception] = None


def run_synced(
    conn: Connection,
    commands: Commands,
    local_dir: str,
    cmd: Union[str, List[str]],
    *,
    cwd: Optional[str] = None,
    envs: Optional[Dict[str, str]] = None,
    user: Optional[str] = None,
    timeout: Optional[float] = None,
    on_stdout: Optional[Callable[[str], Any]] = None,
    on_stderr: Optional[Callable[[str], Any]] = None,
    **sync: Any,
) -> RunSyncedResult:
    for name in ("direction", "dry_run", "only"):
        if name in sync:
            raise TypeError(f"run_synced takes no {name}: it syncs both ways, before and after the command")
    before = sync_workspace(conn, local_dir, **sync)
    if not before.applied:
        return RunSyncedResult(before)
    handle = commands.run(cmd, background=True, cwd=cwd or before.remote, envs=envs, user=user, timeout=timeout, on_stdout=on_stdout, on_stderr=on_stderr)
    try:
        command = handle.wait()
    except CommandExitException as err:
        command = CommandResult(err.stdout, err.stderr, err.exit_code, err.error, truncated=err.truncated)
    except KeyboardInterrupt:
        handle.kill()
        raise
    try:
        return RunSyncedResult(before, command, sync_workspace(conn, local_dir, **sync))
    except Exception as err:  # noqa: BLE001 - the command's outcome must reach the caller
        return RunSyncedResult(before, command, after_error=err)
