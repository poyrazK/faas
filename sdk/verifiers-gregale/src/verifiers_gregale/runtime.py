"""One verifiers runtime as one Gregale sandbox session.

Commands run in the background and are polled, so a long rollout does not
depend on one HTTP response staying open. Files pass through /workspace,
because the session's file API reads and writes there only.
"""

from __future__ import annotations

import asyncio
import base64
import contextlib
import math
import shlex
import uuid
from collections.abc import AsyncIterator
from typing import Any, ClassVar, Dict, List, Optional

from gregale_sandbox_e2b import AsyncSandbox, CommandExitException, CommandResult, RateLimitException, Sandbox
from pydantic import Field, model_validator

from verifiers.v1.configs.runtime import CustomRuntimeConfig, NetworkPolicyConfig
from verifiers.v1.errors import SandboxError
from verifiers.v1.runtimes.backends.custom import CustomRuntimeInfo
from verifiers.v1.runtimes.base import ProgramResult, RuntimeBackend, RuntimeProcess
from verifiers.v1.runtimes.runtime import Runtime
from verifiers.v1.utils.aio import run_shielded
from verifiers.v1.utils.logging import get_logger

from .network import rules

logger = get_logger(__name__)

RAM_STEP_MB = 512
#: The longest any plan lets a command run (SandboxExecTimeoutMaxSec).
MAX_COMMAND_S = 3600
FILE_REQUEST_TIMEOUT_S = 300
REQUEST_TIMEOUT_S = 60
#: A file up to this size comes back with the command that reads it.
INLINE_BYTES = 256 * 1024

# su takes a name, and a task may give a uid. It keeps the working directory
# and the environment except HOME. util-linux's su -c starts a new session,
# which a kill of the command's process group would miss; --session-command
# does not.
_AS_USER = (
    'u=$(getent passwd "$1" 2>/dev/null | cut -d: -f1); c=-c; '
    "su --help 2>&1 | grep -q -e --session-command && c=--session-command; "
    'exec su -s /bin/sh "$c" "$2" "${u:-$1}"'
)
_NO_INPUT = 'exec "$@" < /dev/null'
# $1 is the staged copy; the rest is the command, run as the runtime's user.
_WRITE = 's=$1; shift; chmod 644 "$s"; "$@"; rc=$?; rm -f "$s"; exit $rc'
_PUT = 'mkdir -p -- "$(dirname -- "$1")" && cat -- "$2" > "$1"'
_READ = (
    's=$1 max=$2; shift 2; "$@" > "$s" || { rc=$?; rm -f "$s"; exit $rc; }; '
    'if [ "$(wc -c < "$s")" -le "$max" ]; then base64 < "$s"; rm -f "$s"; else chmod 644 "$s"; echo @; fi'
)
# setsid takes the server out of the process group that ends with this command.
_DETACH = 'log=$1; shift; s=; command -v setsid >/dev/null 2>&1 && s=setsid; : > "$log" || exit 1; $s nohup "$@" > "$log" 2>&1 < /dev/null &'


class GregaleConfig(CustomRuntimeConfig, NetworkPolicyConfig):
    image: str = "python:3.11-slim"
    """The image to start. A task's own image replaces it."""
    template: Optional[str] = None
    """Start this Gregale template and no image, not even the task's."""
    workdir: Optional[str] = None
    """Where commands run and relative paths start; the task's, or /app."""
    memory: Optional[float] = Field(default=None, gt=0)
    """Memory in GB, a hard limit; the plan's default when neither this nor the task sets it."""
    vcpu: Optional[int] = Field(default=None, ge=1)
    """vCPUs, where your account may choose them."""
    lifetime: Optional[float] = Field(default=None, gt=0)
    """Longest the session may live, in seconds; the plan's maximum when unset."""
    ready_timeout: float = Field(default=900, gt=0)
    """Longest wait for the session to start, in seconds, its first image pull included."""
    allow_subdomains: bool = False
    """Accept that a rule allowing a host also opens every name below it."""
    labels: Dict[str, str] = Field(default_factory=dict)
    """Labels for every session."""

    @model_validator(mode="after")
    def _expressible(self) -> "GregaleConfig":
        rules(self, self.allow_subdomains)
        return self


