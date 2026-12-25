# Environment cards say what a Harbor task set needs and what its baselines
# earn; agent cards score an agent against them. The digest Harbor writes to
# each trial's lock.json ties the two, so an edited task never keeps a stale
# baseline and never counts in a score. The checks run real Harbor jobs in
# the Gregale environment, against the fake API.

import contextlib
import io
import json
import os
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import gregale_sandbox_e2b.commands as shim_commands
from gregale_sandbox_e2b import AsyncSandbox

from harbor_gregale import cards, cli

from fake import FakeGregale

GOOD = "[ -f $GUEST/app/out.txt ] && echo 1 > $GUEST/logs/verifier/reward.txt || echo 0 > $GUEST/logs/verifier/reward.txt"
ALWAYS = "echo 1 > $GUEST/logs/verifier/reward.txt"
TWO = """[ -f $GUEST/app/out.txt ] && s=1 || s=0; echo "{\\"style\\": 0.5, \\"solved\\": $s}" > $GUEST/logs/verifier/reward.json"""


class Case(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name).resolve()
        self.root = self.tmp / "env"
        self.root.mkdir()
        self.sessions = []
        real = AsyncSandbox.create

        def create(**options):
            guest = self.tmp / f"guest-{len(self.sessions)}"
            guest.mkdir()
            self.sessions.append(FakeGregale(guest))
            return real(**options, api_key="key-1", api_base="https://api.gregale.test", transport=self.sessions[-1])

        for patch in (
            mock.patch.object(AsyncSandbox, "create", create),
            mock.patch.object(shim_commands, "POLL_S", 0.01),
            mock.patch.dict("os.environ", {"GREGALE_API_KEY": "key-1", "HARBOR_TELEMETRY": "0"}),
        ):
            patch.start()
            self.addCleanup(patch.stop)

    def task(self, name, test=GOOD, env='docker_image = "ghcr.io/acme/t:1"\nworkdir = "/app"\n', head="", root=None):
        d = root or self.root / "tasks" / name
        for sub in ("environment", "tests", "solution"):
            (d / sub).mkdir(parents=True, exist_ok=True)
        (d / "task.toml").write_text(f'{head}[task]\nname = "acme/{name}"\n[environment]\n{env}\n')
        (d / "instruction.md").write_text("SECRET-CANARY make /app/out.txt")
        (d / "solution" / "solve.sh").write_text("#!/bin/bash\necho hi > $GUEST/app/out.txt\n")
        (d / "tests" / "test.sh").write_text(f"#!/bin/bash\n{test}\n")
        return d

    def run_cli(self, *args):
        out = io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(out):
            code = cli.main(["card", *map(str, args)])
        return code, out.getvalue()

    def check(self, *args):
        return self.run_cli("check", self.root, "--yes", "--jobs-dir", self.tmp / "jobs", *args)

    def card(self):
        return cards.load_environment_card(self.root)

    def baseline(self, name):
        b = next(t for t in self.card().tasks if t.name == f"acme/{name}").baseline
        return b and (b.reference, b.nothing)

    def job(self):
        return max((self.tmp / "jobs").iterdir(), key=lambda p: p.name)


