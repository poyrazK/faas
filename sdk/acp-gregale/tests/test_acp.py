"""adr: 20261027090013 §12 — an ACP client drives an agent process in a
session: the handshake, updates and permission requests, no access to the
client's machine, and a clear failure when the agent dies or output is lost.
"""

import asyncio
import base64
import io
import json
import os
import shlex
import signal
import subprocess
import sys
import threading
import unittest
from pathlib import Path

import acp
from acp.schema import AllowedOutcome, ClientCapabilities, FileSystemCapabilities, RequestPermissionResponse, TextContentBlock
from gregale_acp import AsyncACPAgent
from gregale_sandbox_e2b import AsyncSandbox, InvalidArgumentException, Sandbox
from gregale_sandbox_e2b.commands import Commands
from gregale_sandbox_e2b.errors import NotFoundException, SandboxException

AGENT = shlex.join([sys.executable, str(Path(__file__).with_name("agent.py"))])


class FakeConnection:
    """The session API's exec routes over real processes on this machine."""

    def __init__(self):
        self.envs = {}
        self.execs, self.writes, self.commands = [], [], {}
        self.read_max = None
        self.skipped = self.fail_input = False

    def json(self, method, sub, query=None, json_body=None, timeout=None):
        if method == "POST":
            return {"handle": self._spawn(json_body)}
        c = self.commands.get(sub.split("/")[2])
        if c is None:
            raise NotFoundException(sub)
        ended = c["done"].is_set()
        out = {"running": not ended, "exit_code": c["exit"], **({"skipped_output": True} if self.skipped else {})}
        for name in ("stdout", "stderr"):
            at = query[f"{name}_offset"]
            data = bytes(c[name][at:])[: self.read_max]
            out[name], out[f"{name}_offset"] = base64.b64encode(data).decode(), at + len(data)
        return out

    def call(self, method, sub, json_body=None, timeout=None, **_):
        c = self.commands[sub.split("/")[2]]
        if method == "DELETE":
            os.killpg(c["proc"].pid, signal.SIGKILL)
        elif self.fail_input:
            raise SandboxException("input stalled")
        elif json_body.get("eof"):
            c["proc"].stdin.close()
        else:
            data = base64.b64decode(json_body["data"])
            self.writes.append(len(data))
            c["proc"].stdin.write(data)
            c["proc"].stdin.flush()
        return io.BytesIO()

    def _spawn(self, body):
        self.execs.append(body)
        proc = subprocess.Popen(["/bin/sh", "-c", body["cmd"][-1]], stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                env={**os.environ, **(body["env"] or {})}, start_new_session=True)
        c = {"proc": proc, "stdout": bytearray(), "stderr": bytearray(), "exit": None, "done": threading.Event()}

        def drain(name):
            for data in iter(lambda: getattr(proc, name).read1(65536), b""):
                c[name].extend(data)

        def reap():
            readers = [threading.Thread(target=drain, args=(n,), daemon=True) for n in ("stdout", "stderr")]
            [t.start() for t in readers]
            [t.join() for t in readers]
            code = proc.wait()
            proc.stdout.close(), proc.stderr.close()
            c["exit"] = 137 if code == -signal.SIGKILL else code
            c["done"].set()

        threading.Thread(target=reap, daemon=True).start()
        handle = f"c{len(self.commands) + 1}"
        self.commands[handle] = c
        return handle


def fake_sandbox():
    conn = FakeConnection()
    sync = Sandbox.__new__(Sandbox)
    sync.commands = Commands(conn)
    from gregale_sandbox_e2b.aio import AsyncCommands

    sbx = AsyncSandbox.__new__(AsyncSandbox)
    sbx._sync, sbx.commands = sync, AsyncCommands(sync.commands)
    return conn, sbx


class Client:
    def __init__(self):
        self.said, self.asked = [], []

    async def session_update(self, session_id, update, **_):
        self.said.append(update.content.text)

    async def request_permission(self, session_id, tool_call, options, **_):
        self.asked.append(tool_call.title)
        return RequestPermissionResponse(outcome=AllowedOutcome(outcome="selected", option_id=options[0].option_id))


