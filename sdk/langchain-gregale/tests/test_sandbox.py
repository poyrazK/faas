# adr: 20261027090013 §12 — a Gregale session is a Deep Agents sandbox
# backend: execute maps to POST …/exec with the command's timeout, output and
# exit code come back the way Deep Agents expects (stderr tagged, a timeout as
# 124), file transfers go through the session's file API one result per file,
# and Deep Agents' own file tools work over those three primitives.

from __future__ import annotations

import io
import json
import os
import subprocess
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from typing import Any, Dict, List, Optional
from urllib.parse import parse_qs, urlsplit

from deepagents.backends.protocol import FILE_NOT_FOUND, INVALID_PATH, SandboxBackendProtocol
from gregale_sandbox_e2b import CommandExitException, CommandResult, NotFoundException, Sandbox

from langchain_gregale import DEFAULT_TIMEOUT_S, GregaleSandbox

API = "https://api.gregale.test"
ID = "0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10"


class FakeResponse:
    def __init__(self, status: int, body: bytes = b"", content_type: str = "application/json") -> None:
        self.status = status
        self.headers = {"Content-Type": content_type}
        self._body = io.BytesIO(body)

    def read(self, amt: Optional[int] = None) -> bytes:
        return self._body.read() if amt is None else self._body.read(amt)

    def __iter__(self):
        return iter(self._body.readlines())

    def close(self) -> None:
        pass


def js(status: int, body: Any) -> FakeResponse:
    return FakeResponse(status, json.dumps(body).encode())


class FakeGregale:
    """Just enough of apid and the gateway for one ready session."""

    def __init__(self) -> None:
        self.execs: List[Dict[str, Any]] = []
        self.exec_answer: Dict[str, Any] = {"stdout": "", "stderr": "", "exit_code": 0, "wall_time_s": 0.01}
        self.files: Dict[str, bytes] = {}
        self.ended = False

    def view(self) -> Dict[str, Any]:
        return {
            "id": ID,
            "state": "ready",
            "kind": "ephemeral",
            "preset": "ubuntu",
            "ram_mb": 1024,
            "network": {"mode": "registries"},
            "idle_timeout_s": 300,
            "expires_at": "2026-12-16T04:00:00Z",
            "created_at": "2026-12-16T00:00:00Z",
            "token": "sbx-1",
            "token_expires_at": (datetime.now(timezone.utc) + timedelta(minutes=15)).isoformat().replace("+00:00", "Z"),
        }

    def __call__(self, method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> FakeResponse:
        parts = urlsplit(url)
        query = {k: v[0] for k, v in parse_qs(parts.query).items()}
        base = f"/v1/sandboxes/{ID}"
        if method == "POST" and parts.path == "/v1/sandboxes":
            return js(201, self.view())
        if method == "GET" and parts.path == base:
            return js(200, self.view())
        if method == "POST" and parts.path == f"{base}/exec":
            self.execs.append(json.loads(body or b"{}"))
            return js(200, self.exec_answer)
        if parts.path == f"{base}/files":
            if self.ended:
                return js(404, {"code": "sandbox_not_found", "detail": "the session has ended"})
            if method == "PUT":
                self.files[query["path"]] = body or b""
                return FakeResponse(204)
            if method == "GET":
                if query["path"] not in self.files:
                    return js(404, {"code": "not_found", "detail": f"{query['path']}: no such file"})
                return FakeResponse(200, self.files[query["path"]], "application/octet-stream")
        return js(404, {"code": "not_found", "detail": f"{method} {parts.path}"})


class ThroughTheShimTest(unittest.TestCase):
    """The backend over the real gregale_sandbox_e2b client and a fake API."""

    def setUp(self) -> None:
        self.fake = FakeGregale()
        self.backend = GregaleSandbox(sandbox=Sandbox.create("ubuntu", api_key="key-1", api_base=API, transport=self.fake))

    def test_is_a_sandbox_backend(self) -> None:
        self.assertIsInstance(self.backend, SandboxBackendProtocol)
        self.assertEqual(self.backend.id, ID)

    def test_execute_sends_the_command_and_its_timeout(self) -> None:
        self.fake.exec_answer = {"stdout": "hi\n", "stderr": "", "exit_code": 0, "wall_time_s": 0.01}
        res = self.backend.execute("echo hi")
        self.assertEqual((res.output, res.exit_code, res.truncated), ("hi\n", 0, False))
        self.assertEqual(self.fake.execs[-1]["cmd"], ["/bin/bash", "-l", "-c", "echo hi"])
        self.assertEqual(self.fake.execs[-1]["timeout_ms"], DEFAULT_TIMEOUT_S * 1000)
        self.backend.execute("sleep 1", timeout=30)
        self.assertEqual(self.fake.execs[-1]["timeout_ms"], 30_000)
        # 0 asks some backends for no limit; Gregale always has one.
        self.backend.execute("sleep 1", timeout=0)
        self.assertEqual(self.fake.execs[-1]["timeout_ms"], DEFAULT_TIMEOUT_S * 1000)

    def test_a_failing_command_is_a_result_not_an_exception(self) -> None:
        self.fake.exec_answer = {"stdout": "partial\n", "stderr": "boom\n", "exit_code": 2, "wall_time_s": 0.01}
        res = self.backend.execute("false")
        self.assertEqual(res.exit_code, 2)
        self.assertEqual(res.output, "partial\n\n<stderr>boom</stderr>")

    def test_a_timeout_reports_124_with_partial_output(self) -> None:
        self.fake.exec_answer = {"stdout": "tick\n", "stderr": "", "exit_code": -1, "timed_out": True, "wall_time_s": 5}
        res = self.backend.execute("sleep 99", timeout=5)
        self.assertEqual(res.exit_code, 124)
        self.assertEqual(res.output, "Command timed out after 5 seconds\ntick\n")

    def test_output_cut_at_the_plan_cap_is_marked_truncated(self) -> None:
        self.fake.exec_answer = {"stdout": "x" * 10, "stderr": "", "exit_code": 0, "output_truncated": True, "wall_time_s": 0.01}
        self.assertTrue(self.backend.execute("yes").truncated)
        self.fake.exec_answer = {"stdout": "x", "stderr": "", "exit_code": 1, "output_truncated": True, "wall_time_s": 0.01}
        failed = self.backend.execute("yes; false")
        self.assertEqual((failed.exit_code, failed.truncated), (1, True))
        self.fake.exec_answer = {"stdout": "x", "stderr": "", "exit_code": 0, "wall_time_s": 0.01}
        self.assertFalse(self.backend.execute("echo x").truncated)

    def test_an_ended_session_is_not_a_missing_file(self) -> None:
        self.fake.ended = True
        [down] = self.backend.download_files(["/workspace/a.txt"])
        [up] = self.backend.upload_files([("/workspace/a.txt", b"x")])
        for err in (down.error, up.error):
            self.assertNotEqual(err, FILE_NOT_FOUND)
            self.assertIn("sandbox session has ended", err)

    def test_files_round_trip_inside_the_workspace(self) -> None:
        up = self.backend.upload_files([("/workspace/a/b.txt", b"hello"), ("relative.txt", b"x")])
        self.assertEqual([(r.path, r.error) for r in up], [("/workspace/a/b.txt", None), ("relative.txt", INVALID_PATH)])
        self.assertEqual(self.fake.files, {"a/b.txt": b"hello"})
        down = self.backend.download_files(["/workspace/a/b.txt", "/workspace/missing.txt", "x"])
        self.assertEqual(
            [(r.path, r.content, r.error) for r in down],
            [("/workspace/a/b.txt", b"hello", None), ("/workspace/missing.txt", None, FILE_NOT_FOUND), ("x", None, INVALID_PATH)],
        )


class FakeCommands:
    def __init__(self, run: Any) -> None:
        self.run = run


class FakeFiles:
    def __init__(self, read: Any, write: Any) -> None:
        self.read = read
        self.write = write


class LocalSession:
    """A stand-in session that runs commands with the local bash, so Deep
    Agents' own file tools exercise the backend's output format end to end."""

    sandbox_id = "local"

    def __init__(self) -> None:
        self.commands = FakeCommands(self._run)
        self.files = FakeFiles(self._read, self._write)

    def _run(self, cmd: str, timeout: Optional[float] = None) -> CommandResult:
        p = subprocess.run(["/bin/bash", "-c", cmd], capture_output=True, text=True, timeout=timeout)
        result = CommandResult(stdout=p.stdout, stderr=p.stderr, exit_code=p.returncode)
        if p.returncode != 0:
            raise CommandExitException(result)
        return result

    def _read(self, path: str, format: str = "text") -> Any:
        if not os.path.exists(path):
            raise NotFoundException(f"no such file: {path}")
        with open(path, "rb") as f:
            data = f.read()
        return data if format == "bytes" else data.decode()

    def _write(self, path: str, data: bytes) -> None:
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "wb") as f:
            f.write(data)