class GregaleProcess(RuntimeProcess):
    """A command whose output arrives as it is polled. The session answers in
    text, so output that is not UTF-8 does not come through exactly."""

    def __init__(self, backend: "GregaleBackend", runtime: Runtime, handle: Any, pidfile: str) -> None:
        self._backend, self._runtime, self._handle, self._pidfile = backend, runtime, handle, pidfile
        self._out: asyncio.Queue[Optional[bytes]] = asyncio.Queue()
        self._err: asyncio.Queue[Optional[bytes]] = asyncio.Queue()
        self.stdout, self.stderr = _chunks(self._out), _chunks(self._err)
        self._ended = asyncio.create_task(self._follow())
        # Someone who only reads the output never asks how it ended.
        self._ended.add_done_callback(lambda task: task.cancelled() or task.exception())

    async def _follow(self) -> int:
        loop = asyncio.get_running_loop()

        def into(queue: "asyncio.Queue[Optional[bytes]]") -> Any:
            return lambda text: loop.call_soon_threadsafe(queue.put_nowait, text.encode())

        try:
            return (await self._backend._result(self._handle, on_stdout=into(self._out), on_stderr=into(self._err))).exit_code
        finally:
            self._out.put_nowait(None)
            self._err.put_nowait(None)

    async def write(self, data: bytes) -> None:
        with _as_sandbox_error("write to the process"):
            await self._handle.send_stdin(data, request_timeout=REQUEST_TIMEOUT_S)

    async def wait(self) -> int:
        # A cancelled wait leaves the process and its output alone.
        return await asyncio.shield(self._ended)

    async def poll(self) -> Optional[int]:
        return self._ended.result() if self._ended.done() else None

    async def terminate(self) -> None:
        if self._ended.done():
            return
        stop = 'p=$(cat "$1") && { kill -TERM "-$p" 2>/dev/null || kill -TERM "$p"; }'
        await self._backend.run(self._runtime.with_user(None), ["sh", "-c", stop, "sh", self._pidfile], {})

    async def kill(self) -> None:
        if not self._ended.done():
            with _as_sandbox_error("stop the process"):
                await self._handle.kill()


async def _chunks(queue: "asyncio.Queue[Optional[bytes]]") -> AsyncIterator[bytes]:
    while (chunk := await queue.get()) is not None:
        yield chunk


