# A sandbox saved once with the agent installed starts later trials. The
# checks run real Harbor trials against the fake API; the agent is a stand-in
# whose "install" is a file in the sandbox's /app.

import contextlib
import io
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import gregale_sandbox_e2b.commands as shim_commands
from gregale_sandbox_e2b import AsyncSandbox, volume as shim_volume
from harbor.agents.installed.base import BaseInstalledAgent

from harbor_gregale import cli

from fake import FakeGregale


class Tool(BaseInstalledAgent):
    """An agent that sees whether it is installed, as claude-code does."""

    broken = False

    @staticmethod
    def name():
        return "tool"

    def get_version_command(self):
        return "cat /app/tool 2>/dev/null"

    async def install(self, environment):
        if await self.is_requested_version_installed(environment):
            return
        if self.broken:
            raise RuntimeError("the registry is down")
        await environment.exec("echo 1.2.3 > /app/tool; echo x >> /app/installs; mkdir -p /logs/agent; echo noise > /logs/agent/install.txt")

    async def run(self, instruction, environment, context):
        await environment.exec("cp /app/installs /app/out.txt")

    def populate_context_post_run(self, context):
        pass


class Stubborn(Tool):
    """One that installs itself every time, as most do."""

    async def install(self, environment):
        await environment.exec("echo 1.2.3 > /app/tool; echo x >> /app/installs")


