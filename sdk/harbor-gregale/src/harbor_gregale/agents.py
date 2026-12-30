"""Harbor's agents, installed faster."""

from __future__ import annotations

from typing import Tuple, override

from harbor.agents.installed.claude_code import ClaudeCode as HarborClaudeCode
from harbor.environments.base import BaseEnvironment
from harbor.models.trial.result import AgentInfo


class ClaudeCode(HarborClaudeCode):
    """Harbor's Claude Code without Node.js and npm.

    Claude Code's own program needs neither, and in a Debian or Ubuntu image
    their several hundred packages are most of the install. Everything else,
    the version option included, is Harbor's.
    """

    @override
    def to_agent_info(self) -> AgentInfo:
        """Results and score cards name this agent apart from Harbor's: the two
        have other tools at hand. name() stays Harbor's, which finds the
        trajectory adapter by it."""
        info = super().to_agent_info()
        return info.model_copy(update={"name": f"{info.name}-without-node"})

    @override
    async def ensure_system_dependencies(self, environment: BaseEnvironment, dependencies: Tuple[str, ...]) -> None:
        await super().ensure_system_dependencies(environment, tuple(d for d in dependencies if d not in ("nodejs", "npm")))