class GregaleBackend(RuntimeBackend):
    """A Gregale session: its own Firecracker microVM, started from the task's
    image. Reads GREGALE_API_KEY."""

    config_class = GregaleConfig
    config: GregaleConfig

    SUPPORTS_TASK_IMAGES: ClassVar[bool] = True
    SUPPORTS_USER_SWITCHING: ClassVar[bool] = True
    SUPPORTS_MEMORY_LIMIT: ClassVar[bool] = True

    def __init__(self, config: GregaleConfig, name: Optional[str] = None) -> None:
        super().__init__(name)
        self.config = config
        self.info = CustomRuntimeInfo(**config.model_dump())
        self._sandbox: Optional[AsyncSandbox] = None
        self._workdir = config.workdir or "/app"
        self._command_cap_s = MAX_COMMAND_S

    # -- lifecycle ---------------------------------------------------------

    async def start(self) -> None:
        config = self.config
        with _as_sandbox_error("start a session"):
            # Open until prepare_execution: setup installs the harness.
            self._sandbox = await AsyncSandbox.create(
                **({"template": config.template} if config.template else {"image": config.image}),
                network="web",
                ram_mb=max(math.ceil(config.memory * 1024 / RAM_STEP_MB), 1) * RAM_STEP_MB if config.memory else None,
                vcpu=config.vcpu,
                lifetime=config.lifetime,
                metadata={"verifiers": self.name[:63].strip("._-"), **config.labels},
                ready_timeout=config.ready_timeout,
                request_timeout=REQUEST_TIMEOUT_S,
            )
        self.info.id = self._sandbox.sandbox_id
        result = await self._run(["mkdir", "-p", "--", self._workdir], cwd="/")
        if result.exit_code:
            raise SandboxError(f"could not create the working directory {self._workdir}: {result.stderr.strip()}")

    async def teardown(self) -> None:
        # The session's end takes its processes with it.
        self._background.clear()
        if self._sandbox is None:
            return
        try:
            await self._sandbox.kill()
        except Exception as err:  # noqa: BLE001 - teardown is best-effort
            logger.warning("Could not close Gregale session %s: %s", self.info.id, err)
        else:
            self._sandbox = None

    def cleanup(self) -> None:
        if self._sandbox is not None:
            with contextlib.suppress(Exception):
                Sandbox.kill(self._sandbox.sandbox_id)
            self._sandbox = None

    def _session(self) -> AsyncSandbox:
        if self._sandbox is None:
            raise SandboxError("the Gregale session is not running")
        return self._sandbox

    async def prepare_execution(self, routes: Optional[List[str]], network: Optional[NetworkPolicyConfig] = None) -> None:
        if not self.network_restricted:
            return
        wanted = {"allow": [], "deny": []} if routes is None else rules(network or self.config, self.config.allow_subdomains, routes)
        with _as_sandbox_error("apply the network policy"):
            change = await self._session().update_network(**wanted)
        if change.get("applied") != "live":
            raise SandboxError(f"Gregale did not apply the network policy to the running session: {change.get('applied')}")

    # -- commands ----------------------------------------------------------

    async def run(self, runtime: Runtime, argv: List[str], env: Dict[str, str]) -> ProgramResult:
        result = await self._run(_as_user(runtime.user, ["sh", "-c", _NO_INPUT, "sh", *argv], runtime.process_env(env)), runtime.process_env(env))
        if result.truncated:
            logger.warning("Gregale dropped part of a command's output: it wrote more than the plan keeps")
        return ProgramResult(result.exit_code, result.stdout, result.stderr)

    async def exec(self, runtime: Runtime, argv: List[str], env: Dict[str, str]) -> RuntimeProcess:
        env = runtime.process_env(env)
        pidfile = f"/tmp/.vf-{uuid.uuid4().hex}.pid"
        command = ["sh", "-c", 'echo $$ > "$1"; shift; exec "$@"', "sh", pidfile, *_as_user(runtime.user, argv, env)]
        handle = await self._launch(command, env)
        return GregaleProcess(self, runtime, handle, pidfile)

    async def run_background(self, runtime: Runtime, argv: List[str], env: Dict[str, str], log: str) -> None:
        # Detached, because the plan limits how long a command may run and a
        # server lives as long as its session.
        env = runtime.process_env(env)
        result = await self._run(_as_user(runtime.user, ["sh", "-c", _DETACH, "sh", log, *argv], env), env)
        if result.exit_code:
            raise SandboxError(f"could not start {argv[0]!r} in the background: {result.stderr.strip()[-500:]}")

    async def _run(self, argv: List[str], env: Optional[Dict[str, str]] = None, cwd: Optional[str] = None) -> CommandResult:
        handle = await self._launch(argv, env, cwd)
        try:
            return await self._result(handle)
        except BaseException:
            # verifiers cancels at its own deadline. Left alone, the command
            # would keep working while the rollout is scored.
            with contextlib.suppress(Exception):
                await run_shielded(handle.kill())
            raise

    async def _result(self, handle: Any, **handlers: Any) -> CommandResult:
        with _as_sandbox_error("follow a command"):
            try:
                result = await handle.wait(**handlers)
            except CommandExitException as exited:
                result = exited
        if result.error:
            raise SandboxError(f"{result.error}: a Gregale command runs for at most {self._command_cap_s} seconds on your plan")
        return result

    async def _launch(self, argv: List[str], env: Optional[Dict[str, str]] = None, cwd: Optional[str] = None) -> Any:
        """Starts a command with the longest timeout the plan allows."""
        commands = self._session().commands
        while True:
            limit_s = self._command_cap_s
            launch = asyncio.ensure_future(commands.run(argv, background=True, cwd=cwd or self._workdir, envs=env or None, user="root", timeout=limit_s))
            try:
                with _as_sandbox_error("start a command", RateLimitException):
                    return await asyncio.shield(launch)
            except asyncio.CancelledError:
                # The command starts anyway, so stop it once it has a handle.
                with contextlib.suppress(Exception):
                    await run_shielded(_kill_started(launch))
                raise
            except RateLimitException as err:
                cap = _timeout_cap(err)
                if cap is None or cap >= limit_s:
                    raise SandboxError(f"Gregale could not start a command: {err}") from err
                self._command_cap_s = cap

    # -- files -------------------------------------------------------------

    async def read(self, runtime: Runtime, path: str, max_bytes: Optional[int] = None) -> bytes:
        staged = _staged()
        copy = ["cat", "--", path] if max_bytes is None else ["head", "-c", str(max_bytes), "--", path]
        env = runtime.process_env({})
        result = await self._run(["sh", "-c", _READ, "sh", staged, str(INLINE_BYTES), *_as_user(runtime.user, copy, env)], env)
        if result.exit_code:
            raise SandboxError(f"read {path!r}: {result.stderr.strip()[-500:]}")
        if result.stdout.strip() != "@":
            return base64.b64decode(result.stdout)
        try:
            with _as_sandbox_error(f"read {path!r}"):
                return bytes(await self._session().files.read(staged, format="bytes", request_timeout=FILE_REQUEST_TIMEOUT_S))
        finally:
            with contextlib.suppress(SandboxError):
                await self._run(["rm", "-f", staged])

    async def write(self, runtime: Runtime, path: str, data: bytes) -> None:
        staged = _staged()
        with _as_sandbox_error(f"write {path!r}"):
            await self._session().files.write(staged, data, request_timeout=FILE_REQUEST_TIMEOUT_S)
        env = runtime.process_env({})
        result = await self._run(["sh", "-c", _WRITE, "sh", staged, *_as_user(runtime.user, ["sh", "-c", _PUT, "sh", path, staged], env)], env)
        if result.exit_code:
            raise SandboxError(f"write {path!r}: {result.stderr.strip()[-500:]}")


