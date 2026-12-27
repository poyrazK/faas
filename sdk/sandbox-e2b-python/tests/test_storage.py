# adr: 20261209094558 — Gregale-only checkpoint and named-volume management
# in the E2B shim: list, get and delete checkpoints; create, read, version,
# grow and delete volumes. Off for an account (switch or flag), calls raise
# UnsupportedException or NotFoundException, and delete never reads that as
# "none".

from __future__ import annotations

import io
import json
import unittest
from typing import Any, Callable, Dict, List, Optional, Tuple
from urllib.parse import urlsplit

from gregale_sandbox_e2b import AsyncSandbox, AsyncVolume, NotFoundException, Sandbox, UnsupportedException, Volume


class _Response:
    def __init__(self, status: int, body: Any) -> None:
        self.status = status
        self.headers = {"Content-Type": "application/json"}
        self._body = io.BytesIO(b"" if status == 204 else json.dumps(body).encode())

    def read(self, amt: Optional[int] = None) -> bytes:
        return self._body.read() if amt is None else self._body.read(amt)

    def __iter__(self):
        return iter(self._body.readlines())

    def close(self) -> None:
        pass


def fake(answer: Callable[[str, str, Any], Tuple[int, Any]]) -> Tuple[List[Tuple[str, str, Any]], Dict[str, Any]]:
    calls: List[Tuple[str, str, Any]] = []

    def transport(method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> _Response:
        path = urlsplit(url).path
        parsed = json.loads(body) if body else None
        calls.append((method, path, parsed))
        return _Response(*answer(method, path, parsed))

    return calls, {"api_key": "key-1", "api_base": "https://api.gregale.test", "transport": transport}


VOL = {"id": "v-1", "name": "data", "size_gb": 10, "stored_bytes": 0, "created_at": "2026-12-16T00:00:00Z"}


class StorageTest(unittest.TestCase):
    def test_volume_lifecycle(self) -> None:
        def answer(method: str, path: str, body: Any) -> Tuple[int, Any]:
            routes = {
                ("POST", "/v1/sandbox-volumes"): (201, VOL),
                ("GET", "/v1/sandbox-volumes"): (200, {"items": [VOL]}),
                ("GET", "/v1/sandbox-volumes/data"): (200, VOL),
                ("GET", "/v1/sandbox-volumes/data/versions"): (200, {"items": [{"id": "vv-1", "state": "stored"}]}),
                ("POST", "/v1/sandbox-volumes/data/versions"): (202, {**VOL, "version_requested_at": "now"}),
                ("PATCH", "/v1/sandbox-volumes/data"): (200, {**VOL, "size_gb": 20}),
                ("DELETE", "/v1/sandbox-volumes/data"): (204, None),
            }
            return routes.get((method, path), (404, {"code": "sandbox_volume_not_found"}))

        calls, opts = fake(answer)
        self.assertEqual(Volume.create("data", size_gb=10, metadata={"team": "a"}, **opts)["id"], "v-1")
        self.assertEqual(calls[0][2], {"name": "data", "size_gb": 10, "labels": {"team": "a"}})
        self.assertEqual(len(Volume.list(**opts)), 1)
        self.assertEqual(Volume.get("data", **opts)["name"], "data")
        self.assertEqual(Volume.list_versions("data", **opts)[0]["id"], "vv-1")
        self.assertEqual(Volume.publish("data", **opts)["version_requested_at"], "now")
        self.assertEqual(Volume.grow("data", 20, **opts)["size_gb"], 20)
        self.assertEqual(calls[-1][2], {"size_gb": 20})
        self.assertTrue(Volume.delete("data", **opts))
        self.assertFalse(Volume.delete("gone", **opts))

    def test_checkpoints(self) -> None:
        k = {"id": "kp-1", "name": "warm", "state": "ready", "stored_bytes": 7, "disk_only": True, "expires_at": "2027-01-26T00:00:00Z"}

        def answer(method: str, path: str, body: Any) -> Tuple[int, Any]:
            routes = {
                ("GET", "/v1/sandbox-checkpoints"): (200, {"items": [k]}),
                ("GET", "/v1/sandbox-checkpoints/warm"): (200, k),
                ("DELETE", "/v1/sandbox-checkpoints/warm"): (204, None),
            }
            return routes.get((method, path), (404, {"code": "sandbox_checkpoint_not_found"}))

        _, opts = fake(answer)
        self.assertEqual(Sandbox.list_checkpoints(**opts)[0].name, "warm")
        got = Sandbox.get_checkpoint("warm", **opts)
        self.assertEqual((got.stored_bytes, got.disk_only, got.expires_at), (7, True, "2027-01-26T00:00:00Z"))
        self.assertTrue(Sandbox.delete_checkpoint("warm", **opts))
        self.assertFalse(Sandbox.delete_checkpoint("cold", **opts))
        with self.assertRaises(NotFoundException):
            Sandbox.get_checkpoint("cold", **opts)

    def test_off_for_the_account(self) -> None:
        _, off = fake(lambda m, p, b: (422, {"code": "sandbox_unsupported", "detail": "volumes: not available"}))
        with self.assertRaises(UnsupportedException):
            Volume.create("data", **off)
        with self.assertRaises(UnsupportedException):
            Volume.delete("data", **off)
        _, hidden = fake(lambda m, p, b: (404, {"code": "not_found", "detail": "no such API route"}))
        with self.assertRaises(NotFoundException):
            Volume.delete("data", **hidden)
        with self.assertRaises(NotFoundException):
            Sandbox.delete_checkpoint("warm", **hidden)


class AsyncStorageTest(unittest.IsolatedAsyncioTestCase):
    async def test_async_checkpoints_and_volumes(self) -> None:
        k = {"id": "kp-1", "name": "warm", "state": "ready"}

        def answer(method: str, path: str, body: Any) -> Tuple[int, Any]:
            routes = {
                ("GET", "/v1/sandbox-checkpoints"): (200, {"items": [k]}),
                ("GET", "/v1/sandbox-checkpoints/warm"): (200, k),
                ("DELETE", "/v1/sandbox-checkpoints/warm"): (204, None),
                ("POST", "/v1/sandbox-volumes"): (201, VOL),
                ("GET", "/v1/sandbox-volumes"): (200, {"items": [VOL]}),
                ("GET", "/v1/sandbox-volumes/data"): (200, VOL),
                ("GET", "/v1/sandbox-volumes/data/versions"): (200, {"items": []}),
                ("POST", "/v1/sandbox-volumes/data/versions"): (202, VOL),
                ("PATCH", "/v1/sandbox-volumes/data"): (200, {**VOL, "size_gb": 20}),
                ("DELETE", "/v1/sandbox-volumes/data"): (204, None),
            }
            return routes.get((method, path), (404, {"code": "sandbox_volume_not_found"}))

        calls, opts = fake(answer)
        self.assertEqual((await AsyncSandbox.list_checkpoints(**opts))[0].name, "warm")
        self.assertEqual((await AsyncSandbox.get_checkpoint("warm", **opts)).state, "ready")
        self.assertTrue(await AsyncSandbox.delete_checkpoint("warm", **opts))
        self.assertEqual((await AsyncVolume.create("data", size_gb=10, **opts))["id"], "v-1")
        self.assertEqual(len(await AsyncVolume.list(**opts)), 1)
        self.assertEqual((await AsyncVolume.get("data", **opts))["name"], "data")
        self.assertEqual(await AsyncVolume.list_versions("data", **opts), [])
        self.assertEqual((await AsyncVolume.publish("data", **opts))["id"], "v-1")
        self.assertEqual((await AsyncVolume.grow("data", 20, **opts))["size_gb"], 20)
        self.assertTrue(await AsyncVolume.delete("data", **opts))
        self.assertFalse(await AsyncVolume.delete("gone", **opts))
        self.assertEqual(len(calls), 11)

    async def test_async_off_for_the_account(self) -> None:
        _, off = fake(lambda m, p, b: (422, {"code": "sandbox_unsupported", "detail": "volumes: not available"}))
        with self.assertRaises(UnsupportedException):
            await AsyncVolume.create("data", **off)
        with self.assertRaises(UnsupportedException):
            await AsyncSandbox.list_checkpoints(**off)


if __name__ == "__main__":
    unittest.main()
