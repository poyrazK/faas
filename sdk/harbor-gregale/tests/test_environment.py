# adr: 20261027090013 §12 — a Harbor trial runs in a Gregale session: the
# session boots the task's image under the task's network policy and memory,
# commands keep Harbor's users, environment, timeouts and cancellation, files
# keep their modes, and the session is closed when the trial ends or fails.

import asyncio
import contextlib
import http.client
import logging
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import gregale_sandbox_e2b.commands as shim_commands
from gregale_sandbox_e2b import AsyncSandbox, RateLimitException
from harbor.environments.factory import EnvironmentFactory
from harbor.models.task.config import EnvironmentConfig, NetworkMode, NetworkPolicy
from harbor.models.trial.paths import TrialPaths

import harbor_gregale.environment as module
from harbor_gregale import GregaleEnvironment, dockerfile

from fake import FakeGregale

IMAGE = "ghcr.io/acme/task:1"


class Trials(unittest.IsolatedAsyncioTestCase):
    """A task and a fake Gregale to run it on."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name).resolve()
        (self.tmp / "guest").mkdir()
        self.task = self.tmp / "environment"
        self.task.mkdir()
        self.fake = FakeGregale(self.tmp / "guest")
        real = AsyncSandbox.create
        for patch in (
            mock.patch.object(AsyncSandbox, "create", lambda **o: real(**o, api_key="key-1", api_base="https://api.gregale.test", transport=self.fake)),
            mock.patch.object(shim_commands, "POLL_S", 0.01),
            mock.patch.object(shim_commands, "RETRY_S", 0),
            mock.patch.dict("os.environ", {"GREGALE_API_KEY": "key-1"}),
        ):
            patch.start()
            self.addCleanup(patch.stop)
        logging.getLogger("harbor").setLevel(logging.CRITICAL)

    def env(self, config=None, policy=None, **kwargs):
        return GregaleEnvironment(
            environment_dir=self.task,
            environment_name="hello-world",
            session_id="hello-world__bZZeEkw__env",
            trial_paths=TrialPaths(trial_dir=self.tmp / "trial"),
            task_env_config=EnvironmentConfig(**{"docker_image": IMAGE, "workdir": "/app", **(config or {})}),
            network_policy=policy,
            **kwargs,
        )

    @contextlib.asynccontextmanager
    async def started(self, *args, **kwargs):
        env = self.env(*args, **kwargs)
        await env.start(force_build=False)
        try:
            yield env
        finally:
            await env.stop(delete=True)


class Case(Trials):
    async def test_a_session_boots_the_task_image_and_is_closed(self):
        (self.task / "data.txt").write_text("seed")
        mounts = [{"type": "bind", "source": str(self.tmp), "target": "/logs/agent"}]
        async with self.started({"memory_mb": 1500}, auto_mounts=mounts):
            body = self.fake.created[0]
            self.assertEqual((body["image"], body["ram_mb"], body["network"]), (IMAGE, 1536, {"mode": "web"}))
            self.assertEqual(body["labels"], {"harbor-session": "hello-world__bZZeEkw__env"})
            self.assertTrue((self.fake.root / "logs" / "agent").is_dir())
            # A prebuilt image with no Dockerfile gets environment/ in its workdir.
            self.assertEqual((self.fake.root / "app" / "data.txt").read_text(), "seed")
        self.assertEqual(self.fake.deleted, 1)

    async def test_network_policies(self):
        for policy, want in (
            (NetworkPolicy(network_mode=NetworkMode.NO_NETWORK), {"mode": "none"}),
            (NetworkPolicy(network_mode=NetworkMode.ALLOWLIST, allowed_hosts=["pypi.org", "*.example.com", "example.com"]), {"mode": "web", "allow": ["example.com", "pypi.org"]}),
            (NetworkPolicy(network_mode=NetworkMode.ALLOWLIST), {"mode": "none"}),
        ):
            async with self.started(policy=policy, allow_subdomains=True):
                self.assertEqual(self.fake.created[-1]["network"], want)
        # A rule covers a name's subdomains too, so by default a task that names hosts is refused.
        for host in ("pypi.org", "*.example.com"):
            with self.assertRaisesRegex(ValueError, "hostname"):
                self.env(policy=NetworkPolicy(network_mode=NetworkMode.ALLOWLIST, allowed_hosts=[host]))
        async with self.started(policy=NetworkPolicy(network_mode=NetworkMode.ALLOWLIST)):
            self.assertEqual(self.fake.created[-1]["network"], {"mode": "none"})
        with self.assertRaisesRegex(ValueError, "IPv4 addresses"):
            self.env(allow_subdomains=True, policy=NetworkPolicy(network_mode=NetworkMode.ALLOWLIST, allowed_hosts=["10.0.0.1"]))

    async def test_exec_answers_output_and_exit_code(self):
        async with self.started({"env": {"TASK": "one"}}) as env:
            res = await env.exec("echo $TASK $MORE; pwd; echo oops >&2; exit 3", env={"MORE": "two"})
            self.assertEqual((res.stdout, res.stderr, res.return_code), (f"one two\n{self.fake.root}/app\n", "oops\n", 3))
            self.assertEqual(self.fake.execs[-1]["run_as"], "root")

    async def test_exec_as_another_user_goes_through_su(self):
        async with self.started() as env:
            env.default_user = "agent"
            await env.exec("id")
            self.assertEqual(self.fake.execs[-1]["cmd"][3:], ["sh", "agent", "id"])
            self.assertIn('su -s /bin/bash "$c"', self.fake.execs[-1]["cmd"][2])
            await env.exec("id", user=0)
            self.assertEqual(self.fake.execs[-1]["cmd"], ["/bin/bash", "-c", "id"])

    async def test_the_dockerfile_gives_the_workdir_and_env_a_session_does_not_apply(self):
        (self.task / "Dockerfile").write_text("FROM x\nENV PATH=/opt/conda/bin:$PATH LANG=C\nWORKDIR /app/src\n")
        async with self.started({"workdir": None, "env": {"LANG": "tr_TR.UTF-8"}}) as env:
            res = await env.exec("pwd; echo $PATH $LANG")
            self.assertEqual(res.stdout, f"{self.fake.root}/app/src\n/opt/conda/bin:{dockerfile.DEFAULT_PATH} tr_TR.UTF-8\n")

    def test_su_does_not_start_a_session_a_kill_would_miss(self):
        su = self.tmp / "su"
        for usage, want in (("-c, --command\\n --session-command", "--session-command"), ("su [OPTIONS] -c CMD", "-c")):
            su.write_text(f"#!/bin/sh\n[ \"$1\" = --help ] && printf '%b\\n' '{usage}' && exit\nprintf '%s|' \"$@\"\n")
            su.chmod(0o755)
            out = subprocess.run(["/bin/sh", "-c", module._AS_USER, "sh", "agent", "id -u"], env={"PATH": f"{self.tmp}:/usr/bin:/bin"}, capture_output=True, text=True)
            self.assertEqual(out.stdout, f"-s|/bin/bash|{want}|id -u|agent|")

    def test_a_stage_inherits_from_the_earlier_stage_it_is_built_from(self):
        def parse(text):
            (self.task / "Dockerfile").write_text(text)
            env = self.env({"workdir": None})
            return env._workdir, env._image_env

        base = "ARG V=3\nFROM python:$V AS Base\nENV A=1 PATH=/opt/x:$PATH\nWORKDIR /app\nFROM base AS mid\nWORKDIR src\n"
        path = f"/opt/x:{dockerfile.DEFAULT_PATH}"
        self.assertEqual(parse(base + "FROM --platform=linux/amd64 mid\nENV B=$A"), ("/app/src", {"A": "1", "B": "1", "PATH": path}))
        self.assertEqual(parse(base + "ENV LATE=1\nFROM base\nENV B=2\n"), ("/app", {"A": "1", "B": "2", "PATH": path}))
        self.assertEqual(parse(base + "FROM debian\nENV B=2\nCOPY --from=base /a /a\n"), ("/", {"B": "2"}))

    def test_dockerfile_values_expand_as_docker_expands_them(self):
        for text, workdir, env in (
            ("ENV APP=/app\nWORKDIR $APP\nWORKDIR sub/${APP:+x}", "/app/sub/x", {"APP": "/app"}),
            ("ARG V=2\nENV Z=${V:-3} Y=${NO:-3} X=${NO:-${V}} W=a:${NO:-}", None, {"Z": "2", "Y": "3", "X": "2", "W": "a:"}),
            ("ENV A=1\nENV A=2 B=$A", None, {"A": "2", "B": "1"}),
            ("ENV A one  two\nENV B=\"x y\" C='$A' D=p\\ q E=\\$A", None, {"A": "one  two", "B": "x y", "C": "$A", "D": "p q", "E": "$A"}),
            ("ENV A=1 \\\n  # why\n\n  B=2\nWORKDIR \"/my dir\"", "/my dir", {"A": "1", "B": "2"}),
            ("ENV A=1\nWORKDIR /app\nRUN python3 <<EOF\nfrom os import path\nEOF\nENV B=2", "/app", {"A": "1", "B": "2"}),
            ("WORKDIR /app\nCOPY <<-'ONE' <<TWO /x/\nenv PATH=/zzz\n\tONE\nworkdir /bad\nTWO\nENV B=2", "/app", {"B": "2"}),
            ("RUN echo $((1 <<2)) \"<<EOF\"\nRUN cat <<NEVER\nENV B=2", None, {"B": "2"}),
        ):
            with self.subTest(text):
                got = dockerfile.read(f"FROM x\n{text}\n")
                self.assertEqual((got.workdir, got.env, got.problems, got.workdir_problem), (workdir, env, [], None))
        got = dockerfile.read("FROM x\nENV L=/a:$NO M=${L%/*} N=1\n")
        self.assertEqual(got.env, {"L": "/a:", "N": "1"})
        self.assertEqual([p.split()[0] for p in got.problems], ["L", "M"])

    def test_a_workdir_the_dockerfile_does_not_tell_is_refused_unless_given(self):
        (self.task / "Dockerfile").write_text("FROM x\nWORKDIR $HOME/app\nWORKDIR src\n")
        with self.assertRaisesRegex(ValueError, "HOME is not set in the Dockerfile"):
            self.env({"workdir": None})
        self.assertEqual(self.env({"workdir": None}, workdir="/root/app")._workdir, "/root/app")
        self.assertEqual(self.env({"workdir": "/app"})._workdir, "/app")

    async def test_a_plan_with_a_lower_timeout_cap_is_learned_once(self):
        self.fake.cap_s = 300
        async with self.started() as env:
            await env.exec("true")
            await env.exec("true")
            await env.exec("true", timeout_sec=20)
        self.assertEqual([e["timeout_ms"] for e in self.fake.execs[-4:]], [3_600_000, 300_000, 300_000, 20_000])

    async def test_other_plan_limits_are_errors(self):
        async with self.started() as env:
            self.fake.refuse = {"code": "agent_limit", "detail": "commands is 65; the plan allows at most 64", "limit": 64}
            with self.assertRaisesRegex(RateLimitException, "commands is 65"):
                await env.exec("true")
            self.fake.refuse = None

    async def test_a_timed_out_command_is_exit_124(self):
        async with self.started() as env:
            self.fake.poll_extra = {"timed_out": True, "exit_code": -1}
            res = await env.exec("echo partial", timeout_sec=5)
            self.assertEqual((res.stdout, res.stderr, res.return_code), ("partial\n", "Command timed out after 5 seconds", 124))

    async def test_a_cancelled_command_is_killed(self):
        async with self.started() as env:
            task = asyncio.create_task(env.exec("exec sleep 60"))
            before = len(self.fake.commands)
            while len(self.fake.commands) == before:
                await asyncio.wait({task}, timeout=0.02)
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await task
            self.assertEqual(self.fake.killed, [f"c{before}"])

    async def test_a_command_cancelled_while_it_starts_is_killed(self):
        async with self.started() as env:
            before = len(self.fake.commands)
            self.fake.start_delay_s = 0.2
            task = asyncio.create_task(env.exec("exec sleep 60"))
            await asyncio.wait({task}, timeout=0.05)
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await task
            self.assertEqual(self.fake.killed, [f"c{before}"])

    async def test_dropped_polls_are_retried_and_a_dead_session_is_not(self):
        async with self.started() as env:
            self.fake.drop_polls = 3
            self.assertEqual((await env.exec("echo still here")).stdout, "still here\n")
            self.assertEqual(sum(e["cmd"][-1] == "echo still here" for e in self.fake.execs), 1)
            self.fake.drop_polls = 100
            with self.assertRaises((ConnectionResetError, http.client.IncompleteRead)):
                await env.exec("exec sleep 60")
            self.fake.drop_polls = 0
            self.assertEqual(self.fake.killed, [f"c{len(self.fake.commands) - 1}"])  # not left running for the verifier

    async def test_output_is_streamed_to_harbor(self):
        seen = []

        async def callback(text, stream):
            seen.append((text, stream))

        async with self.started() as env:
            with env.scoped_output_callback(callback):
                await env.exec("echo out; echo err >&2")
        self.assertEqual(sorted(seen), [("err\n", "stderr"), ("out\n", "stdout")])

    async def test_files_keep_their_contents_and_modes(self):
        src = self.tmp / "src"
        (src / "sub dir").mkdir(parents=True)
        (src / "sub dir" / "run.sh").write_text("#!/bin/sh\n")
        (src / "sub dir" / "run.sh").chmod(0o755)
        async with self.started() as env:
            await env.upload_dir(src, "/app/up load")
            await env.upload_file(src / "sub dir" / "run.sh", "/app/new dir/it's.sh")
            guest = self.fake.root / "app"
            self.assertEqual((guest / "up load" / "sub dir" / "run.sh").stat().st_mode & 0o777, 0o755)
            self.assertEqual((guest / "new dir" / "it's.sh").stat().st_mode & 0o777, 0o755)
            (guest / "up load" / "escape").symlink_to("/etc/passwd")
            await env.download_dir("/app/up load", self.tmp / "down")
            await env.download_file("/app/new dir/it's.sh", self.tmp / "deep" / "one.sh")
            self.assertEqual((self.tmp / "down" / "sub dir" / "run.sh").read_text(), "#!/bin/sh\n")
            self.assertFalse((self.tmp / "down" / "escape").is_symlink())
            self.assertEqual((self.tmp / "deep" / "one.sh").read_text(), "#!/bin/sh\n")
            with self.assertRaisesRegex(RuntimeError, "Could not download /app/missing"):
                await env.download_file("/app/missing", self.tmp / "missing")
            # Nothing staged stays behind for the agent to find.
            self.assertEqual(list((self.fake.root / "workspace").iterdir()), [])

    async def test_a_failed_setup_closes_the_session(self):
        env = self.env({"workdir": "/app/file/below"})
        (self.fake.root / "app" / "file").write_text("not a directory")
        with self.assertRaisesRegex(RuntimeError, "Could not create the working directory"):
            await env.start(force_build=False)
        self.assertEqual(self.fake.deleted, 1)
        with self.assertRaisesRegex(RuntimeError, "not running"):
            await env.exec("true")

    async def test_keeping_the_environment_leaves_the_session_open(self):
        env = self.env()
        await env.start(force_build=False)
        await env.stop(delete=False)
        self.assertEqual(self.fake.deleted, 0)

    async def test_a_template_replaces_the_image(self):
        (self.task / "Dockerfile").write_text("FROM x\nWORKDIR /app\n")
        with self.assertRaisesRegex(ValueError, "gregale sandbox template publish"):
            self.env({"docker_image": None})
        async with self.started({"docker_image": None}, template="tb-{name}"):
            self.assertEqual(self.fake.created[0]["template"], "tb-hello-world")
            self.assertNotIn("image", self.fake.created[0])

    def test_tasks_it_cannot_run_are_refused_before_a_session(self):
        with self.assertRaises(FileNotFoundError):
            self.env({"docker_image": None})
        with self.assertRaisesRegex(RuntimeError, "GPU"):
            self.env({"gpus": 1})
        (self.task / "docker-compose.yaml").write_text("services: {}\n")
        with self.assertRaisesRegex(ValueError, "Docker Compose"):
            self.env()
        self.assertEqual(self.fake.created, [])

    def test_harbor_loads_it_by_import_path(self):
        path = "harbor_gregale:GregaleEnvironment"
        self.assertIs(EnvironmentFactory.get_environment_class(import_path=path), GregaleEnvironment)
        EnvironmentFactory.run_preflight(None, import_path=path, kwargs={"vcpu": 2})
        with self.assertRaises(ValueError):
            EnvironmentFactory.run_preflight(None, import_path=path, kwargs={"flavour": "x"})
        with mock.patch.dict("os.environ", clear=True), self.assertRaisesRegex(SystemExit, "GREGALE_API_KEY"):
            EnvironmentFactory.run_preflight(None, import_path=path)


if __name__ == "__main__":
    unittest.main()
