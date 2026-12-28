# adr: 20261224200000 §1 — Sandbox.get_or_create returns the open session of a
# name, resuming a paused one, and never closes a session it did not start.

from __future__ import annotations

import asyncio
import io
import json
import threading
import time
import unittest
from datetime import datetime, timedelta, timezone
from typing import Any, Dict, List, Optional
from urllib.parse import parse_qs, urlsplit

from gregale_sandbox_e2b import AsyncSandbox, Sandbox
from gregale_sandbox_e2b.errors import InvalidArgumentException, SandboxException, TimeoutException

ID = "0b0e6a1c-2f6a-4c8e-9d43-000000000001"


class FakeResponse:
    def __init__(self, status: int, body: Any) -> None:
        self.status = status
        self.headers = {"Content-Type": "application/json"}
        self._body = io.BytesIO(json.dumps(body).encode())

    def read(self, amt: Optional[int] = None) -> bytes:
        return self._body.read() if amt is None else self._body.read(amt)

    def close(self) -> None:
        pass


class FakeNamed:
    def __init__(self, state: str, reused: bool, then: str = "ready") -> None:
        self.state, self.reused, self.then = state, reused, then
        self.created: Dict[str, Any] = {}
        self.patched: Dict[str, Any] = {}
        self.calls: List[str] = []
        self.labels: Dict[str, str] = {}
        self.mark: Optional[str] = None  # /workspace/.gregale-workspace
        self.mark_after: Optional[tuple] = None  # (reads, value)
        self.reads = 0
        self.refuse_ports = False

    def view(self) -> Dict[str, Any]:
        v: Dict[str, Any] = {
            "id": ID, "name": "triage", "reused": self.reused, "state": self.state, "kind": "persistent", "preset": "codex", "ram_mb": 1024,
            "network": {"mode": "registries"}, "idle_timeout_s": 300, "expires_at": "2026-12-25T04:00:00Z",
            "created_at": "2026-12-25T00:00:00Z", "labels": self.labels,
        }
        if self.state == "ready":
            v["token"] = "sbx"
            v["token_expires_at"] = (datetime.now(timezone.utc) + timedelta(minutes=15)).isoformat().replace("+00:00", "Z")
        if self.state == "failed":
            v["outcome_code"] = "boot_failed"
        return v

    def __call__(self, method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> FakeResponse:
        path = urlsplit(url).path
        self.calls.append(f"{method} {path}")
        if path == "/v1/sandbox-checkpoints/warm":
            return FakeResponse(200, {"id": "k", "name": "warm", "state": "ready", "labels": {"team": "a"}})
        if path.endswith("/files"):
            assert parse_qs(urlsplit(url).query)["path"] == [".gregale-workspace"]
            if method == "PUT":
                self.mark = (body or b"").decode()
                return FakeResponse(200, {"path": ".gregale-workspace", "size": len(self.mark)})
            self.reads += 1
            if self.mark_after and self.reads >= self.mark_after[0]:
                self.mark = self.mark_after[1]
            if self.mark is None:
                return FakeResponse(404, {"code": "sandbox_entry_not_found", "status": 404})
            found = FakeResponse(200, None)
            found._body = io.BytesIO(self.mark.encode())
            return found
        if method == "POST" and path.endswith("/ports"):
            if self.refuse_ports:
                return FakeResponse(409, {"code": "sandbox_port_limit", "status": 409})
            return FakeResponse(201, {"port": 3000, "url": "https://p3000.preview.test/", "visibility": "private"})
        if method == "POST" and path == "/v1/sandboxes":
            self.created = json.loads(body or b"{}")
        elif method == "PATCH":
            self.patched = json.loads(body or b"{}")
        elif path.endswith("/resume"):
            self.state = "resuming"
        elif method == "GET" and self.state != "paused":
            self.state = self.then
        if method == "GET" and path.endswith("/ports"):
            return FakeResponse(200, {"items": [{"port": 3000, "url": "https://p3000.preview.test/", "visibility": "private"}]})
        return FakeResponse(200, self.view())


class NamesTest(unittest.TestCase):
    def setUp(self) -> None:
        self.addCleanup(setattr, time, "sleep", time.sleep)
        time.sleep = lambda s: None

    def opts(self, fake: FakeNamed) -> Dict[str, Any]:
        return {"api_key": "key-1", "api_base": "https://api.gregale.test", "transport": fake}

    def test_resumes_the_paused_session_it_finds(self) -> None:
        fake = FakeNamed("paused", True)
        sandbox = Sandbox.get_or_create("triage", "base", **self.opts(fake))
        self.assertEqual(sandbox.sandbox_id, ID)
        self.assertEqual(fake.created, {"preset": "codex", "name": "triage", "get_or_create": True})
        self.assertIn(f"POST /v1/sandboxes/{ID}/resume", fake.calls)
        self.assertEqual(sandbox.get_info().name, "triage")
        # The ports the session already exposes are known.
        self.assertEqual(sandbox.get_host(3000), "p3000.preview.test")
        sandbox.set_lifetime(90)
        self.assertEqual(fake.patched, {"lifetime_s": 90})

    # adr: 20261224200000 amendment 2 — another caller may hold a session as
    # soon as there is nothing left to set up in it.
    def test_closes_only_a_session_it_started_and_was_setting_up(self) -> None:
        for reused, ports, closed in ((True, [3000], False), (False, None, False), (False, [3000], True)):
            fake = FakeNamed("starting", reused, "failed")
            with self.assertRaises(SandboxException):
                Sandbox.get_or_create("triage", ports=ports, **self.opts(fake))
            self.assertEqual(f"DELETE /v1/sandboxes/{ID}" in fake.calls, closed)
        refused = FakeNamed("starting", False)
        refused.refuse_ports = True
        with self.assertRaises(SandboxException):
            Sandbox.get_or_create("triage", ports=[3000], **self.opts(refused))
        self.assertIn(f"DELETE /v1/sandboxes/{ID}", refused.calls)
        self.assertIsNone(refused.mark)
        with self.assertRaises(InvalidArgumentException):
            Sandbox.get_or_create("", **self.opts(FakeNamed("ready", True)))

    def test_marks_a_session_it_has_set_up(self) -> None:
        fake = FakeNamed("starting", False)
        Sandbox.get_or_create("triage", ports=[3000], checkpoint="warm", **self.opts(fake))
        self.assertEqual(fake.created["labels"]["team"], "a")
        self.assertTrue(fake.mark)
        self.assertEqual(fake.mark, fake.created["labels"]["gregale-workspace"])

    def test_waits_for_a_session_another_call_sets_up(self) -> None:
        fake = FakeNamed("ready", True)
        fake.labels = {"gregale-workspace": "aa"}
        fake.mark, fake.mark_after = "old", (3, "aa")  # "old" is a checkpoint's or snapshot's own.
        Sandbox.get_or_create("triage", **self.opts(fake))
        self.assertEqual(fake.reads, 3)
        stuck = FakeNamed("ready", True)
        stuck.labels = {"gregale-workspace": "aa"}
        with self.assertRaisesRegex(TimeoutException, "still being set up"):
            Sandbox.get_or_create("triage", ready_timeout=0, **self.opts(stuck))
        self.assertNotIn(f"DELETE /v1/sandboxes/{ID}", stuck.calls)

    def test_a_cancelled_async_call_leaves_the_session_open(self) -> None:
        fake = FakeNamed("starting", False)
        entered, release, finished = threading.Event(), threading.Event(), threading.Event()

        def slow(method: str, url: str, *rest: Any) -> FakeResponse:
            if method == "POST" and url.endswith("/ports"):
                entered.set()
                release.wait(5)
            out = fake(method, url, *rest)
            if method == "PUT":
                finished.set()
            return out

        async def cancelled() -> None:
            task = asyncio.ensure_future(AsyncSandbox.get_or_create("triage", ports=[3000], **{**self.opts(fake), "transport": slow}))
            loop = asyncio.get_running_loop()
            await loop.run_in_executor(None, entered.wait, 5)
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await task
            release.set()
            self.assertTrue(await loop.run_in_executor(None, finished.wait, 5))
            await asyncio.sleep(0.05)

        asyncio.run(cancelled())
        self.assertNotIn(f"DELETE /v1/sandboxes/{ID}", fake.calls)


if __name__ == "__main__":
    unittest.main()
