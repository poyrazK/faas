"""Sandboxes saved with an agent already installed, for later trials to start from.

A trial that installs an agent and stops there leaves the sandbox every trial
of that task needs. This saves it as a Gregale checkpoint. `--ek warm=NAME`
starts from it. Some of Harbor's agents then see that they are installed; the
others need Harbor's --ak skip_install=true.
"""

from __future__ import annotations

import asyncio
import contextlib
import tempfile
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, AsyncIterator, Dict, List, Optional, Tuple, override

from gregale_sandbox_e2b import AsyncSandbox, CheckpointInfo, NotFoundException, RateLimitException, SandboxException

from harbor.agents.installed.base import BaseInstalledAgent
from harbor.models.trial.config import AgentConfig, EnvironmentConfig, TaskConfig, TrialConfig
from harbor.trial.trial import Trial

from .environment import FILE_REQUEST_TIMEOUT_S, WARM_LABEL, GregaleEnvironment


class InstalledEnvironment(GregaleEnvironment):
    """A session that outlives its trial, so that it can be saved once the
    trial is known to have worked. `close` ends it."""

    @override
    async def stop(self, delete: bool) -> None:
        pass

    async def close(self) -> None:
        await super().stop(delete=True)

    async def save(self, checkpoint: str, name: str) -> None:
        # The install's logs would turn up in every trial.
        await self._must("find /logs -mindepth 1 -delete", "clear the install's logs")
        await self._session().create_checkpoint(checkpoint, {WARM_LABEL: name})


@dataclass
class Saved:
    """What a run of `save` did, by checkpoint or by task."""

    #: Seconds each install took.
    installs: Dict[str, float] = field(default_factory=dict)
    problems: Dict[str, str] = field(default_factory=dict)


def agent_config(agent: str, options: Dict[str, Any]) -> AgentConfig:
    return AgentConfig(**{"import_path" if ":" in agent else "name": agent}, kwargs=options)


def _trial(task: Path, agent: AgentConfig, options: Dict[str, Any], folder: Path, name: str) -> TrialConfig:
    return TrialConfig(
        task=TaskConfig(path=task),
        trial_name=name,
        trials_dir=folder,
        agent=agent,
        environment=EnvironmentConfig(import_path=f"{__name__}:{InstalledEnvironment.__name__}", kwargs=options),
        install_only=True,
    )


async def checkpoint_of(task: Path, agent: AgentConfig, options: Dict[str, Any]) -> Tuple[str, bool]:
    """The checkpoint a trial of the task looks for, and whether the agent
    installs itself again there. ValueError when it has none."""
    with tempfile.TemporaryDirectory() as tmp:
        trial = await Trial.create(_trial(task, agent, options, Path(tmp), "dry"))
        trial._close_logger_handler()
        name = trial.agent_environment.warm_checkpoint
        reinstalls = isinstance(trial.agent, BaseInstalledAgent) and "is_requested_version_installed" not in type(trial.agent).install.__code__.co_names
    if name is None:
        raise ValueError("Its network is restricted. A saved sandbox keeps the network it was saved with, so its trials start cold.")
    return name, reinstalls


async def state_of(checkpoint: str) -> Optional[str]:
    """saving, ready, failed, or None when there is no such checkpoint."""
    try:
        return (await AsyncSandbox.get_checkpoint(checkpoint)).state
    except NotFoundException:
        return None


async def save(tasks: Dict[str, Path], agent: AgentConfig, options: Dict[str, Any], folder: Path, concurrent: int) -> Saved:
    """Install the agent once per checkpoint, on the task given for it, and save the sandbox."""
    done, slots = Saved(), asyncio.Semaphore(concurrent)
    full: List[str] = []

    async def one(checkpoint: str, task: Path) -> None:
        async with slots:
            if full:
                done.problems[checkpoint] = full[0]
                return
            try:
                async with _installed(task, agent, options, folder, checkpoint) as (environment, seconds):
                    # The old one goes only now that there is one to replace it.
                    await AsyncSandbox.delete_checkpoint(checkpoint)
                    await environment.save(checkpoint, options["warm"])
                    done.installs[checkpoint] = seconds
            except RateLimitException as err:
                # The plan's limit. The other installs would be paid for nothing.
                full.append(str(err))
                done.problems[checkpoint] = str(err)
            except (SandboxException, RuntimeError, ValueError, OSError) as err:
                done.problems[checkpoint] = str(err) or type(err).__name__

    await asyncio.gather(*(one(checkpoint, task) for checkpoint, task in tasks.items()))
    return done


@contextlib.asynccontextmanager
async def _installed(task: Path, agent: AgentConfig, options: Dict[str, Any], folder: Path, name: str) -> AsyncIterator[Any]:
    """The task's sandbox after a trial that only installed the agent, and the install's seconds."""
    # Without `warm`: the install has to happen, not start from its own result.
    cold = {k: v for k, v in options.items() if k != "warm"}
    trial = await Trial.create(_trial(task, agent, cold, folder, name))
    try:
        result = await trial.run()
        if result.exception_info:
            raise RuntimeError(result.exception_info.exception_message or result.exception_info.exception_type)
        setup = result.agent_setup
        yield trial.agent_environment, (setup.finished_at - setup.started_at).total_seconds()
    finally:
        await asyncio.shield(trial.agent_environment.close())


async def saved(name: Optional[str] = None) -> List[CheckpointInfo]:
    found = [c for c in await AsyncSandbox.list_checkpoints(request_timeout=FILE_REQUEST_TIMEOUT_S) if WARM_LABEL in (c.labels or {})]
    return [c for c in found if name is None or c.labels[WARM_LABEL] == name]
