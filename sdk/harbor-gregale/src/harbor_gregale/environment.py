"""One Harbor trial environment as one Gregale sandbox session.

The session boots the task's prebuilt image (or a Gregale template) in its
own Firecracker microVM. Harbor's commands run in the background and are
polled, so a long agent run does not depend on one HTTP response staying
open. Files travel as archives staged in /workspace, because the session's
file API writes there only, and root moves them into place.
"""

from __future__ import annotations

import asyncio
import contextlib
import io
import math
import os
import re
import shlex
import tempfile
import uuid
from pathlib import Path
from typing import Any, Dict, List, Optional, override

from dockerfile_parse import DockerfileParser
from dockerfile_parse.parser import image_from
from gregale_sandbox_e2b import (
    AsyncSandbox,
    CommandExitException,
    RateLimitException,
)
from pydantic import Field, model_validator

from harbor.environments.base import BaseEnvironment, ExecResult
from harbor.environments.capabilities import EnvironmentCapabilities, EnvironmentResourceCapabilities
from harbor.environments.definition import COMPOSE_FILE_NAME, DOCKERFILE_NAME, parse_dockerfile_workdir
from harbor.environments.options import EnvironmentOptions
from harbor.environments.tar_transfer import (
    extract_dir_from_bytes,
    pack_dir_to_bytes,
    remote_pack_command,
    remote_unpack_command,
    tar_pack_succeeded,
)
from harbor.models.task.config import NetworkMode
from harbor.models.trial.config import ResourceMode

WORKSPACE = "/workspace"
DEFAULT_PATH = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
RAM_STEP_MB = 512
#: The longest any plan lets a command run (SandboxExecTimeoutMaxSec).
MAX_COMMAND_S = 3600
#: The exit code timeout(1) gives a command it stopped.
TIMED_OUT = 124
TRANSFER_TIMEOUT_S = 300
FILE_REQUEST_TIMEOUT_S = 300
POLL_REQUEST_TIMEOUT_S = 60

# su takes a name, and Harbor may give a uid. It keeps the environment and
# the working directory. util-linux's su -c starts a new session, which a kill
# of the command's process group would miss; --session-command does not.
_AS_USER = (
    'u=$(getent passwd "$1" 2>/dev/null | cut -d: -f1); c=-c; '
    "su --help 2>&1 | grep -q -e --session-command && c=--session-command; "
    'exec su -s /bin/bash "$c" "$2" "${u:-$1}"'
)


class GregaleOptions(EnvironmentOptions):
    """What --ek takes."""

    template: Optional[str] = Field(default=None, description="Start from this Gregale template instead of the task's docker_image. {name} becomes the task's environment name.")
    workdir: Optional[str] = Field(default=None, description="Working directory when the task sets none and has no Dockerfile that does.")
    vcpu: Optional[int] = Field(default=None, ge=1, description="vCPUs per session; the plan's default when unset.")
    lifetime_sec: Optional[int] = Field(default=None, ge=1, description="Longest a session may live; the plan's maximum when unset.")
    ready_timeout_sec: float = Field(default=900, gt=0, description="Longest wait for a session to start, its first image pull included.")
    allow_subdomains: bool = Field(default=False, description="Run tasks whose network allowlist names hosts, opening each host with all its subdomains.")
    labels: Dict[str, str] = Field(default_factory=dict, description="Labels to put on every session.")

    @model_validator(mode="after")
    def _absolute_workdir(self) -> "GregaleOptions":
        if self.workdir and not self.workdir.startswith("/"):
            raise ValueError("workdir must be an absolute path")
        return self