def _staged() -> str:
    return f"/workspace/.vf-{uuid.uuid4().hex}"


def _as_user(user: Optional[str], argv: List[str], env: Dict[str, str]) -> List[str]:
    if user in (None, "root", "0"):
        return argv
    # su sets HOME to the user's own; one that was asked for wins.
    home = ["env", f"HOME={env['HOME']}"] if "HOME" in env else []
    return ["sh", "-c", _AS_USER, "sh", str(user), f"exec {shlex.join([*home, *argv])}"]


async def _kill_started(launch: "asyncio.Future[Any]") -> None:
    await (await launch).kill()


@contextlib.contextmanager
def _as_sandbox_error(what: str, *keep: type) -> Any:
    """A failure of the session or the API is one rollout's, not the run's."""
    try:
        yield
    except (SandboxError, *keep):
        raise
    except Exception as err:
        raise SandboxError(f"Gregale could not {what}: {err}") from err


def _timeout_cap(err: RateLimitException) -> Optional[int]:
    """The plan's cap from a refused timeout_ms, in seconds."""
    problem = getattr(err.__cause__, "problem", None) or {}
    if problem.get("code") != "agent_limit" or not str(problem.get("detail", "")).startswith("timeout_ms"):
        return None
    limit = problem.get("limit")
    return int(limit) // 1000 if limit else None
