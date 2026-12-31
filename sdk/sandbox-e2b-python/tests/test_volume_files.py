# adr: 20261228053000 — a named volume's rollback, comparison and files
# without a session: each change waits until the volume has it, or raises with
# the reason it could not be made.

from __future__ import annotations

import io
import json
import unittest
from typing import Any, Callable, Dict, List, Optional, Tuple
from unittest import mock

from gregale_sandbox_e2b import AsyncVolume, SandboxException, TimeoutException, Volume

BASE = "https://api.gregale.test/v1/sandbox-volumes/data"
PENDING = {"id": "up-1", "path": "/a", "state": "pending"}
APPLIED = {**PENDING, "state": "applied", "version": "v-2"}


class _Response:
    status = 200
    headers: Dict[str, str] = {}

    def __init__(self, body: Any) -> None:
        self._body = io.BytesIO(body if isinstance(body, bytes) else json.dumps(body).encode())

    def read(self, amt: Optional[int] = None) -> bytes:
        return self._body.read() if amt is None else self._body.read(amt)

    def close(self) -> None:
        pass


def fake(answer: Callable[[str, int], Any]) -> Tuple[List[Tuple[str, bytes]], Dict[str, Any]]:
    calls: List[Tuple[str, bytes]] = []

    def transport(method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> _Response:
        line = f"{method} {url[len(BASE):]}"
        calls.append((line, body or b""))
        return _Response(answer(line, len(calls)))

    return calls, {"api_key": "k", "api_base": "https://api.gregale.test", "transport": transport}


def applied(line: str, _: int) -> Any:
    return APPLIED if line.startswith("GET") else PENDING


@mock.patch("gregale_sandbox_e2b.volume.time.sleep", lambda _: None)
class VolumeFilesTest(unittest.TestCase):
    def test_changes_wait_until_applied(self) -> None:
        cases: List[Tuple[Callable[..., Any], str, bytes]] = [
            (lambda **o: Volume.write_file("data", "/a", "text", mode=0o600, **o), "PUT /files?path=%2Fa&mode=600", b"text"),
            (lambda **o: Volume.write_file("data", "/a", b"", **o), "PUT /files?path=%2Fa", b""),
            (lambda **o: Volume.delete_file("data", "/a", **o), "DELETE /files?path=%2Fa", b""),
            (lambda **o: Volume.delete_file("data", "/a", recursive=True, **o), "DELETE /files?path=%2Fa&recursive=true", b""),
            (lambda **o: Volume.move_file("data", "/a", "/b", **o), "POST /files:move", b'{"from": "/a", "to": "/b"}'),
            (lambda **o: Volume.make_dir("data", "/a", **o), "POST /files:mkdir", b'{"path": "/a"}'),
        ]
        for call, line, body in cases:
            calls, opts = fake(applied)
            self.assertEqual(call(**opts)["version"], "v-2")
            self.assertEqual(calls, [(line, body), ("GET /uploads/up-1", b"")])
            calls, opts = fake(applied)
            self.assertEqual(call(wait=False, **opts)["state"], "pending")
            self.assertEqual(len(calls), 1)

    def test_a_change_that_fails(self) -> None:
        _, opts = fake(lambda *_: {**PENDING, "state": "failed", "error": "nothing is at this path"})
        with self.assertRaisesRegex(SandboxException, "nothing is at this path"):
            Volume.delete_file("data", "/a", **opts)
        _, opts = fake(lambda *_: PENDING)
        with self.assertRaises(TimeoutException):
            Volume.make_dir("data", "/a", wait_timeout=0, **opts)

    def test_rollback(self) -> None:
        def at(latest: str, copy: Optional[str] = None) -> Dict[str, Any]:
            return {"id": "v", "copy_from_version": copy, "latest_version": {"id": latest}}

        calls, opts = fake(lambda line, _: at("new", "old") if line.startswith("POST") else at("newest"))
        self.assertEqual(Volume.rollback("data", "old", **opts)["latest_version"]["id"], "newest")
        self.assertEqual(calls, [("POST /rollback", b'{"version": "old"}'), ("GET ", b"")])
        _, opts = fake(lambda line, _: at("new", "old") if line.startswith("POST") else at("new"))
        with self.assertRaisesRegex(SandboxException, "unchanged"):
            Volume.rollback("data", "old", **opts)
        calls, opts = fake(lambda *_: at("old"))
        Volume.rollback("data", "old", **opts)
        self.assertEqual(len(calls), 1)

    def test_list_read_and_diff(self) -> None:
        def answer(line: str, n: int) -> Any:
            if "files:list" in line:
                return {"version": "v-9", "items": [{"name": "a"}], "next_cursor": "YQ"} if n == 1 else {"version": "v-9", "items": [{"name": "b"}]}
            if "files:diff" in line:
                return {"from": "v-1", "to": "v-9", "path": "/m", "items": [{"path": "/m/a", "change": "added"}]}
            return b"\x01\xff"

        calls, opts = fake(answer)
        self.assertEqual([f["name"] for f in Volume.list_files("data", "/m", **opts)], ["a", "b"])
        self.assertEqual(calls[1][0], "GET /files:list?path=%2Fm&version=v-9&cursor=YQ")
        self.assertEqual(Volume.read_file("data", "/m/a", version="v-1", **opts), b"\x01\xff")
        self.assertEqual(calls[2][0], "GET /files?path=%2Fm%2Fa&version=v-1")
        self.assertEqual(Volume.diff("data", "v-1", path="/m", **opts)["items"][0]["change"], "added")
        self.assertEqual(calls[3][0], "GET /files:diff?from=v-1&path=%2Fm")


class AsyncVolumeFilesTest(unittest.IsolatedAsyncioTestCase):
    async def test_async_twins(self) -> None:
        calls, opts = fake(lambda line, _: {"id": "v", "latest_version": {"id": "x"}} if "rollback" in line else {"items": []} if ":list" in line or ":diff" in line else b"b" if "GET /files?" in line else APPLIED)
        await AsyncVolume.rollback("data", "x", **opts)
        self.assertEqual(await AsyncVolume.list_files("data", **opts), [])
        self.assertEqual((await AsyncVolume.diff("data", "a", "b", **opts))["items"], [])
        self.assertEqual(await AsyncVolume.read_file("data", "/a", **opts), b"b")
        await AsyncVolume.write_file("data", "/a", "x", **opts)
        await AsyncVolume.delete_file("data", "/a", recursive=True, **opts)
        await AsyncVolume.move_file("data", "/a", "/b", **opts)
        await AsyncVolume.make_dir("data", "/a", **opts)
        self.assertEqual(len(calls), 8)


if __name__ == "__main__":
    unittest.main()
