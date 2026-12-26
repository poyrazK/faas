"""Harbor's agents, installed faster."""

from __future__ import annotations

from typing import Tuple, override

from harbor.agents.installed.claude_code import ClaudeCode as HarborClaudeCode
from harbor.environments.base import BaseEnvironment


class ClaudeCode(HarborClaudeCode):
    """Harbor's Claude Code without Node.js and npm.

    Claude Code's own program needs neither, and in a Debian or Ubuntu image
    their several hundred packages are most of the install. Everything else,
    the version option included, is Harbor's.
    """

    @override
    async def ensure_system_dependencies(self, environment: BaseEnvironment, dependencies: Tuple[str, ...]) -> None:
        await super().ensure_system_dependencies(environment, tuple(d for d in dependencies if d not in ("nodejs", "npm")))