class ACPAgentTest(unittest.IsolatedAsyncioTestCase):
    async def connect(self, **opts):
        conn, sbx = fake_sandbox()
        client = Client()
        agent = AsyncACPAgent(sbx, AGENT, client, **opts)
        await agent.start()
        full = ClientCapabilities(fs=FileSystemCapabilities(read_text_file=True, write_text_file=True), terminal=True)
        await agent.connection.initialize(protocol_version=acp.PROTOCOL_VERSION, client_capabilities=full)
        session = await agent.connection.new_session(cwd="/workspace", mcp_servers=[])

        async def prompt(text):
            return await asyncio.wait_for(agent.connection.prompt(session_id=session.session_id, prompt=[TextContentBlock(type="text", text=text)]), 30)

        return conn, agent, client, prompt

    async def test_prompt_permission_and_stop(self):
        conn, agent, client, prompt = await self.connect(envs={"MODEL": "m1"}, cwd="/workspace", user="root")
        self.assertEqual((await prompt("hello")).stop_reason, "end_turn")
        await prompt("permission")
        self.assertEqual(client.said, ["echo 5 hello", '"yes"'])
        self.assertEqual(client.asked, ["rm"])
        run = conn.execs[0]
        self.assertTrue(run["background"])
        self.assertEqual((run["timeout_ms"], run["workdir"], run["run_as"], run["env"]["MODEL"]), (300_000, "/workspace", "root", "m1"))
        result = await agent.stop()
        self.assertEqual((result.exit_code, result.error), (0, None))

    async def test_the_clients_machine_is_out_of_reach(self):
        _, agent, client, prompt = await self.connect()
        await prompt("capabilities")
        seen = json.loads(client.said[0])
        self.assertEqual((seen["fs"], seen["terminal"]), ({"readTextFile": False, "writeTextFile": False}, False))
        await prompt("read my disk")
        self.assertEqual(client.said[1], "refused -32601")
        await agent.stop()

    async def test_cut_reads_and_long_writes(self):
        conn, agent, client, prompt = await self.connect()
        conn.read_max = 29
        await prompt("çok güzel 🎉")
        self.assertEqual(client.said[0], "echo 11 çok güzel 🎉")
        conn.read_max = None
        await prompt("€" * 700_000)
        self.assertEqual(client.said[1], "echo 700000 " + "€" * 40)
        self.assertLessEqual(max(conn.writes), 1 << 20)
        await agent.stop()

    async def test_a_dead_agent_fails_the_prompt(self):
        logs = []
        _, agent, _, prompt = await self.connect(on_stderr=logs.append)
        with self.assertRaises(ConnectionError):
            await prompt("crash")
        result = await agent.wait()
        self.assertEqual(result.exit_code, 3)
        self.assertIn("exited with code 3: no API key set", result.error)
        self.assertEqual(logs, ["no API key set\n"])

    async def test_a_broken_connection_ends_the_agent(self):
        for name, opts, attr, want in (
            ("lost output", {}, "skipped", "messages were lost"),
            ("oversized", {"max_message_bytes": 150}, None, "over max_message_bytes (150)"),
            ("stalled input", {}, "fail_input", "could not write to the agent"),
        ):
            with self.subTest(name):
                conn, agent, _, prompt = await self.connect(**opts)
                if attr:
                    setattr(conn, attr, True)
                with self.assertRaises(ConnectionError):
                    await prompt("x" * 40)
                self.assertIn(want, (await agent.wait()).error)

    async def test_stop_kills_an_agent_that_ignores_eof(self):
        _, agent, _, _ = await self.connect(envs={"IGNORE_EOF": "1"})
        self.assertEqual((await agent.stop(timeout=0.3)).exit_code, 137)

    async def test_text_that_is_not_a_message_goes_to_on_stderr(self):
        logs = []

        async def log(text):
            logs.append(text)

        _, agent, client, prompt = await self.connect(envs={"NOISE": "1"}, on_stderr=log)
        await prompt("hi")
        self.assertEqual((logs, client.said), (["welcome to the shell\n"], ["echo 2 hi"]))
        await agent.kill()

    async def test_misuse_is_refused(self):
        conn, sbx = fake_sandbox()
        with self.assertRaises(InvalidArgumentException):
            AsyncACPAgent(sbx, AGENT, Client(), timeout=0)
        with self.assertRaisesRegex(RuntimeError, "call start"):
            AsyncACPAgent(sbx, AGENT, Client()).connection
        self.assertEqual(conn.execs, [])


if __name__ == "__main__":
    unittest.main()
