# The runtime against the fake API of harbor-gregale's tests, which runs one
# session's commands for real on this machine. Everything goes through
# verifiers' own config loading and Runtime views, as in a rollout.

import asyncio
import contextlib
import json
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock
from urllib.parse import urlsplit

import gregale_sandbox_e2b.commands as shim_commands
from gregale_sandbox_e2b import AsyncSandbox
from pydantic import TypeAdapter, ValidationError
from verifiers.v1.errors import SandboxError
from verifiers.v1.runtimes import NetworkPolicyConfig, RuntimeConfig, provision_runtime

from verifiers_gregale import GregaleConfig, runtime as module
from verifiers_gregale.network import NOTHING, rules

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "harbor-gregale" / "tests"))
from fake import FakeGregale, Response, js  # noqa: E402


class Fake(FakeGregale):
    """With what a rollout needs beyond Harbor's: input and network changes."""

    def __init__(self, root):
        super().__init__(root)
        self.networks, self.applied = [], "live"

    def __call__(self, method, url, headers, body, timeout):
        path = urlsplit(url).path
        if method == "PATCH" and path.endswith("/network"):
            self.networks.append(json.loads(body)["network"])
            return js(200, {"revision": len(self.networks), "applied": self.applied})
        return super().__call__(method, url, headers, body, timeout)


def config(**options):
    return TypeAdapter(RuntimeConfig).validate_python({"type": "custom", "import_path": "verifiers_gregale.GregaleBackend", "workdir": "/app", **options})


