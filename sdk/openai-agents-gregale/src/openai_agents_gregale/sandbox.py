"""A Gregale sandbox client for the OpenAI Agents SDK (Python).

The Agents SDK runs a SandboxAgent's shell and file tools in a sandbox
session it gets from a BaseSandboxClient. This module implements one over the
E2B-compatible Gregale client (gregale_sandbox_e2b), the Python twin of
@gregale/agents-sandbox:

    from agents import Runner
    from agents.run import RunConfig
    from agents.sandbox import Manifest, SandboxAgent, SandboxRunConfig
    from openai_agents_gregale import GregaleSandboxClient, GregaleSandboxClientOptions

    agent = SandboxAgent(name="coder", instructions="...", default_manifest=Manifest())
    run_config = RunConfig(sandbox=SandboxRunConfig(
        client=GregaleSandboxClient(),  # GREGALE_API_KEY
        options=GregaleSandboxClientOptions(network="registries"),
    ))
    result = await Runner.run(agent, "...", run_config=run_config)

Commands run through bash in the session; files go through Gregale's file
API; the workspace is /workspace, the session's disk.
"""

from __future__ import annotations

import asyncio
import io
import logging
import shlex
import time
import uuid
from collections import deque
from collections.abc import Callable
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Literal

from agents.sandbox.errors import (
    ExecTimeoutError,
    ExecTransportError,
    ExposedPortUnavailableError,
    WorkspaceArchiveReadError,
    WorkspaceArchiveWriteError,
    WorkspaceReadNotFoundError,
    WorkspaceWriteTypeError,
)
from agents.sandbox.manifest import Manifest
from agents.sandbox.session import SandboxSession, SandboxSessionState
from agents.sandbox.session.base_sandbox_session import BaseSandboxSession
from agents.sandbox.session.dependencies import Dependencies
from agents.sandbox.session.manager import Instrumentation
from agents.sandbox.session.pty_output import collect_pty_output
from agents.sandbox.session.pty_types import (
    PTY_PROCESSES_MAX,
    PTY_PROCESSES_WARNING,
    PtyExecUpdate,
    allocate_pty_process_id,
    clamp_pty_yield_time_ms,
    process_id_to_prune_from_meta,
    resolve_pty_write_yield_time_ms,
)
from agents.sandbox.session.runtime_helpers import (
    RESOLVE_WORKSPACE_PATH_HELPER,
    RuntimeHelperScript,
)
from agents.sandbox.session.sandbox_client import (
    BaseSandboxClient,
    BaseSandboxClientOptions,
)
from agents.sandbox.session.tar_workspace import shell_tar_exclude_args
from agents.sandbox.snapshot import SnapshotBase, SnapshotSpec, resolve_snapshot
from agents.sandbox.types import ExecResult, ExposedPortEndpoint, User
from agents.sandbox.util.tar_utils import UnsafeTarMemberError, validate_tar_bytes
from agents.sandbox.workspace_paths import posix_path_for_error, sandbox_path_str
from gregale_sandbox_e2b import (
    CommandExitException,
    NotFoundException,
    RateLimitException,
    SandboxException,
    SandboxNotFoundException,
    TimeoutException,
    UnsupportedException,
)
from gregale_sandbox_e2b.aio import AsyncSandbox
from gregale_sandbox_e2b.commands import PtySize

logger = logging.getLogger(__name__)

WORKSPACE_ROOT = "/workspace"
"""Every Gregale session's workspace: the session's disk, where the file API works."""

TIMED_OUT = "the command timed out"
"""The error gregale_sandbox_e2b gives a command that ran past its timeout."""

WORKSPACE_TAR_TIMEOUT_S = 300.0
"""How long archiving or unpacking the workspace may run: the Hobby cap
(SandboxExecTimeoutMaxSec), so it holds on every plan with sandboxes."""

_PortVisibility = Literal["private", "public"]