class Case(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name).resolve()
        self.root = self.tmp / "env"
        self.sessions, self.checkpoints, self.limit = [], {}, 20
        real = AsyncSandbox.create
        opts = {"api_key": "key-1", "api_base": "https://api.gregale.test"}

        def create(**options):
            guest = self.tmp / f"guest-{len(self.sessions)}"
            guest.mkdir()
            fake = FakeGregale(guest, self.checkpoints)
            fake.checkpoint_limit = self.limit
            self.sessions.append(fake)
            return real(**options, **opts, transport=fake)

        account = self.tmp / "account"
        account.mkdir()
        account = FakeGregale(account, self.checkpoints)
        real_api = shim_volume._api
        for patch in (
            mock.patch.object(AsyncSandbox, "create", create),
            mock.patch.object(shim_volume, "_api", lambda **options: real_api(**{**options, **opts, "transport": account})),
            mock.patch.object(shim_commands, "POLL_S", 0.01),
            mock.patch.dict("os.environ", {"GREGALE_API_KEY": "key-1", "HARBOR_TELEMETRY": "0"}),
            mock.patch.object(Tool, "broken", False),
        ):
            patch.start()
            self.addCleanup(patch.stop)

    def task(self, name, env=""):
        d = self.root / name
        for sub in ("environment", "tests"):
            (d / sub).mkdir(parents=True, exist_ok=True)
        (d / "task.toml").write_text(f'[task]\nname = "acme/{name}"\n[environment]\ndocker_image = "ghcr.io/acme/t:1"\nworkdir = "/app"\n{env}\n')
        (d / "instruction.md").write_text("do it")
        (d / "tests" / "test.sh").write_text("#!/bin/bash\ngrep -c x $GUEST/app/out.txt > $GUEST/logs/verifier/reward.txt\n")
        return d

    def cli(self, *args):
        out = io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
            code = cli.main(["warm", *map(str, args)])
        return code, out.getvalue()

    def save(self, *args, agent=Tool):
        return self.cli("save", self.root, "-a", f"{__name__}:{agent.__name__}", "--yes", "--jobs-dir", self.tmp / "jobs", *args)

    def trial(self, task, agent=Tool, options=None, **kwargs):
        """A whole trial. Its reward is how often the agent was installed."""
        import asyncio

        from harbor.models.trial.config import AgentConfig, EnvironmentConfig, TaskConfig, TrialConfig
        from harbor.trial.trial import Trial

        async def run():
            trial = await Trial.create(
                TrialConfig(
                    task=TaskConfig(path=task),
                    trials_dir=self.tmp / "trials",
                    agent=AgentConfig(import_path=f"{__name__}:{agent.__name__}", kwargs=kwargs),
                    environment=EnvironmentConfig(import_path="harbor_gregale:GregaleEnvironment", kwargs=options or {"warm": "tool"}),
                )
            )
            return await trial.run()

        result = asyncio.run(run())
        self.assertIsNone(result.exception_info)
        return result.verifier_result.rewards["reward"]

    def test_tasks_with_the_same_sandbox_share_one_and_start_from_it(self):
        a, b, big = self.task("a"), self.task("b"), self.task("big", "memory_mb = 4096")
        code, out = self.save()
        self.assertEqual(code, 0, out)
        self.assertIn("3 of 3 tasks can start from a saved sandbox.", out)
        self.assertIn("--ek warm=tool\n", out)
        self.assertEqual((len(self.sessions), len(self.checkpoints)), (2, 2))
        self.assertEqual([s.deleted for s in self.sessions], [1, 1])
        for name, kept in self.checkpoints.items():
            self.assertRegex(name, r"^harbor-tool-[0-9a-f]{12}$")
            self.assertEqual(kept["labels"], {"harbor-warm": "tool"})
            self.assertEqual(list((kept["disk"] / "logs").iterdir()), [])
        for task in (a, b, big):
            self.assertEqual(self.trial(task), 1)
            body = self.sessions[-1].created[0]
            self.assertIn(body["checkpoint"], self.checkpoints)
            self.assertEqual(self.sessions[-1].deleted, 1)
            # The install is Harbor's to repeat, and it did not.
            self.assertFalse([e for e in self.sessions[-1].execs if "noise" in " ".join(e["cmd"])])

    def test_saved_ones_are_kept_unless_asked(self):
        self.task("a")
        self.save()
        code, out = self.save()
        self.assertEqual((code, len(self.sessions)), (0, 1), out)
        before = {k: v["disk"] for k, v in self.checkpoints.items()}
        code, out = self.save("--again")
        self.assertEqual((code, len(self.sessions)), (0, 2), out)
        self.assertEqual(before.keys(), self.checkpoints.keys())
        self.assertNotEqual(before, {k: v["disk"] for k, v in self.checkpoints.items()})
        # One that failed is no reason to stop.
        next(iter(self.checkpoints.values()))["state"] = "failed"
        self.assertEqual(self.save()[0], 0)
        self.assertEqual(len(self.sessions), 3)

    def test_a_failed_install_saves_nothing_and_keeps_the_old_one(self):
        self.task("a")
        self.save()
        old = dict(self.checkpoints)
        with mock.patch.object(Tool, "broken", True):
            code, out = self.save("--again")
        self.assertEqual((code, self.checkpoints), (1, old))
        self.assertIn("the registry is down", out)
        self.assertEqual([s.deleted for s in self.sessions], [1, 1])

    def test_an_edited_task_starts_cold(self):
        task = self.task("a")
        self.save()
        self.task("a", "memory_mb = 4096")
        with self.assertLogs("harbor", "WARNING") as logs:
            self.assertEqual(self.trial(task), 1)
        self.assertIn("harbor-gregale warm save", "".join(logs.output))
        self.assertEqual([bool(s.created and s.created[0].get("checkpoint")) for s in self.sessions], [False, True, False])

    def test_an_agent_that_always_installs_needs_skip_install(self):
        task = self.task("a")
        code, out = self.save(agent=Stubborn)
        self.assertEqual(code, 0)
        self.assertIn("--ek warm=stubborn --ak skip_install=true", out)
        self.assertEqual(self.trial(task, Stubborn, {"warm": "stubborn"}), 2)
        self.assertEqual(self.trial(task, Stubborn, {"warm": "stubborn"}, skip_install=True), 1)

    def test_a_restricted_network_is_never_replaced_by_the_saved_one(self):
        self.task("open")
        closed = self.task("closed", 'network_mode = "no-network"')
        code, out = self.save()
        self.assertEqual((code, len(self.checkpoints)), (1, 1))
        self.assertIn("acme/closed: Its network is restricted", out)
        self.trial(closed)
        self.assertEqual(self.sessions[-1].created[0]["network"], {"mode": "none"})

    def test_a_separate_verifier_does_not_get_the_agent(self):
        task = self.task("a")
        path = task / "task.toml"
        path.write_text('artifacts = ["/app/out.txt"]\n' + path.read_text() + '[verifier]\nenvironment_mode = "separate"\n')
        self.save()
        self.trial(task)
        self.assertEqual([bool(s.created[0].get("checkpoint")) for s in self.sessions], [False, True, False])

    def test_the_plans_limit_stops_the_rest(self):
        self.limit = 1
        for i in range(3):
            self.task(f"t{i}", f"memory_mb = {1024 * (i + 1)}")
        code, out = self.save("--concurrent", 1)
        self.assertEqual((code, len(self.sessions), len(self.checkpoints)), (1, 2, 1), out)
        self.assertIn("SandboxCheckpointsMax is 1", out)
        self.assertIn("1 of 3 tasks can start", out)

    def test_nothing_is_spent_without_a_yes(self):
        self.task("a")
        code, out = self.cli("save", self.root, "-a", f"{__name__}:Tool")
        self.assertEqual((code, self.sessions), (1, []), out)

    def test_list_and_delete_leave_other_checkpoints_alone(self):
        self.task("a")
        self.save()
        self.save("--name", "Tool 2.0")
        self.checkpoints["mine"] = {"id": "mine", "name": "mine", "state": "ready"}
        code, out = self.cli("list")
        self.assertEqual((code, out.count("\n")), (0, 2), out)
        self.assertEqual(self.cli("delete", "tool")[0], 0)
        self.assertEqual({v.get("labels", {}).get("harbor-warm") for v in self.checkpoints.values()}, {"tool-2-0", None})
        self.assertEqual(self.cli("delete", "tool")[0], 1)

    def test_names(self):
        self.task("a")
        for bad in ("---", "x" * 44):
            self.assertIn("1 to 43", self.save(f"--name={bad}")[1])
        self.assertIn("--name", self.save("--ek", "warm=x")[1])
        self.assertEqual(self.sessions, [])


if __name__ == "__main__":
    unittest.main()