class Write(Case):
    def test_it_describes_the_tasks_without_their_instructions(self):
        self.task("a", env='docker_image = "i"\nmemory_mb = 2048\nnetwork_mode = "no-network"\n[[environment.mcp_servers]]\nname = "db"\nurl = "https://private.example/mcp"\n')
        code, _ = self.run_cli("write", self.root, "--name", "Acme", "--license", "mit")
        self.assertEqual(code, 0)
        text = (self.root / cards.ENVIRONMENT_CARD).read_text()
        self.assertNotIn("CANARY", text)
        self.assertNotIn("private.example", text)
        card = self.card()
        self.assertEqual((card.name, card.license), ("Acme", "mit"))
        t = card.tasks[0]
        self.assertEqual((t.name, t.network, t.memory_mb, t.mcp_servers, t.gregale.runs), ("acme/a", "no-network", 2048, ["db"], True))
        # Writing again keeps the author's fields and changes nothing.
        self.run_cli("write", self.root)
        self.assertEqual((self.root / cards.ENVIRONMENT_CARD).read_text(), text)

    def test_what_gregale_refuses_comes_with_the_reason(self):
        self.task("compose")
        (self.root / "tasks/compose/environment/docker-compose.yaml").write_text("services: {}\n")
        build = self.task("build", env="")
        (build / "environment" / "Dockerfile").write_text("FROM x\n")
        self.task("hosts", env='docker_image = "i"\nnetwork_mode = "allowlist"\nallowed_hosts = ["pypi.org"]\n')
        self.task("gpu", env='docker_image = "i"\ngpus = 1\n')
        self.task("phases", env='docker_image = "i"\n[verifier]\nnetwork_mode = "no-network"\n')
        self.run_cli("write", self.root)
        fits = {t.name.split("/")[1]: t.gregale for t in self.card().tasks}
        self.assertEqual({n: f.runs for n, f in fits.items()}, dict.fromkeys(fits, False))
        self.assertIn("Docker Compose", fits["compose"].reason)
        self.assertIn("prebuilt image", fits["build"].reason)
        self.assertIn("network", fits["phases"].reason)

    def test_the_readme_keeps_what_the_author_wrote(self):
        self.task("a")
        readme = self.root / "README.md"
        readme.write_text("---\nlicense: mit\ntags: [math]\n---\n# Mine\n\nBefore.\n")
        self.run_cli("write", self.root)
        first = readme.read_text()
        self.assertIn("- math\n- rl-environment\n- harbor\n", first)
        readme.write_text(first + "\nAfter.\n")
        self.task("b")
        self.run_cli("write", self.root)
        text = readme.read_text()
        self.assertEqual(text.count(cards.README_START), 1)
        for kept in ("license: mit", "# Mine\n\nBefore.\n", "\nAfter.\n", "| acme/b |"):
            self.assertIn(kept, text)

    def test_a_damaged_readme_is_not_touched(self):
        self.task("a")
        readme = self.root / "README.md"
        for text in (f"x\n{cards.README_START}\nmine\n", "---\nlicense: mit\n# never closed\n", "---\na: [\n---\n"):
            readme.write_text(text)
            code, out = self.run_cli("write", self.root)
            self.assertEqual((code, readme.read_text()), (1, text), out)

    def test_a_newer_card_is_refused_not_rewritten(self):
        self.task("a")
        self.run_cli("write", self.root)
        path = self.root / cards.ENVIRONMENT_CARD
        path.write_text(json.dumps({**json.loads(path.read_text()), "later": 1}))
        before = path.read_text()
        self.assertEqual(self.run_cli("write", self.root)[0], 1)
        self.assertEqual(path.read_text(), before)

    def test_an_invalid_task_is_named(self):
        self.task("a")
        (self.task("b") / "instruction.md").unlink()
        code, out = self.run_cli("write", self.root)
        self.assertEqual(code, 1)
        self.assertIn("b: ", out)
        self.assertFalse((self.root / cards.ENVIRONMENT_CARD).exists())


