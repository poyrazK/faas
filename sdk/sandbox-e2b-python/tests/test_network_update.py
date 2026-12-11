# adr: 20261210094342 §1 — update_network sends only what it is given:
# allow and deny replace the session's rules together, credentials replace
# its credentials and [] removes them; an empty change is refused before
# any request.

from __future__ import annotations

import io
import json
import unittest
from datetime import datetime, timedelta, timezone
from typing import Any, Dict, List, Optional
from urllib.parse import urlsplit

from gregale_sandbox_e2b import InvalidArgumentException, Sandbox

API = "https://api.gregale.test"
ID = "0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10"


class FakeResponse:
    def __init__(self, status: int, body: bytes = b"") -> None:
        self.status = status
        self.headers = {"Content-Type": "application/json"}
        self._body = io.BytesIO(body)

    def read(self, amt: Optional[int] = None) -> bytes:
        return self._body.read() if amt is None else self._body.read(amt)

    def close(self) -> None:
        pass


def js(status: int, body: Any) -> FakeResponse:
    return FakeResponse(status, json.dumps(body).encode())


class FakeAPI:
    def __init__(self) -> None:
        self.patches: List[Dict[str, Any]] = []

    def view(self) -> Dict[str, Any]:
        return {
            "id": ID, "state": "ready", "kind": "ephemeral", "preset": "codex", "ram_mb": 1024,
            "network": {"mode": "web"}, "idle_timeout_s": 300, "expires_at": "2026-12-10T04:00:00Z",
            "created_at": "2026-12-10T00:00:00Z", "labels": {}, "token": "sbx-1",
            "token_expires_at": (datetime.now(timezone.utc) + timedelta(minutes=15)).isoformat().replace("+00:00", "Z"),
        }

    def __call__(self, method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> FakeResponse:
        path = urlsplit(url).path
        if headers.get("Authorization") != "Bearer key-1":
            return js(404, {"code": "not_found"})
        if method == "POST" and path == "/v1/sandboxes":
            return js(201, self.view())
        if method == "GET" and path == f"/v1/sandboxes/{ID}":
            return js(200, self.view())
        if method == "PATCH" and path == f"/v1/sandboxes/{ID}/network":
            req = json.loads((body or b"").decode())
            self.patches.append(req)
            net = req.get("network", {})
            return js(200, {"sandbox_id": ID, "revision": len(self.patches), "applied": "live",
                            "network": {"mode": "web", "allow": net.get("allow"), "deny": net.get("deny")}, "credentials": []})
        return js(404, {"code": "not_found"})


class UpdateNetworkTest(unittest.TestCase):
    def setUp(self) -> None:
        self.fake = FakeAPI()
        self.sb = Sandbox.create(api_key="key-1", api_base=API, transport=self.fake)

    def test_sends_only_what_is_given(self) -> None:
        out = self.sb.update_network(allow=["github.com"])
        self.assertEqual(out["applied"], "live")
        self.sb.update_network(credentials=[])
        self.sb.update_network(deny=["gist.github.com"], credentials=[{"env": "T", "hosts": ["github.com"], "value": "v-000001"}])
        self.assertEqual(self.fake.patches, [
            {"network": {"allow": ["github.com"], "deny": []}},
            {"credentials": []},
            {"network": {"allow": [], "deny": ["gist.github.com"]}, "credentials": [{"env": "T", "hosts": ["github.com"], "value": "v-000001"}]},
        ])

    def test_refuses_an_empty_change(self) -> None:
        with self.assertRaises(InvalidArgumentException):
            self.sb.update_network()
        self.assertEqual(self.fake.patches, [])


if __name__ == "__main__":
    unittest.main()
