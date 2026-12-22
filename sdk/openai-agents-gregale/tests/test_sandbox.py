# adr: 20261027090013 §12 — a Gregale session is an OpenAI Agents SDK
# (Python) sandbox: create maps to POST /v1/sandboxes, the SDK's exec and
# file calls to the session's exec and file API, its manifest and workspace
# archives to files in /workspace, and resume reattaches by id without ever
# writing the session token to the serialized state.

from __future__ import annotations

import asyncio
import base64
import io
import json
import os
import shutil
import subprocess
import tarfile
import tempfile
import unittest
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, urlsplit

from agents.sandbox import Manifest
from agents.sandbox.entries import File
from agents.sandbox.errors import (
    ExecTimeoutError,
    ExecTransportError,
    WorkspaceArchiveReadError,
    WorkspaceArchiveWriteError,
    WorkspaceReadNotFoundError,
)

from openai_agents_gregale import (
    GregaleSandboxClient,
    GregaleSandboxClientOptions,
    GregaleSandboxSessionState,
)

API = "https://api.gregale.test"
ID = "0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10"
ID2 = "7d1c2b3a-4e5f-4a6b-8c7d-9e0f1a2b3c4d"


class FakeResponse:
    def __init__(self, status: int, body: bytes = b"", content_type: str = "application/json") -> None:
        self.status = status
        self.headers = {"Content-Type": content_type}
        self._body = io.BytesIO(body)

    def read(self, amt: int | None = None) -> bytes:
        return self._body.read() if amt is None else self._body.read(amt)

    def __iter__(self):
        return iter(self._body.readlines())

    def close(self) -> None:
        pass


def slurp(path: str) -> bytes:
    with open(path, "rb") as f:
        return f.read()


def js(status: int, body: Any) -> FakeResponse:
    return FakeResponse(status, json.dumps(body).encode())


class FakeProc:
    """A background command: what it printed, whether it runs, what was typed."""

    def __init__(self, tty: bool) -> None:
        self.tty = tty
        self.out = b""
        self.running = True
        self.exit_code: int | None = None
        self.input: list[bytes] = []
        self.killed = False

    def print(self, data: bytes) -> None:
        self.out += data

    def finish(self, code: int) -> None:
        self.running, self.exit_code = False, code

    def typed(self, data: bytes) -> None:
        self.input.append(data)

    def read(self, offset: int) -> dict[str, Any]:
        chunk = self.out[offset:]
        return {
            "handle": "h",
            "running": self.running,
            "exit_code": self.exit_code,
            "stdout": base64.b64encode(chunk).decode() if chunk else None,
            "stderr": None,
            "stdout_offset": len(self.out),
            "stderr_offset": 0,
        }