class Check(Case):
    def test_both_baselines_run_on_gregale_and_land_on_the_card(self):
        self.task("good")
        self.task("always", test=ALWAYS)
        code, out = self.check()
        self.assertEqual(code, 1, out)
        self.assertEqual((self.baseline("good"), self.baseline("always")), ((1, 0), (1, 1)))
        self.assertIn("acme/always: The solution earns 1 and doing nothing earns 1", out)
        self.assertEqual([(s.created[0]["image"], s.deleted) for s in self.sessions], [("ghcr.io/acme/t:1", 1)] * 4)
        self.assertEqual(self.card().tasks[0].baseline.ran_on, "gregale")
        # Only what has no baseline runs next time.
        self.task("later")
        self.check()
        self.assertEqual(len(self.sessions), 6)

    def test_an_edited_task_loses_its_baseline(self):
        d = self.task("good")
        self.assertEqual(self.check()[0], 0)
        self.assertEqual(self.run_cli("verify", self.root)[0], 0)
        (d / "tests" / "test.sh").write_text("#!/bin/bash\n" + ALWAYS)
        code, out = self.run_cli("verify", self.root)
        self.assertEqual(code, 1)
        self.assertIn("changed tasks: acme/good", out)
        self.run_cli("write", self.root)
        self.assertIsNone(self.baseline("good"))

    def test_a_task_edited_during_the_check_is_reported(self):
        d = self.task("good")
        real = cli._run_job

        async def edit_first(*args):
            (d / "instruction.md").write_text("other")
            return await real(*args)

        with mock.patch.object(cli, "_run_job", edit_first):
            code, out = self.check()
        self.assertEqual(code, 1)
        self.assertIn("Did it change during the check?", out)

    def test_a_verifier_without_a_reward_is_no_baseline(self):
        self.task("mute", test="true")
        code, out = self.check()
        self.assertEqual((code, self.baseline("mute")), (1, None))
        self.assertIn("The solution got a reward in 0 of 1 trials", out)

    def test_a_solution_that_crashes_says_so(self):
        d = self.task("bad")
        (d / "solution" / "solve.sh").write_text("#!/bin/bash\nexit 3\n")
        code, out = self.check()
        self.assertEqual((code, self.baseline("bad")), (1, (0, 0)))
        self.assertIn("Oracle solution exited with code 3", out)

    def test_several_rewards_need_a_key(self):
        self.task("two", test=TWO)
        code, out = self.check()
        self.assertEqual(code, 1)
        self.assertIn("--reward-key", out)
        self.assertEqual(self.check("--reward-key", "solved")[0], 0)
        self.assertEqual((self.card().reward_key, self.baseline("two")), ("solved", (1, 0)))

    def test_a_single_task_repository(self):
        self.task("solo", root=self.root)
        self.assertEqual(self.check()[0], 0)
        self.assertEqual(self.run_cli("verify", self.root)[0], 0)
        self.assertNotIn(cards.README_START, (self.root / "README.md").read_text())

    def test_nothing_is_spent_without_a_yes(self):
        self.task("good")
        with mock.patch("sys.stdin", io.StringIO("y\n")):
            code, _ = self.run_cli("check", self.root, "--jobs-dir", self.tmp / "jobs")
        self.assertEqual((code, self.sessions), (1, []))


class Score(Case):
    def setUp(self):
        super().setUp()
        self.task("good")
        self.task("other")
        self.check()
        self.out = self.tmp / "agent.json"

    def score(self, *args):
        return self.run_cli("score", self.root, self.job(), "-o", self.out, *args)

    def test_a_score_names_the_agent_the_environment_and_the_baselines(self):
        self.assertEqual(self.score("--agent", "nop")[0], 0)
        self.assertEqual(self.score("--agent", "nop")[0], 0)
        card = cards.load_agent_card(self.out)
        self.assertEqual((card.agent.name, len(card.scores)), ("nop", 1))
        s = card.scores[0]
        self.assertEqual(s.environment.digest, self.card().digest)
        self.assertEqual((s.reward, s.reference, s.nothing, s.tasks_scored, s.tasks_total), (0, 1, 0, 2, 2))

    def test_one_card_is_one_agent(self):
        code, out = self.score()
        self.assertEqual(code, 1)
        self.assertIn("nop 1.0.0, oracle 1.0.0", out)
        self.score("--agent", "nop")
        before = self.out.read_text()
        self.assertEqual(self.score("--agent", "oracle")[0], 1)
        self.assertEqual(self.out.read_text(), before)

    def test_trials_of_an_older_task_version_do_not_count(self):
        (self.root / "tasks/good/instruction.md").write_text("changed")
        self.run_cli("write", self.root)
        code, out = self.score("--agent", "oracle")
        self.assertEqual(code, 0)
        self.assertIn("Left out: 1 trial ", out)
        s = cards.load_agent_card(self.out).scores[0]
        self.assertEqual((s.tasks_scored, s.tasks_total, list(s.task_rewards)), (1, 2, ["acme/other"]))

    def test_failed_trials_and_changed_settings_are_said(self):
        for path in self.job().glob("*/result.json"):
            r = json.loads(path.read_text())
            r["config"]["timeout_multiplier"] = 3
            if r["task_name"] == "acme/good":
                r["verifier_result"] = None
            path.write_text(json.dumps(r))
        code, out = self.score("--agent", "oracle")
        self.assertEqual(code, 0, out)
        s = cards.load_agent_card(self.out).scores[0]
        self.assertEqual((s.trials, s.trials_without_reward, s.changed_settings), (2, 1, ["timeout_multiplier"]))


if __name__ == "__main__":
    os.environ.setdefault("HARBOR_TELEMETRY", "0")
    unittest.main()