class GregaleEnvironment(BaseEnvironment):
    """A Gregale sandbox session per trial. Reads GREGALE_API_KEY."""

    options_model = GregaleOptions
    options: GregaleOptions

    def __init__(self, *args: Any, **kwargs: Any) -> None:
        super().__init__(*args, **kwargs)
        self._sandbox: Optional[AsyncSandbox] = None
        self._command_cap_s = MAX_COMMAND_S
        dockerfile = _final_stage(self.environment_dir / DOCKERFILE_NAME)
        # A session does not apply the image's own ENV and WORKDIR to its
        # commands, so they come from the Dockerfile when the task has one.
        self._workdir = self.task_env_config.workdir or _dockerfile_workdir(dockerfile) or self.options.workdir or "/"
        self._image_env = _dockerfile_env(dockerfile)

    @staticmethod
    @override
    def type() -> str:
        return "gregale"

    @classmethod
    @override
    def preflight(cls, kwargs: Optional[Dict[str, Any]] = None) -> None:
        super().preflight(kwargs)
        if not os.environ.get("GREGALE_API_KEY"):
            raise SystemExit("Gregale environments need an API key: set GREGALE_API_KEY and try again.")

    @property
    @override
    def capabilities(self) -> EnvironmentCapabilities:
        # Harbor wants an allowlist kept exactly or the task refused, and a
        # Gregale rule for a name covers every name below it too.
        named = self.options.allow_subdomains
        return EnvironmentCapabilities(
            disable_internet=True,
            network_allowlist=True,
            network_allowlist_hostnames=named,
            network_allowlist_wildcard_hostnames=named,
        )

    @classmethod
    @override
    def resource_capabilities(cls) -> EnvironmentResourceCapabilities:
        # A session's memory is a hard ceiling. Its vCPUs come with the plan.
        return EnvironmentResourceCapabilities(memory_limit=True)

    @override
    def _validate_definition(self) -> None:
        if (self.environment_dir / COMPOSE_FILE_NAME).exists():
            raise ValueError("Gregale environments run one container per task; this task needs Docker Compose.")
        if self.options.template or self.task_env_config.docker_image:
            return
        if (self.environment_dir / DOCKERFILE_NAME).exists():
            raise ValueError(
                "Gregale starts a task from a prebuilt image, and this task has only a Dockerfile. Build it once with\n"
                f"  gregale sandbox template publish {shlex.quote(str(self.environment_dir))}\n"
                "and pass the template's name with --ek template=NAME, or set [environment].docker_image."
            )
        raise FileNotFoundError(f"{self.environment_dir} defines no environment: set [environment].docker_image in task.toml.")

    # -- lifecycle ---------------------------------------------------------

    @override
    async def start(self, force_build: bool) -> None:
        opts = self.options
        source: Dict[str, Any] = {"image": self.task_env_config.docker_image}
        if opts.template:
            source = {"template": opts.template.replace("{name}", self.environment_name)}
        elif force_build and (self.environment_dir / DOCKERFILE_NAME).exists():
            self.logger.warning("Gregale does not build during a trial; using the prebuilt image %s", source["image"])
        ram_mb = self._resource_limit_value("memory", auto_mode=ResourceMode.LIMIT)
        self._sandbox = await AsyncSandbox.create(
            **source,
            **self._network(),
            ram_mb=max(math.ceil(ram_mb / RAM_STEP_MB), 1) * RAM_STEP_MB if ram_mb else None,
            vcpu=opts.vcpu,
            lifetime=opts.lifetime_sec,
            metadata={"harbor-session": _label(self.session_id), **opts.labels},
            ready_timeout=opts.ready_timeout_sec,
            request_timeout=POLL_REQUEST_TIMEOUT_S,
        )
        self.logger.debug("Gregale session %s runs %s", self._sandbox.sandbox_id, next(iter(source.values())))
        try:
            await self._must(f"mkdir -p {shlex.quote(self._workdir)}", "create the working directory")
            await self.ensure_dirs(self._mount_targets(writable_only=True))
            await self._upload_environment_dir_after_start()
        except BaseException:
            await asyncio.shield(self.stop(delete=True))
            raise

    def _network(self) -> Dict[str, Any]:
        mode, hosts = self.network_policy.network_mode, list(self.network_policy.allowed_hosts)
        # An empty allowlist allows nothing; a web session without rules
        # would reach everything.
        if mode == NetworkMode.NO_NETWORK or (mode == NetworkMode.ALLOWLIST and not hosts):
            return {"network": "none"}
        # Gregale writes "*.example.com" as example.com, which includes it.
        return {"network": "web", "allow": sorted({host.removeprefix("*.") for host in hosts}) or None}

    @override
    async def stop(self, delete: bool) -> None:
        sandbox, self._sandbox = self._sandbox, None
        if sandbox is None:
            return
        if not delete:
            self.logger.info("Leaving Gregale session %s open; it ends on its own after it is idle", sandbox.sandbox_id)
            return
        try:
            await sandbox.kill()
        except Exception as err:
            self.logger.error("Could not close Gregale session %s: %s", sandbox.sandbox_id, err)

    def _session(self) -> AsyncSandbox:
        if self._sandbox is None:
            raise RuntimeError("The Gregale session is not running: call start() first.")
        return self._sandbox

    # -- commands ----------------------------------------------------------

    @override
    async def exec(
        self,
        command: str,
        cwd: Optional[str] = None,
        env: Optional[Dict[str, str]] = None,
        timeout_sec: Optional[int] = None,
        user: str | int | None = None,
    ) -> ExecResult:
        return await self._run(
            command,
            cwd=cwd or self._workdir,
            env={**self._image_env, **(self._merge_env(env) or {})},
            timeout_sec=timeout_sec,
            user=self._resolve_user(user),
            emit=self._output_callback(),
        )

    async def _run(
        self,
        command: str,
        *,
        cwd: str = "/",
        env: Optional[Dict[str, str]] = None,
        timeout_sec: Optional[float] = None,
        user: str | int | None = None,
        emit: Any = None,
    ) -> ExecResult:
        argv = ["/bin/bash", "-c", command]
        if user is not None and str(user) not in ("root", "0"):
            argv = ["/bin/sh", "-c", _AS_USER, "sh", str(user), command]

        handlers: Dict[str, Any] = {}
        if emit is not None:
            handlers = {"on_stdout": lambda text: emit(text, "stdout"), "on_stderr": lambda text: emit(text, "stderr")}
        handle, limit_s = await self._launch(argv, cwd, env, timeout_sec)
        try:
            result = await handle.wait(**handlers)
        except CommandExitException as exited:
            result = exited
        except BaseException:
            # Harbor cancels a command at its own deadline, or its output is
            # lost. Left alone, it would keep working while the verifier runs.
            with contextlib.suppress(Exception):
                await asyncio.shield(handle.kill())
            raise
        stderr, code = result.stderr, result.exit_code
        if result.truncated:
            self.logger.warning("Gregale dropped part of a command's output: it wrote faster than the plan's output cap allows")
        if result.error:
            note = f"Command timed out after {limit_s:g} seconds"
            stderr, code = f"{stderr}\n{note}" if stderr else note, TIMED_OUT
        return ExecResult(stdout=result.stdout, stderr=stderr, return_code=code)

    async def _launch(self, argv: List[str], cwd: str, env: Optional[Dict[str, str]], timeout_sec: Optional[float]) -> Any:
        """Starts a command with the timeout asked for, or the longest the plan allows."""
        commands = self._session().commands
        while True:
            limit_s = min(timeout_sec or MAX_COMMAND_S, self._command_cap_s)
            launch = asyncio.ensure_future(commands.run(argv, background=True, cwd=cwd, envs=env or None, user="root", timeout=limit_s))
            try:
                return await asyncio.shield(launch), limit_s
            except asyncio.CancelledError:
                # The command starts anyway, so stop it once it has a handle.
                with contextlib.suppress(Exception):
                    await (await launch).kill()
                raise
            except RateLimitException as err:
                cap = _timeout_cap(err)
                if cap is None or cap >= limit_s:
                    raise
                self._command_cap_s = cap
                self.logger.warning("Your Gregale plan stops a command after %d seconds; longer agent runs need a higher plan", cap)

    async def _must(self, command: str, what: str) -> ExecResult:
        res = await self._run(command, timeout_sec=TRANSFER_TIMEOUT_S)
        if res.return_code != 0:
            raise RuntimeError(f"Could not {what} in the Gregale session: {(res.stderr or res.stdout or '').strip()}")
        return res

    # -- files -------------------------------------------------------------

    @contextlib.asynccontextmanager
    async def _staged(self) -> Any:
        """A path in /workspace that is removed afterwards."""
        path = f"{WORKSPACE}/.harbor-{uuid.uuid4().hex[:12]}"
        try:
            yield path
        finally:
            with contextlib.suppress(Exception):
                await self._run(f"rm -f {path}", timeout_sec=30)

    async def _put(self, path: str, data: bytes) -> None:
        await self._session().files.write(path, data, request_timeout=FILE_REQUEST_TIMEOUT_S)

    async def _get(self, path: str) -> bytes:
        return await self._session().files.read(path, format="bytes", request_timeout=FILE_REQUEST_TIMEOUT_S)

    @override
    async def upload_file(self, source_path: Path | str, target_path: str) -> None:
        source = Path(source_path)
        data = await asyncio.to_thread(source.read_bytes)
        target, mode = shlex.quote(target_path), source.stat().st_mode & 0o777
        async with self._staged() as staged:
            await self._put(staged, data)
            await self._must(f"mkdir -p \"$(dirname -- {target})\" && cp {staged} {target} && chmod {mode:o} {target}", f"upload {target_path}")

    @override
    async def upload_dir(self, source_dir: Path | str, target_dir: str) -> None:
        archive = await asyncio.to_thread(pack_dir_to_bytes, source_dir, compress=True, include_root=False)
        async with self._staged() as staged:
            await self._put(staged, archive.getvalue())
            await self._must(remote_unpack_command(staged, target_dir, no_same_owner=True), f"upload to {target_dir}")

    @override
    async def download_file(self, source_path: str, target_path: Path | str) -> None:
        async with self._staged() as staged:
            await self._must(f"cp -L -- {shlex.quote(source_path)} {staged} && chmod 644 {staged}", f"download {source_path}")
            data = await self._get(staged)
        target = Path(target_path)
        target.parent.mkdir(parents=True, exist_ok=True)
        await asyncio.to_thread(target.write_bytes, data)

    @override
    async def download_dir(self, source_dir: str, target_dir: Path | str) -> None:
        async with self._staged() as staged:
            packed = await self._run(remote_pack_command(source_dir, staged), timeout_sec=TRANSFER_TIMEOUT_S)
            if not tar_pack_succeeded(packed.return_code, stdout=packed.stdout, stderr=packed.stderr, logger=self.logger):
                raise RuntimeError(f"Could not download {source_dir} from the Gregale session: {(packed.stderr or packed.stdout or '').strip()}")
            await self._must(f"chmod 644 {staged}", f"download {source_dir}")
            data = await self._get(staged)
        await asyncio.to_thread(extract_dir_from_bytes, data, target_dir)