class GregaleSandboxClientOptions(BaseSandboxClientOptions):
    """Options for a Gregale sandbox session. They are part of the session
    state the SDK serializes, so they hold nothing secret: the API key and
    the commands' environment go to GregaleSandboxClient."""

    type: Literal["gregale"] = "gregale"
    template: str | None = None
    """A preset (codex, opencode, claude-code, code-interpreter, desktop) or one of the account's templates; the stock image by default."""
    network: str | None = None
    """none, registries or web; the account's default when unset."""
    kind: Literal["ephemeral", "persistent"] | None = None
    """persistent keeps memory and /workspace across pauses (pause_on_exit)."""
    ram_mb: int | None = None
    idle_timeout_s: int | None = None
    """Seconds of idleness before the session freezes."""
    lifetime_s: int | None = None
    metadata: dict[str, str] | None = None
    """Labels on the session."""
    exposed_ports: tuple[int, ...] = ()
    """Ports resolve_exposed_port may answer; exposed when the session starts."""
    port_visibility: _PortVisibility = "private"
    """A private port's endpoint carries its preview token in the query."""
    exec_timeout_s: float | None = None
    """A command's limit when exec() sets none; Gregale's default (60 s) when
    unset. Gregale refuses a limit above the plan's cap (300 s Hobby, 1,800 s
    Pro, 3,600 s Scale) rather than shortening it."""
    pause_on_exit: bool = False
    """Pause the session at shutdown instead of ending it; needs kind="persistent"."""
    snapshot_id: str | None = None
    """Start with /workspace restored from a workspace snapshot (persist_snapshot)."""
    checkpoint: str | None = None
    """Start from a ready checkpoint, by name or ID: its memory, root filesystem
    and /workspace. It fixes the session's shape, so template, network and
    ram_mb are not given."""
    volume_gb: int | None = None
    """A persistent session's /workspace volume size."""
    vcpu: int | None = None
    egress_proxy: str | None = None
    """The account's egress proxy a web session leaves through, by name."""
    browser: bool = False
    """Boot with the sandbox browser running (web network, ram_mb >= 1024);
    drive it through session.sandbox."""
    browser_profile: str | None = None
    """A saved browser profile to start the browser with."""
    record: bool = False
    """Record the browser session for replay."""
    docker: bool = False
    """Boot with Docker Engine running; a session at its default RAM is raised to 1024 MB."""
    registry_credentials: dict[str, Any] | None = None
    """With docker: {"project": slug, "registries": [hosts]} to pull private images with the
    project's stored registry credentials; the session sees placeholders, never the password."""


class GregaleSandboxSessionState(SandboxSessionState):
    """What resume needs: the session's id and API origin, never its token,
    which resume re-mints with the client's API key."""

    type: Literal["gregale"] = "gregale"
    sandbox_id: str
    api_base: str
    options: GregaleSandboxClientOptions


def _create_opts(options: GregaleSandboxClientOptions) -> dict[str, Any]:
    opts: dict[str, Any] = {
        "network": options.network,
        "kind": options.kind,
        "ram_mb": options.ram_mb,
        "timeout": options.idle_timeout_s,
        "lifetime": options.lifetime_s,
        "metadata": options.metadata,
        "ports": list(options.exposed_ports) or None,
        "port_visibility": options.port_visibility,
        "snapshot_id": options.snapshot_id,
        "checkpoint": options.checkpoint,
        "volume_gb": options.volume_gb,
        "vcpu": options.vcpu,
        "egress_proxy": options.egress_proxy,
        "browser_profile": options.browser_profile,
        "browser": options.browser or None,
        "record": options.record or None,
        "docker": options.docker or None,
        "registry_credentials": options.registry_credentials or None,
    }
    return {k: v for k, v in opts.items() if v is not None}


def _check_options(options: GregaleSandboxClientOptions, manifest: Manifest) -> None:
    if options.pause_on_exit and options.kind != "persistent":
        raise ValueError('pause_on_exit needs kind="persistent": an ephemeral Gregale session cannot pause')
    if options.checkpoint and (options.template or options.network or options.ram_mb):
        raise ValueError("a session started from a checkpoint takes its template, network and size from it: leave template, network and ram_mb unset")
    if manifest.root != WORKSPACE_ROOT:
        raise ValueError(f"a Gregale session's workspace is {WORKSPACE_ROOT}; the manifest's root is {manifest.root}")


def _hydrate_script(archive: str) -> str:
    """Unpacks archive into /workspace as root, then chowns what it unpacked to /workspace's owner."""
    root, tar = shlex.quote(WORKSPACE_ROOT), shlex.quote(archive)
    return "\n".join(
        [
            "set -e",
            f"owner=$(ls -nd {root} | awk '{{print $3\":\"$4}}')",
            f"tar --no-same-owner -C {root} -xf {tar}",
            f"cd {root}",
            f"tar -tf {tar} | sed -e 's#^\\./##' -e 's#/$##' | grep -v '^$' | tr '\\n' '\\0' | xargs -0 -r chown -h \"$owner\"",
        ]
    )


