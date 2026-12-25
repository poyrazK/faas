# adr: 20261027090013 item 16 — Sandbox.create_many starts count sessions in
# one batch request and waits for them all; a refused batch starts none, and
# a session that fails to start closes the whole batch.

from __future__ import annotations

import io
import json
import threading
import time
import unittest
from datetime import datetime, timedelta, timezone
from typing import Any, Dict, List, Optional
from urllib.parse import urlsplit

from gregale_sandbox_e2b import Sandbox
from gregale_sandbox_e2b.errors import InvalidArgumentException, SandboxException

API = "https://api.gregale.test"


class FakeResponse:
    def __init__(self, status: int, body: Any) -> None:
        self.status = status
        self.headers = {"Content-Type": "application/json"}
        self._body = io.BytesIO(json.dumps(body).encode())

    def read(self, amt: Optional[int] = None) -> bytes:
        return self._body.read() if amt is None else self._body.read(amt)

    def close(self) -> None:
        pass


class FakeBatch:
    def __init__(self) -> None:
        self.batch: Optional[Dict[str, Any]] = None
        self.state: Dict[str, str] = {}
        self.deleted: List[str] = []
        self.refuse = False
        self.fail_id = ""

    def view(self, sid: str) -> Dict[str, Any]:
        state = self.state[sid]
        v: Dict[str, Any] = {
            "id": sid,
            "state": state,
            "kind": "ephemeral",
            "preset": "codex",
            "ram_mb": 1024,
            "network": {"mode": "registries"},
            "idle_timeout_s": 300,
            "expires_at": "2026-11-05T04:00:00Z",
            "created_at": "2026-11-05T00:00:00Z",
            "labels": {},
        }
        if state == "ready":
            v["token"] = f"sbx-{sid}"
            v["token_expires_at"] = (datetime.now(timezone.utc) + timedelta(minutes=15)).isoformat().replace("+00:00", "Z")
        if state == "failed":
            v["outcome_code"] = "boot_failed"
        return v

    def __call__(self, method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> FakeResponse:
        path = urlsplit(url).path
        if method == "POST" and path == "/v1/sandboxes:batch_create":
            if self.refuse:
                return FakeResponse(429, {"code": "agent_limit", "status": 429, "title": "Agent limit reached",
                                          "detail": "The pro plan allows AgentRunQueuedPerAccount of 100"})
            self.batch = json.loads(body or b"{}")
            ids = [f"0b0e6a1c-2f6a-4c8e-9d43-{i + 1:012d}" for i in range(self.batch["count"])]
            for sid in ids:
                self.state[sid] = "queued"
            return FakeResponse(201, {"sandboxes": [self.view(sid) for sid in ids]})
        sid = path.rsplit("/", 1)[-1]
        if path.startswith("/v1/sandboxes/") and sid in self.state:
            if method == "DELETE":
                self.deleted.append(sid)
                self.state[sid] = "closed"
            elif self.state[sid] == "queued":
                self.state[sid] = "failed" if sid == self.fail_id else "ready"
            return FakeResponse(200, self.view(sid))
        return FakeResponse(404, {"code": "not_found"})


class CreateManyTest(unittest.TestCase):
    def setUp(self) -> None:
        self.fake = FakeBatch()
        self.opts = {"api_key": "key-1", "api_base": API, "transport": self.fake}
        time_sleep = time.sleep
        self.addCleanup(setattr, time, "sleep", time_sleep)
        time.sleep = lambda s: None

    def test_one_batch_and_waits_for_every_session(self) -> None:
        sandboxes = Sandbox.create_many(3, "base", metadata={"eval": "run-7"}, **self.opts)
        self.assertEqual(len({s.sandbox_id for s in sandboxes}), 3)
        self.assertEqual(self.fake.batch, {"preset": "codex", "labels": {"eval": "run-7"}, "count": 3})
        self.assertEqual(self.fake.deleted, [])

    def test_sessions_start_side_by_side(self) -> None:
        # adr: 20261225190000: each session copies its own folders in.
        together = threading.Barrier(3, timeout=10)

        def transport(method, url, headers, body, timeout):  # type: ignore[no-untyped-def]
            if url.endswith("/folders"):
                together.wait()
                return FakeResponse(201, {"path": "/workspace/deps"})
            return self.fake(method, url, headers, body, timeout)

        Sandbox.create_many(3, "base", folders={"deps": "snap"}, **{**self.opts, "transport": transport})

    def test_batch_takes_locale_timezone_and_geolocation(self) -> None:
        # adr: 20261204171327 §5 — create_many takes create's options.
        Sandbox.create_many(2, "base", locale="de-DE", timezone="Europe/Berlin", geolocation=(-33.86, 151.2), **self.opts)
        self.assertEqual(self.fake.batch, {"preset": "codex", "count": 2, "locale": "de-DE", "timezone": "Europe/Berlin",
                                           "geolocation": {"latitude": -33.86, "longitude": 151.2}})

    def test_refusals_start_nothing_and_a_failed_start_closes_the_batch(self) -> None:
        with self.assertRaises(InvalidArgumentException):
            Sandbox.create_many(0, **self.opts)
        with self.assertRaises(TypeError):
            Sandbox.create_many(2, bogus=1, **self.opts)
        self.fake.refuse = True
        with self.assertRaises(SandboxException):
            Sandbox.create_many(5, **self.opts)
        self.assertEqual(self.fake.state, {})
        self.fake.refuse = False
        self.fake.fail_id = "0b0e6a1c-2f6a-4c8e-9d43-000000000002"
        with self.assertRaises(SandboxException):
            Sandbox.create_many(3, **self.opts)
        self.assertEqual(len(self.fake.deleted), 3)


if __name__ == "__main__":
    unittest.main()