class Case(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        self.fake = Fake(self.root)
        real = AsyncSandbox.create
        opts = {"api_key": "key-1", "api_base": "https://api.gregale.test", "transport": self.fake}
        for patch in (
            mock.patch.object(AsyncSandbox, "create", lambda **o: real(**o, **opts)),
            mock.patch.object(shim_commands, "POLL_S", 0.01),
            mock.patch.object(shim_commands, "RETRY_S", 0),
        ):
            patch.start()
            self.addCleanup(patch.stop)

    @contextlib.asynccontextmanager
    async def box(self, env=None, **options):
        async with provision_runtime(config(**options), name="rollout-1", env=env) as box:
            yield box

    async def test_a_session_has_the_tasks_shape_and_is_closed(self):
        async with self.box(image="ghcr.io/acme/t:1", memory=1.2, labels={"run": "7"}) as box:
            body = self.fake.created[0]
            self.assertEqual((body["image"], body["ram_mb"], body["network"]), ("ghcr.io/acme/t:1", 1536, {"mode": "web"}))
            self.assertEqual(body["labels"], {"verifiers": "rollout-1", "run": "7"})
            self.assertEqual(box.info.id, box.backend._sandbox.sandbox_id)
            self.assertEqual(self.fake.deleted, 0)
        self.assertEqual(self.fake.deleted, 1)
        with self.assertRaises(SandboxError):
            await box.run(["true"], {})

    async def test_a_template_replaces_the_image(self):
        async with self.box(template="mine"):
            self.assertEqual((self.fake.created[0].get("template"), self.fake.created[0].get("image")), ("mine", None))

    async def test_a_failed_start_is_one_rollouts_error_and_closes_the_session(self):
        self.fake.refuse = {"code": "forbidden", "detail": "no"}
        with self.assertRaises(SandboxError):
            async with self.box():
                pass
        self.assertEqual(self.fake.deleted, 1)

    async def test_run_answers_output_exit_code_and_env(self):
        async with self.box(env={"A": "task", "B": "task"}) as box:
            r = await box.run(["sh", "-c", "cat; echo $A $B 'x y'; echo oops >&2; exit 3"], {"B": "call"})
            self.assertEqual((r.exit_code, r.stdout, r.stderr), (3, "task call x y\n", "oops\n"))
            self.assertEqual(self.fake.execs[-1]["workdir"], "/app")

    async def test_another_user_goes_through_su_with_the_home_asked_for(self):
        async with self.box() as box:
            await box.with_user("agent", home="/app/home").run(["sh", "-c", "echo $HOME"], {})
            shown = " ".join(self.fake.execs[-1]["cmd"])
            self.assertIn("exec su -s /bin/sh", shown)
            self.assertIn("agent", self.fake.execs[-1]["cmd"])
            self.assertIn("exec env HOME=/app/home sh -c", shown)
            await box.with_user("0").run(["true"], {})
            self.assertNotIn("su -s", " ".join(self.fake.execs[-1]["cmd"]))

    async def test_a_cancelled_command_is_killed(self):
        async with self.box() as box:
            task = asyncio.create_task(box.run(["sleep", "30"], {}))
            await asyncio.sleep(0.4)
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await task
            self.assertEqual(len(self.fake.killed), 1)

    async def test_the_plans_time_cap_is_learned_and_a_timeout_is_an_error(self):
        self.fake.cap_s = 300
        async with self.box() as box:
            await box.run(["true"], {})
            self.assertEqual({e["timeout_ms"] for e in self.fake.execs[1:]}, {300_000})
            self.fake.poll_extra = {"timed_out": True}
            with self.assertRaisesRegex(SandboxError, "at most 300 seconds"):
                await box.run(["true"], {})

    async def test_files_large_small_partial_and_missing(self):
        blob = bytes(range(256)) * 8
        async with self.box() as box:
            await box.write("deep/er/f.bin", blob)
            for inline in (module.INLINE_BYTES, 0):  # with the command, and through the file API
                with mock.patch.object(module, "INLINE_BYTES", inline):
                    self.assertEqual(await box.read("deep/er/f.bin"), blob)
                    self.assertEqual(await box.read("/app/deep/er/f.bin", len(blob)), blob)
                    with self.assertRaisesRegex(SandboxError, "limit"):
                        await box.read("deep/er/f.bin", 10)
            await box.write("empty", b"")
            self.assertEqual(await box.read("empty"), b"")
            with self.assertRaisesRegex(SandboxError, "missing"):
                await box.read("missing")
            self.assertEqual(list((self.root / "workspace").iterdir()), [])

    async def test_a_process_streams_and_ends(self):
        async with self.box() as box:
            process = await box.exec(["sh", "-c", "echo a; sleep .1; echo é; echo err >&2; exit 4"], {})
            out = b"".join([c async for c in process.stdout])
            err = b"".join([c async for c in process.stderr])
            self.assertEqual((out, err, await process.wait(), await process.poll()), ("a\né\n".encode(), b"err\n", 4, 4))

            process = await box.exec(["sleep", "30"], {})
            with self.assertRaises(TimeoutError):
                await asyncio.wait_for(process.wait(), 0.1)
            self.assertIsNone(await process.poll())
            await process.terminate()
            self.assertNotEqual(await asyncio.wait_for(process.wait(), 5), 0)
            await process.terminate()
            await process.kill()

    async def test_a_background_server_is_detached(self):
        async with self.box() as box:
            await box.run_background(["sh", "-c", "echo up; sleep .2; echo done"], {}, "server.log")
            self.assertTrue(all(c.poll() is not None for c in self.fake.commands.values()))
            await asyncio.sleep(0.6)
            self.assertEqual(await box.read("server.log"), b"up\ndone\n")

    async def test_the_network_closes_for_the_agent_and_opens_for_grading(self):
        async with self.box(allow=["pypi.org"], allow_subdomains=True) as box:
            self.assertEqual(self.fake.created[0]["network"], {"mode": "web"})
            await box.backend.prepare_execution(["https://abc.tunnel.dev/v1", "http://127.0.0.1:4100/v1"])
            await box.set_network(NetworkPolicyConfig(allow=[]))
            await box.set_network(NetworkPolicyConfig())
        self.assertEqual(self.fake.networks, [{"allow": ["abc.tunnel.dev", "pypi.org"], "deny": []}, {"allow": [NOTHING], "deny": []}, {"allow": [], "deny": []}])

    async def test_a_policy_that_did_not_take_effect_stops_the_rollout(self):
        self.fake.applied = "next_start"
        async with self.box(allow=[]) as box:
            with self.assertRaisesRegex(SandboxError, "did not apply"):
                await box.backend.prepare_execution([])

    async def test_an_open_runtime_changes_nothing(self):
        async with self.box() as box:
            await box.backend.prepare_execution(["https://abc.tunnel.dev/v1"])
        self.assertEqual(self.fake.networks, [])


class Rules(unittest.TestCase):
    def test_what_gregale_can_express(self):
        for policy, want in (
            ({"allow": ["*.pypi.org", "https://x.dev", "x.dev:8443", "8.8.8.8", "203.0.113.0/24", "[2606:4700::1]:443"]}, {"allow": ["pypi.org", "x.dev:443", "x.dev:8443", "8.8.8.8/32", "203.0.113.0/24", "[2606:4700::1/128]:443"], "deny": []}),
            ({"allow": []}, {"allow": [NOTHING], "deny": []}),
            ({"block": ["evil.dev", "203.0.113.0/24"]}, {"allow": [], "deny": ["evil.dev", "203.0.113.0/24"]}),
        ):
            with self.subTest(policy):
                self.assertEqual(rules(NetworkPolicyConfig(**policy), True), want)

    def test_what_it_would_widen_or_cannot_express_is_refused_before_a_session(self):
        for options, why in (
            ({"allow": ["pypi.org"]}, "allow_subdomains"),
            ({"allow": ["*.pypi.org"]}, "allow_subdomains"),
            ({"allow": ["py*.org"], "allow_subdomains": True}, "leading"),
            ({"allow": ["pypi.org/simple"], "allow_subdomains": True}, "range"),
            ({"block": ["*.evil.dev"]}, "plain host"),
            ({"block": ["evil.dev:443"]}, "plain host"),
        ):
            with self.subTest(options), self.assertRaisesRegex(ValidationError, why):
                config(**options)

    def test_a_tasks_policy_is_checked_too(self):
        self.assertIsInstance(config(), GregaleConfig)
        with self.assertRaisesRegex(ValidationError, "allow_subdomains"):
            config().with_task_network_policy(NetworkPolicyConfig(allow=["pypi.org"]))
        closed = config(allow_subdomains=True).with_task_network_policy(NetworkPolicyConfig(allow=["pypi.org"]))
        self.assertEqual(rules(closed, True)["allow"], ["pypi.org"])


if __name__ == "__main__":
    unittest.main()