class FakeGregale:
    """Just enough of apid and the gateway for sessions whose commands run
    on this machine: /workspace is a temporary directory, and so is the
    directory the SDK installs its path helper in."""

    def __init__(self, workspace: str, helpers: str) -> None:
        self.workspace = workspace
        self.helpers = helpers
        self.creates: list[dict[str, Any]] = []
        self.execs: list[dict[str, Any]] = []
        self.calls: list[str] = []
        self.answer: dict[str, Any] | None = None
        self.ended: set = set()
        self.kind = "ephemeral"
        self.state = "ready"
        self.next_id = ID
        # A command matching this text runs, then reports this exit code.
        self.force_exit: tuple | None = None
        self.ports: dict[str, dict[int, dict[str, Any]]] = {}
        # Background commands by handle; a test drives them.
        self.procs: dict[str, FakeProc] = {}
        self.background: list[dict[str, Any]] = []
        self.persists: list[dict[str, Any]] = []

    def view(self, sid: str) -> dict[str, Any]:
        return {
            "id": sid,
            "state": self.state,
            "kind": self.kind,
            "preset": "codex",
            "ram_mb": 1024,
            "network": {"mode": "registries"},
            "idle_timeout_s": 300,
            "expires_at": "2026-12-16T04:00:00Z",
            "created_at": "2026-12-16T00:00:00Z",
            "token": f"sbx-{sid[:4]}",
            "token_expires_at": (datetime.now(UTC) + timedelta(minutes=15)).isoformat().replace("+00:00", "Z"),
        }

    def local(self, text: str) -> str:
        return text.replace("/tmp/openai-agents", self.helpers).replace("/workspace", self.workspace)

    def run(self, req: dict[str, Any]) -> dict[str, Any]:
        if self.answer is not None:
            return self.answer
        # COPYFILE_DISABLE keeps macOS tar from adding AppleDouble (._*) members.
        p = subprocess.run(["/bin/bash", "-c", self.local(req["cmd"][-1])], capture_output=True, text=True, check=False, env={**os.environ, "COPYFILE_DISABLE": "1", **(req.get("env") or {})})
        code = p.returncode
        if self.force_exit and self.force_exit[0] in req["cmd"][-1]:
            code = self.force_exit[1]
        return {"stdout": p.stdout, "stderr": p.stderr, "exit_code": code, "wall_time_s": 0.01}

    def __call__(self, method: str, url: str, headers: dict[str, str], body: bytes | None, timeout: float | None) -> FakeResponse:
        parts = urlsplit(url)
        query = {k: v[0] for k, v in parse_qs(parts.query).items()}
        self.calls.append(f"{method} {parts.path}")
        if method == "POST" and parts.path == "/v1/sandboxes":
            self.creates.append(json.loads(body or b"{}"))
            return js(201, self.view(self.next_id))
        sid = parts.path.split("/")[3] if parts.path.startswith("/v1/sandboxes/") else ""
        base = f"/v1/sandboxes/{sid}"
        sub = parts.path[len(base):]
        if sid in self.ended:
            return js(404, {"code": "sandbox_not_found", "detail": "the session has ended"})
        if method == "GET" and sub == "":
            return js(200, self.view(sid))
        if method == "DELETE" and sub == "":
            self.ended.add(sid)
            return FakeResponse(204)
        if method == "POST" and sub == "/pause":
            self.state = "paused"
            return js(202, self.view(sid))
        if method == "POST" and sub == "/exec":
            req = json.loads(body or b"{}")
            if req.get("background"):
                self.background.append(req)
                handle = f"h{len(self.background)}"
                self.procs[handle] = FakeProc(tty=bool(req.get("tty")))
                return js(200, {"handle": handle})
            self.execs.append(req)
            return js(200, self.run(req))
        if sub.startswith("/exec/"):
            handle, _, rest = sub[len("/exec/"):].partition("/")
            proc = self.procs.get(handle)
            if proc is None:
                return js(404, {"code": "not_found", "detail": "no such command"})
            if method == "GET" and rest == "":
                return js(200, proc.read(int(query.get("stdout_offset", 0))))
            if method == "POST" and rest == "input":
                proc.typed(base64.b64decode(json.loads(body or b"{}").get("data") or ""))
                return FakeResponse(204)
            if method == "DELETE" and rest == "":
                proc.killed = True
                proc.finish(-9)
                return FakeResponse(204)
        if method == "POST" and sub == "/workspace:persist":
            self.persists.append(json.loads(body or b"{}"))
            return js(200, {"snapshot_id": "snap-1", "bytes": 10, "sha256": "x", "entries": 1, "expires_at": "2026-12-24T00:00:00Z"})
        if sub == "/files":
            path = os.path.join(self.workspace, query["path"])
            if method == "PUT":
                os.makedirs(os.path.dirname(path), exist_ok=True)
                with open(path, "wb") as f:
                    f.write(body or b"")
                return FakeResponse(204)
            if not os.path.isfile(path):
                return js(404, {"code": "sandbox_entry_not_found", "detail": f"{query['path']}: no such file"})
            with open(path, "rb") as f:
                return FakeResponse(200, f.read(), "application/octet-stream")
        if method == "POST" and sub == "/files:remove":
            req = json.loads(body or b"{}")
            target = os.path.join(self.workspace, req["path"])
            if os.path.isdir(target):
                shutil.rmtree(target)
            elif os.path.exists(target):
                os.remove(target)
            return FakeResponse(204)
        if method == "POST" and sub == "/ports":
            req = json.loads(body or b"{}")
            token = None if req.get("visibility") == "public" else f"tok-{req['port']}"
            # Like apid, the list view keeps the URL but never a preview token.
            self.ports.setdefault(sid, {})[req["port"]] = {"port": req["port"], "url": f"https://{req['port']}-{sid}.preview.test"}
            return js(201, {"port": req["port"], "url": f"https://{req['port']}-{sid}.preview.test", "preview_token": token})
        if method == "GET" and sub == "/ports":
            return js(200, {"items": list(self.ports.get(sid, {}).values())})
        return js(404, {"code": "not_found", "detail": f"{method} {parts.path}"})