def _exec_context(err: BaseException) -> dict[str, object]:
    ctx: dict[str, object] = {"backend": "gregale", "provider_error": str(err) or type(err).__name__}
    for attr in ("stdout", "stderr"):
        value = getattr(err, attr, None)
        if value and str(value).strip():
            ctx[attr] = str(value).strip()
    return ctx


def _retryable(err: BaseException) -> bool | None:
    if isinstance(err, (SandboxNotFoundException, UnsupportedException)):
        return False
    if isinstance(err, (RateLimitException, TimeoutException)):
        return True
    return None


PTY_ROWS, PTY_COLS = 24, 80
"""A terminal command's screen size."""

PTY_INPUT_TIMEOUT_S = 10.0
"""How long one write to a terminal may take."""


@dataclass
class _PtyEntry:
    """A command started by pty_exec_start, followed until it ends."""

    handle: Any
    tty: bool
    output_chunks: deque[bytes] = field(default_factory=deque)
    output_lock: asyncio.Lock = field(default_factory=asyncio.Lock)
    output_notify: asyncio.Event = field(default_factory=asyncio.Event)
    output_closed: asyncio.Event = field(default_factory=asyncio.Event)
    last_used: float = field(default_factory=time.monotonic)
    exit_code: int | None = None
    wait_task: asyncio.Task[None] | None = None


def _split_user(argv: list[str]) -> tuple[str | None, list[str]]:
    """SandboxSession prefixes `sudo -u <user> --` for a user; Gregale takes the user itself."""
    if len(argv) >= 4 and argv[0] == "sudo" and argv[1] == "-u" and argv[3] == "--":
        return argv[2], argv[4:]
    return None, argv


