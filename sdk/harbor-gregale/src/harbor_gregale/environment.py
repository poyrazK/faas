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
import hashlib
import json
import math
import os
import re
import shlex
import uuid
from pathlib import Path
from typing import Any, Dict, List, Optional, override

from gregale_sandbox_e2b import (
    AsyncSandbox,
    CommandExitException,
    NotFoundException,
    RateLimitException,
    SandboxException,
)
from pydantic import Field, field_validator, model_validator

from harbor.environments.base import BaseEnvironment, ExecResult
from harbor.environments.capabilities import EnvironmentCapabilities, EnvironmentResourceCapabilities
from harbor.environments.definition import COMPOSE_FILE_NAME, DOCKERFILE_NAME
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

from . import dockerfile, templates

WORKSPACE = "/workspace"
RAM_STEP_MB = 512
#: The longest any plan lets a command run (SandboxExecTimeoutMaxSec).
MAX_COMMAND_S = 3600
#: The exit code timeout(1) gives a command it stopped.
TIMED_OUT = 124
TRANSFER_TIMEOUT_S = 300
FILE_REQUEST_TIMEOUT_S = 300
POLL_REQUEST_TIMEOUT_S = 60
#: The label of a checkpoint that harbor_gregale.warm saved: its NAME.
WARM_LABEL = "harbor-warm"
#: What a checkpoint's 63 characters leave for NAME.
WARM_NAME_MAX = 43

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
    build: bool = Field(default=False, description="Build a template for a task that has only a Dockerfile, once, with the gregale CLI.")
    workdir: Optional[str] = Field(default=None, description="Working directory when the task sets none and has no Dockerfile that does.")
    vcpu: Optional[int] = Field(default=None, ge=1, description="vCPUs per session; the plan's default when unset.")
    lifetime_sec: Optional[int] = Field(default=None, ge=1, description="Longest a session may live; the plan's maximum when unset.")
    ready_timeout_sec: float = Field(default=900, gt=0, description="Longest wait for a session to start, its first image pull included.")
    allow_subdomains: bool = Field(default=False, description="Run tasks whose network allowlist names hosts, opening each host with all its subdomains.")
    labels: Dict[str, str] = Field(default_factory=dict, description="Labels to put on every session.")
    warm: Optional[str] = Field(default=None, description="Start from the sandboxes that `harbor-gregale warm save` saved under this name, the agent installed.")

    @field_validator("warm")
    @classmethod
    def _warm_name(cls, value: Optional[str]) -> Optional[str]:
        return None if value is None else warm_name(value)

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
        # A session does not apply the image's own ENV and WORKDIR to its
        # commands, so they come from the Dockerfile when the task has one.
        path = self.environment_dir / DOCKERFILE_NAME
        image = dockerfile.read(path.read_text(errors="replace")) if path.exists() else dockerfile.ImageConfig()
        workdir = self.task_env_config.workdir or image.workdir or self.options.workdir
        if not workdir and image.workdir_problem:
            # Another directory would fail every trial without saying why.
            raise ValueError(f"The image's working directory cannot be read from its Dockerfile ({image.workdir_problem}). Set [environment].workdir in task.toml, or pass --ek workdir=PATH.")
        for problem in image.problems:
            self.logger.warning("The image's environment, from its Dockerfile: %s. Set it in [environment.env] if a command needs it", problem)
        self._workdir = workdir or "/"
        self._image_env = image.env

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
            if self.options.build:
                return
            raise ValueError(
                "Gregale starts a task from a prebuilt image, and this task has only a Dockerfile. Pass --ek build=true to build it once, or run\n"
                f"  gregale sandbox template publish {shlex.quote(str(self.environment_dir))}\n"
                "and pass the template's name with --ek template=NAME, or set [environment].docker_image."
            )
        raise FileNotFoundError(f"{self.environment_dir} defines no environment: set [environment].docker_image in task.toml.")

    # -- lifecycle ---------------------------------------------------------

    @override
    async def start(self, force_build: bool) -> None:
        session: Dict[str, Any] = {
            "lifetime": self.options.lifetime_sec,
            "metadata": {"harbor-session": _label(self.session_id), **self.options.labels},
            "ready_timeout": self.options.ready_timeout_sec,
            "request_timeout": POLL_REQUEST_TIMEOUT_S,
        }
        source = self._source()
        if self._builds:
            await templates.ensure(self.environment_dir, self.logger)
        if force_build and "image" in source and (self.environment_dir / DOCKERFILE_NAME).exists():
            self.logger.warning("Gregale does not build during a trial; using the prebuilt image %s", source["image"])
        self._sandbox = await self._start_warm(session)
        if self._sandbox is None:
            self._sandbox = await AsyncSandbox.create(**source, **self._network(), ram_mb=self._ram_mb(), vcpu=self.options.vcpu, **session)
        self.logger.debug("Gregale session %s runs %s", self._sandbox.sandbox_id, next(iter(source.values())))
        try:
            await self._must(f"mkdir -p {shlex.quote(self._workdir)}", "create the working directory")
            await self.ensure_dirs(self._mount_targets(writable_only=True))
            await self._upload_environment_dir_after_start()
        except BaseException:
            await asyncio.shield(self.stop(delete=True))
            raise

    def _source(self) -> Dict[str, Any]:
        if self.options.template:
            return {"template": self.options.template.replace("{name}", self.environment_name)}
        if self._builds:
            return {"template": templates.template_name(self.environment_dir)}
        return {"image": self.task_env_config.docker_image}

    @property
    def _builds(self) -> bool:
        return self.options.build and not self.options.template and not self.task_env_config.docker_image

    def _ram_mb(self) -> Optional[int]:
        ram_mb = self._resource_limit_value("memory", auto_mode=ResourceMode.LIMIT)
        return max(math.ceil(ram_mb / RAM_STEP_MB), 1) * RAM_STEP_MB if ram_mb else None

    @property
    def warm_checkpoint(self) -> Optional[str]:
        """The checkpoint that --ek warm=NAME starts from. Tasks share one when
        nothing that shapes their sandbox differs. None without NAME, and where
        a saved sandbox does not fit: a checkpoint's network cannot be changed,
        and a separate verifier has no use for the agent."""
        if not self.options.warm or self.network_policy.network_mode != NetworkMode.PUBLIC or not self.session_id.endswith("__env"):
            return None
        shape = [self._source(), self._ram_mb(), self.options.vcpu, self._workdir, self.environment_id, self.task_env_config.model_dump(mode="json")]
        digest = hashlib.sha256(json.dumps(shape, sort_keys=True).encode()).hexdigest()
        return f"harbor-{self.options.warm}-{digest[:12]}"

    async def _start_warm(self, session: Dict[str, Any]) -> Optional[AsyncSandbox]:
        name = self.warm_checkpoint
        if name is None:
            return None
        try:
            # It takes the checkpoint's image, memory, vCPUs and network.
            return await AsyncSandbox.create(checkpoint=name, **session)
        except NotFoundException:
            why = "there is none for this task as it is now"
        except SandboxException as err:
            if getattr(err.__cause__, "code", "") != "sandbox_checkpoint_not_ready":
                raise
            why = "it is not ready"
        self.logger.warning("Starting without the saved sandbox %s: %s. Save it with: harbor-gregale warm save", name, why)
        return None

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


def _label(text: str) -> str:
    """text as a label value: 63 of [A-Za-z0-9._-], alphanumeric at both ends."""
    return re.sub(r"[^A-Za-z0-9._-]", "-", text)[:63].strip("._-") or "trial"


def warm_name(text: str) -> str:
    """text as part of a checkpoint's name: lowercase letters, digits and inner hyphens."""
    name = re.sub(r"[^a-z0-9]+", "-", text.lower()).strip("-")
    if not 0 < len(name) <= WARM_NAME_MAX:
        raise ValueError(f"warm takes a name of 1 to {WARM_NAME_MAX} letters, digits and hyphens")
    return name


def _timeout_cap(err: RateLimitException) -> Optional[int]:
    """The plan's cap from a refused timeout_ms, in seconds."""
    problem = getattr(err.__cause__, "problem", None) or {}
    if problem.get("code") != "agent_limit" or not str(problem.get("detail", "")).startswith("timeout_ms"):
        return None
    limit = problem.get("limit")
    return int(limit) // 1000 if limit else None
