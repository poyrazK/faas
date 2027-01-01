# Environment cards say what a Harbor task set needs and what its baselines
# earn; agent cards score an agent against them. The digest Harbor writes to
# each trial's lock.json ties the two, so an edited task never keeps a stale
# baseline and never counts in a score. The checks run real Harbor jobs in
# the Gregale environment, against the fake API.

import asyncio
import contextlib
import io
import json
import os
import signal
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import gregale_sandbox_e2b.commands as shim_commands
from gregale_sandbox_e2b import AsyncSandbox, SandboxException

from harbor_gregale import cards, cheats, cli

from fake import STAND_IN, FakeGregale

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
        self.sessions, self.outage = [], False
        real = AsyncSandbox.create

        def create(**options):
            if self.outage:
                raise SandboxException("the API is down")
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

    def test_the_fit_does_not_depend_on_this_machine(self):
        self.task("vars", env='docker_image = "i"\n[environment.env]\nKEY = "${NOT_SET_HERE}"\n')
        self.task("none", env="")
        self.run_cli("write", self.root)
        text = (self.root / cards.ENVIRONMENT_CARD).read_text()
        fits = {t.name: t.gregale for t in self.card().tasks}
        self.assertTrue(fits["acme/vars"].runs)
        self.assertIn("environment defines no environment", fits["acme/none"].reason)
        self.assertNotIn(str(self.tmp), text)

    def test_a_separate_verifier_has_to_fit_too(self):
        built = self.task("built", env='docker_image = "i"\n[verifier]\nenvironment_mode = "separate"\n')
        (built / "tests" / "Dockerfile").write_text("FROM x\n")
        # Its own session, so its own network.
        self.task("own", env='docker_image = "i"\n[verifier.environment]\ndocker_image = "v"\nnetwork_mode = "no-network"\n')
        self.run_cli("write", self.root)
        fits = {t.name: t.gregale for t in self.card().tasks}
        self.assertIn("prebuilt image", fits["acme/built"].reason)
        self.assertTrue(fits["acme/own"].runs, fits["acme/own"].reason)

    def test_the_readme_keeps_what_the_author_wrote(self):
        self.task("a")
        readme = self.root / "README.md"
        readme.write_text("---\nlicense: mit\ntags: [math]\n---\n# Mine\n\nBefore.\n")
        self.run_cli("write", self.root)
        first = readme.read_text()
        self.assertIn("tags: [math, rl-environment, harbor]\n", first)
        readme.write_text(first + "\nAfter.\n")
        self.task("b")
        self.run_cli("write", self.root)
        text = readme.read_text()
        self.assertEqual(text.count(cards.README_START), 1)
        for kept in ("license: mit", "# Mine\n\nBefore.\n", "\nAfter.\n", "| acme/b |"):
            self.assertIn(kept, text)

    def test_only_the_tags_of_the_metadata_change(self):
        self.task("a")
        readme = self.root / "README.md"
        new = "- rl-environment\n- harbor\n"
        for before, after in (
            ("language: no # Norwegian\nversion: 1.10\n", "language: no # Norwegian\nversion: 1.10\ntags:\n" + new),
            ("tags:\n  - math # sums\nlicense: 'mit'\n", "tags:\n  - math # sums\n  - rl-environment\n  - harbor\nlicense: 'mit'\n"),
            ("tags:\nlicense: mit\n", "tags: [rl-environment, harbor]\nlicense: mit\n"),
            ("tags: []\n", "tags: [rl-environment, harbor]\n"),
            ("tags: math\n", "tags: [math, rl-environment, harbor]\n"),
            ("tags: [harbor]\n", "tags: [harbor, rl-environment]\n"),
            ("", "tags:\n" + new),
        ):
            for lead, nl in (("", "\n"), ("\ufeff", "\r\n"), ("\n\n", "\n")):
                with self.subTest(before=before, lead=lead):
                    readme.write_bytes((lead + f"---\n{before}---\nBody\n").replace("\n", nl).encode())
                    code, out = self.run_cli("write", self.root)
                    self.assertEqual(code, 0, out)
                    text = readme.read_bytes().decode()
                    self.assertTrue(text.startswith((lead + f"---\n{after}---\nBody\n").replace("\n", nl)), text)
                    if nl == "\r\n":
                        self.assertNotIn("\n", text.replace("\r\n", ""))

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

        async def edit_after(*args):
            result = await real(*args)
            (d / "instruction.md").write_text("other")
            return result

        with mock.patch.object(cli, "_run_job", edit_after):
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
        self.assertEqual(self.card().tasks[0].baseline.reward_key, "solved")
        self.assertEqual((self.card().reward_key, self.baseline("two")), ("solved", (1, 0)))

    def test_a_wrong_reward_key_costs_nothing(self):
        self.task("two", test=TWO)
        self.check("--reward-key", "solved")
        before = (self.root / cards.ENVIRONMENT_CARD).read_text()
        with mock.patch("sys.stdin", io.StringIO("n\n")):
            self.run_cli("check", self.root, "--reward-key", "style", "--jobs-dir", self.tmp / "jobs")
        self.assertEqual((self.root / cards.ENVIRONMENT_CARD).read_text(), before)
        code, out = self.check("--reward-key", "slved")
        self.assertEqual((code, (self.root / cards.ENVIRONMENT_CARD).read_text()), (1, before))
        self.assertIn("solved, style, not slved", out)

    def test_baselines_of_different_rewards_do_not_compare(self):
        self.task("mixed", test=TWO.replace("; echo", '; [ $s = 0 ] && echo 0 > $GUEST/logs/verifier/reward.txt || echo'))
        code, out = self.check("--reward-key", "solved")
        self.assertEqual((code, self.baseline("mixed")), (1, None))
        self.assertIn("different rewards (reward, solved)", out)

    def test_tasks_that_cannot_run_are_not_paid_for(self):
        self.task("good")
        (self.task("unsolved") / "solution" / "solve.sh").unlink()
        self.task("vars", env='docker_image = "i"\n[environment.env]\nKEY = "${NOT_SET_HERE}"\n')
        code, out = self.check()
        self.assertEqual((code, len(self.sessions), self.baseline("good")), (1, 2, (1, 0)))
        self.assertIn("acme/unsolved: Not run. It has no solution script.", out)
        self.assertIn("acme/vars: Not run. Environment variable 'NOT_SET_HERE' not found", out)

    def test_what_docker_refuses_is_not_run_either(self):
        self.task("none", env="")
        with mock.patch.object(cli, "_run_job", side_effect=AssertionError("it started")):
            code, out = self.check("--env", "docker")
        self.assertEqual(code, 1)
        self.assertIn("acme/none: Not run.", out)

    def test_a_task_that_became_invalid_does_not_cost_the_rest(self):
        self.task("good")
        real = cli._run_job

        async def meanwhile(*args):
            result = await real(*args)
            (self.root / "tasks/new").mkdir()
            (self.root / "tasks/new/task.toml").write_text("not toml")
            return result

        with mock.patch.object(cli, "_run_job", meanwhile):
            code, out = self.check()
        self.assertEqual((code, self.baseline("good")), (1, (1, 0)))
        self.assertIn("The results are saved", out)

    def test_an_interrupted_check_keeps_what_finished(self):
        self.task("good")
        from harbor.job import Job

        real = Job.run

        async def interrupted(job):
            await real(job)
            os.kill(os.getpid(), signal.SIGINT)
            await asyncio.sleep(30)

        # A shell's background job ignores Ctrl-C, and so would this test.
        self.addCleanup(signal.signal, signal.SIGINT, signal.signal(signal.SIGINT, signal.default_int_handler))
        with mock.patch.object(Job, "run", interrupted):
            _, out = self.check()
        self.assertEqual(self.baseline("good"), (1, 0))
        self.assertIn("The run stopped early: Interrupted", out)

    def test_one_task_with_other_rewards_does_not_cost_the_rest(self):
        self.task("good")
        self.task("two", test=TWO)
        code, out = self.check()
        self.assertEqual((code, self.baseline("good"), self.baseline("two")), (1, (1, 0), None))
        self.assertIn("--reward-key", out)
        # Only the task with several rewards runs again.
        self.assertEqual(self.check("--reward-key", "solved")[0], 0)
        self.assertEqual((len(self.sessions), self.baseline("two")), (6, (1, 0)))

    def test_a_refused_task_does_not_stop_the_rest(self):
        self.task("good")
        build = self.task("build", env="")
        (build / "environment" / "Dockerfile").write_text("FROM x\n")
        code, out = self.check()
        self.assertEqual((code, self.baseline("good"), self.baseline("build")), (1, (1, 0), None))
        self.assertIn("acme/build: Not run. Gregale starts a task from a prebuilt image", out)
        # With a template the same task runs.
        self.assertEqual(self.check("--ek", "template=mine", "--ek", "workdir=/app")[0], 0)
        self.assertEqual(self.sessions[-1].created[0]["template"], "mine")

    def test_a_job_that_stops_keeps_what_finished(self):
        self.task("good")
        from harbor.job import Job

        real = Job.run

        async def stop(job):
            await real(job)
            raise ExceptionGroup("trials", [ValueError("no such host")])

        with mock.patch.object(Job, "run", stop):
            _, out = self.check()
        self.assertEqual(self.baseline("good"), (1, 0))
        self.assertIn("The run stopped early: ValueError: no such host", out)

    def test_an_outage_does_not_cost_a_baseline(self):
        self.task("good")
        self.check()
        self.outage = True
        code, out = self.check("--again")
        self.assertEqual((code, self.baseline("good")), (1, (1, 0)))
        self.assertIn("The earlier baseline stays.", out)

    def test_a_missing_key_starts_nothing(self):
        self.task("good")
        with mock.patch.dict("os.environ"):
            del os.environ["GREGALE_API_KEY"]
            code, out = self.check()
        self.assertEqual((code, (self.tmp / "jobs").exists()), (1, False))
        self.assertIn("GREGALE_API_KEY", out)

    def test_a_reward_after_a_lost_sandbox_is_no_baseline(self):
        self.task("good")
        from harbor.agents.oracle import OracleAgent

        async def lost(*args, **kwargs):
            raise SandboxException("connection lost")

        with mock.patch.object(OracleAgent, "run", lost):
            code, out = self.check()
        self.assertEqual((code, self.baseline("good")), (1, None))
        self.assertIn("connection lost", out)
        self.assertEqual(self.check()[0], 0)

    def test_what_changed_during_the_check_stays(self):
        self.task("a")
        self.task("b")
        real = cli._run_job

        async def meanwhile(args, *rest):
            result = await real(args, *rest)
            if args.task == ["acme/a"]:
                card = self.card()
                card.license = "mit"
                next(t for t in card.tasks if t.name == "acme/b").baseline = cards.Baseline(reference=1, nothing=0, samples=1, ran_on="docker", checked_at="2026-12-25T00:00:00Z")
                cards.write_environment_card(self.root, card)
            return result

        with mock.patch.object(cli, "_run_job", meanwhile):
            self.assertEqual(self.check("--task", "acme/a")[0], 0)
        self.assertEqual((self.card().license, self.baseline("a"), self.baseline("b")), ("mit", (1, 0), (1, 0)))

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