class GregaleSandboxSession(BaseSandboxSession):
    """A Gregale sandbox session as an Agents SDK session."""

    state: GregaleSandboxSessionState

    def __init__(self, *, state: GregaleSandboxSessionState, sandbox: AsyncSandbox, envs: dict[str, str] | None = None) -> None:
        self.state = state
        self._sandbox = sandbox
        # From the client, never the serialized state: values may be secrets.
        self._envs = dict(envs or {})
        self._pty_lock = asyncio.Lock()
        self._pty_processes: dict[int, _PtyEntry] = {}
        self._reserved_pty_process_ids: set[int] = set()

    @property
    def sandbox(self) -> AsyncSandbox:
        """The gregale_sandbox_e2b AsyncSandbox, for what the SDK has no call for (the browser, forks, file links, stats)."""
        return self._sandbox

    @property
    def sandbox_id(self) -> str:
        return self.state.sandbox_id

    # ---- paths ---------------------------------------------------------

    async def _validate_path_access(self, path: Path | str, *, for_write: bool = False) -> Path:
        return await self._validate_remote_path_access(path, for_write=for_write)

    def _runtime_helpers(self) -> tuple[RuntimeHelperScript, ...]:
        return (RESOLVE_WORKSPACE_PATH_HELPER,)

    def _current_runtime_helper_cache_key(self) -> object | None:
        return self.state.sandbox_id

    async def _resolved_envs(self) -> dict[str, str]:
        manifest_envs = await self.state.manifest.environment.resolve()
        return {**self._envs, **manifest_envs}

    # ---- commands ------------------------------------------------------

    async def _run(self, cmd: str, *, timeout: float | None, user: str | None = None) -> Any:
        """Runs cmd and answers its result, a non-zero exit included."""
        try:
            return await self._sandbox.commands.run(cmd, envs=await self._resolved_envs(), user=user, timeout=timeout)
        except CommandExitException as err:
            return err

    def _exec_limit(self, timeout: float | None) -> float | None:
        if timeout is None:
            return self.state.options.exec_timeout_s
        return max(float(timeout), 1.0)

    async def _exec_internal(self, *command: str | Path, timeout: float | None = None) -> ExecResult:
        user, argv = _split_user([str(c) for c in command])
        limit = self._exec_limit(timeout)
        try:
            res = await self._run(shlex.join(argv), timeout=limit, user=user)
        except SandboxException as err:
            ctx = _exec_context(err)
            if isinstance(err, TimeoutException):
                raise ExecTimeoutError(command=command, timeout_s=timeout, context=ctx, cause=err) from err
            raise ExecTransportError(command=command, context=ctx, cause=err, retryable=_retryable(err), message=str(err) or None) from err
        if getattr(res, "error", None) == TIMED_OUT:
            raise ExecTimeoutError(command=command, timeout_s=limit, context=_exec_context(res))
        stderr = res.stderr or ""
        if getattr(res, "truncated", False):
            # The guest cut the output at the plan's cap (SandboxExecOutputMaxBytes).
            stderr += "\n[output truncated: the command printed more than the plan's output cap]"
        if getattr(res, "error", None) and res.exit_code < 0:
            stderr += f"\n{res.error}"
        return ExecResult(
            stdout=(res.stdout or "").encode("utf-8", errors="replace"),
            stderr=stderr.encode("utf-8", errors="replace"),
            exit_code=int(res.exit_code),
        )

    # ---- interactive commands -----------------------------------------

    def supports_pty(self) -> bool:
        return True

    async def pty_exec_start(
        self,
        *command: str | Path,
        timeout: float | None = None,
        shell: bool | list[str] = True,
        user: str | User | None = None,
        tty: bool = False,
        yield_time_s: float | None = None,
        max_output_tokens: int | None = None,
    ) -> PtyExecUpdate:
        """Starts a command in the background and reads its output for up to
        yield_time_s (10 s by default). One still running keeps a process ID
        that pty_write_stdin polls; with tty=True it runs on a terminal and
        takes input there. The terminal runs the command in place of its
        shell, so it ends with the command and reports its exit code."""
        run_as, argv = _split_user([str(c) for c in self._prepare_exec_command(*command, shell=shell, user=user)])
        command_text = shlex.join(argv)
        envs = await self._resolved_envs()
        cwd = WORKSPACE_ROOT if self.state.workspace_root_ready else None
        limit = self._exec_limit(timeout)
        entry = _PtyEntry(handle=None, tty=tty)

        async def append(payload: Any) -> None:
            chunk = payload if isinstance(payload, bytes) else str(payload).encode("utf-8", errors="replace")
            async with entry.output_lock:
                entry.output_chunks.append(chunk)
            entry.output_notify.set()

        registered = False
        pruned: _PtyEntry | None = None
        process_id = 0
        process_count = 0
        try:
            if tty:
                entry.handle = await self._sandbox.pty.create(PtySize(rows=PTY_ROWS, cols=PTY_COLS), user=run_as, cwd=cwd, envs=envs, timeout=limit)
                await self._sandbox.pty.send_stdin(entry.handle.pid, f"exec {command_text}\n".encode(), request_timeout=PTY_INPUT_TIMEOUT_S)
            else:
                entry.handle = await self._sandbox.commands.run(command_text, background=True, envs=envs, user=run_as, cwd=cwd, timeout=limit)
            entry.wait_task = asyncio.create_task(self._follow_pty(entry, append))
            async with self._pty_lock:
                process_id = allocate_pty_process_id(self._reserved_pty_process_ids)
                self._reserved_pty_process_ids.add(process_id)
                pruned = self._prune_pty_processes()
                self._pty_processes[process_id] = entry
                process_count = len(self._pty_processes)
                registered = True
        except BaseException as err:
            if not registered and entry.handle is not None:
                await self._terminate_pty(entry)
            if isinstance(err, SandboxException):
                ctx = _exec_context(err)
                if isinstance(err, TimeoutException):
                    raise ExecTimeoutError(command=command, timeout_s=timeout, context=ctx, cause=err) from err
                raise ExecTransportError(command=command, context=ctx, cause=err, retryable=_retryable(err), message=str(err) or None) from err
            raise
        if pruned is not None:
            await self._terminate_pty(pruned)
        if process_count >= PTY_PROCESSES_WARNING:
            logger.warning("Gregale sandbox %s holds %s interactive commands", self.state.sandbox_id, process_count)
        yield_ms = 10_000 if yield_time_s is None else int(yield_time_s * 1000)
        return await self._pty_update(process_id, entry, clamp_pty_yield_time_ms(yield_ms), max_output_tokens)

    async def pty_write_stdin(
        self,
        *,
        session_id: int,
        chars: str,
        yield_time_s: float | None = None,
        max_output_tokens: int | None = None,
    ) -> PtyExecUpdate:
        """Types chars on a terminal command, then reads its output; with no chars, only reads."""
        async with self._pty_lock:
            entry = self._resolve_pty_session_entry(pty_processes=self._pty_processes, session_id=session_id)
        if chars:
            if not entry.tty:
                raise RuntimeError("stdin is not available for this process: start it with tty=True")
            try:
                await self._sandbox.pty.send_stdin(entry.handle.pid, chars.encode("utf-8"), request_timeout=PTY_INPUT_TIMEOUT_S)
            except SandboxException as err:
                raise ExecTransportError(command=("write_stdin",), context=_exec_context(err), cause=err, retryable=_retryable(err)) from err
            await asyncio.sleep(0.1)
        yield_ms = 250 if yield_time_s is None else int(yield_time_s * 1000)
        update = await self._pty_update(session_id, entry, resolve_pty_write_yield_time_ms(yield_time_ms=yield_ms, input_empty=chars == ""), max_output_tokens)
        entry.last_used = time.monotonic()
        return update

    async def pty_terminate_all(self) -> None:
        async with self._pty_lock:
            entries = list(self._pty_processes.values())
            self._pty_processes.clear()
            self._reserved_pty_process_ids.clear()
        for entry in entries:
            await self._terminate_pty(entry)

    async def _follow_pty(self, entry: _PtyEntry, append: Callable[[Any], Any]) -> None:
        """Follows the command's output into entry until it ends."""
        handlers = {"on_pty": append} if entry.tty else {"on_stdout": append, "on_stderr": append}
        try:
            result = await entry.handle.wait(**handlers)
            # A follow cut short answers -1 with an error, not the command's exit.
            entry.exit_code = None if getattr(result, "error", None) == "disconnected" else int(result.exit_code)
        except asyncio.CancelledError:
            raise
        except CommandExitException as err:
            entry.exit_code = int(err.exit_code)
        except Exception as err:  # noqa: BLE001 - the command's end is all the waiter reports
            logger.debug("following command in Gregale sandbox %s failed: %s", self.state.sandbox_id, err)
        if entry.exit_code is not None:
            # Behind output handlers still appending before the close is published.
            async with entry.output_lock:
                pass
            entry.output_closed.set()
            entry.output_notify.set()

    async def _pty_update(self, process_id: int, entry: _PtyEntry, yield_time_ms: int, max_output_tokens: int | None) -> PtyExecUpdate:
        output, original_token_count, closed = await collect_pty_output(
            output_chunks=entry.output_chunks,
            output_lock=entry.output_lock,
            output_notify=entry.output_notify,
            is_done=entry.output_closed.is_set,
            yield_time_ms=yield_time_ms,
            max_output_tokens=max_output_tokens,
        )
        exit_code = entry.exit_code if closed else None
        live: int | None = process_id
        if exit_code is not None:
            async with self._pty_lock:
                self._pty_processes.pop(process_id, None)
                self._reserved_pty_process_ids.discard(process_id)
            live = None
        return PtyExecUpdate(process_id=live, output=output, exit_code=exit_code, original_token_count=original_token_count)

    def _prune_pty_processes(self) -> _PtyEntry | None:
        if len(self._pty_processes) < PTY_PROCESSES_MAX:
            return None
        meta = [(pid, e.last_used, e.output_closed.is_set()) for pid, e in self._pty_processes.items()]
        pid = process_id_to_prune_from_meta(meta)
        if pid is None:
            return None
        self._reserved_pty_process_ids.discard(pid)
        return self._pty_processes.pop(pid, None)

    async def _terminate_pty(self, entry: _PtyEntry) -> None:
        if entry.exit_code is None and entry.handle is not None:
            try:
                await entry.handle.kill()
            except Exception as err:  # noqa: BLE001 - the command may have ended already
                logger.debug("killing a command in Gregale sandbox %s failed: %s", self.state.sandbox_id, err)
        task = entry.wait_task
        if task is not None and not task.done():
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)

    # ---- files ---------------------------------------------------------

    async def read(self, path: Path, *, user: str | User | None = None) -> io.IOBase:
        if user is not None:
            await self._check_read_with_exec(path, user=user)
        workspace_path = await self._validate_path_access(path)
        try:
            data = await self._sandbox.files.read(sandbox_path_str(workspace_path), format="bytes")
        except SandboxNotFoundException as err:
            raise WorkspaceArchiveReadError(path=path, context={"reason": "session_ended"}, cause=err, retryable=False) from err
        except NotFoundException as err:
            raise WorkspaceReadNotFoundError(path=path, cause=err) from err
        except Exception as err:
            raise WorkspaceArchiveReadError(path=path, cause=err, retryable=_retryable(err)) from err
        return io.BytesIO(bytes(data))

    async def write(self, path: Path, data: io.IOBase, *, user: str | User | None = None) -> None:
        if user is not None:
            await self._check_write_with_exec(path, user=user)
        payload = data.read()
        if isinstance(payload, str):
            payload = payload.encode("utf-8")
        if not isinstance(payload, (bytes, bytearray)):
            raise WorkspaceWriteTypeError(path=path, actual_type=type(payload).__name__)
        workspace_path = await self._validate_path_access(path, for_write=True)
        try:
            await self._sandbox.files.write(sandbox_path_str(workspace_path), bytes(payload))
        except Exception as err:
            raise WorkspaceArchiveWriteError(path=workspace_path, cause=err, retryable=_retryable(err)) from err

    async def running(self) -> bool:
        if not self.state.workspace_root_ready:
            return False
        try:
            return bool(await self._sandbox.is_running())
        except Exception:  # noqa: BLE001 - running() answers, it does not raise
            return False

    # ---- workspace -----------------------------------------------------

    def _scratch(self, kind: str) -> str:
        """A file name at the top of /workspace for an archive in transit."""
        return f".gregale-{kind}-{uuid.uuid4().hex[:12]}.tar"

    async def _remove_quietly(self, name: str) -> None:
        try:
            await self._sandbox.files.remove(f"{WORKSPACE_ROOT}/{name}")
        except Exception as err:  # noqa: BLE001 - cleanup must not hide the archive's own outcome
            logger.debug("removing %s from Gregale sandbox %s failed: %s", name, self.state.sandbox_id, err)

    async def persist_workspace(self) -> io.IOBase:
        """The workspace as a tar archive, built in the guest and downloaded through the file API."""
        root = posix_path_for_error(self._workspace_root_path())
        name = self._scratch("persist")
        skip = {*self._persist_workspace_skip_relpaths(), Path(name)}
        excludes = " ".join(shell_tar_exclude_args(skip))
        cmd = f"tar {excludes} -C {shlex.quote(WORKSPACE_ROOT)} -cf {shlex.quote(f'{WORKSPACE_ROOT}/{name}')} ."
        try:
            try:
                # As root, so files an agent made with user="root" are archived too.
                res = await self._run(cmd, timeout=WORKSPACE_TAR_TIMEOUT_S, user="root")
            except SandboxException as err:
                raise WorkspaceArchiveReadError(path=root, context=_exec_context(err), cause=err, retryable=_retryable(err)) from err
            # tar exits 1 when a file changed while it was read (a log being
            # written): the archive is still complete. 2 and above is fatal.
            if res.exit_code not in (0, 1):
                raise WorkspaceArchiveReadError(
                    path=root,
                    context={"reason": "snapshot_nonzero_exit", "exit_code": res.exit_code, "stderr": res.stderr or "", "error": getattr(res, "error", None)},
                    retryable=False,
                )
            try:
                data = await self._sandbox.files.read(f"{WORKSPACE_ROOT}/{name}", format="bytes")
            except Exception as err:
                raise WorkspaceArchiveReadError(path=root, cause=err, retryable=_retryable(err)) from err
            return io.BytesIO(bytes(data))
        finally:
            await self._remove_quietly(name)

    async def hydrate_workspace(self, data: io.IOBase) -> None:
        """Unpacks a tar archive into the workspace: uploaded through the file API, then extracted in the guest."""
        root = posix_path_for_error(self._workspace_root_path())
        raw = data.read()
        if isinstance(raw, str):
            raw = raw.encode("utf-8")
        if not isinstance(raw, (bytes, bytearray)):
            raise WorkspaceWriteTypeError(path=root, actual_type=type(raw).__name__)
        try:
            validate_tar_bytes(bytes(raw), allow_external_symlink_targets=False)
        except UnsafeTarMemberError as err:
            raise WorkspaceArchiveWriteError(
                path=root, context={"reason": "unsafe_or_invalid_tar", "member": err.member, "detail": str(err)}, cause=err
            ) from err
        name = self._scratch("hydrate")
        try:
            try:
                await self._sandbox.files.write(f"{WORKSPACE_ROOT}/{name}", bytes(raw))
                # As root, so directories an agent made with user="root" do not
                # stop the restore; the restored entries then go to the
                # workspace's owner, the user commands run as.
                res = await self._run(_hydrate_script(f"{WORKSPACE_ROOT}/{name}"), timeout=WORKSPACE_TAR_TIMEOUT_S, user="root")
            except SandboxException as err:
                raise WorkspaceArchiveWriteError(path=root, cause=err, retryable=_retryable(err)) from err
            if res.exit_code != 0:
                raise WorkspaceArchiveWriteError(
                    path=root, context={"reason": "hydrate_nonzero_exit", "exit_code": res.exit_code, "stderr": res.stderr or ""}
                )
        finally:
            await self._remove_quietly(name)

    # ---- ports ---------------------------------------------------------

    async def _resolve_exposed_port(self, port: int) -> ExposedPortEndpoint:
        try:
            if self.state.options.port_visibility == "private":
                # Exposing again mints a fresh preview token: the one from create
                # expires (SandboxPreviewTokenTTLSec), and a connect's port list
                # carries none.
                host = await self._sandbox.expose_port(port, visibility="private")
            else:
                try:
                    host = self._sandbox.get_host(port)
                except UnsupportedException:
                    # Not exposed yet on this connection.
                    host = await self._sandbox.expose_port(port, visibility="public")
            token = self._sandbox.preview_token(port)
        except Exception as err:
            raise ExposedPortUnavailableError(
                port=port, exposed_ports=self.state.exposed_ports, reason="backend_unavailable", context={"backend": "gregale"}, cause=err
            ) from err
        hostname, _, explicit = host.partition(":")
        # The preview token rides in the query and is never written to the session state.
        return ExposedPortEndpoint(
            host=hostname,
            port=int(explicit) if explicit else 443,
            tls=True,
            query=f"gregale_preview_token={token}" if token else "",
        )

    async def expose_tcp_port(self, port: int) -> tuple[str, int]:
        """Gives a guest port a public TCP port on the edge, for Postgres,
        Redis or SSH, and answers (host, public port). The port keeps its
        preview URL, with the session's port_visibility."""
        await self._sandbox.expose_port(port, visibility=self.state.options.port_visibility, tcp=True)
        host, _, public = self._sandbox.get_tcp_address(port).rpartition(":")
        return host, int(public)

    async def release_tcp_port(self, port: int) -> None:
        """Gives up a guest port's public TCP port; its preview URL stays. A
        port this connection holds no TCP port for is left alone."""
        try:
            self._sandbox.get_tcp_address(port)
        except SandboxException:
            return
        await self._sandbox.expose_port(port, visibility=self.state.options.port_visibility, tcp=False)

    # ---- snapshots and checkpoints -----------------------------------------

    async def persist_snapshot(self) -> str:
        """Saves /workspace as a workspace snapshot and answers its ID; a new
        session starts from it with GregaleSandboxClientOptions(snapshot_id=...)."""
        return (await self._sandbox.create_snapshot(workspace_only=True)).snapshot_id

    async def checkpoint(self, name: str, labels: dict[str, str] | None = None) -> Any:
        """Captures the session's memory, root filesystem and /workspace as a
        named checkpoint and waits until it is ready (gregale_sandbox_e2b's
        CheckpointInfo). Sessions start from it with
        GregaleSandboxClientOptions(checkpoint=name); it lives until deleted."""
        return await self._sandbox.create_checkpoint(name, metadata=labels)

    # ---- lifecycle -----------------------------------------------------

    async def _shutdown_backend(self) -> None:
        await self.pty_terminate_all()
        if self.state.options.pause_on_exit:
            try:
                await self._sandbox.pause()
            except Exception as err:  # noqa: BLE001 - shutdown is best effort
                # Pausing keeps the session's memory and /workspace; ending it
                # instead would lose what pause_on_exit asked to keep.
                logger.warning("pausing Gregale sandbox %s at shutdown failed: %s", self.state.sandbox_id, err)
            return
        try:
            await self._sandbox.kill()
        except SandboxNotFoundException:
            pass
        except Exception as err:  # noqa: BLE001 - shutdown is best effort
            logger.warning("ending Gregale sandbox %s at shutdown failed: %s", self.state.sandbox_id, err)


