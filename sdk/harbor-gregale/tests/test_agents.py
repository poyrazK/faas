# The faster Claude Code agent, against an environment that records commands.

import tempfile
import types
import unittest
from pathlib import Path

from harbor.agents.factory import AgentFactory
from harbor.models.trial.config import AgentConfig

from harbor_gregale.agents import ClaudeCode


class Recorder:
    """A Debian environment without the agent or any of its packages."""

    def __init__(self):
        self.commands = []

    async def exec(self, command, **_):
        self.commands.append(command)
        if command.startswith("for manager in"):
            return types.SimpleNamespace(return_code=0, stdout="apt-get", stderr="")
        looking = command.startswith("command -v") or command.endswith("; claude --version")
        return types.SimpleNamespace(return_code=1 if looking else 0, stdout="", stderr="")


class ClaudeCodeTests(unittest.IsolatedAsyncioTestCase):
    async def installed(self, cls_config):
        with tempfile.TemporaryDirectory() as tmp:
            agent = AgentFactory.create_agent_from_config(cls_config, logs_dir=Path(tmp))
            environment = Recorder()
            await agent.install(environment)
            return agent, environment.commands

    async def test_node_is_not_installed(self):
        ours, commands = await self.installed(AgentConfig(import_path="harbor_gregale.agents:ClaudeCode", model_name="anthropic/claude-haiku-5-5"))
        _, harbors = await self.installed(AgentConfig(name="claude-code", model_name="anthropic/claude-haiku-5-5"))
        self.assertIsInstance(ours, ClaudeCode)
        apt = [c for c in commands if "apt-get install" in c]
        self.assertEqual(len(apt), 1, commands)
        self.assertIn("curl", apt[0])
        self.assertIn("procps", apt[0])
        self.assertNotIn("node", apt[0])
        self.assertNotIn("npm", apt[0])
        # Harbor still installs them itself; once it stops, this class can go.
        self.assertTrue(any("apt-get install" in c and "npm" in c for c in harbors), harbors)
        self.assertTrue(any("bootstrap.sh" in c for c in commands))

    async def test_results_name_it_apart_from_harbors(self):
        ours, _ = await self.installed(AgentConfig(import_path="harbor_gregale.agents:ClaudeCode", model_name="anthropic/claude-haiku-5-5"))
        harbors, _ = await self.installed(AgentConfig(name="claude-code", model_name="anthropic/claude-haiku-5-5"))
        self.assertEqual((ours.to_agent_info().name, harbors.to_agent_info().name), ("claude-code-without-node", "claude-code"))
        self.assertEqual(ours.to_agent_info().model_info, harbors.to_agent_info().model_info)
        self.assertEqual(ours.name(), "claude-code")

    async def test_a_pinned_version_is_kept(self):
        _, commands = await self.installed(AgentConfig(import_path="harbor_gregale.agents:ClaudeCode", model_name="anthropic/claude-haiku-5-5", kwargs={"version": "2.1.0"}))
        self.assertTrue(any("bash -s -- 2.1.0" in c for c in commands), commands)


if __name__ == "__main__":
    unittest.main()