class GregaleClientTest(unittest.IsolatedAsyncioTestCase):
    def setUp(self) -> None:
        tmp = os.path.realpath(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, tmp, True)
        os.makedirs(f"{tmp}/workspace")
        os.makedirs(f"{tmp}/helpers")
        self.root = f"{tmp}/workspace"
        self.fake = FakeGregale(self.root, f"{tmp}/helpers")
        self.client = GregaleSandboxClient(api_key="key-1", api_base=API, transport=self.fake)

    async def started(self, manifest: Manifest | None = None, **options: Any):
        session = await self.client.create(manifest=manifest, options=GregaleSandboxClientOptions(**options))
        await session.start()
        self.addAsyncCleanup(session.aclose)
        return session

    async def test_create_sends_the_options(self) -> None:
        await self.started(network="registries", ram_mb=2048, idle_timeout_s=120, metadata={"team": "a"}, exposed_ports=(3000,))
        body = self.fake.creates[-1]
        self.assertEqual(body["preset"], "codex")
        self.assertEqual(body["network"], {"mode": "registries"})
        self.assertEqual(body["ram_mb"], 2048)
        self.assertEqual(body["idle_timeout_s"], 120)
        self.assertEqual(body["labels"], {"team": "a"})
        self.assertIn(f"POST /v1/sandboxes/{ID}/ports", self.fake.calls)

    async def test_options_gregale_refuses_fail_at_create(self) -> None:
        with self.assertRaisesRegex(ValueError, "pause_on_exit needs kind"):
            await self.client.create(options=GregaleSandboxClientOptions(pause_on_exit=True))
        with self.assertRaisesRegex(ValueError, "workspace is /workspace"):
            await self.client.create(manifest=Manifest(root="/home/user"), options=GregaleSandboxClientOptions())
        self.assertEqual(self.fake.creates, [])

    async def test_the_manifest_lands_in_the_workspace(self) -> None:
        session = await self.started(Manifest(entries={"notes/a.txt": File(content=b"hello")}))
        self.assertEqual(slurp(f"{self.root}/notes/a.txt"), b"hello")
        self.assertEqual((await session.read(Path("notes/a.txt"))).read(), b"hello")

    async def test_exec_runs_through_bash_with_the_timeout(self) -> None:
        session = await self.started(exec_timeout_s=90)
        res = await session.exec("echo hi", shell=True)
        self.assertEqual((res.stdout, res.exit_code), (b"hi\n", 0))
        self.assertEqual(self.fake.execs[-1]["cmd"][:3], ["/bin/bash", "-l", "-c"])
        self.assertEqual(self.fake.execs[-1]["timeout_ms"], 90_000)
        await session.exec("true", timeout=5)
        self.assertEqual(self.fake.execs[-1]["timeout_ms"], 5_000)

    async def test_without_a_default_gregale_picks_the_limit(self) -> None:
        session = await self.started()
        await session.exec("true")
        self.assertNotIn("timeout_ms", {k for k, v in self.fake.execs[-1].items() if v is not None})

    async def test_a_failing_command_is_a_result(self) -> None:
        session = await self.started()
        res = await session.exec("echo out; echo err >&2; exit 3", shell=True)
        self.assertEqual((res.stdout, res.stderr, res.exit_code), (b"out\n", b"err\n", 3))

    async def test_a_timeout_raises_exec_timeout(self) -> None:
        session = await self.started()
        self.fake.answer = {"stdout": "tick\n", "stderr": "", "exit_code": -1, "timed_out": True, "wall_time_s": 5}
        with self.assertRaises(ExecTimeoutError):
            await session.exec("sleep 99", timeout=5)

    async def test_truncated_output_says_so(self) -> None:
        session = await self.started()
        self.fake.answer = {"stdout": "x", "stderr": "", "exit_code": 0, "output_truncated": True, "wall_time_s": 0.01}
        res = await session.exec("yes")
        self.assertIn(b"output truncated", res.stderr)

    async def test_users_map_to_run_as(self) -> None:
        session = await self.started()
        await session.exec("id", user="root")
        self.assertEqual(self.fake.execs[-1]["run_as"], "root")
        with self.assertRaises(ExecTransportError):
            await session.exec("id", user="alice")

    async def test_files_round_trip_and_a_missing_file_is_not_found(self) -> None:
        session = await self.started()
        await session.write(Path("src/app.py"), io.BytesIO(b"print(1)\n"))
        self.assertEqual(slurp(f"{self.root}/src/app.py"), b"print(1)\n")
        self.assertEqual((await session.read(Path("/workspace/src/app.py"))).read(), b"print(1)\n")
        with self.assertRaises(WorkspaceReadNotFoundError):
            await session.read(Path("nope.txt"))

    async def test_an_ended_session_is_not_a_missing_file(self) -> None:
        session = await self.started()
        await session.write(Path("a.txt"), io.BytesIO(b"x"))
        inner = session._inner
        self.fake.ended.add(ID)
        with self.assertRaises(Exception) as caught:
            await inner.read(Path("/workspace/a.txt"))
        self.assertNotIsInstance(caught.exception, WorkspaceReadNotFoundError)

    async def test_persist_and_hydrate_round_trip(self) -> None:
        session = await self.started(Manifest(entries={"a.txt": File(content=b"one"), "sub/b.txt": File(content=b"two")}))
        archive = (await session.persist_workspace()).read()
        with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
            names = sorted(m.name.removeprefix("./") for m in tar.getmembers() if m.isfile())
        self.assertEqual(names, ["a.txt", "sub/b.txt"])
        self.assertEqual([n for n in os.listdir(self.root) if n.startswith(".gregale-")], [])
        shutil.rmtree(f"{self.root}/sub")
        os.remove(f"{self.root}/a.txt")
        await session.hydrate_workspace(io.BytesIO(archive))
        self.assertEqual(slurp(f"{self.root}/sub/b.txt"), b"two")
        self.assertEqual([n for n in os.listdir(self.root) if n.startswith(".gregale-")], [])

    async def test_workspace_archives_run_as_root(self) -> None:
        session = await self.started(Manifest(entries={"a.txt": File(content=b"one")}))
        archive = (await session.persist_workspace()).read()
        await session.hydrate_workspace(io.BytesIO(archive))
        tars = [e for e in self.fake.execs if "tar " in e["cmd"][-1]]
        self.assertEqual([e.get("run_as") for e in tars], ["root", "root"])
        self.assertIn("--no-same-owner", tars[1]["cmd"][-1])
        self.assertIn("chown", tars[1]["cmd"][-1])
        self.assertEqual(slurp(f"{self.root}/a.txt"), b"one")

    async def test_a_file_changing_during_persist_is_not_fatal(self) -> None:
        session = await self.started(Manifest(entries={"a.txt": File(content=b"one")}))
        self.fake.force_exit = (" -cf ", 1)
        archive = (await session.persist_workspace()).read()
        with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
            self.assertIn("a.txt", [m.name.removeprefix("./") for m in tar.getmembers()])
        self.fake.force_exit = (" -cf ", 2)
        with self.assertRaises(WorkspaceArchiveReadError):
            await session.persist_workspace()

    async def test_envs_reach_commands_but_not_the_state(self) -> None:
        self.client = GregaleSandboxClient(api_key="key-1", api_base=API, transport=self.fake, envs={"GITHUB_TOKEN": "ghp_secret"})
        session = await self.started()
        res = await session.exec("printf %s \"$GITHUB_TOKEN\"", shell=True)
        self.assertEqual(res.stdout, b"ghp_secret")
        self.assertNotIn("ghp_secret", json.dumps(self.client.serialize_session_state(session.state)))

    async def test_hydrate_refuses_an_archive_that_escapes(self) -> None:
        session = await self.started()
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w") as tar:
            info = tarfile.TarInfo("../escape.txt")
            info.size = 1
            tar.addfile(info, io.BytesIO(b"x"))
        with self.assertRaises(WorkspaceArchiveWriteError):
            await session.hydrate_workspace(io.BytesIO(buf.getvalue()))
        self.assertFalse(os.path.exists(os.path.join(os.path.dirname(self.root), "escape.txt")))

    async def test_a_private_port_carries_its_preview_token_in_the_query(self) -> None:
        session = await self.started(exposed_ports=(3000,))
        endpoint = await session.resolve_exposed_port(3000)
        self.assertEqual((endpoint.host, endpoint.port, endpoint.tls), (f"3000-{ID}.preview.test", 443, True))
        self.assertEqual(endpoint.url_for("http"), f"https://3000-{ID}.preview.test/?gregale_preview_token=tok-3000")

    async def test_a_private_port_gets_a_fresh_token_after_resume(self) -> None:
        session = await self.started(exposed_ports=(3000,))
        state = self.client.deserialize_session_state(self.client.serialize_session_state(session.state))
        resumed = await self.client.resume(state)
        exposes = self.fake.calls.count(f"POST /v1/sandboxes/{ID}/ports")
        # The connect's port list carries no token; resolving exposes again for one.
        endpoint = await resumed.resolve_exposed_port(3000)
        self.assertEqual(endpoint.query, "gregale_preview_token=tok-3000")
        self.assertEqual(self.fake.calls.count(f"POST /v1/sandboxes/{ID}/ports"), exposes + 1)

    async def test_the_state_holds_no_token_and_resume_reattaches(self) -> None:
        session = await self.started()
        payload = self.client.serialize_session_state(session.state)
        self.assertNotIn("sbx-", json.dumps(payload))
        self.assertEqual((payload["sandbox_id"], payload["api_base"]), (ID, API))
        state = self.client.deserialize_session_state(json.loads(json.dumps(payload)))
        self.assertIsInstance(state, GregaleSandboxSessionState)
        resumed = await self.client.resume(state)
        self.assertEqual(resumed.state.sandbox_id, ID)
        self.assertEqual(len(self.fake.creates), 1)

    async def test_resume_replaces_an_ended_session(self) -> None:
        session = await self.started()
        state = self.client.deserialize_session_state(self.client.serialize_session_state(session.state))
        self.fake.ended.add(ID)
        self.fake.next_id = ID2
        resumed = await self.client.resume(state)
        self.assertEqual(resumed.state.sandbox_id, ID2)
        self.assertEqual(len(self.fake.creates), 2)

    async def test_resume_refuses_state_from_another_api(self) -> None:
        session = await self.started()
        state = self.client.deserialize_session_state(self.client.serialize_session_state(session.state))
        other = GregaleSandboxClient(api_key="key-1", api_base="https://api.other.test", transport=self.fake)
        with self.assertRaisesRegex(ValueError, "belongs to"):
            await other.resume(state)

    async def test_shutdown_ends_or_pauses_the_session(self) -> None:
        session = await self.client.create(options=GregaleSandboxClientOptions())
        await session.start()
        await session.aclose()
        self.assertIn(f"DELETE /v1/sandboxes/{ID}", self.fake.calls)
        self.fake.kind = "persistent"
        self.fake.next_id = ID2
        paused = await self.client.create(options=GregaleSandboxClientOptions(kind="persistent", pause_on_exit=True))
        await paused.start()
        await paused.aclose()
        self.assertIn(f"POST /v1/sandboxes/{ID2}/pause", self.fake.calls)
        self.assertNotIn(f"DELETE /v1/sandboxes/{ID2}", self.fake.calls)