class DeepAgentsFileToolsTest(unittest.TestCase):
    """BaseSandbox's write/read/edit/ls/grep/glob over the backend."""

    def setUp(self) -> None:
        self.root = os.path.realpath(tempfile.mkdtemp())
        self.addCleanup(subprocess.run, ["rm", "-rf", self.root])
        self.backend = GregaleSandbox(sandbox=LocalSession())

    def test_write_read_edit(self) -> None:
        path = f"{self.root}/src/app.py"
        self.assertIsNone(self.backend.write(path, "print('hello')\n").error)
        read = self.backend.read(path)
        self.assertIsNone(read.error)
        self.assertIn("print('hello')", read.file_data["content"])
        edit = self.backend.edit(path, "hello", "gregale")
        self.assertIsNone(edit.error)
        self.assertEqual(edit.occurrences, 1)
        with open(path) as f:
            self.assertEqual(f.read(), "print('gregale')\n")
        self.assertIsNotNone(self.backend.read(f"{self.root}/nope.py").error)

    def test_ls_grep_glob(self) -> None:
        self.backend.write(f"{self.root}/a.txt", "needle one\n")
        self.backend.write(f"{self.root}/sub/b.txt", "haystack\nneedle two\n")
        ls = self.backend.ls(self.root)
        self.assertIsNone(ls.error)
        self.assertEqual(sorted(e["path"].rstrip("/") for e in ls.entries), [f"{self.root}/a.txt", f"{self.root}/sub"])
        grep = self.backend.grep("needle", self.root)
        self.assertIsNone(grep.error)
        self.assertEqual(sorted((m["path"], m["line"]) for m in grep.matches), [(f"{self.root}/a.txt", 1), (f"{self.root}/sub/b.txt", 2)])
        glob = self.backend.glob("**/*.txt", self.root)
        self.assertIsNone(glob.error)
        self.assertEqual(sorted(m["path"] for m in glob.matches), [f"{self.root}/a.txt", f"{self.root}/sub/b.txt"])


if __name__ == "__main__":
    unittest.main()
