# adr: 20270102090000 §2, §3 — create_snapshot keeps the whole sandbox, and
# Result.chart is a figure's data.

from __future__ import annotations

import asyncio
import io
import json
import unittest
from datetime import datetime, timedelta, timezone
from typing import Any, Dict, List, Optional
from urllib.parse import urlsplit

from gregale_sandbox_e2b import AsyncSandbox, BarChart, ChartType, LineChart, Result, Sandbox, SuperChart
from gregale_sandbox_e2b.errors import InvalidArgumentException, SandboxException, UnsupportedException

ID = "0b0e6a1c-2f6a-4c8e-9d43-000000000001"
OLD = "0b0e6a1c-2f6a-4c8e-9d43-00000000aaaa"
CHECKPOINTS = "/v1/sandbox-checkpoints"


class FakeResponse:
    def __init__(self, status: int, body: Any) -> None:
        self.status = status
        self.headers = {"Content-Type": "application/json"}
        self._body = io.BytesIO(json.dumps(body).encode())

    def read(self, amt: Optional[int] = None) -> bytes:
        return self._body.read() if amt is None else self._body.read(amt)

    def close(self) -> None:
        pass


class Fake:
    def __init__(self) -> None:
        self.created: Dict[str, Any] = {}
        self.checkpoints: List[Dict[str, Any]] = [
            {"id": "k0", "name": "warm-env", "state": "ready", "source_sandbox_id": ID},
            {"id": "k1", "name": "snapshot-" + "a" * 24, "state": "ready", "source_sandbox_id": "other"},
            {"id": "k2", "name": "snapshot-" + "b" * 24, "state": "saving", "source_sandbox_id": ID},
        ]
        self.off = False
        self.fails = False

    def __call__(self, method: str, url: str, headers: Dict[str, str], body: Optional[bytes], timeout: Optional[float]) -> FakeResponse:
        path = urlsplit(url).path
        req = json.loads(body) if body else {}
        if path == f"/v1/sandboxes/{ID}/checkpoints":
            if self.off:
                return FakeResponse(422, {"code": "sandbox_unsupported", "status": 422, "detail": "sandbox checkpoints are not available to this account yet"})
            k = {"id": "k9", "name": req["name"], "state": "failed" if self.fails else "ready", "source_sandbox_id": ID}
            self.checkpoints.insert(0, k)
            return FakeResponse(202, k)
        if path == CHECKPOINTS:
            return FakeResponse(200, {"items": self.checkpoints})
        if path.startswith(CHECKPOINTS + "/"):
            found = [k for k in self.checkpoints if k["name"] == path.rsplit("/", 1)[1]]
            if not found:
                return FakeResponse(404, {"code": "sandbox_checkpoint_not_found", "status": 404})
            if method == "DELETE":
                self.checkpoints.remove(found[0])
                return FakeResponse(204, None)
            return FakeResponse(200, found[0])
        if path.endswith("/workspace:persist"):
            return FakeResponse(200, {"snapshot_id": OLD})
        if method == "POST" and path == "/v1/sandboxes":
            self.created = {k: v for k, v in req.items() if v is not None}
        expires = (datetime.now(timezone.utc) + timedelta(minutes=15)).isoformat().replace("+00:00", "Z")
        return FakeResponse(200, {
            "id": ID, "state": "ready", "kind": "ephemeral", "preset": "codex", "ram_mb": 1024, "network": {"mode": "registries"},
            "expires_at": expires, "created_at": "2027-01-02T00:00:00Z", "token": "sbx", "token_expires_at": expires,
        })