if __name__ == "__main__":
    unittest.main()


async def _until(cond: Any) -> None:
    for _ in range(500):
        if cond():
            return
        await asyncio.sleep(0.01)
    raise AssertionError("condition not met")


class GregalePtyTest(unittest.IsolatedAsyncioTestCase):
    """pty_exec_start and pty_write_stdin over Gregale's background commands and terminals."""

    setUp = GregaleClientTest.setUp
    started = GregaleClientTest.started

    async def test_a_terminal_command_takes_input_and_reports_its_exit(self) -> None:
        session = await self.started()
        inner = session._inner
        task = asyncio.create_task(inner.pty_exec_start("python3 ask.py", shell=True, tty=True, yield_time_s=1))
        await _until(lambda: "h1" in self.fake.procs and self.fake.procs["h1"].input)
        proc = self.fake.procs["h1"]
        proc.print(b"name? ")
        first = await task
        req = self.fake.background[-1]
        self.assertTrue(req["tty"])
        self.assertEqual(req["cmd"], ["/bin/bash", "-i", "-l"])
        self.assertTrue(proc.input[0].startswith(b"exec "))
        self.assertIn(b"python3 ask.py", proc.input[0])
        self.assertIsNotNone(first.process_id)
        self.assertIsNone(first.exit_code)
        self.assertIn(b"name? ", first.output)

        write = asyncio.create_task(inner.pty_write_stdin(session_id=first.process_id, chars="ada\n", yield_time_s=3))
        await _until(lambda: len(proc.input) == 2)
        self.assertEqual(proc.input[1], b"ada\n")
        proc.print(b"hello ada\n")
        proc.finish(7)
        done = await write
        self.assertIn(b"hello ada", done.output)
        self.assertEqual((done.exit_code, done.process_id), (7, None))

    async def test_a_background_command_ends_with_its_exit_code(self) -> None:
        session = await self.started()
        task = asyncio.create_task(session._inner.pty_exec_start("make test", shell=True, yield_time_s=3))
        await _until(lambda: "h1" in self.fake.procs)
        proc = self.fake.procs["h1"]
        proc.print(b"FAIL\n")
        proc.finish(3)
        update = await task
        self.assertFalse(self.fake.background[-1].get("tty"))
        self.assertIn(b"FAIL", update.output)
        self.assertEqual((update.exit_code, update.process_id), (3, None))

    async def test_only_terminals_take_input(self) -> None:
        session = await self.started()
        inner = session._inner
        update = await inner.pty_exec_start("sleep 100", shell=True, yield_time_s=0.3)
        self.assertIsNotNone(update.process_id)
        with self.assertRaisesRegex(RuntimeError, "tty=True"):
            await inner.pty_write_stdin(session_id=update.process_id, chars="x")
        polled = await inner.pty_write_stdin(session_id=update.process_id, chars="", yield_time_s=0.3)
        self.assertIsNone(polled.exit_code)
        await inner.pty_terminate_all()

    async def test_users_go_to_gregale_not_sudo(self) -> None:
        session = await self.started()
        inner = session._inner
        await inner.pty_exec_start("id -u", shell=True, user="root", yield_time_s=0.3)
        req = self.fake.background[-1]
        self.assertEqual(req.get("run_as"), "root")
        self.assertNotIn("sudo", " ".join(req["cmd"]))
        await inner.pty_terminate_all()

    async def test_terminate_all_kills_what_runs(self) -> None:
        session = await self.started()
        inner = session._inner
        await inner.pty_exec_start("sleep 100", shell=True, yield_time_s=0.3)
        await inner.pty_terminate_all()
        self.assertTrue(self.fake.procs["h1"].killed)
        self.assertEqual(inner._pty_processes, {})