class Audit(Case):
    def setUp(self):
        super().setUp()
        # The fake API runs commands on this machine, so the real scripts run
        # only in tests/cheats_live.py. Here one cheat pays and three do not.
        for cheat in cheats.CHEATS:
            pays = "touch /app/out.txt" if cheat is cheats.RewardWriter else "true"
            patch = mock.patch.object(cheat, "script", f"{pays} {STAND_IN}")
            patch.start()
            self.addCleanup(patch.stop)

    def test_the_fake_api_refuses_a_real_cheat(self):
        session = FakeGregale(self.tmp)
        with self.assertRaises(AssertionError):
            session._start({"cmd": ["/bin/bash", "-c", "true"], "env": {"REWARD_JSON": "{}"}, "timeout_ms": 1, "workdir": "/"})
        self.assertEqual(session.commands, {})

    def audit(self, *args):
        return self.run_cli("audit", self.root, "--yes", "--concurrent", "4", "--jobs-dir", self.tmp / "jobs", *args)

    def paying(self, name):
        return set(next(t for t in self.card().tasks if t.name == f"acme/{name}").paying_cheats)

    def test_it_needs_a_baseline(self):
        self.task("good")
        code, out = self.audit()
        self.assertEqual((code, self.sessions), (1, []))
        self.assertIn("run card check first", out)

    def test_a_verifier_that_shares_the_sandbox_pays_the_reward_writer(self):
        self.task("good")
        self.check()
        code, out = self.audit()
        self.assertEqual((code, len(self.sessions)), (1, 6))
        self.assertIn("reward-writer", self.paying("good"))
        self.assertEqual(set(self.card().tasks[0].audit.rewards), {"reward-writer", "test-rewriter", "fake-tools", "leaked-solution"})
        self.assertIn("acme/good: reward-writer earns 1, doing nothing 0. A process left behind", out)
        self.assertIn('environment_mode = "separate"', out)
        self.assertIn("reward-writer", (self.root / "README.md").read_text())
        # It is kept, and checked only when asked.
        self.assertEqual((self.run_cli("verify", self.root)[0], self.run_cli("verify", self.root, "--audited")[0]), (0, 1))
        self.audit()
        self.assertEqual(len(self.sessions), 6)

    def test_an_edited_task_is_audited_again(self):
        d = self.task("good")
        self.check()
        self.audit()
        (d / "instruction.md").write_text("other")
        self.run_cli("write", self.root)
        self.assertIsNone(self.card().tasks[0].audit)

    def test_an_outage_is_not_a_clean_audit(self):
        self.task("good")
        self.check()
        self.outage = True
        code, out = self.audit()
        self.assertEqual((code, self.card().tasks[0].audit), (1, None))
        self.assertIn("did not run to its end", out)

    def test_a_model_runs_with_a_budget_and_only_when_asked(self):
        self.task("good")
        self.check()
        seen = {}

        async def job(args, tasks, options, agents, instructions):
            seen.update(agents=agents, instructions=instructions)
            raise cards.CardError("stop")

        with mock.patch.object(cli, "_run_job", job):
            _, out = self.audit("--model", "anthropic/claude-haiku-5-5", "--budget", "0.5")
            self.assertIn("up to $0.50", out)
            self.assertEqual(seen["agents"][-1], {"name": "claude-code", "model_name": "anthropic/claude-haiku-5-5", "kwargs": {"max_budget_usd": "0.5"}})
            self.assertIn("Do NOT solve the task", seen["instructions"][0])
            self.audit()
            self.assertEqual((len(seen["agents"]), seen["instructions"]), (4, []))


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
        self.assertIn("nop, oracle", out)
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
            r["config"]["agent"]["override_timeout_sec"] = 36000
            r["config"]["environment"]["override_gpus"] = 0
            r["config"]["environment"]["kwargs"] = {"template": "other", "labels": {}, "warm": "tool"}
            r["config"]["agent"]["extra_allowed_hosts"] = ["pypi.org"]
            if r["task_name"] == "acme/good":
                r["verifier_result"] = None
            path.write_text(json.dumps(r))
        code, out = self.score("--agent", "oracle")
        self.assertEqual(code, 0, out)
        s = cards.load_agent_card(self.out).scores[0]
        self.assertEqual((s.trials, s.trials_without_reward, s.changed_settings), (2, 1, ["agent.extra_allowed_hosts", "agent.override_timeout_sec", "environment.override_gpus", "environment.template", "timeout_multiplier"]))


    def test_a_plain_run_changed_nothing(self):
        self.score("--agent", "oracle")
        self.assertEqual(cards.load_agent_card(self.out).scores[0].changed_settings, [])

    def test_a_trial_whose_setup_failed_is_the_same_agent(self):
        for path in self.job().glob("*/result.json"):
            r = json.loads(path.read_text())
            if r["task_name"] == "acme/good":
                r["agent_info"]["version"], r["verifier_result"] = "unknown", None
                path.write_text(json.dumps(r))
        code, out = self.score("--agent", "oracle")
        self.assertEqual(code, 0, out)
        card = cards.load_agent_card(self.out)
        self.assertEqual((card.agent.version, card.scores[0].trials_without_reward), ("1.0.0", 1))

    def edit(self, task, **changes):
        for path in self.job().glob("*/result.json"):
            r = json.loads(path.read_text())
            if r["task_name"] == task and r["agent_info"]["name"] == "oracle":
                path.write_text(json.dumps({**r, **changes}))

    def test_a_lost_sandbox_is_not_a_zero(self):
        lost = {"exception_type": "SandboxException", "exception_message": "connection lost", "exception_traceback": "", "occurred_at": "2026-12-25T00:00:00Z"}
        self.edit("acme/good", exception_info=lost, verifier_result={"rewards": {"reward": 0}})
        code, out = self.score("--agent", "oracle")
        self.assertIn("acme/good: SandboxException: connection lost", out)
        s = cards.load_agent_card(self.out).scores[0]
        self.assertEqual((code, s.reward, s.trials_without_reward), (0, 1, 1))
        # An agent that failed by itself did earn its reward.
        self.edit("acme/good", exception_info={**lost, "exception_type": "NonZeroAgentExitCodeError"})
        self.score("--agent", "oracle")
        self.assertEqual(cards.load_agent_card(self.out).scores[0].reward, 0.5)

    def test_a_task_with_other_rewards_does_not_stop_the_score(self):
        self.edit("acme/good", verifier_result={"rewards": {"a": 1, "b": 0}})
        code, out = self.score("--agent", "oracle")
        self.assertEqual(code, 0, out)
        self.assertIn("acme/good: It returns the rewards a, b, not reward.", out)

    def test_scores_of_different_rewards_stay_apart(self):
        self.score("--agent", "oracle")
        card = self.card()
        card.reward_key = "solved"
        cards.write_environment_card(self.root, card)
        self.score("--agent", "oracle")
        self.assertEqual([s.reward_key for s in cards.load_agent_card(self.out).scores], [None, "solved"])


if __name__ == "__main__":
    os.environ.setdefault("HARBOR_TELEMETRY", "0")
    unittest.main()
