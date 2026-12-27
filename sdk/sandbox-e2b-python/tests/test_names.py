# adr: 20261224200000 §1 — Sandbox.get_or_create returns the open session of a
# name, resuming a paused one, and never closes a session it did not start.

from __future__ import annotations

import io
import json
import time
import unittest
from datetime import datetime, timedelta, timezone
from typing import Any, Dict, List, Optional
from urllib.parse import urlsplit

from gregale_sandbox_e2b import Sandbox
from gregale_sandbox_e2b.aio import _close_started
from gregale_sandbox_e2b.errors import InvalidArgumentException, SandboxException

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

    def view(self) -> Dict[str, Any]:
        v: Dict[str, Any] = {
            "id": ID, "name": "triage", "reused": self.reused, "state": self.state, "kind": "persistent", "preset": "codex", "ram_mb": 1024,
            "network": {"mode": "registries"}, "idle_timeout_s": 300, "expires_at": "2026-12-25T04:00:00Z",
            "created_at": "2026-12-25T00:00:00Z", "labels": {},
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
        # A cancelled async get_or_create leaves the session it found.
        _close_started(sandbox)
        self.assertNotIn(f"DELETE /v1/sandboxes/{ID}", fake.calls)

    def test_closes_only_a_session_it_started(self) -> None:
        for reused in (True, False):
            fake = FakeNamed("starting", reused, "failed")
            with self.assertRaises(SandboxException):
                Sandbox.get_or_create("triage", **self.opts(fake))
            self.assertEqual(f"DELETE /v1/sandboxes/{ID}" in fake.calls, not reused)
        with self.assertRaises(InvalidArgumentException):
            Sandbox.get_or_create("", **self.opts(FakeNamed("ready", True)))


if __name__ == "__main__":
    unittest.main()