class GregaleSandboxClient(BaseSandboxClient[GregaleSandboxClientOptions]):
    """Creates and resumes Gregale sandbox sessions for the Agents SDK.

    api_key defaults to GREGALE_API_KEY and api_base to GREGALE_API_BASE,
    then https://api.gregale.dev. envs is the environment of every command,
    under the manifest's; like the key, it is never written to the session
    state, so pass it again to the client that resumes. transport is
    gregale_sandbox_e2b's HTTP hook, for tests.
    """

    backend_id = "gregale"

    def __init__(
        self,
        *,
        api_key: str | None = None,
        api_base: str | None = None,
        envs: dict[str, str] | None = None,
        transport: Callable[..., Any] | None = None,
        instrumentation: Instrumentation | None = None,
        dependencies: Dependencies | None = None,
    ) -> None:
        self._api: dict[str, Any] = {k: v for k, v in {"api_key": api_key, "api_base": api_base, "transport": transport}.items() if v is not None}
        self._envs = dict(envs or {})
        self._instrumentation = instrumentation if instrumentation is not None else Instrumentation()
        self._dependencies = dependencies

    def _api_base(self) -> str:
        from gregale_sandbox_e2b.api import Api

        return Api(api_key="-", api_base=self._api.get("api_base")).api_base

    async def _create(self, options: GregaleSandboxClientOptions) -> AsyncSandbox:
        return await AsyncSandbox.create(options.template, **_create_opts(options), **self._api)

    async def create(
        self,
        *,
        snapshot: SnapshotSpec | SnapshotBase | None = None,
        manifest: Manifest | None = None,
        options: GregaleSandboxClientOptions | None = None,
    ) -> SandboxSession:
        options = options if options is not None else GregaleSandboxClientOptions()
        manifest = manifest if manifest is not None else Manifest()
        self._validate_manifest_for_create(manifest)
        _check_options(options, manifest)
        sandbox = await self._create(options)
        session_id = uuid.uuid4()
        state = GregaleSandboxSessionState(
            session_id=session_id,
            manifest=manifest,
            snapshot=resolve_snapshot(snapshot, str(session_id)),
            sandbox_id=sandbox.sandbox_id,
            api_base=self._api_base(),
            options=options,
            exposed_ports=options.exposed_ports,
        )
        inner = GregaleSandboxSession(state=state, sandbox=sandbox, envs=self._envs)
        return self._wrap_session(inner, instrumentation=self._instrumentation)

    async def delete(self, session: SandboxSession) -> SandboxSession:
        # The runner calls delete after shutdown, which ended (or paused) the session.
        if not isinstance(session._inner, GregaleSandboxSession):
            raise TypeError("GregaleSandboxClient.delete expects a Gregale session")
        return session

    async def resume(self, state: SandboxSessionState) -> SandboxSession:
        """Reattaches to the session in state, resuming it if paused; if it
        has ended, starts a replacement that start() hydrates from the
        state's snapshot."""
        if not isinstance(state, GregaleSandboxSessionState):
            raise TypeError("GregaleSandboxClient.resume expects a GregaleSandboxSessionState")
        state.assert_path_grants_rebound()
        if state.api_base != self._api_base():
            # The token is minted with this client's key: never send it to another origin's session id.
            raise ValueError(f"this session state belongs to {state.api_base}, not {self._api_base()}")
        try:
            sandbox = await AsyncSandbox.connect(state.sandbox_id, **self._api)
            reconnected = True
        except SandboxNotFoundException:
            sandbox = await self._create(state.options)
            state.sandbox_id = sandbox.sandbox_id
            state.workspace_root_ready = False
            reconnected = False
        inner = GregaleSandboxSession(state=state, sandbox=sandbox, envs=self._envs)
        inner._set_start_state_preserved(reconnected, system=reconnected)
        return self._wrap_session(inner, instrumentation=self._instrumentation)

    def deserialize_session_state(self, payload: dict[str, object]) -> SandboxSessionState:
        return self._deserialize_session_state_payload(payload, GregaleSandboxSessionState)