class SnapshotTest(unittest.TestCase):
    def setUp(self) -> None:
        self.fake = Fake()
        self.opts = {"api_key": "k", "api_base": "https://api.test", "transport": self.fake}
        self.sbx = Sandbox.create(**self.opts)

    def test_keeps_the_whole_sandbox(self) -> None:
        snap = self.sbx.create_snapshot().snapshot_id
        self.assertRegex(snap, r"^snapshot-[0-9a-f]{24}$")
        Sandbox.create(snap, metadata={"a": "b"}, **self.opts)
        self.assertEqual(self.fake.created, {"checkpoint": snap, "labels": {"a": "b"}})
        Sandbox.create(snapshot_id=snap, **self.opts)
        self.assertEqual(self.fake.created, {"checkpoint": snap})
        Sandbox.create(snapshot_id=OLD, **self.opts)
        self.assertEqual(self.fake.created, {"preset": "codex", "snapshot_id": OLD})
        page = self.sbx.list_snapshots()
        self.assertEqual([s.snapshot_id for s in page.next_items()], [snap])
        self.assertFalse(page.has_next)
        self.assertEqual([s.snapshot_id for s in Sandbox.list_snapshots(**self.opts).next_items()], [snap, "snapshot-" + "a" * 24])
        self.assertEqual(len(Sandbox.list_snapshots("other", **self.opts).next_items()), 1)
        self.assertTrue(Sandbox.delete_snapshot(snap, **self.opts))
        self.assertFalse(Sandbox.delete_snapshot(snap, **self.opts))
        # A checkpoint someone named is not a snapshot to delete here.
        with self.assertRaises(InvalidArgumentException):
            Sandbox.delete_snapshot("warm-env", **self.opts)

    def test_workspace_only(self) -> None:
        self.assertEqual(self.sbx.create_snapshot(workspace_only=True).snapshot_id, OLD)

    def test_never_saves_less_in_silence(self) -> None:
        self.fake.off = True
        with self.assertRaisesRegex(UnsupportedException, r"^create_snapshot is not supported on Gregale: sandbox checkpoints are not available to this account yet\. create_snapshot\(workspace_only=True\)"):
            self.sbx.create_snapshot()

    def test_a_failed_snapshot_is_not_left_behind(self) -> None:
        self.fake.fails = True
        before = len(self.fake.checkpoints)
        with self.assertRaises(SandboxException):
            self.sbx.create_snapshot()
        self.assertEqual(len(self.fake.checkpoints), before)

    def test_async(self) -> None:
        async def run() -> None:
            sbx = await AsyncSandbox.create(**self.opts)
            snap = (await sbx.create_snapshot()).snapshot_id
            page = sbx.list_snapshots()
            self.assertEqual([s.snapshot_id for s in await page.next_items()], [snap])
            self.assertFalse(page.has_next)
            self.assertEqual(len(await AsyncSandbox.list_snapshots(**self.opts).next_items()), 2)
            self.assertTrue(await AsyncSandbox.delete_snapshot(snap, **self.opts))

        asyncio.run(run())


class ChartTest(unittest.TestCase):
    BAR = {"type": "bar", "title": "Sales", "x_label": "Year", "y_label": "Units", "x_unit": None, "y_unit": None,
           "elements": [{"label": "2025", "group": "A", "value": 3}]}
    LINE = {"type": "line", "title": None, "x_label": "t (s)", "y_label": None, "x_unit": "s", "y_unit": None, "x_ticks": [0, 1],
            "x_tick_labels": ["0", "1"], "x_scale": "linear", "y_ticks": [], "y_tick_labels": [], "y_scale": "log",
            "elements": [{"label": "a", "points": [[0, 1.5], [1, 2]]}]}

    def chart(self, data: Any) -> Any:
        return Result({"image/png": "x", "application/vnd.gregale.chart+json": data}).chart

    def test_chart(self) -> None:
        bar = self.chart(self.BAR)
        self.assertIsInstance(bar, BarChart)
        self.assertEqual((bar.type, bar.title, bar.x_label), (ChartType.BAR, "Sales", "Year"))
        self.assertEqual((bar.elements[0].label, bar.elements[0].group, bar.elements[0].value), ("2025", "A", 3))
        self.assertEqual(bar.to_dict(), self.BAR)
        line = self.chart(self.LINE)
        self.assertIsInstance(line, LineChart)
        self.assertEqual((line.elements[0].points, line.x_unit, line.y_scale), ([(0, 1.5), (1, 2)], "s", "log"))
        both = self.chart({"type": "superchart", "title": None, "elements": [self.BAR, self.LINE]})
        self.assertIsInstance(both, SuperChart)
        self.assertEqual([c.type for c in both.elements], ["bar", "line"])
        self.assertEqual(self.chart({"type": "radar", "elements": [{"x": 1}]}).type, ChartType.UNKNOWN)
        self.assertEqual(Result({"image/png": "x", "application/vnd.gregale.chart+json": self.BAR}).formats(), ["png", "chart"])
        self.assertIsNone(Result({"image/png": "x"}).chart)


if __name__ == "__main__":
    unittest.main()