def _final_stage(dockerfile: Path) -> bytes:
    """A task's Dockerfile as the one stage its image ends up with: the last
    stage, after the earlier stages it is built FROM. Empty without a file."""
    if not dockerfile.exists():
        return b""
    preamble: List[str] = []
    stages: List[List[str]] = []
    named: Dict[str, List[str]] = {}
    for step in DockerfileParser(fileobj=io.BytesIO(dockerfile.read_bytes())).structure:
        if step["instruction"] == "FROM":
            image, name = image_from(step["value"])
            # Built from an earlier stage, it goes on from that stage's steps.
            stages.append(list(named.get((image or "").lower(), [step["content"]])))
            if name:
                named[name.lower()] = stages[-1]
        else:
            (stages[-1] if stages else preamble).append(step["content"])
    return "".join(line if line.endswith("\n") else line + "\n" for line in preamble + (stages[-1] if stages else [])).encode()


def _dockerfile_workdir(dockerfile: bytes) -> Optional[str]:
    with tempfile.TemporaryDirectory() as tmp:
        path = Path(tmp) / DOCKERFILE_NAME
        path.write_bytes(dockerfile)
        return parse_dockerfile_workdir(path)


def _dockerfile_env(dockerfile: bytes) -> Dict[str, str]:
    """The stage's ENV. $PATH there means the image's usual one."""
    if not dockerfile:
        return {}
    return dict(DockerfileParser(fileobj=io.BytesIO(dockerfile), parent_env={"PATH": DEFAULT_PATH}).envs)


def _label(text: str) -> str:
    """text as a label value: 63 of [A-Za-z0-9._-], alphanumeric at both ends."""
    return re.sub(r"[^A-Za-z0-9._-]", "-", text)[:63].strip("._-") or "trial"


def _timeout_cap(err: RateLimitException) -> Optional[int]:
    """The plan's cap from a refused timeout_ms, in seconds."""
    problem = getattr(err.__cause__, "problem", None) or {}
    if problem.get("code") != "agent_limit" or not str(problem.get("detail", "")).startswith("timeout_ms"):
        return None
    limit = problem.get("limit")
    return int(limit) // 1000 if limit else None