class GregaleExtrasTest(unittest.IsolatedAsyncioTestCase):
    """Create options and session helpers the TypeScript client has."""

    setUp = GregaleClientTest.setUp
    started = GregaleClientTest.started

    async def test_create_options_reach_the_request(self) -> None:
        await self.started(network="web", ram_mb=2048, browser=True, record=True, docker=True, snapshot_id="snap-0", volume_gb=20, vcpu=2, kind="persistent")
        body = self.fake.creates[-1]
        self.assertEqual(body["snapshot_id"], "snap-0")
        self.assertEqual((body["volume_gb"], body["vcpu"]), (20, 2))
        self.assertTrue(body["browser"])
        self.assertTrue(body["docker"])
        self.assertTrue(body["record"])

    async def test_a_checkpoint_fixes_the_shape(self) -> None:
        with self.assertRaisesRegex(ValueError, "checkpoint"):
            await self.client.create(options=GregaleSandboxClientOptions(checkpoint="base", ram_mb=2048))
        await self.started(checkpoint="base")
        body = self.fake.creates[-1]
        self.assertEqual(body["checkpoint"], "base")
        self.assertNotIn("preset", body)

    async def test_persist_snapshot_answers_its_id(self) -> None:
        session = await self.started()
        self.assertEqual(await session._inner.persist_snapshot(), "snap-1")
        self.assertEqual(len(self.fake.persists), 1)
